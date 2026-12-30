package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/door"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/site"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// Here something comes between the steps of dmc agent add and remove: a key is pressed, the same is typed twice, a connection is cut. Whatever it
// is, a machine is not open before its test has passed. addgaps_test.go tries all that at every step.

// answers are typed one after the other, and something can happen just before one of them.
type answers struct {
	lines  []string
	before map[int]func()
	n      int
}

func (a *answers) Read(b []byte) (int, error) {
	if a.n == len(a.lines) {
		return 0, io.EOF
	}
	if f := a.before[a.n]; f != nil {
		f()
	}
	a.n++
	return copy(b, a.lines[a.n-1]+"\n"), nil
}

// tested says that a machine is open while it is tested, when it is.
func (y *yard) tested(name string) {
	y.start = func() (string, error) {
		if y.isOpen(name) {
			y.Errorf("%s is open while it is tested", name)
		}
		return "", errors.New("no")
	}
}

// shut checks that a machine which has not passed its test is closed, and that no pause has to do with that.
func (y *yard) shut(name string) {
	y.Helper()
	y.mu.Lock()
	defer y.mu.Unlock()
	y.closedT = time.Time{}
	if m := machineOf(y.shown(), name); m == nil || m.Open || !m.Untested || m.Paused {
		y.Errorf("%s is not closed as it should be: %+v", name, m)
	}
}

// busy begins another change, which holds the lock of the other half until free is called.
func (y *yard) busy() (free func()) {
	began, end, over := make(chan bool), make(chan bool), make(chan bool)
	y.eachStep(func(what string) {
		if what == "restart" {
			began <- true
			<-end
		}
	})
	p := conf.Propose("other-1", view.KindWindows)
	p.ID = "m8"
	go func() {
		y.site.Answer(context.Background(), site.Ask{Want: site.Put, Machine: "other-1", New: true, Plan: &p})
		close(over)
	}()
	<-began
	return func() { close(end); <-over }
}

// removeWith types dmc agent remove. ctx is Ctrl+C.
func (y *yard) removeWith(ctx context.Context, name, typed string) (errs string, code int) {
	y.Helper()
	y.mu.Lock()
	y.events = nil
	y.mu.Unlock()
	var o, e bytes.Buffer
	a, err := newAdding(ctx, streams{strings.NewReader(typed), &o, &e}, name)
	if err != nil {
		y.Fatal(err)
	}
	defer a.close()
	code = a.removed(ctx, a.remove(ctx))
	return e.String(), code
}

// He has typed Ctrl+C at the line, or the line has run out, and nobody has used it: the machine from before goes on without a test.
func TestALineThatNobodyHasUsed(t *testing.T) {
	stopped := func(y *yard, answers string) {
		y.Helper()
		ctx, stop := context.WithCancel(context.Background())
		y.lock(func() { y.onCode = func(*yard) { stop() } })
		if _, errs, code := y.addWith(ctx, "win-2", strings.NewReader(answers)); code != codeStopped {
			y.Fatalf("exit code %d\n%s", code, errs)
		}
		y.lock(func() { y.onCode = nil }) // what the run has begun can still be at work
		y.shut("win-2")
	}
	const question = "win-2 was open before dmc closed it, and no other computer has joined since. Open it again as it was? [y/N]"
	y := newYard(t)
	y.add("win-2", windowsJobs...)
	y.start = func() (string, error) { t.Error("it is tested"); return "", nil }
	stopped(y, "y\n\n")
	_, errs, code := y.add("win-2", "y")
	see(t, errs, question, "win-2 is open for jobs")
	if code != codeOK || !y.isOpen("win-2") || len(y.marks()) > 0 || y.good != "" || y.happened() != "" {
		t.Errorf("exit code %d, marks %q, %s", code, y.marks(), y.happened())
	}
	// Somebody has used it since: only the test opens it, and nobody is asked.
	stopped(y, "y\n\n")
	y.lock(func() { y.join("win-2") })
	y.tested("win-2")
	_, errs, _ = y.add("win-2", "n", "", "2")
	unseen(t, errs, question)
	see(t, errs, "win-2 stays closed.")
	y.shut("win-2")
	// The one that comes over ssh has no key before and after.
	y = newYard(t)
	y.measured("win-2")
	y.write("machines.d/jobs.toml", "[runner.win-2]\nnode = \"win-2\"\nlabels = [\"windows\"]\nssh = \"win-2\"\n")
	y.Restart(context.Background())
	delete(y.joined, "win-2")
	y.overSSH["win-2"] = true
	stopped(y, "\n")
	if _, errs, code = y.add("win-2", "y"); code != codeOK || !y.isOpen("win-2") {
		t.Errorf("exit code %d\n%s", code, errs)
	}

	// It runs out while this command waits.
	y = newYard(t)
	y.add("win-2", windowsJobs...)
	y.onCode, y.left = nil, 0
	_, errs, code = y.add("win-2", "y", "", "2")
	see(t, errs, "win-2 has not joined, and the line is no longer good. Type dmc agent add win-2 for a new one.", "Nobody has used the line, so nothing is different from before it. win-2 is open for jobs.")
	if code != codeAway || !y.isOpen("win-2") || len(y.marks()) > 0 {
		t.Errorf("exit code %d, marks %q", code, y.marks())
	}
	// One that was never tested stays closed.
	y = newYard(t)
	y.onCode, y.left = nil, 0
	_, errs, code = y.add("win-2", windowsJobs...)
	see(t, errs, "win-2 is not tested, so it stays closed.")
	if unseen(t, errs, "is open"); code != codeAway {
		t.Errorf("exit code %d", code)
	}
	y.shut("win-2")
}

