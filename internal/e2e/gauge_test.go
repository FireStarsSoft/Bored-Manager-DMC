package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	agents "github.com/FireStarsSoft/Bored-Manager-DMC/internal/agent"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/read"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/speed"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// lines lets the lines be measured by themselves, which is off in all other tests, and jobs of win-1 come to this computer.
func (d *desk) lines() {
	d.Helper()
	b, err := os.ReadFile(filepath.Join(d.dir, "cluster.toml"))
	text := strings.NewReplacer(noSpeed, "", `labels = ["x64"]`, `labels = ["x64"]`+"\nssh = \"linux-1\"").Replace(string(b))
	if err != nil || text == string(b) {
		d.Fatalf("%v, %s", err, b)
	}
	d.write("cluster.toml", text)
}

// byItself is how long an agent may take until it has measured by itself. It begins some 16 seconds after its start, also on a quick computer.
const byItself = time.Minute

// mostTries is how often a test measures a line at the most, on one desk. On a busy computer nothing may arrive for a moment, and dmc is right to say then that
// the line stood still. That is no speed, so a test that needs one measures again. Any other reason is a failure at once.
const mostTries = 4

var stood = speed.ErrStill.Error()

// tries does this again as long as the line stood still.
func tries(t *testing.T, once func() (still bool)) {
	t.Helper()
	for n := 1; once() && !t.Failed(); n++ {
		if n == mostTries {
			t.Fatalf("it was measured %d times, and each time %s", n, stood)
		}
		t.Logf("%s, so it is measured again", stood)
	}
}

// desks is tries for a whole test, where the same line may not be measured again so soon. Each time has a new desk, and the one before is gone.
func desks(t *testing.T, once func(t *testing.T) (still bool)) {
	t.Helper()
	before := false
	tries(t, func() (still bool) {
		skipped := false
		t.Run("desk", func(t *testing.T) {
			defer func() { skipped = t.Skipped() }()
			still = once(t)
		})
		if skipped && before {
			t.Fatal("the first desk could measure, and a later one is skipped")
		} else if skipped {
			t.SkipNow()
		}
		before = true
		return still
	})
}

// answers gives the controller more time for an answer. One to a job comes only when the line is measured, which takes over a second, and all
// take longer on a busy computer.
func (d *desk) answers() {
	d.Helper()
	b, err := os.ReadFile(filepath.Join(d.dir, "cluster.toml"))
	text := strings.Replace(string(b), `"1500ms"`, `"5s"`, 1)
	if err != nil || text == string(b) {
		d.Fatalf("%v, %s", err, b)
	}
	d.write("cluster.toml", text)
}

const smoke = "lease --name smoke --project shop --desc Smoke --cpus 1 --mem 1g --runner linux-1"

// steady is a machine that is always the same. When hangs is set, the next look at it takes three seconds, as with a Docker that is slow.
// While it does, hanging is set.
type steady struct{ hangs, hanging *atomic.Bool }

func (s steady) Read(context.Context, bool) (read.Round, error) {
	if s.hangs.Load() {
		s.hanging.Store(true)
		time.Sleep(3 * time.Second)
		s.hanging.Store(false)
	}
	total := view.Level{CPU: 64000, Mem: 64 << 30}
	if runtime.GOOS == "windows" { // as in oneMachine: a report with a commit limit of another system is refused
		total.Commit = 64 << 30
	}
	return read.Round{Boot: "6d0f9a52", Docker: "9f2e", Total: total, Disk: 210 << 30}, nil
}
func (steady) Limit(context.Context, string, view.Amount) error { return nil }
func (steady) Killed(context.Context, string) bool              { return false }
func (steady) Close() error                                     { return nil }

// slow is the second connection of an agent, over a line of some 40 Mbit/s each way. It counts, and knows when the last byte was.
type slow struct {
	io.ReadWriteCloser
	*meter
}

type meter struct {
	mu    sync.Mutex
	bytes int
	last  time.Time
}

func (m *meter) count(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.bytes, m.last = m.bytes+n, time.Now()
}

