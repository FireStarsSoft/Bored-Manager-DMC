package setup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/host"
)

// sweep does the same once for each thing that is said or run, until a run has no more of them. at is called with the number of that thing.
func sweep(t *testing.T, one func(t *testing.T, at int) (reached bool)) {
	t.Helper()
	for at, reached := 1, true; reached && !t.Failed(); at++ {
		t.Run(fmt.Sprint(at), func(t *testing.T) { reached = one(t, at) })
		if at > 200 {
			t.Fatal("it never ends")
		}
	}
}

// cancelAt presses Ctrl-C at one place of a run: before each command, and between two of them when something is said there. last is what stood
// at that place, or stays empty when the run has no such place.
func (b *bench) cancelAt(at int, cancel func()) (last *string) {
	last = new(string)
	n, said := 0, false
	b.event = func(line string, command bool) {
		b.mu.Lock()
		defer b.mu.Unlock()
		if again := said && !command; !again {
			n++
		}
		said = !command
		if n == at && *last == "" {
			*last = line
			cancel()
		}
	}
	return last
}

// Whenever somebody presses Ctrl-C in an update, there is an agent that works afterwards, and what is said is true.
func TestCtrlCNeverCostsTheAgent(t *testing.T) {
	sweep(t, func(t *testing.T, at int) bool {
		b, d := newBench(t), newDoor(t)
		port, _ := sshServer(t)
		b.sshPort(port) // else each look waits where a closed port does not say so
		o := b.installed(d, nil)
		right, before := b.service(), b.snapshot()
		b.program(otherAgent)
		o.Key = publicKey(t, 1)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		last := b.cancelAt(at, cancel)
		code := Install(ctx, o)
		b.event = nil
		if *last == "" {
			return false
		}
		if b.service() != right || !b.works() {
			t.Fatalf("after a Ctrl-C at %q the agent runs: %v, and its service is\n%s\n%s", *last, b.works(), b.service(), b.text())
		}
		if st, works := (&setup{Options: o}).status(); !works || st == nil || st.State != host.Up { // it looks again while the agent writes its file
			t.Errorf("after a Ctrl-C at %q its status is %+v", *last, st)
		}
		c, _ := os.ReadFile(b.target())
		switch text := b.text(); {
		case strings.Contains(text, "Nothing was changed."), strings.Contains(text, "The agent was not installed: it was stopped"):
			b.same(before)
			if code == OK {
				t.Errorf("after a Ctrl-C at %q it ends with 0", *last)
			}
		case strings.Contains(text, "Updated: "):
			if string(c) != otherAgent {
				t.Errorf("it says that it was updated, and the program is %q", c)
			}
			if code == OK && !strings.Contains(text, "Checked again: ") {
				t.Errorf("after a Ctrl-C at %q it ends with 0:\n%s", *last, text)
			}
		default:
			t.Errorf("after a Ctrl-C at %q nobody knows how it is:\n%s", *last, text)
		}
		b.hasNot("context canceled")
		return true
	})
}

// The longest part of an update is the wait for the door.
func TestCtrlCWhileTheDoorIsAwaited(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	o := b.installed(d, nil)
	o.Waits.Door = time.Minute
	right, before := b.service(), b.snapshot()
	b.waits = &o.Waits
	b.program(lostAgent)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b.event = func(line string, _ bool) {
		if strings.Contains(line, "/run /tn dmc-agent") || strings.Contains(line, "start dmc-agent.service") {
			time.AfterFunc(300*time.Millisecond, cancel)
		}
	}
	began := time.Now()
	if code := Install(ctx, o); code != Away || time.Since(began) > 20*time.Second {
		t.Errorf("it ends with %d after %s", code, time.Since(began))
	}
	b.event = nil
	b.has("The agent was not installed: it was stopped. The one before ")
	b.same(before)
	if b.service() != right || !b.works() {
		t.Errorf("the agent runs: %v, its service is %q", b.works(), b.service())
	}
}

// The same on a computer that has none yet: there is all of it or nothing.
func TestCtrlCOnANewComputer(t *testing.T) {
	sweep(t, func(t *testing.T, at int) bool {
		b, d := newBench(t), newDoor(t)
		port, _ := sshServer(t)
		b.sshPort(port) // else each look waits where a closed port does not say so
		o := b.options()
		o.Join, o.Key = d.code("win-2"), publicKey(t, 1)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		last := b.cancelAt(at, cancel)
		Install(ctx, o)
		b.event = nil
		if *last == "" {
			return false
		}
		joined := b.own().HasJoined()
		_, err := os.Lstat(b.target())
		if there := err == nil; joined != b.works() || joined != there || joined != (b.service() != "") {
			t.Errorf("after a Ctrl-C at %q it has joined: %v, runs: %v, has the program: %v, its service is %q\n%s", *last, joined, b.works(), there, b.service(), b.text())
		}
		return true
	})
}

