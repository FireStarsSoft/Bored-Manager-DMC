package site

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

const (
	onlyNode  = "[node.linux-9]\nkind = \"linux\"\nreserve = { cpu = 1, ram = 1 }\n"
	itsRunner = "[runner.linux-9]\nnode = \"linux-9\"\nlabels = [\"linux\"]\n"
)

func with9(t *testing.T, text string) *place {
	p := newPlace(t)
	p.door()
	p.put("machines.d/linux-9.toml", text)
	p.Restart(context.Background())
	p.restarts = 0
	return p
}

// The files and the running controller can say different things about a machine, because somebody changes them by hand. While a line for it is
// good it takes no job, whichever of them has the runner.
func TestARunnerThatSomebodyWrites(t *testing.T) {
	invite, open := Ask{Want: Invite, Machine: "linux-9", Kind: "linux"}, Ask{Want: Open, Machine: "linux-9"}
	p := with9(t, onlyNode)
	a := p.ok(invite)
	p.put("machines.d/linux-9.toml", onlyNode+itsRunner) // as the README says
	p.Restart(context.Background())
	p.refused(open, "linux-9 is not tested, so it stays closed") // nobody has used the line, and it never was open for jobs
	a = p.ok(invite)
	if err := p.join(a.Code); err != nil {
		t.Fatal(err)
	}
	if m := p.machine("linux-9"); m.Open || !m.Untested {
		t.Errorf("another computer has used the line, and there is a runner now: %+v", m)
	}
	if a := p.ask(open); a.OK || a.Back || !strings.Contains(a.Why, "linux-9 is not tested, so it stays closed") {
		t.Errorf("%+v", a)
	}
	if p.ok(p.tested("linux-9", p.ok(Ask{Want: Who, Machine: "linux-9"}).Door.Since)); !p.machine("linux-9").Open {
		t.Error("it is tested, and stays closed")
	}

	// The runner is gone from the file, and the controller has not been restarted.
	p = with9(t, onlyNode+itsRunner)
	a = p.ok(invite)
	p.put("machines.d/linux-9.toml", onlyNode)
	if m := p.machine("linux-9"); m.Open || !m.Untested {
		t.Errorf("with a line: %+v", m)
	}
	if err := p.join(a.Code); err != nil {
		t.Fatal(err)
	}
	p.refused(open, "it still has the runner linux-9 on linux-9, and the files do not", "Restart the controller")
	slow := p.slow
	p.slow = func(*conf.Machines) bool { return true }
	p.refused(open, "the controller does not say what it has of linux-9")
	p.slow = slow
	if p.marked("linux-9") == nil {
		t.Error("the mark is gone")
	}
	p.Restart(context.Background())
	if p.ok(open); p.marked("linux-9") == nil {
		t.Error("it takes no jobs now, but nobody was told who has joined, and the mark is gone")
	}

	// The same when the controller is older: it would leave the machine open.
	p = with9(t, onlyNode+itsRunner)
	p.put("machines.d/linux-9.toml", onlyNode)
	p.old = true
	p.refused(invite, "it does not say that the machine is untested")
}

// Only the one inside has a runner. That closes the machine around it for a new line, so the PC has to test it through that one.
func TestOnlyTheOneInsideHasARunner(t *testing.T) {
	const text = "[node.win-2]\nkind = \"windows\"\nreserve = { cpu = 1, ram = 1, commit = 1 }\n[node.\"win-2/wsl\"]\nkind = \"wsl-vm\"\nparent = \"win-2\"\nreserve = { cpu = 1, ram = 1 }\n" +
		"[runner.wsl]\nnode = \"win-2/wsl\"\nlabels = [\"linux\"]\nssh = \"win-2\"\n"
	p := newPlace(t)
	p.door()
	p.put("machines.d/win-2.toml", text)
	p.Restart(context.Background())
	p.ok(Ask{Want: Invite, Machine: "win-2", Kind: "windows"})
	if m := p.machine("win-2"); !m.Untested {
		t.Errorf("%+v", m)
	}
	k := p.ok(Ask{Want: Look, Machine: "win-2"}).Look
	if r := k.Runner(); r == nil || r.Name != "wsl" || r.SSH != "win-2" {
		t.Errorf("it is tested through %+v", r)
	}
	k.Runners = append(k.Runners, Runner{Name: "own", Machine: "win-2"})
	if r := k.Runner(); r.Name != "wsl" {
		t.Errorf("no test gets to %+v", r)
	}
	k.Runners[1].SSH = "local"
	if r := k.Runner(); r.Name != "wsl" || !k.Afar() {
		t.Errorf("no test gets to %+v", r)
	}
	k.Runners[1].SSH = "win-2"
	if r := k.Runner(); r.Name != "own" {
		t.Errorf("its own runner comes first, and not %+v", r)
	}
	if k.Runners[0].SSH, k.Runners[1].SSH = "", "local"; k.Runner().Name != "own" || k.Afar() {
		t.Errorf("jobs are only typed there: %+v", k.Runner())
	}
	if r := (&Known{Machine: "win-2"}).Runner(); r != nil {
		t.Errorf("%+v", r)
	}
}