func (m *meter) is() (int, time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.bytes, m.last
}

func (s slow) Read(b []byte) (int, error) {
	n, err := s.ReadWriteCloser.Read(b[:min(len(b), 32<<10)])
	s.count(n)
	time.Sleep(time.Duration(n) * 200)
	return n, err
}

func (s slow) Write(b []byte) (int, error) {
	for at := 0; at < len(b); {
		n, err := s.ReadWriteCloser.Write(b[at:min(len(b), at+32<<10)])
		s.count(n)
		if at += n; err != nil {
			return at, err
		}
		time.Sleep(time.Duration(n) * 200)
	}
	return len(b), nil
}

// gauging is an agent of package agent that comes in through the real gateway.
type gauging struct {
	*meter
	hangs, hanging atomic.Bool   // see steady
	ends           chan gaugeEnd // one for each measurement
}

type gaugeEnd struct {
	b       speed.Both
	err     error
	at      time.Time
	hanging bool // the agent still looks at its machine
}

// gauging starts it. hang: its looks at the machine take three seconds from the first measurement on, and that begins in the middle of one.
func (d *desk) gauging(hang bool) *gauging {
	d.Helper()
	g := &gauging{meter: &meter{}, ends: make(chan gaugeEnd, 8)}
	dial := link.ToAgent(conf.Link{Connect: []string{dmc, "gateway", "--role", "agent", "--machine", "linux-1", "--socket", d.socket}}, "linux-1")
	second := func(ctx context.Context) (io.ReadWriteCloser, error) {
		c, err := dial(ctx)
		if err != nil {
			return nil, err
		}
		return slow{c, g.meter}, nil
	}
	l := link.Start(context.Background(), dial, wire.Hello{Proto: wire.Proto, Version: release, Machine: "linux-1"})
	ctx, stop := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		agents.Run(ctx, agents.Options{Link: l, Open: func(wire.Watched) (read.Reader, error) { return steady{&g.hangs, &g.hanging}, nil }, Log: func(string) {},
			Computer: func() wire.Computer { return wire.Computer{} },
			Gauge: &agents.Gauge{Measure: func(ctx context.Context, key string) (to, back int64, err error) {
				g.hangs.Store(hang)
				for hang && !g.hanging.Load() && ctx.Err() == nil { // at most until the next look, which comes within a second
					time.Sleep(time.Millisecond)
				}
				b, _, err := link.Gauge(ctx, second, key)
				g.ends <- gaugeEnd{b, err, time.Now(), g.hanging.Load()}
				return b.To.Rate().Bits, b.Back.Rate().Bits, err
			}}})
	}()
	d.Cleanup(func() { stop(); <-ended; l.Close() })
	return g
}

// waiter is a dmc run as far as the controller can see.
type waiter struct {
	*desk
	c *link.Client
}

func (d *desk) waiter(who string) *waiter {
	d.Helper()
	l := link.To(conf.Link{Connect: []string{dmc, "gateway", "--socket", d.socket}})
	c := link.Start(context.Background(), l, wire.Hello{Proto: wire.Proto, Version: release, Machine: "win-1", Who: who})
	d.Cleanup(func() { c.Close() })
	return &waiter{d, c}
}

func (c *waiter) ask(kind string, body any) wire.Answer {
	c.Helper()
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	a, err := c.c.Ask(ctx, kind, body)
	if err != nil {
		c.Fatalf("%s: %v", kind, err)
	}
	return a
}

// seat asks for one and waits for it. at is before the controller gave it.
func (c *waiter) seat() (id string, at time.Time) {
	c.Helper()
	at = time.Now()
	a := c.ask(wire.KindSubmit, wire.Submit{Key: fmt.Sprint(time.Now().UnixNano()), Runs: true, Project: "shop", Name: "test", Description: "A test",
		Asked: view.Amount{CPU: 1000, Mem: 1 << 30}, Runner: "linux-1"})
	if a.Code != 0 || a.Job == nil {
		c.Fatalf("%+v", a)
	}
	id = a.Job.ID
	c.until("the seat", func() string {
		if a = c.ask(wire.KindWait, wire.Wait{ID: id, Runs: true}); a.Seat == nil {
			return fmt.Sprintf("%+v", a)
		}
		return ""
	})
	return id, at
}

