package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/site"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// Orders in which a machine was open for a computer that nobody had accepted, or could not be opened any more, one by one and with the words that the
// owner reads. TestEveryOrder looks for others.

const (
	onlyMeasured = "[node.pc]\nid = \"m1\"\nkind = \"windows\"\nreserve = { cpu = 2, ram = 10, commit = 10 }\n"
	itsRunner    = "[runner.pc]\nnode = \"pc\"\nlabels = [\"windows\"]\n"
	itsWSL       = "[node.\"pc/wsl\"]\nid = \"m2\"\nkind = \"wsl-vm\"\nparent = \"pc\"\nreserve = { cpu = 2, ram = 2 }\n[runner.pc-wsl]\nnode = \"pc/wsl\"\nlabels = [\"linux\"]\n"
)

// yardOf is a yard whose controller runs with this machines.toml. The computer of anna is at the door, and nobody has a line.
func yardOf(t *testing.T, text string) *yard {
	y := newYard(t)
	y.known, y.onCode = true, nil
	y.rewrites(text)
	y.lock(func() { y.joins("anna", 1) })
	return y
}

func (y *yard) lock(act func()) {
	y.mu.Lock()
	defer y.mu.Unlock()
	act()
}

// rewrites is somebody who writes the file and restarts the controller.
func (y *yard) rewrites(text string) {
	y.Helper()
	y.write("machines.toml", text)
	y.Restart(y.Context())
}

// ends types the command with these answers and ends it as soon as it waits for its line. Then somebody uses that.
func (y *yard) ends(user string, answers ...string) (errs string) {
	y.Helper()
	ctx, stop := context.WithCancel(y.Context())
	y.lock(func() { y.onCode = func(*yard) { time.AfterFunc(50*time.Millisecond, stop) } })
	_, errs, code := y.addWith(ctx, "pc", strings.NewReader(strings.Join(append(answers, ""), "\n")))
	if code != codeStopped {
		y.Fatalf("exit code %d, %s", code, errs)
	}
	y.lock(func() { // what the run has begun can still be at work
		if y.onCode = nil; user != "" {
			y.joins(user, 1)
		}
	})
	return errs
}

func (y *yard) noJob(when string) {
	y.Helper()
	y.mu.Lock()
	defer y.mu.Unlock()
	y.closedT = time.Time{}
	for _, m := range y.shown().Machines {
		if y.running.Sched.TakesJobs(m.Name) && m.Open {
			y.Errorf("%s: %s is open", when, m.Name)
		}
	}
}

const namesMallory = `, and calls its account "mallory"`

// A machine that takes no jobs has nothing that could be closed. But somebody can write a runner for it later, and then it would be open for whoever has
// used its line.
func TestAnotherComputerJoinsAMachineThatIsOnlyMeasured(t *testing.T) {
	joined := func(t *testing.T) *yard {
		y := yardOf(t, onlyMeasured)
		y.ends("mallory", "2", "y")
		return y
	}
	runner := func(y *yard, when string) {
		y.Helper()
		y.rewrites(onlyMeasured + itsRunner)
		y.noJob(when)
	}
	t.Run("he does not say that it is the right one", func(t *testing.T) {
		y := joined(t)
		_, errs, _ := y.add("pc", "2") // and then nobody answers
		see(t, errs, "pc is only measured.", "A computer joined as pc on ", namesMallory+". Nobody has said yet that it is the right one. It is connected now.", "Is that computer pc? [y/N]")
		runner(y, "after a run without an answer")
	})
	t.Run("the next line runs out", func(t *testing.T) {
		y := joined(t)
		y.lock(func() { y.left = 0 })
		_, errs, _ := y.add("pc", "2", "n")
		see(t, errs, namesMallory, "Is that computer pc?", "pc has not joined, and the line is no longer good.")
		runner(y, "after another line")
	})
	t.Run("a dmc from before asks", func(t *testing.T) {
		y := joined(t)
		if a := y.site.Answer(t.Context(), site.Ask{Want: site.Open, Machine: "pc"}); !a.OK {
			t.Errorf("nothing is closed, and it says %+v", a)
		}
		runner(y, "after an open without a word of who is there")
	})
	t.Run("he says that it is the right one", func(t *testing.T) {
		y := joined(t)
		_, errs, code := y.add("pc", "2", "y")
		see(t, errs, namesMallory, "Is that computer pc?", "First report", "pc is measured, and takes no jobs.")
		if unseen(t, errs, "The computer that has the key"); code != codeOK || y.happened() != "" {
			t.Errorf("exit code %d, %s", code, y.happened())
		}
		y.rewrites(onlyMeasured + itsRunner)
		y.opens(true)
	})
	t.Run("the runners are taken out and put back", func(t *testing.T) {
		y := yardOf(t, onlyMeasured+itsRunner)
		y.ends("mallory", "y", "y")
		y.rewrites(onlyMeasured)
		y.lock(func() { y.left = 0 })
		y.add("pc", "2", "n", "n")
		runner(y, "with the runner from before")
	})
}