// A question of this program that the system does not answer once is no "there is none".
func TestAQueryThatFailsOnce(t *testing.T) {
	isQuery := func(line string) bool {
		return strings.Contains(line, "/query") || strings.Contains(line, "systemctl --user show --property")
	}
	unknown := errors.New("exit status 1: ERROR: The RPC server is unavailable.")

	t.Run("an agent at work", func(t *testing.T) {
		sweep(t, func(t *testing.T, at int) bool {
			b, d := newBench(t), newDoor(t)
			o := b.installed(d, nil)
			right := b.service()
			b.program(otherAgent)
			n := 0
			b.reply = func(line string) (string, error, bool) { // and nothing can be registered either
				if isQuery(line) {
					n++
				}
				return "", unknown, isQuery(line) && n == at || n >= at && strings.Contains(line, "/create")
			}
			Install(t.Context(), o)
			b.reply = nil
			if b.service() != right || !b.works() {
				t.Errorf("the agent runs: %v, its service is\n%s\n%s", b.works(), b.service(), b.text())
			}
			return n >= at
		})
	})
	t.Run("a service of another program", func(t *testing.T) {
		sweep(t, func(t *testing.T, at int) bool {
			b := newBench(t)
			b.foreign()
			other := b.service()
			n := 0
			b.reply = func(line string) (string, error, bool) {
				if isQuery(line) {
					n++
				}
				return "", unknown, isQuery(line) && n == at
			}
			if code := Install(t.Context(), b.options()); code != Away || b.service() != other {
				t.Errorf("it ends with %d, and the service is\n%s\n%s", code, b.service(), b.text())
			}
			b.has("Nothing was changed.")
			return n >= at
		})
	})
}

// The look of before says nothing about the moment in which something is changed.
func TestAServiceThatCameAfterTheLook(t *testing.T) {
	b := newBench(t)
	s, _ := begin(b.options())
	b.foreign()
	other := b.service()
	if _, _, err := s.put(t.Context()); err == nil || !strings.Contains(err.Error(), "is of another program") {
		t.Errorf("put: %v", err)
	}
	if _, err := s.swap(t.Context(), "", false, nil); err == nil || !strings.Contains(err.Error(), "is of another program") {
		t.Errorf("swap: %v", err)
	}
	if s.restore(t.Context(), agentName, defined{}); b.service() != other {
		t.Error("the service of another program was changed")
	}
}

func TestUninstallThatCannotSee(t *testing.T) {
	for name, spoil := range map[string]func(b *bench, cancel func()){
		"Ctrl-C": func(_ *bench, cancel func()) { cancel() },
		"the system does not answer": func(b *bench, _ func()) {
			if !onWindows() {
				b.Skip("there it is a file")
			}
			b.reply = func(line string) (string, error, bool) {
				return "", errors.New("exit status 1: Access is denied."), strings.Contains(line, "/query")
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			b, d := newBench(t), newDoor(t)
			b.installed(d, nil)
			right, before := b.service(), b.snapshot()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			spoil(b, cancel)
			if code := Uninstall(ctx, b.options()); code != Failed {
				t.Errorf("it ends with %d", code)
			}
			b.has("Nothing was changed.")
			b.hasNot("was taken away")
			b.same(before)
			if b.service() != right || !b.works() {
				t.Errorf("the agent runs: %v, its service is %q", b.works(), b.service())
			}
		})
	}
}

// A second Ctrl-C comes while the first one is still being undone, and the terminal sends it to every program in it.
func TestASecondCtrlCDoesNotReachACommand(t *testing.T) {
	c := exec.Command(os.Args[0])
	c.Env = append(os.Environ(), "DMC_TEST_CTRL_C="+t.TempDir())
	c.SysProcAttr = anotherTerminal()
	if out, err := c.CombinedOutput(); err != nil {
		t.Errorf("the command did not run to its end: %v, %s", err, out)
	}
}

