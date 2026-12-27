package e2e

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// most is more than half of linux-1: two of them never fit.
const most = "--runner linux-1 --cpus 40 --mem 8g"

// extend adds limits of time to the configuration, which ends with its part [times].
func (d *desk) extend(times string) {
	d.Helper()
	d.write("cluster.toml", machines+times)
}

// find is one job as dmc job shows it to programs.
func (d *desk) find(id string) view.Job {
	d.Helper()
	out, errs, _ := d.run("job", id, "--json") // the code says whether it is lost
	if out == "" {
		d.Fatalf("dmc job %s: %s", id, errs)
	}
	return *decode(d.T, out).Job
}

// ended waits until a job has ended.
func (d *desk) ended(id, result string) {
	d.Helper()
	d.until(id+" ends as "+result, func() string {
		if j := d.find(id); j.Phase != view.PhaseEnded || j.Result != result {
			return fmt.Sprintf("phase %s, result %q, parts %v", j.Phase, j.Result, j.Parts)
		}
		return ""
	})
}

// phase waits until a job is in this phase.
func (d *desk) phase(id, phase string) {
	d.Helper()
	d.until(id+" is "+phase, func() string {
		if j := d.find(id); j.Phase != phase {
			return "it is " + j.Phase + " " + j.Result
		}
		return ""
	})
}

// Ask, wait, run, give back: two jobs of which only one fits.
func TestAJob(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.controller()
	d.fleet()

	first := d.job("first", most)
	env := d.begins("first")
	for name, want := range map[string]string{"JOB": "j1", "RUNNER": "linux-1", "MACHINE": "linux-1", "CPUS": "40", "MEM": "8g", "PREFIX": "shop-j1", "LABEL": "dmc.job=j1"} {
		if env["DMC_"+name] != want {
			t.Errorf("DMC_%s is %q, want %q", name, env["DMC_"+name], want)
		}
	}
	second := d.job("second", most)
	if id := second.id(); id != "j2" {
		t.Errorf("the second job is %s", id)
	}
	d.until("the one who waits hears why", func() string {
		if s := second.text(); strings.Contains(s, "place 1 of 1") && strings.Contains(s, "after j1 ends") {
			return ""
		}
		return "it has said: " + second.text()
	})
	if w := d.queue().Waiting; len(w) != 1 || len(w[0].Choices) != 1 || !slices.Equal(slices.Concat(w[0].Choices[0].After...), []string{"j1"}) {
		t.Errorf("the queue is %+v", w)
	}
	if _, yes := d.began("second"); yes {
		t.Error("both work at the same time")
	}

	d.end("first", 7)
	first.ends(7, "started=yes state=released exit=7 code=0 asked=40/8g")
	if out := strings.ReplaceAll(first.out.String(), "\r\n", "\n"); !strings.HasPrefix(out, "JOB=j1\nthe work is done\nDMC_RESULT id=j1 ") || strings.Count(out, "\n") != 3 {
		t.Errorf("stdout is %q", out)
	}
	if env := d.begins("second"); env["DMC_JOB"] != "j2" {
		t.Errorf("the second job works as %s", env["DMC_JOB"])
	}
	d.end("second", 0)
	second.ends(0, "started=yes state=released exit=0 code=0")
	d.ended("j1", view.ResultFailed)
	d.ended("j2", view.ResultFinished)
	if a := d.queue(); len(a.Running)+len(a.Waiting) != 0 || a.Machines[2].Held != (view.Level{}) {
		t.Errorf("something is left: %+v", a)
	}
}

// Two commands ask in the same moment for a place that only one can have.
func TestTwoForOnePlace(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.controller()
	d.fleet()
	jobs := map[string]*process{"left": d.job("left", most), "right": d.job("right", most)}
	for _, p := range jobs {
		p.id()
	}
	for len(jobs) > 0 {
		now := ""
		d.until("one of them works", func() string {
			for label := range jobs {
				if _, yes := d.began(label); yes {
					now = label
					return ""
				}
			}
			return fmt.Sprint(jobs)
		})
		if len(jobs) == 2 {
			time.Sleep(time.Second) // several rounds and ticks: the other one has every chance to begin too soon
			_, left := d.began("left")
			_, right := d.began("right")
			if a := d.queue(); left && right || len(a.Running) != 1 || len(a.Waiting) != 1 {
				t.Fatalf("left works: %v, right works: %v, running %+v", left, right, a.Running)
			}
		}
		d.end(now, 0)
		jobs[now].ends(0, "started=yes state=released exit=0 code=0")
		delete(jobs, now)
	}
}

