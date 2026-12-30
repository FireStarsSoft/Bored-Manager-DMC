package far

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/door"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/speed"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// narrow is a line of the network that all connections of an agent share. Each way has so many bits in a second, and takes so long.
type narrow struct {
	d        *desk
	up, down lane
	delay    time.Duration
}

type lane struct {
	bits float64
	mu   sync.Mutex
	free time.Time // guarded by mu
	sent int64     // likewise
}

// went is how many bytes it has carried so far.
func (l *lane) went() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sent
}

// turn returns when so many bytes have left.
func (l *lane) turn(n int) time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now := time.Now(); l.free.Before(now) {
		l.free = now
	}
	l.sent += int64(n)
	l.free = l.free.Add(time.Duration(float64(n) * 8 / l.bits * 1e9))
	return l.free
}

func (n *narrow) went() int64 { return n.up.went() + n.down.went() }

func (n *narrow) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	far, err := n.d.port.dial(ctx)
	if err != nil {
		return nil, err
	}
	here, near := net.Pipe()
	pass := func(to, from net.Conn, l *lane) {
		type piece struct {
			b  []byte
			at time.Time
		}
		way := make(chan piece, 64)
		go func() {
			for p := range way {
				time.Sleep(time.Until(p.at))
				to.Write(p.b)
			}
			to.Close()
		}()
		defer close(way)
		for {
			b := make([]byte, 1400)
			k, err := from.Read(b)
			if err != nil {
				return
			}
			at := l.turn(k)
			time.Sleep(time.Until(at))
			way <- piece{b[:k], at.Add(n.delay)}
		}
	}
	go pass(far, near, &n.up)
	go pass(near, far, &n.down)
	return here, nil
}

// measuring is a computer whose agent stands behind this line, and may measure so many bytes in a day.
type measuring struct {
	*desk
	line   *narrow
	perDay int64
	file   string
	way    Way
	news   []string // the lines of the door on the way on which it calls
}

func (d *desk) measuring(up, down float64, delay time.Duration) *measuring {
	m := &measuring{desk: d, line: &narrow{d: d, up: lane{bits: up}, down: lane{bits: down}, delay: delay}, perDay: 10e9, file: filepath.Join(d.TempDir(), "speed.json")}
	m.way = d.way(d.key)
	m.way.dial = m.line.dial
	k := noSSH()
	k.Meter = NewMeter(func() int64 { return m.perDay }, speed.NewDay(m.file))
	m.stand(k)
	return m
}

func (m *measuring) stand(k *Carrier) {
	ctx, stop := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { m.way.Stand(ctx, k, func(string) {}); close(ended) }()
	time.Sleep(time.Second)
	m.Cleanup(func() { stop(); <-ended })
}

// test is the owner. The first answer is a yes when there is a second one.
func (d *desk) test(more string) (a door.Answer) {
	d.Helper()
	c, err := d.owner.dial(d.Context())
	if err != nil {
		d.Fatal(err)
	}
	defer c.Close()
	go io.WriteString(c, `{"want":"speed","machine":"win-2"`+more+"}\n")
	r := json.NewDecoder(c)
	for n := range 2 {
		a = door.Answer{}
		if err := r.Decode(&a); err != nil {
			d.Fatalf("answer %d: %v", n+1, err)
		}
		if !a.OK {
			break
		}
	}
	return a
}

func near(got int64, want float64) bool { return math.Abs(float64(got)-want) < want/10 }

func TestSpeed(t *testing.T) {
	work(t, func(d *desk) {
		m := d.measuring(20e6, 20e6, 12*time.Millisecond)
		began := time.Now()
		a := m.test("")
		r := a.Speed
		if !a.OK || r == nil {
			t.Fatalf("%+v", a)
		}
		if !near(r.To.Bits, 20e6) || !near(r.From.Bits, 20e6) || r.To.LimitedBy != speed.ByTime || r.From.LimitedBy != speed.ByTime {
			t.Errorf("to the agent %+v, from it %+v", r.To, r.From)
		}
		if r.RoundTrip < 24000 || r.RoundTrip > 25000 || r.Machine != "win-2" || r.Format != 1 || r.Streams != 1 || !r.At.Equal(began.Truncate(time.Second)) {
			t.Errorf("%+v", r)
		}
		if took := time.Since(began); took > 18*time.Second {
			t.Errorf("it took %s", took)
		}
		// The count of the agent is no less than what was used up.
		b, _ := os.ReadFile(m.file)
		var used struct{ Bytes int64 }
		if json.Unmarshal(b, &used); used.Bytes < 39e6 || used.Bytes > 45e6 {
			t.Errorf("the agent has written down %s", b)
		}
	})
	work(t, func(d *desk) { // each way is what its name says
		m := d.measuring(5e6, 50e6, 12*time.Millisecond)
		if a := m.test(""); !a.OK || !near(a.Speed.To.Bits, 50e6) || !near(a.Speed.From.Bits, 5e6) {
			t.Errorf("%+v, %+v", a, a.Speed)
		}
	})
}

