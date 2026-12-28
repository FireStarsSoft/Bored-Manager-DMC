package far

import (
	"net"
	"syscall"
	"testing"
	"time"
)

const unsent = 0

func limitsOf(t *testing.T, c *net.TCPConn) (l limits) {
	t.Helper()
	raw, err := c.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	const idle, tries, each = 3, 16, 17 // TCP_KEEPIDLE, TCP_KEEPCNT and TCP_KEEPINTVL, which package syscall does not name
	raw.Control(func(fd uintptr) {
		get := func(level, name int) time.Duration {
			n, err := syscall.GetsockoptInt(syscall.Handle(fd), level, name)
			if err != nil {
				t.Error(err)
			}
			return time.Duration(n)
		}
		l = limits{alive: get(syscall.SOL_SOCKET, syscall.SO_KEEPALIVE) != 0, idle: get(syscall.IPPROTO_TCP, idle) * time.Second,
			each: get(syscall.IPPROTO_TCP, each) * time.Second, tries: get(syscall.IPPROTO_TCP, tries)}
	})
	return l
}
