package far

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/door"
	"github.com/FireStarsSoft/DevMachinesController/internal/pin"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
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

func (p *port) dial(ctx context.Context) (net.Conn, error) {
	here, there := net.Pipe()
	select {
	case p.conns <- here:
		return there, nil
	case <-p.closed:
		return nil, &net.OpError{Op: "dial", Err: fmt.Errorf("refused")}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// desk is a real door with pipes in place of the network and of the socket of the owner. It has no controller.
type desk struct {
	*testing.T
	*door.Door
	port, owner *port
	key         pin.Key // of the agent of win-2
}

func work(t *testing.T, f func(d *desk)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		d := &desk{T: t, port: newPort(), owner: newPort(), key: newKey(t)}
		dir := t.TempDir()
		k, err := pin.OpenKey(filepath.Join(dir, "door-key"))
		if err != nil {
			t.Fatal(k, err)
		}
		pins := fmt.Sprintf(`{"format":1,"pins":[{"machine":"win-2","role":"agent","key":%q,"since":"2026-12-28T10:00:00Z"}]}`, d.key.Fingerprint())
		if err := os.WriteFile(filepath.Join(dir, "pins.json"), []byte(pins), 0o600); err != nil {
			t.Fatal(err)
		}
		d.Door, err = door.New(door.Options{Folder: dir, Socket: filepath.Join(dir, "none"), Owner: d.owner, Address: "192.0.2.10:7443", Version: "9.9.9",
			Listen: func() (net.Listener, error) { return d.port, nil }, Limits: door.DefaultLimits(), Log: func(string) {}})
		if err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithCancel(context.Background())
		ended := make(chan struct{})
		go func() { d.Serve(ctx); close(ended) }()
		synctest.Wait()
		defer func() { stop(); <-ended }()
		f(d)
	})
}

func newKey(t *testing.T) pin.Key {
	t.Helper()
	k, err := pin.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// way is that of an agent with this key.
func (d *desk) way(k pin.Key) Way {
	return Way{Machine: "win-2", Address: "192.0.2.10:7443", Doors: []pin.Fingerprint{d.Fingerprint()}, Key: k, Times: DefaultTimes(),
		dial: func(ctx context.Context, _, _ string) (net.Conn, error) { return d.port.dial(ctx) }}
}

// ask is the owner at the door.
func (d *desk) ask(text string) (a door.Answer) {
	d.Helper()
	c, err := d.owner.dial(d.Context())
	if err != nil {
		d.Fatal(err)
	}
	defer c.Close()
	go io.WriteString(c, text+"\n")
	if err := json.NewDecoder(c).Decode(&a); err != nil {
		d.Fatal(err)
	}
	return a
}

// code returns the secret of a new code for win-2.
func (d *desk) code() pin.Secret {
	d.Helper()
	j, err := pin.ReadJoin(d.ask(`{"want":"code","machine":"win-2"}`).Code)
	if err != nil {
		d.Fatal(err)
	}
	return j.Secret
}

// stands says whether the door can call win-2.
func (d *desk) stands() bool {
	d.Helper()
	synctest.Wait()
	return d.ask(`{"want":"who"}`).Machines[0].Stands
}

// notes are what an agent has said.
type notes struct {
	mu   sync.Mutex
	list []string
}

func (n *notes) say(text string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.list = append(n.list, text)
}

func (n *notes) all() string {
	synctest.Wait()
	n.mu.Lock()
	defer n.mu.Unlock()
	return strings.Join(n.list, "\n")
}

// ---- what an agent says when it does not work ----

func TestJoin(t *testing.T) {
	work(t, func(d *desk) {
		k := newKey(t)
		s := d.code()
		a, err := d.way(k).Check(d.Context(), s)
		if err != nil || a.Machine != "win-2" || a.Version != "9.9.9" || a.LeftS != 900 || a.Controller {
			t.Errorf("check: %+v, %v", a, err)
		}
		if m, err := d.way(k).Join(d.Context(), s, "anna"); err != nil || m != "win-2" {
			t.Errorf("join: %q, %v", m, err)
		}
		if got := d.ask(`{"want":"who"}`).Machines; len(got) != 1 || got[0].User != "anna" {
			t.Errorf("the door knows %+v", got)
		}
		if _, err := d.way(newKey(t)).Join(d.Context(), s, "anna"); err == nil || !strings.Contains(err.Error(), "the door says: this code was used") {
			t.Errorf("the second one with a code: %v", err)
		}
	})
}

// The answer to join is lost, and the code is used up. The agent finds out that it has joined.
func TestTheAnswerToJoinIsLost(t *testing.T) {
	work(t, func(d *desk) {
		s, n := d.code(), 0
		w := d.way(newKey(t))
		w.dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
			c, err := d.port.dial(ctx)
			if n++; n == 1 && err == nil {
				c = &deaf{Conn: c, way: w, t: t}
			}
			return c, err
		}
		if m, err := w.Join(d.Context(), s, "anna"); err != nil || m != "win-2" {
			t.Errorf("%q, %v", m, err)
		}
		if n != 2 {
			t.Errorf("%d connections", n)
		}
	})
}

