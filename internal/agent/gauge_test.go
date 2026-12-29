package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/read"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// scale measures nothing, and writes down when it was asked to.
type scale struct {
	Gauge
	mu     sync.Mutex // guards all below
	begins []time.Time
	keys   []string
	takes  time.Duration
	fails  error
}

func newScale() *scale {
	s := &scale{takes: time.Second}
	s.Measure = func(ctx context.Context, key string) (int64, int64, error) {
		s.mu.Lock()
		s.begins, s.keys = append(s.begins, time.Now()), append(s.keys, key)
		takes, fails := s.takes, s.fails
		s.mu.Unlock()
		select {
		case <-time.After(takes):
			return 236e6, 948e6, fails
		case <-ctx.Done():
			return 0, 0, errors.New("the line was cut")
		}
	}
	return s
}

func (s *scale) count() int {
	synctest.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.begins)
}

// yes is a controller that always lets the agent measure.
func yes(kind string, _ any) (wire.Answer, error) {
	if kind == wire.KindGauge {
		return wire.Answer{Key: "k1"}, nil
	}
	return wire.Answer{Took: 1}, nil
}

func gaugeBubble(t *testing.T, f func(t *testing.T, d *desk, s *scale)) {
	t.Helper()
	s := newScale()
	inBubbleWith(t, func(o *Options) { o.Gauge = &s.Gauge }, func(t *testing.T, d *desk) {
		d.link.answer = yes
		f(t, d, s)
	})
}

func TestWhenAnAgentMeasures(t *testing.T) {
	gaugeBubble(t, func(t *testing.T, d *desk, s *scale) {
		d.start()
		pass(1) // the first report
		if got := said[wire.Gauged](d.link, wire.KindGauged); len(got) != 0 {
			t.Errorf("it knows nothing yet, and says %+v", got)
		}
		time.Sleep(9 * time.Second)
		if s.count() != 0 {
			t.Fatal("too soon")
		}
		time.Sleep(6 * time.Second)
		if s.count() != 1 || s.keys[0] != "k1" {
			t.Fatalf("%d times", s.count())
		}
		time.Sleep(time.Second)
		synctest.Wait()
		got := said[wire.Gauged](d.link, wire.KindGauged)
		if len(got) != 1 || got[0].Bits != 236e6 || got[0].Back != 948e6 || got[0].Why != "" || got[0].Ago > 1000 {
			t.Errorf("%+v", got)
		}
		began := s.begins[0]
		time.Sleep(time.Until(began.Add(3*time.Hour + 59*time.Minute)))
		if s.count() != 1 {
			t.Errorf("again after less than four hours")
		}
		time.Sleep(2 * time.Minute)
		if s.count() != 2 {
			t.Errorf("not again after four hours")
		}
	})
}

// A new connection does not measure again. It hears what was found, and how old that is.
func TestANewConnection(t *testing.T) {
	gaugeBubble(t, func(t *testing.T, d *desk, s *scale) {
		d.start()
		time.Sleep(time.Minute)
		said[wire.Gauged](d.link, wire.KindGauged)
		time.Sleep(2 * time.Hour)
		d.link.connect(linux1)
		d.link.seats()
		pass(20)
		got := said[wire.Gauged](d.link, wire.KindGauged)
		if s.count() != 1 || len(got) != 1 || got[0].Bits != 236e6 || got[0].Ago < (2*time.Hour).Milliseconds() || got[0].Ago > (2*time.Hour+time.Minute).Milliseconds() {
			t.Errorf("%d times, %+v", s.count(), got)
		}
	})
}

// The clock that Go measures with stands still on Linux while the computer sleeps. A speed grows old all the same.
func TestTheComputerHasSlept(t *testing.T) {
	gaugeBubble(t, func(t *testing.T, d *desk, s *scale) {
		d.start()
		time.Sleep(40 * time.Minute)
		said[wire.Gauged](d.link, wire.KindGauged)
		if s.count() != 1 {
			t.Fatalf("%d times", s.count())
		}
		s.Gauge.mu.Lock()
		s.wall = s.wall.Add(-10 * time.Hour) // as after ten hours of sleep: only the clock on the wall has gone on
		s.Gauge.mu.Unlock()
		if _, _, at, _ := s.Last(); time.Since(at) < 10*time.Hour {
			t.Errorf("it was measured at %s, and now it is %s", at, time.Now())
		}
		if g, _ := s.said(); g.Ago < (10 * time.Hour).Milliseconds() {
			t.Errorf("it says that this was %d ms ago", g.Ago)
		}
		time.Sleep(10 * time.Second)
		if s.count() != 2 {
			t.Error("it is not measured again")
		}
		// Somebody sets the clock back. That makes nothing newer.
		time.Sleep(time.Hour)
		s.Gauge.mu.Lock()
		s.wall = s.wall.Add(5 * time.Hour)
		s.Gauge.mu.Unlock()
		if g, _ := s.said(); g.Ago < (time.Hour - time.Minute).Milliseconds() {
			t.Errorf("it says that this was %d ms ago", g.Ago)
		}
	})
}