// The door has its own rest between two, and the agent its own measure for a day.
func TestHowMuchTheAgentAllows(t *testing.T) {
	work(t, func(d *desk) {
		m := d.measuring(200e6, 200e6, time.Millisecond)
		refused := func(why, lacks string) {
			t.Helper()
			before := m.line.went()
			if a := m.test(""); a.OK || a.Why != "win-2 says: "+why || a.Lacks != lacks {
				t.Errorf("%+v, want %q", a, why)
			}
			if sent := m.line.went() - before; sent > 1000 {
				t.Errorf("%d bytes for a no", sent)
			}
		}
		m.perDay = 0
		refused(wire.NoSpeed, door.LacksSpeed)
		m.perDay = 1e9
		for n := range 2 { // 200 MB each way
			if a := m.test(""); !a.OK || !near(a.Speed.From.Bits, 200e6) {
				t.Fatalf("number %d: %+v", n+1, a)
			}
			time.Sleep(time.Minute)
		}
		m.perDay = 950e6 // enough for one way only
		refused(wire.NoMore, door.LacksTime)
		m.perDay = 1.1e9 // now each way gets half of what is left, and both are measured
		if a := m.test(""); !a.OK || a.Speed.To.LimitedBy != speed.ByBytes || !near(a.Speed.To.Bits, 200e6) || a.Speed.From.LimitedBy != speed.ByBytes || !near(a.Speed.From.Bits, 200e6) {
			t.Errorf("the third: %+v, %+v", a, a.Speed)
		}
		if sent := m.line.went(); sent > 1.12e9 {
			t.Errorf("%d bytes were sent", sent)
		}
		time.Sleep(time.Minute)
		refused(wire.NoMore, door.LacksTime)
		time.Sleep(24 * time.Hour)
		if a := m.test(""); !a.OK {
			t.Errorf("the next day: %+v", a)
		}
	})
}

// An agent that does not know the word, and one that knows no such way.
func TestTheAgentIsTooOld(t *testing.T) {
	work(t, func(d *desk) {
		m := &measuring{desk: d, way: d.way(d.key)}
		m.stand(noSSH())
		if a := m.test(""); a.OK || a.Lacks != door.LacksAgent || !strings.HasPrefix(a.Why, "the agent there is too old. win-2 says: this version of dmc-agent does not know what") {
			t.Errorf("%+v", a)
		}
		var all sync.WaitGroup
		NewMeter(func() int64 { return 10e9 }, nil).take(d.Context(), m.way, wire.DoorLine{Do: wire.DoSpeed, Way: "round"}, &all, func(why string) {
			if !strings.HasPrefix(why, wire.NoIdea) {
				t.Errorf("another way: %s", why)
			}
		})
	})
}

// A door that was captured calls again and again, and does not stop when it was measured. The agent measures once at a time, ends each in
// its time, and never gives more than its day has.
func TestADoorThatWantsMore(t *testing.T) {
	work(t, func(d *desk) {
		ofDoor := newKey(t)
		port := newPort()
		calls := make(chan *bufio.ReadWriter, 1)
		var mu sync.Mutex
		var took []time.Duration
		var sizes []int64
		open, most := 0, 0
		go func() {
			for {
				c, err := port.Accept()
				if err != nil {
					return
				}
				go func() {
					defer c.Close()
					s, _, err := ofDoor.Accept(context.Background(), c, nil, true)
					if err != nil {
						return
					}
					r := bufio.NewReader(s)
					line, _ := r.ReadString('\n')
					io.WriteString(s, `{"ok":true,"machine":"win-2"}`+"\n")
					if strings.Contains(line, "stand") {
						calls <- bufio.NewReadWriter(r, bufio.NewWriter(s))
						<-d.Context().Done()
						return
					}
					began := time.Now()
					mu.Lock()
					open++
					most = max(most, open)
					mu.Unlock()
					n := int64(0)
					if strings.Contains(line, "to") && strings.Contains(line, "round") { // it gives for ever
						go io.Copy(io.Discard, r)
						for range 10 {
							s.Write([]byte{0})
						}
						for err := error(nil); err == nil; time.Sleep(10 * time.Millisecond) {
							_, err = s.Write(make([]byte, 16<<10))
						}
					} else { // it takes for ever
						b := make([]byte, 16<<10)
						for err := error(nil); err == nil; time.Sleep(100 * time.Microsecond) {
							var k int
							k, err = r.Read(b)
							n += int64(k)
						}
					}
					mu.Lock()
					open--
					took, sizes = append(took, time.Since(began)), append(sizes, n)
					mu.Unlock()
				}()
			}
		}()
		w := d.way(d.key)
		w.Doors[0] = ofDoor.Fingerprint()
		w.dial = func(ctx context.Context, _, _ string) (net.Conn, error) { return port.dial(ctx) }
		m := &measuring{desk: d, way: w}
		k := noSSH()
		k.Meter = NewMeter(func() int64 { return 1.5e9 }, speed.NewDay(filepath.Join(t.TempDir(), "speed.json")))
		m.stand(k)
		door := <-calls
		call := func(way, token string) {
			fmt.Fprintf(door, `{"do":"speed","way":%q,"token":%q}`+"\n", way, token)
			door.Flush()
		}
		no := make(chan string, 100)
		go func() {
			for {
				line, err := door.ReadString('\n')
				if err != nil {
					return
				}
				if strings.Contains(line, `"no"`) {
					no <- line
				}
			}
		}()
		for range 5 {
			call("to", "round")
		}
		time.Sleep(20 * time.Second)
		if len(no) != 4 || !strings.Contains(<-no, noTwo) {
			t.Errorf("%d refusals", len(no)+1)
		}
		for range 5 {
			call("from", "take")
			time.Sleep(20 * time.Second)
		}
		mu.Lock()
		defer mu.Unlock()
		all := int64(0)
		for i := range took {
			if took[i] > speed.Time+time.Second/10 {
				t.Errorf("number %d ended after %s", i, took[i])
			}
			all += sizes[i]
		}
		if most != 1 || len(took) < 3 || all > 1.6e9 {
			t.Errorf("%d at once, %d in all, %d bytes, %s", most, len(took), all, took)
		}
		port.Close()
		synctest.Wait()
	})
}
