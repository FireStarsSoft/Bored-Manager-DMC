package cli

import (
	"bytes"
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// typedOnly is a yard whose pc has a Linux inside it and an agent over ssh, and no runner with an ssh: its jobs are typed there.
const typedOnly = "[node.pc]\nid = \"m1\"\nkind = \"windows\"\nreserve = { cpu = 2, ram = 10, commit = 10 }\n" +
	"[node.\"pc/wsl\"]\nid = \"m2\"\nkind = \"wsl-vm\"\nparent = \"pc\"\nreserve = { cpu = 2, ram = 2 }\n" +
	"[runner.pc-wsl]\nnode = \"pc/wsl\"\nlabels = [\"linux\"]\n[runner.pc]\nnode = \"pc\"\nlabels = [\"windows\"]\n"

func newTypedYard(t *testing.T) *yard {
	y := newYard(t)
	y.write("machines.toml", typedOnly)
	y.Restart(t.Context())
	y.overSSH["pc"], y.overSSH["pc/wsl"] = true, true
	y.onCode = func(y *yard) { delete(y.overSSH, "pc"); y.join("pc") }
	return y
}

// opens looks whether both machines take jobs, and no mark is left.
func (y *yard) opens(want bool) {
	y.Helper()
	y.mu.Lock()
	defer y.mu.Unlock()
	y.closedT = y.closedT.Add(-y.tick) // the next tick is now
	for _, m := range y.shown().Machines {
		if m.Open != want {
			y.Errorf("%s is open: %v, and that should be %v: %+v", m.Name, m.Open, want, m.Closed)
		}
	}
	if marks := y.marks(); (len(marks) == 0) != want {
		y.Errorf("marks: %q", marks)
	}
}

// Nobody can sign in there, so the agent alone has to come. The line brings no key for jobs, and nothing is tested.
func TestAMachineWhereJobsAreOnlyTyped(t *testing.T) {
	y := newTypedYard(t)
	out, errs, code := y.add("pc", "y")
	see(t, out, `.\dmc-agent.exe install --join dmc-join-1.code1 }`)
	see(t, errs, "The runners of pc have no ssh, so jobs run there only when they are typed there.", "pc takes no new job from now on, until its agent has connected. Jobs that run there go on.", "has to be ended first", "pc is open for jobs", "typed on pc", "--size m --runner pc -- <command>")
	unseen(t, errs, "--there", "Jobs use", " drive") // there is no way for --there, and dmc chooses a drive only for that
	if unseen(t, out, "--jobs", "--wsl"); code != codeOK || y.happened() != "code" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
	y.opens(true)
}

// With a no, and when nobody can answer, he hears what another computer would need. Nothing is changed.
func TestJobsShallComeFromAnotherComputer(t *testing.T) {
	for _, answers := range [][]string{{"n"}, nil} {
		y := newTypedYard(t)
		_, errs, code := y.add("pc", answers...)
		see(t, errs, `the runner pc in machines.toml has no ssh, so no other computer can send jobs there. Write ssh = "pc" there`)
		if code != codeWrong || y.happened() != "" {
			t.Errorf("exit code %d, %s", code, y.happened())
		}
		y.opens(true)
	}
}

// unaware is an other half from before a machine could open where jobs are only typed: it does not say that it can.
type unaware struct{ io.Writer }

func (w unaware) Write(b []byte) (int, error) {
	_, err := w.Writer.Write(bytes.Replace(b, []byte(`"typed":true,`), nil, 1))
	return len(b), err
}

// Such a half would close the machine for its line and never open it again. So nothing is closed, and there is no line.
func TestAnOlderHalfWhereJobsAreTyped(t *testing.T) {
	y := newTypedYard(t)
	openSite = func(ctx context.Context, _ conf.Link) (io.ReadWriteCloser, error) {
		ours, theirs := net.Pipe()
		y.halves.Go(func() { defer theirs.Close(); y.site.Serve(context.WithoutCancel(ctx), theirs, unaware{theirs}) })
		return ours, nil
	}
	_, errs, code := y.add("pc", "y")
	see(t, errs, "Update dmc on the controller", `Write ssh = "pc" there`)
	if code != codeWrong || y.happened() != "" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
	y.opens(true)
}

// Somebody has used the line on another computer, and the agent from before goes on. That one says nothing about the computer that has the key now.
func TestTheNewAgentHasToConnectWhereJobsAreTyped(t *testing.T) {
	for name, c := range map[string]struct {
		then func(y *yard) // a while after it has joined
		says string
		code int
	}{
		"it never connects":      {nil, "", codeStopped},
		"it connects late":       {func(y *yard) { y.joined["pc"].Reports = 1 }, "pc is open for jobs", codeOK},
		"another one has joined": {func(y *yard) { y.join("pc") }, "the key of pc has changed", codeAway},
	} {
		t.Run(name, func(t *testing.T) {
			y := newTypedYard(t)
			y.read["pc"] = true
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			y.onCode = func(y *yard) {
				y.join("pc")
				y.joined["pc"].Reports, y.joined["pc"].Stands = 0, false
				time.AfterFunc(200*time.Millisecond, func() {
					if c.then == nil {
						stop()
						return
					}
					y.mu.Lock()
					defer y.mu.Unlock()
					c.then(y)
				})
			}
			_, errs, code := y.addWith(ctx, "pc", strings.NewReader("y\n"))
			if see(t, errs, "Joined", c.says); code != c.code {
				t.Errorf("exit code %d, %s", code, errs)
			}
			y.opens(c.code == codeOK)
		})
	}
}

// The line is not used in its time: the machine is the one from before, and does not stay closed.
func TestNobodyUsesTheLineWhereJobsAreTyped(t *testing.T) {
	y := newTypedYard(t)
	y.left, y.onCode = 0, nil
	_, errs, code := y.add("pc", "y")
	see(t, errs, "has not joined", "Nobody has used the line, so nothing is different from before it. pc is open for jobs.")
	if code != codeAway {
		t.Errorf("exit code %d", code)
	}
	y.opens(true)
}

// stopped types the command and ends it while it waits. then is what happens to the line after that.
func (y *yard) stopped(then func(y *yard)) {
	y.Helper()
	ctx, stop := context.WithCancel(y.Context())
	y.onCode = func(y *yard) { time.AfterFunc(50*time.Millisecond, stop) }
	if _, errs, code := y.addWith(ctx, "pc", strings.NewReader("y\n")); code != codeStopped {
		y.Fatalf("exit code %d, %s", code, errs)
	}
	y.opens(false)
	y.mu.Lock()
	defer y.mu.Unlock()
	then(y)
}

// joins is somebody who uses the line, on whatever computer. The caller holds mu.
func (y *yard) joins(user string, reports int) {
	y.user = user
	y.join("pc")
	y.joined["pc"].Reports, y.joined["pc"].Stands = reports, false
}

// The line was printed, the command was ended, and another computer has used the line. The agent from before is there all the time, and says nothing about
// that one: so it does not open the machine, and he hears of the join.
func TestTheAgentFromBeforeIsBackWhereJobsAreTyped(t *testing.T) {
	joined := []string{"A computer joined as pc on ", ", and calls its account \"mallory\". Nobody has said yet that it is the right one. It is not connected now.", "Make a new line for pc?"}
	y := newTypedYard(t)
	y.read["pc"] = true
	y.stopped(func(y *yard) { y.joins("mallory", 0) })
	_, errs, code := y.add("pc", "y", "n")
	see(t, errs, append(joined, "pc stays closed.")...)
	if unseen(t, errs, "is open for jobs", "First report"); code != codeAway || y.happened() != "" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
	y.opens(false)

	// With a new line it is his own computer that opens it, and not the agent from before, nor the key that is there.
	y.lock(func() {
		y.onCode = func(y *yard) {
			time.AfterFunc(100*time.Millisecond, func() { y.mu.Lock(); y.joins("anna", 1); y.mu.Unlock() })
		}
	})
	_, errs, code = y.add("pc", "y", "y")
	see(t, errs, append(joined, "Waiting for pc.", "Joined         and calls its account \"anna\"", "First report", "pc is open for jobs")...)
	if code != codeOK || y.happened() != "code" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
	y.opens(true)
}

// The computer that has joined meanwhile is connected. Only he can say whether it is the right one.
func TestSomebodyHasJoinedMeanwhileWhereJobsAreTyped(t *testing.T) {
	const asks = "Is that computer pc? [y/N]"
	joined := func(y *yard) {
		y.joins("mallory", 1)
		y.reports = func(m *view.Machine) { m.Host, m.Address = "desk-7", "192.0.2.66" }
	}
	told := []string{"A computer joined as pc on ", ", and calls its account \"mallory\". Nobody has said yet that it is the right one. It is connected now.",
		"the name \"desk-7\", the address \"192.0.2.66\", 16 threads, 64 GiB of RAM, 96 GiB of disk free", "dmc-agent.exe\" status", asks}
	for _, first := range []string{"stopped", "refused"} {
		t.Run(first, func(t *testing.T) {
			before := func() *yard {
				y := newTypedYard(t)
				y.read["pc"] = true
				if first == "stopped" {
					y.stopped(joined)
					return y
				}
				y.onCode = func(y *yard) { // the key has changed while it waited, and it has said so
					y.joins("anna", 0)
					time.AfterFunc(100*time.Millisecond, func() { y.mu.Lock(); joined(y); y.mu.Unlock() })
				}
				if _, errs, code := y.add("pc", "y"); code != codeAway || !strings.Contains(errs, "the key of pc has changed") {
					t.Fatalf("exit code %d, %s", code, errs)
				}
				return y
			}

			y := before()
			_, errs, code := y.add("pc", "y", "y")
			if see(t, errs, append(told, "First report", "pc is open for jobs")...); code != codeOK || y.happened() != "" {
				t.Errorf("yes: exit code %d, %s", code, y.happened())
			}
			y.opens(true)

			y = before()
			_, errs, code = y.add("pc", "y") // and then nobody answers
			if see(t, errs, told...); code == codeOK || y.happened() != "" {
				t.Errorf("no answer: exit code %d, %s", code, y.happened())
			}
			y.opens(false)

			// The one that is there does not count as the one that the new line is for.
			y = before()
			y.lock(func() {
				y.onCode = func(y *yard) {
					time.AfterFunc(100*time.Millisecond, func() { y.mu.Lock(); y.joins("anna", 1); y.mu.Unlock() })
				}
			})
			_, errs, code = y.add("pc", "y", "n")
			see(t, errs, append(told, "Waiting for pc.", "Joined         and calls its account \"anna\"", "pc is open for jobs")...)
			if code != codeOK || y.happened() != "code" {
				t.Errorf("no: exit code %d, %s", code, y.happened())
			}
			y.opens(true)
		})
	}
}

// meanwhile answers a question only after something else has happened.
type meanwhile struct {
	answers []string
	at      int // before this one, from 0
	then    func()
	n       int
}

func (m *meanwhile) Read(b []byte) (int, error) {
	if m.n == len(m.answers) {
		return 0, io.EOF
	}
	if m.n == m.at {
		m.then()
	}
	m.n++
	return copy(b, m.answers[m.n-1]+"\n"), nil
}

// Somebody uses the line while a question waits for its answer. What he answers was about what was there before.
func TestSomebodyJoinsDuringAQuestionWhereJobsAreTyped(t *testing.T) {
	for name, c := range map[string]struct {
		first func(y *yard) // after the line
		at    int           // the question
		says  []string
	}{
		"nobody had":  {func(*yard) {}, 0, []string{"Open it again as it was?", "it stays closed. A computer joined as pc on ", "\"mallory\""}},
		"another had": {func(y *yard) { y.joins("anna", 1) }, 1, []string{"Is that computer pc?", "the key of pc has changed", "pc stays closed"}},
	} {
		t.Run(name, func(t *testing.T) {
			y := newTypedYard(t)
			y.read["pc"] = true
			y.stopped(c.first)
			_, errs, code := y.addWith(t.Context(), "pc", &meanwhile{answers: []string{"y", "y"}, at: c.at, then: func() { y.mu.Lock(); y.joins("mallory", 1); y.mu.Unlock() }})
			if see(t, errs, c.says...); code != codeAway {
				t.Errorf("exit code %d, %s", code, errs)
			}
			y.opens(false)
		})
	}
	// Also where the agent from before was never open for jobs, so that only its report counts.
	y := newTypedYard(t)
	y.read["pc"] = true
	y.stopped(func(*yard) {})
	y.write("machines.d/.pc.add", "{}\n")
	_, errs, code := y.addWith(t.Context(), "pc", &meanwhile{answers: []string{"y", "n"}, at: 1, then: func() { y.mu.Lock(); y.joins("mallory", 1); y.mu.Unlock() }})
	if see(t, errs, "Make a new line for pc?", "it stays closed. A computer joined as pc on ", "\"mallory\""); code != codeAway {
		t.Errorf("exit code %d, %s", code, errs)
	}
	y.opens(false)
}

// The key of pc is from before, and its agent stands at the door without a report. That is not yet the one that the line is for.
func TestAKeyFromBeforeStandsAtTheDoorWhereJobsAreTyped(t *testing.T) {
	y := newTypedYard(t)
	delete(y.overSSH, "pc")
	y.joins("anna", 0)
	y.joined["pc"].Stands = true
	y.onCode = func(y *yard) {
		time.AfterFunc(100*time.Millisecond, func() { y.mu.Lock(); y.joins("berta", 1); y.mu.Unlock() })
	}
	_, errs, code := y.add("pc", "y")
	see(t, errs, "Waiting for pc.", "Joined         and calls its account \"berta\"", "First report", "pc is open for jobs")
	if unseen(t, errs, "\"anna\"", "has changed"); code != codeOK {
		t.Errorf("exit code %d", code)
	}
	y.opens(true)
}

// He has written the ssh, which closes the machine, and thinks better of it.
func TestAnSSHIsTakenOutAgain(t *testing.T) {
	y := newTypedYard(t)
	y.write("machines.toml", typedOnly+"ssh = \"pc\"\n")
	_, errs, code := y.add("pc")
	if see(t, errs, "pc takes no new job until dmc agent add opens it"); code != codeAway {
		t.Errorf("exit code %d", code)
	}
	y.opens(false)
	y.write("machines.toml", typedOnly)
	_, errs, code = y.add("pc", "y", "y")
	if see(t, errs, "no other computer has joined since. Open it again as it was?", "pc is open for jobs"); code != codeOK || strings.Contains(y.happened(), "code") {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
	y.opens(true)
}
