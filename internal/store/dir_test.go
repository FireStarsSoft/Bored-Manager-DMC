package store

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func open(t *testing.T, path string) *Dir {
	t.Helper()
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func put(t *testing.T, path, text string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	must(t, os.WriteFile(path, []byte(text), 0o600))
}

const holderPath = "DMC_TEST_STORE"

// TestHolder is the other process of the test below: it holds the folder until it is killed.
func TestHolder(t *testing.T) {
	path := os.Getenv(holderPath)
	if path == "" {
		t.Skip("only for TestOneProcess")
	}
	open(t, path)
	os.Stdout.WriteString("open\n")
	os.Stdin.Read(make([]byte, 1)) // also ends when the test is gone
}

func TestOneProcess(t *testing.T) {
	path := t.TempDir()
	c := exec.Command(os.Args[0], "-test.run=^TestHolder$")
	c.Env = append(c.Environ(), holderPath+"="+path)
	if _, err := c.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	out, err := c.StdoutPipe()
	must(t, err)
	must(t, c.Start())
	defer c.Process.Kill()
	if line, _ := bufio.NewReader(out).ReadString('\n'); line != "open\n" {
		t.Fatalf("the other process says %q", line)
	}
	if _, err := Open(path); !errors.Is(err, ErrBusy) {
		t.Fatalf("a folder that is in use: %v", err)
	}
	must(t, c.Process.Kill())
	c.Wait()
	// Windows may take a moment to give a lock back.
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		d, err := Open(path)
		if err == nil {
			must(t, d.Close())
			return
		}
		if !errors.Is(err, ErrBusy) || time.Now().After(end) {
			t.Fatalf("the other process is gone: %v", err)
		}
	}
}

func TestOpenAndClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a", "b")
	d := open(t, path)
	if _, err := Open(path); !errors.Is(err, ErrBusy) {
		t.Errorf("open twice: %v", err)
	}
	must(t, d.Save(state("0.1.0", "1")))
	must(t, d.Close())
	must(t, d.Close())
	for name, err := range map[string]error{
		"Save": d.Save(state("0.1.0", "2")), "Keep": d.Keep("x"), "Add": d.Add(Events, noon, Event{}), "Prune": d.Prune(noon),
	} {
		if err == nil {
			t.Errorf("%s works after Close", name)
		}
	}
	wantState(t, open(t, path), "1")
}

func TestFree(t *testing.T) {
	d := open(t, t.TempDir())
	if n, err := d.Free(); err != nil || n <= 0 || n > 1<<60 {
		t.Errorf("%d bytes are free, %v", n, err)
	}
	d.path = filepath.Join(d.path, "gone")
	if _, err := d.Free(); err == nil {
		t.Error("a folder that is gone has free space")
	}
}
