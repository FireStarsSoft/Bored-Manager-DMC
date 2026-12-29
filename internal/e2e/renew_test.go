package e2e

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/agentcli"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/setup"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// These tests have several versions of dmc-agent: copies of this program with a line behind their end, which says the version and what goes
// wrong with it.
const versionMark = "\nthis is dmc-agent of a test: "

const (
	works2  = "works"
	ends2   = "ends"   // it says its version, and ends at once as an agent
	goes2   = "goes"   // somebody takes its file away when it starts, as a program against viruses does
	silent2 = "silent" // it runs, and reaches nobody
	odd2    = "odd"    // it is connected and gets jobs, and its status is not one of its version
)

func marked(version, kind string) string { return versionMark + version + " " + kind + "\n" }

// marks reads that line; a program without one is of no such version.
func marks() (version, kind string) {
	path, err := os.Executable()
	if err != nil {
		return "", ""
	}
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	b := make([]byte, 200)
	if _, err := f.Seek(-int64(len(b)), io.SeekEnd); err != nil {
		return "", ""
	}
	n, _ := io.ReadFull(f, b)
	at := bytes.LastIndex(b[:n], []byte(versionMark))
	if at < 0 {
		return "", ""
	}
	fmt.Sscanf(string(b[at+len(versionMark):n]), "%s %s", &version, &kind)
	return version, kind
}

func init() {
	if version, _ := marks(); version != "" {
		host.Version = version
	}
	// What one program says to another one here knows nothing of stands.
	for _, word := range []string{"version", setup.SwapWord} {
		stands[word] = func(args []string) int {
			os.Unsetenv("DMC_TEST_SELF") // it is that of somebody who types a line
			return standSetup(append([]string{word}, args...))
		}
	}
	agent := stands["stand-agent"]
	stands["stand-agent"] = func(args []string) int {
		if _, kind := marks(); slices.Equal(args, []string{"run"}) {
			switch kind {
			case ends2:
				return 3
			case goes2:
				if self, err := os.Executable(); err == nil {
					os.Rename(self, self+".taken")
				}
				return 3
			}
		}
		if _, kind := marks(); args[0] == "run" || args[0] == "work" {
			switch kind {
			case silent2:
				s := quick()
				s.Times.Door.Dial = time.Nanosecond
				return agentcli.Main(s, args, os.Stdin, os.Stdout, os.Stderr)
			case odd2:
				host.Version = "0.0.9"
			}
		}
		return agent(args)
	}
	if version, _ := marks(); version != "" { // what works for jobs is known by its first word, and is not stopped with the agent
		for _, word := range []string{"job", "hold", "work"} {
			stands[word] = func(args []string) int { return stands["stand-agent"](append([]string{word}, args...)) }
		}
	}
	there := stands["-T"]
	stands["-T"] = func(args []string) int {
		base := os.Getenv("DMC_TEST_THERE")
		if _, err := os.Stat(filepath.Join(base, installedThere)); err != nil {
			return there(args)
		}
		home := filepath.Join(base, "home")
		os.WriteFile(filepath.Join(base, "ssh-"+tag(os.Getpid())), nil, 0o600)
		for name, value := range map[string]string{"HOME": home, "USERPROFILE": home, "LocalAppData": base, "XDG_CONFIG_HOME": filepath.Join(home, ".config")} {
			os.Setenv(name, value)
		}
		program := (&computer{dir: base}).installed()
		c := exec.Command(program, "job")
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		c.Run()
		return c.ProcessState.ExitCode()
	}
}

// installedThere is a file beside such a computer: a dmc run reaches the program that is installed on it.
const installedThere = "installed"

// overThere lets jobs of dmc run --there go to it.
func (c *computer) overThere() *place {
	c.Helper()
	if err := os.WriteFile(filepath.Join(c.dir, installedThere), nil, 0o600); err != nil {
		c.Fatal(err)
	}
	return &place{c, "test-" + strings.ToLower(rand.Text()[:8]), nil}
}

// leaves lets a work end when the test is over, also one that nobody ends: its program could not be taken away.
func (d *desk) leaves(label string) {
	d.Cleanup(func() {
		os.WriteFile(filepath.Join(d.dir, label+".go"), []byte("1"), 0o600)
		if d.Failed() {
			time.Sleep(3 * time.Second)
		}
	})
}

// reached writes how that computer is reached over SSH.
func (d *desk) reached() {
	d.Helper()
	d.sshThere()
	b, err := os.ReadFile(filepath.Join(d.dir, "cluster.toml"))
	if err != nil {
		d.Fatal(err)
	}
	d.write("cluster.toml", strings.Replace(string(b), "[runner.linux-1]\n", "[runner.linux-1]\nssh = \"linux-1\"\n", 1))
}

