package far

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/door"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// at is a connection with the addresses that a test wants.
type at struct {
	half
	local, remote net.Addr
}

func (c at) LocalAddr() net.Addr  { return c.local }
func (c at) RemoteAddr() net.Addr { return c.remote }

func tcp(text string) net.Addr { return net.TCPAddrFromAddrPort(netip.MustParseAddrPort(text)) }

// lan is a computer that is reached at 192.0.2.7 and can be asked for direct connections.
type lan struct {
	*computer
	direct int                // what agent.toml says. Guarded by mu, as below
	opened []string           // where it has listened
	busy   bool               // another program has the port
	away   bool               // the door cannot be reached
	way    net.Conn           // the newest one to the door
	ports  chan *lanPort      // each that was opened
	notes  notes              // what the agent says
	stop   context.CancelFunc // of the agent
	ended  chan struct{}
}

// lanPort is a port of TCP that a test connects with.
type lanPort struct{ *port }

func (d *desk) lan(local string) *lan {
	c := &computer{desk: d, path: path{d: d}, came: make(chan *twoWay, 100), port: 7422}
	l := &lan{computer: c, direct: 7444, ports: make(chan *lanPort, 100), ended: make(chan struct{})}
	c.carrier = NewCarrier(func() int { c.mu.Lock(); defer c.mu.Unlock(); return c.port }, func() {})
	c.carrier.Direct = func() int { c.mu.Lock(); defer c.mu.Unlock(); return l.direct }
	c.carrier.dial = func(_ context.Context, address string) (half, error) {
		c.set(func() { c.asked = append(c.asked, address) })
		here, there := newTwoWay()
		c.came <- there
		return here, nil
	}
	c.carrier.listen = func(_ context.Context, where netip.AddrPort) (net.Listener, error) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if l.busy {
			return nil, errors.New("listen tcp4 192.0.2.7:7444: it is taken")
		}
		l.opened = append(l.opened, where.String())
		p := &lanPort{newPort()}
		l.ports <- p
		return p, nil
	}
	w := d.way(d.key)
	w.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		if l.isAway() {
			return nil, errors.New("no way to it")
		}
		conn, err := c.path.dial(ctx, network, address)
		if err != nil {
			return nil, err
		}
		l.set(func() { l.way = conn })
		return from{conn, tcp(local)}, nil
	}
	ctx, stop := context.WithCancel(context.Background())
	l.stop = stop
	go func() { w.Stand(ctx, c.carrier, l.notes.say); close(l.ended) }()
	synctest.Wait()
	d.Cleanup(func() { stop(); <-l.ended })
	return l
}

// from is a connection that ends at an address of this computer.
type from struct {
	net.Conn
	addr net.Addr
}

func (c from) LocalAddr() net.Addr { return c.addr }

func (l *lan) isAway() bool { l.mu.Lock(); defer l.mu.Unlock(); return l.away }

func (l *lan) wants(from ...string) door.Answer {
	l.Helper()
	return l.ask(`{"want":"direct","machine":"win-2","from":["` + strings.Join(from, `","`) + `"]}`)
}

// open is a question that has to be answered with a yes, and the port that it opens.
func (l *lan) open(from ...string) *lanPort {
	l.Helper()
	if a := l.wants(from...); !a.OK || a.At != "192.0.2.7:7444" {
		l.Fatalf("%+v", a)
	}
	return <-l.ports
}

// knock comes from an address. It is nil when nobody listens.
func (l *lan) knock(p *lanPort, from string) *twoWay {
	here, there := newTwoWay()
	select {
	case p.conns <- at{here, tcp("192.0.2.7:7444"), tcp(from)}:
	case <-p.closed:
		return nil
	}
	l.Cleanup(func() { there.Close() })
	synctest.Wait()
	return there
}

// shut says that nobody listens at a port any more.
func (p *lanPort) shut() bool {
	synctest.Wait()
	select {
	case <-p.closed:
		return true
	default:
		return false
	}
}

func isClosed(c *twoWay) bool {
	c.SetReadDeadline(time.Now().Add(time.Millisecond))
	defer c.SetReadDeadline(time.Time{})
	n, err := c.Read(make([]byte, 1))
	return n == 0 && errors.Is(err, io.EOF)
}

