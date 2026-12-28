package agentcli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/host"
	"github.com/FireStarsSoft/DevMachinesController/internal/pin"
	"github.com/FireStarsSoft/DevMachinesController/internal/tray"
)

// This program is also dmc-agent with an icon that nobody sees: "stand" stands before the word for what it does.
func init() {
	if len(os.Args) < 3 || os.Args[1] != "stand" {
		return
	}
	dir := os.Getenv("LOCALAPPDATA")
	os.WriteFile(filepath.Join(dir, os.Args[2]), []byte(fmt.Sprint(os.Getpid())), 0o600)
	if os.Args[2] == "tray" {
		if len(os.Args) != 4 || os.Args[3] != "--pipe" {
			os.Exit(7)
		}
		over := make(chan bool)
		go func() { io.Copy(io.Discard, os.Stdin); close(over) }()
		for {
			select {
			case <-over:
				os.WriteFile(filepath.Join(dir, "over"), nil, 0o600)
				os.Exit(0)
			case <-time.After(20 * time.Millisecond):
				if _, err := os.Stat(filepath.Join(dir, "say quit")); err == nil {
					os.Exit(tray.QuitCode)
				}
			}
		}
	}
	s := Usual()
	s.Self, s.Icon = append(s.Self, "stand"), true
	s.Place = func() (func(), error) {
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(dir, "tray")); err == nil {
				break
			}
		}
		return nil, errors.New("another agent runs here") // when its icon is there
	}
	os.Exit(Main(s, os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
}

// stand starts it as the task does. There is no agent.toml, so nothing is sent, and it does not ask for the place of the agent.
func stand(t *testing.T) (dir string, c *exec.Cmd) {
	t.Helper()
	dir = t.TempDir()
	return dir, standIn(t, dir)
}

func standIn(t *testing.T, dir string) *exec.Cmd {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command(self, "stand", "run")
	c.Env = append(os.Environ(), "LOCALAPPDATA="+dir)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c.Process.Kill()
		c.Wait()
		for _, name := range []string{"work", "tray"} { // they end by themselves then, and still write into the folder
			if pid, err := os.ReadFile(filepath.Join(dir, name)); err == nil {
				gone(string(pid))
			}
		}
	})
	return c
}

func appears(t *testing.T, path string) string {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if b, err := os.ReadFile(path); err == nil {
			return string(b)
		}
	}
	t.Fatalf("no %s", path)
	return ""
}

func gone(pid string) bool {
	n, _ := strconv.Atoi(pid)
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(n))
	if err != nil {
		return true
	}
	defer windows.CloseHandle(h)
	r, _ := windows.WaitForSingleObject(h, 20000)
	return r == windows.WAIT_OBJECT_0
}

// Quit in the menu ends the icon, the agent and its guard, and nothing starts any of them again.
func TestQuitEndsTheAgent(t *testing.T) {
	dir, c := stand(t)
	icon := appears(t, filepath.Join(dir, "tray"))
	appears(t, filepath.Join(dir, "dmc-agent", "status.json"))
	if err := os.WriteFile(filepath.Join(dir, "say quit"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	defer time.AfterFunc(20*time.Second, func() { c.Process.Kill() }).Stop()
	if err := c.Wait(); err != nil {
		t.Fatalf("the guard ends with %v", err)
	}
	if work := appears(t, filepath.Join(dir, "work")); !gone(icon) || !gone(work) {
		t.Error("something is left")
	}
	if _, err := os.Stat(filepath.Join(dir, "dmc-agent", "status.json")); err == nil {
		t.Error("the status is left")
	}
	log := appears(t, filepath.Join(dir, "dmc-agent", "agent.log"))
	if !strings.Contains(log, " works as process ") || !strings.HasSuffix(log, " the user has said Quit\n") {
		t.Errorf("the log is\n%s", log)
	}
}

// Another agent has the place, and the icon of this one is there already: all of it ends, and the guard does not start it again.
func TestNoPlaceEndsTheIconToo(t *testing.T) {
	dir := t.TempDir()
	k, err := pin.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	o := conf.OwnAgent{Machine: "win-2", Address: "127.0.0.1:1", Door: []pin.Fingerprint{k.Fingerprint()}}
	if err := o.Save(filepath.Join(dir, "dmc-agent", "agent.toml")); err != nil {
		t.Fatal(err)
	}
	c := standIn(t, dir)
	defer time.AfterFunc(20*time.Second, func() { c.Process.Kill() }).Stop()
	if err := c.Wait(); err != nil {
		t.Fatalf("the guard ends with %v", err)
	}
	if !gone(appears(t, filepath.Join(dir, "tray"))) || !gone(appears(t, filepath.Join(dir, "work"))) {
		t.Error("something is left")
	}
	appears(t, filepath.Join(dir, "over")) // it went by itself
	if log := appears(t, filepath.Join(dir, "dmc-agent", "agent.log")); !strings.HasSuffix(log, " no agent can work here: another agent runs here\n") {
		t.Errorf("the log is\n%s", log)
	}
}

// The guard is killed: the agent goes with it, and the pipe of the icon breaks.
func TestTheIconGoesWithTheGuard(t *testing.T) {
	dir, c := stand(t)
	icon := appears(t, filepath.Join(dir, "tray"))
	c.Process.Kill()
	appears(t, filepath.Join(dir, "over"))
	if !gone(icon) || !gone(appears(t, filepath.Join(dir, "work"))) {
		t.Error("something is left")
	}
}

func TestLongLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.log")
	for size, want := range map[int]bool{mostLog: true, mostLog + 1: false} {
		if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		shorten(path)
		if _, err := os.Stat(path); (err == nil) != want {
			t.Errorf("with %d bytes it stays: %v", size, err == nil)
		}
	}
	if i, err := os.Stat(path + ".old"); err != nil || i.Size() != mostLog+1 {
		t.Error("the one before", err)
	}
}

// An agent that crashes again and again writes a lot, and its guard is the same all the time. The guard puts the log aside too.
func TestLongLogOfAGuard(t *testing.T) {
	dir, _ := stand(t)
	first := appears(t, filepath.Join(dir, "work"))
	path := filepath.Join(dir, "dmc-agent", "agent.log")
	appears(t, filepath.Join(dir, "dmc-agent", "status.json"))
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.Write(make([]byte, mostLog))
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(first)
	p, err := os.FindProcess(pid) // this agent, which has just written the file
	if err != nil {
		t.Fatal(err)
	}
	p.Kill()
	appears(t, path+".old")
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		b, _ := os.ReadFile(path)
		if strings.Contains(string(b), " works as process ") {
			if len(b) > mostLog {
				t.Errorf("the new log has %d bytes", len(b))
			}
			break
		}
		if time.Now().After(end) {
			t.Fatalf("the new log is %q", b)
		}
	}
}

// Only the program of a release shows something. This one, and one that a test has built, do not.
func TestNoIconInATest(t *testing.T) {
	if Usual().Icon {
		t.Error("the usual setup has an icon")
	}
	if !host.Usual() {
		t.Error("this program does not have the name of the agent, so the next lines say nothing")
	}
	for _, args := range [][]string{{"tray"}, {"tray", "--pipe"}} {
		var errs strings.Builder
		if code := Main(Usual(), args, strings.NewReader(""), io.Discard, &errs); code != codeWrong || !strings.Contains(errs.String(), "shows no icon") {
			t.Errorf("%q: %d, %s", args, code, errs.String())
		}
	}
}