// The controller is killed while one job works and another one waits. Neither of them notices more than a pause.
func TestTheControllerDies(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	first := d.controller()
	d.fleet()
	works := d.job("works", most)
	d.begins("works") // before the other one asks: both at once could come in any order
	waits := d.job("waits", most)
	seat, ticket := works.id(), waits.id()

	first.kill()
	time.Sleep(time.Second) // both have asked meanwhile, and nobody was there
	d.controller()
	a := d.queue()
	if len(a.Running) != 1 || a.Running[0].ID != seat || len(a.Waiting) != 1 || a.Waiting[0].ID != ticket {
		t.Fatalf("after the restart: running %+v, waiting %+v", a.Running, a.Waiting)
	}
	if _, errs, code := d.run("release", seat); code != 5 {
		t.Errorf("the seat of a command that works is given back: code %d, %s", code, errs)
	}
	d.allOpen()
	d.phase(ticket, view.PhaseQueued) // its command has come back too
	third := d.job("third", most)
	if id := third.id(); id == seat || id == ticket {
		t.Errorf("the ID %s is given twice", id)
	}

	d.end("works", 3)
	works.ends(3, "started=yes state=released exit=3 code=0")
	d.begins("waits")
	if _, yes := d.began("third"); yes {
		t.Error("the third one has overtaken the second")
	}
	d.end("waits", 0)
	waits.ends(0, "started=yes state=released exit=0 code=0")
	d.begins("third")
	d.end("third", 0)
	third.ends(0, "started=yes state=released exit=0 code=0")
}

// The gateway of a command is killed, as when the network or sshd goes: once while the job waits, once while it works, and once more
// in the moment in which the work ends.
func TestTheGatewayDies(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.relayed("relay.toml", "win-1")
	d.controller()
	d.fleet()
	other := d.job("other", most)
	d.begins("other")
	p := d.jobAs("relay.toml", "cut", most)
	id := p.id()
	cut := func(when string) {
		t.Helper()
		d.until("a gateway is there to be cut "+when, func() string {
			if d.cut() == 0 {
				return "there is none"
			}
			return ""
		})
	}
	cut("while it waits")
	d.end("other", 0)
	other.ends(0, "started=yes state=released exit=0 code=0")
	d.begins("cut")
	cut("while it works")
	// The signs come again over the new connection, about a second later, and go on. Until then, and longer after it than a sign may be
	// missing, nobody can take the seat.
	for end := time.Now().Add(9 * time.Second); time.Now().Before(end); time.Sleep(300 * time.Millisecond) {
		if _, errs, code := d.run("release", id); code != 5 {
			t.Fatalf("the seat is given back while the work goes on: code %d, %s", code, errs)
		}
	}
	d.cut()
	d.end("cut", 4)
	p.ends(4, "started=yes state=released exit=4 code=0")
	d.ended(id, view.ResultFailed)
	if j := d.find(id); j.Exit == nil || *j.Exit != 4 {
		t.Errorf("the exit code is lost: %+v", j)
	}
}

// Silence of an agent ends no job. It only closes the machine until it is heard again.
func TestAnAgentIsSilent(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.controller()
	f := d.fleet()
	works := d.job("works", "--runner linux-1 --cpus 4 --mem 2g")
	d.begins("works")

	f.say("linux-1", nil)
	d.until("linux-1 is closed", func() string {
		if m := d.queue().Machines[2]; m.Open || m.Closed.Kind != "silent" {
			return fmt.Sprintf("%+v", m)
		}
		return ""
	})
	waits := d.job("waits", "--runner linux-1 --cpus 4 --mem 2g")
	id := waits.id()
	time.Sleep(3 * time.Second) // the controller also ends the connection of an agent that says nothing
	a := d.queue()
	if _, yes := d.began("waits"); yes || len(a.Running) != 1 || len(a.Waiting) != 1 || a.Running[0].ID == id {
		t.Errorf("running %+v, waiting %+v", a.Running, a.Waiting)
	}
	if !a.Machines[0].Open {
		t.Error("win-1 is closed too")
	}

	f.say("linux-1", linux)
	d.begins("waits")
	for _, one := range []struct {
		label string
		p     *process
	}{{"works", works}, {"waits", waits}} {
		d.end(one.label, 0)
		one.p.ends(0, "started=yes state=released exit=0 code=0")
	}
}

