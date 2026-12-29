package speed

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// lane is one way of a line that has room for some bytes on their way, as ssh and the network have. A Write waits when it is full.
type lane struct {
	bits  float64
	room  time.Duration // so long what fills it is on its way
	delay time.Duration
	begin time.Duration // the first byte comes so much later
	still func(at time.Duration) time.Duration
	late  func(at time.Duration) time.Duration // when it arrives that would arrive at a time

	mu   sync.Mutex
	born time.Time
	free time.Time // when all that was written has left
	way  chan piecemeal
	over chan struct{}
	once sync.Once
	left []byte // was read from the way and did not fit
}

type piecemeal struct {
	b  []byte
	at time.Time
}

func newLane(bits float64) *lane {
	return &lane{bits: bits, room: 50 * time.Millisecond, delay: 5 * time.Millisecond, way: make(chan piecemeal, 1<<20), over: make(chan struct{})}
}

func (l *lane) Write(b []byte) (n int, err error) {
	for n < len(b) {
		part := bytes.Clone(b[n:min(n+1400, len(b))])
		now := time.Now()
		if l.born.IsZero() {
			l.born, l.free = now, now.Add(l.begin)
		}
		if l.free.Before(now) {
			l.free = now
		}
		l.free = l.free.Add(time.Duration(float64(len(part)) * 8 / l.bits * 1e9))
		if l.still != nil {
			l.free = l.free.Add(l.still(l.free.Sub(l.born)))
		}
		select {
		case <-time.After(l.free.Sub(now) - l.room):
		case <-l.over:
			return n, io.ErrClosedPipe
		}
		at := l.free.Add(l.delay)
		if l.late != nil {
			at = l.born.Add(l.late(at.Sub(l.born)))
		}
		l.way <- piecemeal{part, at}
		n += len(part)
	}
	return n, nil
}

func (l *lane) Read(b []byte) (int, error) {
	if len(l.left) == 0 {
		select {
		case p := <-l.way:
			select {
			case <-time.After(time.Until(p.at)):
			case <-l.over:
				return 0, io.EOF
			}
			l.left = p.b
		case <-l.over:
			return 0, io.EOF
		}
	}
	n := copy(b, l.left)
	l.left = l.left[n:]
	return n, nil
}

func (l *lane) cut() { l.once.Do(func() { close(l.over) }) }

// side is one end of a line.
type side struct {
	in, out *lane
}

func (s side) Read(b []byte) (int, error)  { return s.in.Read(b) }
func (s side) Write(b []byte) (int, error) { return s.out.Write(b) }
func (s side) cut()                        { s.in.cut(); s.out.cut() }

type measured struct {
	b    Both
	used int64
	err  error
	took time.Duration
}

// both measures over a line, and returns what each side has found.
func both(to, back *lane, most int64) (here, there measured) {
	a, b := side{back, to}, side{to, back}
	began := time.Now()
	other := make(chan measured, 1)
	go func() {
		n, used, err := Gauged(context.Background(), b, b.cut, most)
		other <- measured{n, used, err, time.Since(began)}
	}()
	n, used, err := Gauge(context.Background(), a, a.cut, most)
	here = measured{n, used, err, time.Since(began)}
	there = <-other
	a.cut()
	return here, there
}

func within(got int64, want, share float64) bool { return math.Abs(float64(got)-want) <= want*share }

func TestGauge(t *testing.T) {
	for _, c := range []struct{ to, back float64 }{{5e6, 5e6}, {200e6, 200e6}, {940e6, 940e6}, {236e6, 948e6}, {948e6, 5e6}} {
		synctest.Test(t, func(t *testing.T) {
			here, there := both(newLane(c.to), newLane(c.back), GaugeBytes)
			if here.err != nil || there.err != nil || here.b != there.b {
				t.Fatalf("%v: %+v; the other side: %+v", c, here, there)
			}
			if to, back := here.b.To.Rate().Bits, here.b.Back.Rate().Bits; !within(to, c.to, 0.05) || !within(back, c.back, 0.05) {
				t.Errorf("%v: %d and back %d", c, to, back)
			}
			if here.took > 1500*time.Millisecond || here.b.To.LimitedBy != ByTime {
				t.Errorf("%v: it took %s, %+v", c, here.took, here.b)
			}
			// Half a second of each way, what fits into the line, the piece before the clock begins, and the one with which it ends.
			for _, used := range []int64{here.used, there.used} {
				if least := (c.to + c.back) / 16; float64(used) < least || float64(used) > least*1.1+4*piece {
					t.Errorf("%v: %d bytes, want some %.0f", c, used, least)
				}
			}
		})
	}
}

