package e2e

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

func ownGroup(*exec.Cmd) {}

func ctrlC(c *exec.Cmd) error { return c.Process.Signal(os.Interrupt) }

func leashed() error { return nil } // there the holder is a unit of its own

// killAll ends a process with all that it has started, as the end of a session does.
func killAll(t *testing.T, pid int) {
	t.Helper()
	exec.Command("kill", "-STOP", strconv.Itoa(pid)).Run() // so that it starts nothing more
	out, _ := exec.Command("ps", "-o", "pid=", "--ppid", strconv.Itoa(pid)).Output()
	for _, f := range strings.Fields(string(out)) {
		child, _ := strconv.Atoi(f)
		killAll(t, child)
	}
	exec.Command("kill", "-KILL", strconv.Itoa(pid)).Run()
}

// block makes a file unreadable, for root too, and its holder cannot write it anew.
func block(t *testing.T, path string) (release func()) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err == nil {
		err = errors.Join(os.Mkdir(path+".tmp", 0o700), os.WriteFile(path, []byte("no JSON"), 0o600))
	}
	if err != nil {
		t.Fatal(err)
	}
	return func() { os.WriteFile(path, b, 0o600); os.Remove(path + ".tmp") }
}
