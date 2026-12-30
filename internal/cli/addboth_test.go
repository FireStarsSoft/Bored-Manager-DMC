package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/site"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

const bigRunner = "[runner.big]\nnode = \"win-2\"\nlabels = [\"windows\"]\nssh = \"win-2\"\n"

// A runner that somebody writes by hand comes with the next start of the controller. It was never open for jobs before a test, whether he has written it
// before the line or while that is good.
func TestAFirstRunnerIsNeverAsItWas(t *testing.T) {
	stopped := func(y *yard, then func()) {
		y.Helper()
		ctx, stop := context.WithCancel(context.Background())
		y.onCode = func(*yard) { then(); stop() }
		if _, errs, code := y.addWith(ctx, "win-2", strings.NewReader("2\ny\n")); code != codeStopped {
			y.Errorf("exit code %d\n%s", code, errs)
		}
	}
	for name, writes := range map[string]func(y *yard){
		"before the line": func(y *yard) {
			y.write("machines.d/more.toml", bigRunner)
			if _, errs, code := y.add("win-2", "y", ""); code != codeAway || y.codes > 0 {
				y.Errorf("exit code %d, %d codes\n%s", code, y.codes, errs)
			}
		},
		"while it is good": func(y *yard) { stopped(y, func() { y.write("machines.d/more.toml", bigRunner) }) },
	} {
		t.Run(name, func(t *testing.T) {
			y := newYard(t)
			y.measured("win-2")
			writes(y)
			y.Restart(context.Background())
			y.shut("win-2")
			_, errs, code := y.add("win-2", "n", "", "2")
			unseen(t, errs, "Open it again as it was?")
			if code != codeOK || y.happened() != "sign in, start" || !y.isOpen("win-2") {
				t.Errorf("exit code %d, %s\n%s", code, y.happened(), errs)
			}
		})
	}
}

// The controller shows a machine without a runner as open, and no job goes there.
func TestAMachineWithoutARunnerIsNotCalledOpen(t *testing.T) {
	y := newYard(t)
	y.measured("win-2")
	a, err := newAdding(context.Background(), streams{}, "win-2")
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()
	if got := a.says(); got != "The controller has no runner for win-2, so no job goes there." {
		t.Error(got)
	}
}

// twoWays is a Windows with a runner for itself and one for its WSL, each with an ssh of its own.
func (y *yard) twoWays(inner string) {
	y.Helper()
	y.write("machines.d/win-2.toml", strings.Replace(onlyInside, `ssh = "win-2"`, `ssh = "`+inner+`"`, 1)+bigRunner)
	y.write("machines.d/.win-2.add", "{}\n")
	y.Restart(context.Background())
	y.join("win-2")
	y.known = true
}

// A machine opens with all its runners, so the ssh of each has to lead there.
func TestEverySSHLeadsToTheMachine(t *testing.T) {
	const old = "hostname 192.0.2.77\nproxycommand none\n"
	for name, c := range map[string]struct {
		leads, after string // what ssh -G says of old-box, at first and after Enter
		code         int
	}{
		"another computer":       {old, old, codeAway},
		"straight into the WSL":  {"hostname wsl.example\nproxycommand /usr/bin/nc wsl.example 22\n", old, codeAway},
		"it is put right":        {old, "hostname old-box\nproxycommand /opt/dmc connect win-2\n", codeOK},
		"it leads there already": {"hostname old-box\nproxycommand /opt/dmc connect win-2\n", "", codeOK},
	} {
		t.Run(name, func(t *testing.T) {
			y := newYard(t)
			y.twoWays("old-box")
			usual, seen := way.config, 0
			way.config = func(ctx context.Context, alias string) (string, error) {
				if alias != "old-box" {
					return usual(ctx, alias)
				}
				if seen++; seen == 1 {
					return c.leads, nil
				}
				return c.after, nil
			}
			out, errs, code := y.add("win-2", "n", "", "2")
			if code != c.code || y.isOpen("win-2/wsl") != (code == codeOK) || (len(y.marks()) == 0) != (code == codeOK) || seen == 0 {
				t.Errorf("exit code %d, marks %q\n%s", code, y.marks(), errs)
			}
			if slices.Contains(y.tried, "old-box") {
				t.Errorf("one sign-in is enough: %q", y.tried)
			}
			if c.after == "" {
				unseen(t, errs, "old-box")
				return
			}
			see(t, errs, `Jobs for the runner wsl go through ssh old-box, as ~/.config/dmc/machines.d/win-2.toml says. Write ssh = "win-2" there and type dmc agent add win-2 again, or let old-box lead to win-2 too. ssh old-box does not go through dmc connect win-2 now`)
			see(t, out, "  Host old-box\n    User anna\n    ProxyCommand ", " connect win-2\n    HostKeyAlias win-2\n")
			if code != codeOK {
				see(t, errs, "ssh old-box still does not go through dmc connect win-2, so win-2 is not tested. win-2 stays closed.")
				if y.happened() != "" {
					t.Errorf("it goes on: %s", y.happened())
				}
			}
		})
	}
}