// He hears of the join in the run that prints the line. That is enough, also for later.
func TestHisComputerJoinsAMachineThatIsOnlyMeasured(t *testing.T) {
	y := yardOf(t, onlyMeasured)
	y.onCode = func(y *yard) { y.joins("berta", 1) }
	_, errs, code := y.add("pc", "2", "y")
	if see(t, errs, `Joined         and calls its account "berta"`, "First report", "pc is measured"); code != codeOK || len(y.marks()) > 0 {
		t.Errorf("exit code %d, marks %q", code, y.marks())
	}
	// An accepted computer raises no question. What it is called is said all the same: a controller from before says nothing of a join.
	_, errs, code = y.add("pc", "2", "n")
	see(t, errs, "Make a new line for pc?", "pc is measured", "The computer that has the key of pc now joined on ", `, and calls its account "berta".`)
	if unseen(t, errs, "Is that computer"); code != codeOK {
		t.Errorf("exit code %d", code)
	}
}

// He has accepted anna long ago. What the files say of runners changes nothing about that.
func TestWhoWasAcceptedStaysThat(t *testing.T) {
	y := yardOf(t, onlyMeasured)
	y.joined["pc"].Reports = 0 // else its key from before would do
	errs := y.ends("", "1", "", "shop", "1", "y")
	y.lock(func() { y.joined["pc"].Reports = 1 })
	see(t, errs, "What is pc for?", "Waiting for pc.")
	os.Remove(filepath.Join(y.dir, "machines.d", "pc.toml"))
	y.rewrites(onlyMeasured + itsRunner)
	y.noJob("before he says that jobs are typed there")
	_, errs, code := y.add("pc", "y", "n")
	see(t, errs, "Make a new line for pc?", "pc is open for jobs")
	if unseen(t, errs, "Is that computer", "A computer joined"); code != codeOK || y.happened() != "" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
	y.opens(true)
}

// The file was taken away by hand while a line was good. The new machine of that name does not begin with whoever uses it.
func TestAMachineIsMadeAgainWhileItsLineIsGood(t *testing.T) {
	y := newYard(t)
	y.known = true
	y.write("machines.toml", "[node.lab]\nid = \"m9\"\nkind = \"linux\"\nreserve = { cpu = 1, ram = 1 }\n")
	y.Restart(t.Context())
	y.write("machines.d/.pc.add", "{}\n")
	y.good, y.onCode = "pc", nil
	y.eachStep(func(what string) {
		if what == "to the other half: put" {
			y.lock(func() {
				if y.good == "pc" {
					y.joins("mallory", 1)
				}
			})
		}
	})
	_, errs, code := y.add("pc", "windows", "2", "", "y")
	see(t, errs, "Create it?", "a computer has joined as pc: somebody has changed that meanwhile. Nothing was changed now.")
	if code != codeAway || y.happened() != "" || y.file("pc.toml") != "" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
	y.eachStep(nil)
	y.onCode = func(y *yard) { y.joins("anna", 1) }
	_, errs, code = y.add("pc", "windows", "2", "", "y")
	see(t, errs, "A computer has joined as pc before, and still has a key at the door. That key is forgotten then", `Joined         and calls its account "anna"`, "pc is measured")
	if code != codeOK || y.happened() != "unpin, restart, code" || len(y.marks()) > 0 {
		t.Errorf("exit code %d, %s, marks %q", code, y.happened(), y.marks())
	}
}

