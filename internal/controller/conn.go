package controller

import (
	"bytes"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

const (
	mostFrames = 64                        // so many lines wait for a connection that is slow to take them
	mostBytes  = 2 * (wire.MostAnswer + 1) // and so much, with the one that is being written: the longest answer behind another one
	farewell   = 2 * time.Second           // between the last line and the end of the connection
	mostOfAKey = 100                       // connections of one key that is not the owner's: more than CI has jobs, and few enough for a small computer
)

// conn is one connection. gate and hello are set by the goroutine that reads, before the loop hears of the connection, and never
// change after that.
type conn struct {
	rw    io.ReadWriteCloser
	gate  wire.Gate
	hello wire.Hello

	out   chan frame
	bytes atomic.Int64  // of the lines that are not written yet
	over  chan struct{} // closed with rw
	once  sync.Once

	// Of the loop.
	outdated bool                 // an agent that speaks an older language: its machines take no new job
	reported bool                 // a report has been used
	off      map[string]time.Time // an agent: since when each machine is off, without a break

	shown string       // an agent: the seats that it has, as they were sent
	seats []wire.Watch // and those themselves
	here  []wire.Here  // an agent: what it has heard of its machines
	job   string       // a command: the one that it waits for or works in
	waits bool         // it has not heard yet that the work may start
	place string       // what it knows of its place, see place
	heard time.Time    // when it heard that
}

type frame struct {
	line []byte
	last bool // what is put behind it is never written
}

// connect starts the two goroutines of a connection. With [noGate] its first line has to say who is there.
func (c *Controller) connect(rw io.ReadWriteCloser, g wire.Gate) {
	k := &conn{rw: rw, gate: g, out: make(chan frame, mostFrames), over: make(chan struct{})}
	c.mu.Lock()
	c.open[k] = g
	c.mu.Unlock()
	c.all.Go(func() { k.write(c.over) })
	c.all.Go(func() {
		c.listen(k)
		c.mu.Lock()
		delete(c.open, k)
		c.mu.Unlock()
	})
}

// opens sets the gate of a connection. It is false when there are too many with the same key. Those of the owner are not counted.
func (c *Controller) opens(k *conn, g wire.Gate) bool {
	k.gate = g
	c.mu.Lock()
	defer c.mu.Unlock()
	same := 0
	for _, o := range c.open {
		if o == g {
			same++
		}
	}
	if g.Role != wire.Owner && same >= mostOfAKey {
		return false
	}
	c.open[k] = g
	return true
}

// hangUp closes all connections.
func (c *Controller) hangUp() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.open {
		k.close()
	}
}

// name is what only one connection can have at a time; empty: any number of these can be there. A role that only reads has none,
// so it cannot push out a command by using its name.
func (k *conn) name() string {
	switch {
	case k.gate.Role == wire.Agent:
		return "agent " + k.gate.Machine
	case k.hello.Who != "" && wire.May(k.gate.Role, wire.KindHold):
		return "command " + k.hello.Who
	}
	return ""
}

func (k *conn) close() {
	k.once.Do(func() {
		close(k.over)
		k.rw.Close()
	})
}

// write sends what is in out. When the controller ends it adds a Bye.
func (k *conn) write(ends <-chan struct{}) {
	for {
		select {
		case <-k.over:
			return
		case <-ends:
			ends = nil
			k.bye(true, "the controller stops")
		case f := <-k.out:
			if _, err := k.rw.Write(f.line); err != nil {
				return // what the other side said before it went is still read, such as the end of its work
			}
			k.bytes.Add(-int64(len(f.line)))
			if f.last {
				k.finish()
				return
			}
		}
	}
}

// finish ends the connection after its last line. Closing it at once can take that line away from the other side when that one is
// just writing, so it is asked to close first. One that does not is closed by the timer of put.
func (k *conn) finish() {
	if half, ok := k.rw.(interface{ CloseWrite() error }); ok && half.CloseWrite() == nil {
		return
	}
	k.close()
}

// say sends a line. It never waits. It is false when the line is longer than the other side takes.
func (k *conn) say(kind string, n int64, body any) bool { return k.put(kind, n, body, false) }

// answer sends the answer to line n.
func (k *conn) answer(n int64, a wire.Answer) {
	if !k.say(wire.KindAnswer, n, a) {
		k.say(wire.KindAnswer, n, wire.Answer{Code: codeInvalid, Reason: "the answer is too long: ask for less, such as fewer jobs or a shorter time"})
	}
}

// bye sends the last line. again: it is worth it to try again.
func (k *conn) bye(again bool, reason string) {
	k.put(wire.KindBye, 0, wire.Bye{Again: again, Reason: reason}, true)
}

func (k *conn) put(kind string, n int64, body any, last bool) bool {
	var b bytes.Buffer
	if err := wire.Write(&b, kind, n, body); err != nil {
		k.close() // there are only plain values, so it does not happen; the other side then asks again
		return true
	}
	if b.Len()-1 > wire.MostAnswer {
		return false
	}
	if k.bytes.Add(int64(b.Len())) > mostBytes {
		k.close()
		return true
	}
	select {
	case k.out <- frame{b.Bytes(), last}:
		if last {
			time.AfterFunc(farewell, k.close)
		}
	default:
		k.close() // nobody takes its lines
	}
	return true
}
