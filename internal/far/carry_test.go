package far

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/door"
	"github.com/FireStarsSoft/DevMachinesController/internal/pin"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// noSSH is the Carrier of a computer that is only measured.
func noSSH() *Carrier { return NewCarrier(func() int { return 0 }, func() {}) }

// twoWay is a connection of which each side can end its half, as a pipe cannot.
type twoWay struct {
	net.Conn // from which it reads
	out      net.Conn
}

func newTwoWay() (here, there *twoWay) {
	a, b := net.Pipe()
	c, e := net.Pipe()
	return &twoWay{a, c}, &twoWay{e, b}
}

func (c *twoWay) Write(p []byte) (int, error)        { return c.out.Write(p) }
func (c *twoWay) CloseWrite() error                  { return c.out.Close() }
func (c *twoWay) Close() error                       { return errors.Join(c.Conn.Close(), c.out.Close()) }
func (c *twoWay) SetReadDeadline(t time.Time) error  { return c.Conn.SetReadDeadline(t) }
func (c *twoWay) SetWriteDeadline(t time.Time) error { return c.out.SetWriteDeadline(t) }
func (c *twoWay) SetDeadline(t time.Time) error {
	return errors.Join(c.SetReadDeadline(t), c.SetWriteDeadline(t))
}

// computer is one with an agent that stands at the door, and an ssh server whose connections the test has.
type computer struct {
	*desk
	path    path
	carrier *Carrier
	came    chan *twoWay // what the ssh server gets

	mu    sync.Mutex
	port  int      // guarded by mu, as below
	asked []string // the addresses
	gone  bool     // nobody answers there
}

func (d *desk) computer() *computer {
	c := &computer{desk: d, path: path{d: d}, came: make(chan *twoWay, 100), port: 7422}
	c.carrier = NewCarrier(func() int { c.mu.Lock(); defer c.mu.Unlock(); return c.port }, func() {})
	c.carrier.dial = func(_ context.Context, address string) (half, error) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.asked = append(c.asked, address); c.gone {
			return nil, errors.New("refused")
		}
		here, there := newTwoWay()
		c.came <- there
		return here, nil
	}
	w := d.way(d.key)
	w.dial = c.path.dial
	ctx, stop := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { w.Stand(ctx, c.carrier, func(string) {}); close(ended) }()
	synctest.Wait()
	d.Cleanup(func() { stop(); <-ended })
	return c
}

func (c *computer) set(f func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f()
}

// owner is a connection of the owner after the answer of the door.
type owner struct {
	*twoWay
	r *bufio.Reader
}

func (o owner) Read(b []byte) (int, error) { return o.r.Read(b) }

func (c *computer) call() (owner, door.Answer) {
	c.Helper()
	here, there := newTwoWay()
	c.owner.conns <- here
	c.Cleanup(func() { there.Close() })
	go io.WriteString(there, `{"want":"carry","machine":"win-2"}`+"\n")
	o := owner{there, bufio.NewReader(there)}
	line, err := o.r.ReadBytes('\n')
	var a door.Answer
	if err != nil || json.Unmarshal(line, &a) != nil {
		c.Fatalf("the door says %q, %v", line, err)
	}
	if !a.OK {
		o.Close()
	}
	return o, a
}

// carried is a connection from end to end.
func (c *computer) carried() (owner, *twoWay) {
	c.Helper()
	o, a := c.call()
	if !a.OK {
		c.Fatalf("%+v", a)
	}
	ssh := <-c.came
	synctest.Wait() // the door has said yes, but the agent may not have read that and counted yet
	return o, ssh
}

// count is how many connections the agent and the door say there are.
func (c *computer) count() string {
	c.Helper()
	synctest.Wait()
	return fmt.Sprint(c.carrier.Count(), c.ask(`{"want":"who"}`).Machines[0].Carries)
}