// The same when it was a repair: the agent of this computer stands with the key that the door knows.
func TestTheAnswerToARepairIsLost(t *testing.T) {
	work(t, func(d *desk) {
		ctx, stop := context.WithCancel(d.Context())
		var agent sync.WaitGroup
		agent.Go(func() { d.way(d.key).Stand(ctx, func(string) {}) })
		defer func() { stop(); agent.Wait() }()
		if !d.stands() {
			t.Fatal("it does not stand")
		}
		for _, machine := range []string{"win-2", "win-3", ""} { // only the first is what the door says
			s, n := d.code(), 0
			w := d.way(d.key)
			w.Machine = machine
			w.dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
				c, err := d.port.dial(ctx)
				if n++; n == 1 && err == nil {
					c = &deaf{Conn: c, way: w, t: t}
				}
				return c, err
			}
			if m, err := w.Join(d.Context(), s, "anna"); (machine == "win-2") != (err == nil) || err == nil && m != machine {
				t.Errorf("as %q: %q, %v", machine, m, err)
			}
		}
	})
}

// deaf is a connection that is cut when the door answers: its first record behind the handshake is the answer.
type deaf struct {
	net.Conn
	way  Way
	t    *testing.T
	sent int
}

func (c *deaf) Write(b []byte) (int, error) { c.sent++; return c.Conn.Write(b) }

func (c *deaf) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if c.sent > 2 { // hello; certificate and finished; join
		c.Conn.Close()
		return 0, io.EOF
	}
	return n, err
}

func TestWords(t *testing.T) {
	work(t, func(d *desk) {
		s := d.code()
		time.Sleep(16 * time.Minute)
		stranger := newKey(t)
		speaks := func(server func(c net.Conn)) Way {
			w := d.way(stranger)
			w.dial = func(context.Context, string, string) (net.Conn, error) {
				here, there := net.Pipe()
				go func() { defer there.Close(); server(there) }()
				return here, nil
			}
			return w
		}
		report := func(w Way) error {
			c, err := w.Report(false)(d.Context())
			if c != nil {
				t.Errorf("a connection: %v", c)
			}
			return err
		}
		other := d.way(d.key)
		other.Doors = []pin.Fingerprint{stranger.Fingerprint()}
		named := d.way(d.key)
		named.Machine = "win-3"
		ofDoor := newKey(t)
		silent := func(then func(*tls.Conn)) Way { // a door that proves who it is
			w := speaks(func(c net.Conn) {
				conn, _, err := ofDoor.Accept(context.Background(), c, nil, true)
				if err != nil {
					t.Error(err)
					return
				}
				bufio.NewReader(conn).ReadString('\n')
				then(conn)
			})
			w.Doors = []pin.Fingerprint{ofDoor.Fingerprint()}
			return w
		}
		check := func(w Way) error { _, err := w.Check(d.Context(), s); return err }
		stand := func(w Way) error { _, err := w.enter(d.Context(), wire.WantStand, false); return err }
		join := func(w Way) error { _, err := w.Join(d.Context(), s, "anna"); return err }
		for name, c := range map[string]struct {
			err   error
			stage Stage
			want  string
		}{
			"check with a code whose time is over": {check(d.way(stranger)), AtAnswer, "this code is not valid any more"},
			"join with one":                        {join(d.way(stranger)), AtAnswer, "this code is not valid any more"},
			"a machine that was removed":           {report(d.way(stranger)), AtAnswer, "the door does not know the key of this computer"},
			"no controller":                        {report(d.way(d.key)), AtAnswer, "the door says: the controller does not answer"},
			"another name in agent.toml":           {stand(named), AtAnswer, `the door knows this computer as "win-2", and agent.toml says "win-3"`},
			"another door":                         {report(other), AtDoor, "has another key than the one that this computer knows"},
			"no door": {report(speaks(func(c net.Conn) {
				c.Read(make([]byte, 1))
				go io.Copy(io.Discard, c)
				io.WriteString(c, "HTTP/1.0 400 Bad Request\r\n\r\n")
			})), AtDoor, "is no dmc door"},
			"one that hangs up":                 {report(speaks(func(c net.Conn) { c.Read(make([]byte, 1)) })), AtDoor, "has closed the connection at once"},
			"one that says nothing":             {report(speaks(func(c net.Conn) { io.Copy(io.Discard, c) })), AtDoor, "takes connections, and then says nothing"},
			"a door that closes without a word": {report(silent(func(c *tls.Conn) { c.NetConn().Close() })), AtAnswer, "the door has closed the connection without a word. When that happens again: the door does not know"},
			"the same, for a code":              {check(silent(func(c *tls.Conn) { c.NetConn().Close() })), AtAnswer, "without a word. When that happens again: this code is not valid any more"},
			"a door that does not answer":       {report(silent(func(c *tls.Conn) { io.Copy(io.Discard, c) })), AtAnswer, "did not answer in 10s"},
			"a door that says something else":   {report(silent(func(c *tls.Conn) { io.WriteString(c, "hello\n") })), AtAnswer, "the answer of the door cannot be read"},
			"a door that says more than fits":   {report(silent(func(c *tls.Conn) { io.WriteString(c, strings.Repeat("x", mostLine+1)) })), AtAnswer, "the answer of the door cannot be read"},
			"a door with another number of its words": {report(speaks(func(c net.Conn) {
				tls.Server(c, &tls.Config{NextProtos: []string{"dmc-door/2"}, GetCertificate: fromKey(t)}).Handshake()
			})), AtDoor, "speaks another version"},
		} {
			trouble, ok := c.err.(*Trouble)
			if !ok || trouble.Stage != c.stage || !strings.Contains(trouble.Error(), c.want) {
				t.Errorf("%s: %#v, want stage %d and %q", name, c.err, c.stage, c.want)
			}
			if ok && strings.Contains(trouble.Error(), "tls:") && name != "no door" {
				t.Errorf("%s: that is not for people: %v", name, trouble)
			}
		}
	})
}

