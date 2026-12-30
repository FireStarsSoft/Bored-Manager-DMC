package controller

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/store"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// office is a configuration with a machine of each kind.
func office() *conf.Machines {
	g := sched.GiB
	return &conf.Machines{
		Sched: sched.Config{
			Machines: []sched.MachineConfig{
				{Name: "win-1", Reserve: sched.Level{CPU: 2000, Mem: 10 * g, Commit: 10 * g}, CountCommit: true},
				{Name: "win-1/wsl", Parent: "win-1", Reserve: sched.Level{CPU: 2000, Mem: 2 * g}},
				{Name: "linux-1", Reserve: sched.Level{CPU: 2000, Mem: 2 * g}},
				{Name: "lab-1", Reserve: sched.Level{CPU: 2000, Mem: 2 * g}, MaxTempC: 75},
			},
			Runners: []sched.RunnerConfig{
				{Name: "win-1", Machine: "win-1", Labels: []string{"windows"}},
				{Name: "wsl", Machine: "win-1/wsl", Labels: []string{"linux", "docker"}},
				{Name: "linux-1", Machine: "linux-1", Labels: []string{"linux", "docker"}, SSH: "linux-1"},
				{Name: "lab-1", Machine: "lab-1", Labels: []string{"linux"}, SSH: "lab-1"},
			},
			Times: sched.DefaultTimes(),
		},
		Kinds:  []string{view.KindWindows, view.KindWSL, view.KindLinux, view.KindLinux},
		Labels: []conf.Label{{ID: "m1"}, {ID: "m2"}, {ID: "m3", Address: "192.0.2.13"}, {ID: "m4"}},
		Timing: timing(),
	}
}

// timing goes with sched.DefaultTimes, and with the agents of these tests: they report every 5 seconds.
func timing() conf.Timing {
	t := conf.DefaultTiming()
	t.Refresh = 5 * time.Second
	return t
}

// folder is a Store in memory. mu guards it: the loop writes and the test looks.
type folder struct {
	mu     sync.Mutex
	last   *store.Saved
	saves  int
	kept   []string
	lines  map[store.Kind][]line
	pruned int
	full   bool // little of the disk is free
	fail   error
	mute   []store.Kind  // only lines of these fail
	block  chan struct{} // when set, Save waits until it is closed

	// For a controller that dies: see crash_test.go.
	calls int           // how many of the calls that write have come
	dies  int           // with this one, counted from 1; 0: never
	after bool          // it dies when that call has done its work, not before
	dead  chan struct{} // closed at the end of the test
	died  bool
}

type line struct {
	at   time.Time // that of the file
	text []byte
}

var errDead = errors.New("the controller is dead")

// write runs one call that writes. The caller must not have mu. With dies the call does not return before the end of the test, which
// is what the others see of a program that has ended there.
func (f *folder) write(do func() error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.died {
		return errDead
	}
	f.calls++
	if f.calls != f.dies {
		return do()
	}
	if f.after {
		do()
	}
	f.died = true
	f.mu.Unlock()
	<-f.dead
	f.mu.Lock()
	return errDead
}

func (f *folder) Load() (*store.Saved, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last, f.fail
}

// stored is the state that was saved last; nil: none was.
func (f *folder) stored() *store.Saved {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last
}

// let changes how it works from now on.
func (f *folder) let(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

func (f *folder) Save(s store.Saved) error {
	f.mu.Lock()
	block := f.block
	f.mu.Unlock()
	if block != nil {
		<-block
	}
	return f.write(func() error {
		if f.fail != nil {
			return f.fail
		}
		f.last, f.saves = &s, f.saves+1
		return nil
	})
}

func (f *folder) set(fail error, block chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail, f.block = fail, block
}

func (f *folder) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.saves
}

func (f *folder) Keep(name string) error { f.kept = append(f.kept, name); return nil }

func (f *folder) Add(k store.Kind, at time.Time, lines ...any) error {
	return f.write(func() error {
		if f.fail != nil {
			return f.fail
		}
		if slices.Contains(f.mute, k) {
			return errors.New("no lines")
		}
		if f.last == nil {
			return errors.New("a line comes before the first state")
		}
		if f.lines == nil {
			f.lines = map[store.Kind][]line{}
		}
		for _, l := range lines {
			b, err := json.Marshal(l)
			if err != nil {
				return err
			}
			f.lines[k] = append(f.lines[k], line{at, b})
		}
		return nil
	})
}

