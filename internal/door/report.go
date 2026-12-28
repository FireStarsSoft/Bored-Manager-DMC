package door

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"os"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/pin"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// report connects an agent with the controller, until one of them ends that. rest came with its first line.
func (d *Door) report(ctx context.Context, g *guest, t *tls.Conn, who pin.Fingerprint, ask wire.DoorAsk, rest []byte) outcome {
	machine, why := d.admit(g, who, ask)
	if why != "" {
		return g.refuse(t, why)
	}
	soon, stop := context.WithTimeout(ctx, d.o.Limits.Handshake)
	conn, err := d.enter(soon, machine)
	stop()
	if err != nil {
		g.refuse(t, "the controller does not answer. Try again later")
		return away
	}
	defer conn.Close()
	d.mu.Lock()
	g.inside = conn // who was cut before this gets no further than the answer: g.conn is closed
	d.mu.Unlock()
	d.letIn()
	g.conn.SetDeadline(time.Now().Add(d.o.Limits.Stuck))
	if answer(t, wire.DoorAnswer{OK: true, Machine: machine}) != nil {
		return entered // it has gone, but the controller has seen it
	}
	g.conn.SetDeadline(time.Time{})

	up := make(chan struct{})
	go func() {
		defer close(up)
		d.toController(conn, io.MultiReader(bytes.NewReader(rest), t))
	}()
	d.toAgent(t, conn)
	// The controller has said its last word, or the agent does not take it. The other goroutine still reads, until the agent has closed or
	// this time is over. A deadline would not do: TLS sets another one for its own last word, and what waits for its turn has none.
	defer time.AfterFunc(lastWords, func() {
		g.conn.Close()
		conn.Close()
	}).Stop()
	t.CloseWrite()
	g.closeWrite()
	<-up
	return entered
}

// mostPiece is how much is copied at a time. A record of TLS has no more.
const mostPiece = 16 << 10

// toAgent copies until the controller has closed or the agent takes nothing.
func (d *Door) toAgent(t *tls.Conn, conn net.Conn) {
	b := make([]byte, mostPiece)
	for {
		n, err := conn.Read(b)
		if n > 0 {
			t.SetWriteDeadline(time.Now().Add(d.o.Limits.Stuck))
			if _, err := t.Write(b[:n]); err != nil {
				return
			}
			t.SetWriteDeadline(time.Time{}) // TLS also writes on its own, when it reads
		}
		if err != nil {
			return
		}
	}
}

// toController copies what the agent says, no faster than the limits, and ends when the agent has. Then nobody reads an answer any more.
func (d *Door) toController(conn net.Conn, agent io.Reader) {
	defer conn.Close()
	p := d.pace()
	b := make([]byte, mostPiece)
	for {
		n, err := agent.Read(b)
		for left := b[:n]; len(left) > 0; {
			piece := left
			if i := bytes.IndexByte(left, '\n'); i >= 0 {
				piece = left[:i+1]
			}
			left = left[len(piece):]
			time.Sleep(p.wait(piece, time.Now()))
			conn.SetWriteDeadline(time.Now().Add(d.o.Limits.Stuck))
			if _, err := conn.Write(piece); err != nil {
				if !errors.Is(err, os.ErrDeadlineExceeded) {
					// The controller has closed. What it has said last may still be on its way out, so conn stays open until then.
					io.Copy(io.Discard, agent)
				}
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// pace says how long something has to wait so that no more passes than so many bytes and lines in a second. After a pause a second's worth
// may pass at once: a report can be long, but it does not come often.
type pace struct {
	bytes, lines float64
	free         time.Time // when all that has passed would have done so at an even pace
}

func (d *Door) pace() *pace {
	return &pace{bytes: float64(d.o.Limits.Bytes), lines: float64(d.o.Limits.Lines)}
}

// wait returns the time for a piece with at most one end of a line, and that at its end.
func (p *pace) wait(piece []byte, now time.Time) time.Duration {
	cost := float64(len(piece)) / p.bytes
	if piece[len(piece)-1] == '\n' {
		cost = max(cost, 1/p.lines)
	}
	if begin := now.Add(-time.Second); p.free.Before(begin) {
		p.free = begin
	}
	p.free = p.free.Add(time.Duration(cost * float64(time.Second)))
	return p.free.Sub(now)
}
