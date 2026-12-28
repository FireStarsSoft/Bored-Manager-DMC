package hold

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// Asked is what [Start] needs to have a command done on another computer.
type Asked struct {
	Request Request // Want, Out and Err are filled in here
	Dial    func(context.Context) (io.ReadWriteCloser, error)
	Said    func(error) string // the words of what stood behind a connection, from the error of its Close; or nil
	Times   Times
	In      io.Reader
	Out     io.Writer
	Err     io.Writer
	Note    func(string) // for the person who waits; never after the end of Wait
}

// End is how a call ended: a last State, or one with a word of its own.
type End struct {
	State
	Started bool // the command was started, as far as is known here
	Seen    bool // with Left: it has said that it runs
}

// More words for State.What, for an end on this side.
const (
	Away   = "away"   // nobody has greeted, so nothing was sent; see Why
	Called = "called" // off, before anything was sent
	Left   = "left"   // the command goes on without this side, or may do so; see Seen
)

// Call is dmc run --there: it keeps up the connection to one command until that has ended.
type Call struct {
	a    Asked
	name string // of the job, for a person
	ctx  context.Context
	quit context.CancelFunc // nobody waits for the command any more
	end  chan End

	mu    sync.Mutex
	news  chan struct{}
	sent  bool          // the command may have arrived
	since time.Duration // it was sent first at this time of clock
	line  *line         // while there is a connection over which it was sent
	stops int           // so often the command has to be told to end
	in    []byte        // of stdin, from base on
	base  int64
	eof   bool

	got    [2]int64 // of stdout and stderr; only for the goroutine of run
	known  bool     // the command was there: from now on it is not started again
	broken bool     // our own stdout or stderr takes nothing more
	among  bool     // it was said who else works in the folder
}

// Start begins a call and returns at once.
func Start(a Asked) *Call {
	c := &Call{a: a, name: a.Request.Job, end: make(chan End, 1), news: make(chan struct{})}
	c.ctx, c.quit = context.WithCancel(context.Background())
	go func() { c.end <- c.run() }()
	return c
}

// Wait returns when the command has ended, or nobody can or wants to wait for it. It is called once.
func (c *Call) Wait() End { return <-c.end }

// Stop asks the command to end; the second time it is ended. Without a connection it cannot be told: then the call ends, and the
// command goes on.
func (c *Call) Stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.line == nil {
		c.quit()
		return
	}
	c.stops++
	c.changed()
}

// Leave ends the call and says nothing to the other side. For the command that is a cut.
func (c *Call) Leave() { c.quit() }

// changed is called with mu held.
func (c *Call) changed() {
	close(c.news)
	c.news = make(chan struct{})
}

func (c *Call) run() End {
	defer func() {
		c.mu.Lock() // see read
		c.quit()
		c.mu.Unlock()
	}()
	first := time.Now().Add(c.a.Times.First)
	greeted, down, try := false, "", 0
	for {
		l, err := c.connect(first, greeted)
		if err == nil {
			greeted = true
			var end *End
			up := func() {
				if down != "" {
					c.a.Note("the line is up again")
				}
				down, try = "", 0
			}
			if end, err = c.talk(l, up); end != nil {
				return *end
			}
		}
		c.mu.Lock()
		sent := c.sent
		c.mu.Unlock()
		var never *neverError
		switch {
		case c.ctx.Err() != nil && sent:
			return End{State: State{What: Left}, Started: true, Seen: c.known}
		case c.ctx.Err() != nil:
			return End{State: State{What: Called}}
		case !greeted && (errors.As(err, &never) || !time.Now().Before(first)):
			return End{State: State{What: Away, Why: err.Error()}}
		}
		if text := err.Error(); text != down { // the same again is no news
			down = text
			switch {
			case c.known:
				c.a.Note(fmt.Sprintf("the line is down: %s\n%s goes on over there. Trying again", text, c.name))
			case sent:
				c.a.Note(fmt.Sprintf("the line is down: %s\n%s may run there. Trying again", text, c.name))
			default:
				c.a.Note(text + "\nTrying again")
			}
		}
		pause := c.a.Times.Again[min(try, len(c.a.Times.Again)-1)]
		if !greeted {
			pause = min(pause, time.Until(first)) // the last try comes when the time is over
		}
		select {
		case <-time.After(pause):
		case <-c.ctx.Done():
		}
		try++
	}
}

