package door

import (
	"bytes"
	"context"
	"crypto/tls"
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

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
)

// port is a net.Listener whose connections are pipes, so they work with the clock of synctest.
type port struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newPort() *port { return &port{conns: make(chan net.Conn), closed: make(chan struct{})} }

func (p *port) Accept() (net.Conn, error) {
	select {
	case c := <-p.conns:
		return c, nil
	case <-p.closed:
		return nil, net.ErrClosed
	}
}

func (p *port) Close() error   { p.once.Do(func() { close(p.closed) }); return nil }
func (p *port) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(192, 0, 2, 10), Port: 7443} }

// desk is a door at work, between agents and a controller that are only pipes.
type desk struct {
	*testing.T
	*Door
	port   *port
	owner  *port // stands for door.sock
	agents map[string]pin.Key
	inside chan *peer // what the door opens to the controller, after the machine that it names
	names  chan string
	stop   context.CancelFunc
	ended  chan struct{}
	peers  []*peer

	came int // so many connections, see raw

	mu   sync.Mutex
	away error    // the controller is not there. Guarded by mu
	logs []string // guarded by mu
}

// work runs f beside a door that knows win-2 and linux-2, on the clock of synctest.
func work(t *testing.T, change func(o *Options), f func(d *desk)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		d := &desk{T: t, port: newPort(), owner: newPort(), agents: map[string]pin.Key{},
			inside: make(chan *peer, 100), names: make(chan string, 100), ended: make(chan struct{})}
		dir := t.TempDir()
		_, p, err := openFolder(dir)
		must(t, err)
		for _, m := range []string{"win-2", "linux-2"} {
			d.agents[m] = newKey(t)
			must(t, p.set(m, d.agents[m].Fingerprint(), "", time.Now()))
		}
		o := Options{Folder: dir, Address: "192.0.2.10:7443", Version: "9.9.9", Owner: d.owner, Listen: func() (net.Listener, error) { return d.port, nil }, Limits: DefaultLimits(), Log: d.log}
		if change != nil {
			change(&o)
		}
		d.Door, err = New(o)
		must(t, err)
		d.enter = d.controller
		var ctx context.Context
		ctx, d.stop = context.WithCancel(context.Background())
		go func() { d.Serve(ctx); close(d.ended) }()
		synctest.Wait()
		defer func() {
			d.stop()
			for _, p := range d.peers {
				p.conn.Close()
			}
			<-d.ended
		}()
		f(d)
	})
}

func (d *desk) log(text string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.logs = append(d.logs, text)
}

func (d *desk) said() []string {
	synctest.Wait()
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.logs...)
}

// controller is what the door finds behind the socket.
func (d *desk) controller(_ context.Context, machine string) (net.Conn, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.away != nil {
		return nil, d.away
	}
	here, there := net.Pipe()
	d.names <- machine
	d.inside <- d.peer(there)
	return here, nil
}

func (d *desk) gone(err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.away = err
}

// peer is the other end of a connection. It reads all the time, so the door never has to wait for it.
type peer struct {
	*testing.T
	conn net.Conn
	mu   sync.Mutex
	got  bytes.Buffer  // guarded by mu
	over chan struct{} // closed when the door has ended the connection
	at   time.Time     // when that was; read it after over
}

func (d *desk) peer(c net.Conn) *peer {
	p := &peer{T: d.T, conn: c, over: make(chan struct{})}
	go func() {
		defer close(p.over)
		b := make([]byte, 64<<10)
		for {
			n, err := c.Read(b)
			p.mu.Lock()
			p.got.Write(b[:n])
			p.mu.Unlock()
			if err != nil {
				p.at = time.Now()
				c.Close()
				return
			}
		}
	}()
	return p
}

func (p *peer) text() string {
	synctest.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.got.String()
}

func (p *peer) say(text string) {
	p.Helper()
	if _, err := io.WriteString(p.conn, text); err != nil {
		p.Errorf("sending %.60q: %v", text, err)
	}
}

// ended says that the door has ended the connection by now.
func (p *peer) ended() bool {
	synctest.Wait()
	select {
	case <-p.over:
		return true
	default:
		return false
	}
}

