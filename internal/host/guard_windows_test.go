package host

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// guardAgain is the wait of the guards here.
const guardAgain = 400 * time.Millisecond

// This program is also a guard, what it guards, and what that has opened.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 {
		switch dir := os.Args[2]; os.Args[1] {
		case "guard":
			err := Guard(func() *exec.Cmd { return exec.Command(os.Args[0], "guarded", dir) }, guardAgain, func(text string) { note(dir, "said", text) })
			if err != nil {
				note(dir, "said", err.Error())
				os.Exit(1)
			}
			os.Exit(0)
		case "guarded":
			c := exec.Command(os.Args[0], "opened", dir)
			if err := c.Start(); err != nil {
				note(dir, "said", err.Error())
			}
			note(dir, "opened", strconv.Itoa(c.Process.Pid))
			note(dir, "guarded", strconv.Itoa(os.Getpid()))
			for {
				if b, err := os.ReadFile(filepath.Join(dir, "end")); err == nil && len(b) > 0 {
					code, _ := strconv.Atoi(string(b))
					os.Remove(filepath.Join(dir, "end"))
					os.Exit(code)
				}
				time.Sleep(20 * time.Millisecond)
			}
		case "opened":
			time.Sleep(time.Minute)
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

func note(dir, name, text string) {
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintln(f, text)
}

func notes(dir, name string) []string {
	b, _ := os.ReadFile(filepath.Join(dir, name))
	return strings.Fields(string(b))
}

// lives tells whether a process has not ended. The handle is kept, so its number cannot become that of another one.
func lives(t *testing.T, pid string) func() bool {
	t.Helper()
	n, err := strconv.Atoi(pid)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(n))
	if err != nil {
		return func() bool { return false }
	}
	t.Cleanup(func() {
		windows.TerminateProcess(h, 1) // all of them are of this test
		windows.CloseHandle(h)
	})
	return func() bool {
		e, _ := windows.WaitForSingleObject(h, 0)
		return e == uint32(windows.WAIT_TIMEOUT)
	}
}

func wait(t *testing.T, what string, is func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !is(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not after 20 s: %s", what)
		}
	}
}

func TestGuard(t *testing.T) {
	dir := t.TempDir()
	guard := exec.Command(os.Args[0], "guard", dir)
	if err := guard.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { guard.Wait(); close(ended) }()
	t.Cleanup(func() { guard.Process.Kill(); <-ended })
	begun := func(n int) func() bool { return func() bool { return len(notes(dir, "guarded")) == n } }

	wait(t, "the first one", begun(1))
	first, opened := lives(t, notes(dir, "guarded")[0]), lives(t, notes(dir, "opened")[0])
	if !first() || !opened() {
		t.Fatal("they do not live")
	}
	at := time.Now()
	os.WriteFile(filepath.Join(dir, "end"), []byte("3"), 0o600)
	wait(t, "the second one", begun(2))
	if took := time.Since(at); took < guardAgain {
		t.Errorf("it was started again after %s", took)
	}
	if first() || !opened() {
		t.Error("the first one lives, or what it had opened does not")
	}
	second, more := lives(t, notes(dir, "guarded")[1]), lives(t, notes(dir, "opened")[1])

	// However the guard ends: nobody would start the agent again, so it may not stay. Nor may it take along what somebody uses.
	guard.Process.Kill()
	<-ended
	wait(t, "the second one ends with its guard", func() bool { return !second() })
	time.Sleep(200 * time.Millisecond)
	if !opened() || !more() {
		t.Error("what the agent had opened has ended with the guard")
	}
}

func TestTheGuardEndsWithAProgramThatIsDone(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "end"), []byte("0"), 0o600)
	out, err := exec.Command(os.Args[0], "guard", dir).CombinedOutput()
	lives(t, notes(dir, "opened")[0])
	if err != nil || len(notes(dir, "guarded")) != 1 || len(notes(dir, "said")) != 0 {
		t.Errorf("%v, %s, %v, %v", err, out, notes(dir, "guarded"), notes(dir, "said"))
	}
}
