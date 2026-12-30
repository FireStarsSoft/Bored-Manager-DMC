package link

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/speed"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

var linux1 = wire.Gate{Role: wire.Agent, Machine: "linux-1"}

// pair is stdin and stdout of a gateway as the connection of an agent.
type pair struct {
	io.Reader
	io.WriteCloser
}

// slowly lets some 200 Mbit/s through, each way.
type slowly struct{ pair }

func (s slowly) Read(b []byte) (int, error) {
	n, err := s.pair.Read(b)
	time.Sleep(time.Duration(n) * 40)
	return n, err
}

func (s slowly) Write(b []byte) (int, error) {
	time.Sleep(time.Duration(len(b)) * 40)
	return s.pair.Write(b)
}

// line reads one from the gateway, as the controller.
func (w *gateway) line(t *testing.T, into any) (kind string) {
	t.Helper()
	w.controller.SetReadDeadline(time.Now().Add(10 * time.Second))
	b, err := w.said.ReadBytes('\n')
	var l wire.Line
	if err != nil || json.Unmarshal(b, &l) != nil {
		t.Fatalf("%q, %v", b, err)
	}
	if into != nil {
		if err := json.Unmarshal(l.Body, into); err != nil {
			t.Fatal(err)
		}
	}
	return l.Kind
}

type gauge struct {
	b    speed.Both
	used int64
	err  error
	took time.Duration
}

// gauging is a gateway, and an agent that measures through it. The test is the controller.
func gauging(t *testing.T, key string) (*gateway, chan gauge) {
	t.Helper()
	w := openGateway(t, t.Context(), linux1, "")
	out := make(chan gauge, 1)
	go func() {
		began := time.Now()
		b, used, err := Gauge(t.Context(), func(context.Context) (io.ReadWriteCloser, error) { return slowly{pair{w.out, w.in}}, nil }, key)
		out <- gauge{b, used, err, time.Since(began)}
	}()
	var g wire.Gate
	if w.line(t, &g); g != linux1 {
		t.Fatalf("%+v", g)
	}
	var k wire.Gauge
	if kind := w.line(t, &k); kind != wire.KindGauge || k.Key != key {
		t.Fatalf("%s %+v", kind, k)
	}
	return w, out
}

// tries measures again when the line stood still, as it can on a busy computer, but only a few times. Any other reason is a failure at once.
func tries(t *testing.T, once func() (still bool)) {
	t.Helper()
	const most = 4
	for n := 1; once() && !t.Failed(); n++ {
		if n == most {
			t.Fatalf("it was measured %d times, and each time %v", n, speed.ErrStill)
		}
		t.Logf("%v, so it is measured again", speed.ErrStill)
	}
}

func TestTheGatewayMeasures(t *testing.T) {
	tries(t, func() (still bool) { return theGatewayMeasures(t) })
}

func theGatewayMeasures(t *testing.T) (still bool) {
	t.Helper()
	w, out := gauging(t, "k1")
	wire.Write(w.controller, wire.KindAnswer, 0, wire.Answer{})
	var g wire.Gauged
	kind := w.line(t, &g)
	got := <-out
	still = errors.Is(got.err, speed.ErrStill) && g.Why == speed.ErrStill.Error() // both sides say so
	if kind != wire.KindGauged || g.Why != "" && !still {
		t.Errorf("%s %+v", kind, g)
	}
	if !still && (got.err != nil || got.b.To.Rate().Bits < 1e6 || got.b.Back.Rate().Bits < 1e6 || got.used < 1e6) {
		t.Errorf("%+v", got)
	}
	if err := w.end(t); err != nil {
		t.Error(err)
	}
	if b, err := w.said.ReadByte(); err != io.EOF && !missesTheEnd {
		t.Errorf("the connection to the controller stays: %q, %v", b, err)
	}
	return still
}

func TestTheControllerSaysNo(t *testing.T) {
	w, out := gauging(t, "k1")
	wire.Write(w.controller, wire.KindAnswer, 0, wire.Answer{Code: 75, Reason: "nobody waits for this key"})
	if got := <-out; got.err == nil || got.used != 0 || got.err.Error() != "the controller said no" {
		t.Errorf("%+v", got)
	}
	if err := w.end(t); err != nil {
		t.Error(err)
	}
}

