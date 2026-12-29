package door

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"math/big"
	"net"
	"net/url"
	"testing"
	"testing/synctest"
	"time"
)

// taken counts what the other end of a pipe has taken.
type taken struct {
	net.Conn
	n int
}

func (c *taken) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	c.n += n
	return n, err
}

// A stranger can send certificates that take 50 times as much memory when they are read. The door cuts him off before it has them, and he
// gets no place in the time of a code either.
func TestAStrangerWithALongCertificate(t *testing.T) {
	const enough = 16 << 10
	public, secret, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	part, err := url.Parse("a")
	must(t, err)
	cert := func(parts int) []byte {
		c := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Unix(0, 0), NotAfter: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)}
		for range parts {
			c.URIs = append(c.URIs, part)
		}
		der, err := x509.CreateCertificate(rand.Reader, c, c, public, secret)
		must(t, err)
		return der
	}
	dense := cert(25_000)
	chain := tls.Certificate{Certificate: [][]byte{cert(0), dense, dense, dense}, PrivateKey: secret}
	for name, invited := range map[string]bool{"no code": false, "while a code is open": true} {
		t.Run(name, func(t *testing.T) {
			work(t, nil, func(d *desk) {
				if invited {
					d.code("win-3")
				}
				c := &taken{Conn: d.raw()}
				conn := tls.Client(c, &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS13, NextProtos: []string{"dmc-door/1"}, Certificates: []tls.Certificate{chain}})
				err := conn.Handshake()
				synctest.Wait()
				if c.n > enough || err == nil {
					t.Errorf("the door has taken %d bytes, want less than %d; the stranger hears %v", c.n, enough, err)
				}
				d.report(wantReport) // the others do not notice
			})
		})
	}
}
