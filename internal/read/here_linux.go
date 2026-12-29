package read

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const socket = "/run/docker.sock"

// Here returns the reader of this machine. Inside WSL that is a part of its virtual machine: a distribution sees all of the CPU and
// memory, but neither the units nor the containers of the others.
func Here(o Options) (Reader, error) { return here(o, theSys), nil }

func here(o Options, f sys) *linux {
	if o.Disk == "" {
		o.Disk = "/"
	}
	return &linux{o: o, disk: disk{path: o.Disk, room: room}, drives: newDrives(o, f.lookAt, f.linuxKind), now: time.Now, docker: newDocker(dialSocket)}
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

func room(path string) (free, size int64, err error) {
	var s unix.Statfs_t
	if err := unix.Statfs(path, &s); err != nil {
		return 0, 0, err
	}
	return int64(s.Bavail) * int64(s.Frsize), int64(s.Blocks) * int64(s.Frsize), nil // Bavail: for a user who is not root
}

// theSys are the files of this kernel.
var theSys = sys{
	text: func(path string) string {
		b, _ := os.ReadFile(path)
		return string(b)
	},
	real: func(path string) string {
		p, _ := filepath.EvalSymlinks(path)
		return p
	},
	list: func(path string) (names []string) {
		all, _ := os.ReadDir(path)
		for _, e := range all {
			names = append(names, e.Name())
		}
		return names
	},
}

// lookAt finds where a folder is, and how much room there is. All answers are about the same file system, also when one is mounted or taken
// away meanwhile: the folder stays open until the last of them.
func (f sys) lookAt(d Drive) (spot, error) {
	fd, err := unix.Open(d.Folder, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return spot{}, noFolder(d.Folder, err)
	}
	defer unix.Close(fd)
	var s unix.Statfs_t
	if err := unix.Fstatfs(fd, &s); err != nil {
		return spot{}, fmt.Errorf("cannot see how much is free at %s: %w", d.Folder, err)
	}
	own := "/" + strconv.Itoa(fd)
	info := fieldOf(f.text("/proc/self/fdinfo"+own), "mnt_id:")
	at, device, source, ok := mounted(f.text("/proc/self/mountinfo"), info)
	if !ok {
		return spot{}, fmt.Errorf("the drive of %s is taken away just now", d.Folder)
	}
	folder, err := os.Readlink("/proc/self/fd" + own)
	if err != nil {
		return spot{}, err
	}
	return spot{at: at, due: planned(f.text("/etc/fstab"), folder), device: device, source: source,
		size: int64(s.Blocks) * int64(s.Frsize), free: int64(s.Bavail) * int64(s.Frsize)}, nil
}

// fieldOf returns the word behind a name at the beginning of a line.
func fieldOf(text, name string) string {
	for line := range strings.Lines(text) {
		if f := strings.Fields(line); len(f) == 2 && f[0] == name {
			return f[1]
		}
	}
	return ""
}

func dialSocket(ctx context.Context) (net.Conn, error) {
	c, err := new(net.Dialer).DialContext(ctx, "unix", socket)
	if errors.Is(err, fs.ErrPermission) {
		return nil, fmt.Errorf("this user may not open %s, it has to be in the group of that file", socket)
	}
	return c, err
}
