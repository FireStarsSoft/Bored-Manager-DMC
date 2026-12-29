package door

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"fmt"
	"io"
	"slices"
	"sync/atomic"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// call is one connection that the owner wants to a machine, from his line to its end. The agent there is told a token and comes with it on
// a connection of its own.
type call struct {
	who   pin.Fingerprint // the agent that was called. The token is good only for it
	do    string          // and for this, which is also what the agent then wants
	token string
	came  chan arrival // gets one, and has room for it

	// Guarded by Door.mu.
	settled bool   // came has got it, or will at once: the token is good for nothing any more
	agent   *guest // that has come
}

// arrival is the agent at the door, or the reason why it is not.
type arrival struct {
	why   string
	lacks string // see Answer
	at    string // of one that is asked for direct connections, in place of all below
	g     *guest
	t     *tls.Conn
	rest  []byte        // came with its first line
	over  chan struct{} // to be closed when g is not needed any more
}

// settle ends the waiting of the owner, once. The caller has Door.mu.
func (c *call) settle(a arrival) {
	if !c.settled {
		c.settled, c.agent = true, a.g
		c.came <- a
	}
}

// call connects the owner with a machine, through the agent there. rest came with his line.
func (d *Door) call(owner *guest, machine string, rest []byte) {
	c, no := d.ring(machine, wire.DoorLine{Do: wire.DoCarry, Machine: machine})
	if no.why != "" {
		owner.finish(owner.conn, Answer{Why: no.why, Lacks: no.lacks})
		return
	}
	defer d.forget(c)
	a := d.await(c, machine)
	if a.why != "" {
		owner.finish(owner.conn, Answer{Why: a.why, Lacks: a.lacks})
		return
	}
	defer close(a.over)
	for _, g := range []*guest{a.g, owner} {
		g.conn.SetDeadline(time.Now().Add(d.o.Limits.Stuck))
	}
	if answer(a.t, wire.DoorAnswer{OK: true, Machine: machine}) != nil {
		owner.finish(owner.conn, Answer{Why: "the connection from " + machine + " was cut", Lacks: LacksAgent})
		return
	}
	if answer(owner.conn, Answer{OK: true}) == nil {
		d.couple(a, owner, rest)
	}
}

// await returns the agent that was called, or why it is not here.
func (d *Door) await(c *call, machine string) arrival {
	defer time.AfterFunc(d.o.Limits.Pair, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		c.settle(arrival{why: fmt.Sprintf("%s was called, and has not come within %s", machine, view.Lasts(d.o.Limits.Pair)), lacks: LacksAgent})
	}).Stop()
	return <-c.came
}

// carries is how many connections of the owner there are, with those that are only called. The caller has mu.
func (m *traffic) carries() (n int) {
	for _, c := range m.calls {
		if c.do == wire.DoCarry {
			n++
		}
	}
	return n
}

// ring asks the agent of a machine to come, with this line and a token in it. When no says nothing, the caller waits for it.
func (d *Door) ring(machine string, line wire.DoorLine) (c *call, no arrival) {
	d.mu.Lock()
	defer d.mu.Unlock()
	all, carries := 0, line.Do == wire.DoCarry
	for _, m := range d.machines {
		all += m.carries()
	}
	m, most := d.machines[machine], d.o.Limits
	switch {
	case d.over:
		return nil, arrival{why: "the door stops", lacks: LacksDoor}
	case !d.pins.has(machine):
		return nil, unknown(machine)
	case m == nil || len(m.stands.in) == 0:
		return nil, arrival{why: fmt.Sprintf("no agent of %s waits at the door. It is off, asleep or cut off, or its agent does not run", machine), lacks: LacksAgent}
	case carries && m.carries() >= most.Carries:
		return nil, arrival{why: fmt.Sprintf("%s has %d connections through the door already, and more are not possible", machine, m.carries()), lacks: LacksPlace}
	case carries && all >= most.AllCarries:
		return nil, arrival{why: fmt.Sprintf("the door carries %d connections already, and more are not possible", all), lacks: LacksPlace}
	}
	agent := m.stands.in[0]
	c = &call{who: agent.who, do: line.Do, token: rand.Text(), came: make(chan arrival, 1)}
	line.Token = c.token
	select {
	case agent.calls <- line:
	default: // the ones before are still on their way
		return nil, arrival{why: "the agent of " + machine + " does not take the call", lacks: LacksAgent}
	}
	m.calls = append(m.calls, c)
	return c, arrival{}
}

