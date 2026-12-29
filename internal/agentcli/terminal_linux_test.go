package agentcli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// unread tells whether a line was typed that nobody has read yet.
func unread() bool {
	n, err := unix.IoctlGetInt(0, unix.TIOCINQ)
	return err == nil && n > 0
}

type ptyChild struct {
	main *os.File
	mu   sync.Mutex
	out  []byte
}

// begin starts this test program in a pseudo terminal.
func begin(t *testing.T) terminal {
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Skip("no pseudo terminal here: ", err)
	}
	main := os.NewFile(uintptr(fd), "ptmx")
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err == nil {
		err = unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0)
	}
	if err != nil {
		t.Fatal(err)
	}
	side, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), inTerminal+"=1")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = side, side, side
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	side.Close()
	c, done := &ptyChild{main: main}, make(chan struct{})
	go func() {
		defer close(done)
		b := make([]byte, 4096)
		for {
			n, err := main.Read(b)
			c.mu.Lock()
			c.out = append(c.out, b[:n]...)
			c.mu.Unlock()
			if err != nil { // the other side is closed
				return
			}
		}
	}()
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
		<-done
		main.Close()
	})
	return c
}

func (c *ptyChild) send(keys string) { c.main.WriteString(keys) }

func (c *ptyChild) output() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return string(c.out)
}

// Every command takes the agent.toml that the service names, whatever the shell says.
func TestTheSettingsOfTheService(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "of this shell"))
	if files, _, err := places(); err != nil || filepath.Dir(files.Pause) != filepath.Dir(files.Config) {
		t.Errorf("without a service: %+v, %v", files, err)
	}
	unit := filepath.Join(home, ".config", "systemd", "user", "dmc-agent.service")
	if err := os.MkdirAll(filepath.Dir(unit), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unit, []byte("[Service]\nExecStart=%h/.local/bin/dmc-agent run\nEnvironment=\"XDG_CONFIG_HOME=/srv/anna\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if files, _, err := places(); err != nil || files.Config != "/srv/anna/dmc-agent/agent.toml" || files.Pause != "/srv/anna/dmc-agent/pause.json" {
		t.Errorf("%+v, %v", files, err)
	}
}
