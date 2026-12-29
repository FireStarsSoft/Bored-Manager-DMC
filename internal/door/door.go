// Package door lets agents of the network in. It listens on one port, learns from the key of an agent which machine it is of, writes the
// Gate for it, as dmc gateway does for a key of ssh, and then only copies between the agent and the controller.
//
// A stranger reaches the TLS of the standard library, package pin, and of this package one byte and one line of HTTP. All that he can hold
// is one of a few places to wait in, for a few seconds. In the time of a join code he gets one line further: there he can only show the code.
//
// An agent that has signed in reports, or stands and waits until the door calls it. Then it comes back with a token and is coupled with the
// owner, who has asked for that machine on a socket of his own, see [SocketName].
package door

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// Options are what the door works with.
type Options struct {
	Folder  string       // has the key of the door and the keys of the machines, and in AgentsFolder the two files of dmc-agent; made when it is not there
	Socket  string       // where the controller listens
	Owner   net.Listener // where the owner comes in, see SocketName. It is open before New, which keeps out a second door with this socket; one with another may use the same folder. Serve closes it
	Address string       // where agents find the door, as a join code says it
	Version string       // of this program
	// Listen opens the port. It is called again until it works: the computer may not have the address yet.
	Listen func() (net.Listener, error)
	Limits Limits
	Log    func(text string)
}

// Limits keep one connection, or many, from being a burden for the others and for the controller.
type Limits struct {
	Handshake time.Duration // from the start of a connection to the end of its handshake
	First     time.Duration // from the start of a connection to the end of its first line
	Waiting   int           // connections that have not signed in; one more closes the one that waits longest
	Reports   int           // connections of one machine that report: the controller itself ends the older one
	SignIns   int           // of one machine within a minute, for reports; and as many to stand and wait for calls
	Bytes     int           // in a second, from an agent that reports
	Lines     int           // likewise
	Stuck     time.Duration // so long one side may take nothing. For a carry see Silent

	Code       time.Duration // a join code is good for
	Checks     int           // answers to what a code is good for, for each code
	Ping       time.Duration // between two signs of life to an agent that stands
	Silent     time.Duration // after which such an agent counts as gone. One that carries too, when it takes nothing, or when the owner has ended his side
	Pair       time.Duration // an agent that was called has to come
	Carries    int           // connections of the owner to one machine
	AllCarries int           // likewise, to all of them
	Rest       time.Duration // after a measurement of the speed, until the next one of any machine

	Files int           // downloads of dmc-agent at a time, and only one of an address
	File  time.Duration // that one may take
	Still time.Duration // so long one may take nothing of it. TCP tries again ever more seldom, so after a short cut it needs some time

	Again time.Duration // between two tries to listen
	Log   time.Duration // at most one line about connections in this time
}

// DefaultLimits returns the usual ones. Two connections report when an agent comes back before the first one is known to be dead. An agent
// asks once or twice about a code each time that somebody types it, and the controller logs each: so 20 are enough for ten tries.
func DefaultLimits() Limits {
	return Limits{
		Handshake: 5 * time.Second, First: 10 * time.Second, Waiting: 32,
		Reports: 2, SignIns: 6, Bytes: 512 << 10, Lines: 30,
		Stuck: 20 * time.Second,
		Code:  15 * time.Minute, Checks: 20, Ping: 30 * time.Second, Silent: 90 * time.Second,
		Pair: 10 * time.Second, Carries: 8, AllCarries: 32, Rest: time.Minute,
		Files: 4, File: 5 * time.Minute, Still: time.Minute,
		Again: 5 * time.Second, Log: time.Minute,
	}
}

// Door is one door. Serve has a goroutine for each connection.
type Door struct {
	o     Options
	key   pin.Key
	pins  *pins
	enter func(ctx context.Context, machine string) (net.Conn, error) // to the controller, as the agent of this machine

	all    sync.WaitGroup // the connections
	change sync.Mutex     // held by who changes pins, from the look at what is there to the cut of what was. It is taken before mu
	mu     sync.Mutex     // guards all below, and the fields of a guest that say so. It is taken before that of pins
	// over: the door stops, and takes nobody any more.
	over     bool
	open     map[*guest]bool
	waiting  []*guest // have not signed in; the oldest first
	machines map[string]*traffic
	code     *code           // or nil
	files    map[string]bool // the addresses that download now
	seen     tally
	measures string    // the machine whose speed is measured now, or empty
	measured time.Time // when the last measurement has ended
}

// guest is one connection from outside.
type guest struct {
	conn   net.Conn
	came   time.Time
	calls  chan wire.DoorLine // to an agent that stands
	who    pin.Fingerprint    // of one that was let in. Guarded by Door.mu
	inside net.Conn           // to the controller, of one that reports; or nil. Guarded by Door.mu
	pushed bool               // closed to make room. Guarded by Door.mu
}

// traffic is what one machine does here.
type traffic struct {
	reports, stands way
	gauges          way // see gauge
	calls           []*call
}

// way has the connections of one kind.
type way struct {
	in      []*guest
	signIns []time.Time // of the last minute
}