func TestAfterAFailure(t *testing.T) {
	gaugeBubble(t, func(t *testing.T, d *desk, s *scale) {
		d.start()
		time.Sleep(time.Minute)
		s.fails = errors.New("the line stood still")
		time.Sleep(4 * time.Hour)
		got := said[wire.Gauged](d.link, wire.KindGauged)
		if s.count() != 2 || len(got) != 2 || got[1].Why != "the line stood still" || got[1].Bits != 236e6 || got[1].Ago < (3*time.Hour).Milliseconds() {
			t.Errorf("the numbers from before stay, with their age: %+v", got)
		}
		time.Sleep(time.Until(s.begins[1].Add(29*time.Minute + 50*time.Second)))
		if s.count() != 2 {
			t.Error("again after less than half an hour")
		}
		s.fails = nil
		time.Sleep(20 * time.Second)
		if got := said[wire.Gauged](d.link, wire.KindGauged); s.count() != 3 || len(got) != 1 || got[0].Why != "" || got[0].Ago > 1000 {
			t.Errorf("after half an hour: %d times, %+v", s.count(), got)
		}
	})
}

func TestTheControllerSaysNotNow(t *testing.T) {
	gaugeBubble(t, func(t *testing.T, d *desk, s *scale) {
		var asked []time.Time
		d.link.answer = func(kind string, _ any) (wire.Answer, error) {
			if kind == wire.KindGauge {
				asked = append(asked, time.Now())
				return wire.Answer{Code: 75, Reason: "j1 has a seat"}, nil
			}
			return wire.Answer{}, nil
		}
		d.start()
		time.Sleep(21 * time.Minute)
		synctest.Wait()
		if s.count() != 0 || len(asked) != 5 {
			t.Fatalf("%d times, asked at %v", s.count(), asked)
		}
		for i := range asked[1:] {
			if d := asked[i+1].Sub(asked[i]); d < 5*time.Minute || d > 5*time.Minute+6*time.Second {
				t.Errorf("asked again after %s", d)
			}
		}
	})
	// An older controller does not know the kind. It is asked once in each connection.
	gaugeBubble(t, func(t *testing.T, d *desk, s *scale) {
		n := 0
		d.link.answer = func(kind string, _ any) (wire.Answer, error) {
			if kind == wire.KindGauge || kind == wire.KindGauged {
				n++
				var a wire.Answer // as 0.3.1 says it
				err := json.Unmarshal([]byte(`{"code":2,"reason":"the role agent may not send \"`+kind+`\", or this controller does not know it"}`), &a)
				return a, err
			}
			return wire.Answer{}, nil
		}
		d.start(wire.Watch{ID: "j1", Machine: "linux-1", Gauge: true})
		time.Sleep(10 * time.Hour)
		synctest.Wait()
		if n != 1 {
			t.Errorf("asked %d times", n)
		}
		said[wire.Report](d.link, wire.KindReport)
		time.Sleep(time.Minute)
		synctest.Wait()
		if reports := len(said[wire.Report](d.link, wire.KindReport)); reports < 11 {
			t.Errorf("only %d reports in a minute after that", reports)
		}
		d.link.connect(linux1)
		d.link.seats()
		time.Sleep(time.Hour)
		synctest.Wait()
		if n != 2 || s.count() != 0 {
			t.Errorf("asked %d times", n)
		}
	})
}

// A job waits for the line: the agent asks at once, unless it has tried less than half an hour ago. Then it says so.
func TestAJobWaits(t *testing.T) {
	gaugeBubble(t, func(t *testing.T, d *desk, s *scale) {
		d.start()
		time.Sleep(time.Minute)
		mark := wire.Watch{ID: "j1", Machine: "linux-1", Given: view.Amount{CPU: 1}, Gauge: true}
		said[wire.Gauged](d.link, wire.KindGauged)
		d.link.seats(mark)
		time.Sleep(100 * time.Millisecond)
		if got := said[wire.Gauged](d.link, wire.KindGauged); s.count() != 1 || len(got) != 1 || got[0].Bits == 0 {
			t.Errorf("less than half an hour: %d times, %+v", s.count(), got)
		}
		d.link.seats() // it has ended
		time.Sleep(30 * time.Minute)
		d.link.seats(mark)
		if s.count() != 2 {
			t.Errorf("after half an hour: %d times", s.count())
		}
		d.link.seats(mark, wire.Watch{ID: "j2", Machine: "linux-1"}) // the same mark
		time.Sleep(time.Minute)
		if got := said[wire.Gauged](d.link, wire.KindGauged); len(got) != 1 {
			t.Errorf("%+v", got)
		}
	})
}