func fromKey(t *testing.T) func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	return func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		return nil, fmt.Errorf("it does not come to this")
	}
}

func TestLookAndReach(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	k := newKey(t)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); k.Accept(context.Background(), c, nil, false) }()
		}
	}()
	address := l.Addr().String()
	if took, err := Reach(t.Context(), address, 5*time.Second); err != nil || took < 0 || took > 5*time.Second { // the clock of Windows may see no time go by
		t.Errorf("%s, %v", took, err)
	}
	// It does not matter that this door lets nobody in.
	if f, err := Look(t.Context(), address, 5*time.Second); err != nil || f != k.Fingerprint() {
		t.Errorf("%v, %v; want %v", f, err, k.Fingerprint())
	}
	l.Close()
	if _, err := Look(t.Context(), address, 5*time.Second); err == nil || !strings.HasPrefix(err.Error(), "cannot connect to "+address) {
		t.Errorf("a closed port: %v", err)
	}
	if _, err := Reach(t.Context(), "nobody.invalid:7443", 5*time.Second); err == nil || !strings.Contains(err.Error(), "nobody.invalid:7443") {
		t.Errorf("no such name: %v", err)
	}
}

// The no of a door to a key is an alert of TLS, when the system does not lose it. The pipes above lose it always.
func TestTheDoorRefusesTheKey(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	k := newKey(t)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				k.Accept(context.Background(), c, nil, false)
				io.Copy(io.Discard, c) // what is not read here would make a reset of the end, and that overtakes the alert
			}()
		}
	}()
	w := Way{Machine: "win-2", Address: l.Addr().String(), Doors: []pin.Fingerprint{k.Fingerprint()}, Key: newKey(t), Times: DefaultTimes()}
	if _, err := w.Report(false)(t.Context()); err == nil || !strings.HasPrefix(err.Error(), "the door does not know the key of this computer") {
		t.Errorf("report: %v", err)
	}
	s, err := pin.NewJoin(w.Address, k.Fingerprint())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Check(t.Context(), s.Secret); err == nil || !strings.HasPrefix(err.Error(), "this code is not valid any more") {
		t.Errorf("check: %v", err)
	}
}

// ---- standing ----

// path is a network that can go silent: what is sent then is lost, and nobody hears of it.
type path struct {
	d     *desk
	mu    sync.Mutex
	dials []time.Time
	mute  *bool // of the newest connection
}

