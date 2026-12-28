package far

import (
	"net"
	"syscall"
	"testing"
	"time"
)

const unsent = 90 * time.Second

func limitsOf(t *testing.T, c *net.TCPConn) (l limits) {
	t.Helper()
	raw, err := c.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	raw.Control(func(fd uintptr) {
		get := func(level, name int) time.Duration {
			n, err := syscall.GetsockoptInt(int(fd), level, name)
			if err != nil {
				t.Error(err)
			}
			return time.Duration(n)
		}
		l = limits{get(syscall.SOL_SOCKET, syscall.SO_KEEPALIVE) != 0, get(syscall.IPPROTO_TCP, syscall.TCP_KEEPIDLE) * time.Second,
			get(syscall.IPPROTO_TCP, syscall.TCP_KEEPINTVL) * time.Second, get(syscall.IPPROTO_TCP, syscall.TCP_KEEPCNT), get(syscall.IPPROTO_TCP, userTimeout) * time.Millisecond}
	})
	return l
}
