package link

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

const (
	helloTime  = 30 * time.Second // from the start of ssh to the welcome; ssh itself gives up after 10 seconds without a network
	answerTime = 20 * time.Second // when the controller names no usable time
	mostLines  = 64               // so many lines of the controller wait here until somebody takes them
)

var errCut = errors.New("the connection was cut")

// session is one connection. All of it belongs to the goroutine of the Client.
type session struct {
	c   *Client
	in  chan received
	out chan []byte

	welcome bool // it has come: requests can go
	refusal string
	patient time.Duration // for an answer
	limit   *time.Timer   // for the welcome, then for the oldest request
	n       int64
	pending []*request // without an answer, the oldest first
	frames  [][]byte   // to be written
	lines   []wire.Line
}

type received struct {
	line wire.Line
	err  error
}

// receive only reads. The end of the connection is what it finds last, after every line that came before.
func receive(r io.Reader, in chan<- received, gone <-chan struct{}) {
	lines := wire.NewReader(r, wire.MostAnswer)
	next := lines.First
	for {
		l, err := next()
		if errors.Is(err, wire.ErrForm) {
			continue // such as what a login script prints
		}
		next = lines.Next
		select {
		case in <- received{l, err}:
		case <-gone:
			return
		}
		if err != nil {
			return
		}
	}
}

// transmit only writes. It tells nobody of an error: a controller that says Bye and closes would otherwise not be heard. What
// was not written gets no answer, and that ends the connection if nothing else does.
func transmit(w io.Writer, out <-chan []byte, gone <-chan struct{}) {
	for {
		select {
		case b := <-out:
			if _, err := w.Write(b); err != nil {
				return
			}
		case <-gone:
			return
		}
	}
}

// run returns why the connection has to end.
func (s *session) run(ctx context.Context) error {
	var hello bytes.Buffer
	if err := wire.Write(&hello, wire.KindHello, 0, s.c.hello); err != nil {
		return err
	}
	s.frames = append(s.frames, hello.Bytes())
	s.limit = time.NewTimer(helloTime)
	defer s.limit.Stop()
	for {
		// A nil channel is never ready: each case is there only when it has something to do.
		var asks chan *request
		if s.welcome {
			asks = s.c.asks
		}
		var out chan []byte
		var frame []byte
		if len(s.frames) > 0 {
			out, frame = s.out, s.frames[0]
		}
		var lines chan wire.Line
		var line wire.Line
		if len(s.lines) > 0 {
			lines, line = s.c.lines, s.lines[0]
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.limit.C:
			if !s.welcome {
				return fmt.Errorf("the controller did not greet within %s", view.Lasts(helloTime))
			}
			return fmt.Errorf("the controller did not answer within %s", view.Lasts(s.patient))
		case r := <-asks:
			s.send(r)
		case out <- frame:
			s.frames = s.frames[1:]
		case lines <- line:
			s.lines = s.lines[1:]
		case m := <-s.in:
			if err := s.take(m); err != nil {
				return err
			}
		}
	}
}

func (s *session) send(r *request) {
	s.n++
	r.n = s.n
	most := wire.MostCommand
	if wire.May(wire.Agent, r.kind) {
		most = wire.MostReport
	}
	var b bytes.Buffer
	if err := wire.Write(&b, r.kind, r.n, r.body); err != nil {
		r.back <- reply{err: err}
		return
	}
	if b.Len()-1 > most { // without its end
		r.back <- reply{err: ErrLong}
		return
	}
	r.until = time.Now().Add(s.patient)
	s.pending = append(s.pending, r)
	s.frames = append(s.frames, b.Bytes())
	s.await()
}

// await sets the time for the oldest request.
func (s *session) await() {
	if len(s.pending) == 0 {
		s.limit.Stop()
		return
	}
	s.limit.Reset(time.Until(s.pending[0].until))
}

// take reads one line of the controller, or the end. An error ends the connection.
func (s *session) take(m received) error {
	l := m.line
	switch {
	case errors.Is(m.err, wire.ErrLong):
		return ErrLong
	case m.err != nil && s.refusal != "":
		return errors.New(s.refusal)
	case m.err != nil:
		return errCut
	case l.Kind == wire.KindBye:
		var b wire.Bye
		if err := json.Unmarshal(l.Body, &b); err != nil {
			return unreadable(l.Kind, err)
		}
		reason := cmp.Or(b.Reason, s.refusal, "it gives no reason")
		if b.Again {
			return errors.New("the controller ended the connection: " + reason)
		}
		return fmt.Errorf("%w: %s", ErrBye, reason)
	case l.Kind == wire.KindAnswer:
		var a wire.Answer
		if err := json.Unmarshal(l.Body, &a); err != nil {
			return unreadable(l.Kind, err)
		}
		if !s.welcome {
			s.refusal = a.Reason // instead of a welcome; the Bye that follows says whether it is final
			return nil
		}
		if i := slices.IndexFunc(s.pending, func(r *request) bool { return r.n == l.N }); i >= 0 {
			s.pending[i].back <- reply{answer: a}
			s.pending = slices.Delete(s.pending, i, i+1)
			s.await()
		}
	case !s.welcome && l.Kind == wire.KindWelcome:
		var w wire.Welcome
		if err := json.Unmarshal(l.Body, &w); err != nil {
			return unreadable(l.Kind, err)
		}
		s.welcome, s.patient = true, answerTime
		if d := time.Duration(w.Answer) * time.Millisecond; d >= 100*time.Millisecond && d <= time.Hour {
			s.patient = d
		}
		s.await()
		s.c.connected(w)
	case s.welcome:
		if len(s.lines) == mostLines {
			return errors.New("nobody here takes what the controller says")
		}
		s.lines = append(s.lines, l)
	}
	return nil
}

func unreadable(kind string, err error) error {
	return fmt.Errorf("the controller sent a line %q that cannot be read: %w", kind, err)
}

// giveUp ends the requests that have no answer. After a Bye that is final they get ErrCut too, for they may have arrived; the next
// Ask says the rest.
func (s *session) giveUp(why error) {
	err := ErrCut
	if errors.Is(why, ErrLong) {
		err = ErrLong
	}
	for _, r := range s.pending {
		r.back <- reply{err: err}
	}
}
