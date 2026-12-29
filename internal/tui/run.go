package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// terminal is what Run needs of a terminal in raw mode. One goroutine calls read, that of show all the rest.
type terminal interface {
	Write(p []byte) (int, error)
	size() (width, height int)
	// read returns what was typed. With wait it gives up after that time and returns nothing; without, it waits for ever. After stop
	// it returns errStopped.
	read(wait time.Duration) ([]byte, error)
	stop()
	restore()
	resized() <-chan os.Signal // nil where the system does not tell
}

var errStopped = errors.New("stopped")

const (
	enter = "\x1b[?1049h\x1b[?25l\x1b[?7l" // the second screen, no cursor, no new row at the right edge
	leave = "\x1b[0m\x1b[?7h\x1b[?25h\x1b[?1049l"
)

// patience is how long the screen has to end after a signal.
const patience = 2 * time.Second

// Run shows the screen until the user leaves it, ctx ends or the program is told to end. It gives the terminal back as it was, also
// after a panic, but not after one in a goroutine that s has started itself. Methods of s are called from two goroutines. It asks
// for new numbers each time that refresh has passed; with 0, as often as the controller gets them from its agents.
func Run(ctx context.Context, s Source, in, out *os.File, refresh time.Duration) error {
	// From before raw mode on, so that a signal never ends the program in the middle.
	signals, end, over := make(chan os.Signal, 1), make(chan os.Signal, 1), make(chan struct{})
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(signals)
	t, err := open(in, out)
	if err != nil {
		return err
	}
	defer close(over)
	go pass(signals, end, over, func() {
		t.restore()
		os.Exit(1)
	})
	return show(ctx, s, t, colours(os.Getenv), onlyASCII(os.Getenv, runtime.GOOS), end, refresh)
}

// pass gives show the first signal. When show has not ended soon after it, it hangs in a terminal that takes no more output, and only
// kill can end the program.
func pass(from <-chan os.Signal, to chan<- os.Signal, over <-chan struct{}, kill func()) {
	select {
	case s := <-from:
		to <- s
	case <-over:
		return
	}
	select {
	case <-time.After(patience):
		kill()
	case <-over:
	}
}

// news is what the source answered.
type news struct {
	data, detail *view.Answer
	id           string // of the job that detail is about
	err, missing error
}

// ask gets one of them. It waits.
func ask(ctx context.Context, s Source, id string) news {
	n := news{id: id}
	if n.data, n.err = s.Overview(ctx); n.err == nil && n.data == nil {
		n.err = errors.New("the controller gave no answer")
	}
	if id != "" && n.err == nil {
		if n.detail, n.missing = s.Job(ctx, id); n.missing == nil && n.detail == nil {
			n.missing = errors.New("the controller gave no answer")
		}
	}
	return n
}

// past is what the source answered to a question for Curves.
type past struct {
	question
	data *view.Answer
	err  error
}

// question is one for Curves: of which machine, or of all for the Overview, and over which of view.Spans.
type question struct {
	machine string
	span    int
	end, at time.Time // where the time ends that the controller had then, and when it was asked
}

// recall gets them. It waits.
func recall(ctx context.Context, s Source, q question) past {
	p := past{question: q}
	if p.data, p.err = s.Curves(ctx, q.machine, view.Spans[q.span].Long); p.err == nil && p.data == nil {
		p.err = errors.New("the controller gave no answer")
	}
	return p
}

