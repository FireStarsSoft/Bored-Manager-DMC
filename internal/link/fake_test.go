package link

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

var hello = wire.Hello{Proto: wire.Proto, Version: "0.1.0", Machine: "win-1", Who: "c1"}

var welcome = wire.Welcome{Proto: wire.Proto, Version: "0.1.0", Beat: 30000, Answer: 20000, Round: 5000}

// desk is the other side: each connection that the Client opens comes out of conns. It fails while down is set.
type desk struct {
	conns chan *peer
	mu    sync.Mutex // guards all below
	tries int
	down  error
}

func newDesk() *desk { return &desk{conns: make(chan *peer, 100)} }

func (d *desk) dial(context.Context) (io.ReadWriteCloser, error) {
	d.mu.Lock()
	d.tries++
	down := d.down
	d.mu.Unlock()
	if down != nil {
		return nil, down
	}
	here, there := net.Pipe()
	d.conns <- &peer{Conn: there, r: bufio.NewReaderSize(there, 1<<20)}
	return here, nil
}

// goes sets down from now on; nil: it answers again.
func (d *desk) goes(down error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.down = down
}

// tried is how often the Client has tried to connect. What it does at this moment is counted after synctest.Wait.
func (d *desk) tried() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.tries
}

// peer is the controller at the end of one connection.
type peer struct {
	net.Conn
	r *bufio.Reader
}

func (p *peer) next(t *testing.T) wire.Line {
	t.Helper()
	text, err := p.r.ReadString('\n')
	if err != nil {
		t.Fatalf("the controller reads %q: %v", text, err)
	}
	var l wire.Line
	if err := json.Unmarshal([]byte(text), &l); err != nil {
		t.Fatal(err)
	}
	return l
}

func (p *peer) say(t *testing.T, kind string, n int64, body any) {
	t.Helper()
	if err := wire.Write(p, kind, n, body); err != nil {
		t.Errorf("the controller says %s: %v", kind, err)
	}
}

// greet takes the hello and sends the welcome.
func (d *desk) greet(t *testing.T) *peer {
	t.Helper()
	p := <-d.conns
	if l := p.next(t); l.Kind != wire.KindHello || l.N != 0 || !strings.Contains(string(l.Body), `"who":"c1"`) {
		t.Errorf("the first line is %s %d %s", l.Kind, l.N, l.Body)
	}
	p.say(t, wire.KindWelcome, 0, welcome)
	return p
}

// result is what an Ask in the background brings.
type result struct {
	wire.Answer
	err error
}

func ask(c *Client, ctx context.Context, kind string, body any) <-chan result {
	back := make(chan result, 1)
	go func() {
		a, err := c.Ask(ctx, kind, body)
		back <- result{a, err}
	}()
	return back
}

func wants(t *testing.T, what string, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Errorf("%s: %v, want %v", what, got, want)
	}
}

func contains(t *testing.T, text any, part string) {
	t.Helper()
	s, _ := text.(string)
	if err, ok := text.(error); ok {
		s = err.Error()
	}
	if !strings.Contains(s, part) {
		t.Errorf("%q is missing in %q", part, s)
	}
}

// ready tells whether something is there without waiting.
func ready[T any](c <-chan T) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}
