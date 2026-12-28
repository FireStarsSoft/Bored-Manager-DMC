package page

import (
	"encoding/binary"
	"encoding/hex"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

// mine tells whether a connection to this computer comes from a program of this account. Everybody here can see the words with which a
// browser is started, and with them the token.
func mine(c net.Conn) bool { return ownedBy(c, self) }

// self is this account. Only a test changes it: without root it cannot be another one.
var self = os.Getuid()

// looks is how often the list is read when a connection is not in it: it may change while it is read.
const looks = 3

func ownedBy(c net.Conn, uid int) bool {
	from, err := netip.ParseAddrPort(c.RemoteAddr().String())
	if err != nil {
		return false
	}
	to, err := netip.ParseAddrPort(c.LocalAddr().String())
	if err != nil {
		return false
	}
	for range looks {
		// A program may use a socket of IPv6 for an address of IPv4. It is in the other list then.
		for _, path := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
			b, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			if owner, ok := ownerOf(string(b), from, to); ok {
				return owner == uid
			}
		}
	}
	return false
}

// established is the state of a connection of which both sides are there. Once a program has closed its side, the list says 0 for the owner.
const established = "01"

// ownerOf finds the side from in a list of the connections of this computer.
func ownerOf(list string, from, to netip.AddrPort) (uid int, ok bool) {
	for line := range strings.Lines(list) {
		f := strings.Fields(line) // number, this side, other side, state, queues, timer, repeats, uid
		if len(f) < 8 || f[3] != established || !is(f[1], from) || !is(f[2], to) {
			continue
		}
		uid, err := strconv.Atoi(f[7])
		return uid, err == nil
	}
	return 0, false
}

// is compares an address as the kernel writes it: words of 32 bits in the order of this processor, and the port.
func is(text string, want netip.AddrPort) bool {
	address, port, _ := strings.Cut(text, ":")
	b, err := hex.DecodeString(address)
	if err != nil {
		return false
	}
	for i := 0; i+4 <= len(b); i += 4 {
		binary.NativeEndian.PutUint32(b[i:], binary.BigEndian.Uint32(b[i:]))
	}
	a, ok := netip.AddrFromSlice(b)
	n, err := strconv.ParseUint(port, 16, 16)
	return ok && err == nil && a.Unmap() == want.Addr().Unmap() && uint16(n) == want.Port()
}