// The first restart works and says that it has not, and the second one does nothing: the controller runs with the file that is no longer there.
func TestNobodyKnowsWhichFilesTheControllerHas(t *testing.T) {
	broken := func() []error { return []error{errors.New("systemctl was cut"), errNothing} }
	p := with9(t, onlyNode)
	p.broken = broken()
	a := p.ask(Ask{Want: Put, Machine: "linux-9", Plan: planned("linux-9", "linux", true)})
	if a.OK || a.Back || !strings.Contains(a.Why, "with the files from before it does not answer either") {
		t.Errorf("%+v", a)
	}
	if m := p.machine("linux-9"); m.Open || !m.Untested {
		t.Errorf("nobody has tested it: %+v", m)
	}
	p.refused(Ask{Want: Open, Machine: "linux-9"}, "takes no new job until dmc agent add opens it")

	p = with9(t, onlyNode+itsRunner)
	p.broken = broken()
	if a := p.ask(Ask{Want: Docker, Machine: "linux-9"}); a.OK || a.Back { // or the PC says that there are no container jobs
		t.Errorf("%+v", a)
	}
	p = with9(t, onlyNode+itsRunner)
	p.broken = broken()
	if a := p.ask(Ask{Want: Remove, Machine: "linux-9"}); a.OK || a.Back || p.marked("linux-9") == nil {
		t.Errorf("%+v, the mark is %+v", a, p.marked("linux-9"))
	}
}

// A new line is refused, because the door does not answer. The machine had its mark before that, and keeps it.
func TestARefusedLineOpensNothing(t *testing.T) {
	p := newPlace(t)
	p.ok(Ask{Want: Put, New: true, Machine: "win-2", Plan: planned("win-2", "windows", true)})
	p.refused(Ask{Want: Invite, Machine: "win-2", Kind: "windows"}, "the door does not run on the controller")
	if m := p.machine("win-2"); m.Open || p.marked("win-2") == nil {
		t.Errorf("nobody has tested it: %+v", m)
	}
}

// The door does not answer at the end of a test. What is said of the machine has to be true for one that was open all the time too.
func TestTheDoorDoesNotAnswerAtTheEnd(t *testing.T) {
	open := Ask{Want: Open, Machine: "win-2", Tested: true}
	p := newPlace(t)
	p.put("machines.d/win-2.toml", strings.ReplaceAll(onlyNode+itsRunner, "linux-9", "win-2"))
	p.Restart(context.Background())
	if a := p.ask(open); a.OK || strings.Contains(a.Why, "closed") || !p.machine("win-2").Open {
		t.Errorf("%+v", a)
	}
	p.put("machines.d/.win-2.add", "{}")
	p.refused(open, "win-2 stays closed: ")
}

func TestAPauseThatCannotBeSeen(t *testing.T) {
	remove := Ask{Want: Remove, Machine: "linux-9"}
	without := func(m *conf.Machines) bool { return m.Tree("linux-9") == nil }

	p := with9(t, onlyNode+itsRunner) // one look fails
	p.paused["linux-9"] = time.Time{}
	p.slow, p.dumb = without, 1
	p.refused(remove, "the file of linux-9 is back and the controller runs as before")
	if _, ok := p.paused["linux-9"]; !ok {
		t.Error("the pause of the owner is gone")
	}

	p = with9(t, onlyNode+itsRunner) // all do
	p.paused["linux-9"] = time.Time{}
	p.dumb = 1000
	before := len(p.files())
	if a := p.ask(remove); a.OK || !a.Back || !strings.Contains(a.Why, "the controller does not say whether linux-9 is paused") || !strings.Contains(a.Why, "its file was not changed. Type this again in a minute. When it stays like that: systemctl --user restart") {
		t.Errorf("%+v", a)
	}
	if p.restarts != 0 || len(p.files()) != before {
		t.Errorf("%d restarts, %q", p.restarts, p.files())
	}

	p = with9(t, onlyNode+itsRunner) // there is no controller: this is the way out for a file that is broken
	p.running, p.refuses = nil, func(*conf.Machines) bool { return true }
	p.refused(remove, "with the files from before it does not answer either", "whether linux-9 was paused is not known; dmc pause linux-9 sets it again")
	p.refuses = nil
	p.ok(remove)
}