// Somebody changes the ssh of a runner while the test is at work. The machine does not open for a way that nobody has tested, whether the controller
// has read that already or not.
func TestTheSSHChangesDuringTheTest(t *testing.T) {
	for _, restarts := range []bool{true, false} {
		y := newYard(t)
		y.twoWays("win-2")
		y.start = func() (string, error) {
			y.write("machines.d/win-2.toml", strings.Replace(y.file("win-2.toml"), `ssh = "win-2"`, `ssh = "old-box"`, 1))
			if restarts {
				y.asked.open = false
				y.Restart(context.Background())
			}
			return "C:", nil
		}
		_, errs, code := y.add("win-2", "n", "", "2")
		if restarts {
			see(t, errs, "the runners of win-2, or the ssh of one, have changed since the test began, so nobody has tested how jobs get there now. Type dmc agent add win-2 again\n")
		} else {
			see(t, errs, `it still has ssh = "win-2" for the runner wsl, and machines.d/win-2.toml says "old-box". win-2 takes no new job until dmc agent add opens it. Restart the controller`)
		}
		unseen(t, errs, "is open")
		if code != codeAway || len(y.marks()) != 1 {
			t.Errorf("exit code %d, marks %q", code, y.marks())
		}
		y.shut("win-2")
	}
}

// The file is gone, and the controller still runs with the machine.
func TestRemovingAMachineWhoseFileIsGone(t *testing.T) {
	y := newYard(t)
	y.add("win-2", windowsJobs...)
	os.Remove(filepath.Join(y.dir, "machines.d", "win-2.toml"))
	y.jobs = []view.Job{{ID: "j7", Name: "build", Project: "shop", Machine: "win-2", Phase: view.PhaseRunning}}
	errs, code := y.remove("win-2")
	see(t, errs, "The key of win-2 is forgotten", "The file of win-2 is gone already, but do not restart the controller: jobs have a seat there, and it would not start.", "  j7 build of shop on win-2", "type dmc agent remove win-2 again")
	unseen(t, errs, "there is no machine", "in the configuration", "systemctl")
	if code != codeAway {
		t.Errorf("exit code %d", code)
	}
	y.shut("win-2")

	y.jobs = nil
	errs, code = y.remove("win-2")
	see(t, errs, "The file of win-2 is gone already, but the controller still runs with it, closed. On its machine: systemctl --user restart dmc-controller.service. Then type dmc agent remove win-2 again.",
		"What is left after that", link.Agent(true)+" uninstall", "Host win-2")
	unseen(t, errs, "is removed")
	if code != codeAway || y.happened() != "unpin" || len(y.marks()) != 1 {
		t.Errorf("exit code %d, %s, marks %q", code, y.happened(), y.marks())
	}

	y.away = 1000
	if errs, code = y.remove("win-2"); code != codeAway || len(y.marks()) != 1 {
		t.Errorf("exit code %d without an answer, marks %q\n%s", code, y.marks(), errs)
	}
	unseen(t, errs, "there is no machine", "is removed")
	y.away = 0

	y.Restart(context.Background())
	errs, code = y.remove("win-2")
	see(t, errs, "win-2 is removed already. Only its mark was left on the controller, and that is gone now.\n")
	if code != codeOK || len(y.marks()) != 0 || y.happened() != "unpin" {
		t.Errorf("exit code %d, %s, marks %q", code, y.happened(), y.marks())
	}
	errs, code = y.remove("win-2")
	see(t, errs, `there is no machine "win-2"`)
	if code != codeWrong || y.happened() != "" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
}

