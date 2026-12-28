package e2e

import (
	"fmt"
	"os"
	"strings"
)

// peak is the most memory that a process has had until now, in bytes.
func peak(pid int) (n int64, err error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0, err
	}
	_, rest, _ := strings.Cut(string(b), "\nVmHWM:")
	_, err = fmt.Sscanf(rest, "%d kB", &n)
	return n << 10, err
}
