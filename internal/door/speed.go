package door

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/speed"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// speed measures the way to a machine and back, one after the other, each on a connection of its own that the agent opens. One
// measurement at a time: two would measure each other.
func (d *Door) speed(owner *guest, ask Ask) {
	owner.conn.SetDeadline(time.Time{})
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go func() { // he says nothing more, so this ends when he goes
		io.Copy(io.Discard, owner.conn)
		stop()
	}()
	r, no := d.measure(ctx, ask, func() error {
		owner.conn.SetWriteDeadline(time.Now().Add(d.o.Limits.Stuck))
		return answer(owner.conn, Answer{OK: true})
	})
	if no.why != "" {
		owner.finish(owner.conn, Answer{Why: no.why, Lacks: no.lacks})
		return
	}
	owner.finish(owner.conn, Answer{OK: true, Speed: r})
}

// measure is both ways. begins is called when the agent is there for the first one.
func (d *Door) measure(ctx context.Context, ask Ask, begins func() error) (_ *speed.Result, no arrival) {
	machine := ask.Machine
	if no := d.claim(ask); no.why != "" {
		return nil, no
	}
	began := false
	defer func() { d.unclaim(began) }()
	r := &speed.Result{Format: speed.Format, Machine: machine, At: time.Now().UTC().Truncate(time.Second), Streams: 1}
	no = d.oneWay(ctx, machine, wire.WayTo, func(c speed.Conn) error {
		if err := begins(); err != nil {
			return err
		}
		began = true
		trip, err := speed.Ask(c)
		if err != nil {
			return err
		}
		n, _, err := speed.Give(c, speed.Bytes)
		if err != nil {
			return err
		}
		r.RoundTrip, r.To = trip.Microseconds(), n.Rate()
		return nil
	})
	if no.why != "" {
		return nil, no
	}
	no = d.oneWay(ctx, machine, wire.WayFrom, func(c speed.Conn) error {
		n, _, err := speed.Take(c, speed.Bytes)
		if err == nil {
			r.From = n.Rate()
		}
		return err
	})
	if no.why != "" {
		return nil, no
	}
	return r, no
}

// claim takes the only place for a measurement, or says why not.
func (d *Door) claim(ask Ask) (no arrival) {
	d.mu.Lock()
	defer d.mu.Unlock()
	rests := d.o.Limits.Rest - time.Since(d.measured)
	switch {
	case !d.pins.has(ask.Machine): // before all that passes: this does not
		return unknown(ask.Machine)
	case ask.Busy:
		return arrival{why: "a job has a seat on " + ask.Machine, lacks: LacksTime}
	case d.measures != "":
		return arrival{why: fmt.Sprintf("the speed of %s is measured just now. Try again in a minute", d.measures), lacks: LacksTime}
	case rests > 0:
		return arrival{why: fmt.Sprintf("a measurement has just ended, and the door rests after it. Try again in %d seconds", (rests+time.Second-1)/time.Second), lacks: LacksTime}
	}
	d.measures = ask.Machine
	return arrival{}
}

// unclaim gives the place back. The door rests only after something was sent.
func (d *Door) unclaim(began bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.measures = ""
	if began {
		d.measured = time.Now()
	}
}

// oneWay calls the agent, and does work with the connection on which it comes. The end of ctx cuts that.
func (d *Door) oneWay(ctx context.Context, machine, way string, work func(speed.Conn) error) (no arrival) {
	c, no := d.ring(machine, wire.DoorLine{Do: wire.DoSpeed, Way: way})
	if no.why != "" {
		return no
	}
	defer d.forget(c)
	a := d.await(c, machine)
	if a.why != "" {
		return a
	}
	defer close(a.over)
	defer context.AfterFunc(ctx, func() { a.g.conn.Close() })()
	a.g.conn.SetDeadline(time.Now().Add(d.o.Limits.Stuck))
	err := answer(a.t, wire.DoorAnswer{OK: true, Machine: machine})
	if err == nil {
		err = work(gauged{a.t, io.MultiReader(bytes.NewReader(a.rest), a.t), a.g.conn})
	}
	if err != nil {
		return arrival{why: fmt.Sprintf("the speed %s %s was not measured: %v", way, machine, err), lacks: LacksAgent}
	}
	return no
}

// gauged is the connection of an agent, with what came with its first line, and with the one below it as the system has it.
type gauged struct {
	*tls.Conn
	r   io.Reader
	raw net.Conn
}

func (g gauged) Read(b []byte) (int, error) { return g.r.Read(b) }

func (g gauged) NetConn() net.Conn { return g.raw }
