package speed

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// end is one end of a connection that is only pipes, one for each way, so that each side can end its half.
type end struct {
	net.Conn // from which it reads
	out      net.Conn
	closed   *time.Time

	mu   sync.Mutex
	rate float64 // bytes in a second that this side can send; 0: no limit. Guarded by mu
}

func ends(rate float64) (a, b *end) {
	r1, w1 := net.Pipe()
	r2, w2 := net.Pipe()
	return &end{Conn: r1, out: w2, rate: rate, closed: new(time.Time)}, &end{Conn: r2, out: w1, rate: rate, closed: new(time.Time)}
}

// sends changes the rate from now on.
func (e *end) sends(rate float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.rate = rate
}

func (e *end) Write(b []byte) (n int, err error) {
	for n < len(b) {
		part := b[n:min(n+1000, len(b))]
		e.mu.Lock()
		rate := e.rate
		e.mu.Unlock()
		if rate > 0 {
			time.Sleep(time.Duration(float64(len(part)) / rate * 1e9))
		}
		k, err := e.out.Write(part)
		if n += k; err != nil {
			return n, err
		}
	}
	return n, nil
}

func (e *end) SetReadDeadline(t time.Time) error { return e.Conn.SetReadDeadline(t) }
func (e *end) SetDeadline(t time.Time) error {
	return errors.Join(e.Conn.SetReadDeadline(t), e.out.SetWriteDeadline(t))
}
func (e *end) CloseWrite() error { return e.out.Close() }
func (e *end) NetConn() net.Conn { return e }
func (e *end) Close() error {
	if e.closed.IsZero() {
		*e.closed = time.Now()
	}
	return errors.Join(e.Conn.Close(), e.out.Close())
}

func near(got int64, want float64) bool { return math.Abs(float64(got)-want) < want/10 }

func TestOneWay(t *testing.T) {
	for _, c := range []struct {
		name string
		rate float64 // bytes in a second
		most int64
		by   string
		took time.Duration
	}{
		{"20 Mbit/s", 2.5e6, Bytes, ByTime, 8 * time.Second},
		{"1 Gbit/s, less what the headers take", 118e6, Bytes, ByTime, 8 * time.Second},
		{"10 Gbit/s", 1.25e9, Bytes, ByBytes, 800 * time.Millisecond},
		{"less is allowed than there is time for", 2.5e6, 10e6, ByBytes, 4 * time.Second},
	} {
		synctest.Test(t, func(t *testing.T) {
			a, b := ends(c.rate)
			type gave struct {
				n    Count
				sent int64
				err  error
			}
			there := make(chan gave, 1)
			began := time.Now()
			go func() {
				n, sent, err := Give(a, c.most)
				a.Close()
				there <- gave{n, sent, err}
			}()
			n, got, err := Take(b, c.most)
			b.Close()
			g := <-there
			if err != nil || g.err != nil || g.n != n || n.LimitedBy != c.by || !near(n.Rate().Bits, c.rate*8) {
				t.Errorf("%s: %+v, %v; the other side has heard %+v, %v", c.name, n.Rate(), err, g.n, g.err)
			}
			if got > c.most || got > g.sent || g.sent > c.most || n.Bytes >= got {
				t.Errorf("%s: %d sent, %d came, %d counted", c.name, g.sent, got, n.Bytes)
			}
			if took := time.Since(began); took < c.took-c.took/20 || took > c.took+c.took/20 {
				t.Errorf("%s: it took %s", c.name, took)
			}
		})
	}
}

// The side that gives may have less left for its day than the other one would take.
func TestLessIsGiven(t *testing.T) {
	for most, want := range map[int64]error{10e6: nil, 4e6: errEnded} { // of the second nothing is left when the counting begins
		synctest.Test(t, func(t *testing.T) {
			a, b := ends(2.5e6)
			ended := make(chan error, 1)
			go func() { _, _, err := Give(a, most); a.Close(); ended <- err }()
			n, _, err := Take(b, Bytes)
			b.Close()
			if other := <-ended; err != want || (other == nil) != (want == nil) || err == nil && (n.LimitedBy != ByBytes || !near(n.Rate().Bits, 20e6)) {
				t.Errorf("%d bytes: %+v, %v; the other side: %v", most, n, err, other)
			}
		})
	}
}

// The first two seconds of a line are slower than the rest, and do not count.
func TestTheBeginningIsLeftOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := ends(1e5)
		time.AfterFunc(1900*time.Millisecond, func() { a.sends(2e6) })
		go func() { Give(a, Bytes); a.Close() }()
		if n, _, err := Take(b, Bytes); err != nil || !near(n.Rate().Bits, 16e6) || n.Micros != 6e6 {
			t.Errorf("%+v, %v", n, err)
		}
		b.Close()
	})
}

// zeros gives for ever.
type zeros struct{}

func (zeros) Read(b []byte) (int, error) { return len(b), nil }