// installed is where dmc-agent lies on such a computer.
func (c *computer) installed() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(c.dir, "dmc-agent", "dmc-agent.exe")
	}
	return filepath.Join(c.dir, "home", ".local", "bin", "dmc-agent")
}

// beside is a file with another name there.
func (c *computer) beside(name string) string {
	path := c.installed()
	if runtime.GOOS == "windows" {
		return strings.TrimSuffix(path, ".exe") + "." + name + ".exe"
	}
	return path + "." + name
}

// released tells whether a program is one of a release, which is only dmc-agent. The task of Windows starts it through another one.
func released(program string, args []string) bool {
	for _, path := range append([]string{program}, args...) {
		if strings.HasPrefix(filepath.Base(path), "dmc-agent") {
			b, err := os.ReadFile(path)
			return err == nil && !bytes.Contains(b, []byte("stand-setup"))
		}
	}
	return false
}

// runsOne is a computer where dmc-agent 0.0.1 is installed and connected. more is done before the controller starts.
func (d *desk) runsOne(more ...func()) (c *computer, controller *process) {
	d.Helper()
	d.patient()
	for _, do := range more {
		do()
	}
	w := d.way()
	controller = d.controller()
	d.realDoor(w)
	c, _, file := d.installs("new")
	d.copies(d.self(), file, marked("0.0.1", works2))
	out, errs, code := c.types("", "install", "--join", d.invite("linux-1"))
	if code != 0 {
		d.Fatalf("code %d, %s%s", code, out, errs)
	}
	c.program[0] = file // the installed one may be away just when somebody asks
	c.more = append(c.more, "DMC_TEST_SELF="+c.installed())
	if s := c.is(host.Up); s.Version != "0.0.1" || s.ControllerVersion != release || s.ControllerProto != 1 || len(s.Lacks) > 0 {
		d.Fatalf("%+v", s)
	}
	d.Cleanup(func() { c.program[0] = d.self() }) // before the uninstall
	return c, controller
}

