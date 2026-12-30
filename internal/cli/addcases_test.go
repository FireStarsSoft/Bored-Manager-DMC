package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// isOpen is what the controller says of a machine after its next tick.
func (y *yard) isOpen(name string) bool {
	y.mu.Lock()
	defer y.mu.Unlock()
	y.closedT = time.Time{}
	m := machineOf(y.shown(), name)
	return m != nil && m.Open
}

// pausedUntil returns when the pause of a machine ends. ok: it is paused.
func (y *yard) pausedUntil(name string) (until time.Time, ok bool) {
	y.mu.Lock()
	defer y.mu.Unlock()
	until, ok = y.paused[name]
	return until, ok
}

// measured puts a machine there that is only measured, with an agent at the door.
func (y *yard) measured(name string) {
	y.Helper()
	y.write("machines.d/"+name+".toml", "[node."+name+"]\nid = \"m5\"\nkind = \"windows\"\nreserve = { cpu = 2, ram = 10, commit = 10 }\nmin_disk_gib = 20\n")
	y.Restart(context.Background())
	y.join(name)
}

// The connection breaks after the change has arrived. The other half brings it to its end, so nobody may take it for undone.
func TestTheConnectionBreaksDuringTheChange(t *testing.T) {
	t.Run("a new machine", func(t *testing.T) {
		y := newYard(t)
		y.cut = "put"
		_, errs, code := y.add("win-2", windowsJobs...)
		y.halves.Wait()
		see(t, errs, "it is not known whether the change was made", "the connection to the controller was cut", "Type the same command again")
		unseen(t, errs, "older than this one", "for CI")
		if code != codeAway || y.file("win-2.toml") == "" || len(y.marks()) != 1 {
			t.Fatalf("exit code %d, marks %q, the file: %s", code, y.marks(), y.file("win-2.toml"))
		}
		y.shut("win-2") // the other half has done that by itself
		// The same command goes on, and it stays closed when the test fails.
		y.start = func() (string, error) {
			if y.isOpen("win-2") {
				t.Error("it is open while it is tested")
			}
			return "", errors.New("no")
		}
		_, _, code = y.add("win-2", "", "2")
		if code != codeAway || y.happened() != "code, sign in, start" {
			t.Errorf("exit code %d, %s", code, y.happened())
		}
		y.shut("win-2")
	})
	t.Run("a machine that was only measured", func(t *testing.T) {
		y := newYard(t)
		y.measured("win-2")
		y.cut = "put"
		_, errs, code := y.add("win-2", "1", "", "shop", "1", "y")
		y.halves.Wait()
		see(t, errs, "it is not known whether the change was made")
		if code != codeAway || !strings.Contains(y.file("win-2.toml"), "[runner.win-2]") {
			t.Fatalf("exit code %d, %s, marks %q", code, y.happened(), y.marks())
		}
		y.shut("win-2")
		_, errs, code = y.add("win-2", "n", "", "2")
		see(t, errs, "win-2 is open for jobs")
		if code != codeOK || y.happened() != "sign in, start" || len(y.marks()) > 0 {
			t.Errorf("exit code %d, %s, marks %q", code, y.happened(), y.marks())
		}
	})
	t.Run("the label", func(t *testing.T) {
		yes := true
		y := newYard(t)
		y.docker, y.cut = &yes, "docker"
		y.onCode = func(y *yard) { y.join("linux-2") }
		_, errs, code := y.add("linux-2", "linux", "1", "", "shop", "2", "", "y", "2")
		y.halves.Wait()
		see(t, errs, "it is not known whether the change was made")
		unseen(t, errs, "takes no container jobs", "is open")
		if code != codeAway {
			t.Errorf("exit code %d, %s", code, y.happened())
		}
		y.shut("linux-2")
	})
	t.Run("the opening", func(t *testing.T) {
		y := newYard(t)
		y.cut = "open"
		_, errs, code := y.add("win-2", windowsJobs...)
		y.halves.Wait()
		see(t, errs, "jobs start on the drive C:", "it is not known whether the change was made")
		unseen(t, errs, "is open", "stays closed") // it may be the one or the other
		if code != codeAway || !y.isOpen("win-2") {
			t.Errorf("exit code %d, open %v", code, y.isOpen("win-2"))
		}
	})
	t.Run("the line", func(t *testing.T) {
		y := newYard(t)
		y.add("win-2", windowsJobs...)
		y.cut = "invite"
		out, errs, code := y.add("win-2", "y", "", "2")
		y.halves.Wait()
		see(t, errs, "it is not known whether the change was made")
		if code != codeAway || out != "" {
			t.Errorf("exit code %d\n%s", code, out)
		}
		y.shut("win-2")
	})
	t.Run("the key", func(t *testing.T) {
		y := newYard(t)
		y.add("win-2", windowsJobs...)
		y.cut = "unpin"
		errs, code := y.remove("win-2")
		y.halves.Wait()
		see(t, errs, "it is not known whether the change was made")
		unseen(t, errs, "is forgotten", "stays closed", "is open")
		if code != codeAway {
			t.Errorf("exit code %d", code)
		}
	})
	t.Run("the removal", func(t *testing.T) {
		y := newYard(t)
		y.add("win-2", windowsJobs...)
		y.cut = "remove"
		errs, code := y.remove("win-2")
		y.halves.Wait()
		see(t, errs, "it is not known whether the change was made")
		unseen(t, errs, "is removed", "opens it") // it may be gone
		if code != codeAway || y.file("win-2.toml") != "" {
			t.Errorf("exit code %d", code)
		}
	})
}