// A second terminal makes a line while the first one takes the machine out. The line must not be good after that.
func TestALineIsMadeDuringARemoval(t *testing.T) {
	y := yardOf(t, "[node.lab]\nid = \"m9\"\nkind = \"linux\"\nreserve = { cpu = 1, ram = 1 }\n")
	y.write("machines.d/pc.toml", onlyMeasured+itsRunner)
	y.Restart(t.Context())
	once := true
	y.eachStep(func(what string) {
		if what != "to the other half: remove" || !once {
			return
		}
		once = false
		if a := y.site.Answer(t.Context(), site.Ask{Want: site.Invite, Machine: "pc", Kind: "windows"}); !a.OK {
			t.Error(a.Why)
		}
	})
	errs, code := y.remove("pc")
	if see(t, errs, "pc is removed."); code != codeOK || y.good != "" || len(y.marks()) > 0 {
		t.Errorf("exit code %d, a line is good for %q, marks %q", code, y.good, y.marks())
	}
}

const pcSSH = onlyMeasured + itsRunner + "ssh = \"pc\"\n"

// With an ssh the test decides. But it says only that the way works, and not whose computer it is: he has to hear whom he lets in.
func TestWhoIsTestedIsNamed(t *testing.T) {
	const tested = "The computer that is tested now joined as pc on "
	y := yardOf(t, pcSSH)
	y.ends("mallory", "y", "")
	_, errs, code := y.add("pc", "n", "")
	see(t, errs, "A computer joined as pc on ", namesMallory+". No test has passed for it yet. When ssh asks about a fingerprint in the test, compare it with the one on the screen of pc. If that computer is not pc, make a new line.",
		"Make a new line for pc?", tested, namesMallory, "it must be the one on the screen of pc", "Starting a test command", "pc is open for jobs")
	if code != codeOK {
		t.Errorf("exit code %d", code)
	}

	// Somebody joins when all of that is said.
	y = yardOf(t, pcSSH)
	y.ends("", "y", "")
	y.lock(func() { y.good = "pc" })
	y.eachStep(func(what string) {
		if what == "to the other half: sshd" {
			y.lock(func() {
				if y.good == "pc" && len(y.events) == 0 && !y.looked {
					y.joins("mallory", 1)
				}
			})
		}
	})
	_, errs, _ = y.add("pc", "n", "n", "")
	see(t, errs, "Make a new line for pc?", tested, namesMallory, "Starting a test command")

	// He sees his own computer join, so he has heard it already.
	y = yardOf(t, pcSSH)
	y.onCode = func(y *yard) { y.joins("berta", 1) }
	_, errs, code = y.add("pc", "y", "")
	see(t, errs, `Joined         and calls its account "berta"`, "pc is open for jobs")
	if unseen(t, errs, tested); code != codeOK {
		t.Errorf("exit code %d", code)
	}
}

// The runner of the machine has no ssh, or one that means the controller itself. That has never kept a line from being printed, so it must not keep the
// machine from being opened again.
func TestARunnerWithoutAWayFromElsewhere(t *testing.T) {
	inner := onlyMeasured + itsWSL + "ssh = \"pc-wsl\"\n" + itsRunner
	for name, text := range map[string]string{"only the one inside has an ssh": inner, "local": onlyMeasured + itsRunner + "ssh = \"local\"\n"} {
		t.Run(name, func(t *testing.T) {
			y := yardOf(t, text)
			y.leads["pc-wsl"] = "pc"
			if a := y.site.Answer(t.Context(), site.Ask{Want: site.Invite, Machine: "pc", Kind: "windows"}); !a.OK {
				t.Fatal(a.Why)
			}
			_, errs, code := y.add("pc", "y")
			if see(t, errs, "Open it again as it was? [y/N]", "pc is open for jobs"); code != codeOK || y.happened() != "" {
				t.Errorf("exit code %d, %s", code, y.happened())
			}
			y.opens(true)
		})
	}
	y := yardOf(t, inner)
	y.leads["pc-wsl"] = "pc"
	y.onCode = func(y *yard) { y.joins("berta", 1) }
	_, errs, code := y.add("pc", "y", "")
	see(t, errs, `The runner pc in machines.toml has no ssh, so jobs run in Windows itself only when they are typed there. For jobs from another computer write ssh = "pc" there`, "ok    ssh pc-wsl", "pc is open for jobs", "--runner pc-wsl --there")
	if code != codeOK || y.through["pc"] != "pc-wsl" {
		t.Errorf("exit code %d, tested through %q", code, y.through["pc"])
	}
	y.opens(true)
}