// Whatever the other side does, a way is over in its time.
func TestTheOtherSideDoesNotStop(t *testing.T) {
	for _, c := range []struct {
		name  string
		does  func(a *end)
		this  func(b *end) error
		err   error
		after time.Duration
	}{
		{"it gives on and on", func(a *end) { go io.Copy(io.Discard, a.Conn); io.Copy(a, zeros{}) },
			func(b *end) error { _, _, err := Take(b, Bytes); return err }, nil, Time},
		{"it gives more than may be", func(a *end) { a.sends(0); go io.Copy(io.Discard, a.Conn); io.Copy(a, zeros{}) },
			func(b *end) error {
				_, got, err := Take(b, 1e7)
				if got > 1e7+1 {
					t.Errorf("%d bytes were taken", got)
				}
				return err
			}, errSilent, 0}, // no time has passed on this clock
		// Whoever closes while something is on its way can lose the line that was sent last. So Take gives it time.
		{"it gives on when no more may be taken", func(a *end) { go io.Copy(io.Discard, a.Conn); io.Copy(a, zeros{}) },
			func(b *end) error { _, _, err := Take(b, 1e7); return err }, nil, 4*time.Second + linger},
		{"it says nothing", func(a *end) { io.Copy(io.Discard, a.Conn) },
			func(b *end) error { _, _, err := Give(b, Bytes); return err }, errLate, Time},
		{"it takes nothing", func(a *end) {},
			func(b *end) error { _, _, err := Give(b, Bytes); return err }, errLate, Time},
		{"it gives nothing", func(a *end) { io.Copy(io.Discard, a.Conn) },
			func(b *end) error { _, _, err := Take(b, Bytes); return err }, errSilent, skip + counts},
		{"it goes at once", func(a *end) { a.Close() },
			func(b *end) error { _, _, err := Take(b, Bytes); return err }, errEnded, 0},
		{"it goes in place of a line", func(a *end) { io.CopyN(io.Discard, a.Conn, 1e6); a.Close() },
			func(b *end) error { _, _, err := Give(b, Bytes); return err }, errEnded, 400 * time.Millisecond},
		{"it does not answer", func(a *end) { io.Copy(io.Discard, a.Conn) },
			func(b *end) error { _, err := Ask(b); return cause(err) }, errors.New("i/o timeout"), tripsTime},
		{"it does not ask", func(a *end) {}, func(b *end) error { return Echo(b) }, errors.New("i/o timeout"), tripsTime},
	} {
		synctest.Test(t, func(t *testing.T) {
			a, b := ends(2.5e6)
			ended := make(chan struct{})
			go func() { c.does(a); close(ended) }()
			began := time.Now()
			err := c.this(b)
			took := time.Since(began)
			if b.Close(); took != c.after && (took < c.after-50*time.Millisecond || took > c.after+50*time.Millisecond) {
				t.Errorf("%s: it ended after %s", c.name, took)
			}
			if err != c.err && (err == nil || c.err == nil || err.Error() != c.err.Error()) {
				t.Errorf("%s: %v, want %v", c.name, err, c.err)
			}
			a.Close()
			<-ended
		})
	}
}

func cause(err error) error {
	if e := errors.Unwrap(err); e != nil {
		return e
	}
	return err
}

// What the other side says is used only when it can be right.
func TestWhatTheOtherSideSays(t *testing.T) {
	for line, ok := range map[string]bool{
		`{"bytes":1000,"us":6000000,"limited_by":"time","later":1}`: true,
		`{"bytes":1000,"us":1,"limited_by":"bytes"}`:                true,
		`{"bytes":0,"us":6000000,"limited_by":"time"}`:              false,
		`{"bytes":-1,"us":6000000,"limited_by":"time"}`:             false,
		`{"bytes":2000000000,"us":6000000,"limited_by":"time"}`:     false, // that was not sent
		`{"bytes":1000,"us":0,"limited_by":"time"}`:                 false,
		`{"bytes":1000,"us":14000000,"limited_by":"time"}`:          false,
		`{"bytes":1000,"us":6000000,"limited_by":"\u001b[31m"}`:     false,
		`{}`: false, `nonsense`: false, strings.Repeat("x", 300): false,
	} {
		synctest.Test(t, func(t *testing.T) {
			a, b := ends(0)
			go func() {
				io.CopyN(io.Discard, a.Conn, 1e6)
				go io.Copy(io.Discard, a.Conn)
				io.WriteString(a, line+"\n")
			}()
			if n, _, err := Give(b, Bytes); (err == nil) != ok || !ok && err != errWrong {
				t.Errorf("%.40s: %+v, %v", line, n, err)
			}
			b.Close()
			a.Close()
		})
	}
}

func TestRoundTrip(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := ends(0)
		go func() {
			one := make([]byte, 1)
			for _, ms := range []int{900, 20, 21, 22, 23, 25, 26, 27, 28, 500} {
				io.ReadFull(a, one)
				time.Sleep(time.Duration(ms) * time.Millisecond)
				a.Write(one)
			}
		}()
		if d, err := Ask(b); err != nil || d != 25500*time.Microsecond {
			t.Errorf("%s, %v", d, err)
		}
		done := make(chan error, 1)
		go func() { done <- Echo(a) }()
		if d, err := Ask(b); err != nil || d != 0 {
			t.Errorf("%s, %v", d, err)
		}
		if err := <-done; err != nil {
			t.Error(err)
		}
		a.Close()
		b.Close()
	})
}

func TestTheFormOfAResult(t *testing.T) {
	at := time.Date(2026, 12, 29, 10, 20, 30, 0, time.UTC)
	r := Result{Format: Format, Machine: "win-2", At: at, RoundTrip: 24000, Streams: 1,
		To: Count{69825000, 6000000, ByTime}.Rate(), From: Count{750000000, 2400000, ByBytes}.Rate()}
	const want = `{"format":1,"machine":"win-2","at":"2026-12-29T10:20:30Z","round_trip_us":24000,"streams":1,` +
		`"to_agent":{"bits_per_s":93100000,"bytes":69825000,"us":6000000,"limited_by":"time"},` +
		`"from_agent":{"bits_per_s":2500000000,"bytes":750000000,"us":2400000,"limited_by":"bytes"}}`
	if b, err := json.Marshal(r); err != nil || string(b) != want {
		t.Errorf("%v\ngot  %s\nwant %s", err, b, want)
	}
}
