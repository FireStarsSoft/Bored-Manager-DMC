package e2e

import (
	"os"
	"os/exec"
	"testing"
)

func ownGroup(*exec.Cmd) {}

func ctrlC(c *exec.Cmd) error { return c.Process.Signal(os.Interrupt) }

func leashed() error { return nil } // there the holder is a unit of its own

// block makes a file unreadable, for root too.
func block(t *testing.T, path string) (release func()) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err == nil {
		err = os.WriteFile(path, []byte("no JSON"), 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	return func() { os.WriteFile(path, b, 0o600) }
}