// Nobody has used the line, because the agent from before has come back. After the test it lets no other computer in.
func TestALineEndsBeforeTheMachineOpens(t *testing.T) {
	y := newYard(t)
	y.onEnd = func(y *yard) string {
		if y.marks() == nil {
			t.Error("the machine opens while its line is good")
		}
		return ""
	}
	if _, errs, code := y.add("win-2", windowsJobs...); code != codeOK || !y.isOpen("win-2") {
		t.Errorf("exit code %d\n%s", code, errs)
	}
	for why, says := range map[string]string{
		"":                               "the key of win-2 has changed since the test began: another computer may have used the line. win-2 stays closed. Type dmc agent add win-2 again",
		"the door is of another version": "win-2 stays closed: the door says: the door is of another version. Type dmc agent add win-2 again",
	} {
		y := newYard(t)
		y.onEnd = func(y *yard) string {
			y.join("win-2") // another one was faster
			return why
		}
		_, errs, code := y.add("win-2", windowsJobs...)
		see(t, errs, "jobs start on the drive C:", says)
		if unseen(t, errs, "is open"); code != codeAway {
			t.Errorf("exit code %d", code)
		}
		y.shut("win-2")
	}
}

// The mark goes, and the controller reads that with its next tick: nobody hears before that how it is.
func TestTheControllerIsSlowerThanTheMark(t *testing.T) {
	y := newYard(t)
	y.tick = 60 * time.Millisecond
	if _, errs, code := y.add("win-2", windowsJobs...); code != codeOK || !strings.Contains(errs, "is open for jobs") {
		t.Errorf("exit code %d\n%s", code, errs)
	}
	// Another run makes a new line in that moment: it is not open, and does not become so by waiting.
	y = newYard(t)
	y.onLook = func(y *yard) {
		if y.passed["win-2"] != (time.Time{}) && len(y.marks()) == 0 {
			y.write("machines.d/.win-2.add", "{}\n")
		}
	}
	_, errs, code := y.add("win-2", windowsJobs...)
	see(t, errs, "win-2 works, but it is closed again: somebody can have made a new line for it meanwhile. dmc agent add win-2 goes on with it.")
	if unseen(t, errs, "is open"); code != codeAway {
		t.Errorf("exit code %d", code)
	}
}

// Behind another entry for ssh there can be another computer, and a test of that one says nothing about the one that has joined.
func TestSSHLeadsToAnotherComputer(t *testing.T) {
	for _, other := range []string{"hostname 192.0.2.7\n", "hostname win-2\nproxycommand /opt/dmc connect win-3\n", ""} {
		y := newYard(t)
		y.other, y.stays = other, true
		out, errs, code := y.add("win-2", windowsJobs...)
		see(t, errs, map[bool]string{true: "I have added it myself", false: "press Enter:"}[other == ""], "ssh win-2 still does not go through dmc connect win-2, so win-2 is not tested. win-2 stays closed. Change ", " as it is shown above, then type dmc agent add win-2 again.")
		see(t, out, "ProxyCommand ")
		if unseen(t, errs, "is open", "fingerprint"); code != codeAway || y.happened() != "restart, code" {
			t.Errorf("exit code %d, %s", code, y.happened())
		}
		y.shut("win-2")
	}
}

