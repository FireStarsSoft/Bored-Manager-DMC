package tray

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
)

// roles are what this program does when a test starts it as something else.
var roles = map[string]func(args []string) int{
	// caller runs a command as the menu does, and slow is one that takes a while.
	"caller": func(args []string) int {
		self, _ := os.Executable()
		command(self, "slow", args[0])
		return 0
	},
	"slow": func(args []string) int {
		note(args[0], "begins")
		time.Sleep(time.Second)
		note(args[0], "is done")
		return 0
	},
	// refuses says why on stdout, as dmc-agent update does, and torn says it on both.
	"refuses": func([]string) int {
		fmt.Print("It was tried here before.\r\nThe door has dmc-agent 0.5.0, and not 0.4.0. Nothing was changed.\r\n")
		return 2
	},
	"torn": func([]string) int {
		fmt.Println("something else")
		fmt.Fprintln(os.Stderr, "dmc-agent: there is no pause")
		return 1
	},
	// deaf is an icon that does not hear the end of its pipe.
	"deaf": func(args []string) int {
		note(args[0], "begins")
		time.Sleep(20 * time.Second)
		return 0
	},
}

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		if role := roles[os.Args[1]]; role != nil {
			os.Exit(role(os.Args[2:]))
		}
	}
	os.Exit(m.Run())
}

// A command of the menu goes on when the icon dies meanwhile.
func TestACommandOutlivesTheIcon(t *testing.T) {
	dir := t.TempDir()
	self, _ := os.Executable()
	c := exec.Command(self, "caller", dir)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	until(t, "begun", func() bool { return len(noted(dir, "begins")) == 1 })
	c.Process.Kill()
	c.Wait()
	if len(noted(dir, "is done")) != 0 {
		t.Fatal("it was too fast to see anything")
	}
	until(t, "done", func() bool { return len(noted(dir, "is done")) == 1 })
}

func TestCommand(t *testing.T) {
	self, _ := os.Executable()
	if err := agent([]string{self})("-test.run=^$", "-test.nothing"); err == nil || !strings.Contains(err.Error(), "test.nothing") {
		t.Errorf("a command that fails: %v", err)
	}
	if err := agent([]string{self})("-test.run=^$"); err != nil {
		t.Errorf("one that works: %v", err)
	}
	for role, want := range map[string]string{"refuses": "The door has dmc-agent 0.5.0, and not 0.4.0. Nothing was changed.", "torn": "there is no pause"} {
		if err := agent([]string{self})(role); err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %q", role, err, want)
		}
	}
	if err := agent(nil)("pause"); err == nil {
		t.Error("nobody knows where the program is")
	}
}

// note adds a line with the process that writes it.
func note(dir, line string) {
	f, err := os.OpenFile(filepath.Join(dir, "log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		fmt.Fprintf(f, "%d %s\n", os.Getpid(), line)
		f.Close()
	}
}

// noted are the processes that have written this line, in their order.
func noted(dir, line string) (pids []int) {
	b, _ := os.ReadFile(filepath.Join(dir, "log"))
	for l := range strings.Lines(string(b)) {
		pid, text, _ := strings.Cut(strings.TrimSpace(l), " ")
		if n, err := strconv.Atoi(pid); err == nil && text == line {
			pids = append(pids, n)
		}
	}
	return pids
}

func until(t *testing.T, what string, is func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !is(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("after 20 s: not %s", what)
		}
	}
}

// place is the folder of an agent, and writes its status.
func place(t *testing.T) (host.Files, func(state, more string)) {
	dir := t.TempDir()
	files := host.Files{Config: filepath.Join(dir, "agent.toml"), Status: filepath.Join(dir, "status.json")}
	return files, func(state, more string) {
		t.Helper()
		at := time.Now().UTC().Format(time.RFC3339Nano)
		body := `{"format":1,"at":"` + at + `","version":"dev","machine":"win-2","state":"` + state + `","since":"` + at + `","ping_us":2000,"jobs":[]` + more + `}`
		half := files.Status + ".half"
		if err := os.WriteFile(half, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		until(t, "written", func() bool { return os.Rename(half, files.Status) == nil }) // Windows refuses it while somebody reads the file
	}
}

func still() hands {
	on := true
	return hands{
		agent:     func(words ...string) error { return nil },
		signIn:    func() *bool { v := on; return &v },
		setSignIn: func(v bool) error { on = v; return nil },
		offers:    func(s *Seen) { s.Log, s.Overview = true, true },
		open:      func(Action) error { return nil },
	}
}