// What it takes to sign in, and until the first byte is there, is no part of the speed.
func TestTheWaitBeforeTheFirstByte(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		to, back := newLane(200e6), newLane(200e6)
		to.begin, back.begin = time.Second, time.Second
		here, there := both(to, back, GaugeBytes)
		if here.err != nil || there.err != nil || !within(here.b.To.Rate().Bits, 200e6, 0.05) || !within(here.b.Back.Rate().Bits, 200e6, 0.05) {
			t.Errorf("%+v; %+v", here, there)
		}
	})
}

// A line faster than any that is meant here is over before a quarter of a second, and is measured all the same.
func TestAGaugeEndsWithItsBytes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		here, there := both(newLane(8e9), newLane(8e9), GaugeBytes)
		if here.err != nil || there.err != nil || !within(here.b.To.Rate().Bits, 8e9, 0.05) || here.b.To.LimitedBy != ByBytes {
			t.Errorf("%+v; %+v", here, there)
		}
		if here.used > 2*GaugeBytes || there.used > 2*GaugeBytes || here.used < GaugeBytes {
			t.Errorf("%d and %d bytes", here.used, there.used)
		}
	})
}

// A line that stands still while it is counted has no speed. In the part that is left out it may.
func TestALineThatStandsStill(t *testing.T) {
	stop := func(at, long time.Duration) func(time.Duration) time.Duration {
		once := false
		return func(now time.Duration) time.Duration {
			if once || now < at {
				return 0
			}
			once = true
			return long
		}
	}
	for name, c := range map[string]struct {
		at, long time.Duration
		want     error
	}{
		"while it is counted":       {350 * time.Millisecond, 400 * time.Millisecond, ErrStill},
		"from before it is counted": {200 * time.Millisecond, 400 * time.Millisecond, ErrStill},
		"from the beginning on":     {20 * time.Millisecond, time.Second, ErrStill},
		"only in the beginning":     {50 * time.Millisecond, 150 * time.Millisecond, nil},
		"for a moment, as Wi-Fi is": {350 * time.Millisecond, 20 * time.Millisecond, nil},
		"the longest of the trial":  {300 * time.Millisecond, 231 * time.Millisecond, nil}, // over Wi-Fi, and yet a speed
	} {
		for _, second := range []bool{false, true} {
			synctest.Test(t, func(t *testing.T) {
				to, back := newLane(100e6), newLane(100e6)
				if one := to; true {
					if second {
						one = back
					}
					one.still = stop(c.at, c.long)
				}
				here, there := both(to, back, GaugeBytes)
				if here.err != c.want || there.err != c.want {
					t.Errorf("%s, the way back %v: %v; the other side: %v", name, second, here.err, there.err)
				}
			})
		}
	}
}

// A pause of a good line makes it slower, and never faster: what was held up comes at once when it is over, and its time counts too.
func TestAPauseIsPartOfTheSpeed(t *testing.T) {
	for _, at := range []time.Duration{150, 200, 240, 300, 400, 450} {
		synctest.Test(t, func(t *testing.T) {
			to := newLane(100e6)
			// From then on nothing arrives for 200 ms. What was sent meanwhile is there at the end of them.
			here, there := both(held(to, at*time.Millisecond, (at+200)*time.Millisecond), newLane(100e6), GaugeBytes)
			if got := here.b.To.Rate().Bits; here.err != nil || there.err != nil || got > 102e6 || got < 40e6 {
				t.Errorf("a pause at %d ms: %d bit/s, %v, %v", at, got, here.err, there.err)
			}
		})
	}
}

// held lets nothing of a lane arrive between two times.
func held(l *lane, from, to time.Duration) *lane {
	l.late = func(at time.Duration) time.Duration {
		if at < from || at > to {
			return at
		}
		return to
	}
	return l
}