// Somebody joins between two looks of this command. Nothing is taken for the answer to its own line, and what is tested is what is there then.
func TestSomebodyJoinsBeforeItsLineIsMade(t *testing.T) {
	y := newYard(t)
	y.add("win-2", windowsJobs...)
	y.onCode, y.left = nil, 0
	_, errs, code := y.addWith(context.Background(), "win-2", &answers{lines: []string{"y", "", ""}, before: map[int]func(){1: func() { y.join("win-2") }}})
	see(t, errs, "win-2 has not joined, and the line is no longer good.")
	if unseen(t, errs, "Joined"); code != codeAway {
		t.Errorf("exit code %d", code)
	}

	y = newYard(t)
	once := true
	y.eachStep(func(what string) {
		if what == "to the other half: sshd" && once {
			once = false
			y.mu.Lock()
			y.join("win-2")
			y.mu.Unlock()
		}
	})
	if _, errs, code := y.add("win-2", windowsJobs...); code != codeOK || !y.isOpen("win-2") || !y.passed["win-2"].Equal(y.key("win-2")) {
		t.Errorf("exit code %d\n%s", code, errs)
	}
}

// The one who has joined is taken out while the machine is set up.
func TestTheKeyGoesBeforeTheTest(t *testing.T) {
	y := newYard(t)
	y.sshd = func() string {
		delete(y.joined, "win-2")
		return ""
	}
	_, errs, code := y.add("win-2", windowsJobs...)
	see(t, errs, "win-2 has no key at the door any more: somebody has removed it meanwhile. win-2 stays closed.")
	if code != codeAway || y.happened() != "restart, code" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
}

// Ctrl+C while the other half works: the machine is closed, or open, and nothing else is begun.
func TestCtrlCDuringASmallChange(t *testing.T) {
	cut := func(y *yard, want string) context.Context {
		ctx, stop := context.WithCancel(context.Background())
		y.eachStep(func(what string) {
			y.mu.Lock()
			defer y.mu.Unlock()
			if what == want && (want != "to the door: "+door.AskEnd || y.codes > 0) {
				stop()
			}
		})
		return ctx
	}
	y := newYard(t)
	y.add("win-2", windowsJobs...)
	out, _, code := y.addWith(cut(y, "to the door: "+door.AskCode), "win-2", strings.NewReader("y\n\n\n"))
	if code != codeStopped || out != "" { // a line that nobody waits for would be good for a quarter of an hour
		t.Errorf("exit code %d\n%s", code, out)
	}
	y.shut("win-2")

	y = newYard(t)
	_, errs, code := y.addWith(cut(y, "to the door: "+door.AskEnd), "win-2", strings.NewReader(strings.Join(windowsJobs, "\n")+"\n"))
	if code != codeStopped || !y.isOpen("win-2") || len(y.marks()) > 0 {
		t.Errorf("exit code %d, open %v, marks %q\n%s", code, y.isOpen("win-2"), y.marks(), errs)
	}

	y = newYard(t)
	y.add("win-2", windowsJobs...)
	errs, code = y.removeWith(cut(y, "to the door: "+door.AskRemove), "win-2", "")
	see(t, errs, "win-2 stays closed. dmc agent add win-2 opens it again.", "Stopped.")
	if code != codeStopped || y.happened() != "unpin" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
	y.shut("win-2")
}