func (g *gauging) next(t *testing.T) gaugeEnd {
	t.Helper()
	select {
	case e := <-g.ends:
		return e
	case <-time.After(30 * time.Second):
		t.Fatal("the agent does not measure")
		return gaugeEnd{}
	}
}

// An agent behind the gateway measures by itself once it is connected, and then when a job waits for it.
func TestTheLineIsMeasured(t *testing.T) {
	t.Parallel()
	desks(t, theLineIsMeasured)
}

func theLineIsMeasured(t *testing.T) (still bool) {
	d := newDesk(t)
	d.patient()
	d.lines()
	d.answers()
	d.controller()
	g := d.gauging(false)
	d.allOpen()
	d.client("other.toml", "win-1")
	first := d.doAs("other.toml", smoke, 0)
	time.Sleep(12 * time.Second) // the agent asks, and hears no: there is a job
	if n, _ := g.is(); n > 0 {
		t.Fatalf("%d bytes beside a job", n)
	}
	d.doAs("other.toml", "release "+first, 0)
	d.until("nothing has a seat", func() string {
		if r := d.queue().Running; len(r) > 0 {
			return fmt.Sprintf("%+v", r)
		}
		return ""
	})
	c := d.waiter("a")
	job, _ := c.seat()
	began := time.Now()
	a := c.ask(wire.KindGauge, wire.Gauge{Job: job})
	if took := time.Since(began); a.Code != 0 || a.There != wire.ThereDmc || took > 3*time.Second {
		t.Errorf("%+v after %s", a, took)
	}
	e := g.next(t)
	if errors.Is(e.err, speed.ErrStill) {
		return true
	}
	if to, back := e.b.To.Rate().Bits, e.b.Back.Rate().Bits; e.err != nil || to < 10e6 || to > 60e6 || back < 10e6 || back > 60e6 {
		t.Errorf("%v: %d bit/s there, %d back", e.err, to, back)
	}
	t.Logf("%d bit/s there, %d back", e.b.To.Rate().Bits, e.b.Back.Rate().Bits)
	return false
}

// A seat in the middle of it: the bytes stop at once, though the agent looks at its machine for three seconds and reads no line meanwhile.
func TestASeatCutsAMeasurement(t *testing.T) {
	t.Parallel()
	desks(t, aSeatCutsAMeasurement)
}

func aSeatCutsAMeasurement(t *testing.T) (still bool) {
	d := newDesk(t)
	d.patient()
	d.lines()
	d.controller()
	g := d.gauging(true)
	d.allOpen()
	c := d.waiter("a")
	d.within(byItself, "the agent measures", func() string {
		if n, _ := g.is(); n < 100<<10 {
			return fmt.Sprintf("%d bytes", n)
		}
		return ""
	})
	_, at := c.seat()
	e := g.next(t)
	if errors.Is(e.err, speed.ErrStill) { // it was over before the seat came: one that is cut never says this
		return true
	}
	if !e.hanging {
		t.Error("the agent could read the line of the controller before the bytes stopped, so this says nothing")
	}
	if after := e.at.Sub(at); !errors.Is(e.err, speed.ErrCut) || after > 500*time.Millisecond {
		t.Errorf("%v, %s after somebody asked for a seat", e.err, after)
	}
	n, last := g.is()
	t.Logf("%d bytes, the last one %s after somebody asked for a seat, the end %s", n, last.Sub(at), e.at.Sub(at))
	time.Sleep(time.Second)
	if more, _ := g.is(); more != n {
		t.Errorf("%d bytes after the end", more-n)
	}
	return false
}

// tap is a socket in front of that of the controller. It keeps what comes to the controller, by connection.
type tap struct {
	path string
	mu   sync.Mutex
	said [][]string // guarded by mu
}

