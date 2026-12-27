package run

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func TestFilesThatCannotRun(t *testing.T) {
	dir := t.TempDir()
	plain := write(t, filepath.Join(dir, "x.sh"), "#!/bin/sh\nexit 3\n", 0o600)
	unable(t, []string{plain}, 126, "chmod +x")
	os.Chmod(plain, 0o700)
	if code, _ := runReal(t, []string{plain}, nil); code != 3 {
		t.Errorf("exit code %d", code)
	}
	for text, part := range map[string]string{"exit 3\n": "#!/bin/sh", "#!/no/such/shell\n": "first line names is not there"} {
		c, err := NewChild([]string{write(t, filepath.Join(dir, fmt.Sprint(len(text))), text, 0o700)})
		if err != nil {
			t.Fatal(err)
		}
		if err = c.Start(nil); cannotStart(err) != 126 || !strings.Contains(err.Error(), part) {
			t.Errorf("%q: %v", text, err)
		}
	}
	t.Chdir(dir)
	t.Setenv("PATH", ".:"+os.Getenv("PATH"))
	unable(t, []string{"x.sh"}, 126, "./x.sh")
}

func TestSignals(t *testing.T) {
	// The command does not catch it: 128 and the number.
	code, last := runReal(t, []string{"sleep", "60"}, func(f *fake) {
		for !strings.Contains(f.kinds(), "hold") {
			unix.Nanosleep(&unix.Timespec{Nsec: 1e7}, nil)
		}
		unix.Nanosleep(&unix.Timespec{Nsec: 3e8}, nil)
		f.stop <- syscall.SIGCONT // does no harm
		f.stop <- syscall.SIGTERM
	})
	if code != 143 || !strings.Contains(last, "started=yes state=released exit=143 code=0") {
		t.Errorf("exit code %d, %s", code, last)
	}
	// It catches it and ends as it likes.
	file := filepath.Join(t.TempDir(), "ready")
	t.Setenv("DMC_TEST_CHILD", "count")
	t.Setenv("DMC_TEST_OUT", file)
	for _, s := range []os.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		if code, _ := runReal(t, []string{os.Args[0]}, func(f *fake) { ready(t, file); f.stop <- s }); code != 41 {
			t.Errorf("%v: exit code %d", s, code)
		}
		os.Remove(file)
	}
}

// innerDmc is a dmc run in a process of its own, with the real signals. Without arguments its command counts them.
func innerDmc() int {
	os.Setenv("DMC_TEST_CHILD", "count")
	args := os.Args[1:]
	if len(args) == 0 {
		args = os.Args[:1]
	}
	c, err := NewChild(args)
	if err != nil {
		return 97
	}
	d := &desk{turn: 1, granted: true}
	return Run(context.Background(), Options{Link: newFake(d.on), Ticket: "j143", Child: c, Most: -1, Stop: Signals(), Out: os.Stdout, Err: os.Stderr})
}

// A Ctrl-C reaches the command once: from the terminal when there is one, from dmc when only dmc got it.
func TestCtrlC(t *testing.T) {
	file := filepath.Join(t.TempDir(), "ready")
	t.Setenv("DMC_TEST_CHILD", "dmc")
	t.Setenv("DMC_TEST_OUT", file)
	t.Run("with a terminal", func(t *testing.T) {
		keys, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
		if err != nil {
			t.Skip(err)
		}
		defer keys.Close()
		if err := unix.IoctlSetPointerInt(int(keys.Fd()), unix.TIOCSPTLCK, 0); err != nil {
			t.Fatal(err)
		}
		n, err := unix.IoctlGetInt(int(keys.Fd()), unix.TIOCGPTN)
		if err != nil {
			t.Fatal(err)
		}
		tty, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
		if err != nil {
			t.Fatal(err)
		}
		c := exec.Command(os.Args[0])
		c.Stdin, c.Stdout, c.Stderr = tty, tty, tty
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		tty.Close()
		ready(t, file)
		keys.Write([]byte{3})
		c.Wait()
		if code := c.ProcessState.ExitCode(); code != 41 {
			t.Errorf("the command got %d signals", code-40)
		}
		os.Remove(file)
	})
	t.Run("without", func(t *testing.T) {
		c := exec.Command(os.Args[0])
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		ready(t, file)
		c.Process.Signal(os.Interrupt)
		c.Wait()
		if code := c.ProcessState.ExitCode(); code != 41 {
			t.Errorf("the command got %d signals", code-40)
		}
	})
}

// What nohup or a script in the background has switched off stays off, for dmc and for the command.
func TestIgnoredSignals(t *testing.T) {
	file := filepath.Join(t.TempDir(), "ready")
	t.Setenv("DMC_TEST_CHILD", "dmc")
	t.Setenv("DMC_TEST_OUT", file)
	c := exec.Command("sh", "-c", `trap "" HUP INT; exec "$@"`, "x", os.Args[0], "sh", "-c", `printf ready > "$DMC_TEST_OUT"; sleep 0.5; exit 9`)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	ready(t, file)
	for _, s := range []syscall.Signal{syscall.SIGHUP, syscall.SIGINT} {
		c.Process.Signal(s)
		syscall.Kill(-c.Process.Pid, s)
	}
	c.Wait()
	if code := c.ProcessState.ExitCode(); code != 9 {
		t.Errorf("exit code %d: %v", code, c.ProcessState)
	}
}

// Nobody reads what dmc prints any more: the exit code is still that of the work.
func TestClosedOutput(t *testing.T) {
	t.Setenv("DMC_TEST_CHILD", "dmc")
	read, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	read.Close()
	defer w.Close()
	c := exec.Command(os.Args[0], "sh", "-c", "exit 9")
	c.Stdout, c.Stderr = w, w
	c.Run()
	if code := c.ProcessState.ExitCode(); code != 9 {
		t.Errorf("exit code %d: %v", code, c.ProcessState)
	}
}
