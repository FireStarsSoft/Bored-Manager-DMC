package setup

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// The icon is a child of the agent and goes by itself after it. Only one that does not is ended.
func TestTheIconGoesByItself(t *testing.T) {
	for name, goes := range map[string]bool{"it goes": true, "it stays": false} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			old, end := iconMost, terminate
			defer func() { iconMost, terminate = old, end }()
			s, _ := begin(b.options())
			must(t, copyFile(os.Args[0], s.target()))
			agent, icon := b.sleeper(s.target(), "run"), b.sleeper(s.target(), wordIcon)
			b.waitsFor(2, b.is)
			var ended []int
			terminate = func(p process) bool { ended = append(ended, p.id); return end(p) }
			if iconMost = time.Second; goes {
				iconMost = 10 * time.Second
				go func() { agent.Wait(); time.Sleep(300 * time.Millisecond); icon.Process.Kill() }()
			}
			s.stop(t.Context(), agentName)
			want := []int{agent.Process.Pid}
			if !goes {
				want = append(want, icon.Process.Pid)
			}
			if !slices.Equal(ended, want) || alive(agent) || alive(icon) {
				t.Errorf("it has ended %v, and not %v", ended, want)
			}
		})
	}
}

// The window of an update closes, and Windows gives it five seconds for the way back: none of them is for the picture of an icon.
func TestTheIconHasNoTimeWhenTheWindowCloses(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	b.waits = &Waits{Start: 2 * time.Second, Door: time.Minute, Server: time.Second}
	b.installed(d, nil)
	o := b.optionsOf(b.program(lostAgent))
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	const id = -7392
	var closed time.Time
	real, end := processes, terminate
	defer func() { processes, terminate = real, end }()
	terminate = func(p process) bool { return p.id == id || end(p) }
	b.event = func(line string, command bool) {
		if command && strings.Contains(line, "/run /tn dmc-agent") && closed.IsZero() {
			icon := process{id: id, path: b.target(), args: []string{wordIcon}} // it never goes by itself
			processes = func() []process { return append(real(), icon) }
			closed = time.Now()
			time.AfterFunc(300*time.Millisecond, func() { cancel(ErrGone) })
		}
	}
	if code := Install(ctx, o); code != Away {
		t.Errorf("it ends with %d:\n%s", code, b.text())
	}
	b.event = nil
	if took := time.Since(closed); closed.IsZero() || took > 4*time.Second {
		t.Errorf("the way back took %s", took)
	}
	if is, _ := os.ReadFile(b.target()); string(is) != goodAgent || !b.works() {
		t.Errorf("the program is %q, runs: %v", is, b.works())
	}
}

// Start at Sign-In is off in the menu of the icon. Windows starts such a task for nobody.
func TestATaskThatIsOff(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	o := b.installed(d, nil)
	off := func() bool { return strings.Contains(b.service(), "<Enabled>false</Enabled>") }
	_, err := b.system(t.Context(), ofWindows("schtasks.exe"), "/change", "/tn", agentName, "/disable")
	must(t, err)
	if !off() {
		t.Fatal("it is not off")
	}

	b.kill()
	Wake(t.Context(), o)
	if !b.works() || !off() {
		t.Errorf("after a connect the agent runs: %v, and its task is off: %v", b.works(), off())
	}

	b.program(lostAgent)
	b.ends(Away, o)
	b.has("The one before is back, and runs")
	if !b.works() || !off() {
		t.Errorf("after an update that failed the agent runs: %v, and its task is off: %v", b.works(), off())
	}

	b.program(goodAgent)
	b.forget()
	b.ends(OK, o)
	b.has("In place: ", "(starts at sign-in). Start at Sign-In was off. It is on again.\n")
	if !b.works() || off() {
		t.Errorf("after an install the agent runs: %v, and its task is off: %v", b.works(), off())
	}
}

// turns does with both tasks what the menu of the icon does.
func (b *bench) turns(how string) {
	b.Helper()
	for _, name := range []string{agentName, serverName} {
		_, err := b.system(b.Context(), ofWindows("schtasks.exe"), "/change", "/tn", name, how)
		must(b.T, err)
	}
}

func isOff(name string) bool { return strings.Contains(tasks[name], "<Enabled>false</Enabled>") }

// The menu turns both tasks off, and so they are turned on together. It never says that Start at Sign-In is on while one of them is off.
func TestBothTasksAreTurnedOnTogether(t *testing.T) {
	const on = "Start at Sign-In was off. It is on again."
	for name, c := range map[string]struct {
		change func(b *bench) // after both were turned off
		next   string         // the program that is installed then
		code   int
		off    bool // both, afterwards
		says   string
	}{
		"the same version":  {nil, goodAgent, OK, false, "In place: "},
		"another version":   {nil, otherAgent, OK, false, "Updated: "},
		"the task is wrong": {func(b *bench) { b.spoil() }, goodAgent, OK, false, "Repaired: "},
		"only the server's": {func(b *bench) {
			b.system(b.Context(), ofWindows("schtasks.exe"), "/change", "/tn", agentName, "/enable")
		}, goodAgent, OK, false, "In place: "},
		"the server is ended":    {func(b *bench) { server.Close(); server = nil }, goodAgent, OK, false, "In place: "},
		"one that is not let in": {nil, lostAgent, Away, true, "The one before is back, and runs"},
		"one stays off": {func(b *bench) {
			b.reply = func(line string) (string, error, bool) {
				return "", errors.New("Access is denied."), strings.HasSuffix(line, "/change /tn "+serverName+" /enable")
			}
		}, goodAgent, Away, true, "Start at Sign-In cannot be turned on for the task dmc-ssh: Access is denied.. The agent that is there goes on"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			o := b.withServer()
			b.turns("/disable")
			if c.change != nil {
				c.change(b)
			}
			b.program(c.next)
			o.Terminal = false
			b.forget()
			b.ends(c.code, o)
			if b.has(c.says); isOff(agentName) != c.off || isOff(serverName) != c.off {
				t.Errorf("off are the agent: %v, and the server: %v\n%s", isOff(agentName), isOff(serverName), b.text())
			}
			if c.off {
				b.hasNot(on)
			} else {
				b.has(on)
			}
			if b.hasNot("SSH server for jobs?", "missing or not as it has to be"); !b.works() || server == nil {
				t.Errorf("the agent runs: %v, and the server: %v\n%s", b.works(), server != nil, b.text())
			}
		})
	}
}