// enter comes and says something, as an ssh does.
func (l *lan) enter(p *lanPort, from string) (o, ssh *twoWay) {
	l.Helper()
	if o = l.knock(p, from); o == nil {
		l.Fatal("nobody listens")
	}
	go io.WriteString(o, "SSH-2.0-here\n")
	ssh = <-l.came
	b := make([]byte, 13)
	if _, err := io.ReadFull(ssh, b); err != nil || string(b) != "SSH-2.0-here\n" {
		l.Fatalf("the server has got %q, %v", b, err)
	}
	return o, ssh
}

func TestDirect(t *testing.T) {
	work(t, func(d *desk) {
		l := d.lan("192.0.2.7:50123")
		if len(l.opened) != 0 {
			t.Errorf("it listens before anybody has asked: %q", l.opened)
		}
		p := l.open("192.0.2.5", "192.0.2.6")
		o, ssh := l.enter(p, "192.0.2.6:50000")
		if got := strings.Join(l.asked, " "); got != "127.0.0.1:7422" {
			t.Errorf("it has asked %q", got)
		}
		if n := l.carrier.Count(); n != 1 {
			t.Errorf("%d connections count", n)
		}
		const size = 300_000
		go func() { ssh.Write(make([]byte, size)); ssh.Close() }()
		if got := <-all(o); got != fmt.Sprint(size, " <nil>") {
			t.Errorf("the owner has got %s", got)
		}
		o.Close()
		if synctest.Wait(); l.carrier.Count() != 0 || len(l.carrier.places) != 0 || len(l.carrier.taken) != 0 {
			t.Errorf("%d connections are left, %d places, %d calls", l.carrier.Count(), len(l.carrier.places), len(l.carrier.taken))
		}
		if got := strings.Join(l.opened, " "); got != "192.0.2.7:7444" {
			t.Errorf("it has listened at %q", got)
		}
	})
}

// Whoever was not named gets no byte, takes no place, and the ssh server does not hear of him.
func TestAStrangerAtThePort(t *testing.T) {
	work(t, func(d *desk) {
		l := d.lan("192.0.2.7:50123")
		p := l.open("192.0.2.5")
		for _, from := range []string{"192.0.2.55:50000", "192.0.2.4:7444", "127.0.0.1:50000", "192.0.2.7:50000", "[2001:db8::5]:50000"} {
			c := l.knock(p, from)
			if c == nil {
				t.Fatalf("%s: the port is closed", from)
			}
			if !isClosed(c) {
				t.Errorf("%s: it is let in", from)
			}
		}
		if len(l.asked) != 0 || len(l.carrier.taken) != 0 {
			t.Errorf("the server was asked %q, %d calls are worked on", l.asked, len(l.carrier.taken))
		}
		// The same one in another notation is no other one.
		if c := l.knock(p, "[::ffff:192.0.2.5]:50000"); isClosed(c) {
			t.Error("the address of the owner is not known again")
		}
	})
}

// It is open for 20 seconds after the last question, for each address by itself. What has come in stays.
func TestItIsOpenForAMoment(t *testing.T) {
	work(t, func(d *desk) {
		l := d.lan("192.0.2.7:50123")
		p := l.open("192.0.2.5")
		_, ssh := l.enter(p, "192.0.2.5:50000")
		time.Sleep(15 * time.Second)
		if a := l.wants("192.0.2.6"); !a.OK || len(l.ports) != 0 {
			t.Errorf("a second question: %+v, and %d more ports", a, len(l.ports))
		}
		time.Sleep(6 * time.Second)
		if c := l.knock(p, "192.0.2.5:50001"); c == nil || !isClosed(c) {
			t.Error("the first address is let in after 21 s")
		}
		if c := l.knock(p, "192.0.2.6:50001"); c == nil || isClosed(c) {
			t.Error("the second one is not let in after 6 s")
		}
		if p.shut() {
			t.Error("it is closed too soon")
		}
		time.Sleep(14*time.Second + time.Millisecond)
		if !p.shut() {
			t.Error("somebody listens after 20 s")
		}
		time.Sleep(time.Hour)
		if synctest.Wait(); isClosed(ssh) || l.carrier.Count() != 1 {
			t.Error("the connection was cut with the port")
		}
		if again := l.open("192.0.2.5"); again == p {
			t.Error("it is the old port")
		}
	})
}