// neverError is that of a connection that cannot even be tried.
type neverError struct{ error }

// connect waits for the first line of the other side. An error has the words of ssh.
func (c *Call) connect(first time.Time, greeted bool) (*line, error) {
	if c.ctx.Err() != nil {
		return nil, c.ctx.Err()
	}
	conn, err := c.a.Dial(c.ctx)
	if err != nil {
		return nil, &neverError{err}
	}
	silence := c.a.Times.Silence
	if !greeted {
		silence = min(silence, max(time.Until(first), time.Second))
	}
	l := newLine(conn, silence)
	defer context.AfterFunc(c.ctx, l.close)()
	g, err := greeting(l.r)
	if err != nil {
		return nil, c.why(l, err)
	}
	l.silence = c.a.Times.Silence
	if g.Hold != Language {
		l.close()
		who := "dmc on this computer"
		if g.Hold < Language {
			who = "dmc-agent over there"
		}
		return nil, &neverError{fmt.Errorf("this dmc and dmc-agent %s over there do not understand each other (%d and %d). %s needs a newer version", g.Version, Language, g.Hold, who)}
	}
	return l, nil
}

// why ends a connection that has failed with err and says what is known of the reason.
func (c *Call) why(l *line, err error) error {
	l.close()
	switch {
	case l.mute:
		err = fmt.Errorf("nothing came for %v", l.silence.Round(time.Second))
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.ErrClosedPipe):
		err = errors.New("the connection was cut")
	}
	if c.a.Said != nil {
		if said := c.a.Said(l.closed); said != "" {
			return errors.New(said)
		}
	}
	return err
}

// talk goes on with the command over one connection. The first result is nil when that was cut. up is called when the command answers.
func (c *Call) talk(l *line, up func()) (*End, error) {
	defer l.close()
	defer context.AfterFunc(c.ctx, l.close)()
	q := c.a.Request
	q.Want, q.Out, q.Err = wantRun, c.got[0], c.got[1]
	c.mu.Lock()
	if c.ctx.Err() != nil {
		c.mu.Unlock()
		return nil, c.ctx.Err()
	}
	if q.Again = c.sent; !c.sent {
		c.since = clock()
	}
	if c.known || clock()-c.since > c.a.Times.Keep { // for so long the other side knows what it has started; see record
		q.Want, q.Args, q.Env = wantBack, nil, nil
	}
	c.sent, c.line = true, l // from here on a Stop reaches the command, now or with the next connection
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.line = nil
		c.mu.Unlock()
	}()
	if err := writeLine(l.c, q); err != nil {
		return nil, c.why(l, err)
	}
	go l.beat(c.a.Times.Beat)

	var said State
	for {
		kind, data, err := l.get()
		if err != nil {
			return nil, c.why(l, err)
		}
		switch kind {
		case output:
			c.print(0, c.a.Out, data)
		case errput:
			c.print(1, c.a.Err, data)
		case usedKind:
			n, _ := strconv.ParseInt(string(data), 10, 64)
			c.used(n)
		case toldKind:
			var s State
			if err := json.Unmarshal(data, &s); err != nil {
				return nil, c.why(l, err)
			}
			if s.What != running {
				if s.What == Refused && !s.Never && (c.known || q.Again && s.Code == 69) {
					return nil, errors.New(s.Why) // it may run all the same, only this connection does not get to it
				}
				if !c.broken {
					l.put(taken, nil)
					c.drain(l)
				}
				return &End{State: s, Started: s.What == Ended && s.Unable == 0 || s.What == Lost}, nil
			}
			if !c.known {
				c.known = true
				go c.read()
			}
			if said.What == "" {
				up()
				go c.write(l, s)
			}
			c.explain(said, s)
			said = s
		}
	}
}

