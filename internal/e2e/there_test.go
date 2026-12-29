package e2e

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// standThere is ssh to a computer that is a folder, $DMC_TEST_THERE. It becomes dmc-agent job itself, so its death is that of both.
func standThere(args []string) int {
	base := os.Getenv("DMC_TEST_THERE")
	if code, yes := standShell(base, args); yes {
		return code
	}
	if code, yes := standGauge(base, args); yes {
		return code
	}
	if n := len(args); base == "" || n < 2 || args[n-2] != "linux-1" || args[n-1] != "~/.local/bin/dmc-agent job" && args[n-1] != `"%LocalAppData%\dmc-agent\dmc-agent.exe" job` {
		fmt.Fprintf(os.Stderr, "ssh was called with %q\n", args)
		return 254
	}
	if _, err := os.Stat(filepath.Join(base, shut)); err == nil {
		fmt.Fprintln(os.Stderr, "Host key verification failed.")
		return 255
	}
	if err := os.WriteFile(filepath.Join(base, "ssh-"+tag(os.Getpid())), nil, 0o600); err != nil {
		return 254
	}
	home := filepath.Join(base, "home")
	for name, value := range map[string]string{"HOME": home, "USERPROFILE": home, "LocalAppData": base, "XDG_CONFIG_HOME": filepath.Join(base, "config")} {
		os.Setenv(name, value)
	}
	if err := leashed(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 254
	}
	if old := os.Getenv(oldAgent); old != "" {
		cmd := exec.Command(old, "job")
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		cmd.Run()
		return cmd.ProcessState.ExitCode()
	}
	return standAgent([]string{"job"})
}

// standSteps is a script that was started here and does some things there: dmc, this program, the folder, the project, and their labels. Its own
// exit code is that of the last one. A label can have a drive behind it: two=d.
func standSteps(args []string) int {
	code := 0
	for _, label := range args[4:] {
		label, drive, _ := strings.Cut(label, "=")
		line := []string{"run", "--project", args[3], "--name", label, "--desc", "A step", "--cpus", "1", "--mem", "1g", "--there"}
		if drive != "" {
			line = append(line, "--drive", drive)
		}
		cmd := exec.Command(args[0], append(line, "--", args[1], "stand-work", args[2], label)...)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		cmd.Run()
		code = cmd.ProcessState.ExitCode()
	}
	return code
}

// place is a computer with dmc-agent, and a project of its own: every controller of a test begins with j1, and the job objects and units of
// all of them are on the same real computer.
type place struct {
	*computer
	project string
	agent   *process // nil on Linux, where nothing needs it
}

// there makes linux-1 one.
func (d *desk) there() *place {
	d.Helper()
	free := int64(100 << 30)
	return d.thereWith(view.Drive{Name: "home", Size: 200 << 30, Free: &free})
}

// sshThere puts the program of this test in the place of ssh, and goes when nothing can hold a command here.
func (d *desk) sshThere() {
	d.Helper()
	if runtime.GOOS == "windows" && os.Getenv("DMC_TEST_PROGRAM") != "" {
		d.Skip("that dmc has the ssh of Windows in it")
	}
	if runtime.GOOS != "windows" {
		if out, err := exec.Command("systemctl", "--user", "show", "--property=Version").CombinedOutput(); err != nil {
			d.Skipf("systemd does not run for this user: %v: %s", err, out)
		}
		if err := os.MkdirAll(filepath.Join(d.dir, "bin"), 0o700); err != nil {
			d.Fatal(err)
		}
		if err := os.Symlink(d.self(), filepath.Join(d.dir, "bin", "ssh")); err != nil {
			d.Fatal(err)
		}
	}
}

// thereWith has the drives of which the controller hears. What is really there says agent.toml.
func (d *desk) thereWith(drives ...view.Drive) *place {
	d.Helper()
	return d.thereSaying(func() wire.Report {
		r := linux()
		r.Readings[0].Drives = drives
		return r
	})
}

// thereSaying is thereWith for a whole report.
func (d *desk) thereSaying(report func() wire.Report) *place {
	d.Helper()
	d.sshThere()
	d.controller()
	d.fleetWith(report)
	d.until("linux-1 lists a drive", func() string {
		for _, m := range d.queue().Machines {
			if m.Name == "linux-1" && len(m.Drives) > 0 {
				return ""
			}
		}
		return "not yet"
	})
	c := &place{d.computer("there"), "test-" + strings.ToLower(rand.Text()[:8]), nil}
	if old := os.Getenv(oldAgent); old != "" {
		c.program = []string{old}
	}
	if runtime.GOOS == "windows" { // the holder becomes a child of it
		c.agent = c.begin("run")
		c.until("the agent there runs", func() string {
			if c.status().PID == 0 {
				return "no status"
			}
			return ""
		})
	}
	return c
}