// all reads to the end in the background.
func all(r io.Reader) <-chan string {
	got := make(chan string, 1)
	go func() {
		b, err := io.ReadAll(r)
		got <- fmt.Sprintf("%d %v", len(b), err)
	}()
	return got
}

func TestItSaysNoToACall(t *testing.T) {
	work(t, func(d *desk) {
		c := d.computer()
		c.set(func() { c.port = 0 })
		began := time.Now()
		if _, a := c.call(); a.OK || a.Why != "win-2 says: "+wire.NoSSH || a.Lacks != door.LacksSSH || time.Since(began) > time.Second {
			t.Errorf("without a port: %+v after %s", a, time.Since(began))
		}
		if len(c.asked) != 0 {
			t.Errorf("it has asked %q", c.asked)
		}
		c.set(func() { c.port, c.gone = 7422, true })
		if _, a := c.call(); a.OK || a.Why != "win-2 says: the SSH server for jobs does not answer" || a.Lacks != "" {
			t.Errorf("without a server: %+v", a)
		}
		if got := c.path.count(); got != 1 {
			t.Errorf("it came to the door %d times", got-1)
		}
	})
	for do, want := range map[string]string{"speed": `does not know what "speed" is`, "dance": `does not know what "dance" is`} {
		if got := declines(do); !strings.Contains(got, want) {
			t.Errorf("%s: %s", do, got)
		}
	}
}

// A door that was captured can name what it likes: the only place that a call leads to stands in agent.toml here.
func TestACallDoesNotSayWhereTo(t *testing.T) {
	work(t, func(d *desk) {
		here, there := net.Pipe()
		lines := make(chan string, 1)
		k := noSSH()
		var asked []string
		k.port = func() int { return 7422 }
		k.dial = func(_ context.Context, address string) (half, error) {
			asked = append(asked, address)
			return nil, errors.New("refused")
		}
		ofDoor := newKey(t)
		go func() {
			c, _, err := ofDoor.Accept(context.Background(), here, nil, true)
			if err != nil {
				t.Error(err)
				return
			}
			r := bufio.NewReader(c)
			r.ReadString('\n')
			io.WriteString(c, `{"ok":true,"machine":"win-2"}`+"\n"+`{"do":"carry","machine":"192.0.2.99","address":"192.0.2.99:22","port":3389,"ssh_port":3389,"token":"192.0.2.99:3389"}`+"\n")
			line, _ := r.ReadString('\n')
			lines <- line
		}()
		w := d.way(d.key)
		w.Doors[0] = ofDoor.Fingerprint()
		w.dial = func(context.Context, string, string) (net.Conn, error) { return there, nil }
		ctx, stop := context.WithCancel(d.Context())
		ended := make(chan struct{})
		go func() { w.Stand(ctx, k, func(string) {}); close(ended) }()
		if line := <-lines; !strings.Contains(line, `"no":"the SSH server for jobs does not answer"`) || strings.Join(asked, " ") != "127.0.0.1:7422" {
			t.Errorf("it says %q, and has asked %q", line, asked)
		}
		here.Close()
		stop()
		<-ended
	})
}