// The machine has its runner while an older controller is asked, so nobody waits for what it never says.
func TestAnOlderControllerIsNotAskedForLong(t *testing.T) {
	p := newPlace(t)
	p.old, p.Back = true, 10*time.Second
	begun := time.Now()
	a := p.ask(Ask{Want: Put, New: true, Machine: "win-2", Plan: planned("win-2", "windows", true)})
	// It has been restarted twice by then, so one more restart is no advice.
	if a.OK || p.restarts != 2 || !strings.HasSuffix(a.Why, "it does not say that the machine is untested, so it would leave it open. Its dmc can be older than this one. Then the dmc that dmc-controller.service starts has to be updated") {
		t.Errorf("%d restarts, %+v", p.restarts, a)
	}
	if took := time.Since(begun); took > 5*time.Second || p.running.Tree("win-2") != nil {
		t.Errorf("it took %v", took)
	}
}

// Its name cannot be a part of that of a mark.
func TestANameThatCannotBeMarked(t *testing.T) {
	odd := func(text string) string { return strings.ReplaceAll(text, "linux-9", `"lab/7"`) }
	ask := func(want string) Ask { return Ask{Want: want, Machine: "lab/7", Kind: "linux"} }
	p := newPlace(t)
	p.door()
	p.put("machines.d/lab.toml", odd(onlyNode)+"[runner.lab]\nnode = \"lab/7\"\nlabels = [\"linux\"]\n")
	p.Restart(context.Background())
	const byHand = "dmc cannot close it before it takes it out. When no job has a seat there, take it out of machines.d/lab.toml yourself"
	if k := p.ok(ask(Look)).Look; !strings.Contains(k.ByHand, byHand) {
		t.Errorf("%q", k.ByHand)
	}
	p.ok(ask(Unpin))
	p.refused(ask(Remove), byHand)
	const another = "dmc cannot close it while it has a line. Give it another name in machines.d/lab.toml, then type dmc agent add with that name: it says when to restart the controller"
	p.refused(ask(Invite), another)

	// He does that while a job is there under the name from before.
	p.jobs = []view.Job{{ID: "j7", Machine: "lab/7"}}
	p.put("machines.d/lab.toml", onlyNode+itsRunner)
	named := Ask{Want: Agree, Machine: "linux-9"}
	p.refused(named, "linux-9 takes no new job until dmc agent add opens it. Do not restart the controller yet: j7 has a seat on lab/7, which the files do not have")
	p.jobs = nil
	p.refused(named, "linux-9 takes no new job until dmc agent add opens it. Restart the controller on its machine")
	if p.Restart(context.Background()); p.machine("linux-9").Open {
		t.Error("nobody has tested it")
	}

	p.put("machines.d/lab.toml", odd(onlyNode))
	p.Restart(context.Background())
	p.refused(ask(Invite), another) // a runner can come
	p.ok(ask(Unpin))
	p.foreign = true
	if a := p.ask(ask(Remove)); a.OK || !strings.HasSuffix(a.Why, "; the file of lab/7 was not changed") { // it has no mark
		t.Errorf("%+v", a)
	}
	p.foreign = false
	p.ok(ask(Remove))
}

// put gives back the mark from before, whatever that was.
func TestAMarkThatCannotBeRead(t *testing.T) {
	put := Ask{Want: Put, Machine: "linux-9", Plan: planned("linux-9", "linux", true)}
	p := with9(t, onlyNode)
	if err := os.Mkdir(p.path(conf.MarkName("linux-9")), 0o700); err != nil {
		t.Fatal(err)
	}
	if p.refused(put, "nothing was changed"); p.marked("linux-9") == nil {
		t.Error("the mark is gone")
	}

	p = with9(t, onlyNode)
	if err := os.Symlink(p.path("nothing"), p.path(conf.MarkName("linux-9"))); err != nil {
		t.Skip(err)
	}
	p.refuses = func(m *conf.Machines) bool { return len(m.Sched.Runners) > 1 }
	if p.refused(put, "the controller runs as before"); p.marked("linux-9") == nil {
		t.Error("the mark is gone")
	}
}

// Its file is gone, and the controller still runs with the machine.
func TestTheMarkOfAMachineWithoutAFile(t *testing.T) {
	p := with9(t, onlyNode+itsRunner)
	p.put("machines.d/.linux-9.add", "{}")
	os.Remove(p.path("linux-9.toml"))
	if p.refused(Ask{Want: Remove, Machine: "linux-9"}, "the file of linux-9 is gone already"); p.machine("linux-9").Open {
		t.Error("nobody has tested it")
	}
	p.Restart(context.Background())
	if p.ok(Ask{Want: Remove, Machine: "linux-9"}); p.marked("linux-9") != nil {
		t.Error("the mark stays without a machine")
	}
}

func TestAMarkThatLeadsNowhere(t *testing.T) {
	p := with9(t, onlyNode+itsRunner)
	if err := os.Symlink(p.path("nothing"), p.path(conf.MarkName("linux-9"))); err != nil {
		t.Skip(err)
	}
	open := Ask{Want: Open, Machine: "linux-9"}
	p.refused(open, "linux-9 is not tested, so it stays closed")
	if p.ok(p.tested("linux-9", time.Time{})); !p.machine("linux-9").Open {
		t.Error("open says yes, and the machine stays closed")
	}
}