// New opens the folder. An error says what is wrong with it.
func New(o Options) (*Door, error) {
	key, pins, err := openFolder(o.Folder)
	if err != nil {
		return nil, err
	}
	d := &Door{o: o, key: key, pins: pins, open: map[*guest]bool{}, machines: map[string]*traffic{}, files: map[string]bool{}}
	d.enter = func(ctx context.Context, machine string) (net.Conn, error) {
		return link.Enter(ctx, o.Socket, wire.Gate{Role: wire.Agent, Machine: machine, Door: true})
	}
	return d, nil
}

// Fingerprint is what an agent has to know of this door.
func (d *Door) Fingerprint() pin.Fingerprint { return d.key.Fingerprint() }

// Serve works until ctx ends, and returns when no connection is left.
func (d *Door) Serve(ctx context.Context) {
	defer context.AfterFunc(ctx, func() {
		d.o.Owner.Close()
		d.hangUp()
	})()
	quiet := make(chan struct{})
	var log sync.WaitGroup
	log.Go(func() { d.keepLog(quiet) })
	d.o.Log(d.pins.start)
	// The owner can come in before the door has its address.
	d.all.Go(func() { d.accept(d.o.Owner, d.visit, func(g *guest) outcome { d.hear(g); return entered }) })
	if l := d.listen(ctx); l != nil {
		defer context.AfterFunc(ctx, func() { l.Close() })()
		d.accept(l, d.arrive, func(g *guest) outcome { return d.serve(ctx, g) })
	}
	d.all.Wait()
	close(quiet)
	log.Wait()
}

// listen tries until it works. It is nil when ctx has ended before.
func (d *Door) listen(ctx context.Context) net.Listener {
	said := ""
	for ctx.Err() == nil {
		l, err := d.o.Listen()
		if err == nil {
			d.o.Log("the door listens on " + l.Addr().String())
			return l
		}
		if err.Error() != said {
			said = err.Error()
			d.o.Log(fmt.Sprintf("cannot listen, and tries again every %s: %s", view.Lasts(d.o.Limits.Again), said))
		}
		select {
		case <-time.After(d.o.Limits.Again):
		case <-ctx.Done():
		}
	}
	return nil
}

// accept takes connections until the listener is closed.
func (d *Door) accept(l net.Listener, arrive func(net.Conn) *guest, serve func(*guest) outcome) {
	for {
		conn, err := l.Accept()
		switch {
		case err == nil:
			if g := arrive(conn); g != nil {
				d.all.Go(func() { d.leave(g, serve(g)) })
			}
		case errors.Is(err, net.ErrClosed):
			return
		default: // such as too many open files: that passes
			d.mu.Lock()
			d.seen.failed++
			d.mu.Unlock()
			time.Sleep(time.Second)
		}
	}
}

// arrive gives a connection a place to wait in. Who waits longest has had the most time, and makes room.
func (d *Door) arrive(conn net.Conn) *guest {
	d.mu.Lock()
	defer d.mu.Unlock()
	g := d.enlist(conn)
	if g == nil {
		return nil
	}
	if len(d.waiting) >= d.o.Limits.Waiting {
		oldest := d.waiting[0]
		oldest.pushed = true
		oldest.conn.Close()
		d.waiting = slices.Delete(d.waiting, 0, 1)
	}
	d.waiting = append(d.waiting, g)
	return g
}

// enlist makes a guest, or none when the door stops. The caller has mu.
func (d *Door) enlist(conn net.Conn) *guest {
	if d.over {
		conn.Close()
		return nil
	}
	g := &guest{conn: conn, came: time.Now(), calls: make(chan wire.DoorLine, d.o.Limits.Carries)}
	d.open[g] = true
	return g
}

// leave closes a connection and forgets it.
func (d *Door) leave(g *guest, how outcome) {
	g.conn.Close()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stopWaiting(g)
	for _, m := range d.machines {
		for _, w := range []*way{&m.reports, &m.stands, &m.gauges} {
			w.in = slices.DeleteFunc(w.in, func(o *guest) bool { return o == g })
		}
	}
	delete(d.open, g)
	if d.over {
		return // that was us
	}
	d.seen.add(how, g.pushed)
}

// stopWaiting: the caller has mu.
func (d *Door) stopWaiting(g *guest) {
	d.waiting = slices.DeleteFunc(d.waiting, func(o *guest) bool { return o == g })
}

// cut ends a connection, and with it the one to the controller: what the agent has sent and what still waits for its turn does not get
// there any more. The caller has Door.mu.
func (g *guest) cut() {
	g.conn.Close()
	if g.inside != nil {
		g.inside.Close()
	}
}

// letIn counts a connection.
func (d *Door) letIn() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seen.letIn++
}

// traffic returns what a machine does here. There are only as many as pins. The caller has mu.
func (d *Door) traffic(machine string) *traffic {
	m := d.machines[machine]
	if m == nil {
		m = &traffic{}
		d.machines[machine] = m
	}
	return m
}

// hangUp ends all connections.
func (d *Door) hangUp() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.over = true
	for g := range d.open {
		g.cut()
	}
	for _, m := range d.machines {
		for _, c := range m.calls {
			c.settle(arrival{why: "the door stops", lacks: LacksDoor})
		}
	}
}