// The same with a controller that knows nothing of marks. Nobody is told to restart it while a job is there.
func TestRemovingAMachineWhoseFileIsGoneFromAnOlderController(t *testing.T) {
	y := newYard(t)
	y.add("win-2", windowsJobs...)
	os.Remove(filepath.Join(y.dir, "machines.d", "win-2.toml"))
	y.older = true
	y.jobs = []view.Job{{ID: "j7", Name: "build", Project: "shop", Machine: "win-2", Phase: view.PhaseRunning}}
	errs, code := y.remove("win-2")
	see(t, errs, "The file of win-2 is gone already, but do not restart the controller: jobs have a seat there, and it would not start.", "  j7 build of shop on win-2", "When they are over, type dmc agent remove win-2 again.")
	unseen(t, errs, "systemctl")
	if code != codeAway {
		t.Errorf("exit code %d", code)
	}
	y.jobs = nil
	errs, code = y.remove("win-2")
	see(t, errs, "the controller has not closed win-2, so a new job can still go there.", "systemctl --user restart dmc-controller.service. Then type this again")
	if code != codeAway {
		t.Errorf("exit code %d", code)
	}
}

// The files have lost one more machine, and a job has a seat there. No job is on the one that goes, and still nobody is told to restart the controller.
func TestRemovingAMachineWhileAnotherFileIsGone(t *testing.T) {
	y := newYard(t)
	y.write("machines.d/linux-7.toml", "[node.linux-7]\nkind = \"linux\"\nreserve = { cpu = 1, ram = 1 }\n")
	y.add("win-2", windowsJobs...)
	for _, name := range []string{"win-2.toml", "linux-7.toml"} {
		os.Remove(filepath.Join(y.dir, "machines.d", name))
	}
	y.jobs = []view.Job{{ID: "j6", Machine: "pc"}, {ID: "j7", Machine: "linux-7"}}
	errs, code := y.remove("win-2")
	see(t, errs, "The file of win-2 is gone already, but the controller still runs with it, closed. Do not restart the controller yet: j7 has a seat on linux-7, which the files do not have, and without it the controller does not start. Put linux-7 back into the files, or wait until j7 is over (dmc drop j7 removes one that is stuck). Then type dmc agent remove win-2 again.\n")
	unseen(t, errs, "systemctl", "clean up")
	if code != codeAway || y.happened() != "unpin" || len(y.marks()) != 1 {
		t.Errorf("exit code %d, %s, marks %q", code, y.happened(), y.marks())
	}
	y.shut("win-2")

	y.jobs = y.jobs[:1] // the files have the machine of this one
	errs, code = y.remove("win-2")
	see(t, errs, "closed. On its machine: systemctl --user restart dmc-controller.service. Then type dmc agent remove win-2 again. What is left after that, for you to clean up:")
	if code != codeAway {
		t.Errorf("exit code %d", code)
	}
}

// Two sentences of dmc agent remove name a restart: with an older controller, and when the file of the machine is gone. does is tried with both.
func bothRestarts(t *testing.T, does func(y *yard, is string)) {
	for what, c := range map[string]struct {
		older bool
		is    string
	}{
		"older": {true, "the controller has not closed win-2, so a new job can still go there. "},
		"gone":  {false, "he file of win-2 is gone already, but the controller still runs with it, closed. "},
	} {
		t.Run(what, func(t *testing.T) {
			y := newYard(t)
			y.write("machines.d/lab.toml", "[node.lab]\nkind = \"linux\"\nreserve = { cpu = 1, ram = 1 }\n")
			y.add("win-2", windowsJobs...)
			if y.older = c.older; !c.older {
				os.Remove(filepath.Join(y.dir, "machines.d", "win-2.toml"))
			}
			does(y, c.is)
		})
	}
}

// Somebody has given the lost machine another name, and made the one from before its ID. The job has its seat on the name.
func TestAnIDLikeTheNameFromBefore(t *testing.T) {
	bothRestarts(t, func(y *yard, is string) {
		y.write("machines.d/lab.toml", "[node.linux-lab]\nid = \"lab\"\nkind = \"linux\"\nreserve = { cpu = 1, ram = 1 }\n")
		y.jobs = []view.Job{{ID: "j7", Machine: "lab"}}
		errs, code := y.remove("win-2")
		see(y.T, errs, is, "o not restart the controller yet: j7 has a seat on lab, which the files do not have")
		unseen(y.T, errs, "systemctl")
		if code != codeAway {
			y.Errorf("exit code %d", code)
		}
	})
}