// raw opens a connection that says nothing. Each comes from an address of its own.
func (d *desk) raw() net.Conn {
	return d.rawFrom(fmt.Sprintf("192.0.2.%d", d.came%250+1))
}

func (d *desk) rawFrom(address string) net.Conn {
	here, there := net.Pipe()
	d.came++
	d.port.conns <- from{here, &net.TCPAddr{IP: net.ParseIP(address), Port: 1024 + d.came}}
	return there
}

// from is a connection from an address.
type from struct {
	net.Conn
	addr net.Addr
}

func (f from) RemoteAddr() net.Addr { return f.addr }

// dial opens one and only listens.
func (d *desk) dial() *peer {
	p := d.peer(d.raw())
	d.peers = append(d.peers, p)
	return p
}

// ask is the owner, who opens a connection to door.sock and sends this.
func (d *desk) ask(text string) *peer {
	d.Helper()
	here, there := net.Pipe()
	d.owner.conns <- here
	p := d.peer(there)
	d.peers = append(d.peers, p)
	p.say(text)
	return p
}

// answers sends the owner's line, and reads what the door says to it.
func (d *desk) answers(text string) (a Answer) {
	d.Helper()
	p := d.ask(text)
	d.one(p, &a)
	if !p.ended() {
		time.Sleep(lastWords)
		if !p.ended() {
			d.Error("the door leaves the connection of the owner open")
		}
	}
	return a
}

// one reads the only line that a peer has got.
func (d *desk) one(p *peer, into any) {
	d.Helper()
	got := p.text()
	r := json.NewDecoder(strings.NewReader(got))
	r.DisallowUnknownFields()
	if err := r.Decode(into); err != nil || strings.Count(got, "\n") != 1 {
		d.Fatalf("the answer is %q: %v", got, err)
	}
}

// code asks for a join code, and returns the text of its secret.
func (d *desk) code(machine string) string {
	d.Helper()
	a := d.answers(`{"want":"code","machine":"` + machine + `"}` + "\n")
	j, err := pin.ReadJoin(a.Code)
	if err != nil || !a.OK || j.Address != "192.0.2.10:7443" || j.Door != d.Fingerprint() || a.LeftS != 900 {
		d.Fatalf("%v; the code says %v, for %d s", err, j, a.LeftS)
	}
	return j.Secret.Text()
}

// tls opens one with the key of an agent, up to the first line.
func (d *desk) tls(k pin.Key) *tls.Conn {
	d.Helper()
	conn, err := k.Connect(d.Context(), d.raw(), []pin.Fingerprint{d.Fingerprint()})
	if err != nil {
		d.Fatal(err)
	}
	return conn
}

func (d *desk) signIn(k pin.Key, first string) *peer {
	d.Helper()
	p := d.peer(d.tls(k))
	d.peers = append(d.peers, p)
	if first != "" {
		// The door may be done with it before all is written. Then the pipe says so, or TLS here, when it was closed at this end already.
		if _, err := io.WriteString(p.conn, first); err != nil && !errors.Is(err, io.ErrClosedPipe) && !errors.Is(err, net.ErrClosed) {
			d.Errorf("the first line: %v", err)
		}
	}
	synctest.Wait()
	return p
}

const (
	wantReport = `{"want":"report"}` + "\n"
	welcome    = `{"ok":true,"machine":"win-2"}` + "\n"
)

// report opens the way of win-2 to the controller, and returns both ends.
func (d *desk) report(first string) (agent, inside *peer) {
	d.Helper()
	agent = d.signIn(d.agents["win-2"], first)
	if got := agent.text(); got != welcome {
		d.Fatalf("the answer is %q", got)
	}
	if name := <-d.names; name != "win-2" {
		d.Errorf("the door says that this is %q", name)
	}
	return agent, <-d.inside
}

// refused makes sure that the door has answered with a reason, and that it ends the connection.
func (p *peer) refused(why string) {
	p.Helper()
	got := p.text()
	if !strings.HasPrefix(got, `{"ok":false,"why":"`) || !strings.Contains(got, why) || strings.Count(got, "\n") != 1 || len(got) > 300 {
		p.Errorf("the answer is %q, want a reason with %q", got, why)
	}
	if !p.ended() {
		p.Error("the door leaves the connection open")
	}
}
