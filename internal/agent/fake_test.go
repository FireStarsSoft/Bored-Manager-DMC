package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/read"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// All of this runs inside a bubble of synctest: the test looks at the fakes only after settle or pass, when the agent waits.

// fakeLink is the controller.
type fakeLink struct {
	up     chan wire.Welcome
	lines  chan wire.Line
	state  link.State
	asked  []asked
	answer func(kind string, body any) (wire.Answer, error) // nil: code 0
	slow   time.Duration                                    // until an answer
	mu     sync.Mutex                                       // of asked and answer, while two goroutines of the agent ask
}

type asked struct {
	kind string
	body any
}

func (l *fakeLink) Ask(ctx context.Context, kind string, body any) (wire.Answer, error) {
	if l.slow > 0 {
		select {
		case <-ctx.Done():
			return wire.Answer{}, link.ErrCut
		case <-time.After(l.slow):
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.asked = append(l.asked, asked{kind, body})
	if l.answer != nil {
		return l.answer(kind, body)
	}
	return wire.Answer{}, nil
}
func (l *fakeLink) Up() <-chan wire.Welcome { return l.up }
func (l *fakeLink) Lines() <-chan wire.Line { return l.lines }
func (l *fakeLink) State() link.State       { return l.state }
func (l *fakeLink) Close() error            { return errors.New("the caller closes the link") }

func (l *fakeLink) say(kind string, body any) {
	b, err := json.Marshal(body)
	if err != nil {
		panic(err)
	}
	l.lines <- wire.Line{Kind: kind, Body: b}
}

func (l *fakeLink) seats(list ...wire.Watch) { l.say(wire.KindSeats, wire.Seats{Seats: list}) }

// connect is a new connection.
func (l *fakeLink) connect(watch ...wire.Watched) {
	l.state = link.State{Up: true}
	l.up <- wire.Welcome{Round: 5000, Answer: 20000, Watch: watch}
}

// said returns what the agent has sent of one kind, and forgets it.
func said[T any](l *fakeLink, kind string) []T {
	var list []T
	l.asked = slices.DeleteFunc(l.asked, func(a asked) bool {
		if a.kind != kind {
			return false
		}
		if p, ok := a.body.(*T); ok {
			list = append(list, *p)
		} else {
			list = append(list, a.body.(T))
		}
		return true
	})
	return list
}

// fakeReader is a machine.
type fakeReader struct {
	round   read.Round
	err     error
	during  func() // happens while it reads
	reads   int
	fresh   []bool
	limits  []limited
	refuse  error
	killed  map[string]bool // what Docker says of containers that have stopped
	why     []string        // the containers that it was asked about
	onLimit func()
	slow    time.Duration // of a limit
	takes   time.Duration // to read
	closed  bool
}

type limited struct {
	id string
	to view.Amount
}

func (r *fakeReader) Read(ctx context.Context, fresh bool) (read.Round, error) {
	r.reads++
	if r.takes > 0 {
		select {
		case <-ctx.Done():
			return read.Round{}, ctx.Err()
		case <-time.After(r.takes):
		}
	}
	r.fresh = append(r.fresh, fresh)
	if r.during != nil {
		r.during()
	}
	if r.reads == 1 {
		return read.Round{}, read.ErrFirst
	}
	return r.round, r.err
}

func (r *fakeReader) Limit(ctx context.Context, id string, to view.Amount) error {
	r.limits = append(r.limits, limited{id, to})
	if r.slow > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(r.slow):
		}
	}
	if r.onLimit != nil {
		r.onLimit()
	}
	return r.refuse
}

func (r *fakeReader) Killed(_ context.Context, id string) bool {
	r.why = append(r.why, id)
	return r.killed[id]
}

func (r *fakeReader) Close() error {
	r.closed = true
	return nil
}

// desk is an agent that runs with its fakes.
type desk struct {
	t       *testing.T
	link    *fakeLink
	readers map[string]*fakeReader
	open    error
	logs    []string
	shown   []Shown
	why     string // no new job here
	held    []Held
	host    wire.Computer
	lookups int // of host
	direct  bool
	clock   func() time.Duration
	stop    context.CancelFunc
	end     chan error
}

var linux1 = wire.Watched{Name: "linux-1", Kind: view.KindLinux, Docker: true}

func inBubble(t *testing.T, f func(t *testing.T, d *desk)) { inBubbleWith(t, nil, f) }

func inBubbleWith(t *testing.T, change func(o *Options), f func(t *testing.T, d *desk)) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		d := &desk{t: t, stop: stop, end: make(chan error, 1), readers: map[string]*fakeReader{},
			link: &fakeLink{up: make(chan wire.Welcome, 1), lines: make(chan wire.Line, 16)}}
		for _, name := range []string{"linux-1", "win-1", "win-1/wsl"} {
			d.readers[name] = &fakeReader{round: read.Round{Boot: "boot-" + name, Docker: "docker", Total: view.Level{CPU: 8000, Mem: 32 << 30}}}
		}
		begun := time.Now()
		d.clock = func() time.Duration { return time.Since(begun) }
		open := func(w wire.Watched) (read.Reader, error) { return d.readers[w.Name], d.open }
		o := Options{Link: d.link, Open: open, Log: func(s string) { d.logs = append(d.logs, s) },
			Computer: func() wire.Computer { d.lookups++; return d.host }, Clock: d.clock, Show: func(s Shown) { d.shown = append(d.shown, s) },
			Trouble: func() []string { return []string{d.why} }, Held: func() []Held { return d.held }, Direct: func() bool { return d.direct }}
		if change != nil {
			change(&o)
		}
		go func() { d.end <- Run(ctx, o) }()
		f(t, d)
		stop()
	})
}

// start connects, gives the seats and lets the first round go by.
func (d *desk) start(seats ...wire.Watch) *fakeReader {
	d.link.connect(linux1)
	d.link.seats(seats...)
	synctest.Wait()
	return d.readers["linux-1"]
}

// ready also lets the first list of Docker go by. What comes after it is newer than the seats.
func (d *desk) ready(seats ...wire.Watch) *fakeReader {
	r := d.start(seats...)
	pass(1)
	return r
}

// pass lets some rounds go by.
func pass(rounds int) {
	time.Sleep(time.Duration(rounds) * 5 * time.Second)
	synctest.Wait()
}

func (d *desk) reports(n int) []wire.Report {
	d.t.Helper()
	list := said[wire.Report](d.link, wire.KindReport)
	if len(list) != n {
		d.t.Fatalf("%d reports, want %d", len(list), n)
	}
	return list
}