// Nobody knows whether the controller would start again. How it is with the machine is said all the same.
func TestTheSeatsAreNotKnown(t *testing.T) {
	bothRestarts(t, func(y *yard, is string) {
		y.jobs = []view.Job{{ID: "j7", Machine: "pc"}}
		looks := 0
		y.eachStep(func(what string) {
			if what != "to the other half: "+site.Look {
				return
			}
			if looks++; looks == 2 { // the first one is about win-2
				y.mu.Lock()
				y.cut = site.Look
				y.mu.Unlock()
			}
		})
		errs, code := y.remove("win-2")
		see(y.T, errs, is+"How to go on is not known now: the connection to the controller was cut. Type dmc agent remove win-2 again\n")
		unseen(y.T, errs, "systemctl")
		if code != codeAway || looks < 2 {
			y.Errorf("exit code %d after %d looks", code, looks)
		}
	})
}

// The files have lost another machine than the one that goes, and a job has a seat there. An older controller is not to be restarted then either.
func TestAnOlderControllerThatWouldNotStart(t *testing.T) {
	const closed, no = "the controller has not closed win-2, so a new job can still go there. ", "Its dmc can be older than this one, but do not restart the controller yet: j7 has a seat on "
	for gone, lose := range map[string]func(y *yard){
		"win-2/wsl": func(y *yard) {
			node, _, _ := strings.Cut(onlyInside, "[node.\"win-2/wsl\"]")
			y.write("machines.d/win-2.toml", node+bigRunner)
		},
		"linux-7": func(y *yard) { os.Remove(filepath.Join(y.dir, "machines.d", "linux-7.toml")) },
	} {
		t.Run(gone, func(t *testing.T) {
			y := newYard(t)
			y.write("machines.d/win-2.toml", onlyInside+bigRunner)
			y.write("machines.d/linux-7.toml", "[node.linux-7]\nkind = \"linux\"\nreserve = { cpu = 1, ram = 1 }\n")
			y.Restart(context.Background())
			y.join("win-2")
			y.older = true
			lose(y)
			y.jobs = []view.Job{{ID: "j6", Machine: "win-2"}, {ID: "j7", Machine: gone}}
			errs, code := y.remove("win-2")
			see(t, errs, closed+no+gone+", which the files do not have, and without it the controller does not start. Put "+gone+" back into the files, or wait until j7 is over (dmc drop j7 removes one that is stuck). Then type this again\n")
			unseen(t, errs, "systemctl")
			if code != codeAway || y.happened() != "unpin" || y.file("win-2.toml") == "" {
				t.Errorf("exit code %d, %s", code, y.happened())
			}

			y.jobs = y.jobs[:1] // the files have the machine of this one
			errs, code = y.remove("win-2")
			see(t, errs, closed+"Its dmc can be older than this one; on its machine: systemctl --user restart dmc-controller.service. Then type this again\n")
			if code != codeAway {
				t.Errorf("exit code %d", code)
			}
		})
	}
}

// Somebody does what a sentence tells him, word for word and to its end. The machine is closed before he is told to restart the controller, and it
// opens after a test of the new way.
func TestTheSentencesLeadToATest(t *testing.T) {
	const node = "[node.win-2]\nid = \"m5\"\nkind = \"windows\"\nreserve = { cpu = 2, ram = 10, commit = 10 }\n"
	for name, c := range map[string]struct {
		file    string // that of the machine
		says    string
		becomes string
	}{
		"no ssh": {node + strings.Replace(bigRunner, "ssh = \"win-2\"\n", "", 1),
			`the runner big in machines.d/win-2.toml has no ssh, so no other computer can send jobs there. Write ssh = "win-2" there, then type dmc agent add win-2 again: it says when to restart the controller` + "\n", node + bigRunner},
		"another alias":       {strings.Replace(onlyInside, `ssh = "win-2"`, `ssh = "old-box"`, 1) + bigRunner, `Write ssh = "win-2" there and type dmc agent add win-2 again, or let old-box lead to win-2 too.`, onlyInside + bigRunner},
		"only the one inside": {onlyInside, "Only win-2/wsl takes jobs. For jobs in Windows itself write a runner into ~/.config/dmc/machines.d/win-2.toml, then type dmc agent add win-2 again.\n", onlyInside + bigRunner},
	} {
		t.Run(name, func(t *testing.T) {
			y := newYard(t)
			y.write("machines.d/win-2.toml", c.file)
			y.Restart(context.Background())
			y.mu.Lock()
			y.join("win-2")
			y.mu.Unlock()
			usual := way.config
			way.config = func(ctx context.Context, alias string) (string, error) {
				if alias == "old-box" {
					return "hostname 192.0.2.77\nproxycommand none\n", nil
				}
				return usual(ctx, alias)
			}
			_, errs, _ := y.add("win-2", "n", "", "2")
			see(t, errs, c.says)
			unseen(t, errs, "systemctl")

			y.write("machines.d/win-2.toml", c.becomes)
			y.happened()
			_, errs, code := y.add("win-2", "n", "", "2")
			see(t, errs, "win-2 takes no new job until dmc agent add opens it. Restart the controller on its machine: systemctl --user restart dmc-controller.service. Then type dmc agent add win-2 again\n")
			if code != codeAway || len(y.marks()) != 1 || y.happened() != "" {
				t.Errorf("exit code %d, marks %q\n%s", code, y.marks(), errs)
			}

			y.Restart(context.Background())
			y.shut("win-2")
			y.happened()
			_, errs, code = y.add("win-2", "n", "", "2")
			unseen(t, errs, "Open it again as it was?")
			if code != codeOK || y.happened() != "sign in, start" || !y.isOpen("win-2") || len(y.marks()) > 0 {
				t.Errorf("exit code %d, marks %q\n%s", code, y.marks(), errs)
			}
		})
	}
}

