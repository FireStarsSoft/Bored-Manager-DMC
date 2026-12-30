package run

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// fake is a Link whose other side is a function. The function is called for every request that arrives.
type fake struct {
	mu    sync.Mutex
	up    chan wire.Welcome
	lines chan wire.Line
	state link.State
	back  chan struct{} // closed when the connection is there
	said  []string      // kinds that arrived
	at    []time.Duration
	begun time.Time
	stop  chan os.Signal
	on    func(n int, kind string, body any) (wire.Answer, error)
}

func newFake(on func(n int, kind string, body any) (wire.Answer, error)) *fake {
	f := &fake{up: make(chan wire.Welcome, 1), lines: make(chan wire.Line), back: make(chan struct{}), begun: time.Now(), on: on, stop: make(chan os.Signal, 2)}
	f.connect()
	return f
}

var welcome = wire.Welcome{Proto: 1, Beat: 30000, Answer: 20000}

func (f *fake) connect() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.state.Up {
		f.state = link.State{Up: true, Welcome: welcome}
		close(f.back)
		select {
		case <-f.up:
		default:
		}
		f.up <- welcome
	}
}

// drop cuts the connection for some time; below 0 for good.
func (f *fake) drop(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state = link.State{Welcome: welcome, Err: errors.New("ssh: connect refused"), Exit: 255}
	f.back = make(chan struct{})
	if d >= 0 {
		time.AfterFunc(d, f.connect)
	}
}

func (f *fake) Ask(ctx context.Context, kind string, body any) (wire.Answer, error) {
	if ctx.Err() != nil {
		return wire.Answer{}, link.ErrAway
	}
	f.mu.Lock()
	back := f.back
	f.mu.Unlock()
	select {
	case <-back:
	case <-ctx.Done():
		return wire.Answer{}, link.ErrAway
	}
	f.mu.Lock()
	f.said, f.at = append(f.said, kind), append(f.at, time.Since(f.begun))
	n := len(f.said)
	f.mu.Unlock()
	a, err := f.on(n, kind, body)
	if errors.Is(err, errSilent) {
		<-ctx.Done()
		return wire.Answer{}, link.ErrCut
	}
	return a, err
}

var errSilent = errors.New("no answer at all")

func (f *fake) Up() <-chan wire.Welcome { return f.up }
func (f *fake) Lines() <-chan wire.Line { return f.lines }
func (f *fake) Close() error            { return nil }

func (f *fake) State() link.State {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}

func (f *fake) kinds() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.said, " ")
}

// push is a line of the controller on its own. A second without anybody who takes it is a fault: a real Link would cut.
func (f *fake) push(t *testing.T, kind string, body any) {
	b, err := json.Marshal(body)
	if err != nil {
		t.Error(err)
	}
	select {
	case f.lines <- wire.Line{Kind: kind, Body: b}:
	case <-time.After(time.Second):
		t.Errorf("nobody took the line %s", kind)
	}
}

// work is a Child without a process.
type work struct {
	lasts  time.Duration
	exit   int64
	fails  error
	env    []string
	passed []os.Signal
	began  bool
}

func (w *work) Start(env []string) error {
	w.env, w.began = env, w.fails == nil
	return w.fails
}
func (w *work) Pass(s os.Signal) { w.passed = append(w.passed, s) }
func (w *work) Wait() int64 {
	time.Sleep(w.lasts)
	return w.exit
}

var (
	asked  = view.Amount{CPU: 8000, Mem: 6 << 30}
	seat   = wire.Seat{ID: "j143", Project: "shop", Runner: "tests", Machine: "win-1/wsl", SSH: "linux-1", Given: asked, Why: "tests fits"}
	submit = wire.Submit{Project: "shop", Name: "unit", Description: "Unit tests", Asked: asked}
)

func waiting() *view.Job {
	return &view.Job{ID: "j143", Project: "shop", Phase: view.PhaseQueued, Asked: asked, Position: 2, Why: "tests is full"}
}

func ended(result string) *view.Job {
	return &view.Job{ID: "j143", Project: "shop", Phase: view.PhaseEnded, Result: result, Asked: asked}
}

// outcome is what a command left behind.
type outcome struct {
	exit      int
	out, errs string
	took      time.Duration
}

func (o outcome) last() string {
	lines := strings.Split(strings.TrimSpace(o.out), "\n")
	return lines[len(lines)-1]
}

// run plays one command in a bubble with a time of its own. It starts at 0; during is called beside it.
func run(t *testing.T, o Options, on func(n int, kind string, body any) (wire.Answer, error), during func(f *fake)) (got outcome, f *fake) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		f = newFake(on)
		o.Link, o.Stop = f, f.stop // a channel from outside would keep the time of the bubble from passing
		var out, errs bytes.Buffer
		o.Out, o.Err = &out, &errs
		if during != nil {
			go during(f)
		}
		start := time.Now()
		got.exit = Run(t.Context(), o)
		got.took, got.out, got.errs = time.Since(start), out.String(), errs.String()
		time.Sleep(time.Hour) // for requests whose answer nobody waits for
	})
	return got, f
}

func check(t *testing.T, got outcome, exit int, last string) {
	t.Helper()
	if got.exit != exit || got.last() != last {
		t.Errorf("exit code %d, last line\n  %s\nwant %d\n  %s\nstderr:\n%s", got.exit, got.last(), exit, last, got.errs)
	}
}

func contains(t *testing.T, text, part string) {
	t.Helper()
	if !strings.Contains(text, part) {
		t.Errorf("%q is missing in:\n%s", part, text)
	}
}

// desk is a small controller: it gives the seat at the wait with the number turn, and keeps what a real one would keep.
type desk struct {
	mu                 sync.Mutex // guards all below: a command can ask for the next thing before the last answer is there
	turn               int
	waits              int
	granted, held, end bool
	exit               *int64
	key                string
	tickets, steps     int
	left               bool
}

func (d *desk) on(_ int, kind string, body any) (wire.Answer, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	b, _ := json.Marshal(body)
	job := waiting()
	if d.granted {
		job.Phase = view.PhaseGranted
	}
	give := func() wire.Answer { return wire.Answer{Job: job, Seat: &seat} }
	switch kind {
	case wire.KindSubmit:
		var s wire.Submit
		json.Unmarshal(b, &s)
		if s.Key != d.key || s.Key == "" {
			d.key = s.Key
			d.tickets++
		}
		return wire.Answer{Job: job, QueueLength: 3}, nil
	case wire.KindWait:
		d.waits++
		if d.granted = d.granted || d.waits >= d.turn; d.granted {
			return give(), nil
		}
		return wire.Answer{Job: job, QueueLength: 3}, nil
	case wire.KindHold:
		var h wire.Hold
		json.Unmarshal(b, &h)
		if h.Step == "" {
			d.held = true
		}
		return give(), nil
	case wire.KindDone:
		var o wire.Done
		json.Unmarshal(b, &o)
		if d.end {
			return wire.Answer{Code: 4, Reason: "j143 has ended: released"}, nil
		}
		if o.Step != "" {
			d.steps++
			return give(), nil
		}
		if d.held {
			d.end, d.exit = true, o.Exit
		}
		return wire.Answer{Job: job}, nil
	case wire.KindLeave:
		if d.end {
			return wire.Answer{Code: 4, Reason: "j143 has ended: released"}, nil
		}
		d.left = true
		d.end = d.granted
		return wire.Answer{Job: job}, nil
	}
	return wire.Answer{Code: 2, Reason: "what is " + kind}, nil
}