// goes is a dmc run --there. more stands behind the flags.
func (c *place) goes(more ...string) *process {
	c.Helper()
	return c.sends(append([]string{"--project", c.project, "--name", "far", "--desc", "Over there", "--cpus", "2", "--mem", "2g", "--runner", "linux-1"}, more...)...)
}

// sends is a dmc run that finds the way there.
func (c *place) sends(args ...string) *process {
	c.Helper()
	return c.dmc(append([]string{"run"}, args...)...)
}

// dmc is any command of dmc that finds the way there.
func (c *place) dmc(args ...string) *process {
	c.Helper()
	return c.dmcAs("client.toml", args...)
}

// dmcAs is dmc for somebody with another configuration.
func (c *place) dmcAs(config string, args ...string) *process {
	c.Helper()
	p := &process{d: c.desk, ended: make(chan struct{})}
	p.cmd = c.desk.command(context.Background(), config, args...)
	p.cmd.Env = append(p.cmd.Env, "DMC_TEST_THERE="+c.dir, "PATH="+filepath.Join(c.desk.dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	p.cmd.Stdin = strings.NewReader("a script from here")
	ownGroup(p.cmd)
	return c.watch(p)
}

// cutThere kills every ssh. The file of one that has ended stays, and its number may be that of another program by now.
func (c *place) cutThere() {
	c.Helper()
	found, _ := filepath.Glob(filepath.Join(c.dir, "ssh-*"))
	n := 0
	for _, f := range found {
		if endTagged(strings.TrimPrefix(filepath.Base(f), "ssh-")) {
			n++
		}
		os.Remove(f)
	}
	if n == 0 {
		c.Fatal("there was no ssh")
	}
}

// held is the state of the command there whose output is kept, and "" when everything was taken.
func (c *place) held() (state string) {
	c.Helper()
	found, _ := filepath.Glob(filepath.Join(c.dir, "home", "dmc-jobs", ".dmc", "*", "job.json"))
	for _, f := range found {
		b, err := os.ReadFile(f)
		var r struct{ State string }
		if err = errors.Join(err, json.Unmarshal(b, &r)); err != nil {
			return err.Error()
		}
		if r.State != "taken" {
			state = r.State
		} else if _, err := os.Stat(filepath.Join(filepath.Dir(f), "out")); err == nil {
			return "taken, and the output is there"
		}
	}
	return state
}

func (c *place) keeps(state string) {
	c.Helper()
	c.until("the record there says "+state, func() string {
		if s := c.held(); s != state {
			return "it says " + s
		}
		return ""
	})
}

// A command on the machine of its seat: what it gets, a line that is cut under it, and how it ends.
func TestARunThere(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	c := d.there()

	c.desk.write(filepath.Join("there", shut), "")
	p := c.goes(append([]string{"--there"}, d.work("first", "a b", "")...)...)
	id := p.id()
	d.until("the words of ssh", func() string {
		if !strings.Contains(p.text(), "dmc: Host key verification failed.") {
			return "it has said: " + p.text()
		}
		return ""
	})
	os.Remove(filepath.Join(c.dir, shut))
	env := d.begins("first")
	for name, want := range map[string]string{"stdin": "a script from here", "args": `["a b" ""]`, "DMC_MACHINE": "local", "DMC_JOB": id, "DMC_RUNNER": "linux-1", "DMC_CPUS": "2", "DMC_PREFIX": c.project + "-" + id} {
		if env[name] != want {
			t.Errorf("%s is %q, want %q", name, env[name], want)
		}
	}
	c.cutThere()
	d.until("the note about the line", func() string {
		if !strings.Contains(p.text(), id+" goes on over there") || !strings.Contains(p.text(), "the line is up again") {
			return "it has said: " + p.text()
		}
		return ""
	})
	d.end("first", 7)
	p.ends(7, "started=yes state=released exit=7 code=0")
	if !strings.Contains(p.out.String(), "the work is done") || !strings.Contains(p.text(), "To end it: dmc stop "+id) {
		t.Errorf("%s\n%s", p.out.String(), p.text())
	}
	c.keeps("")
	d.ended(id, view.ResultFailed)
}

// A script here with two steps there, in one seat.
func TestStepsThere(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	c := d.there()
	p := c.goes("--", d.self(), "stand-steps", dmc, d.self(), d.dir, c.project, "one", "two")
	id := p.id()
	for i, label := range []string{"one", "two"} {
		if env := d.begins(label); env["DMC_JOB"] != id || env["DMC_MACHINE"] != "local" {
			t.Errorf("%s: %v", label, env)
		}
		d.end(label, i+4)
	}
	p.ends(5, "started=yes state=released exit=5 code=0")
	if got := p.out.String(); !strings.Contains(got, "exit=4 code=0") {
		t.Error(got)
	}
	c.keeps("")
}

// dmc run is killed, and then the agent over there. The command goes on to its end.
func TestThereWithoutItsRun(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	c := d.there()
	p := c.goes(append([]string{"--there"}, d.work("alone")...)...)
	d.begins("alone")
	p.kill()
	if c.agent != nil {
		c.agent.kill()
	}
	time.Sleep(500 * time.Millisecond)
	c.keeps("running")
	d.end("alone", 0)
	c.keeps("ended")
}

// The line is cut, and at that moment something over there keeps everybody from the record. The command runs, so dmc run stays with it.
func TestThereRecordInUse(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	c := d.there()
	p := c.goes(append([]string{"--there"}, d.work("busy")...)...)
	id := p.id()
	d.begins("busy")
	c.keeps("running")
	found, _ := filepath.Glob(filepath.Join(c.dir, "home", "dmc-jobs", ".dmc", "test-*", "job.json"))
	release := block(t, found[0])
	c.cutThere()
	d.until("another ssh", func() string {
		if found, _ := filepath.Glob(filepath.Join(c.dir, "ssh-*")); len(found) == 0 {
			return "there is none"
		}
		return ""
	})
	time.Sleep(time.Second)
	release()
	d.until("the line", func() string {
		if !strings.Contains(p.text(), "the line is up again") {
			return "it has said: " + p.text()
		}
		return ""
	})
	d.end("busy", 7)
	p.ends(7, "started=yes state=released exit=7 code=0")
	d.ended(id, view.ResultFailed)
}

// dmc run was killed, and somebody sends another command with its ticket. The first one still runs, so it keeps its seat.
func TestThereAnotherWithTheTicket(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	c := d.there()
	p := c.goes(append([]string{"--there"}, d.work("alone")...)...)
	id := p.id()
	d.begins("alone")
	p.kill()
	var other *process
	d.until("the controller counts the first one as gone", func() string {
		other = c.sends(append([]string{"--ticket", id, "--there"}, d.work("other")...)...)
		if other.code(); strings.Contains(other.out.String(), "state=refused") {
			return other.text()
		}
		return ""
	})
	other.ends(125, "started=no state=running exit=none code=5")
	if !strings.Contains(other.text(), id+" keeps its seat. To end it: dmc stop "+id) {
		t.Error(other.text())
	}
	if _, yes := d.began("other"); yes {
		t.Error("both run")
	}
	c.keeps("running")
	if a := d.queue(); len(a.Running) != 1 || a.Running[0].ID != id || a.Running[0].Phase == view.PhaseClosing {
		t.Errorf("%+v", a.Running)
	}
	d.end("alone", 0)
	c.keeps("ended")
}

// A Ctrl-C ends the command over there, and what it says about its end still comes.
func TestThereCtrlC(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	c := d.there()
	p := c.goes(append([]string{"--there"}, d.work("stops")...)...)
	d.begins("stops")
	if err := ctrlC(p.cmd); err != nil {
		d.end("stops", 0)
		p.code()
		t.Skip("there is no console: ", err)
	}
	code := p.code()
	if line := fmt.Sprintf("started=yes state=released exit=%d code=0", uint32(code)); code == 0 || !strings.Contains(p.out.String(), line) {
		t.Errorf("code %d: %s\n%s", code, p.out.String(), p.text())
	}
	c.keeps("")

	// While the line is down nobody can tell the command.
	p = c.goes(append([]string{"--there"}, d.work("stays")...)...)
	id := p.id()
	d.begins("stays")
	c.desk.write(filepath.Join("there", shut), "")
	c.cutThere()
	d.until("the note about the line", func() string {
		if !strings.Contains(p.text(), "goes on over there") {
			return "it has said: " + p.text()
		}
		return ""
	})
	if err := ctrlC(p.cmd); err != nil {
		t.Fatal(err)
	}
	p.ends(130, "started=yes state=running exit=none code=69")
	if !strings.Contains(p.text(), "the line is down: "+id+" goes on and keeps its seat. To end it: dmc stop "+id) {
		t.Error(p.text())
	}
	c.keeps("running")
	d.end("stays", 0)
	c.keeps("ended")
}

// Neither a machine without dmc-agent nor a run without a runner gets into the queue.
func TestThereIsRefused(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.controller()
	d.fleet()
	for flags, want := range map[string]string{"--runner linux-1": "code=3", "--need linux": "code=2"} {
		args := append([]string{"run", "--project", "shop", "--name", "far", "--desc", "x", "--cpus", "1", "--mem", "1g", "--there"}, strings.Fields(flags)...)
		out, errs, code := d.run(append(args, "--", "x")...)
		if code != 125 || !strings.Contains(out, "started=no state=refused exit=none "+want) || !strings.Contains(errs, "--there") {
			t.Errorf("%s: code %d, %q, %q", flags, code, out, errs)
		}
	}
	if a := d.queue(); len(a.Running)+len(a.Waiting) != 0 {
		t.Errorf("%+v %+v", a.Running, a.Waiting)
	}
}