// The runner is gone from the file, and the controller still gives it jobs.
func TestRemovingAMachineWhoseRunnerIsGone(t *testing.T) {
	y := newYard(t)
	y.add("win-2", windowsJobs...)
	y.write("machines.d/win-2.toml", "[node.win-2]\nid = \"m5\"\nkind = \"windows\"\nreserve = { cpu = 2, ram = 10, commit = 10 }\n")
	y.older = true
	errs, code := y.remove("win-2")
	see(t, errs, "the controller has not closed win-2, so a new job can still go there")
	if code != codeAway || y.file("win-2.toml") == "" {
		t.Errorf("exit code %d", code)
	}
	y.older = false
	y.jobs = []view.Job{{ID: "j7", Name: "build", Project: "shop", Machine: "win-2", Phase: view.PhaseRunning}}
	errs, code = y.remove("win-2")
	see(t, errs, "win-2 stays in the configuration, closed, because jobs have a seat there:")
	if code != codeAway {
		t.Errorf("exit code %d", code)
	}
	y.shut("win-2")
}

// Only what ssh says when it would have had to ask a person ends the test before its command. That one tries again when a connection was cut.
func TestWhatTheSilentSignInSays(t *testing.T) {
	for said, c := range map[string]struct {
		code   int
		advice string
	}{
		"Host key verification failed.":              {codeAway, "ssh has not kept the key of the server. Look whether it can write to the file known_hosts beside "},
		"Connection closed by UNKNOWN port 65535":    {codeOK, ""},
		"ssh: Could not resolve hostname win-2: no.": {codeOK, ""},
	} {
		y := newYard(t)
		y.silent = errors.New(said)
		_, errs, code := y.add("win-2", windowsJobs...)
		if code != c.code || !strings.Contains(errs, c.advice) || strings.Contains(errs, "only when it can ask you something") != (code != codeOK) || strings.Contains(errs, "ssh-add") {
			t.Errorf("%s: exit code %d\n%s", said, code, errs)
		}
	}
}

// Windows has no folder with such a name, and the machine can be one when this computer is none.
func TestAProjectWithTheNameOfADevice(t *testing.T) {
	y := newYard(t)
	_, errs, code := y.add("win-2", "windows", "1", "", "shop, aux", "com1", "shop", "1", "", "y", "2")
	see(t, errs, "Windows can have no folder with the name aux, so this project cannot work there. Give it another name", "the name com1,", "win-2 is open for jobs")
	if code != codeOK {
		t.Errorf("exit code %d", code)
	}
	y.write("machines.d/win-2.toml", strings.ReplaceAll(y.file("win-2.toml"), `["shop"]`, `["nul", "chat"]`))
	y.Restart(context.Background())
	if _, errs, code = y.add("win-2", "n", "", "2"); code != codeOK || y.project != "chat" {
		t.Errorf("exit code %d, tested for %q\n%s", code, y.project, errs)
	}

	y = newYard(t)
	y.onCode = func(y *yard) { y.join("linux-2") }
	if _, errs, code = y.add("linux-2", "linux", "1", "", "aux", "1", "", "y", "2"); code != codeOK || y.project != "aux" {
		t.Errorf("exit code %d, tested for %q\n%s", code, y.project, errs)
	}
	if runtime.GOOS != "windows" {
		return
	}
	for _, name := range []string{"con", "prn", "aux", "nul", "com1", "com9", "lpt1", "lpt9", "com0", "console", "shop"} { // what the holder over there does
		if deviceName.MatchString(name) == filepath.IsLocal(name) {
			t.Errorf("%s: Windows says %v", name, filepath.IsLocal(name))
		}
	}
}
