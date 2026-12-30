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

// All of this runs inside a bubble of synctest. The test and the agent take turns with the fakes, by the one mutex of the desk. The test has
// it from its begin, so it reads and writes the fakes as it likes, and gives it away only while it waits: in settle, wait and pass, or away.
// It never calls time.Sleep or synctest.Wait itself: while it has the mutex the agent cannot go on, and the time in the bubble stands still.
// The agent has it for each call of a fake, but not while that call takes its time. What a test puts into a fake to be called there (answer,
// during, onLimit) runs in the turn of the agent.

// fakeLink is the controller.
type fakeLink struct {
	mu     *sync.Mutex // of the desk
	up     chan wire.Welcome
	lines  chan wire.Line
	state  link.State
	asked  []asked
	answer func(kind string, body any) (wire.Answer, error) // nil: code 0
	slow   time.Duration                                    // until an answer
}

type asked struct {
	kind string
	body any
}

func (l *fakeLink) Ask(ctx context.Context, kind string, body any) (wire.Answer, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !takes(ctx, l.mu, l.slow) {
		return wire.Answer{}, link.ErrCut
	}
	l.asked = append(l.asked, asked{kind, body})
	if l.answer != nil {
		return l.answer(kind, body)
	}
	return wire.Answer{}, nil
}
func (l *fakeLink) Up() <-chan wire.Welcome { return l.up }
func (l *fakeLink) Lines() <-chan wire.Line { return l.lines }
func (l *fakeLink) Close() error            { return errors.New("the caller closes the link") }
func (l *fakeLink) State() link.State {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state
}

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
	mu      *sync.Mutex // of the desk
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
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reads++
	if !takes(ctx, r.mu, r.takes) {
		return read.Round{}, ctx.Err()
	}
	r.fresh = append(r.fresh, fresh)
	if r.during != nil {
		r.during()
	}
	if r.reads == 1 {
		return read.Round{}, read.ErrFirst
	}
	round := r.round // the agent keeps it, and the test goes on to change its own
	round.Containers, round.Units, round.Drives = slices.Clone(round.Containers), slices.Clone(round.Units), slices.Clone(round.Drives)
	return round, r.err
}

func (r *fakeReader) Limit(ctx context.Context, id string, to view.Amount) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.limits = append(r.limits, limited{id, to})
	if !takes(ctx, r.mu, r.slow) {
		return ctx.Err()
	}
	if r.onLimit != nil {
		r.onLimit()
	}
	return r.refuse
}

func (r *fakeReader) Killed(_ context.Context, id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.why = append(r.why, id)
	return r.killed[id]
}

func (r *fakeReader) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	return nil
}

// takes lets the time of a call go by, without the mutex that the caller has. It is false when the call was cut.
func takes(ctx context.Context, mu *sync.Mutex, long time.Duration) bool {
	if long <= 0 {
		return true
	}
	mu.Unlock()
	defer mu.Lock()
	select {
	case <-ctx.Done():
		return false
	case <-time.After(long):
		return true
	}
}

// locked is f for the agent, which has the mutex while it calls it.
func locked[T any](mu *sync.Mutex, f func() T) func() T {
	return func() T {
		mu.Lock()
		defer mu.Unlock()
		return f()
	}
}

// desk is an agent that runs with its fakes.
type desk struct {
	mu      sync.Mutex // who has it may touch the fakes, and all below that the agent asks for or tells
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

func inBubbleWith(t *testing.T, change func(d *desk, o *Options), f func(t *testing.T, d *desk)) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		d := &desk{t: t, stop: stop, end: make(chan error, 1), readers: map[string]*fakeReader{}}
		d.link = &fakeLink{mu: &d.mu, up: make(chan wire.Welcome, 1), lines: make(chan wire.Line, 16)}
		for _, name := range []string{"linux-1", "win-1", "win-1/wsl"} {
			round := read.Round{Boot: "boot-" + name, Docker: "docker", Total: view.Level{CPU: 8000, Mem: 32 << 30}}
			d.readers[name] = &fakeReader{mu: &d.mu, round: round}
		}
		begun := time.Now()
		d.clock = func() time.Duration { return time.Since(begun) }
		o := Options{Link: d.link, Clock: d.clock,
			Open: func(w wire.Watched) (read.Reader, error) {
				d.mu.Lock()
				defer d.mu.Unlock()
				return d.readers[w.Name], d.open
			},
			Log: func(s string) {
				d.mu.Lock()
				defer d.mu.Unlock()
				d.logs = append(d.logs, s)
			},
			Show: func(s Shown) {
				d.mu.Lock()
				defer d.mu.Unlock()
				d.shown = append(d.shown, s)
			},
			Computer: locked(&d.mu, func() wire.Computer { d.lookups++; return d.host }),
			Trouble:  locked(&d.mu, func() []string { return []string{d.why} }),
			Held:     locked(&d.mu, func() []Held { return d.held }),
			Direct:   locked(&d.mu, func() bool { return d.direct })}
		if change != nil {
			change(d, &o)
		}
		d.mu.Lock()
		defer d.mu.Unlock() // also when the test gives up, or the agent could not end
		go func() { d.end <- Run(ctx, o) }()
		f(t, d)
		stop()
	})
}

// start connects, gives the seats and lets the first round go by.
func (d *desk) start(seats ...wire.Watch) *fakeReader {
	d.link.connect(linux1)
	d.link.seats(seats...)
	d.settle()
	return d.readers["linux-1"]
}

// ready also lets the first list of Docker go by. What comes after it is newer than the seats.
func (d *desk) ready(seats ...wire.Watch) *fakeReader {
	r := d.start(seats...)
	d.pass(1)
	return r
}

// away gives the fakes to the agent while f waits.
func (d *desk) away(f func()) {
	d.mu.Unlock()
	defer d.mu.Lock()
	f()
}

// settle lets the agent do all that it can do now.
func (d *desk) settle() { d.away(synctest.Wait) }

// wait lets some time go by, and what is due at its end happen.
func (d *desk) wait(long time.Duration) {
	d.away(func() {
		time.Sleep(long)
		synctest.Wait()
	})
}

// pass lets some rounds go by.
func (d *desk) pass(rounds int) { d.wait(time.Duration(rounds) * 5 * time.Second) }

func (d *desk) reports(n int) []wire.Report {
	d.t.Helper()
	list := said[wire.Report](d.link, wire.KindReport)
	if len(list) != n {
		d.t.Fatalf("%d reports, want %d", len(list), n)
	}
	return list
}