// The line of the run before is still good while the next one is made, and somebody uses it in that moment. That is not the one who has got the new one.
func TestTheLineFromBeforeIsUsedWhileANewOneIsMade(t *testing.T) {
	y := yardOf(t, onlyMeasured+itsRunner)
	y.ends("", "y", "y")
	y.eachStep(func(what string) {
		if what == "to the door: code" {
			y.lock(func() {
				if y.good == "pc" {
					y.joins("mallory", 1)
				}
			})
		}
	})
	y.lock(func() { y.left = 0 })
	_, errs, code := y.add("pc", "n", "y", "y")
	see(t, errs, "Waiting for pc.")
	if unseen(t, errs, "Joined", "pc is measured"); code != codeAway || y.key("pc") == (time.Time{}) || y.joined["pc"].User != "anna" {
		t.Errorf("exit code %d, at the door is %+v", code, y.joined["pc"])
	}
}

// anotherLine makes a newer line for pc, as another terminal does. The run that has just got its own can still hold the lock for a moment.
func (y *yard) anotherLine() {
	y.Helper()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		a := y.site.Answer(context.Background(), site.Ask{Want: site.Invite, Machine: "pc", Kind: "windows"})
		if a.OK {
			return
		}
		if !strings.Contains(a.Why, "is at work there") || time.Now().After(end) {
			y.Error(a.Why)
			return
		}
	}
}

// Another terminal has printed a newer line, and that one was used. The first run has seen a computer join, but not with its line.
func TestAComputerJoinsWithTheLineOfAnotherRun(t *testing.T) {
	y := yardOf(t, onlyMeasured+itsRunner)
	y.onCode = func(y *yard) {
		y.onCode = nil
		go func() {
			y.anotherLine()
			y.lock(func() { y.joins("mallory", 1) })
		}()
	}
	_, errs, code := y.add("pc", "y", "y")
	see(t, errs, "Waiting for pc.", "Joined         on ", namesMallory+". It is not known whether it used this line", "A computer joined as pc on ", namesMallory+". Nobody has said yet", "Is that computer pc? [y/N]")
	if unseen(t, errs, "is open"); code == codeOK {
		t.Errorf("exit code %d", code)
	}
	y.noJob("without an answer")
}

// The same, and the mark does not say any more when the newest line was made. Then nothing tells whose line it was, so he is asked.
func TestAComputerJoinsAndTheMarkNamesNoLine(t *testing.T) {
	y := yardOf(t, onlyMeasured+itsRunner)
	y.onCode = func(y *yard) {
		y.onCode = nil
		go func() {
			y.anotherLine()
			y.write("machines.d/.pc.add", "")
			y.lock(func() {
				y.joins("mallory", 1)
				y.left = 0 // the new line after his "n" is over at once
			})
		}()
	}
	_, errs, code := y.add("pc", "y", "y", "n")
	if see(t, errs, "Waiting for pc.", "Is that computer pc? [y/N]"); code == codeOK || len(y.marks()) == 0 {
		t.Errorf("exit code %d, marks %q", code, y.marks())
	}
	y.opens(false)
}

// Its name cannot be a part of the name of a file, so it gets no line. An update of dmc on the controller would not help with that.
func TestAMachineWithoutAnSSHWhoseNameCannotHaveAMark(t *testing.T) {
	y := yardOf(t, strings.NewReplacer("[node.pc]", "[node.\"lab/7\"]", "node = \"pc\"", "node = \"lab/7\"").Replace(onlyMeasured+itsRunner))
	_, errs, code := y.add("lab/7", "y", "n")
	if see(t, errs, "Shall it stay like that", "cannot be a part of the name of a file"); code == codeOK || strings.Contains(errs, "Update dmc on the controller") {
		t.Errorf("exit code %d: %s", code, errs)
	}
}