func TestCarry(t *testing.T) {
	work(t, func(d *desk) {
		c := d.computer()
		o, ssh := c.carried()
		if got := strings.Join(c.asked, " "); got != "127.0.0.1:7422" {
			t.Errorf("it has asked %q", got)
		}
		if got := c.count(); got != "1 1" {
			t.Errorf("connections: %s", got)
		}
		go io.WriteString(ssh, "SSH-2.0-there\n")
		if line, err := o.r.ReadString('\n'); line != "SSH-2.0-there\n" {
			t.Errorf("%q, %v", line, err)
		}
		go io.WriteString(o, "SSH-2.0-here\n")
		if line, err := bufio.NewReader(ssh).ReadString('\n'); line != "SSH-2.0-here\n" {
			t.Errorf("%q, %v", line, err)
		}
		time.Sleep(24 * time.Hour) // nobody says anything, and both are there
		if got := c.count(); got != "1 1" {
			t.Errorf("connections after a day: %s", got)
		}

		// The server says much and ends at once, as at the end of a result. All of it has to arrive, also over a slow way and with words of
		// ssh that come meanwhile.
		const size = 300_000
		go func() {
			ssh.Write(make([]byte, size))
			ssh.Close()
		}()
		go func() {
			for err := error(nil); err == nil; {
				_, err = o.Write([]byte("window\n"))
			}
		}()
		time.Sleep(time.Second)
		if got := <-all(o); got != fmt.Sprint(size, " <nil>") {
			t.Errorf("the owner has got %s", got)
		}
		o.Close()
		if got := c.count(); got != "0 0" {
			t.Errorf("connections: %s", got)
		}

		// The owner ends first, and the server hears that and still answers.
		o, ssh = c.carried()
		got := all(ssh)
		go func() { o.Write(make([]byte, size)); o.CloseWrite() }()
		if got := <-got; got != fmt.Sprint(size, " <nil>") {
			t.Errorf("the server has got %s", got)
		}
		go func() { ssh.Write(make([]byte, size)); ssh.Close() }()
		if got := <-all(o); got != fmt.Sprint(size, " <nil>") {
			t.Errorf("the owner has got %s", got)
		}
		if got := c.count(); got != "0 0" {
			t.Errorf("connections: %s", got)
		}
	})
}

// The door has no limit of its own here, so it is the agent that refuses. And the place of one that has ended is free at once.
func TestTheNinth(t *testing.T) {
	work(t, func(d *desk) {
		c := d.computer()
		var servers []*twoWay
		carried := func() *twoWay {
			o, ssh := c.carried()
			go func() { io.Copy(io.Discard, o); o.Close() }()
			return ssh
		}
		for range mostCarried {
			servers = append(servers, carried())
		}
		if _, a := c.call(); a.OK || a.Why != "win-2 says: "+wire.NoPlace || a.Lacks != door.LacksPlace {
			t.Errorf("the ninth: %+v", a)
		}
		for _, ssh := range servers { // one goes, and the next one comes in the same moment
			ssh.Close()
			carried()
		}
		if got := c.count(); got != "8 8" {
			t.Errorf("connections: %s", got)
		}
	}, func(o *door.Options) { o.Limits.Carries = 20 })
}

// What is left when a side goes silent, or takes nothing. The times are those of DefaultTimes.
func TestADeadLine(t *testing.T) {
	work(t, func(d *desk) {
		c := d.computer()
		within := func(what string, ends <-chan string, least, most time.Duration) {
			t.Helper()
			began := time.Now()
			select {
			case <-ends:
			case <-time.After(time.Hour):
				t.Fatalf("%s: it is still there after an hour", what)
			}
			if took := time.Since(began); took < least || took > most {
				t.Errorf("%s: it took %s", what, took)
			}
			synctest.Wait()
			if n := c.carrier.Count(); n != 0 {
				t.Errorf("%s: the agent still has %d", what, n)
			}
		}
		// The way to the door is dead, and the ssh server gives up its session. Nothing keeps this side: here not even the system, which
		// would see that sooner.
		_, ssh := c.carried()
		c.path.silence()
		ssh.CloseWrite()
		within("the server has ended", all(ssh), 595*time.Second, 605*time.Second)

		// It is dead while the server says much, so this side waits in a Write and does not see the server.
		time.Sleep(10 * time.Minute)
		_, ssh = c.carried()
		free := c.path.stop()
		go io.Copy(ssh, zeros{})
		within("nobody takes what the server says", all(ssh), 85*time.Second, 95*time.Second)
		free()

		// The owner has gone, and the server does not end.
		time.Sleep(10 * time.Minute)
		o, ssh := c.carried()
		o.Close()
		io.ReadAll(ssh)
		wait := make(chan string, 1)
		go func() {
			for c.carrier.Count() > 0 {
				time.Sleep(time.Second)
			}
			wait <- ""
		}()
		within("the server does not end", wait, 85*time.Second, 95*time.Second)

		// The server takes nothing.
		o, _ = c.carried()
		go io.Copy(o, zeros{})
		go func() {
			for c.carrier.Count() > 0 {
				time.Sleep(time.Second)
			}
			wait <- ""
		}()
		within("the server takes nothing", wait, 85*time.Second, 95*time.Second)
	})
}