// Whatever the other side does, each side ends in its time and takes no more than it may.
func TestTheOtherSideOfAGauge(t *testing.T) {
	block := make([]byte, 4+1000)
	binary.BigEndian.PutUint32(block, 1000)
	pour := func(s side) {
		for err := error(nil); err == nil; {
			_, err = s.Write(block)
		}
	}
	for name, c := range map[string]struct {
		does  func(s side)
		here  bool // the side that is tested opens
		want  error
		after time.Duration
	}{
		"it is silent":                {func(side) {}, true, ErrSlow, GaugeTime},
		"it is silent from the start": {func(side) {}, false, ErrSlow, GaugeTime},
		"it gives for ever":           {pour, false, ErrWrong, -1},
		"it says nonsense":            {func(s side) { s.Write(bytes.Repeat([]byte("nonsense"), 100)) }, false, ErrWrong, -1},
		"it takes, and says that it has more": {func(s side) {
			go io.Copy(io.Discard, s)
			time.Sleep(700 * time.Millisecond)
			io.WriteString(s, `{"bytes":999000000,"us":250000,"limited_by":"time"}`+"\n")
		}, true, ErrWrong, -1},
		"it takes, and says a wrong time": {func(s side) {
			go io.Copy(io.Discard, s)
			time.Sleep(700 * time.Millisecond)
			io.WriteString(s, `{"bytes":1000,"us":0,"limited_by":"time"}`+"\n")
		}, true, ErrWrong, -1},
		"it takes, and talks on and on": {func(s side) { go io.Copy(io.Discard, s); io.WriteString(s, strings.Repeat("x", 100_000)) }, true, ErrWrong, -1},
		"it goes":                       {func(s side) { time.Sleep(100 * time.Millisecond); s.cut() }, true, ErrCut, 100 * time.Millisecond},
	} {
		synctest.Test(t, func(t *testing.T) {
			to, back := newLane(940e6), newLane(940e6)
			a, b := side{back, to}, side{to, back}
			go c.does(b)
			began := time.Now()
			f := Gauged
			if c.here {
				f = Gauge
			}
			_, used, err := f(t.Context(), a, a.cut, GaugeBytes)
			took := time.Since(began)
			if !errors.Is(err, c.want) || took > GaugeTime || c.after >= 0 && (took < c.after || took > c.after+50*time.Millisecond) {
				t.Errorf("%s: %v after %s", name, err, took)
			}
			if used > 2*GaugeBytes {
				t.Errorf("%s: %d bytes", name, used)
			}
			a.cut()
		})
	}
	// The one that gives for ever over a line that is faster: it ends with the bytes, not with the time.
	synctest.Test(t, func(t *testing.T) {
		to, back := newLane(8e9), newLane(8e9)
		a, b := side{back, to}, side{to, back}
		go pour(b)
		began := time.Now()
		_, used, err := Gauged(t.Context(), a, a.cut, GaugeBytes)
		if took := time.Since(began); !errors.Is(err, ErrWrong) || used > GaugeBytes+piece || used < GaugeBytes || took > 200*time.Millisecond {
			t.Errorf("%v, %d bytes in %s", err, used, took)
		}
		a.cut()
	})
}

// stuck is stdin and stdout of a program: closing them ends no Read that waits.
type stuck struct{}

func (stuck) Read([]byte) (int, error)    { select {} }
func (stuck) Write(b []byte) (int, error) { select {} }

// The caller can end it at any moment, also when what it reads from cannot be closed.
func TestAGaugeIsStopped(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	time.AfterFunc(20*time.Millisecond, stop)
	cut := make(chan bool, 1)
	began := time.Now()
	_, _, err := Gauge(ctx, stuck{}, func() { cut <- true }, GaugeBytes)
	if took := time.Since(began); !errors.Is(err, ErrCut) || took > time.Second || !<-cut {
		t.Errorf("%v after %s", err, took)
	}
	late, stop := context.WithTimeout(t.Context(), 20*time.Millisecond) // the time of the caller had begun before
	defer stop()
	if _, _, err := Gauged(late, stuck{}, func() {}, GaugeBytes); !errors.Is(err, ErrSlow) {
		t.Error(err)
	}
}

// An ssh with compression must not make a line look faster than it is.
func TestWhatIsSentCannotBeMadeShorter(t *testing.T) {
	b := newBlock()
	if len(b) != 1<<20 || bytes.Equal(b[4:piece], b[piece+4:2*piece]) {
		t.Errorf("%d bytes that repeat", len(b))
	}
	var seen [256]int
	for _, c := range b {
		seen[c]++
	}
	for c, n := range seen {
		if n < 3000 || n > 5300 {
			t.Errorf("the byte %d comes %d times", c, n)
		}
	}
}