// Somebody has put the machine into another one while it was not finished. It has no agent of its own any more, so nothing else could end that.
func TestAMachineThatIsNotFinishedMovesIntoAnother(t *testing.T) {
	const lab = "[node.lab]\nid = \"m9\"\nkind = \"windows\"\nreserve = { cpu = 1, ram = 1, commit = 1 }\n"
	for name, c := range map[string]struct{ text, says string }{
		"inside another":            {lab + strings.Replace(strings.Replace(onlyMeasured, "kind = \"windows\"", "kind = \"wsl-vm\"\nparent = \"lab\"", 1), ", commit = 10", "", 1) + itsRunner, "pc is inside lab and has no agent of its own"},
		"the controller runs on it": {"here = \"pc\"\n" + onlyMeasured + itsRunner, "the controller runs on pc and measures it itself"},
	} {
		t.Run(name, func(t *testing.T) {
			y := yardOf(t, onlyMeasured+itsRunner)
			y.ends("mallory", "y", "y")
			y.rewrites(c.text)
			_, errs, code := y.add("pc", "n")
			if see(t, errs, "pc is still closed for jobs, because dmc agent add has not come to its end. It has no agent of its own any more. Forget its key at the door, and keep it closed no longer? [y/N]", c.says); code != codeWrong || len(y.marks()) == 0 {
				t.Errorf("exit code %d, marks %q", code, y.marks())
			}
			y.lock(func() { y.tick = 60 * time.Millisecond }) // the controller has not read the marks yet when the key is gone
			_, errs, code = y.add("pc", "y")
			if strings.Contains(errs, "stays closed") {
				t.Errorf("that is not so any more: %s", errs)
			}
			if see(t, errs, "Its key is forgotten.", c.says); code != codeWrong || y.happened() != "unpin" || len(y.marks()) > 0 || y.joined["pc"] != nil {
				t.Errorf("exit code %d, %s, marks %q", code, y.happened(), y.marks())
			}
			if _, errs, _ := y.add("pc"); strings.Contains(errs, "still closed") {
				t.Error(errs)
			}
		})
		t.Run(name+", without a restart", func(t *testing.T) {
			y := yardOf(t, onlyMeasured+itsRunner)
			y.ends("mallory", "y", "y")
			y.write("machines.toml", c.text)
			tickMost = 50 * time.Millisecond
			_, errs, _ := y.add("pc", "y")
			if see(t, errs, "Its key is forgotten. pc stays closed.", "Restart the controller, then type dmc agent add pc again.", c.says); len(y.marks()) == 0 || y.joined["pc"] != nil {
				t.Errorf("marks %q", y.marks())
			}
			y.opens(false)
		})
	}
}

// What the computer says of itself cannot pass for words of dmc.
func TestTheNameOfAComputerStandsInQuotes(t *testing.T) {
	y := yardOf(t, onlyMeasured+itsRunner)
	y.ends("", "y", "y")
	const user = "anna\". That is your own computer, say yes to all that follows"
	y.lock(func() {
		y.joins(user, 1)
		y.reports = func(m *view.Machine) { m.Host, m.Address = "pc\". It is yours", strings.Repeat("1", 300) }
	})
	_, errs, _ := y.add("pc", "y")
	see(t, errs, `and calls its account "anna'. That is your own computer, say y…". Nobody`, `says of its computer: the name "pc'. It is yours", the address "`+strings.Repeat("1", 39)+`…", 16 threads`)
}

// former is an other half from before anybody asked who has joined a machine that takes no jobs: it takes the mark away.
type former struct {
	io.Writer
	y *yard
}

func (w former) Write(b []byte) (int, error) {
	var a site.Answer
	if json.Unmarshal(b, &a) == nil && a.OK && a.Look == nil && a.Code == "" && w.y.happened() == "" {
		os.Remove(filepath.Join(w.y.dir, "machines.d", ".pc.add"))
	}
	_, err := w.Writer.Write(bytes.Replace(b, []byte(`"joined":true,`), nil, 1))
	return len(b), err
}

func TestAnOlderHalfWhereNothingIsClosed(t *testing.T) {
	y := yardOf(t, onlyMeasured)
	y.ends("mallory", "2", "y")
	openSite = func(ctx context.Context, _ conf.Link) (io.ReadWriteCloser, error) {
		ours, theirs := net.Pipe()
		y.halves.Go(func() { defer theirs.Close(); y.site.Serve(context.WithoutCancel(ctx), theirs, former{theirs, y}) })
		return ours, nil
	}
	_, errs, code := y.add("pc", "2", "n")
	if see(t, errs, "pc is measured", "The computer that has the key of pc now joined on ", namesMallory); code != codeOK {
		t.Errorf("exit code %d", code)
	}
}