func TestTheDoorGoesAndDirectWithIt(t *testing.T) {
	work(t, func(d *desk) {
		l := d.lan("192.0.2.7:50123")
		p := l.open("192.0.2.5")
		_, ssh := l.enter(p, "192.0.2.5:50000")
		l.set(func() { l.away = true; l.way.Close() })
		if !p.shut() {
			t.Error("somebody listens while the door is away")
		}
		time.Sleep(time.Minute)
		if isClosed(ssh) || l.carrier.Count() != 1 {
			t.Error("the job has lost its connection with the door")
		}
		l.set(func() { l.away = false })
		for range 200 {
			if time.Sleep(time.Second); d.stands() {
				break
			}
		}
		if len(l.ports) != 0 {
			t.Error("it has opened a port by itself")
		}
		l.enter(l.open("192.0.2.5"), "192.0.2.5:50000")
	})
}

func TestTheAgentEndsWithDirectConnections(t *testing.T) {
	work(t, func(d *desk) {
		l := d.lan("192.0.2.7:50123")
		p := l.open("192.0.2.5")
		o, ssh := l.enter(p, "192.0.2.5:50000")
		silent := l.knock(p, "192.0.2.5:50001")
		go io.Copy(io.Discard, ssh)
		l.stop()
		<-l.ended
		if !p.shut() || !isClosed(o) || !isClosed(silent) {
			t.Error("something is left")
		}
	})
}

// Nobody gets a place before he has said something, and who came directly has the same places as who came through the door.
func TestTheNinthIsRefusedOnEveryWay(t *testing.T) {
	work(t, func(d *desk) {
		l := d.lan("192.0.2.7:50123")
		p := l.open("192.0.2.5")
		silent := l.knock(p, "192.0.2.5:50000")
		if len(l.carrier.places) != 0 || len(l.asked) != 0 {
			t.Errorf("one that is silent: %d places, the server was asked %q", len(l.carrier.places), l.asked)
		}
		time.Sleep(firstWord + time.Millisecond)
		if !isClosed(silent) {
			t.Error("it is still there")
		}
		probe := l.knock(p, "192.0.2.5:50000") // a dmc that only looks
		probe.Close()
		if synctest.Wait(); len(l.asked) != 0 || len(l.carrier.taken) != 0 {
			t.Errorf("one that only looks: the server was asked %q, %d calls", l.asked, len(l.carrier.taken))
		}
		l.carried()
		var last, server *twoWay
		for range mostCarried - 1 {
			last, server = l.enter(p, "192.0.2.5:50000")
		}
		ninth := l.knock(p, "192.0.2.5:50000")
		go io.WriteString(ninth, "SSH-2.0-here\n")
		time.Sleep(shortly + time.Millisecond)
		if !isClosed(ninth) || l.carrier.Count() != mostCarried || len(l.asked) != mostCarried {
			t.Errorf("the ninth is there; %d connections, %d at the server", l.carrier.Count(), len(l.asked))
		}
		if _, a := l.call(); a.OK || a.Lacks != door.LacksPlace {
			t.Errorf("the ninth through the door: %+v", a)
		}
		last.Close()
		server.Close()
		synctest.Wait()
		l.wants("192.0.2.5")
		l.enter(p, "192.0.2.5:50000")
	})
}

func TestItSaysNoToADirectCall(t *testing.T) {
	work(t, func(d *desk) {
		l := d.lan("192.0.2.7:50123")
		no := func(what, want string) {
			t.Helper()
			if a := l.wants("192.0.2.5"); a.OK || !strings.HasPrefix(a.Why, "win-2 says: "+want) || a.At != "" {
				t.Errorf("%s: %+v", what, a)
			}
		}
		l.set(func() { l.direct = 0 })
		no("it is off", wire.NoDirect)
		l.set(func() { l.direct, l.port = 7444, 0 })
		no("there is no ssh", wire.NoSSH)
		l.set(func() { l.port, l.busy = 7422, true })
		no("another program has the port", "port 7444 cannot be opened on this computer. Another program may have it")
		if len(l.opened) != 0 {
			t.Errorf("it has listened at %q", l.opened)
		}
		l.set(func() { l.busy = false })

		// Somebody turns it off, or names another port, while it is open.
		p := l.open("192.0.2.5")
		l.set(func() { l.direct = 0 })
		if c := l.knock(p, "192.0.2.5:50000"); !isClosed(c) {
			t.Error("it lets somebody in after it was turned off")
		}
		l.set(func() { l.direct = 7445 })
		if a := l.wants("192.0.2.5"); a.At != "192.0.2.7:7445" || !p.shut() {
			t.Errorf("after the port has changed: %+v", a)
		}
		// Never a whole network.
		for i := range mostComers - 1 {
			if a := l.wants(fmt.Sprintf("192.0.2.%d", 100+i)); !a.OK {
				t.Errorf("address %d: %+v", i, a)
			}
		}
		if a := l.wants("192.0.2.200"); a.OK || !strings.Contains(a.Why, "as many addresses") {
			t.Errorf("one more: %+v", a)
		}
		if a := l.wants("192.0.2.5"); !a.OK {
			t.Errorf("one that is known: %+v", a)
		}
	})
	work(t, func(d *desk) {
		if a := d.lan("[2001:db8::7]:50123").wants("192.0.2.5"); a.OK || !strings.Contains(a.Why, "IPv6") {
			t.Errorf("over IPv6: %+v", a)
		}
	})
	work(t, func(d *desk) { // an agent whose program does not offer it, such as an older one
		if a := (&lan{computer: d.computer()}).wants("192.0.2.5"); a.OK || !strings.Contains(a.Why, "too old") {
			t.Errorf("an old agent: %+v", a)
		}
	})
}