func (d *desk) tap() *tap {
	d.Helper()
	p := &tap{path: filepath.Join(d.dir, "tap", "tap.sock")}
	l, err := link.Listen(p.path)
	if err != nil {
		d.Fatal(err)
	}
	d.Cleanup(func() { l.Close() })
	go func() {
		for n := 0; ; n++ {
			c, err := l.Accept()
			if err != nil {
				return
			}
			o, err := net.Dial("unix", d.socket)
			if err != nil {
				c.Close()
				return
			}
			p.mu.Lock()
			p.said = append(p.said, nil)
			p.mu.Unlock()
			go func() { io.Copy(c, o); c.Close(); o.Close() }()
			go func() {
				defer o.Close()
				defer c.Close()
				for r := bufio.NewReader(c); ; {
					line, err := r.ReadString('\n')
					p.mu.Lock()
					p.said[n] = append(p.said[n], line)
					p.mu.Unlock()
					if _, failed := io.WriteString(o, line); err != nil || failed != nil {
						return
					}
				}
			}()
		}
	}()
	return p
}

// gauged returns the last line of this kind that a connection has said.
func (p *tap) gauged(n int) (g wire.Gauged, said bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if n >= len(p.said) {
		return g, false
	}
	for _, line := range p.said[n] {
		var l wire.Line
		if json.Unmarshal([]byte(line), &l) == nil && l.Kind == wire.KindGauged {
			g = wire.Gauged{}
			said = json.Unmarshal(l.Body, &g) == nil
		}
	}
	return g, said
}

// The program dmc agent, with the command that it is configured with, as over ssh: it starts that a second time, measures through it, and says
// what it was. It reads this computer.
func TestTheProgramMeasuresItsLine(t *testing.T) {
	t.Parallel() // after the other tests with a dmc agent: there can be only one at a time
	desks(t, theProgramMeasuresItsLine)
}

func theProgramMeasuresItsLine(t *testing.T) (still bool) {
	d := newDesk(t)
	d.patient()
	d.lines()
	d.controller()
	n := d.tap()
	d.write("agent.toml", fmt.Sprintf("machine = \"linux-1\"\nconnect = [%q, \"gateway\", \"--socket\", %q]\n\n[agent]\nconnect = [%q, \"gateway\", \"--role\", \"agent\", \"--machine\", \"linux-1\", \"--socket\", %q]\n",
		dmc, d.socket, dmc, n.path))
	p := d.startAs("agent.toml", "agent")
	d.until("the agent says something", func() string {
		if p.text() == "" {
			return "nothing"
		}
		return ""
	})
	d.placed(p)
	d.measured()
	var g wire.Gauged
	d.within(byItself, "the agent has measured", func() string {
		var said bool
		if g, said = n.gauged(0); !said {
			return "it has said nothing of it"
		}
		return ""
	})
	if g.Why == stood {
		return true
	}
	if g.Why != "" || g.Bits < 1e6 || g.Back < 1e6 {
		t.Errorf("the agent says %+v", g)
	}
	if end, said := n.gauged(1); !said || end != (wire.Gauged{}) {
		t.Errorf("the gateway of the second connection says %+v, %v", end, said)
	}
	t.Logf("%+v", g)
	return false
}

