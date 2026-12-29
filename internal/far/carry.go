package far

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

const (
	mostCarried = 8               // connections at once, whatever the door says. It has the same number
	sshMost     = 3 * time.Second // for the ssh server here to take a connection. The door waits for 10 seconds in all
	// shortly is how long a call waits for a place. The door gives the place of a connection that has ended to the next one a moment
	// before that end has arrived here.
	shortly = time.Second
)

// Carrier brings connections of the owner to the ssh server for jobs on this computer. The door calls, and says neither where to nor whose
// connection it is.
type Carrier struct {
	// Meter is for the other thing that the door calls for, see [Meter]. nil: this agent does not know that.
	Meter *Meter
	// Direct is the port at which the owner may come here without the door, as the configuration of this computer names it just now; 0: none,
	// see [gate]. nil: this agent does not know that.
	Direct func() int

	port func() int
	news func()

	all    sync.WaitGroup // the calls that are worked on
	taken  chan struct{}  // has one for each of them
	places chan struct{}  // has one for each connection
	count  atomic.Int32   // of those on which both sides are there

	dial   func(ctx context.Context, address string) (half, error)            // nil: over TCP. For tests
	listen func(ctx context.Context, at netip.AddrPort) (net.Listener, error) // likewise
}

// half is a connection of which this side can end its half.
type half interface {
	net.Conn
	CloseWrite() error
}

// NewCarrier makes one for the port that the configuration of this computer names just now; 0: there is no ssh for jobs. news hears that
// Count has changed.
func NewCarrier(port func() int, news func()) *Carrier {
	return &Carrier{port: port, news: news, taken: make(chan struct{}, 2*mostCarried), places: make(chan struct{}, mostCarried)}
}

// Count is how many connections are carried now.
func (k *Carrier) Count() int { return int(k.count.Load()) }

// take answers a call of the door: it comes back with the token, or says no. It does not wait for that.
func (k *Carrier) take(ctx context.Context, w Way, token string, no func(why string)) {
	port := k.port()
	if port == 0 {
		no(wire.NoSSH)
		return
	}
	select {
	case k.taken <- struct{}{}:
	default:
		no(wire.NoPlace)
		return
	}
	k.all.Go(func() {
		defer func() { <-k.taken }()
		if !k.place(ctx) {
			if ctx.Err() == nil {
				no(wire.NoPlace)
			}
			return
		}
		defer func() { <-k.places }()
		if why := k.carry(ctx, w, token, port); why != "" {
			no(why)
		}
	})
}

// place waits a moment for one of the places of all connections, however they come. Who gets it gives it back.
func (k *Carrier) place(ctx context.Context) bool {
	late := time.NewTimer(shortly)
	defer late.Stop()
	select {
	case k.places <- struct{}{}:
		return true
	case <-late.C:
	case <-ctx.Done():
	}
	return false
}

// carry is one connection, from the call to its end. why is why it did not come about.
func (k *Carrier) carry(ctx context.Context, w Way, token string, port int) (why string) {
	// The ssh server first: without it nobody has to come to the door.
	ssh, err := k.server(ctx, port)
	if err != nil {
		return "the SSH server for jobs does not answer"
	}
	defer ssh.Close()
	d, err := w.enter(ctx, wire.DoorAsk{Want: wire.WantCarry, Token: token})
	if err != nil {
		return "it cannot come back to the door: " + err.Error()
	}
	defer d.NetConn().Close()
	k.bring(ctx, w, d, ssh)
	return ""
}