func (f *folder) Free() (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.full {
		return 199 << 20, nil
	}
	return 201 << 20, nil
}

func (f *folder) Prune(time.Time) error {
	return f.write(func() error { f.pruned++; return nil })
}

func (f *folder) Each(k store.Kind, from, to time.Time, use func([]byte) error) error {
	f.mu.Lock()
	lines := slices.Clone(f.lines[k])
	f.mu.Unlock()
	for _, l := range lines {
		var t struct{ Time, Ended time.Time }
		if err := json.Unmarshal(l.text, &t); err != nil {
			return err
		}
		if k == store.Jobs {
			t.Time = t.Ended
		}
		if !t.Time.Equal(l.at) && k != store.Events || t.Time.UTC().YearDay() != l.at.UTC().YearDay() {
			return fmt.Errorf("the line %s is in the file of %s", l.text, l.at)
		}
		if t.Time.Before(from) || t.Time.After(to) {
			continue
		}
		if err := use(l.text); err != nil {
			return err
		}
	}
	return nil
}

// read returns the lines of a kind.
func read[T any](t *testing.T, f *folder, k store.Kind) (out []T) {
	t.Helper()
	err := f.Each(k, time.Time{}, time.Now().AddDate(1, 0, 0), func(b []byte) error {
		var v T
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		out = append(out, v)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// door is a net.Listener whose connections are pipes, so they work with the clock of synctest.
type door struct {
	conns  chan net.Conn
	errs   chan error
	closed chan struct{}
	once   sync.Once
}

func (d *door) Accept() (net.Conn, error) {
	select {
	case c := <-d.conns:
		return c, nil
	case err := <-d.errs:
		return nil, err
	case <-d.closed:
		return nil, net.ErrClosed
	}
}

func (d *door) Close() error   { d.once.Do(func() { close(d.closed) }); return nil }
func (d *door) Addr() net.Addr { return nil }

// desk is a controller at work.
type desk struct {
	*testing.T
	*Controller
	files *folder
	door  *door
	stop  context.CancelFunc
	ended chan error // what Serve returned
	peers []*peer
	logs  []string
}

// work runs f beside a controller, on the clock of synctest. saved is what it finds in its folder, or nil.
func work(t *testing.T, saved *store.Saved, f func(d *desk)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		d := start(t, &folder{last: saved}, nil)
		defer d.close()
		f(d)
	})
}

// start lets a controller work with a folder. The caller is on the clock of synctest and calls close.
func start(t *testing.T, files *folder, change func(o *Options)) *desk {
	t.Helper()
	d := &desk{T: t, files: files, ended: make(chan error, 1),
		door: &door{conns: make(chan net.Conn), errs: make(chan error), closed: make(chan struct{})}}
	var mu sync.Mutex
	o := Options{Conf: office(), Store: d.files, Version: "0.2.0", Now: time.Now, Log: func(text string) {
		mu.Lock()
		defer mu.Unlock()
		d.logs = append(d.logs, text)
	}}
	if change != nil {
		change(&o)
	}
	c, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	d.Controller = c
	var ctx context.Context
	ctx, d.stop = context.WithCancel(context.Background())
	go func() { d.ended <- c.Serve(ctx, d.door) }()
	synctest.Wait()
	return d
}

func (d *desk) close() {
	d.stop()
	d.files.set(nil, nil)
	for _, p := range d.peers {
		p.Close()
	}
	synctest.Wait()
	time.Sleep(3 * time.Second) // the timers of the last lines
}

// peer is a program at the other end of a connection. It reads all the time.
type peer struct {
	net.Conn
	t     *testing.T
	lines chan wire.Line // closed at the end of the connection
	n     int64
	told  []wire.Line // what the controller said on its own while call waited for an answer
}

func (d *desk) pipe() (here net.Conn, p *peer) {
	here, there := net.Pipe()
	p = &peer{Conn: there, t: d.T, lines: make(chan wire.Line, 1000)}
	d.peers = append(d.peers, p)
	return here, p
}

func (p *peer) listen() {
	defer close(p.lines)
	r := bufio.NewReader(p)
	for {
		text, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		var l wire.Line
		if err := json.Unmarshal(text, &l); err != nil {
			p.t.Errorf("the controller says %q: %v", text, err)
		}
		p.lines <- l
	}
}

// dial opens a connection that has said nothing yet.
func (d *desk) dial() *peer {
	here, p := d.pipe()
	d.door.conns <- here
	go p.listen()
	return p
}

// enter opens a connection as the gateway and the program behind it do.
func (d *desk) enter(g wire.Gate, h wire.Hello) *peer {
	p := d.dial()
	p.say(wire.KindGate, 0, g)
	p.say(wire.KindHello, 0, h)
	return p
}

func hello(machine string) wire.Hello {
	return wire.Hello{Proto: wire.Proto, Version: "0.1.0", Machine: machine}
}

func (d *desk) owner() *peer {
	d.Helper()
	p := d.enter(wire.Gate{Role: wire.Owner}, hello("win-1"))
	p.expect(wire.KindWelcome)
	return p
}

func (d *desk) agent(machine string) *peer {
	d.Helper()
	p := d.enter(wire.Gate{Role: wire.Agent, Machine: machine}, hello(machine))
	p.expect(wire.KindWelcome)
	p.expect(wire.KindSeats)
	return p
}

func (p *peer) say(kind string, n int64, body any) {
	p.t.Helper()
	if err := wire.Write(p, kind, n, body); err != nil && !errors.Is(err, io.ErrClosedPipe) {
		p.t.Errorf("sending %s: %v", kind, err)
	}
}

// expect returns the next line, which has to be of this kind.
func (p *peer) expect(kind string) wire.Line {
	p.t.Helper()
	l, open := <-p.lines
	if !open || l.Kind != kind {
		p.t.Fatalf("got the line %q %s, want %s", l.Kind, l.Body, kind)
	}
	return l
}

// ends makes sure that the connection ends now, without another line.
func (p *peer) ends() {
	p.t.Helper()
	at := time.Now()
	if l, open := <-p.lines; open {
		p.t.Errorf("another line came: %s %s", l.Kind, l.Body)
	} else if waited := time.Since(at); waited > farewell {
		p.t.Errorf("the connection ended after %s", waited)
	}
}

// bye makes sure that the controller ends the connection.
func (p *peer) bye(again bool, reason string) {
	p.t.Helper()
	b := decode[wire.Bye](p.t, p.expect(wire.KindBye))
	if b.Again != again || !strings.Contains(b.Reason, reason) {
		p.t.Errorf("bye with again %v: %q, want %v and %q", b.Again, b.Reason, again, reason)
	}
	p.ends()
}

// ask sends a request and returns the answer to it.
func (p *peer) ask(kind string, body any) wire.Answer {
	p.t.Helper()
	p.n++
	p.say(kind, p.n, body)
	l := p.expect(wire.KindAnswer)
	if l.N != p.n {
		p.t.Errorf("the answer is to %d, not to %d", l.N, p.n)
	}
	return decode[wire.Answer](p.t, l)
}

// refused asks for something that is answered with this code and reason.
func (p *peer) refused(kind string, body any, code int, reason string) {
	p.t.Helper()
	if a := p.ask(kind, body); a.Code != code || !strings.Contains(a.Reason, reason) {
		p.t.Errorf("%s %+v: code %d, %q; want %d, %q", kind, body, a.Code, a.Reason, code, reason)
	}
}

func (p *peer) queue() view.Answer {
	p.t.Helper()
	a := p.ask(wire.KindRead, wire.Read{What: "queue"})
	if a.Code != 0 {
		p.t.Fatalf("queue: code %d, %s", a.Code, a.Reason)
	}
	var v view.Answer
	if err := json.Unmarshal(a.View, &v); err != nil {
		p.t.Fatal(err)
	}
	return v
}

func decode[T any](t *testing.T, l wire.Line) (v T) {
	t.Helper()
	if err := json.Unmarshal(l.Body, &v); err != nil {
		t.Fatalf("%s: %v", l.Kind, err)
	}
	return v
}

// round is a report about machines that use 1 thread and 1 GiB of 16 and 64.
func round(machines ...string) wire.Report {
	r := wire.Report{Works: []wire.Work{}, Strays: []view.Stray{}}
	for _, m := range machines {
		in := wire.Reading{Machine: m, Boot: "boot of " + m, Total: view.Level{CPU: 16000, Mem: 64 << 30}, Used: view.Level{CPU: 1000, Mem: 1 << 30}, Disk: 100 << 30, TempC: 50}
		if m == "win-1" {
			in.Total.Commit, in.Used.Commit = 80<<30, 2<<30
		}
		r.Readings = append(r.Readings, in)
	}
	return r
}

func contains(t *testing.T, text, part string) {
	t.Helper()
	if !strings.Contains(text, part) {
		t.Errorf("%q is missing in %q", part, text)
	}
}