// While one dmc agent add waits at a question, another one adds the same machine.
func TestTheSameNameTwice(t *testing.T) {
	does := func(y *yard, q site.Ask) {
		y.Helper()
		q.Machine = "win-2"
		if a := y.site.Answer(context.Background(), q); !a.OK {
			y.Fatalf("%s: %s", q.Want, a.Why)
		}
	}
	plan := func(jobs bool) *conf.Plan {
		p := conf.Propose("win-2", view.KindWindows)
		p.ID, p.Jobs = "m5", jobs
		if jobs {
			p.Projects = []string{"shop"}
		}
		return &p
	}
	t.Run("it is only measured, and works", func(t *testing.T) {
		y := newYard(t)
		_, errs, code := y.addWith(context.Background(), "win-2", &answers{lines: windowsJobs, before: map[int]func(){6: func() {
			does(y, site.Ask{Want: site.Put, New: true, Plan: plan(false)})
			y.join("win-2")
		}}})
		see(t, errs, "Create it? [y/N]", "win-2 is there already: somebody has changed that meanwhile")
		if code != codeAway || strings.Contains(y.file("win-2.toml"), "runner") || y.happened() != "restart" || len(y.marks()) > 0 {
			t.Errorf("exit code %d, %s, marks %q\n%s", code, y.happened(), y.marks(), y.file("win-2.toml"))
		}
	})
	t.Run("it is for jobs, and has a new key", func(t *testing.T) {
		y := newYard(t)
		y.join("win-2") // one from before
		y.addWith(context.Background(), "win-2", &answers{lines: windowsJobs, before: map[int]func(){6: func() {
			does(y, site.Ask{Want: site.Unpin, New: true})
			does(y, site.Ask{Want: site.Put, New: true, Plan: plan(true)})
			y.join("win-2")
		}}})
		if y.happened() != "unpin, restart" || y.joined["win-2"] == nil {
			t.Errorf("%s, the door knows %v", y.happened(), y.joined)
		}
		y.shut("win-2")
	})
	t.Run("it was only measured, and has got its runner", func(t *testing.T) {
		y := newYard(t)
		y.measured("win-2")
		_, errs, code := y.addWith(context.Background(), "win-2", &answers{lines: []string{"1", "", "shop", "1", "y", "", ""}, before: map[int]func(){4: func() {
			does(y, site.Ask{Want: site.Put, Plan: plan(true)})
		}}})
		see(t, errs, "win-2 has the runner win-2 already: somebody has changed that meanwhile")
		if code != codeAway || y.happened() != "restart" {
			t.Errorf("exit code %d, %s", code, y.happened())
		}
		y.shut("win-2")
	})
	t.Run("it shall take no jobs after all", func(t *testing.T) {
		y := newYard(t)
		y.measured("win-2")
		y.write("machines.d/.win-2.add", "{}\n")
		_, errs, code := y.addWith(context.Background(), "win-2", &answers{lines: []string{"2", "n"}, before: map[int]func(){0: func() {
			does(y, site.Ask{Want: site.Put, Plan: plan(true)})
		}}})
		see(t, errs, "win-2 is not tested, so it stays closed")
		if code != codeAway {
			t.Errorf("exit code %d", code)
		}
		y.shut("win-2")
	})
}

// The one who uses a line can be another computer than the one that had the name before.
func TestALineIsOnlyForAMachineThatIsClosed(t *testing.T) {
	const byHand = "[node.linux-2]\nkind = \"linux\"\nreserve = { cpu = 2, ram = 2 }\n[runner.linux-2]\nnode = \"linux-2\"\nlabels = [\"linux\", \"docker\"]\nssh = \"linux-2\"\n"
	start := func(t *testing.T) *yard {
		y := newYard(t)
		y.write("machines.d/two.toml", byHand+"[node.linux-3]\nkind = \"linux\"\nreserve = { cpu = 2, ram = 2 }\n")
		y.Restart(context.Background())
		y.join("linux-2")
		y.onCode = func(y *yard) { y.join("linux-2") }
		y.tested("linux-2")
		return y
	}
	t.Run("its key was forgotten, and its file stays", func(t *testing.T) {
		y := start(t)
		if errs, code := y.removeWith(context.Background(), "linux-2", "y\n"); code != codeAway || y.joined["linux-2"] != nil {
			t.Fatalf("exit code %d\n%s", code, errs)
		}
		_, errs, code := y.add("linux-2", "", "2")
		see(t, errs, "It works once", "Joined", "linux-2 stays closed.")
		if code != codeAway || y.happened() != "code, sign in, start" {
			t.Errorf("exit code %d, %s", code, y.happened())
		}
		y.shut("linux-2")
	})
	t.Run("it has a key, and is not connected", func(t *testing.T) {
		y := start(t)
		y.sshd = func() string {
			if y.joined["linux-2"].Reports == 0 {
				return "linux-2 is not connected"
			}
			return ""
		}
		y.joined["linux-2"].Reports, y.joined["linux-2"].Stands = 0, false
		y.add("linux-2", "", "2")
		y.shut("linux-2")
	})
	t.Run("the owner has paused it", func(t *testing.T) {
		y := start(t)
		delete(y.joined, "linux-2")
		y.paused["linux-2"] = time.Time{}
		y.start = func() (string, error) { return "/home", nil }
		_, errs, code := y.add("linux-2", "", "2")
		see(t, errs, "linux-2 works, but it stays paused: you have done that yourself")
		if code != codeOK || y.happened() != "code, sign in, start" || !y.isPaused("linux-2") || len(y.marks()) > 0 {
			t.Errorf("exit code %d, %s, marks %q", code, y.happened(), y.marks())
		}
	})
	t.Run("the controller is older than the marks", func(t *testing.T) {
		y := start(t)
		y.older = true
		_, errs, code := y.add("linux-2", "y", "", "2")
		see(t, errs, "the controller did not close linux-2 within", "it does not say that the machine is untested")
		if code != codeAway || y.codes > 0 || len(y.marks()) > 0 || !y.isOpen("linux-2") {
			t.Errorf("exit code %d, %d codes, marks %q", code, y.codes, y.marks())
		}
	})
}