// Whatever the controller does meanwhile, the bytes stop at once.
func TestTheGatewayIsStopped(t *testing.T) {
	for name, stop := range map[string]func(w *gateway){
		"it says so": func(w *gateway) { wire.Write(w.controller, wire.KindGaugeStop, 0, struct{}{}) },
		"it is gone": func(w *gateway) { w.controller.Close() },
	} {
		w, out := gauging(t, "k1")
		wire.Write(w.controller, wire.KindAnswer, 0, wire.Answer{})
		time.Sleep(200 * time.Millisecond)
		at := time.Now()
		stop(w)
		got := <-out
		if took := time.Since(at); !errors.Is(got.err, speed.ErrCut) || took > 400*time.Millisecond {
			t.Errorf("%s: %+v after %s", name, got, took)
		}
		if name == "it says so" {
			var g wire.Gauged
			if kind := w.line(t, &g); kind != wire.KindGauged || g.Why == "" {
				t.Errorf("%s: %s %+v", name, kind, g)
			}
		}
		if err := w.end(t); err != nil {
			t.Error(err)
		}
	}
}

// An agent that says nothing after the yes does not keep the gateway.
func TestTheAgentIsSilent(t *testing.T) {
	w := openGateway(t, t.Context(), linux1, `{"t":"gauge","b":{"key":"k"}}`+"\n")
	w.line(t, nil)
	w.line(t, nil)
	began := time.Now()
	wire.Write(w.controller, wire.KindAnswer, 0, wire.Answer{})
	var g wire.Gauged
	w.line(t, &g)
	if took := time.Since(began); g.Why != speed.ErrSlow.Error() || took < 4900*time.Millisecond || took > 5500*time.Millisecond {
		t.Errorf("%+v after %s", g, took)
	}
}

// Only the first line of an agent is one. In any other place, and from any other role, it goes to the controller as every line.
func TestAGaugeThatIsNone(t *testing.T) {
	const line = `{"t":"gauge","n":4,"b":{"job":"j1"}}` + "\n"
	for name, c := range map[string]struct {
		gate  wire.Gate
		first string
	}{
		"of a command":      {wire.Gate{Role: wire.Owner}, ""},
		"not the first one": {linux1, `{"t":"hello","b":{}}` + "\n"},
		"after nonsense":    {linux1, strings.Repeat("x", 10_000) + "\n"},
	} {
		w := openGateway(t, t.Context(), c.gate, c.first+line)
		w.line(t, nil)
		if c.first != "" {
			reads(t, w.said, c.first)
		}
		reads(t, w.said, line)
		io.WriteString(w.controller, `{"t":"answer","n":4,"b":{"code":75}}`+"\n")
		reads(t, w.out, `{"t":"answer","n":4,"b":{"code":75}}`+"\n")
		io.WriteString(w.in, "more\n")
		reads(t, w.said, "more\n")
		if name == "of a command" {
			continue
		}
		w.in.Close()
		if err := <-w.ended; err != nil {
			t.Error(err)
		}
	}
}

// The agent has five seconds for all of it, with the way to the gateway.
func TestTheSecondConnection(t *testing.T) {
	_, _, err := Gauge(t.Context(), func(context.Context) (io.ReadWriteCloser, error) { return nil, errors.New("no network at 192.0.2.1") }, "k")
	if err == nil || err.Error() != "no second connection" {
		t.Error(err)
	}
	for name, answers := range map[string]string{"it says nothing": "", "it says something else": `{"t":"bye","b":{"again":true,"reason":"x"}}` + "\n", "no line": "x\n"} {
		here, there := net.Pipe()
		go func() {
			bufio.NewReader(there).ReadString('\n')
			io.WriteString(there, answers)
			io.Copy(io.Discard, there)
		}()
		began := time.Now()
		_, used, err := Gauge(t.Context(), func(context.Context) (io.ReadWriteCloser, error) { return here, nil }, "k")
		took := time.Since(began)
		if answers == "" && (!errors.Is(err, speed.ErrSlow) || took < 4900*time.Millisecond) || err == nil || used != 0 || took > 5500*time.Millisecond {
			t.Errorf("%s: %v after %s", name, err, took)
		}
		there.Close()
	}
}

// The way of an agent that comes over ssh is a program. One that still has bytes to send, or hangs, is ended at once, and not given the time
// that it has at the end of every other connection.
func TestAProgramIsEndedAtOnce(t *testing.T) {
	for _, what := range []string{"deaf", "sleep"} { // in the middle of it, and before any answer
		var p *process
		d := func(ctx context.Context) (io.ReadWriteCloser, error) {
			c, err := standInFor(t, what)(ctx)
			p, _ = c.(*process)
			return c, err
		}
		ctx, stop := context.WithCancel(t.Context())
		at := make(chan time.Time, 1)
		time.AfterFunc(700*time.Millisecond, func() { at <- time.Now(); stop() })
		_, _, err := Gauge(ctx, d, "k1")
		if took := time.Since(<-at); !errors.Is(err, speed.ErrCut) || took > grace/2 {
			t.Errorf("%s: %v, %s after the end", what, err, took)
		}
		if p == nil || !p.hasEnded() {
			t.Errorf("%s: the program is still there", what)
		}
	}
}
