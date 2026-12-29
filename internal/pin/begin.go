package pin

import (
	"errors"
	"fmt"
	"net"
)

// mostBefore is how many bytes are taken from the other side until its key is accepted. The library would take a certificate message of
// 256 KB from anybody, and reads all certificates in it before it asks for the key of the first: a dense one takes about 50 times its size
// in memory then. So 32 strangers at once could take far more than the door may have.
//
// An agent of this program sends 1,908 bytes in its handshake, or 2,263 when a door asks for a second hello, and a door 1,722. No part of
// that changes its length from one computer to another: a join code comes only behind it. The rest is for a later version of the library, which
// may have more in its hello. A test compares what both sides send with this number.
const mostBefore = 8 << 10

// ErrLong is in the error of a handshake in which the other side has sent too much before its key was accepted. It was told nothing.
var ErrLong = errors.New("too long")

// untrusted is a connection to somebody whose key is not accepted yet. The bound counts also what the library has read ahead: that is
// kept there and is lost to nobody, because a handshake needs no more than its own bytes, and they come first.
type untrusted struct {
	net.Conn
	left int
	over bool // the key is accepted, and there is no bound any more. It is set before anybody else can read
}

func (u *untrusted) Read(b []byte) (int, error) {
	if u.over {
		return u.Conn.Read(b)
	}
	if u.left == 0 {
		return 0, fmt.Errorf("the other side has sent %d bytes and has not shown its key: that is %w", mostBefore, ErrLong)
	}
	n, err := u.Conn.Read(b[:min(len(b), u.left)])
	u.left -= n
	return n, err
}