// A session goes through the agent, so the update asks. What a yes does to Start at Sign-In stands in the question.
func TestTheQuestionSaysWhatIsTurnedOn(t *testing.T) {
	for answer, how := range map[string]string{"y": "Updated: ", "n": "Left as it was: "} {
		t.Run(answer, func(t *testing.T) {
			b := newBench(t)
			o := b.withServer()
			b.turns("/disable")
			port, conns := sshServer(t) // one whose connections last
			own := b.own()
			own.SSHPort = &port
			must(t, own.Save(b.files.Config))
			session, other := dial(t, port), <-conns
			defer other.Close()
			defer session.Close()
			b.program(otherAgent)
			b.answers = []string{answer}
			b.forget()
			b.ends(OK, o)
			b.has("Jobs of dmc run --there go on. Start at Sign-In is off, and a yes turns it on again. Update it?", how)
			if isOff(agentName) != (answer == "n") || isOff(serverName) != (answer == "n") {
				t.Errorf("off are the agent: %v, and the server: %v", isOff(agentName), isOff(serverName))
			}
			if answer == "n" {
				b.hasNot("It is on again", "SSH server for jobs?")
			}
		})
	}
}

// The update was not wanted, so both are still off, and the server for jobs does not answer. Its repair turns them on, and says so before.
func TestARepairOfTheServerSaysWhatIsTurnedOn(t *testing.T) {
	for _, answer := range []string{"y", "n"} {
		t.Run(answer, func(t *testing.T) {
			b := newBench(t)
			o := b.withServer()
			b.turns("/disable")
			server.Close()
			server = nil
			port, conns := sshServer(t)
			own := b.own()
			own.SSHPort = &port
			must(t, own.Save(b.files.Config))
			session, other := dial(t, port), <-conns
			defer other.Close()
			defer session.Close()
			b.program(otherAgent)
			b.answers = []string{"n", answer}
			b.forget()
			b.ends(OK, o)
			b.has("Left as it was: ", "It does not answer, and Start at Sign-In is off", "Start at Sign-In is off. It is turned on again, for the agent and for this server.", "Repair the SSH server for jobs?")
			if isOff(agentName) != (answer == "n") || isOff(serverName) != (answer == "n") || (server == nil) != (answer == "n") {
				t.Errorf("off are the agent: %v, and the server: %v, which runs: %v", isOff(agentName), isOff(serverName), server != nil)
			}
			if answer == "y" {
				b.has("Start at Sign-In was off. It is on again.")
			} else {
				b.hasNot("It is on again")
			}
		})
	}
}

// A code that is refused takes back what the line has done, and that is said too.
func TestARefusedCodeTurnsThemOffAgain(t *testing.T) {
	for name, next := range map[string]string{"the same version": goodAgent, "another version": otherAgent} {
		t.Run(name, func(t *testing.T) {
			b, d := newBench(t), newDoor(t)
			o := b.withServer()
			b.turns("/disable")
			o.Self, o.Join, o.Terminal = b.program(next), d.code("win-3"), false
			d.refuses = "not now"
			b.forget()
			b.ends(Away, o)
			if b.has("Start at Sign-In is off again."); !isOff(agentName) || !isOff(serverName) || !b.works() {
				t.Errorf("off are the agent: %v, and the server: %v; the agent runs: %v", isOff(agentName), isOff(serverName), b.works())
			}
		})
	}
}

// The agent starts at the sign-in for good when this fails, against what somebody has chosen.
func TestATaskThatCannotBeTurnedOffAgain(t *testing.T) {
	const says = "the task dmc-agent starts at the sign-in now, and could not be turned off again: Access is denied. To turn it off: schtasks /change /tn dmc-agent /disable"
	b, d := newBench(t), newDoor(t)
	o := b.installed(d, nil)
	for what, starts := range map[string]func(){
		"a connect":                 func() { b.kill(); Wake(t.Context(), o) },
		"an update that has failed": func() { b.program(lostAgent); b.ends(Away, o) },
	} {
		_, err := b.system(t.Context(), ofWindows("schtasks.exe"), "/change", "/tn", agentName, "/disable")
		must(t, err)
		b.forget()
		b.reply = func(line string) (string, error, bool) {
			return "", errors.New("Access is denied"), strings.HasSuffix(line, "/disable")
		}
		starts()
		b.reply = nil
		if !strings.Contains(b.text(), says) || !b.works() {
			t.Errorf("after %s the agent runs: %v, and it says\n%s", what, b.works(), b.text())
		}
	}
}
