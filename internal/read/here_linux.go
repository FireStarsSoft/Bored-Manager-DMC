package read

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const socket = "/run/docker.sock"

// Here returns the reader of this machine. Inside WSL that is a part of its virtual machine: a distribution sees all of the CPU and
// memory, but neither the units nor the containers of the others.
func Here(o Options) (Reader, error) {
	if o.Disk == "" {
		o.Disk = "/"
	}
	return &linux{o: o, disk: disk{path: o.Disk, free: free}, now: time.Now, docker: newDocker(dialSocket)}, nil
}

// WSL is only there on Windows.
func WSL(Options) (Reader, error) {
	return nil, errors.New("the virtual machine of WSL can only be read from Windows")
}

// InWSL tells whether this is a distribution of WSL.
func InWSL() bool {
	b, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	return strings.Contains(strings.ToLower(string(b)), "microsoft")
}

func free(path string) (int64, error) {
	var s unix.Statfs_t
	if err := unix.Statfs(path, &s); err != nil {
		return 0, err
	}
	return int64(s.Bavail) * int64(s.Frsize), nil // Bavail: for a user who is not root
}

func dialSocket(ctx context.Context) (net.Conn, error) {
	c, err := new(net.Dialer).DialContext(ctx, "unix", socket)
	if errors.Is(err, fs.ErrPermission) {
		return nil, fmt.Errorf("this user may not open %s, it has to be in the group of that file", socket)
	}
	return c, err
}