func (p *path) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	out, err := p.d.port.dial(ctx)
	if err != nil {
		return nil, err
	}
	here, there := net.Pipe()
	mute := new(bool)
	p.mu.Lock()
	p.dials, p.mute = append(p.dials, time.Now()), mute
	p.mu.Unlock()
	pass := func(to, from net.Conn) {
		b := make([]byte, 32<<10)
		for {
			n, err := from.Read(b)
			p.mu.Lock()
			lost := *mute
			p.mu.Unlock()
			if lost && err == nil {
				continue
			}
			if err != nil {
				if !lost { // a cable that is out tells nobody
					to.Close()
				}
				return
			}
			to.Write(b[:n])
		}
	}
	go pass(out, there)
	go pass(there, out)
	p.d.Cleanup(func() { out.Close(); there.Close() })
	return here, nil
}

func (p *path) silence() {
	p.mu.Lock()
	defer p.mu.Unlock()
	*p.mute = true
}

func (p *path) count() int {
	synctest.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.dials)
}

func TestTheDoorGoesSilent(t *testing.T) {
	work(t, func(d *desk) {
		p := &path{d: d}
		w := d.way(d.key)
		w.dial = p.dial
		ctx, stop := context.WithCancel(d.Context())
		defer stop()
		var n notes
		ended := make(chan struct{})
		go func() { w.Stand(ctx, n.say); close(ended) }()
		// Signs of life go both ways, so a connection on which nothing happens stays.
		if time.Sleep(10*time.Minute + time.Second); !d.stands() || p.count() != 1 {
			t.Fatalf("after ten minutes: %v, %d connections, %s", d.stands(), p.count(), n.all())
		}
		p.silence()
		if time.Sleep(59 * time.Second); p.count() != 1 {
			t.Errorf("it gives up before 90 s: %s", n.all())
		}
		time.Sleep(34 * time.Second) // the last ping came a second before the silence
		if p.count() != 2 || !d.stands() || !strings.Contains(n.all(), "nothing has come from it for 1m30s") {
			t.Errorf("after 93 s: %d connections, %v, %s", p.count(), d.stands(), n.all())
		}
		stop()
		<-ended
	})
}

// Two computers with a copy of one key. The older one goes, does not come back at once, does not push the new one out, and is there again
// when that one has gone.
func TestTwoThatStandWithOneKey(t *testing.T) {
	work(t, func(d *desk) {
		type agent struct {
			path  path
			notes notes
			stop  context.CancelFunc
			ended chan struct{}
		}
		start := func() *agent {
			a := &agent{path: path{d: d}, ended: make(chan struct{})}
			w := d.way(d.key)
			w.dial = a.path.dial
			var ctx context.Context
			ctx, a.stop = context.WithCancel(context.Background())
			go func() { w.Stand(ctx, a.notes.say); close(a.ended) }()
			synctest.Wait()
			return a
		}
		old := start()
		defer func() { old.stop(); <-old.ended }()
		time.Sleep(time.Minute)
		young := start()
		if time.Sleep(20 * time.Second); old.path.count() != 1 || !strings.Contains(old.notes.all(), "another agent with the key of this computer") {
			t.Errorf("the old one: %d connections, %s", old.path.count(), old.notes.all())
		}
		if time.Sleep(20 * time.Minute); young.path.count() != 1 || young.notes.all() != "" || !d.stands() {
			t.Errorf("the new one was pushed out: %d connections, %s", young.path.count(), young.notes.all())
		}
		if got := old.path.count(); got < 20 || got > 60 || !strings.Contains(old.notes.all(), "another agent of win-2 is here") {
			t.Errorf("the old one tries %d times, and says %s", got, old.notes.all())
		}
		young.stop()
		<-young.ended
		if time.Sleep(40 * time.Second); !d.stands() {
			t.Errorf("nobody stands: %s", old.notes.all())
		}
	})
}

func TestItSaysNoToACall(t *testing.T) {
	work(t, func(d *desk) {
		ctx, stop := context.WithCancel(d.Context())
		ended := make(chan struct{})
		go func() { d.way(d.key).Stand(ctx, func(string) {}); close(ended) }()
		synctest.Wait()
		began := time.Now()
		if a := d.ask(`{"want":"carry","machine":"win-2"}`); a.OK || a.Why != "win-2 says: this version of dmc-agent cannot carry a connection yet" || time.Since(began) > time.Second {
			t.Errorf("%+v after %s", a, time.Since(began))
		}
		stop()
		<-ended
	})
	for do, want := range map[string]string{"speed": "cannot measure the speed yet", "dance": `does not know what "dance" is`} {
		if got := declines(do); !strings.Contains(got, want) {
			t.Errorf("%s: %s", do, got)
		}
	}
}