// The controller answers, and does not know the machine: that does not pass by waiting.
func TestTheControllerDoesNotKnowTheMachine(t *testing.T) {
	const says = "it does not have win-2 of machines.d/win-2.toml yet. win-2 takes no new job until dmc agent add opens it. Restart the controller on its machine: systemctl --user restart"
	y := newYard(t)
	y.onCode = func(y *yard) { y.join("win-2"); y.lost = "win-2" }
	_, errs, code := y.add("win-2", windowsJobs...)
	see(t, errs, "Joined", says)
	if code != codeAway {
		t.Errorf("exit code %d", code)
	}
	// And at the end.
	y = newYard(t)
	y.start = func() (string, error) { y.lost = "win-2"; return "C:", nil }
	_, errs, code = y.add("win-2", windowsJobs...)
	see(t, errs, "works, as anna; jobs start on the drive C:", says)
	if unseen(t, errs, "is open"); code != codeAway {
		t.Errorf("exit code %d", code)
	}
}

// The key could not be forgotten, so that computer still has its way in: nothing else is done.
func TestAKeyThatStays(t *testing.T) {
	y := newYard(t)
	y.join("win-2")
	y.keeps = "the list of the keys cannot be written"
	_, errs, code := y.add("win-2", windowsJobs...)
	see(t, errs, "the door says: the list of the keys cannot be written")
	if code != codeAway || y.happened() != "unpin" || y.file("win-2.toml") != "" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
	y = newYard(t)
	y.add("win-2", windowsJobs...)
	y.keeps = "the list of the keys cannot be written"
	errs, code = y.removeWith(context.Background(), "win-2", "")
	see(t, errs, "the door says: the list of the keys cannot be written")
	unseen(t, errs, "is forgotten", "is removed")
	if code != codeAway || y.happened() != "unpin" || y.file("win-2.toml") == "" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
}

// What somebody has written into a file of the controller becomes a part of the configuration of ssh here.
func TestAnAliasThatDoesNotFit(t *testing.T) {
	for _, bad := range []string{"win-2 *", "win-2\nHost *", "*", "win;reboot", "$(reboot)", "-oProxyCommand", "win%h", "", "w\u00edn"} {
		for _, e := range []entry{{alias: bad, machine: "win-2"}, {alias: "win-2", machine: bad}} {
			e.program, e.aliasIn, e.machineIn = "/opt/dmc", "ssh of [runner.a]", "b.toml"
			text, err := e.text()
			if err == nil || !strings.Contains(err.Error(), map[bool]string{true: "the value of ssh of [runner.a]", false: "the name of a machine in b.toml"}[e.alias == bad]) {
				t.Errorf("%q: %v\n%s", bad, err, text)
			}
		}
	}
	for _, good := range []string{"win-2", "Big-Box", "lab_1.example"} {
		if _, err := (entry{alias: good, machine: good, program: "/opt/dmc"}).text(); err != nil {
			t.Error(err)
		}
	}
	y := newYard(t)
	y.measured("win-2")
	y.write("machines.d/jobs.toml", "[runner.big]\nnode = \"win-2\"\nlabels = [\"windows\"]\nssh = \"win-2 *\"\n")
	y.Restart(context.Background())
	out, errs, code := y.add("win-2", "n", "", "2")
	see(t, errs, `"win-2 *", the value of ssh of [runner.big] in ~/.config/dmc/machines.d/jobs.toml, does not fit into a configuration of ssh: only letters, digits, dot, - and _ do. Change it there, then type dmc agent add win-2 again`)
	if code == codeOK || out != "" {
		t.Errorf("exit code %d\n%s", code, out)
	}
}