func unknown(machine string) arrival {
	return arrival{why: fmt.Sprintf("no machine with the name %s has joined at the door", machine), lacks: LacksMachine}
}

// forget is for a call that has ended.
func (d *Door) forget(c *call) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, m := range d.machines {
		m.calls = slices.DeleteFunc(m.calls, func(o *call) bool { return o == c })
	}
}

// waits returns the call that waits for this token from this key, or nil. The caller has mu.
func (d *Door) waits(who pin.Fingerprint, token string) *call {
	for _, m := range d.machines {
		for _, c := range m.calls {
			if !c.settled && c.token == token && c.who == who {
				return c
			}
		}
	}
	return nil
}

// decline: an agent does not come.
func (d *Door) decline(who pin.Fingerprint, token string, no arrival) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if c := d.waits(who, token); c != nil {
		c.settle(no)
	}
}

// carry is an agent that comes because it was called. What the owner's goroutine does with its connection ends before this returns.
func (d *Door) carry(g *guest, t *tls.Conn, who pin.Fingerprint, ask wire.DoorAsk, rest []byte) outcome {
	a := arrival{g: g, t: t, rest: rest, over: make(chan struct{})}
	d.mu.Lock()
	c := d.waits(who, ask.Token)
	if c != nil && c.do != ask.Want {
		c = nil
	}
	if c != nil {
		c.settle(a)
		d.stopWaiting(g)
		d.seen.letIn++
	}
	d.mu.Unlock()
	if c == nil {
		return g.refuse(t, "nobody waits for this token. It is good once, for a short time, and only for the agent that was called")
	}
	<-a.over
	return entered
}

// couple copies both ways until both sides have ended. ssh needs that the end of one is only half of the end. There is no limit for an
// owner who takes nothing: an ssh that somebody has paused may do that for an hour, and it holds nobody up but its own machine. An agent
// has one: while the door waits for it to take something, nobody sees that the owner has gone. And when the owner has ended his side, he
// may be gone altogether, and an agent that then neither says anything nor ends would keep the place.
//
// A connection that was closed between two records of TLS, without the word for it, looks like one that has ended well. ssh tells them apart.
func (d *Door) couple(a arrival, owner *guest, rest []byte) {
	for _, g := range []*guest{a.g, owner} {
		g.conn.SetDeadline(time.Time{})
	}
	pass := func(to io.Writer, first []byte, from io.Reader, end func() error) {
		_, err := io.Copy(to, io.MultiReader(bytes.NewReader(first), from))
		if err == nil {
			err = end()
		}
		if err != nil { // cut, or nobody takes it any more
			a.g.conn.Close()
			owner.conn.Close()
		}
	}
	agent := &fading{t: a.t, silent: d.o.Limits.Silent}
	up := make(chan struct{})
	go func() {
		defer close(up)
		pass(owner.conn, a.rest, agent, owner.closeWrite)
	}()
	pass(patient{t: a.t, silent: d.o.Limits.Silent}, rest, owner.conn, func() error {
		agent.hurry()
		a.t.SetWriteDeadline(time.Now().Add(d.o.Limits.Silent)) // for an answer that TLS writes while it reads: CloseWrite waits for that one first
		return a.t.CloseWrite()
	})
	<-up
}

// patient writes to an agent. No Write waits longer than silent.
type patient struct {
	t      *tls.Conn
	silent time.Duration
}

func (p patient) Write(b []byte) (int, error) {
	p.t.SetWriteDeadline(time.Now().Add(p.silent))
	n, err := p.t.Write(b)
	if err == nil {
		p.t.SetWriteDeadline(time.Time{}) // TLS also writes on its own, when it reads
	}
	return n, err
}

// fading reads from an agent. From hurry on, no Read waits longer than silent.
type fading struct {
	t       *tls.Conn
	silent  time.Duration
	hurried atomic.Bool
}

func (f *fading) Read(b []byte) (int, error) {
	if f.hurried.Load() {
		f.limit()
	}
	return f.t.Read(b)
}

// hurry also reaches a Read that waits already.
func (f *fading) hurry() {
	f.hurried.Store(true)
	f.limit()
}

func (f *fading) limit() { f.t.SetReadDeadline(time.Now().Add(f.silent)) }
