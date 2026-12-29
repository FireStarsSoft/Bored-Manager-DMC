package run

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// gauging is a desk that lets a command measure, and hears what came of it.
type gauging struct {
	desk
	may   wire.Answer
	slow  time.Duration // until it says that
	heard []wire.Gauged
	asked []wire.Gauge
}

func (d *gauging) on(n int, kind string, body any) (wire.Answer, error) {
	b, _ := json.Marshal(body)
	switch kind {
	case wire.KindSubmit: // the seat is there at once
		d.desk.on(n, kind, body)
		return d.desk.on(n, wire.KindWait, wire.Wait{})
	case wire.KindGauge:
		var g wire.Gauge
		json.Unmarshal(b, &g)
		d.asked = append(d.asked, g)
		time.Sleep(d.slow)
		return d.may, nil
	case wire.KindGauged:
		var g wire.Gauged
		json.Unmarshal(b, &g)
		d.heard = append(d.heard, g)
		return wire.Answer{}, nil
	}
	return d.desk.on(n, kind, body)
}

// measures is an Options.Gauge that takes so long, or until it is cut.
func measures(long time.Duration, to, back int64, err error) func(context.Context, wire.Seat, string) (int64, int64, error) {
	return func(ctx context.Context, s wire.Seat, there string) (int64, int64, error) {
		if s.SSH != "linux-1" || there != wire.ThereAgent {
			return 0, 0, errors.New("called with something else")
		}
		select {
		case <-time.After(long):
			return to, back, err
		case <-ctx.Done():
			return 0, 0, errors.New("the line was cut")
		}
	}
}

func TestTheWayIsMeasuredBeforeTheWork(t *testing.T) {
	const good = "DMC_RESULT id=j143 started=yes state=released exit=7 code=0 asked=8/6g"
	yes := wire.Answer{There: wire.ThereAgent, To: "win-1"}
	for name, c := range map[string]struct {
		may         wire.Answer
		slow        time.Duration
		gauge       func(context.Context, wire.Seat, string) (int64, int64, error)
		during      func(t *testing.T, f *fake)
		begins      time.Duration
		says        string // on stderr
		heard, sent string
	}{
		"it is measured": {may: yes, gauge: measures(2*time.Second, 172e6, 168e6, nil), begins: 2 * time.Second,
			says: "dmc: win-2 to win-1: 170 Mbit/s, back 170\n", heard: `[{"to":"win-1","bits_per_s":172000000,"back_bits_per_s":168000000}]`, sent: "submit gauge gauged hold done"},
		"the agent there comes first": {may: yes, slow: 2 * time.Second, gauge: measures(time.Second, 5e6, 6e6, nil), begins: 3 * time.Second,
			says: "win-2 to win-1: 5.0 Mbit/s, back 6.0\n", heard: `[{"to":"win-1","bits_per_s":5000000,"back_bits_per_s":6000000}]`, sent: "submit gauge gauged hold done"},
		"not now":                          {may: wire.Answer{Code: 75, Reason: "less than half an hour ago"}, gauge: measures(0, 1, 1, nil), heard: "null", sent: "submit gauge hold done"},
		"a controller that knows nothing":  {may: wire.Answer{Code: 2, Reason: "what is gauge"}, gauge: measures(0, 1, 1, nil), heard: "null", sent: "submit gauge hold done"},
		"a controller with nothing to say": {may: yes, slow: time.Minute, gauge: measures(0, 1, 1, nil), begins: 5 * time.Second, heard: "null", sent: "submit gauge hold done"},
		"it fails": {may: yes, gauge: measures(time.Second, 0, 0, errors.New("ssh does not get there")), begins: time.Second,
			says: "win-2 to win-1: not measured, ssh does not get there\n", heard: `[{"to":"win-1","why":"ssh does not get there"}]`, sent: "submit gauge gauged hold done"},
		"it hangs": {may: yes, slow: time.Second, gauge: measures(time.Hour, 0, 0, nil), begins: 5 * time.Second,
			says: "win-2 to win-1: not measured, it took too long\n", heard: `[{"to":"win-1","why":"it took too long"}]`},
		"it does not even end when it is told to": {may: yes, gauge: func(context.Context, wire.Seat, string) (int64, int64, error) {
			time.Sleep(time.Minute)
			return 0, 0, nil
		},
			begins: 5 * time.Second, says: "it took too long\n", heard: `[{"to":"win-1","why":"it took too long"}]`},
		"another job needs the computer": {may: yes, gauge: measures(time.Hour, 0, 0, nil), begins: time.Second,
			during: func(t *testing.T, f *fake) { time.Sleep(time.Second); f.push(t, wire.KindGaugeStop, struct{}{}) },
			heard:  `[{"to":"win-1","why":"the line was cut"}]`, sent: "submit gauge gauged hold done"},
		"another job needs it before the yes is here": {may: yes, slow: time.Second, gauge: measures(time.Second, 1, 1, nil), begins: time.Second,
			during: func(t *testing.T, f *fake) {
				time.Sleep(500 * time.Millisecond)
				f.push(t, wire.KindGaugeStop, struct{}{})
			},
			heard: `[{"why":"it took too long"}]`, sent: "submit gauge gauged hold done"},
		"the yes comes when the work has begun": {may: yes, slow: 6 * time.Second, gauge: measures(0, 1, 1, nil), begins: 5 * time.Second,
			during: func(t *testing.T, f *fake) { time.Sleep(7 * time.Second); f.push(t, wire.KindGaugeStop, struct{}{}) },
			heard:  `[{"why":"it took too long"}]`},
	} {
		t.Run(name, func(t *testing.T) {
			d := &gauging{may: c.may, slow: c.slow}
			w := &work{lasts: 10 * time.Second, exit: 7}
			var during func(*fake)
			if c.during != nil {
				during = func(f *fake) { c.during(t, f) }
			}
			got, f := run(t, Options{Submit: submit, Most: -1, Child: w, Gauge: c.gauge, From: "win-2"}, d.on, during)
			check(t, got, 7, good)
			if took := got.took - w.lasts; took != c.begins {
				t.Errorf("the work has begun after %s, want %s", took, c.begins)
			}
			if b, _ := json.Marshal(d.heard); string(b) != c.heard {
				t.Errorf("the controller hears %s, want %s", b, c.heard)
			}
			if c.sent != "" && f.kinds() != c.sent {
				t.Errorf("it was asked %q", f.kinds())
			}
			if len(d.asked) != 1 || d.asked[0] != (wire.Gauge{Job: "j143"}) {
				t.Errorf("%+v", d.asked)
			}
			if !strings.Contains(got.errs, c.says) || c.says == "" && strings.Contains(got.errs, "win-2 to") {
				t.Errorf("%s", got.errs)
			}
			for _, e := range w.env {
				if strings.Contains(e, "172") || strings.Contains(strings.ToUpper(e), "SPEED") {
					t.Errorf("the work gets %s", e)
				}
			}
		})
	}
}

