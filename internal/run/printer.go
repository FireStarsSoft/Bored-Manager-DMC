package run

import (
	"io"
	"slices"
	"time"
)

// flushTime is how long a stderr that nobody reads may hold up the start and the end.
const flushTime = 500 * time.Millisecond

// printer writes in a goroutine of its own: a stderr that nobody reads must not stop the beats, or the ticket gets parked. What it
// cannot keep is left out.
type printer struct {
	queue chan line
}

type line struct {
	text    []byte
	written chan struct{} // instead of a text: closed when everything before it is out
}

func newPrinter(w io.Writer) *printer {
	p := &printer{make(chan line, 100)}
	go func() {
		for l := range p.queue {
			if l.written != nil {
				close(l.written)
			} else {
				w.Write(l.text)
			}
		}
	}()
	return p
}

func (p *printer) Write(text []byte) (int, error) {
	select {
	case p.queue <- line{text: slices.Clone(text)}:
	default:
	}
	return len(text), nil
}

// flush waits until everything is out, so that it stands before what comes on other ways.
func (p *printer) flush() {
	limit := time.NewTimer(flushTime)
	defer limit.Stop()
	written := make(chan struct{})
	select {
	case p.queue <- line{written: written}:
	case <-limit.C:
		return
	}
	select {
	case <-written:
	case <-limit.C:
	}
}

// close is the end of it. Nothing may be written after that.
func (p *printer) close() {
	p.flush()
	close(p.queue)
}