// He gives the machine another name, as he is told, while a job is there under the one from before.
func TestANameThatDoesNotFit(t *testing.T) {
	y := newYard(t)
	const runner = "[runner.big]\nnode = \"NAME\"\nlabels = [\"windows\"]\nssh = \"win-2\"\n"
	text := func(name string) string {
		return strings.ReplaceAll("[node.\"NAME\"]\nkind = \"windows\"\nreserve = { cpu = 2, ram = 10, commit = 10 }\n"+runner, "NAME", name)
	}
	y.write("machines.d/lab.toml", text("win 2"))
	y.Restart(context.Background())
	y.join("win 2")
	_, errs, code := y.add("win 2", "n", "", "")
	see(t, errs, `"win 2", the name of a machine in ~/.config/dmc/machines.d/lab.toml, does not fit into a configuration of ssh: only letters, digits, dot, - and _ do. Change it there, then type dmc agent add with the new name: it says when to restart the controller`+"\n")
	if code == codeOK {
		t.Errorf("exit code %d", code)
	}

	y.jobs = []view.Job{{ID: "j7", Name: "build", Project: "shop", Machine: "win 2", Phase: view.PhaseRunning}}
	y.write("machines.d/lab.toml", text("win-2"))
	_, errs, code = y.add("win-2")
	see(t, errs, "Do not restart the controller yet: j7 has a seat on win 2, which the files do not have")
	unseen(t, errs, "systemctl")
	if code != codeAway || !slices.Contains(y.marks(), ".win-2.add") {
		t.Errorf("exit code %d, marks %q", code, y.marks())
	}
	y.jobs = nil
	_, errs, _ = y.add("win-2")
	see(t, errs, "win-2 takes no new job until dmc agent add opens it. Restart the controller on its machine: systemctl --user restart dmc-controller.service.")
}

// ssh shows the fingerprint of a new machine, and a person compares it: also when his configuration says that ssh shall take any.
func TestTheSignInAsksAboutTheFingerprint(t *testing.T) {
	if _, err := link.SSH(); err != nil {
		t.Skip(err)
	}
	cmd, err := trySignIn(context.Background(), "win-2")
	if err != nil {
		t.Fatal(err)
	}
	if text := strings.Join(cmd.Args[1:], " ") + "\n"; !strings.Contains(text, "-o StrictHostKeyChecking=ask ") || !strings.Contains(text, "-o PreferredAuthentications=publickey ") || !strings.HasSuffix(text, " -- win-2 whoami\n") {
		t.Errorf("ssh is told %s", text)
	}
}

func TestTheOtherHalfIsNewer(t *testing.T) {
	y := newYard(t)
	openSite = func(context.Context, conf.Link) (io.ReadWriteCloser, error) {
		ours, theirs := net.Pipe()
		go func() {
			defer theirs.Close()
			bufio.NewReader(theirs).ReadString('\n')
			io.WriteString(theirs, "{\"there\":2,\"ok\":true,\"look\":{\"machine\":\"win-2\"}}\n")
		}()
		return ours, nil
	}
	out, errs, code := y.add("win-2", windowsJobs...)
	see(t, errs, "the dmc on the controller is newer than this one. Update dmc here")
	unseen(t, errs, "What system")
	if code != codeAway || out != "" {
		t.Errorf("exit code %d, %s", code, out)
	}
}

// ssh ends with 255 when the network is away. That passes, and other codes do not.
func TestWaitingGoesOnWithoutTheNetwork(t *testing.T) {
	var e bytes.Buffer
	a := &adding{talk: newTalk(streams{strings.NewReader(""), io.Discard, &e})}
	for code, more := range map[int]bool{255: true, codeAway: true, 127: false, codeWrong: false} {
		n := 0
		err := a.wait(context.Background(), time.Millisecond, func() (bool, error) {
			if n++; n < 3 {
				return false, &failure{code, errors.New("no route")}
			}
			return true, nil
		})
		if (err == nil) != more || (n == 3) != more {
			t.Errorf("code %d: %d looks, %v", code, n, err)
		}
	}
}
