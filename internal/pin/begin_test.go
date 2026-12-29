package pin

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"math/big"
	"net"
	"net/url"
	"testing"
	"time"
)

// counted counts what is taken from a connection.
type counted struct {
	net.Conn
	n int
}

func (c *counted) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.n += n
	return n, err
}

// long is a certificate of this key with three more behind it, almost as much as the library takes. Each is made of small parts, which
// take far more memory once they are read.
func long(t *testing.T, k Key) tls.Certificate {
	t.Helper()
	part, err := url.Parse("a")
	must(t, err)
	c := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Unix(0, 0), NotAfter: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)}
	for range 25_000 {
		c.URIs = append(c.URIs, part)
	}
	dense, err := x509.CreateCertificate(rand.Reader, c, c, k.secret.Public(), k.secret)
	must(t, err)
	chain := tls.Certificate{Certificate: [][]byte{k.cert.Certificate[0], dense, dense, dense}, PrivateKey: k.secret}
	if size := 3 * len(dense); size < 200<<10 || size > 256<<10 {
		t.Fatalf("the chain has %d bytes", size)
	}
	return chain
}

// Whoever sends much before his key is accepted is cut off early, on both sides, and whether his key would be good or not.
func TestMuchBeforeTheKey(t *testing.T) {
	mine, other := newKey(t), newKey(t)
	chain := long(t, other)
	look := func(ctx context.Context, c net.Conn) (*tls.Conn, Fingerprint, error) {
		f, err := Look(ctx, c)
		return nil, f, err
	}
	for name, c := range map[string]struct {
		here side
		as   func(net.Conn, *tls.Config) *tls.Conn
	}{
		"a stranger at the door":                       {doorSide(mine, false), tls.Client},
		"a stranger at the door, while a code is open": {doorSide(mine, true), tls.Client},
		"an agent that the door knows":                 {doorSide(mine, false, other.Fingerprint()), tls.Client},
		"a false door":                                 {agentSide(mine, mine.Fingerprint()), tls.Server},
		"the door":                                     {agentSide(mine, other.Fingerprint()), tls.Server},
		"a door that nobody knows yet":                 {look, tls.Server},
	} {
		t.Run(name, func(t *testing.T) {
			near, far := pair(t)
			ended := make(chan struct{})
			go func() {
				defer close(ended)
				foreign(c.as, nil, chain)(t.Context(), far)
			}()
			took := &counted{Conn: near}
			conn, f, err := c.here(t.Context(), took)
			near.Close()
			<-ended
			if took.n > mostBefore {
				t.Errorf("it has taken %d bytes, want at most %d", took.n, mostBefore)
			}
			if !errors.Is(err, ErrLong) || conn != nil || f != (Fingerprint{}) {
				t.Errorf("a connection: %v; %v, %v", conn != nil, f, err)
			}
		})
	}
}

// What the two sides of this program send has much room below the bound. When this fails with a new version of Go, look at what has become
// longer before the bound is raised.
func TestARealHandshakeIsShort(t *testing.T) {
	door, agent := newKey(t), newKey(t)
	for name, twice := range map[string]bool{"usual": false, "with a second hello": true} {
		near, far := pair(t)
		ofAgent, ofDoor := &counted{Conn: near}, &counted{Conn: far}
		ended := make(chan error, 1)
		go func() {
			_, err := agent.Connect(t.Context(), ofDoor, []Fingerprint{door.Fingerprint()})
			ended <- err
		}()
		at := doorSide(door, false, agent.Fingerprint())
		if twice { // a door that takes a kind of key for which the first hello has none
			at = foreign(tls.Server, func(c *tls.Config) { c.CurvePreferences = []tls.CurveID{tls.CurveP521} }, door.cert)
		}
		_, _, err := at(t.Context(), ofAgent)
		must(t, err)
		must(t, <-ended)
		t.Logf("%s: the agent sends %d bytes, the door %d", name, ofAgent.n, ofDoor.n)
		for side, n := range map[string]int{"agent": ofAgent.n, "door": ofDoor.n} {
			if n == 0 || 2*n > mostBefore {
				t.Errorf("%s: the %s sends %d bytes, and %d are taken", name, side, n, mostBefore)
			}
		}
	}
}

// The agent goes on right behind its handshake, and the library reads more than the handshake at once. Wherever the bound falls in that,
// nothing is lost, and what comes later has none.
func TestWhatComesRightBehindTheHandshake(t *testing.T) {
	door, agent := newKey(t), newKey(t)
	text := make([]byte, 1<<20)
	rand.Read(text)
	first, rest := text[:32<<10], text[32<<10:]
	// try has a bound of left, and returns how much was taken until the handshake was over. ahead: the agent has said more by then.
	try := func(left int, ahead bool) (taken int) {
		near, far := pair(t)
		in := &answering{counted: counted{Conn: near}, wait: make(chan struct{})}
		over, ended := make(chan struct{}), make(chan struct{})
		defer func() { near.Close(); <-ended }()
		defer close(over)
		go func() {
			defer close(ended)
			c, err := agent.Connect(t.Context(), far, []Fingerprint{door.Fingerprint()})
			if err != nil {
				t.Error(err)
				close(in.wait)
				return
			}
			if ahead {
				c.Write(first)
				close(in.wait)
			} else {
				close(in.wait)
				<-over
				return
			}
			c.Write(rest)
			c.CloseWrite()
		}()
		u := &untrusted{Conn: in, left: left}
		conf := door.config(func(Fingerprint) error { return nil })
		conf.ClientAuth = tls.RequireAnyClientCert
		c := tls.Server(u, conf)
		if err := c.HandshakeContext(t.Context()); err != nil {
			t.Errorf("with %d bytes: %v", left, err)
			return 0
		}
		u.over, taken = true, in.n
		if ahead {
			if got, err := io.ReadAll(c); err != nil || !bytes.Equal(got, text) {
				t.Errorf("with %d bytes: %d of %d bytes have come: %v", left, len(got), len(text), err)
			}
		}
		return taken
	}
	needs := try(mostBefore, false)
	more := try(mostBefore, true)
	if more <= needs {
		t.Fatalf("nothing was read ahead: %d and %d bytes", needs, more)
	}
	for _, left := range []int{needs, needs + 1, (needs + more) / 2, more} {
		if n := try(left, true); n > left {
			t.Errorf("%d bytes were taken, and %d may be", n, left)
		}
	}
}

// answering is the end of a side that has to answer first, and then reads only when wait is closed.
type answering struct {
	counted
	wait chan struct{}
	said bool
}

func (a *answering) Write(b []byte) (int, error) { a.said = true; return a.counted.Write(b) }

func (a *answering) Read(b []byte) (int, error) {
	if a.said {
		<-a.wait
	}
	return a.counted.Read(b)
}