// server connects with the ssh server for jobs. It is always on this computer itself: nobody who comes from outside has a say in that.
func (k *Carrier) server(ctx context.Context, port int) (half, error) {
	dial := k.dial
	if dial == nil {
		dial = dialTCP
	}
	ctx, stop := context.WithTimeout(ctx, sshMost)
	defer stop()
	return dial(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
}

// bring is a connection on which both sides are there, up to its end. While it is counted the computer stays awake.
func (k *Carrier) bring(ctx context.Context, w Way, d outer, ssh half) {
	mortal(d.NetConn(), w.Times.Silent)
	k.count.Add(1)
	k.news()
	defer func() {
		k.count.Add(-1)
		k.news()
	}()
	w.couple(ctx, d, ssh)
}

// outer is the side of the owner: a connection to the door, or one that has come here directly.
type outer interface {
	half
	NetConn() net.Conn // as the system has it
}

func dialTCP(ctx context.Context, address string) (half, error) {
	c, err := new(net.Dialer).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	return c.(*net.TCPConn), nil
}

// mortal lets the system find out that nobody is at the other end any more, within this time. A connection on which nobody has anything
// to say, or whose last words do not arrive, would otherwise stay for a long time.
func mortal(c net.Conn, within time.Duration) {
	t, ok := c.(*net.TCPConn)
	if !ok {
		return // a pipe in a test
	}
	const tries = 5
	each := within / (tries + 1)
	t.SetKeepAliveConfig(net.KeepAliveConfig{Enable: true, Idle: each, Interval: each, Count: tries})
	giveUp(t, within)
}

// couple copies both ways until both sides have ended.
//
// When the ssh server has ended, the last of what it has said may still be on its way. This side then ends its half and goes on reading
// until the door closes: a connection that is closed while something in it is unread takes back what was sent last, and with it the end of
// a result. How far that has come cannot be seen from here, so End is long. A connection that is dead by then ends within Silent all the
// same: see mortal. For an owner who has come directly his own connection is in the place of the door.
//
// No side may take nothing for longer than Silent. When the door has ended, the ssh server may be silent for so long, and in the other case
// the door for End. The first is so for the door even when the owner has only paused his ssh: a line that is dead looks the same from here.
func (w Way) couple(ctx context.Context, d outer, ssh half) {
	most := w.Times.Silent
	cut := func() {
		d.NetConn().Close()
		ssh.Close()
	}
	defer context.AfterFunc(ctx, cut)()
	from := &fading{c: ssh, silent: most}
	up := make(chan struct{})
	go func() { // what the owner says
		defer close(up)
		read, write := pass(patient{ssh, most}, d)
		switch {
		case read == nil && write == nil:
			from.hurry()
			ssh.CloseWrite()
		case read != nil || errors.Is(write, os.ErrDeadlineExceeded):
			cut()
		default: // the ssh server has ended: see above
			if _, err := io.Copy(io.Discard, d); err != nil {
				cut()
			}
		}
	}()
	read, write := pass(patient{d, most}, from)
	if write == nil && !errors.Is(read, os.ErrDeadlineExceeded) { // else the server has ended, however it did that
		d.SetWriteDeadline(time.Now().Add(most))
		d.SetReadDeadline(time.Now().Add(w.Times.End))
		write = d.CloseWrite()
	} else {
		cut()
	}
	if write != nil {
		cut()
	}
	<-up
}

// pass copies until one side ends or fails, and says which one that was. A side that has ended is no error.
func pass(to io.Writer, from io.Reader) (read, write error) {
	b := make([]byte, 32<<10)
	for {
		n, err := from.Read(b)
		if n > 0 {
			if _, err := to.Write(b[:n]); err != nil {
				return nil, err
			}
		}
		if errors.Is(err, io.EOF) {
			return nil, nil
		}
		if err != nil {
			return err, nil
		}
	}
}

// patient is a side to which no Write waits longer than most.
type patient struct {
	c interface {
		io.Writer
		SetWriteDeadline(time.Time) error
	}
	most time.Duration
}

func (p patient) Write(b []byte) (int, error) {
	p.c.SetWriteDeadline(time.Now().Add(p.most))
	n, err := p.c.Write(b)
	if err == nil {
		p.c.SetWriteDeadline(time.Time{}) // TLS also writes on its own, when it reads
	}
	return n, err
}

// fading is a side from which, once hurry was called, no Read waits longer than silent.
type fading struct {
	c       net.Conn
	silent  time.Duration
	hurried atomic.Bool
}

func (f *fading) Read(b []byte) (int, error) {
	if f.hurried.Load() {
		f.limit()
	}
	return f.c.Read(b)
}

// hurry also reaches a Read that waits already.
func (f *fading) hurry() {
	f.hurried.Store(true)
	f.limit()
}

func (f *fading) limit() { f.c.SetReadDeadline(time.Now().Add(f.silent)) }