// The virtual machine of WSL restarts: the jobs in it are lost, the one on the Windows around it is not. dmc lets the work of a lost job
// go on, and says at its end what happened.
func TestAMachineRestarts(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.controller()
	f := d.fleet()
	inside, around := d.job("inside", "--runner wsl --cpus 2 --mem 2g"), d.job("around", "--runner win-1 --cpus 2 --mem 2g")
	if env := d.begins("inside"); env["DMC_MACHINE"] != "local" {
		t.Errorf("on the same computer DMC_MACHINE is %q", env["DMC_MACHINE"])
	}
	d.begins("around")
	id := inside.id()

	f.say("win-1", func() wire.Report {
		r := windows()
		r.Readings[1].Boot = "decaf"
		return r
	})
	d.until("the command hears of it", func() string {
		if strings.Contains(inside.text(), "The work goes on without a seat") {
			return ""
		}
		return "it has said: " + inside.text()
	})
	if out, errs, code := d.run("wait", id); code != 76 {
		t.Errorf("dmc wait: code %d\n%s%s", code, out, errs)
	}
	if out, _, code := d.run("job", id); code != 76 || !strings.Contains(out, "win-1/wsl") {
		t.Errorf("dmc job: code %d\n%s", code, out)
	}
	step := d.startAs("client.toml", append([]string{"run", "--lease", id}, d.work("step")...)...)
	step.ends(125, "started=no state=lost exit=none code=76")

	d.end("inside", 0)
	inside.ends(0, "started=yes state=lost exit=0 code=0")
	d.end("around", 0)
	around.ends(0, "started=yes state=released exit=0 code=0")
	if j := d.find(id); j.Lost != "win-1/wsl" || j.Result != view.ResultLost {
		t.Errorf("%+v", j)
	}
	if m := d.queue().Machines[1]; m.Restarts != 1 || m.Open {
		t.Errorf("right after the restart: %+v", m)
	}
}

// A dmc run inside the work of another one works in the same seat, also through a program between them.
func TestARunInsideARun(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.controller()
	d.fleet()
	inner := func(label, cpus string) []string {
		return append([]string{"--", dmc, "run", "--project", "shop", "--name", label, "--desc", "Inside", "--cpus", cpus, "--mem", "1g"}, d.work(label)...)
	}
	outer := []string{"run", "--project", "shop", "--name", "outer", "--desc", "Outside", "--cpus", "4", "--mem", "2g"}

	p := d.start(append(outer, inner("inner", "2")...)...)
	if env := d.begins("inner"); env["DMC_JOB"] != p.id() || env["DMC_CPUS"] != "4" {
		t.Errorf("the inner work has %v", env)
	}
	if a := d.queue(); len(a.Running) != 1 || len(a.Waiting) != 0 {
		t.Errorf("running %+v, waiting %+v", a.Running, a.Waiting)
	}
	d.end("inner", 6)
	p.ends(6, "started=yes state=released exit=6 code=0")
	if out := p.out.String(); strings.Count(out, "DMC_RESULT id=j1 started=yes state=released exit=6 code=0") != 2 || strings.Count(out, "JOB=") != 1 {
		t.Errorf("stdout is\n%s", out)
	}

	p = d.start(append(outer, inner("greedy", "5")...)...)
	p.ends(125, "started=yes state=released exit=125 code=0")
	if out := p.out.String(); !strings.Contains(out, "started=no state=refused exit=none code=2") || !strings.Contains(p.text(), "asks for 5") {
		t.Errorf("more than the seat has:\n%s%s", out, p.text())
	}
}

// A dmc lease inside the work of a dmc run is refused: it could wait for ever for the seat that it is in.
func TestALeaseInsideARun(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.controller()
	d.fleet()
	p := d.start("run", "--project", "shop", "--name", "outer", "--desc", "Outside", "--cpus", "4", "--mem", "2g", "--",
		dmc, "lease", "--project", "shop", "--name", "inner", "--desc", "Inside", "--cpus", "1", "--mem", "1g")
	p.ends(2, "started=yes state=released exit=2 code=0")
	if !strings.Contains(p.text(), "dmc run --lease j1 -- <command>") {
		t.Errorf("it does not say how to go on: %s", p.text())
	}
	d.do("job j2", 4) // there is no second job
}