// While it measures, the readings go on.
func TestReportsWhileItMeasures(t *testing.T) {
	gaugeBubble(t, func(t *testing.T, d *desk, s *scale) {
		s.takes = 30 * time.Second
		d.start()
		time.Sleep(20 * time.Second)
		if s.count() != 1 {
			t.Fatal("it does not measure")
		}
		said[wire.Report](d.link, wire.KindReport)
		time.Sleep(20 * time.Second)
		synctest.Wait()
		if n := len(said[wire.Report](d.link, wire.KindReport)); n < 3 {
			t.Errorf("%d reports", n)
		}
	})
}

// An agent that cannot measure says why, and asks for nothing.
func TestAnAgentThatCannotMeasure(t *testing.T) {
	gaugeBubble(t, func(t *testing.T, d *desk, s *scale) {
		why := "speed_gb_per_day is 0"
		s.Ready = func() string { return why }
		d.start(wire.Watch{ID: "j1", Machine: "linux-1", Gauge: true})
		time.Sleep(time.Hour)
		got := said[wire.Gauged](d.link, wire.KindGauged)
		if s.count() != 0 || len(said[wire.Gauge](d.link, wire.KindGauge)) != 0 || len(got) == 0 || got[0].Why != why || got[0].Bits != 0 {
			t.Errorf("%d times, %+v", s.count(), got)
		}
		why = ""
		time.Sleep(time.Minute)
		if s.count() != 1 {
			t.Error("it can now, and does not")
		}
	})
}

// The agent keeps its own limit, whatever a controller says that somebody has captured. It counts from the begin, so a measurement that is
// cut gives no other one; and it outlives an agent that the controller did not want.
func TestTheMostInADay(t *testing.T) {
	for name, captured := range map[string]bool{"always yes": false, "yes, then a cut, and now and then it refuses the agent": true} {
		s := newScale()
		var told int
		if captured {
			s.fails, s.takes = errors.New("the line was cut"), 400*time.Millisecond
		}
		synctest.Test(t, func(t *testing.T) {
			ends := time.Now().Add(24 * time.Hour)
			for n := 0; time.Now().Before(ends); n++ {
				ctx, stop := context.WithDeadline(context.Background(), ends)
				l := &fakeLink{up: make(chan wire.Welcome, 1), lines: make(chan wire.Line), answer: yes}
				over := make(chan struct{})
				go func() {
					defer close(over)
					Run(ctx, Options{Link: l, Gauge: &s.Gauge, Computer: func() wire.Computer { return wire.Computer{} },
						Open: func(wire.Watched) (read.Reader, error) { return &fakeReader{}, nil }})
				}()
				l.connect(wire.Watched{Name: "linux-1", Kind: view.KindLinux})
				l.seats()
				again := time.NewTicker(time.Minute) // a new seat with the mark each minute
				for i := 0; ; i++ {
					select {
					case <-again.C:
						select {
						case l.lines <- seatsLine(fmt.Sprint("j", i)):
							told++
						case <-over:
						}
					case <-over:
					}
					if captured && i%47 == 46 {
						select {
						case l.lines <- wire.Line{Kind: wire.KindBye, Body: []byte(`{"again":false,"reason":"no"}`)}:
						case <-over:
						}
					}
					if isClosed(over) {
						break
					}
				}
				again.Stop()
				stop()
				if captured {
					time.Sleep(10 * time.Minute) // as package host does
				}
			}
		})
		if n := len(s.begins); n > 48 || n < 24 || told < 500 {
			t.Errorf("%s: %d times, with %d jobs", name, n, told)
		}
		for i := range s.begins[1:] {
			if d := s.begins[i+1].Sub(s.begins[i]); d < 30*time.Minute {
				t.Errorf("%s: again after %s", name, d)
			}
		}
	}
}

func isClosed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	case <-time.After(time.Second):
		return false
	}
}

func seatsLine(id string) wire.Line {
	return wire.Line{Kind: wire.KindSeats, Body: []byte(`{"seats":[{"id":"` + id + `","machine":"linux-1","gauge":true}]}`)}
}

// The end of the agent ends a measurement, and nothing of it stays behind.
func TestTheEndOfAnAgentThatMeasures(t *testing.T) {
	begun, over := false, false
	g := &Gauge{Measure: func(ctx context.Context, _ string) (int64, int64, error) {
		begun = true
		<-ctx.Done()
		time.Sleep(time.Second)
		over = true
		return 0, 0, errors.New("the line was cut")
	}}
	inBubbleWith(t, func(o *Options) { o.Gauge = g }, func(t *testing.T, d *desk) {
		d.link.answer = yes
		d.start()
		time.Sleep(20 * time.Second)
		synctest.Wait()
		if !begun {
			t.Fatal("it does not measure")
		}
		d.stop()
		if err := <-d.end; err != nil || !over {
			t.Errorf("%v; the measurement has ended before the agent: %v", err, over)
		}
	})
	if to, _, _, why := g.Last(); to != 0 || why != "" {
		t.Errorf("that says nothing about the line: %d, %q", to, why)
	}
}
