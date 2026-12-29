package speed

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestMain also is the other programs of TestTwoProgramsWithOneDay.
func TestMain(m *testing.M) {
	if path := os.Getenv("DMC_TEST_DAY"); path != "" {
		d := NewDay(path)
		fmt.Println("ready")
		bufio.NewReader(os.Stdin).ReadString('\n') // all begin at once
		for range 25 {
			room, done, err := d.Reserve(1<<50, 240_000_000, 1)
			if err != nil || room != 240_000_000 {
				fmt.Println(room, err)
				os.Exit(1)
			}
			done(1_000_001)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// dmc-agent run and a command that measures count into one file. No byte is lost between them.
func TestTwoProgramsWithOneDay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "own", "speed.json")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var all []*exec.Cmd
	var begin []func()
	for range 3 {
		c := exec.Command(self)
		c.Env = append(os.Environ(), "DMC_TEST_DAY="+path)
		in, err := c.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out, err := c.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		if line, err := bufio.NewReader(out).ReadString('\n'); line != "ready\n" {
			t.Fatal(line, err)
		}
		all, begin = append(all, c), append(begin, func() { in.Write([]byte("\n")) })
	}
	for _, f := range begin {
		f()
	}
	for _, c := range all {
		if err := c.Wait(); err != nil {
			t.Error(err)
		}
	}
	u, err := NewDay(path).read()
	if want := int64(3 * 25 * 1_000_001); err != nil || u.Bytes != want {
		t.Errorf("%d bytes are written down, want %d; %v", u.Bytes, want, err)
	}
}

// Somebody who keeps the lock holds nothing up for ever: then nothing is measured, and what was set apart before counts.
func TestTheLockOfADayIsTaken(t *testing.T) {
	defer func(d time.Duration) { lockWait = d }(lockWait)
	lockWait = 50 * time.Millisecond
	path := filepath.Join(t.TempDir(), "speed.json")
	d := NewDay(path)
	_, done, err := d.Reserve(1e9, 2e8, 1)
	if err != nil {
		t.Fatal(err)
	}
	f, err := lockFile(path + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	if room, _, err := NewDay(path).Reserve(1e9, 2e8, 1); err == nil || room != 0 {
		t.Errorf("%d, %v", room, err)
	}
	done(5)
	f.Close()
	if u, err := d.read(); err != nil || u.Bytes != 2e8 {
		t.Errorf("%+v, %v", u, err)
	}
}
