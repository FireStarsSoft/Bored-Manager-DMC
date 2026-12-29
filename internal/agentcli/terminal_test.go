package agentcli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/setup"
)

// inTerminal makes this program one that the tests start in a terminal of their own.
const inTerminal = "DMC_TEST_IN_TERMINAL"

func TestMain(m *testing.M) {
	if dir := os.Getenv("DMC_TEST_COMMAND"); dir != "" { // what the way back starts
		time.Sleep(time.Second)
		os.WriteFile(filepath.Join(dir, "command"), nil, 0o600)
		os.Exit(0)
	}
	if dir := os.Getenv("DMC_TEST_GONE"); dir != "" {
		os.WriteFile(filepath.Join(dir, "said"), []byte(afterTheEnd(dir)), 0o600)
		os.Exit(0)
	}
	if os.Getenv(inTerminal) == "" {
		os.Exit(m.Run())
	}
	r, w, err := os.Pipe()
	if err != nil {
		panic(err)
	}
	fmt.Printf("terminals %v, a pipe for one of them %v %v\n", bothTerminals(os.Stdin, os.Stdout), bothTerminals(r, os.Stdout), bothTerminals(os.Stdin, w))
	o, err := (&program{Usual(), os.Stdin, os.Stdout, os.Stderr}).setup()
	if err != nil {
		panic(err)
	}
	ctx := context.Background()
	fmt.Printf("the first is %q\n", o.Ask(ctx, "Start with the computer? [y/N] "))
	fmt.Println("at work")
	for end := time.Now().Add(30 * time.Second); !unread() && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond) // the whole of it
	fmt.Printf("the second is %q\n", o.Ask(ctx, "Add the key? [y/N] "))
	os.Exit(0)
}

// terminal is one that nobody sees, with this program in it.
type terminal interface {
	send(keys string)
	output() string
}

func shows(t *testing.T, c terminal, want string) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); !strings.Contains(c.output(), want); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("there is no %q in %q", want, c.output())
		}
	}
}

// While the first yes was still at work, somebody typed another one, or pasted more than a terminal holds. It was none to a question that came
// later.
func TestTypedAheadIsNoAnswer(t *testing.T) {
	for name, ahead := range map[string]string{"one line": "y\r", "a long paste": strings.Repeat("y\r", 10000)} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range []string{"LocalAppData", "HOME", "USERPROFILE", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR"} {
				t.Setenv(name, dir)
			}
			c := begin(t)
			shows(t, c, "Start with the computer? [y/N]")
			c.send("y\r")
			shows(t, c, "at work")
			c.send(ahead)
			shows(t, c, "Add the key? [y/N]")
			c.send("n\r")
			shows(t, c, `the second is "`)
			for _, want := range []string{"terminals true, a pipe for one of them false false", `the first is "y"`, `the second is "n"`} {
				shows(t, c, want)
			}
		})
	}
}

// The same over a pipe, where the first answer is read together with what follows it.
func TestAheadInAPipeIsNoAnswer(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	p := &program{Setup: Usual(), in: r, out: io.Discard}
	in := bufio.NewReader(r)
	io.WriteString(w, "y\ny\n")
	if text, err := in.ReadString('\n'); err != nil || text != "y\n" || in.Buffered() == 0 {
		t.Fatalf("%q, %v", text, err)
	}
	io.WriteString(w, "y\n") // and this one is still in the pipe
	out := &screen{}
	p.out = out
	answer := make(chan string)
	go func() { answer <- p.ask(t.Context(), in, "Add the key? [y/N] ") }()
	for end := time.Now().Add(10 * time.Second); out.String() == ""; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("there is no question")
		}
	}
	io.WriteString(w, "no\n")
	if got := <-answer; got != "no" {
		t.Errorf("the answer is %q", got)
	}
}

// When it cannot be told what was typed before, nothing is a yes.
func TestWhatCannotBeThrownAwayIsNoAnswer(t *testing.T) {
	// The endless one has lines: a read of one line ends, also when it is not thrown away, and does not fill the memory.
	ins := map[string]io.Reader{"no file": strings.NewReader("y\ny\n"), "a pipe that never ends": yeses(t)}
	if !onLinux { // there it can be read to its end like a pipe
		path := filepath.Join(t.TempDir(), "answers")
		if err := os.WriteFile(path, []byte("y\ny\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		ins["a file"] = f
	}
	for name, in := range ins {
		out := &screen{}
		p := &program{Setup: Usual(), in: in, out: out}
		began := time.Now()
		if got := p.ask(t.Context(), bufio.NewReader(in), "Add the key? [y/N] "); got != "" || !strings.HasPrefix(out.String(), "Add the key? [y/N] \nNobody can tell ") {
			t.Errorf("%s: %q, %s", name, got, out)
		}
		if took := time.Since(began); took > quietMost+5*time.Second {
			t.Errorf("%s: it has taken %s", name, took)
		}
	}
	p := &program{Setup: Usual(), in: strings.NewReader("y\n"), out: io.Discard}
	p.Forget = nil
	if got := p.ask(t.Context(), bufio.NewReader(p.in), "?"); got != "" {
		t.Errorf("without a way to do it: %q", got)
	}
}

// Somebody has typed y, and the connection was cut before he pressed Enter.
func TestALineWithoutEnterIsNoAnswer(t *testing.T) {
	for typed, want := range map[string]string{"y": "", "yes": "", "y\n": "y", "": ""} {
		out := &screen{}
		p := &program{Setup: Usual(), in: strings.NewReader(typed), out: out}
		p.Forget = func(io.Reader) bool { return true }
		if got := p.ask(t.Context(), bufio.NewReader(p.in), "Add the key? [y/N] "); got != want {
			t.Errorf("%q is taken for %q", typed, got)
		}
	}
}

// yeses is a pipe in which somebody goes on saying yes.
func yeses(t *testing.T) *os.File {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			if _, err := io.WriteString(w, strings.Repeat("y\n", 2000)); err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() { r.Close(); <-done; w.Close() })
	return r
}

// A yes that comes over a pipe is no answer of a person, also when it goes on and on.
func TestYesOverAPipe(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"LocalAppData", "HOME", "USERPROFILE", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR"} {
		t.Setenv(name, dir)
	}
	files, _, err := places()
	if err != nil {
		t.Fatal(err)
	}
	if err := (&conf.OwnAgent{}).Save(files.Config); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(files.Status), 0o700); err != nil {
		t.Fatal(err)
	}
	text := fmt.Sprintf(`{"format":1,"at":%q,"state":"up","jobs":[{"id":"j142","project":"shop"}]}`, time.Now().Format(time.RFC3339Nano))
	if err := os.WriteFile(files.Status, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	s := Usual()
	s.System = setup.System{Refuse: func() string { return "" }, Show: nil, Get: nil,
		Run: func(context.Context, string, ...string) (string, error) { return "", noTask{} }}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	code := Main(s, []string{"uninstall"}, yeses(t), w, w)
	w.Close()
	out, _ := io.ReadAll(r)
	if code != setup.Unasked || !strings.Contains(string(out), "Jobs run here: j142 of shop. ") || !strings.Contains(string(out), "Nobody can be asked here, so nothing was changed.") {
		t.Errorf("code %d, %s", code, out)
	}
	if _, err := os.Stat(files.Config); err != nil {
		t.Errorf("agent.toml: %v", err)
	}
}

// noTask is how schtasks ends when there is no such task. Nobody asks it on another system.
type noTask struct{}

func (noTask) Error() string { return "the system cannot find the file specified" }
func (noTask) ExitCode() int { return 0x80070002 }