// When a refused change is back, so is everything else: also when somebody has pressed Ctrl+C meanwhile, who has to read why.
func TestCtrlCDuringTheChange(t *testing.T) {
	during := func(y *yard) context.Context {
		ctx, stop := context.WithCancel(context.Background())
		y.refuses = func(*conf.Machines) bool { stop(); return false } // it is asked while the controller restarts
		return ctx
	}
	y := newYard(t)
	answers := func(all ...string) io.Reader { return strings.NewReader(strings.Join(append(all, ""), "\n")) }
	_, errs, code := y.addWith(during(y), "win-2", answers(windowsJobs...))
	see(t, errs, "Waiting for the controller to come back. Ctrl+C takes effect after that.", "Stopped. What is done stays")
	if code != codeStopped || y.running == nil || y.running.Tree("win-2") == nil || y.file("win-2.toml") == "" || len(y.marks()) != 1 {
		t.Fatalf("exit code %d, marks %q, the file: %s", code, y.marks(), y.file("win-2.toml"))
	}
	if y.happened() != "restart" {
		t.Error(y.happened())
	}
	y.shut("win-2")

	// The controller is older than the marks: the machine does not stay, and he has to read that before the program ends.
	y = newYard(t)
	y.older = true
	_, errs, code = y.addWith(during(y), "win-2", answers(windowsJobs...))
	see(t, errs, "the controller did not come back. win-2 was taken out again and the controller runs as before. The reason: ", "it does not say that the machine is untested", "Stopped.")
	if code != codeStopped || len(y.marks()) != 0 || y.file("win-2.toml") != "" {
		t.Errorf("exit code %d, marks %q", code, y.marks())
	}

	// The controller is down after it: that must not be hidden.
	y = newYard(t)
	ctx, stop := context.WithCancel(context.Background())
	y.refuses = func(*conf.Machines) bool { stop(); return true }
	_, errs, code = y.addWith(ctx, "win-2", answers(windowsJobs...))
	see(t, errs, "with the files from before it does not answer either", "journalctl", "Stopped.")
	if code != codeStopped {
		t.Errorf("exit code %d", code)
	}

	// A machine that was only measured opens again: it has no runner.
	y = newYard(t)
	y.measured("win-2")
	ctx, stop = context.WithCancel(context.Background())
	y.refuses = func(m *conf.Machines) bool { stop(); return m.Files["win-2"] != "" }
	_, errs, _ = y.addWith(ctx, "win-2", answers("1", "", "shop", "1", "y"))
	see(t, errs, "win-2 is only measured, as before", "Stopped.")
	if len(y.marks()) > 0 {
		t.Errorf("%s, marks %q", y.happened(), y.marks())
	}

	// And the removal.
	y = newYard(t)
	y.add("win-2", windowsJobs...)
	ctx, stop = context.WithCancel(context.Background())
	y.refuses = func(*conf.Machines) bool { stop(); return true }
	var o, e bytes.Buffer
	a, err := newAdding(ctx, streams{answers(), &o, &e}, "win-2")
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()
	code = a.removed(ctx, a.remove(ctx))
	see(t, e.String(), "journalctl", "It is not known whether win-2 takes jobs now: away. dmc machines shows it.", "Stopped. dmc agent remove win-2 goes on from here.")
	if code != codeStopped {
		t.Errorf("exit code %d", code)
	}
}