func TestNothingIsMeasuredForOthers(t *testing.T) {
	never := func(context.Context, wire.Seat, string) (int64, int64, error) {
		t.Error("it is measured")
		return 0, 0, nil
	}
	// A step in a seat: the work of that one may already run.
	d := &gauging{}
	run(t, Options{Lease: "j143", Child: &work{}, Gauge: never}, d.on, nil)
	// A seat whose alias would be an option of ssh.
	seat := seat
	seat.SSH = "-oProxyCommand=calc"
	e := &gauging{}
	w := &work{}
	got, _ := run(t, Options{Submit: submit, Most: -1, Child: w, Gauge: never}, func(n int, kind string, body any) (wire.Answer, error) {
		a, err := e.on(n, kind, body)
		if a.Seat != nil {
			a.Seat = &seat
		}
		return a, err
	}, nil)
	if check(t, got, 125, "DMC_RESULT id=j143 started=no state=released exit=none code=69 asked=8/6g"); w.began || !e.left {
		t.Errorf("the work has begun: %v, the seat was given back: %v", w.began, e.left)
	}
	if len(d.asked)+len(e.asked) > 0 {
		t.Errorf("%+v %+v", d.asked, e.asked)
	}
}

// Ctrl+C in the middle: what measures is ended first, and then the seat is given back.
func TestASignalWhileItIsMeasured(t *testing.T) {
	d := &gauging{may: wire.Answer{There: wire.ThereAgent, To: "win-1"}}
	w := &work{}
	ended := false
	got, _ := run(t, Options{Submit: submit, Most: -1, Child: w, Gauge: func(ctx context.Context, _ wire.Seat, _ string) (int64, int64, error) {
		<-ctx.Done()
		time.Sleep(100 * time.Millisecond) // as long as a killed ssh takes
		ended = !d.left
		return 0, 0, errors.New("the line was cut")
	}}, d.on, func(f *fake) { time.Sleep(time.Second); f.stop <- os.Interrupt })
	check(t, got, 125, "DMC_RESULT id=j143 started=no state=released exit=none code=4 asked=8/6g")
	if w.began || !d.left || !ended || got.took > 1200*time.Millisecond {
		t.Errorf("began %v, given back %v, after the end of ssh %v, after %s", w.began, d.left, ended, got.took)
	}
	if len(d.heard) != 1 || d.heard[0] != (wire.Gauged{To: "win-1"}) { // without a reason: the line has not failed
		t.Errorf("the controller hears %+v", d.heard)
	}
}