type zeros struct{}

func (zeros) Read(b []byte) (int, error) { return copy(b, bytes.Repeat([]byte{0}, len(b))), nil }

// The connection on which the door calls is made again, and those that are carried go on. When the agent stops, they end.
func TestCarriedAndTheWaitingPath(t *testing.T) {
	work(t, func(d *desk) {
		k := noSSH()
		k.port = func() int { return 7422 }
		came := make(chan *twoWay, 1)
		k.dial = func(context.Context, string) (half, error) {
			here, there := newTwoWay()
			came <- there
			return here, nil
		}
		var first net.Conn
		w := d.way(d.key)
		w.dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
			c, err := d.port.dial(ctx)
			if first == nil {
				first = c
			}
			return c, err
		}
		ctx, stop := context.WithCancel(context.Background())
		ended := make(chan struct{})
		go func() { w.Stand(ctx, k, func(string) {}); close(ended) }()
		synctest.Wait()
		c := &computer{desk: d, carrier: k, came: came}
		o, ssh := c.carried()
		first.Close()
		time.Sleep(time.Minute)
		go io.WriteString(ssh, "still\n")
		if line, err := o.r.ReadString('\n'); line != "still\n" {
			t.Errorf("%q, %v", line, err)
		}
		if !d.stands() {
			t.Error("the door cannot call it any more")
		}
		stop()
		<-ended
		if got := <-all(ssh); !strings.HasPrefix(got, "0 ") {
			t.Errorf("the server has got %s", got)
		}
		if n := k.Count(); n != 0 {
			t.Errorf("%d connections", n)
		}
	})
}

// A line on which nobody says anything has no limit but those of the system, unless the ssh server has one. So this one is a real connection.
func TestTheLimitsOfALine(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ofDoor := newKey(t)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		s, _, err := ofDoor.Accept(context.Background(), c, nil, true)
		if err != nil {
			return
		}
		r := bufio.NewReader(s)
		r.ReadString('\n')
		io.WriteString(s, `{"ok":true,"machine":"win-2"}`+"\n")
		io.Copy(io.Discard, r)
	}()
	var line *net.TCPConn
	w := Way{Machine: "win-2", Address: l.Addr().String(), Doors: []pin.Fingerprint{ofDoor.Fingerprint()}, Key: newKey(t), Times: DefaultTimes(),
		dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			c, err := new(net.Dialer).DialContext(ctx, network, address)
			if err == nil {
				line = c.(*net.TCPConn)
			}
			return c, err
		}}
	news := make(chan struct{}, 2)
	k := NewCarrier(func() int { return 7422 }, func() { news <- struct{}{} })
	k.dial = func(context.Context, string) (half, error) { here, _ := newTwoWay(); return here, nil }
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan string, 1)
	go func() { ended <- k.carry(ctx, w, "token", 7422) }()
	defer func() { stop(); <-ended }()
	select {
	case <-news:
	case why := <-ended:
		ended <- why
		t.Fatal(why)
	}
	got := limitsOf(t, line)
	if !got.alive || got.idle+got.tries*got.each != 90*time.Second || got.each != 15*time.Second || got.unsent != unsent {
		t.Errorf("%+v", got)
	}
}

// limits are what the system has for one connection.
type limits struct {
	alive      bool
	idle, each time.Duration // until the first question whether somebody is there, and between two
	tries      time.Duration // how many
	unsent     time.Duration // for what was sent and has not arrived; 0: that of the system
}
