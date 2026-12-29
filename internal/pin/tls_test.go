package pin

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func newKey(t *testing.T) Key {
	t.Helper()
	k, err := NewKey()
	must(t, err)
	return k
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// pair returns the two ends of a TCP connection. A pipe has no room for what the other side does not read, as an alert.
func pair(t *testing.T) (door, agent net.Conn) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	defer l.Close()
	agent, err = net.Dial("tcp", l.Addr().String())
	must(t, err)
	door, err = l.Accept()
	must(t, err)
	for _, c := range []net.Conn{door, agent} {
		t.Cleanup(func() { c.Close() })
		must(t, c.SetDeadline(time.Now().Add(20*time.Second)))
	}
	return door, agent
}

// side is one end of a sign-in, with all that it knows of the other.
type side func(context.Context, net.Conn) (*tls.Conn, Fingerprint, error)

func doorSide(k Key, strangers bool, known ...Fingerprint) side {
	return func(ctx context.Context, c net.Conn) (*tls.Conn, Fingerprint, error) {
		return k.Accept(ctx, c, known, strangers)
	}
}

func agentSide(k Key, doors ...Fingerprint) side {
	return func(ctx context.Context, c net.Conn) (*tls.Conn, Fingerprint, error) {
		conn, err := k.Connect(ctx, c, doors)
		return conn, Fingerprint{}, err
	}
}

// foreign is a side that does not come from this package and checks nothing.
func foreign(as func(net.Conn, *tls.Config) *tls.Conn, change func(*tls.Config), certs ...tls.Certificate) side {
	return func(ctx context.Context, c net.Conn) (*tls.Conn, Fingerprint, error) {
		config := &tls.Config{Certificates: certs, InsecureSkipVerify: true, ClientAuth: tls.RequestClientCert, NextProtos: []string{"dmc-door/1"}}
		if change != nil {
			change(config)
		}
		conn := as(c, config)
		return conn, Fingerprint{}, conn.HandshakeContext(ctx)
	}
}

type outcome struct {
	conn *tls.Conn
	peer Fingerprint
	err  error  // of the handshake
	got  string // what came from the other side as data
}

// signIn lets both sides shake hands and then, where a side thinks that it went well, say a line and listen to the other.
func signIn(t *testing.T, door, agent side) (d, a outcome) {
	t.Helper()
	dc, ac := pair(t)
	run := func(s side, c net.Conn, line string, o *outcome) {
		defer c.Close()
		if o.conn, o.peer, o.err = s(t.Context(), c); o.err != nil {
			return
		}
		io.WriteString(o.conn, line)
		o.conn.CloseWrite()
		b, _ := io.ReadAll(o.conn)
		o.got = string(b)
	}
	done := make(chan bool)
	go func() {
		run(door, dc, "from the door", &d)
		close(done)
	}()
	run(agent, ac, "from the agent", &a)
	<-done
	return d, a
}

func TestSignIn(t *testing.T) {
	door, agent, other := newKey(t), newKey(t), newKey(t)
	secret, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(t, err)
	ec := selfSigned(t, secret)
	// The certificate is that of the right side, and it goes out to everybody who asks. The key is not.
	stolen := func(from Key) tls.Certificate {
		return tls.Certificate{Certificate: from.cert.Certificate, PrivateKey: other.cert.PrivateKey}
	}
	old := func(c *tls.Config) { c.MinVersion, c.MaxVersion = tls.VersionTLS12, tls.VersionTLS12 }
	var many []string // much, and still taken: the library puts them into its error
	for range mostBefore / 2 / 250 {
		many = append(many, strings.Repeat("x", 250))
	}
	speaks := func(names ...string) func(*tls.Config) { return func(c *tls.Config) { c.NextProtos = names } }

	rightDoor := doorSide(door, false, other.Fingerprint(), agent.Fingerprint())
	openDoor := doorSide(door, true, agent.Fingerprint()) // as while a join code is open
	rightAgent := agentSide(agent, door.Fingerprint())

	for _, c := range []struct {
		name        string
		door, agent side
		by          string // who refuses; empty: nobody
		why         string
	}{
		{"right", rightDoor, rightAgent, "", ""},
		{"right, while the key of the door changes", rightDoor, agentSide(agent, other.Fingerprint(), door.Fingerprint()), "", ""},
		{"unknown key, while a code is open", openDoor, agentSide(newKey(t), door.Fingerprint()), "", ""},

		{"wrong door", doorSide(other, true), rightAgent, "agent", "not the door"},
		{"no door is named", rightDoor, agentSide(agent), "agent", "not the door"},
		{"unknown key", rightDoor, agentSide(newKey(t), door.Fingerprint()), "door", "does not know this key"},
		{"no certificate", openDoor, foreign(tls.Client, nil), "door", "certificate"},
		{"certificate of another agent", rightDoor, foreign(tls.Client, nil, stolen(agent)), "door", "signature"},
		{"certificate of another agent, while a code is open", openDoor, foreign(tls.Client, nil, stolen(agent)), "door", "signature"},
		{"certificate of the door", foreign(tls.Server, nil, stolen(door)), rightAgent, "agent", "signature"},
		{"ECDSA agent", openDoor, foreign(tls.Client, nil, ec), "door", "Ed25519"},
		{"ECDSA door", foreign(tls.Server, nil, ec), rightAgent, "agent", "Ed25519"},
		{"TLS 1.2 agent", openDoor, foreign(tls.Client, old, agent.cert), "door", "version"},
		{"TLS 1.2 door", foreign(tls.Server, old, door.cert), rightAgent, "agent", "version"},
		{"other ALPN of the agent", openDoor, foreign(tls.Client, speaks("dmc-door/2"), agent.cert), "door", "application protocol"},
		{"very many ALPN of the agent", openDoor, foreign(tls.Client, speaks(many...), agent.cert), "door", "application protocol"},
		{"other ALPN of the door", foreign(tls.Server, speaks("dmc-door/2"), door.cert), rightAgent, "agent", "application protocol"},
		{"no ALPN of the agent", openDoor, foreign(tls.Client, speaks(), agent.cert), "door", "dmc-door/1"},
		{"no ALPN of the door", foreign(tls.Server, speaks(), door.cert), rightAgent, "agent", "dmc-door/1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, a := signIn(t, c.door, c.agent)
			if c.by == "" {
				if d.err != nil || a.err != nil {
					t.Fatalf("door: %v; agent: %v", d.err, a.err)
				}
				if d.got != "from the agent" || a.got != "from the door" {
					t.Errorf("the door got %q, the agent %q", d.got, a.got)
				}
				if s := a.conn.ConnectionState(); s.Version != tls.VersionTLS13 || s.NegotiatedProtocol != "dmc-door/1" || s.DidResume {
					t.Errorf("version %x, protocol %q, resumed %v", s.Version, s.NegotiatedProtocol, s.DidResume)
				}
				return
			}
			refuser := map[string]outcome{"door": d, "agent": a}[c.by]
			if refuser.err == nil || !strings.Contains(refuser.err.Error(), c.why) {
				t.Errorf("the %s says %v, want something with %q", c.by, refuser.err, c.why)
			}
			if refuser.err != nil && len(refuser.err.Error()) > 1000 {
				t.Errorf("the %s says it in %d bytes", c.by, len(refuser.err.Error()))
			}
			if is := errors.Is(refuser.err, ErrOtherDoor); is != (c.why == "not the door") {
				t.Errorf("the %s says %v, and that this is ErrOtherDoor: %v", c.by, refuser.err, is)
			}
			if refuser.conn != nil || refuser.peer != (Fingerprint{}) {
				t.Errorf("the %s refuses and still names a connection or a peer", c.by)
			}
			if d.got != "" || a.got != "" {
				t.Errorf("data came through: the door got %q, the agent %q", d.got, a.got)
			}
		})
	}
}

