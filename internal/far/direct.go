package far

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

const (
	openFor = 20 * time.Second // after a question of the owner
	// mostComers is for how many addresses it is open at once. Two of his computers may ask in the same moment, but never a whole network.
	mostComers = 4 * wire.MostFrom
	// firstWord is how long somebody may take to say something. An ssh does so at once, before it has heard anything.
	firstWord = 5 * time.Second
)

// gate lets the owner in without the door, when his computer and this one are in the same network. It opens only where somebody on this
// computer has written direct_port, and only while the agent stands at the door.
//
// Why no stranger gets in:
//   - Nobody listens at the port until the owner has asked through the door, which he alone can. Then it is open for openFor, on the one
//     address with which this computer has reached the door, and not on its others.
//   - It takes only who comes from an address that he has named. Every other connection is closed before a byte of it is read or anything is
//     said to it. An address can be made up, but not for a connection of TCP: the answers go to the true one.
//   - Who does come from there, such as another person at the same computer, or whoever has captured the door and names an address of his own, is
//     brought to the ssh server for jobs and nowhere else. That takes only the key that it knows, as from anybody who comes through the door.
//
// So this opens nothing that the door could not open before: it only spares the bytes the way over the controller. The owner in turn does not
// trust the address that he gets: his ssh knows the key of the server here, see package link.
type gate struct {
	k   *Carrier
	w   Way
	ctx context.Context // of the agent. A connection that is there outlives the one to the door
	on  netip.Addr      // of this computer

	mu    sync.Mutex // guards all below
	over  bool
	l     net.Listener // nil: nobody listens
	port  int          // of l
	until map[netip.Addr]time.Time
	shut  *time.Timer
}

func newGate(ctx context.Context, w Way, k *Carrier, on net.Addr) *gate {
	g := &gate{k: k, w: w, ctx: ctx, until: map[netip.Addr]time.Time{}}
	if t, ok := on.(*net.TCPAddr); ok {
		g.on = t.AddrPort().Addr().Unmap()
	}
	return g
}

// open lets who comes from these addresses in for openFor, and says where. why is why it does not.
func (g *gate) open(from []string) (at netip.AddrPort, why string) {
	port := g.k.Direct()
	switch {
	case port == 0:
		return at, wire.NoDirect
	case g.k.port() == 0:
		return at, wire.NoSSH
	case !wire.OfOne(g.on):
		return at, "this computer reaches the door over IPv6, and direct connections are only for IPv4"
	}
	comers, err := wire.Comers(from) // the door has looked too, but it may have been captured
	if err != nil {
		return at, err.Error()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.over {
		return at, "the door has gone"
	}
	if g.l != nil && g.port != port {
		g.close1()
	}
	now := time.Now()
	for a, end := range g.until {
		if !now.Before(end) {
			delete(g.until, a)
		}
	}
	more := 0
	for _, a := range comers {
		if _, there := g.until[a]; !there {
			more++
		}
	}
	if len(g.until)+more > mostComers {
		return at, "this computer is open for as many addresses already as are possible. Try again in a moment"
	}
	at = netip.AddrPortFrom(g.on, uint16(port))
	if g.l == nil {
		listen := g.k.listen
		if listen == nil {
			listen = listenTCP
		}
		if g.l, err = listen(g.ctx, at); err != nil {
			g.l = nil
			return at, fmt.Sprintf("port %d cannot be opened on this computer. Another program may have it: %v", port, bare(err))
		}
		g.port = port
		l := g.l
		g.k.all.Go(func() { g.accept(l) })
	}
	for _, a := range comers {
		g.until[a] = now.Add(openFor)
	}
	if g.shut != nil {
		g.shut.Stop()
	}
	g.shut = time.AfterFunc(openFor, g.expire)
	return at, ""
}

func listenTCP(ctx context.Context, at netip.AddrPort) (net.Listener, error) {
	return new(net.ListenConfig).Listen(ctx, "tcp4", at.String())
}

// expire closes the port when its time is over.
func (g *gate) expire() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, end := range g.until {
		if time.Now().Before(end) {
			return // it was opened again in this moment
		}
	}
	g.close1()
}

// close is for a door that has gone. Connections that are there stay.
func (g *gate) close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.over = true
	g.close1()
}

// close1 lets nobody in any more. The caller has mu.
func (g *gate) close1() {
	if g.shut != nil {
		g.shut.Stop()
	}
	if g.l != nil {
		g.l.Close()
	}
	g.l = nil
	clear(g.until)
}

// accept takes connections until the port is closed.
func (g *gate) accept(l net.Listener) {
	for {
		c, err := l.Accept()
		switch {
		case err == nil:
			g.meet(l, c)
		case errors.Is(err, net.ErrClosed):
			return
		default: // such as too many open files. It is over soon in any case
			time.Sleep(100 * time.Millisecond)
		}
	}
}

// meet decides about one connection. Nothing of it was read yet.
func (g *gate) meet(l net.Listener, c net.Conn) {
	if !g.admits(l, c.RemoteAddr()) {
		c.Close()
		return
	}
	k := g.k
	select {
	case k.taken <- struct{}{}:
	default:
		c.Close()
		return
	}
	k.all.Go(func() {
		defer func() { <-k.taken }()
		defer c.Close()
		g.bring(c)
	})
}

// admits tells whether somebody may come in now: from an address that was asked for, in its time, and while the file of this computer still
// says so.
func (g *gate) admits(l net.Listener, from net.Addr) bool {
	t, ok := from.(*net.TCPAddr)
	if !ok {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	end, asked := g.until[t.AddrPort().Addr().Unmap()]
	return asked && time.Now().Before(end) && g.l == l && g.k.Direct() == g.port
}

// bring couples somebody who may come in with the ssh server here. Until he has said something he gets no place and the server hears nothing
// of him: a dmc first looks whether it gets here at all, and an ssh server may count that against all who come from this computer itself.
func (g *gate) bring(c net.Conn) {
	k := g.k
	stop := context.AfterFunc(g.ctx, func() { c.Close() })
	defer stop()
	d := direct{half: c.(half), r: bufio.NewReaderSize(c, 512)}
	c.SetReadDeadline(time.Now().Add(firstWord))
	if _, err := d.r.Peek(1); err != nil {
		return
	}
	c.SetReadDeadline(time.Time{})
	port := k.port()
	if port == 0 || !k.place(g.ctx) {
		return
	}
	defer func() { <-k.places }()
	ssh, err := k.server(g.ctx, port)
	if err != nil {
		return
	}
	defer ssh.Close()
	k.bring(g.ctx, g.w, d, ssh)
}

// direct is a connection that has come here without the door.
type direct struct {
	half
	r *bufio.Reader // has its first bytes
}

func (d direct) Read(b []byte) (int, error) { return d.r.Read(b) }

func (d direct) NetConn() net.Conn { return d.half }