// What cannot be undone is named, with what somebody can do about it.
func TestWhatIsLeftIsNamed(t *testing.T) {
	broken := errors.New("exit status 1: nobody answers")
	start, define := "systemctl --user start dmc-agent", "daemon-reload"
	if onWindows() {
		start, define = "/run /tn dmc-agent", "/create /tn dmc-agent"
	}
	fails := func(b *bench, what string, first int) { // from this time on
		n := 0
		b.reply = func(line string) (string, error, bool) {
			if strings.Contains(line, what) {
				n++
			}
			return "", broken, strings.Contains(line, what) && n >= first
		}
	}
	for name, c := range map[string]struct {
		spoil func(b *bench)
		says  string
	}{
		"the start": {func(b *bench) { fails(b, start, 2) },
			"it does not run. Not all could be taken back: the agent of before was not started again: exit status 1: nobody answers. To start it: " + startByHand(agentName) + "\n"},
		"the service": {func(b *bench) { b.spoil(); fails(b, define, 2) },
			"it does not run. Not all could be taken back: " + kindOfService + " with the name dmc-agent is not as it was: exit status 1: nobody answers. Type the same line again, which puts it right\n"},
	} {
		t.Run(name, func(t *testing.T) {
			b, d := newBench(t), newDoor(t)
			o := b.installed(d, nil)
			b.kill()
			b.program(deadAgent)
			c.spoil(b)
			b.ends(Away, o)
			b.has(c.says)
			b.hasNot("is back, and runs", "is in its place again")
			if is, _ := os.ReadFile(b.target()); string(is) != goodAgent {
				t.Errorf("the program is %q: one step that fails keeps no other from being done", is)
			}
		})
	}
	t.Run("a new service", func(t *testing.T) {
		b, d := newBench(t), newDoor(t)
		o := b.options()
		o.Join, d.refuses = d.code("win-2"), "this code was used just now"
		b.staysThere()
		b.ends(Away, o)
		b.has("Not all could be taken back: "+kindOfService+" with the name dmc-agent may still be there: ", ". To take it away: "+(&setup{Options: o}).removeByHand(agentName)+"\n")
		b.hasNot("was taken away again")
	})
}

// ---- what is said at the end ----

// A code can be refused when there is nothing that could be taken away again.
func TestTheDoorRefusesAComputerThatHasAnAgent(t *testing.T) {
	for name, c := range map[string]struct {
		program string
		says    string
		is      string
	}{
		"the same file": {goodAgent, "The agent stays as it was.\n", goodAgent},
		"another file": {otherAgent, map[bool]string{true: "What this line had installed was taken away again.\n",
			false: "The new version stays, and the connection that was there before goes on.\n"}[onWindows()], map[bool]string{true: goodAgent, false: otherAgent}[onWindows()]},
	} {
		t.Run(name, func(t *testing.T) {
			b, d := newBench(t), newDoor(t)
			b.installed(d, nil)
			right := b.service()
			o := b.optionsOf(b.program(c.program))
			o.Join = d.code("win-3")
			d.refuses = "this code was used just now"
			b.ends(Away, o)
			b.has("It could not connect: ", c.says)
			if n := strings.Count(b.text(), "What this line had installed"); n > 0 != strings.HasPrefix(c.says, "What this line") {
				t.Errorf("what it says is not true:\n%s", b.text())
			}
			if is, _ := os.ReadFile(b.target()); string(is) != c.is || !b.works() || b.service() != right || b.own().Machine != "win-2" {
				t.Errorf("the program is %q, runs: %v, as %s", is, b.works(), b.own().Machine)
			}
		})
	}
}

// Over SSH without a terminal nobody can say yes, and the session is one that goes through the agent.
func TestAnUpdateThatNobodyCanBeAskedFor(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	o := b.installed(d, nil)
	port, conns := sshServer(t)
	c := b.own()
	c.SSHPort = &port
	must(t, c.Save(b.files.Config))
	hold, other := dial(t, port), <-conns
	defer hold.Close()
	defer other.Close()
	b.sshPort(port)
	b.program(otherAgent)
	o.Terminal = false
	b.answers = []string{"y", "y"}
	b.ends(Unasked, o)
	b.has("An SSH session goes through this agent now, and the update cuts it. Jobs of dmc run --there go on. Update it?\n"+
		"Nobody can be asked here, so it was not updated. Type the same line in a terminal of this computer.\n", "Left as it was")
	b.hasNot("[y/N]", "Updated")
	if c, _ := os.ReadFile(b.target()); string(c) != goodAgent {
		t.Errorf("the program is %q", c)
	}
}

