package pin

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"slices"
)

// protocol is the version of all that door and agent say to each other, and the only one there is.
const protocol = "dmc-door/1"

// The library calls what checks the other side before it has seen that this side has the key of its certificate, and a certificate is
// no secret. At that moment a fingerprint is only a claim. So Accept and Connect take what is known as plain lists, call nothing of the
// caller, and name the other side only when the handshake is over.

// Accept is the handshake of the door, on a connection that an agent has opened. It returns who the agent is. Without strangers only
// the known get through; with them everybody who has a key does, as a new agent has to while a join code is open.
//
// known is as old as the handshake, so the caller looks up again what the agent may do. With strangers that is also how the caller learns
// whether the key is known at all. After an error the caller closes conn.
func (k Key) Accept(ctx context.Context, conn net.Conn, known []Fingerprint, strangers bool) (*tls.Conn, Fingerprint, error) {
	c := k.config(func(f Fingerprint) error {
		if !strangers && !slices.Contains(known, f) {
			return errors.New("the door does not know this key")
		}
		return nil
	})
	c.ClientAuth = tls.RequireAnyClientCert
	return shake(ctx, tls.Server, conn, c)
}

// ErrOtherDoor is in the error of [Key.Connect] when something answers that has another key than the door.
var ErrOtherDoor = errors.New("this is not the door that the agent knows: it has another key")

// Connect is the handshake of an agent, on a connection to one of doors. There are two while the door changes its key.
//
// It returns before the door has looked at the key of the agent: a refusal arrives as the error of the first read. After an error the
// caller closes conn.
func (k Key) Connect(ctx context.Context, conn net.Conn, doors []Fingerprint) (*tls.Conn, error) {
	c := k.config(func(f Fingerprint) error {
		if !slices.Contains(doors, f) {
			return ErrOtherDoor
		}
		return nil
	})
	c.InsecureSkipVerify = true // of names and authorities, which there are none of; allow is instead of it
	t, _, err := shake(ctx, tls.Client, conn, c)
	return t, err
}

// Look is the handshake with a door that this side does not know yet. It takes any door and returns nothing but its fingerprint: nobody has
// said that it is the right one, so there is no connection to go on with. The door sees a key that is used only here. The caller closes conn.
func Look(ctx context.Context, conn net.Conn) (Fingerprint, error) {
	k, err := NewKey()
	if err != nil {
		return Fingerprint{}, err
	}
	c := k.config(func(Fingerprint) error { return nil })
	c.InsecureSkipVerify = true // as in Connect
	_, f, err := shake(ctx, tls.Client, conn, c)
	return f, err
}

// config is what both sides have in common. allow only compares: see above.
func (k Key) config(allow func(Fingerprint) error) *tls.Config {
	return &tls.Config{
		Certificates:           []tls.Certificate{k.cert},
		MinVersion:             tls.VersionTLS13,
		MaxVersion:             tls.VersionTLS13,
		NextProtos:             []string{protocol},
		SessionTicketsDisabled: true, // who comes back shows the key again
		VerifyConnection: func(s tls.ConnectionState) error {
			// The library lets a side pass that names no protocol at all.
			if s.NegotiatedProtocol != protocol {
				return fmt.Errorf("the other side does not speak %s", protocol)
			}
			f, err := peer(s)
			if err != nil {
				return err
			}
			return allow(f)
		},
	}
}

// mostError is how many characters of an error are kept. The library repeats what the other side has sent, almost all that is taken
// from it, and errors get into logs.
const mostError = 200

// shake is the handshake of either side: as is tls.Server or tls.Client. Until it is over the other side is bounded, see mostBefore. So
// NetConn of the result is not conn itself: who has to set something there keeps conn.
func shake(ctx context.Context, as func(net.Conn, *tls.Config) *tls.Conn, conn net.Conn, c *tls.Config) (*tls.Conn, Fingerprint, error) {
	u := &untrusted{Conn: conn, left: mostBefore}
	t := as(u, c)
	if err := t.HandshakeContext(ctx); err != nil {
		if len(err.Error()) > mostError {
			err = fmt.Errorf("%.*s...", mostError, err)
		}
		return nil, Fingerprint{}, err
	}
	f, err := peer(t.ConnectionState())
	if err != nil {
		return nil, Fingerprint{}, err
	}
	u.over = true
	return t, f, nil
}

// peer returns the fingerprint of the certificate that the other side has shown.
func peer(s tls.ConnectionState) (Fingerprint, error) {
	if len(s.PeerCertificates) == 0 {
		return Fingerprint{}, errors.New("the other side has shown no certificate")
	}
	public, ok := s.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	if !ok {
		return Fingerprint{}, errors.New("the key of the other side is not an Ed25519 key")
	}
	return fingerprint(public)
}