// A pause of the owner that has an end would open the machine by itself. It is his, and goes on as he has set it.
func TestAPauseThatEndsByItself(t *testing.T) {
	y := newYard(t)
	y.measured("win-2")
	until := time.Now().Add(time.Hour)
	y.paused["win-2"] = until
	y.start = func() (string, error) { return "", errors.New("no") }
	if _, errs, code := y.add("win-2", "1", "", "shop", "1", "y", "2"); code != codeAway || y.happened() != "restart, code, sign in, start" {
		t.Fatalf("exit code %d, %s\n%s", code, y.happened(), errs)
	}
	delete(y.paused, "win-2") // as when its time is over
	y.shut("win-2")
	y.paused["win-2"] = until
	y.start = func() (string, error) { return "C:", nil }
	_, errs, code := y.add("win-2", "n", "", "2")
	see(t, errs, "win-2 works, but it stays paused until ")
	if got, _ := y.pausedUntil("win-2"); code != codeOK || !got.Equal(until) || len(y.marks()) > 0 {
		t.Errorf("exit code %d, paused until %v, marks %q", code, got, y.marks())
	}
}

// It was cut off when it should get a runner, and now it shall take no jobs after all.
func TestNoJobsAfterAll(t *testing.T) {
	y := newYard(t)
	y.measured("win-2")
	y.write("machines.d/.win-2.add", "{}\n")
	if _, errs, code := y.add("win-2", "2", "n"); code != codeOK || len(y.marks()) > 0 {
		t.Errorf("exit code %d, marks %q\n%s", code, y.marks(), errs)
	}
}