// A door that was captured asks for everybody. The agent looks by itself.
func TestADoorThatAsksForEverybody(t *testing.T) {
	k := NewCarrier(func() int { return 7422 }, func() {})
	k.Direct = func() int { return 7444 }
	k.listen = func(context.Context, netip.AddrPort) (net.Listener, error) {
		t.Error("it listens")
		return nil, errors.New("no")
	}
	g := newGate(t.Context(), Way{}, k, tcp("192.0.2.7:50123"))
	for _, from := range [][]string{nil, {"0.0.0.0"}, {"192.0.2.0/24"}, {"::"}, strings.Split("1.1.1.1 1.1.1.2 1.1.1.3 1.1.1.4 1.1.1.5 1.1.1.6 1.1.1.7 1.1.1.8 1.1.1.9", " ")} {
		if at, why := g.open(from); why == "" {
			t.Errorf("%q: it opens %s", from, at)
		}
	}
	g.close()
	if _, why := g.open([]string{"192.0.2.5"}); why == "" {
		t.Error("it opens after the door has gone")
	}
}

// Over TCP, as the system has it: the port is only on the one address, it is free again after the time, and a connection comes through.
func TestDirectOverTCP(t *testing.T) {
	server, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	go func() {
		for {
			c, err := server.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(c, c); c.Close() }()
		}
	}()
	free, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := free.Addr().(*net.TCPAddr).Port
	free.Close()
	k := NewCarrier(func() int { return server.Addr().(*net.TCPAddr).Port }, func() {})
	k.Direct = func() int { return port }
	ctx, stop := context.WithCancel(t.Context())
	defer func() { stop(); k.all.Wait() }()
	g := newGate(ctx, Way{Times: DefaultTimes()}, k, tcp("127.0.0.1:50123"))
	where, why := g.open([]string{"127.0.0.1"})
	if why != "" {
		t.Fatal(why)
	}
	c, err := net.Dial("tcp4", where.String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(20 * time.Second))
	b := make([]byte, 5)
	if _, err := io.WriteString(c, "hello"); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(c, b); err != nil || string(b) != "hello" {
		t.Fatalf("%q, %v", b, err)
	}
	g.close()
	if again, err := net.Dial("tcp4", where.String()); err == nil {
		again.Close()
		t.Error("somebody listens after it was closed")
	}
	if _, err := io.WriteString(c, "again"); err != nil {
		t.Error(err)
	}
	if _, err := io.ReadFull(c, b); err != nil || string(b) != "again" {
		t.Errorf("what was there is cut: %q, %v", b, err)
	}
	other := newGate(ctx, Way{Times: DefaultTimes()}, k, tcp("127.0.0.1:50123"))
	if _, why := other.open([]string{"192.0.2.5"}); why != "" {
		t.Fatalf("opening it again beside a connection that came through it: %s", why)
	}
	stranger, err := net.Dial("tcp4", where.String())
	if err == nil {
		stranger.SetDeadline(time.Now().Add(20 * time.Second))
		if n, err := stranger.Read(b); n != 0 || err == nil {
			t.Errorf("a stranger has got %d bytes", n)
		}
		stranger.Close()
	}
	other.close()
}
