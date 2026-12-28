package host

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestWorker(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.json")
	if got := Worker(path); got != 0 {
		t.Errorf("without a file: %d", got)
	}
	begun, other := time.Now(), newProcess(t)
	for _, c := range []struct {
		s    Status
		want int
	}{
		{Status{At: begun, PID: os.Getpid()}, os.Getpid()},
		{Status{At: time.Now(), PID: other}, other},
		{Status{At: begun}, 0},                                    // an agent that does not say it
		{Status{At: begun.Add(-time.Hour), PID: os.Getpid()}, 0},  // it runs no more
		{Status{At: begun.Add(-20 * time.Second), PID: other}, 0}, // the number has gone to another one since
		{Status{At: begun, PID: 3}, 0},                            // Windows has no such number
	} {
		c.s.Format = StatusFormat
		if err := c.s.write(path); err != nil {
			t.Fatal(err)
		}
		if got := Worker(path); got != c.want {
			t.Errorf("%+v: %d, want %d", c.s, got, c.want)
		}
	}
}

// newProcess is one that is younger than the test, and waits for a word.
func newProcess(t *testing.T) int {
	c := exec.Command("cmd.exe")
	in, err := c.StdinPipe()
	if err == nil {
		err = c.Start()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close(); c.Wait() })
	return c.Process.Pid
}