// brings puts 0.0.2 beside it, and gives the hash of that.
func (c *computer) brings(kind string) string {
	c.Helper()
	c.copies(c.self(), c.beside("new"), marked("0.0.2", kind))
	b, err := os.ReadFile(c.beside("new"))
	if err != nil {
		c.Fatal(err)
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func (c *computer) agrees(sum string) {
	c.Helper()
	if out, errs, code := c.types("", "update", "0.0.2", sum); code != 0 || !strings.Contains(out, "dmc-agent 0.0.2 takes the place of 0.0.1 as soon as no job runs here") {
		c.Fatalf("code %d, %s%s", code, out, errs)
	}
}

// becomes waits until the update has ended and an agent is connected.
func (c *computer) becomes(version string) (s host.Status) {
	c.Helper()
	for end := time.Now().Add(100 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		if s = c.status(); s.Version == version && s.State == host.Up && s.Update == nil && s.Updated != nil {
			return s
		}
		if time.Now().After(end) {
			b, _ := os.ReadFile(c.file("agent.log"))
			c.Fatalf("%s does not run: %+v, %+v, %+v\n%s", version, s, s.Update, s.Updated, b)
		}
	}
}

// The agent lets the new version take its place when its last job has ended. When that does not work, the one before is back, and nobody has
// typed anything.
func TestAnAgentThatUpdatesItself(t *testing.T) {
	t.Run("it works", func(t *testing.T) {
		t.Parallel()
		d := newDesk(t)
		c, _ := d.runsOne()
		d.until("the machine is open", func() string { return closedBy(d) })
		d.client("there.toml", "linux-1")
		p := d.jobAs("there.toml", "last", "--cpus 1 --mem 1g --runner linux-1")
		d.begins("last")
		sum := c.brings(works2)
		if out, errs, code := c.types("", "update", "--look", "0.0.2", sum); code != 0 || c.status().Update != nil {
			t.Errorf("a look: code %d, %s%s", code, out, errs)
		}
		c.agrees(sum)
		time.Sleep(3 * time.Second)
		if s := c.status(); s.Version != "0.0.1" || s.Update == nil || s.Update.Step != host.Waits || !strings.Contains(s.Update.Why, " runs here") || closedBy(d) != "" {
			t.Errorf("a job runs, and it says %+v; the machine: %s", s.Update, closedBy(d))
		}
		d.end("last", 0)
		p.code()
		d.until("no job comes any more", func() string {
			if why := closedBy(d); !strings.Contains(why, "it puts dmc-agent 0.0.2 in its place") {
				return "the machine: " + why
			}
			return ""
		})
		s := c.becomes("0.0.2")
		if !s.Updated.Done || s.Updated.Version != "0.0.2" || s.Updated.SHA256 != sum || len(s.Lacks) > 0 {
			t.Errorf("%+v, %+v", s, s.Updated)
		}
		d.until("the machine is open again", func() string { return closedBy(d) })
		if b, err := os.ReadFile(c.beside("before")); err != nil || !bytes.HasSuffix(b, []byte(marked("0.0.1", works2))) {
			t.Errorf("the one before is not kept: %v", err)
		}
		if _, err := os.Lstat(c.beside("new")); err == nil {
			t.Error("the new file is still there")
		}
	})
	for kind, why := range map[string]string{ends2: "it has said nothing within 20 s of its start", goes2: "it has said nothing within 20 s of its start",
		silent2: "the controller has not used a report of it within 20 s: it is not connected"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			d := newDesk(t)
			c, _ := d.runsOne()
			c.agrees(c.brings(kind))
			s := c.becomes("0.0.1")
			if s.Updated.Done || !s.Updated.Broken || !strings.Contains(s.Updated.Why, why) || !strings.HasSuffix(s.Updated.Why, "The one before is back, and runs") {
				t.Errorf("%+v", s.Updated)
			}
			d.until("the machine is open again", func() string { return closedBy(d) })
			c.brings(kind)
			if out, _, code := c.types("", "update"); code != 0 || !strings.Contains(out, "dmc-agent 0.0.2 was tried here before and did not work: "+why) {
				t.Errorf("code %d, %s", code, out)
			}
		})
	}
	t.Run("the new one has a job when the one before comes back", func(t *testing.T) {
		t.Parallel()
		d := newDesk(t)
		c, _ := d.runsOne(d.reached)
		c.agrees(c.brings(odd2))
		there := c.overThere()
		d.until("the new one is connected", func() string {
			if s := c.status(); s.Version != "0.0.9" || s.State != host.Up {
				return fmt.Sprintf("%+v", s)
			}
			return ""
		})
		d.leaves("between")
		p := there.goes(append([]string{"--there"}, d.work("between")...)...)
		id := p.id()
		d.begins("between")
		if s := c.status(); s.Version != "0.0.9" {
			t.Fatalf("the job came too late: %+v", s)
		}
		if s := c.becomes("0.0.1"); s.Updated.Done || !strings.Contains(s.Updated.Why, "The one before is back, and runs") {
			t.Errorf("%+v", s.Updated)
		}
		d.until("the job is known to the one before", func() string {
			if s := c.status(); len(s.Jobs) != 1 || s.Jobs[0].ID != id || closedBy(d) != "" {
				return fmt.Sprintf("%+v; %s", s.Jobs, closedBy(d))
			}
			return ""
		})
		d.end("between", 7)
		p.ends(7, "id="+id+" started=yes state=released exit=7 code=0")
		p.says("the work is done")
		d.ended(id, view.ResultFailed)
	})
	t.Run("the controller stops in the middle", func(t *testing.T) {
		t.Parallel()
		d := newDesk(t)
		c, controller := d.runsOne()
		c.agrees(c.brings(works2))
		d.until("it begins", func() string {
			if s := c.status(); s.Update == nil || s.Update.Step != host.Changes {
				return fmt.Sprintf("%+v", s.Update)
			}
			return ""
		})
		controller.kill()
		d.untilLong("the one before runs", func() string {
			if s := c.status(); s.Version != "0.0.1" || s.Updated == nil || s.Update != nil {
				return fmt.Sprintf("%+v, %+v", s, s.Update)
			}
			return ""
		})
		if l := c.status().Updated; l.Done || l.Broken || !strings.Contains(l.Why, "Nobody could tell whether that is because of the new version") {
			t.Errorf("%+v", l)
		}
		d.controller()
		d.untilLong("it is connected again", func() string { // the door lets nobody in more than 6 times in a minute
			if s := c.status(); s.State != host.Up {
				return s.Why
			}
			return ""
		})
	})
	t.Run("cancel, and a word in agent.toml", func(t *testing.T) {
		t.Parallel()
		d := newDesk(t)
		c, _ := d.runsOne()
		sum := c.brings(works2)
		c.agrees(sum)
		if out, errs, code := c.types("", "update", "cancel"); code != 0 || !strings.Contains(out, "dmc-agent 0.0.2 is not put in place") {
			t.Fatalf("code %d, %s%s", code, out, errs)
		}
		c.brings(works2)
		c.agrees(sum)
		b, err := os.ReadFile(c.setupFile("agent.toml"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(c.setupFile("agent.toml"), append([]byte("colour = \"red\"\n"), b...), 0o600); err != nil {
			t.Fatal(err)
		}
		pid := c.status().PID
		s := c.becomes("0.0.1")
		d.until("it has ended because of the word", func() string {
			if s = c.status(); s.Updated == nil || s.Update != nil || !strings.Contains(s.Updated.Why, "colour") {
				return fmt.Sprintf("%+v", s.Updated)
			}
			return ""
		})
		if s.Updated.Done || s.Updated.Broken || s.PID != pid {
			t.Errorf("%+v; the agent is process %d, and it was %d", s.Updated, s.PID, pid)
		}
		d.until("the machine is open again", func() string { return closedBy(d) })
	})
}

// closedBy is why the machine takes no job; empty: it does.
func closedBy(d *desk) string {
	d.Helper()
	m := d.queue().Machines[0]
	if m.Closed == nil {
		return ""
	}
	return fmt.Sprintf("%+v", *m.Closed)
}

// untilLong is until for what takes longer than the wait for a door.
func (d *desk) untilLong(what string, f func() string) {
	d.Helper()
	for end := time.Now().Add(100 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		why := f()
		if why == "" {
			return
		}
		if time.Now().After(end) {
			d.Fatalf("%s: not after 100 s: %s", what, why)
		}
	}
}

// The agent of the release before the first one that updates itself, with a job of dmc run --there. The installer of this version takes its place,
// the job goes on in the program that has started it, and its output and its end come through the new one.
func TestAnUpdateFromTheReleaseBefore(t *testing.T) {
	t.Parallel()
	dir := os.Getenv("DMC_TEST_RELEASE") // a folder with the files of 0.3.1
	if dir == "" {
		dir = filepath.Join("..", "..", "dist", "release-0.3.1")
	}
	name := "dmc-agent-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	old, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Skipf("DMC_TEST_RELEASE names no folder with the files of 0.3.1: %v", err)
	}
	d := newDesk(t)
	d.patient()
	d.reached()
	w := d.way()
	d.controller()
	d.realDoor(w)
	there, _, file := d.installs("there")
	c := there.overThere()
	if err := os.WriteFile(file, ofATest(old), 0o700); err != nil {
		t.Fatal(err)
	}
	if out, _, code := (&computer{desk: d, dir: c.dir, program: []string{file}, more: c.more}).types("", "tray", "--pipe"); runtime.GOOS == "windows" && code != 2 {
		t.Skipf("it would show an icon on this screen: code %d, %s", code, out)
	}
	out, errs, code := c.types("", "install", "--join", d.invite("linux-1"))
	if code != 0 {
		t.Fatalf("code %d, %s%s", code, out, errs)
	}
	if s := c.is(host.Up); s.Version != "0.3.1" {
		t.Fatalf("%+v", s)
	}
	d.leaves("old")
	p := c.goes(append([]string{"--there"}, d.work("old")...)...)
	id := p.id()
	d.begins("old")
	c.connected()
	p.kill()
	c.cutThere()

	d.copies(d.self(), file, marked("0.4.0", works2))
	if out, errs, code = c.types("", "install"); code != 0 || !strings.Contains(out, "Updated: ") {
		t.Fatalf("code %d, %s%s", code, out, errs)
	}
	if s := c.is(host.Up); s.Version != "0.4.0" {
		t.Fatalf("%+v", s)
	}
	a := c.dmc("attach", id)
	d.untilLong("it to be there", func() string {
		if !strings.Contains(a.text(), "from its beginning") {
			return "it has said: " + a.text()
		}
		return ""
	})
	d.end("old", 7)
	a.ends(7, "id="+id+" started=yes state=released exit=7 code=0")
	a.says("the work is done")
	d.ended(id, view.ResultFailed)
}

// ofATest gives a program of a release the name of an agent of the tests: this computer may have one that is at work, and its icon is on the
// screen of somebody.
func ofATest(program []byte) []byte {
	const usual, name = `Global\dmc-agent`, `Local\dmc-test-r`
	program = bytes.Clone(program)
	for at := 0; ; at += len(usual) {
		next := bytes.Index(program[at:], []byte(usual))
		if next < 0 {
			return program
		}
		if at += next; !bytes.HasPrefix(program[at+len(usual):], []byte("-setup-")) {
			copy(program[at:], name)
		}
	}
}