func TestRemovingWhatDmcCannotTakeOut(t *testing.T) {
	y := newYard(t)
	y.rights = []view.Runner{{Machine: "pc", Allow: []view.Allow{{Project: "chat", Until: time.Now().Add(time.Hour)}}}}
	remove := func(name, answers string) (string, int) {
		y.mu.Lock()
		y.events = nil
		y.mu.Unlock()
		var out, e bytes.Buffer
		code := Main([]string{"agent", "remove", name}, strings.NewReader(answers), &out, &e)
		return e.String(), code
	}
	// A name that he did not mean: nothing is changed without a yes.
	for answers, want := range map[string]int{"\n": codeWrite, "": codeWrong} {
		errs, code := remove("pc", answers)
		see(t, errs, "dmc cannot take pc out: pc stands in machines.toml, which dmc does not change.", "systemctl --user restart dmc-controller.service", "Do the rest now: take back what dmc allow has given there? [y/N]")
		if code != want || y.happened() != "" || len(y.marks()) > 0 {
			t.Errorf("%q: exit code %d, %s", answers, code, y.happened())
		}
	}
	y.join("pc")
	errs, code := remove("pc", "y\n")
	see(t, errs, "forget its key, cut its connections, and take back", "The key of pc is forgotten, and all its connections are cut.", "chat may no longer use pc.", "pc still stands in the configuration.", "authorized_keys")
	unseen(t, errs, "The controller restarts:", "is removed", "Waiting for the controller")
	if code != codeAway || y.happened() != "unpin, take pc from chat: true" || len(y.marks()) > 0 {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
}

// When the removal fails, the machine is closed. That is said, and what opens it.
func TestARemovalThatFails(t *testing.T) {
	y := newYard(t)
	y.add("win-2", windowsJobs...)
	y.refuses = func(m *conf.Machines) bool { return m.Tree("win-2") == nil }
	errs, code := y.remove("win-2")
	see(t, errs, "the file of win-2 is back", "win-2 stays closed. dmc agent add win-2 opens it again.")
	if code != codeAway || y.happened() != "unpin, restart, restart" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
	y.shut("win-2")

	// The door did not even forget the key. The mark is there before that, and not yet read: also then it is no longer open for long.
	y = newYard(t)
	y.add("win-2", windowsJobs...)
	y.tick, y.keeps = 40*time.Millisecond, "the list of the keys cannot be written"
	errs, _ = y.remove("win-2")
	see(t, errs, "cannot be written", "win-2 stays closed. dmc agent add win-2")

	// Somebody else changes something, so nothing was begun: it is open as before.
	y = newYard(t)
	y.add("win-2", windowsJobs...)
	free := y.busy()
	tickMost = 10 * time.Second // and nobody waits until it is closed
	begun := time.Now()
	errs, _ = y.remove("win-2")
	if free(); time.Since(begun) > 5*time.Second {
		t.Errorf("it took %v", time.Since(begun))
	}
	see(t, errs, "win-2 is open for jobs.")
}

// Its jobs are listed only when no new one can come any more.
func TestRemovingWaitsUntilItIsClosed(t *testing.T) {
	y := newYard(t)
	y.add("win-2", windowsJobs...)
	y.tick = 40 * time.Millisecond
	y.eachStep(func(what string) {
		if what != "restart" {
			return
		}
		y.mu.Lock()
		defer y.mu.Unlock()
		if m := machineOf(y.shown(), "win-2"); m == nil || m.Open {
			t.Errorf("it is taken out while it is open: %+v", m)
		}
	})
	if _, code := y.remove("win-2"); code != codeOK {
		t.Errorf("exit code %d", code)
	}

	y = newYard(t)
	y.add("win-2", windowsJobs...)
	y.older = true
	errs, code := y.remove("win-2")
	see(t, errs, "the controller has not closed win-2, so a new job can still go there. Its dmc can be older than this one", "systemctl --user restart dmc-controller.service")
	if code != codeAway || y.happened() != "unpin" || y.file("win-2.toml") == "" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
}

// One that has never joined was not cut off by this.
func TestRemovingAMachineThatComesOverSSH(t *testing.T) {
	y := newYard(t)
	y.measured("win-2")
	delete(y.joined, "win-2")
	y.overSSH["win-2"] = true
	errs, code := y.remove("win-2")
	see(t, errs, "win-2 has no key at the door, so nothing was cut.", "win-2 is removed.", "on the controller: the lines for win-2 in ~/.ssh/authorized_keys")
	unseen(t, errs, "is forgotten")
	if code != codeOK || y.happened() != "unpin, restart, unpin" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
}

func TestRemovingANameThatNoNewMachineCanHave(t *testing.T) {
	y := newYard(t)
	y.write("machines.d/big.toml", "[node.Big-Box]\nkind = \"windows\"\nreserve = { cpu = 1, ram = 1, commit = 1 }\n[runner.big]\nnode = \"Big-Box\"\nlabels = [\"windows\"]\n")
	y.Restart(context.Background())
	if errs, code := y.remove("Big-Box"); code != codeOK || y.happened() != "unpin, restart, unpin" || y.file("big.toml") != "" {
		t.Errorf("exit code %d, %s\n%s", code, y.happened(), errs)
	}
}

// The other half has died after it had written the file, and the controller does not start with that.
func TestTheWayOutWithoutAController(t *testing.T) {
	y := newYard(t)
	y.add("win-2", windowsJobs...)
	y.write("machines.d/.win-2.add", "{}\n")
	y.refuses = func(m *conf.Machines) bool { return m.Tree("win-2") != nil }
	y.Restart(context.Background())
	_, errs, code := y.add("win-2", "n")
	see(t, errs, "If the controller does not start, ~/.config/dmc/machines.d/win-2.toml can be the reason", "journalctl --user -u dmc-controller.service", "dmc agent remove win-2 takes it out again")
	if code != codeAway {
		t.Errorf("exit code %d", code)
	}
	errs, code = y.remove("win-2")
	see(t, errs, "The controller does not answer", "win-2 is removed.")
	if code != codeOK || y.file("win-2.toml") != "" || y.running == nil || len(y.marks()) > 0 {
		t.Errorf("exit code %d, runs %v, marks %q", code, y.running != nil, y.marks())
	}

	// One that is finished is not taken out like this: it may have jobs.
	y = newYard(t)
	y.add("win-2", windowsJobs...)
	y.running = nil
	for range 2 { // the first one leaves a mark, and that must not say to the second one that nobody has tested it
		if _, code = y.remove("win-2"); code != codeAway || y.file("win-2.toml") == "" {
			t.Errorf("exit code %d, the file: %q", code, y.file("win-2.toml"))
		}
	}
	_, errs, _ = y.add("win-2", "n")
	unseen(t, errs, "takes it out again")
}

// It has died before the restart.
func TestAFileThatTheControllerHasNotRead(t *testing.T) {
	y := newYard(t)
	y.write("machines.d/win-2.toml", "[node.win-2]\nkind = \"windows\"\nreserve = { cpu = 1, ram = 1, commit = 1 }\n[runner.win-2]\nnode = \"win-2\"\nlabels = [\"windows\", \"remote\"]\nssh = \"win-2\"\n")
	y.write("machines.d/.win-2.add", "{}\n")
	_, errs, code := y.add("win-2", "")
	see(t, errs, "it does not have win-2 of machines.d/win-2.toml yet", "systemctl --user restart dmc-controller.service")
	if code != codeAway || y.happened() != "" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
}

// Its file was taken out by hand once, and its key is still at the door: that computer is not the new one.
func TestANewMachineWhoseNameHasAKey(t *testing.T) {
	y := newYard(t)
	y.join("win-2")
	y.joined["win-2"].User = "old"
	y.onCode = nil
	y.left = 0
	_, errs, code := y.add("win-2", windowsJobs...)
	see(t, errs, "A computer has joined as win-2 before", "Create it? [y/N]", "has not joined, and the line is no longer good. Type dmc agent add win-2 for a new one")
	unseen(t, errs, "Joined", "Trying again")
	if code != codeAway || y.happened() != "unpin, restart, code" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
	// And without a yes it keeps the key.
	y = newYard(t)
	y.join("win-2")
	if y.add("win-2", "windows", "2", "", "n"); y.happened() != "" {
		t.Error(y.happened())
	}
}

// It has a key at the door, but nothing runs there: it has joined only when something comes from it, and the line runs out until then.
func TestAKeyWithoutAnAgentHasNotJoined(t *testing.T) {
	y := newYard(t)
	y.add("win-2", windowsJobs...)
	y.joined["win-2"].Reports, y.joined["win-2"].Stands = 0, false
	y.sshd = func() string { return "win-2 is not connected" }
	y.onCode, y.left = nil, 0
	_, errs, code := y.add("win-2", "", "2")
	see(t, errs, "has not joined, and the line is no longer good")
	unseen(t, errs, "Joined", "Trying again")
	if code != codeAway {
		t.Errorf("exit code %d", code)
	}
	// The agent from before comes back without the line.
	y.left = 900
	y.onCode = func(y *yard) { y.joined["win-2"].Reports = 1 }
	y.sshd = func() string {
		if y.joined["win-2"].Reports == 0 {
			return "win-2 is not connected"
		}
		return ""
	}
	if _, errs, code = y.add("win-2", "", "2"); code != codeOK || !strings.Contains(errs, "Connected") || strings.Contains(errs, "Joined") {
		t.Errorf("exit code %d\n%s", code, errs)
	}
}

// An agent that is connected and has a trouble sends no reading. After a start of the controller nothing else is known of it.
func TestATroubleBeforeTheFirstReport(t *testing.T) {
	yes := true
	y := newYard(t)
	y.docker = &yes
	y.trouble = "linux-2: Docker does not answer"
	y.onCode = func(y *yard) { y.join("linux-2") }
	n := 0
	y.onLook = func(y *yard) {
		if y.joined["linux-2"] != nil {
			if n++; n > 5 {
				y.trouble = ""
			}
		}
	}
	_, errs, code := y.add("linux-2", "linux", "1", "", "shop", "2", "", "y", "2")
	see(t, errs, "Joined", "linux-2 is connected, but it reports a trouble in place of its readings: linux-2: Docker does not answer", "On linux-2: start Docker, or restart dmc-agent if Docker was removed.", "First report", "is open for jobs")
	if code != codeOK || strings.Count(errs, "in place of its readings") != 1 {
		t.Errorf("exit code %d\n%s", code, errs)
	}
}

func TestAPausedMachineWithATrouble(t *testing.T) {
	y := newYard(t)
	y.add("win-2", windowsJobs...)
	y.paused["win-2"] = time.Time{}
	y.trouble = "win-2: every drive for jobs is gone"
	_, errs, code := y.add("win-2", "n", "", "2")
	see(t, errs, "win-2 works, but it stays paused", "Without the pause it would not be open either: win-2: every drive for jobs is gone")
	if code != codeAway {
		t.Errorf("exit code %d", code)
	}
}

// The key that was named in the first run is not kept, so nobody may guess it in the second one.
func TestGoingOnWithAnotherKey(t *testing.T) {
	y := newYard(t)
	y.write("home/keys/jobs.pub", newPublicKey(t)+"\n")
	y.login = errors.New("exit status 255")
	answers := slices.Clone(windowsJobs)
	answers[2] = "~/keys/jobs.pub"
	out, _, _ := y.add("win-2", answers...)
	see(t, out, "IdentityFile ~/keys/jobs\n")
	y.login = nil
	out, errs, code := y.add("win-2", "n", "~/keys/jobs.pub", "2")
	see(t, errs, "Which key did win-2 get with its line?", "Add this to ")
	see(t, out, "IdentityFile ~/keys/jobs\n")
	if code != codeOK {
		t.Errorf("exit code %d", code)
	}
}

func TestTheAgentLine(t *testing.T) {
	config := filepath.Join(t.TempDir(), "client.toml")
	if err := os.WriteFile(config, []byte("machine = \"win-1\"\ncontroller = \"lab-1\"\nprogram = \"/usr/local/bin/dmc\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DMC_CONFIG", config)
	y := newYard(t)
	with(t, func(string, []byte) (wire.Answer, error) {
		t.Error("the controller was asked")
		return wire.Answer{}, nil
	})
	for kind, want := range map[string]string{"windows": `.\dmc-agent.exe install }`, "linux": "./dmc-agent install\n"} {
		out, errs, code := main("agent", "line", kind)
		see(t, out, "http://192.0.2.10:7443/", want)
		see(t, errs, "It only installs dmc-agent, or updates the one that is there:", "If it is not connected yet: dmc agent add <name> here, and its line there. After an update there is nothing more to do.\n")
		if code != codeOK || strings.Count(out, "\n") != 1 || strings.Contains(out, "--") || y.codes > 0 || y.happened() != "" {
			t.Errorf("%s: exit code %d, %d codes, %s\n%s", kind, code, y.codes, y.happened(), out)
		}
	}
	if _, err := os.Stat(filepath.Join(y.dir, "machines.d")); err == nil {
		t.Error("something was written")
	}
}

func TestALookWithoutAnAnswer(t *testing.T) {
	y := newYard(t)
	y.onCode = func(y *yard) { y.join("win-2"); y.away = 3 }
	_, errs, code := y.add("win-2", windowsJobs...)
	see(t, errs, "Joined", "No answer: away. Trying again.", "First report", "is open for jobs")
	if code != codeOK || strings.Count(errs, "No answer") != 1 {
		t.Errorf("exit code %d\n%s", code, errs)
	}
}

func TestAReportThatIsRefused(t *testing.T) {
	y := newYard(t)
	n := 0
	y.reports = func(m *view.Machine) {
		if n++; n < 6 {
			m.Refused = "its clock is wrong"
		}
	}
	_, errs, code := y.add("win-2", windowsJobs...)
	see(t, errs, "The controller does not use what win-2 reports: its clock is wrong", "First report")
	if code != codeOK || strings.Count(errs, "its clock is wrong") != 1 || n < 6 {
		t.Errorf("exit code %d\n%s", code, errs)
	}
}

func TestAddingAMachineWithWSLAgain(t *testing.T) {
	y := newYard(t)
	y.add("win-2", "windows", "1", "", "shop", "2", "", "y", "2")
	out, _, code := y.add("win-2", "y", "", "2")
	see(t, out, " --jobs ", " --wsl }")
	if code != codeOK {
		t.Errorf("exit code %d", code)
	}
}

func TestDockerIsNotKnown(t *testing.T) {
	y := newYard(t)
	y.onCode = func(y *yard) { y.join("linux-2") }
	y.status = errors.New("exit status 127")
	_, errs, code := y.add("linux-2", "linux", "1", "", "shop", "2", "", "y", "2")
	see(t, errs, "does not say whether Docker answers (exit status 127)", "is open for jobs")
	if code != codeAway || strings.Contains(y.file("linux-2.toml"), "docker") {
		t.Errorf("exit code %d", code)
	}
}

func TestARunnerWithoutSSH(t *testing.T) {
	y := newYard(t)
	_, errs, code := y.add("pc")
	see(t, errs, "the runner pc in machines.toml has no ssh")
	if code != codeWrong || y.happened() != "" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
}