// explain says what a person would wonder about.
func (c *Call) explain(old, s State) {
	if s.Slept > 0 && old.What == "" {
		c.a.Note(fmt.Sprintf("%s was suspended for %v because nobody was connected to it. It goes on", c.name, time.Duration(s.Slept)*time.Second))
	}
	if s.Among != "" && !c.among {
		c.among = true
		c.a.Note(s.Among)
	}
	if s.Full != old.Full {
		if s.Full != "" {
			c.a.Note(s.Full + ". It waits until there is room")
		} else if old.What != "" {
			c.a.Note("there is room again for the output of " + c.name)
		}
	}
	if s.Firm != old.Firm && s.Firm != "" {
		c.a.Note(s.Firm + ". " + c.name + " went on without a connection")
	}
	if s.Times != old.Times && s.Times != "" {
		c.a.Note(s.Times + ". " + c.name + " keeps the times from before")
	}
}

// drain waits a moment for the other side to hang up, so that the last word to it arrives.
func (c *Call) drain(l *line) {
	defer time.AfterFunc(2*time.Second, l.close).Stop()
	for {
		if _, _, err := l.get(); err != nil {
			return
		}
	}
}

// print gives the output on. When nobody reads it here any more, the command goes on all the same, and its output is kept over there.
func (c *Call) print(i int, w io.Writer, b []byte) {
	c.got[i] += int64(len(b))
	if _, err := w.Write(b); err != nil {
		c.broken = true
	}
}

// used forgets what the command has read of stdin.
func (c *Call) used(n int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if skip := min(n-c.base, int64(len(c.in))); skip > 0 {
		c.in, c.base = c.in[skip:], c.base+skip
		c.changed()
	}
}

// read takes stdin as far as there is room on the way. It begins only when the command runs: nobody else could have it back.
func (c *Call) read() {
	b := make([]byte, oneFrame)
	for {
		c.mu.Lock()
		full, news := len(c.in) >= window, c.news
		c.mu.Unlock()
		if full {
			select {
			case <-news:
				continue
			case <-c.ctx.Done():
				return
			}
		}
		n, err := c.a.In.Read(b)
		c.mu.Lock()
		c.in = append(c.in, b[:n]...)
		switch {
		case err == nil:
		case c.isEnd(err):
			c.eof = true
		case c.ctx.Err() == nil:
			// Nothing says that this was all. With a clean end a script would run to its middle, and its exit code be 0.
			c.stops++
			c.a.Note(fmt.Sprintf("stdin cannot be read any more: %v. %s is asked to end, because the rest is missing", err, c.name))
		}
		c.changed()
		c.mu.Unlock()
		if err != nil {
			return
		}
	}
}

// isEnd tells the regular end of stdin from a trouble with it. A program can be started without one, and one in the background gets EIO
// from its terminal, as from a broken disk.
func (c *Call) isEnd(err error) bool {
	if errors.Is(err, io.EOF) || errors.Is(err, os.ErrInvalid) || errors.Is(err, os.ErrClosed) || errors.Is(err, noStdin) {
		return true
	}
	f, ok := c.a.In.(*os.File)
	if !ok || !errors.Is(err, syscall.EIO) {
		return false
	}
	i, err := f.Stat()
	return err == nil && i.Mode()&os.ModeCharDevice != 0
}

// write sends stdin from where the other side has it, and what it has not heard of the wish to end.
func (c *Call) write(l *line, s State) {
	at, stops, ended := s.In, s.Stops, false
	for {
		c.mu.Lock()
		stop1, news := c.stops > stops, c.news
		b := c.in[min(max(at-c.base, 0), int64(len(c.in))):]
		b = slices.Clone(b[:min(len(b), oneFrame)])
		end := c.eof && len(b) == 0 && !ended
		c.mu.Unlock()
		var err error
		switch {
		case stop1:
			stops++
			err = l.put(stop, nil)
		case len(b) > 0:
			at += int64(len(b))
			err = l.put(input, b)
		case end:
			ended = true
			err = l.put(inputZ, nil)
		default:
			select {
			case <-news:
			case <-l.gone:
				return
			}
		}
		if err != nil {
			l.close()
			return
		}
	}
}
