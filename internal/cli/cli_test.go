package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

func main(args ...string) (stdout, stderr string, code int) {
	var out, errs bytes.Buffer
	code = Main(args, strings.NewReader(""), &out, &errs)
	return out.String(), errs.String(), code
}

func TestTheCommandLine(t *testing.T) {
	t.Setenv("DMC_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
	for _, c := range []struct {
		args      string
		code      int
		out, errs string // parts; empty: nothing at all
	}{
		{"", 2, "", "Usage: dmc <command>"},
		{"help", 0, "dmc run --project shop", ""},
		{"--help", 0, "controller, door, agent, gateway", ""},
		{"queu", 2, "", "there is no command \"queu\"; did you mean queue?"},
		{"nonsense", 2, "", "dmc help lists them"},
		{"queue --help", 0, "  --project name         also say", ""},
		{"queue --jsn", 2, "", "queue: there is no flag --jsn; did you mean --json?"},
		{"queue --zzzzzzzz", 2, "", "there is no flag --zzzzzzzz; dmc queue --help lists them"},
		{"queue --project", 2, "", "flag needs an argument: --project"},
		{"help quue", 2, "", "did you mean queue?"},
		{"help queue", 0, "Usage: dmc queue [flags]\n", ""},
		{"help agent", 0, "dmc agent update <machine>", ""},
		{"help agent update", 0, "  --from ", ""},
		{"help agent nonsense", 2, "", "there is no dmc agent nonsense"},
		{"help run", 0, "Any other command is only counted", ""},
		{"help help", 0, "dmc help <command> says", ""},
		{"help version", 0, "Usage: dmc version\n", ""},
		{"version", 0, "dmc dev, protocol ", ""},
		{"--version", 0, "dmc dev, protocol ", ""},
		{"queue --watch 0", 2, "", "whole seconds, from 1"},
		{"queue --watch 99ms", 2, "", "such as 500ms, from 100ms on"},
		{"queue --watch 1.5", 2, "", "whole seconds, from 1"},
		{"queue --watch 25h", 2, "", "whole seconds, from 1"},
		{"queue --watch -5s", 2, "", "whole seconds, from 1"},
		{"job", 2, "", "job: <id> is missing: dmc job <id>"},
		{"job j1 j2", 2, "", "\"j2\" is one word too many"},
		{"job j1 --load", 2, "", "--load needs --json"},
		{"history --load", 2, "", "--load needs --json"},
		{"history --from yesterday", 2, "", "write a time as 2026-12-20T08"},
		{"mine", 2, "", "say whose jobs: --project <name>"},
		{"allow lab-1 --until 2027-01-31", 2, "", "say who: --project"},
		{"allow lab-1 --project shop", 2, "", "--until 2027-01-31"},
		{"allow lab-1 --project shop --until 31/01/2027", 2, "", "--until 2027-01-31"},
		{"pause win-1 --for 2", 2, "", "for --for: write a time as 30s, 9m or 2h"},
		{"pause win-1 --for=-2h", 2, "", "at least 1s"},
		{"screen", 2, "", "the screen needs a terminal; dmc queue and dmc machines write what is there now as text"},
		{"screen --refresh 100", 2, "", "the screen needs a terminal"},
		{"screen --refresh 99", 2, "", "for --refresh: write whole milliseconds, from 100 to 3600000"},
		{"screen --refresh 1s", 2, "", "write whole milliseconds"},
		{"screen --refresh 9000000000000000000", 2, "", "write whole milliseconds"},
		{"screen --help", 0, "  --refresh milliseconds", ""},
		{"pause --help", 0, "<machine> is its ID or its name", ""},
		{"agent --bot", 2, "", "there is no flag --bot"},
		{"queue j1", 2, "", "\"j1\" is one word too many"},
		{"queue", 2, "", "dmc: open "},
		{"connect", 2, "", "connect: <machine> is missing: dmc connect <machine>"},
		{"connect win-2 22", 2, "", "\"22\" is one word too many"},
		{"connect --help", 0, "ProxyCommand dmc connect %h", ""},
		{"connect win-2", 2, "", "none.toml"},
		{"connect win-2 --socket none/control.sock", 69, "", "no door runs here, start dmc door"},
		{"door --help", 0, "  --dir folder", ""},
		{"door --config none.toml", 2, "", "listen = \"192.0.2.10:7443\""},
		{"gateway --socket s --role agent", 69, "", "the role agent needs --machine"},
		{"gateway --socket s --machine linux-1", 2, "", "--machine needs --role"}, // not the owner
		{"gateway --socket s --role root", 69, "", "there is no role \"root\""},
		{"gateway --socket s --role=", 69, "", "there is no role \"\""}, // not the owner
	} {
		out, errs, code := main(strings.Fields(c.args)...)
		if code != c.code || !strings.Contains(out, c.out) || !strings.Contains(errs, c.errs) || c.out == "" && out != "" || c.errs == "" && errs != "" {
			t.Errorf("dmc %s: code %d, stdout %q, stderr %q", c.args, code, out, errs)
		}
	}
}

func TestAControllerThatCannotStart(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "cluster.toml")
	if err := os.WriteFile(config, []byte("[node.linux-1]\nkind = \"linux\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"controller", "--config", config, "--dir", filepath.Join(dir, "state"), "--socket", filepath.Join(dir, "s")}
	if out, errs, code := main(args...); code != 2 || out != "" || !strings.Contains(errs, "node.linux-1.reserve.cpu: missing") {
		t.Errorf("a wrong configuration: code %d, %q, %q", code, out, errs)
	}

	// The same for a file of the folder beside it.
	if err := os.WriteFile(config, []byte("[node.linux-1]\nkind = \"linux\"\nreserve = { cpu = 1, ram = 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	more := filepath.Join(dir, "machines.d", "linux-2.toml")
	if err := os.Mkdir(filepath.Dir(more), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(more, []byte("[node.linux-2]\nkind = \"linux\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, errs, code := main(args...); code != 2 || out != "" || errs != "dmc: "+more+": node.linux-2.reserve.cpu: missing: the threads that are never given to jobs\n" {
		t.Errorf("a wrong file in the folder: code %d, %q, %q", code, out, errs)
	}
}

func TestThePlaces(t *testing.T) {
	for file, folder := range map[string]string{"machines.toml": "dmc", "door.toml": "dmc-door"} {
		config, dir, socket := "", "", ""
		if err := places(file, folder, &config, &dir, &socket); err != nil {
			t.Skip(err) // no home here
		}
		for got, end := range map[string]string{config: "dmc/" + file, dir: ".local/share/" + folder, socket: "dmc/control.sock"} {
			if !filepath.IsAbs(got) || !strings.HasSuffix(filepath.ToSlash(got), end) {
				t.Errorf("%s does not end with %s", got, end)
			}
		}
	}
	config, dir, socket := "a", "b", "c"
	if err := places("x", "y", &config, &dir, &socket); err != nil || config+dir+socket != "abc" {
		t.Errorf("those that were given: %s %s %s, %v", config, dir, socket, err)
	}
}

func TestWhyThereIsNoAnswer(t *testing.T) {
	for _, c := range []struct {
		err   error
		state link.State
		code  int
		say   string
	}{
		{link.ErrAway, link.State{Err: errors.New("no route\x1b[31m to it"), Exit: 255}, 255, "dmc: the controller does not answer: no route to it\n"},
		{link.ErrAway, link.State{Err: errors.New("not found"), Exit: 127}, 127, "dmc: the controller does not answer: not found\n"},
		{link.ErrAway, link.State{Err: errors.New("not here"), Exit: 1}, 69, "dmc: the controller does not answer: not here\n"},
		{link.ErrCut, link.State{}, 69, "dmc: the connection was cut before the answer\n"},
		{fmt.Errorf("%w: too old", link.ErrBye), link.State{Err: fmt.Errorf("%w: too old", link.ErrBye)}, 69, "dmc: the controller does not want this program: too old\n"},
	} {
		var errs bytes.Buffer
		if code := (streams{errs: &errs}).fail(away(c.err, c.state)); code != c.code || errs.String() != c.say {
			t.Errorf("%v: code %d, %q", c.err, code, errs.String())
		}
	}
}

func TestTheOverview(t *testing.T) {
	file, err := os.ReadFile("../view/testdata/job.json")
	if err != nil {
		t.Fatal(err)
	}
	var a view.Answer
	if err := json.Unmarshal(file, &a); err != nil {
		t.Fatal(err)
	}
	a.Controller.Trouble = "less than 200 MB are free"
	a.Machines[3].Total, a.Machines[3].Open = view.Level{}, false
	a.Machines[3].Closed = &view.Block{Why: "no contact with lab-1\x1b]0;title\x07"}
	a.Runners[0].Use, a.Runners[1].Use = &view.Use{OK: true}, &view.Use{Why: "it cannot be reached from laptop"}
	a.Runners[2].Use = &view.Use{How: "--runner linux-1", Why: "shop asks for it with --runner linux-1"}
	got := overview(&a, 0)
	for _, want := range []string{
		"The controller has a problem: less than 200 MB are free\n\nMachine ",
		"\nwin-1      CPU (Threads)  6.8   24.0   2.0       5.2         10.0  open\n",
		"\n           Commit (GiB)   6.0   112.0  10.0      82.0        14.0\n",
		"\nlab-1      CPU (Threads)  -     -      -         -           -     closed: no contact with lab-1\n",
		"\nwin-1    win-1      yes\n",
		"no: it cannot be reached from laptop\n",
		"  yes, with --runner linux-1\n",
		"\nRunning: 3 jobs\n",
		"\nj140  win-build  chat     win-1      8 held         12 held    31 min\n",
		"  9.3 of 16      7.1 of 12  14 min\n",
		"\nj143  ! preflight  game     8              24         9 min    On linux-1 after j142 ends\n",
		"! is important\n",
		"kept until 09:22 tomorrow\n", // in the zone of the configuration
		"  shop-stack\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is missing", want)
		}
	}
	if t.Failed() {
		t.Log("\n" + got)
	}

	if got := overview(&view.Answer{}, 0); !strings.Contains(got, "Running: 0 jobs\n\nWaiting: 0 jobs\n") || strings.Contains(got, "seat") {
		t.Errorf("without anything:\n%s", got)
	}
}

func TestTable(t *testing.T) {
	rows := table{{"ID", "Job", "Why"}, {"j1", "\u4e2d\u6587", "a\nb"}, {"j142", "x", ""}}
	if got, want := rows.fit(0), "ID    Job   Why\nj1    \u4e2d\u6587  a b\nj142  x\n"; got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}

	rows = table{{"ID", "Job", "Why"}, {"j1", "a-very-long-name-of-a-job", "one two three four five six seven"}}
	if got, want := rows.fit(55), "ID  Job                        Why\nj1  a-very-long-name-of-a-job  one two three four five\n                               six seven\n"; got != want {
		t.Errorf("the last column goes on below: got\n%s\nwant\n%s", got, want)
	}
	for width := 30; width < 80; width++ {
		for line := range strings.Lines(rows.fit(width)) {
			if n := view.Cells(strings.TrimSuffix(line, "\n")); n > width {
				t.Fatalf("%d cells in a width of %d: %q", n, width, line)
			}
		}
	}
	if got := rows.fit(40); !strings.Contains(got, "a-very-lon") || strings.Contains(got, "name-of-a-job") {
		t.Errorf("the widest other column is cut:\n%s", got)
	}
	if got := wrap("abcdefgh ij", 5); strings.Join(got, "|") != "abcde|fgh|ij" && strings.Join(got, "|") != "abcde|fgh ij" {
		t.Errorf("a word longer than the line: %q", got)
	}
}

func TestEveryCommandHasHelp(t *testing.T) {
	for _, c := range commands {
		out, _, code := main(c.name, "--help")
		if code != 0 || !strings.HasPrefix(out, "Usage: dmc "+c.name) {
			t.Errorf("%s: code %d, %q", c.name, code, out)
		}
		if !strings.Contains(teach, " "+c.name) {
			t.Errorf("dmc --help does not name %s", c.name)
		}
		for line := range strings.Lines(out + teach + brief) {
			if view.Cells(strings.TrimSuffix(line, "\n")) > 80 {
				t.Errorf("%s: too wide: %q", c.name, line)
			}
		}
	}
	for _, c := range agentCommands {
		if c.name != "agent there" && !strings.Contains(teach, c.name) { // that one is not typed
			t.Errorf("dmc --help does not name %s", c.name)
		}
	}
	if words := strings.Join(strings.Fields(moreTest), " "); !strings.Contains(words, "How fast the line to the controller was") || !strings.Contains(words, "never makes a test fail") {
		t.Error("dmc test --help does not say what the speed in its result means")
	}
	for _, name := range []string{"dmc machines", "dmc job", "dmc screen", "dmc test"} {
		if !strings.Contains(moreSpeed, name) {
			t.Errorf("dmc speedtest --help does not say that %s shows the result", name)
		}
	}
	for name, text := range map[string]string{"dmc --help": teach, "the text of dmc run --help": moreRun, "that of dmc test": moreTest, "that of dmc speedtest": moreSpeed} {
		if n := strings.Count(text, "\n"); n > 30 {
			t.Errorf("%s has %d lines, more than one screen", name, n)
		}
	}
	f := newFlags("x")
	f.Bool("y", false, "")
	if f.ErrorHandling() != flag.ContinueOnError {
		t.Error("a wrong flag would end the program")
	}
}
