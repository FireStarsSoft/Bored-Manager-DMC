package run

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestMain is also the command of the user: with DMC_TEST_CHILD the test binary does what the variable says and writes what it saw to
// DMC_TEST_OUT.
func TestMain(m *testing.M) {
	if what := os.Getenv("DMC_TEST_CHILD"); what != "" {
		os.Exit(helper(what))
	}
	os.Exit(m.Run())
}

type saw struct {
	Args  []string
	Env   map[string]string
	Stdin string
}

func helper(what string) int {
	switch what {
	case "tell":
		s := saw{Args: os.Args[1:], Env: map[string]string{}}
		for _, n := range []string{"DMC_JOB", "DMC_CPUS", "DMC_TEST_KEPT", "WSLENV"} {
			s.Env[n] = os.Getenv(n)
		}
		if len(os.Args) > 1 && os.Args[1] == "stdin" {
			b, _ := io.ReadAll(os.Stdin)
			s.Stdin = string(b)
		}
		b, _ := json.Marshal(s)
		if os.WriteFile(os.Getenv("DMC_TEST_OUT"), b, 0o600) != nil {
			return 99
		}
		return 7
	case "big":
		os.Exit(0x1234567)
	case "count":
		return countSignals()
	case "dmc":
		return innerDmc()
	}
	return 98
}

// countSignals ends with 40 and the number of signals that came within a moment after the first one.
func countSignals() int {
	c := make(chan os.Signal, 8)
	signal.Notify(c)
	os.WriteFile(os.Getenv("DMC_TEST_OUT"), []byte("ready"), 0o600)
	n := 0
	limit := time.After(20 * time.Second)
	for {
		select {
		case s := <-c:
			if s.String() == "urgent I/O condition" { // the Go runtime sends it to itself
				continue
			}
			if n++; n == 1 {
				limit = time.After(500 * time.Millisecond)
			}
		case <-limit:
			return 40 + n
		}
	}
}

// ready waits until the helper is there.
func ready(t *testing.T, file string) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if b, _ := os.ReadFile(file); string(b) == "ready" {
			return
		}
	}
	t.Error("the helper did not start")
}

// runReal runs a real command to its end, with a controller that agrees to everything.
func runReal(t *testing.T, args []string, during func(*fake)) (int, string) {
	t.Helper()
	c, err := NewChild(args)
	if err != nil {
		t.Fatalf("%q: %v", args, err)
	}
	d := &desk{turn: 1, granted: true}
	f := newFake(d.on)
	var out, errs strings.Builder
	if during != nil {
		go during(f)
	}
	code := Run(t.Context(), Options{Link: f, Ticket: "j143", Child: c, Most: -1, Stop: f.stop, Out: &out, Err: &errs})
	if errs.Len() > 0 {
		t.Logf("stderr: %s", errs.String())
	}
	return code, strings.TrimSpace(out.String())
}

func tell(t *testing.T) (read func() saw) {
	file := filepath.Join(t.TempDir(), "saw.json")
	t.Setenv("DMC_TEST_CHILD", "tell")
	t.Setenv("DMC_TEST_OUT", file)
	return func() (s saw) {
		b, err := os.ReadFile(file)
		if err == nil {
			err = json.Unmarshal(b, &s)
		}
		if err != nil {
			t.Error(err)
		}
		os.Remove(file)
		return s
	}
}

func TestRealCommand(t *testing.T) {
	read := tell(t)
	t.Setenv("DMC_TEST_KEPT", "yes")
	t.Setenv("DMC_CPUS", "1") // of an outer run
	t.Setenv("WSLENV", "GOPATH/p")
	t.Setenv("WSL_DISTRO_NAME", "Ubuntu")
	args := []string{"a b", "", `c"d`, `e\`, "*", "it's", "~", "@x", "%PATH%", "$HOME", "ü"}
	code, last := runReal(t, append([]string{os.Args[0]}, args...), nil)
	if code != 7 || last != "DMC_RESULT id=j143 started=yes state=released exit=7 code=0"+tail {
		t.Errorf("exit code %d, %s", code, last)
	}
	s := read()
	if !slices.Equal(s.Args, args) {
		t.Errorf("arguments %q", s.Args)
	}
	if s.Env["DMC_JOB"] != "j143" || s.Env["DMC_CPUS"] != "8" || s.Env["DMC_TEST_KEPT"] != "yes" {
		t.Errorf("environment %v", s.Env)
	}
	if want := "GOPATH/p:DMC_JOB:DMC_RUNNER:DMC_MACHINE:DMC_CPUS:DMC_MEM:DMC_PREFIX:DMC_LABEL"; s.Env["WSLENV"] != want {
		t.Errorf("WSLENV=%s", s.Env["WSLENV"])
	}
}

func TestStdinGoesThrough(t *testing.T) {
	read := tell(t)
	in, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	old := os.Stdin
	os.Stdin = in
	defer func() { os.Stdin = old }()
	io.WriteString(w, "hello")
	w.Close()
	runReal(t, []string{os.Args[0], "stdin"}, nil)
	if s := read(); s.Stdin != "hello" {
		t.Errorf("stdin %q", s.Stdin)
	}
}

func unable(t *testing.T, args []string, code int, part string) {
	t.Helper()
	_, err := NewChild(args)
	var u *Unable
	if !errors.As(err, &u) || u.Code != code || !strings.Contains(u.Error(), part) {
		t.Errorf("%q: %v; want %d with %q", args, err, code, part)
	}
}

func TestNotThere(t *testing.T) {
	dir := t.TempDir()
	unable(t, []string{"dmc-test-no-such-command"}, 127, "no such command")
	unable(t, []string{filepath.Join(dir, "x")}, 127, "no such command")
	unable(t, []string{filepath.Join(dir, "no", "x")}, 127, "no such command")
	unable(t, []string{dir}, 126, "folder")
	for _, args := range [][]string{nil, {""}} {
		var u *Unable
		if _, err := NewChild(args); err == nil || errors.As(err, &u) {
			t.Errorf("%q: %v", args, err)
		}
	}
}

// The file goes away while the command waits for its seat.
func TestGoneWhileWaiting(t *testing.T) {
	path := copyOfTest(t, "gone")
	c, err := NewChild([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	var u *Unable
	if err := c.Start(nil); !errors.As(err, &u) || u.Code != 127 {
		t.Errorf("%v", err)
	}
}

// copyOfTest puts a program into a folder of its own.
func copyOfTest(t *testing.T, name string) string {
	b, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), name+filepath.Ext(os.Args[0]))
	if filepath.Ext(path) != ".exe" {
		path = strings.TrimSuffix(path, filepath.Ext(path))
	}
	if err := os.WriteFile(path, b, 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func write(t *testing.T, path, text string, mode os.FileMode) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
	return path
}