// show owns the model and the terminal. Three more goroutines only send to it: one reads keys, one asks the source, one asks it for Curves.
// A panic in them comes here, because only here the terminal can be given back.
func show(ctx context.Context, s Source, t terminal, c Colours, ascii bool, end <-chan os.Signal, refresh time.Duration) error {
	ctx, cancel := context.WithCancel(ctx)
	broken, typed, answers, pasts := make(chan string, 3), make(chan Key), make(chan news, 1), make(chan past, 1)
	readEnd := make(chan error, 1)
	reading := make(chan struct{})
	defer func() {
		t.Write([]byte(leave))
		t.restore()
		cancel()
		t.stop()
		<-reading // else it would take the first key that is meant for the shell
	}()
	guard := func(f func()) {
		defer func() {
			if p := recover(); p != nil {
				broken <- fmt.Sprintf("%v\n\n%s", p, debug.Stack())
			}
		}()
		f()
	}
	go func() {
		defer close(reading)
		guard(func() { readEnd <- readKeys(ctx, t, typed) })
	}()
	if _, err := t.Write([]byte(enter)); err != nil {
		return fmt.Errorf("cannot write to the terminal: %w", err)
	}

	m := Model{Focus: Waiting, Every: refresh, Chosen: refresh > 0, Span: 1, Mono: c == None, Whole: ascii}
	var width, height int
	draw := func() error {
		width, height = t.size()
		m.Now, m.Next = time.Now(), time.Time{}
		if m.Away != nil {
			m.Next = s.Next()
		}
		m = m.fit(width, height)
		picture := m.Draw(width, height).Ansi(c)
		if ascii {
			picture = plainly(picture)
		}
		if _, err := t.Write(picture); err != nil {
			return fmt.Errorf("cannot write to the terminal: %w", err)
		}
		return nil
	}

	var asked time.Time
	busy, again := false, false
	poll := time.NewTimer(time.Hour)
	defer poll.Stop()
	plan := func() { // when to ask next. Without an answer it is worth asking often, whatever was chosen: that is how a new connection is seen
		every := m.every()
		if m.Away != nil {
			every = min(max(every, time.Second), 5*time.Second)
		}
		poll.Reset(max(0, time.Until(asked.Add(every))))
	}
	get := func() {
		if busy {
			again = true
			return
		}
		busy, again, asked = true, false, time.Now()
		poll.Stop() // plan sets it after the answer; until then it would only ask for one question more
		id := ""
		if m.Page == Detail {
			id = m.Selected
		}
		go guard(func() { answers <- ask(ctx, s, id) })
	}
	// Curves are asked for beside the rest, one question at a time.
	var last [2]question
	recalling := false
	remember := func() {
		q, due := m.due(last, time.Now())
		if recalling || !due {
			return
		}
		recalling = true
		if m.Page == Machine {
			last[1] = q
		} else {
			last[0] = q
		}
		go guard(func() { pasts <- recall(ctx, s, q) })
	}
	second := time.NewTicker(time.Second)
	defer second.Stop()

	get()
	for {
		if err := draw(); err != nil {
			return err
		}
		remember()
	wait:
		select {
		case <-ctx.Done():
			return nil
		case <-end:
			return nil
		case p := <-broken:
			panic(p)
		case err := <-readEnd:
			return fmt.Errorf("the terminal is gone: %w", err)
		case <-t.resized():
		case <-second.C:
			w, h := t.size()
			if w == width && h == height && m.Away == nil { // nothing on the screen counts seconds
				goto wait
			}
		case <-poll.C:
			get()
			goto wait
		case k := <-typed:
			var do Do
			m, do = m.Press(k)
			switch do {
			case Quit:
				return nil
			case Ask:
				get()
			}
			if (k == KeyFaster || k == KeySlower) && !busy {
				plan()
			}
		case n := <-answers:
			busy = false
			m = m.hear(n, time.Now())
			if plan(); again {
				get()
			}
		case p := <-pasts:
			recalling = false
			m = m.recall(p)
		}
	}
}

// hear puts an answer into the model. Details of a job that is no longer the one of the page are too late.
func (m Model) hear(n news, now time.Time) Model {
	if n.err != nil {
		m.Away = n.err
		return m
	}
	m = m.take(n.data, now)
	if m.Page == Detail && n.id == m.Selected {
		if m.Missing = n.missing; n.missing == nil {
			m.Detail = n.detail
		}
	}
	return m
}

// due is the question for Curves that has to be asked now, if there is one. last are the ones before, for the Overview and for
// the page of a machine. A new minute, or quarter of an hour, has new ones. The page also asks when it has none, and soon again
// when it got none. The Overview waits for the next minute also after a question that failed: its hour is only one column beside the
// numbers of now.
func (m Model) due(last [2]question, now time.Time) (q question, yes bool) {
	if m.Data == nil || m.Away != nil || m.NoCurves || m.Page != Overview && m.Page != Machine {
		return q, false
	}
	before, none := last[0], false
	if q.at = now; m.Page == Machine {
		q.machine, q.span = m.Machine, m.Span
		before, none = last[1], m.Course == nil && m.NoCourse == nil
	}
	q.end = m.newest(q.span)
	again := !q.end.Equal(before.end) || m.Page == Machine && m.NoCourse != nil
	return q, none || before.at.IsZero() || again && now.Sub(before.at) >= 10*time.Second
}

// recall puts Curves into the model. Those of a machine or a time that is no longer on the screen are too late.
func (m Model) recall(p past) Model {
	var u interface{ Unknown() bool }
	switch {
	case errors.As(p.err, &u) && u.Unknown():
		m.NoCurves = true
	case p.machine == "" && p.err == nil:
		m.Hour = p.data
	case m.Page != Machine || p.machine != m.Machine || p.span != m.Span:
	case p.err != nil:
		m.NoCourse = p.err
	default:
		m.Course, m.NoCourse = p.data, nil
	}
	return m
}

// readKeys sends what is typed until the terminal is stopped or gone.
func readKeys(ctx context.Context, t terminal, to chan<- Key) error {
	var rest []byte
	for {
		wait := time.Duration(0)
		if len(rest) > 0 {
			wait = escapeTime
		}
		b, err := t.read(wait)
		if err != nil {
			return err
		}
		var keys []Key
		keys, rest = parse(append(rest, b...), len(b) == 0)
		for _, k := range keys {
			select {
			case to <- k:
			case <-ctx.Done():
				return errStopped
			}
		}
	}
}
