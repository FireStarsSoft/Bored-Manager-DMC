package page

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// This program is also somebody who asks for a page: "stranger" stands before its address.
func init() {
	if len(os.Args) == 3 && os.Args[1] == "stranger" {
		c := http.Client{Timeout: 10 * time.Second}
		a, err := c.Get(os.Args[2])
		if err != nil {
			os.Exit(3)
		}
		a.Body.Close()
		os.Exit(0)
	}
}

const list = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:C350 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1001        0 100 1 0000000000000000 100 0 0 10 0
   1: 0100007F:C350 0100007F:9C40 01 00000000:00000000 00:00000000 00000000  1001        0 101 1 0000000000000000 20 4 30 10 -1
   2: 0100007F:9C40 0100007F:C350 01 00000000:00000000 00:00000000 00000000  1002        0 102 1 0000000000000000 20 4 30 10 -1
   3: 0100007F:9C41 0100007F:C350 05 00000000:00000000 00:00000000 00000000     0        0 0 1 0000000000000000 20 4 30 10 -1
`

func TestOwnerOf(t *testing.T) {
	at := func(port uint16) netip.AddrPort {
		return netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), port)
	}
	if uid, ok := ownerOf(list, at(40000), at(50000)); !ok || uid != 1002 {
		t.Error("the other side", uid, ok)
	}
	for _, from := range []uint16{40001, 40002, 0} { // closed, not there, one that listens
		if uid, ok := ownerOf(list, at(from), at(50000)); ok {
			t.Errorf("port %d belongs to %d", from, uid)
		}
	}
	six := "   0: 0000000000000000FFFF00000100007F:9C40 0000000000000000FFFF00000100007F:C350 01 00000000:00000000 00:00000000 00000000  1003        0 103"
	if uid, ok := ownerOf(six, at(40000), at(50000)); !ok || uid != 1003 {
		t.Error("over IPv6", uid, ok)
	}
}

// A connection of this program belongs to this account, over both kinds of socket, and to no other one.
func TestWhoseAConnectionIs(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	plain, err := net.Dial("tcp4", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	here, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer here.Close()
	if !mine(here) || ownedBy(here, os.Getuid()+1) {
		t.Error("a socket of IPv4")
	}

	fd, err := syscall.Socket(syscall.AF_INET6, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Skip("no IPv6 here: ", err)
	}
	defer syscall.Close(fd)
	to := &syscall.SockaddrInet6{Port: l.Addr().(*net.TCPAddr).Port}
	copy(to.Addr[:], net.IPv4(127, 0, 0, 1).To16())
	if err := syscall.Connect(fd, to); err != nil {
		t.Skip("no such address over IPv6 here: ", err)
	}
	other, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if !mine(other) || ownedBy(other, os.Getuid()+1) {
		t.Error("a socket of IPv6")
	}
}

// This program takes itself for another account, so its own connections are those of somebody else. That needs no root, and shows that a page
// asks when nothing is said about it.
func TestThePageAsksWhoseItIs(t *testing.T) {
	d := newDesk(t, nil)
	var mu sync.Mutex // guards self: a page that has turned somebody away does not say when it is done with that
	asks, before := d.page.o.mine, self
	is := func(uid int) {
		mu.Lock()
		defer mu.Unlock()
		self = uid
	}
	d.page.o.mine = func(c net.Conn) bool {
		mu.Lock()
		defer mu.Unlock()
		return asks(c)
	}
	d.show()
	t.Cleanup(func() { is(before) })
	is(before + 1)
	if status, _, _, err := d.try(context.Background(), "GET", d.address(), nil, ""); err == nil {
		t.Errorf("another account gets an answer: %d", status)
	}
	is(before)
	d.enter()
}

// Another account knows the address before the browser does. It gets no answer, and the token stays good.
func TestAnotherAccount(t *testing.T) {
	d := newDesk(t, func(d *desk) { d.o.mine = func(c net.Conn) bool { return ownedBy(c, os.Getuid()+1) } })
	if _, _, _, err := d.try(context.Background(), "GET", d.address(), nil, ""); err == nil {
		t.Error("it gets an answer")
	}
	if os.Getuid() != 0 {
		t.Skip("only root can be two accounts")
	}
	d = newDesk(t, nil)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run := func(uid uint32) (int, string) {
		c := exec.Command(self, "stranger", d.address())
		c.Dir = "/"
		c.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uid, Gid: uid}}
		out, err := c.CombinedOutput()
		if c.ProcessState == nil {
			t.Fatal(err)
		}
		return c.ProcessState.ExitCode(), strings.TrimSpace(string(out))
	}
	if code, out := run(65534); code != 3 {
		t.Errorf("another account: code %d, %s", code, out)
	}
	if code, out := run(0); code != 0 {
		t.Errorf("this account: code %d, %s", code, out)
	}
}