// The sentence itself is that of dmc-agent drive.
func TestTheDrivesOfJobs(t *testing.T) {
	for name, one := range map[string]struct{ jobs, runs bool }{"for jobs": {true, true}, "only measured": {false, true}, "no agent": {true, false}} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			o := b.options()
			if one.jobs {
				o.Key = publicKey(t, 1)
			}
			own := &conf.OwnAgent{Machine: "win-2"}
			s := &setup{own: own}
			o.Drives = func(asked *conf.OwnAgent, program string) []string {
				if asked != own || program != s.target() {
					t.Errorf("asked for %+v and %s", asked, program)
				}
				return []string{"Jobs use this. To use others:", "  that"}
			}
			s.Options = o
			want := "\n"
			if one.runs {
				must(t, os.MkdirAll(filepath.Dir(b.files.Status), 0o700))
				j, err := json.Marshal(host.Status{Format: host.StatusFormat, At: time.Now(), State: host.Up, Jobs: []host.Job{}})
				must(t, err)
				must(t, os.WriteFile(b.files.Status, j, 0o600))
				if one.jobs {
					want = "Jobs use this. To use others:\n  that\n"
				}
			}
			if s.drives(); b.text() != want {
				t.Errorf("it says %q, not %q", b.text(), want)
			}
		})
	}
}

// Another command may be changing the file at the same moment: what it writes is not lost.
func TestThePortWaitsForAnotherCommand(t *testing.T) {
	b := newBench(t)
	s := &setup{Options: b.options(), own: &conf.OwnAgent{}}
	must(t, s.own.Save(b.files.Config))
	unlock, err := conf.LockOwnAgent(t.Context(), b.files.Config)
	must(t, err)
	done := make(chan error)
	go func() { done <- s.open(7422) }()
	time.Sleep(200 * time.Millisecond)
	port := int64(22)
	must(t, (&conf.OwnAgent{Drives: []conf.Drive{{Name: "d", Folder: b.dir}}, SSHPort: &port}).Save(b.files.Config))
	unlock()
	must(t, <-done)
	if own, err := conf.WatchOwnAgent(b.files.Config); err != nil || len(own.Drives) != 1 || own.SSHPort == nil || *own.SSHPort != 7422 {
		t.Errorf("%+v, %v", own, err)
	}
}

func TestTheUsualWaits(t *testing.T) {
	if w := UsualWaits(); w.Door != 3*time.Minute || w.Start != 30*time.Second || w.Server != 20*time.Second {
		t.Errorf("%+v", w)
	}
}

// ---- folders for jobs that somebody has put elsewhere ----

func TestUninstallLeavesALinkToAFolderForJobs(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	b.installed(d, func(o *Options) { o.Key = publicKey(t, 1) })
	folder := filepath.Join(b.home, jobsFolder)
	must(t, os.Remove(folder))
	behind := filepath.Join(b.dir, "data")
	must(t, os.Mkdir(behind, 0o700))
	must(t, os.WriteFile(filepath.Join(behind, "result.txt"), []byte("work"), 0o600))
	b.link(behind, folder)
	file, empty := filepath.Join(b.dir, "a file"), filepath.Join(b.dir, "empty")
	must(t, os.WriteFile(file, []byte("mine"), 0o600))
	must(t, os.Mkdir(empty, 0o700))
	c := b.own()
	c.Drives = []conf.Drive{{Name: "one", Folder: file}, {Name: "two", Folder: empty}}
	must(t, c.Save(b.files.Config))

	if code := Uninstall(t.Context(), b.options()); code != OK {
		t.Fatalf("it ends with %d:\n%s", code, b.text())
	}
	b.has("  the folder for jobs "+folder+", which is a link or a file\n", "  the folder for jobs "+file+", which is a link or a file\n")
	if c, _ := os.ReadFile(filepath.Join(folder, "result.txt")); string(c) != "work" {
		t.Error("the way to the files of the jobs is gone")
	}
	if c, _ := os.ReadFile(file); string(c) != "mine" {
		t.Error("the file is gone")
	}
	if _, err := os.Lstat(empty); err == nil {
		t.Error("an empty folder for jobs is still there")
	}
}

// waitsFor waits until the system shows as many programs with a path that is meant.
func (b *bench) waitsFor(n int, meant func(path string) bool) {
	b.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if len(slices.DeleteFunc(processes(), func(p process) bool { return !meant(p.path) })) >= n {
			return
		}
		if time.Now().After(end) {
			b.Fatal("the programs of this test are not seen")
		}
	}
}