// The same with dmc-agent and the door.
func TestTheDoorMeasuresTheLine(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.patient()
	d.lines()
	d.answers()
	c := d.computer("far")
	w := d.knows(c.key())
	d.controller()
	d.standDoor(w, "15m")
	n := d.narrow(w.address, 40e6)
	c.measuring(n.l.Addr().String(), w.door, 10)
	c.begin("run")
	d.allOpen()
	o := d.waiter("a")
	d.within(byItself, "the agent measures", func() string {
		if n := n.sent.Load(); n < 500_000 {
			return fmt.Sprintf("%d bytes", n)
		}
		return ""
	})
	job, _ := o.seat()
	time.Sleep(500 * time.Millisecond)
	before := n.sent.Load()
	time.Sleep(time.Second)
	if more := n.sent.Load() - before; before > 6e6 || more > 50_000 {
		t.Errorf("%d bytes until half a second after the seat, and %d in the second after that", before, more)
	}
	t.Logf("%d bytes", before)
	// The agent has had its turn, so now the command may. It hears which program is at the other end.
	there := wire.ThereAgent
	if runtime.GOOS == "windows" {
		there = wire.ThereWindows
	}
	if a := o.ask(wire.KindGauge, wire.Gauge{Job: job}); a.Code != 0 || a.There != there {
		t.Errorf("%+v", a)
	}
	d.until("the agent has written down how much it was", func() string {
		b, _ := os.ReadFile(filepath.Join(filepath.Dir(c.file("key")), "speed.json"))
		var used struct{ Bytes int64 }
		if json.Unmarshal(b, &used); used.Bytes < 100_000 || used.Bytes > 10e6 { // also what had not left it yet
			return string(b)
		}
		return ""
	})
}

// A controller and an agent of which one is older, which knows nothing of all this. $DMC_TEST_OLD and $DMC_TEST_OLD_AGENT name the two
// programs of a release from before it; both have to look for another agent of their name, as those of TestMain.
func TestWithAnOlderOne(t *testing.T) {
	old, oldAgent := os.Getenv("DMC_TEST_OLD"), os.Getenv("DMC_TEST_OLD_AGENT")
	if old == "" || oldAgent == "" {
		t.Skip("DMC_TEST_OLD and DMC_TEST_OLD_AGENT name no programs")
	}
	// lasts makes sure that the agent goes on for longer than it takes until one would measure, and that a job gets its seat.
	lasts := func(d *desk, controller *process) {
		d.Helper()
		d.measured()
		time.Sleep(20 * time.Second)
		d.again()
		if said := controller.text(); strings.Contains(said, "is gone") {
			d.Errorf("the controller has cut the agent: %s", said)
		}
		d.client("other.toml", "win-1")
		id := d.doAs("other.toml", smoke, 0)
		d.doAs("other.toml", "release "+id, 0)
	}
	begin := func(d *desk, program string, args []string, says string) *process {
		d.Helper()
		p := &process{d: d, ended: make(chan struct{}), cmd: d.command(context.Background(), "client.toml", args...)}
		p.cmd.Path = program
		d.watch(p)
		d.until(says, func() string {
			if !strings.Contains(p.text(), says) {
				return p.text()
			}
			return ""
		})
		return p
	}
	for _, c := range []struct{ name, controller, agent, far string }{
		{"the agent is older", dmc, old, oldAgent},
		{"the controller is older", old, dmc, agent},
	} {
		setup := func(t *testing.T) *desk {
			d := newDesk(t)
			d.patient()
			d.lines()
			return d
		}
		t.Run(c.name+", over the gateway", func(t *testing.T) {
			d := setup(t)
			controller := begin(d, c.controller, d.serve(), "listens on")
			d.write("client.toml", fmt.Sprintf("machine = \"linux-1\"\nconnect = [%q, \"gateway\", \"--socket\", %q]\n\n[agent]\nconnect = [%q, \"gateway\", \"--role\", \"agent\", \"--machine\", \"linux-1\", \"--socket\", %q]\n",
				c.controller, d.socket, c.controller, d.socket))
			p := begin(d, c.agent, []string{"agent"}, "agent ")
			time.Sleep(time.Second)
			d.placed(p)
			lasts(d, controller)
		})
		t.Run(c.name+", over the door", func(t *testing.T) {
			d := setup(t)
			far := d.computerWith("far", c.far)
			w := d.knows(far.key())
			controller := begin(d, c.controller, d.serve(), "listens on")
			begin(d, c.controller, []string{"door", "--config", filepath.Join(d.dir, "door.toml"), "--dir", filepath.Join(d.dir, "door"), "--socket", d.socket}, "the door listens on "+w.address)
			far.measuring(w.address, w.door, 10)
			p := far.begin("run")
			time.Sleep(time.Second)
			d.placed(p)
			lasts(d, controller)
		})
	}
}