func TestTheDoorLearnsWhoItIs(t *testing.T) {
	door, agent := newKey(t), newKey(t)
	for _, strangers := range []bool{false, true} {
		var known []Fingerprint
		if !strangers {
			known = []Fingerprint{agent.Fingerprint()}
		}
		d, _ := signIn(t, doorSide(door, strangers, known...), agentSide(agent, door.Fingerprint()))
		if d.err != nil || d.peer != agent.Fingerprint() {
			t.Errorf("strangers %v: %v, %v; want %v", strangers, d.peer, d.err, agent.Fingerprint())
		}
	}
}

// Who looks needs no code and no key of its own: the door is named also when it lets nobody in. A thief of its certificate is not.
func TestLook(t *testing.T) {
	door := newKey(t)
	for name, c := range map[string]struct {
		door side
		want string // empty: it is named
	}{
		"a door that lets nobody in": {doorSide(door, false), ""},
		"a door with an open code":   {doorSide(door, true), ""},
		"the certificate alone":      {foreign(tls.Server, nil, tls.Certificate{Certificate: door.cert.Certificate, PrivateKey: newKey(t).secret}), "signature"},
		"another version":            {foreign(tls.Server, func(c *tls.Config) { c.NextProtos = []string{"dmc-door/2"} }, door.cert), "application protocol"},
	} {
		d, a := pair(t)
		go func() {
			c.door(t.Context(), d)
			d.Close()
		}()
		f, err := Look(t.Context(), a)
		if c.want == "" && (err != nil || f != door.Fingerprint()) {
			t.Errorf("%s: %v, %v", name, f, err)
		}
		if c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want) || f != (Fingerprint{})) {
			t.Errorf("%s: %v, %v; want an error with %q", name, f, err, c.want)
		}
	}
}

// tickets counts what a door hands out to come back without a handshake.
type tickets struct {
	tls.ClientSessionCache
	n int
}

func (c *tickets) Get(string) (*tls.ClientSessionState, bool) { return nil, false }
func (c *tickets) Put(string, *tls.ClientSessionState)        { c.n++ }

func TestNoTickets(t *testing.T) {
	door, agent := newKey(t), newKey(t)
	var c tickets
	named := func(config *tls.Config) { config.ServerName, config.ClientSessionCache = "door", &c }
	d, a := signIn(t, doorSide(door, false, agent.Fingerprint()), foreign(tls.Client, named, agent.cert))
	if d.err != nil || a.got != "from the door" {
		t.Fatalf("door: %v; the agent got %q", d.err, a.got)
	}
	if c.n != 0 {
		t.Errorf("%d tickets", c.n)
	}
}

func TestASilentPeer(t *testing.T) {
	k := newKey(t)
	for name, s := range map[string]side{"door": doorSide(k, true), "agent": agentSide(k, k.Fingerprint())} {
		c, _ := pair(t)
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		conn, _, err := s(ctx, c)
		cancel()
		if conn != nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func selfSigned(t *testing.T, k crypto.Signer) tls.Certificate {
	t.Helper()
	c, err := certificate(k)
	must(t, err)
	return c
}
