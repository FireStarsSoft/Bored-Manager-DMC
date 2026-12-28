package link

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// waits are the times between the tries; the last one goes on. A connection that has held for as long as the last one starts the
// list again. One that ends sooner does not: a controller that breaks at every greeting must not get one each second.
var waits = []time.Duration{time.Second, 2 * time.Second, 5 * time.Second, 10 * time.Second, 20 * time.Second, 30 * time.Second}

// Wait returns the time before the next try after n that failed, up to a fifth more or less.
func Wait(n int) time.Duration {
	w := waits[min(n, len(waits)-1)]
	return w - w/5 + rand.N(2*w/5+1)
}

// Settled tells whether a connection has held for so long that the waits begin again.
func Settled(held time.Duration) bool { return held >= waits[len(waits)-1] }

var errClosed = errors.New("this program has closed the connection")

// Client is a [Link]. One goroutine dials, and goes on as the owner of the connection; two more, for each connection, only read and
// only write. Everybody else talks to it over the channels, and sees state under mu.
type Client struct {
	dial  Dialer
	hello wire.Hello
	stop  context.CancelFunc

	asks  chan *request // taken only while there is a connection: that is how Ask waits for one
	up    chan wire.Welcome
	lines chan wire.Line
	over  chan struct{} // closed at the very end, when nothing of the Client runs any more

	mu    sync.Mutex
	state State
}

// request is one Ask. back has room for its one reply, so nobody waits for an Ask that has given up.
type request struct {
	kind  string
	body  any
	back  chan reply
	n     int64     // its number in the connection that took it
	until time.Time // without an answer by then the connection counts as cut
}

type reply struct {
	answer wire.Answer
	err    error
}

// Start connects, and connects again, until Close, the end of ctx or a [wire.Bye] that is final. The channels are never closed: after
// a final Bye, State and Ask give an error that is an [ErrBye] and says why. A Bye itself does not come through Lines.
//
// d has to give connections whose Close also ends a Read and a Write that wait.
func Start(ctx context.Context, d Dialer, h wire.Hello) *Client {
	ctx, stop := context.WithCancel(ctx)
	c := &Client{
		dial: d, hello: h, stop: stop,
		asks: make(chan *request), up: make(chan wire.Welcome, 1), lines: make(chan wire.Line), over: make(chan struct{}),
		state: State{Since: time.Now()},
	}
	go c.loop(ctx)
	return c
}

func (c *Client) Up() <-chan wire.Welcome { return c.up }

func (c *Client) Lines() <-chan wire.Line { return c.lines }

func (c *Client) State() State {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

// Close ends the connection and returns when nothing is left of it. An ssh that does not end by itself takes [grace].
func (c *Client) Close() error {
	c.stop()
	<-c.over
	return nil
}

// Ask gives [ErrAway] when ctx or the Client ends before there is a connection, and [ErrCut] when that happens later. After an
// ErrLong for an answer the connection is made again; nobody knows whose answer it was, so all that wait get it.
func (c *Client) Ask(ctx context.Context, kind string, body any) (wire.Answer, error) {
	r := &request{kind: kind, back: make(chan reply, 1)}
	if body != nil {
		b, err := json.Marshal(body) // here and not later: the caller may change it after this call
		if err != nil {
			return wire.Answer{}, err
		}
		r.body = json.RawMessage(b)
	}
	if ctx.Err() != nil {
		return wire.Answer{}, ErrAway
	}
	select {
	case c.asks <- r:
	case <-ctx.Done():
		return wire.Answer{}, ErrAway
	case <-c.over:
		if err := c.State().Err; errors.Is(err, ErrBye) {
			return wire.Answer{}, err
		}
		return wire.Answer{}, ErrAway
	}
	select {
	case p := <-r.back:
		return p.answer, p.err
	case <-ctx.Done():
		return wire.Answer{}, ErrCut
	}
}

func (c *Client) loop(ctx context.Context) {
	defer close(c.over)
	defer c.stop()
	for n := 0; ; n++ {
		conn, err := c.dial(ctx)
		exit := 0
		if err == nil {
			var held time.Duration
			held, exit, err = c.use(ctx, conn)
			if Settled(held) {
				n = 0
			}
		}
		switch {
		case errors.Is(err, ErrBye):
			c.failed(err, exit, time.Time{})
			return
		case ctx.Err() != nil:
			c.failed(errClosed, 0, time.Time{})
			return
		}
		d := Wait(n)
		c.failed(err, exit, time.Now().Add(d))
		t := time.NewTimer(d)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			c.failed(errClosed, 0, time.Time{})
			return
		}
		c.mu.Lock()
		c.state.Next = time.Time{}
		c.mu.Unlock()
	}
}

// use works with one connection until it ends, and says how long it was up, the exit code of ssh and why it ended.
func (c *Client) use(ctx context.Context, conn io.ReadWriteCloser) (held time.Duration, exit int, err error) {
	s := &session{c: c, in: make(chan received), out: make(chan []byte)}
	gone := make(chan struct{})
	var both sync.WaitGroup
	both.Go(func() { receive(conn, s.in, gone) })
	both.Go(func() { transmit(conn, s.out, gone) })
	err = s.run(ctx)

	// Say it first: an ssh that hangs takes a while to close.
	held = c.lost(err)
	s.giveUp(err)
	close(gone)
	closed := conn.Close()
	both.Wait()
	var e *exited
	if errors.Is(err, errCut) && errors.As(closed, &e) {
		return held, e.code, e // it knows more: no route, no right, no such program
	}
	return held, 0, err
}

// connected makes the welcome known. State comes first: who hears of it may ask at once.
func (c *Client) connected(w wire.Welcome) {
	c.mu.Lock()
	c.state = State{Up: true, Since: time.Now(), Welcome: w}
	c.mu.Unlock()
	select {
	case <-c.up: // nobody took the one before
	default:
	}
	c.up <- w
}

// lost says that the connection is no longer there, and returns how long it was up.
func (c *Client) lost(err error) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.state.Up {
		return 0
	}
	now := time.Now()
	held := now.Sub(c.state.Since)
	c.state.Up, c.state.Since, c.state.Err = false, now, err
	return held
}

// failed says how the last try ended. Since stays: the connection has been away for longer than this try.
func (c *Client) failed(err error, exit int, next time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.state.Err, c.state.Exit, c.state.Next = err, exit, next
}