// What stands behind -- and what comes over stdin reaches the work as it was given.
func TestWhatTheWorkGets(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.controller()
	d.fleet()
	args := []string{" two words ", "", `a "b" c`, `back\slash\`, "%PATH%", "$HOME *", "--name", "a\tb"}
	d.end("gets", 0)
	ctx, stop := context.WithTimeout(context.Background(), 25*time.Second)
	defer stop()
	cmd := d.command(ctx, "client.toml", append([]string{"run", "--project", "shop", "--name", "gets", "--desc", "x", "--cpus", "1", "--mem", "1g"}, d.work("gets", args...)...)...)
	cmd.Stdin = strings.NewReader("a line\nand no end")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	env := d.begins("gets")
	if want := fmt.Sprintf("%q", args); env["args"] != want {
		t.Errorf("the arguments are\n%s\nwant\n%s", env["args"], want)
	}
	if env["stdin"] != "a line\nand no end" {
		t.Errorf("stdin is %q", env["stdin"])
	}
}

// A command loses its way to the controller while it waits. Another one takes its place, does the work, and is gone too. The first
// one comes back and finds a seat in which nobody is: it must not do the work a second time.
func TestAReplacedCommandComesBack(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.relayed("relay.toml", "win-1")
	d.controller()
	d.fleet()
	works := d.job("works", most)
	d.begins("works")
	older := d.jobAs("relay.toml", "older", most)
	id := older.id()
	d.write(shut, "")
	d.until("the older command is cut off", func() string {
		if d.cut() == 0 {
			return "it has no gateway"
		}
		return ""
	})
	newer := d.start(append([]string{"run", "--ticket", id}, d.work("newer")...)...)
	d.until("the newer command waits", func() string {
		if strings.Contains(newer.text(), "place 1 of 1") {
			return ""
		}
		return "it has said: " + newer.text()
	})
	d.end("works", 0)
	works.ends(0, "started=yes state=released exit=0 code=0")
	d.begins("newer")
	newer.kill()
	d.until("nobody is in the seat", func() string {
		if d.find(id).Command {
			return "the newer command still counts"
		}
		return ""
	})
	if err := os.Remove(filepath.Join(d.dir, shut)); err != nil {
		t.Fatal(err)
	}
	older.ends(125, "started=no state=queued exit=none code=75")
	if _, yes := d.began("older"); yes {
		t.Error("the work was done twice")
	}
	if j := d.find(id); j.Phase != view.PhaseRunning {
		t.Errorf("the seat of the work that goes on: %+v", j)
	}
}

// A command whose --wait is over leaves: the room that comes free a moment later goes to the next job, not to a seat for nobody.
func TestTheWaitIsOver(t *testing.T) {
	t.Parallel()
	for _, line := range []string{"lease --wait 0", "run --wait 1s"} {
		name, _, _ := strings.Cut(line, " ")
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := newDesk(t)
			d.extend("grace = \"2s\"\n")
			d.controller()
			d.fleet()
			works := d.job("works", most)
			d.begins("works")
			code := 75
			line += " --project shop --name gone --desc x " + most
			if name == "run" {
				code, line = 125, line+" -- "+dmc+" version"
			}
			id := d.do(line, code, "keeps its place")
			d.end("works", 0) // the sign of the one that has gone is still fresh
			works.ends(0, "started=yes state=released exit=0 code=0")
			next := d.job("next", most)
			d.begins("next")
			if j := d.find(id); j.Phase != view.PhaseParked || !j.Granted.IsZero() {
				t.Errorf("the job that nobody waits for: %+v", j)
			}
			d.end("next", 0)
			next.ends(0, "started=yes state=released exit=0 code=0")
		})
	}
}

// The time of --wait ends while an agent still looks for older containers. The controller has told the command nothing yet, and with
// the usual beat the command has not asked since the room came free: the seat is there all the same.
func TestTheWaitEndsDuringALook(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"lease", "run"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := newDesk(t)
			d.write("cluster.toml", regexp.MustCompile(`(?m)^(beat|answer|late|stale|holder_lost) .*\n`).ReplaceAllString(machines, ""))
			d.controller()
			f := d.fleet()
			f.mu.Lock()
			f.looks = func() { time.Sleep(5 * time.Second) } // longer than --wait, however late the room comes
			f.mu.Unlock()
			works := d.job("works", most)
			d.begins("works")
			line := name + " --wait 4s --project shop --name looked --desc x --compose-project shop-e2e " + most
			if name == "run" {
				line += " -- " + dmc + " version"
			}
			p := d.start(strings.Fields(line)...)
			id := p.id()
			d.end("works", 0)
			works.ends(0, "started=yes state=released exit=0 code=0")
			if name == "run" {
				p.ends(0, "id="+id+" started=yes state=released exit=0 code=0")
				return
			}
			if code := p.code(); code != 0 || !strings.Contains(p.out.String(), "MACHINE=linux-1") {
				t.Errorf("exit code %d, %s%s", code, p.out.String(), p.text())
			}
			if j := d.find(id); j.Phase != view.PhaseGranted {
				t.Errorf("the seat is %s %s", j.Phase, j.Result)
			}
		})
	}
}

// Commands that are killed: a ticket keeps its place and is parked, a seat without work that can be seen ends after a while. And
// what a second command for the same ticket does.
func TestCommandsThatGo(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.extend("grace = \"1s\"\nidle = \"2s\"\n")
	d.controller()
	d.fleet()
	works := d.job("works", most)
	d.begins("works") // before the other one asks: both at once could come in any order
	waits := d.job("waits", most)
	seat, ticket := works.id(), waits.id()

	waits.kill()
	d.phase(ticket, view.PhaseParked)
	again := func(label string) *process {
		return d.start(append([]string{"run", "--ticket", ticket}, d.work(label)...)...)
	}
	older := again("older")
	d.phase(ticket, view.PhaseQueued)
	newer := again("newer")
	older.ends(125, "started=no state=queued exit=none code=75")

	works.kill()
	d.ended(seat, view.ResultIdle)
	d.begins("newer")
	again("late").ends(125, "started=no state=refused exit=none code=5")
	d.end("newer", 0)
	newer.ends(0, "started=yes state=released exit=0 code=0")
	if _, yes := d.began("older"); yes {
		t.Error("two commands did the work of one ticket")
	}
}

// Work with a fixed name: an agent looks first for what had the name before, and the seat stays until nothing of the job is seen.
func TestWorkThatIsSeen(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.controller()
	f := d.fleet()
	looked := make(chan bool, 10)
	f.mu.Lock()
	f.looks = func() {
		time.Sleep(time.Second) // more than enough for a work that does not wait for the answer
		_, yes := d.began("e2e")
		looked <- yes
	}
	f.mu.Unlock()
	p := d.job("e2e", "--runner linux-1 --cpus 4 --mem 2g --compose-project shop-e2e")
	d.begins("e2e")
	id := p.id()
	select {
	case early := <-looked:
		if early {
			t.Error("the work began before the agent had said which containers are older")
		}
	default:
		t.Error("the work began, and no agent has looked for older containers")
	}
	f.say("linux-1", func() wire.Report {
		r := linux()
		use := view.Amount{CPU: 3500, Mem: 1 << 30}
		r.Works = []wire.Work{{ID: id, Use: use, Parts: []view.Part{{Kind: "container", Name: "shop-e2e-db-1", Use: use}}}}
		return r
	})
	d.until("the use of the job is measured", func() string {
		if j := d.find(id); j.Peak == nil || j.Peak.CPU != 3500 {
			return fmt.Sprintf("%+v", j)
		}
		return ""
	})
	time.Sleep(time.Second) // the next sign of the command brings the highest use
	d.end("e2e", 0)
	p.ends(0, "started=yes state=released exit=0 code=0 asked=4/2g peak=3.5/1.0g")
	if j := d.find(id); j.Phase != view.PhaseClosing || len(j.Parts) != 1 {
		t.Errorf("while its container runs: %+v", j)
	}
	if out, _, code := d.run("release", id); code != 0 {
		t.Errorf("dmc release of a seat that closes: code %d, %s", code, out)
	}
	f.say("linux-1", linux)
	d.ended(id, view.ResultFinished)
}

func (p *process) terminate() {
	p.d.Helper()
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		p.d.Fatal(err)
	}
}

// A service manager, a script or a closed window ends dmc run with a signal. Windows has none that another program could send.
func TestSignals(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no SIGTERM")
	}
	t.Parallel()
	d := newDesk(t)
	d.controller()
	d.fleet()
	works := d.job("works", most)
	d.begins("works") // before the other one asks: both at once could come in any order
	waits := d.job("waits", most)
	ticket := waits.id()
	waits.terminate()
	waits.ends(125, "started=no state=queued exit=none code=75")
	if j := d.find(ticket); j.Phase != view.PhaseQueued || j.Command {
		t.Errorf("after the signal: %+v", j)
	}
	works.terminate() // it goes to the work, which does not catch it: 128 + 15
	works.ends(143, "started=yes state=released exit=143 code=0")
}
