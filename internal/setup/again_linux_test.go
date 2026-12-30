package setup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
)

func (b *bench) link(to, at string) {
	b.Helper()
	must(b.T, os.Symlink(to, at))
}

// linked puts the home folder behind a link, as on a system where /home is one.
func (b *bench) linked() {
	b.Helper()
	real := filepath.Join(b.dir, "var")
	must(b.T, os.Rename(b.home, real))
	b.link(real, b.home)
}

// Linux says the path of a program without the links on the way to it, and the update has to find itself all the same.
func TestAnUpdateInAHomeBehindALink(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	b.linked()
	o := b.installed(d, nil)
	b.program(otherAgent)
	o.Terminal = false
	b.ends(Unasked, o)
	b.has("Updated: " + b.target())
	if c, _ := os.ReadFile(b.target()); string(c) != otherAgent {
		t.Errorf("the program is %q", c)
	}
	if st, _ := (&setup{Options: o}).status(); st == nil || st.Version != otherAgent {
		t.Errorf("the one at work is %+v", st)
	}
}

// The word of the unit is not enough.
func TestAnUpdateThatHasDoneNothing(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	o := b.installed(d, nil)
	b.program(otherAgent)
	b.reply = func(line string) (string, error, bool) {
		if !strings.HasPrefix(line, "systemd-run ") {
			return "", nil, false
		}
		must(b.T, os.WriteFile(wordsName(b.target()), []byte(swapped+"\n"), 0o600))
		return "", nil, true
	}
	o.Terminal = false
	b.ends(Away, o)
	b.has("The agent was not installed: the update has ended, and " + b.target() + " is still another program. That one goes on\n")
	b.hasNot("Updated")
	if _, err := os.Lstat(stagedName(b.target())); err == nil {
		t.Error("the new file is left")
	}
}

func TestAnUpdateThatCannotBegin(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	o := b.installed(d, nil)
	before := b.snapshot()
	b.program(otherAgent)
	b.reply = func(line string) (string, error, bool) {
		return "", errors.New("systemd-run: exit status 1: no room"), strings.HasPrefix(line, "systemd-run ")
	}
	b.ends(Away, o)
	b.has("The agent was not installed: the one before stays, because the update could not be started: systemd-run: exit status 1: no room\n")
	b.same(before)
}

// An update that has failed keeps the name of the unit until somebody clears it, and the next one needs it.
func TestAnUpdateAfterOneThatFailed(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	o := b.installed(d, nil)
	o.Terminal = false
	b.program(lostAgent)
	b.ends(Away, o)
	b.has("The agent was not installed: the door has not let the new version in within ", ". The one before is back, and runs\n")
	b.program(otherAgent)
	b.ends(Unasked, o)
	if c, _ := os.ReadFile(b.target()); string(c) != otherAgent {
		t.Errorf("the program is %q", c)
	}
}

// The unit of the update is all that knows how it went, and nobody reads its journal. When it does not say it, somebody has to look.
func TestTheEndOfAnUpdateIsSaid(t *testing.T) {
	const more = "journalctl --user -u dmc-agent-update says more"
	for name, c := range map[string]struct {
		change func(b *bench)
		says   []string
		works  bool
	}{
		"the way back fails": {func(b *bench) {
			b.reply = func(line string) (string, error, bool) { // only the new one starts
				text, _ := os.ReadFile(b.target())
				return "", errors.New("start failed"), strings.HasSuffix(line, " start dmc-agent.service") && string(text) == goodAgent
			}
		}, []string{"Not all could be taken back: the agent of before was not started again: start failed. To start it: systemctl --user start dmc-agent"}, false},
		"it says nothing": {func(*bench) { update.dies = true },
			[]string{"The agent was not installed: the one before stays, because the new one could not be started or was ended. " + more}, true},
		"it says nothing, and a signal has ended it": {func(*bench) { update.dies, update.quietly = true, true },
			[]string{"The agent was not installed: the one before stays, because the new one could not be started or was ended. " + more}, true},
		"it says nothing, and has changed the program": {func(b *bench) {
			update.dies = true
			b.reply = func(line string) (string, error, bool) {
				if strings.HasPrefix(line, "systemd-run ") {
					must(b.T, os.WriteFile(b.target(), []byte("half of it"), 0o700))
				}
				return "", nil, false
			}
		}, []string{"the update was ended before it was done. An agent runs, and ", " may be another program than before. " + more}, true},
		"it says nothing, and no agent runs": {func(b *bench) {
			update.dies = true
			b.reply = func(line string) (string, error, bool) {
				if strings.HasPrefix(line, "systemd-run ") {
					b.kill()
				}
				return "", errors.New("start failed"), strings.HasSuffix(line, " start dmc-agent.service")
			}
		}, []string{"the update was ended before it was done. No agent runs. Type the same line again, which puts it right. " + more}, false},
	} {
		t.Run(name, func(t *testing.T) {
			b, d := newBench(t), newDoor(t)
			o := b.installed(d, nil)
			b.program(lostAgent)
			o.Terminal = false
			must(t, os.WriteFile(wordsName(b.target()), []byte("words of an update before"), 0o600))
			c.change(b)
			b.ends(Away, o)
			b.reply = nil
			b.has(c.says...)
			b.hasNot("words of an update before")
			if !strings.Contains(c.says[0], "the one before stays") {
				b.hasNot("the one before stays")
			}
			if b.works() != c.works || there(wordsName(b.target())) {
				t.Errorf("the agent runs: %v, and the words are left: %v", b.works(), there(wordsName(b.target())))
			}
		})
	}
}

// systemd-run can give an error for a unit that runs: the bus of a busy computer answers too late.
func TestAnErrorOfAnUpdateThatRuns(t *testing.T) {
	const late = "systemd-run: exit status 1: Connection timed out"
	for name, c := range map[string]struct {
		next  string
		code  int
		fails bool // the way back
		runs  bool // the unit, after all
		kills bool // the agent of before has ended meanwhile
		says  string
	}{
		"it works":           {otherAgent, Unasked, false, true, false, "Updated: "},
		"it is not let in":   {lostAgent, Away, false, true, false, ". The one before is back, and runs\n"},
		"the way back fails": {lostAgent, Away, true, true, false, "Not all could be taken back: the agent of before was not started again: start failed. To start it: systemctl --user start dmc-agent"},
		"no agent is left":   {otherAgent, Away, false, false, true, "The agent was not installed: the update did not end as it should: " + late + ". No agent runs. Type the same line again, which puts it right. journalctl --user -u dmc-agent-update says more\n"},
	} {
		t.Run(name, func(t *testing.T) {
			b, d := newBench(t), newDoor(t)
			o := b.installed(d, nil)
			b.program(c.next)
			o.Terminal = false
			b.reply = func(line string) (string, error, bool) {
				if strings.HasPrefix(line, "systemd-run ") {
					if c.runs {
						b.system(t.Context(), "systemd-run", "--user", "--quiet", "--unit=dmc-agent-update", "--property=ExecStopPost="+afterUpdate, stagedName(b.target()), SwapWord)
					}
					if c.kills {
						b.kill()
					}
					return "", errors.New(late), true
				}
				text, _ := os.ReadFile(b.target())
				return "", errors.New("start failed"), c.fails && strings.HasSuffix(line, " start dmc-agent.service") && string(text) == goodAgent
			}
			b.ends(c.code, o)
			b.reply = nil
			b.has(c.says)
			b.hasNot("the one before stays")
			if b.works() == (c.fails || c.kills) {
				t.Errorf("the agent runs: %v", b.works())
			}
		})
	}
}

// Who presses Ctrl-C wants the update to stop. A session that is cut does not: the unit goes on without it.
func TestAnUpdateWhoseSessionIsCut(t *testing.T) {
	for name, c := range map[string]struct {
		cause error
		is    string
	}{"Ctrl-C": {nil, goodAgent}, "the session is cut": {ErrGone, otherAgent}} {
		t.Run(name, func(t *testing.T) {
			b, d := newBench(t), newDoor(t)
			b.waits = &Waits{Start: 2 * time.Second, Door: 5 * time.Second, Server: time.Second}
			b.installed(d, nil)
			b.mu.Lock()
			b.mute = b.began + 1 // the new one needs a while
			b.mu.Unlock()
			o := b.optionsOf(b.program(otherAgent))
			o.Terminal = false
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			b.event = func(line string, command bool) {
				if command && strings.HasPrefix(line, "systemd-run ") {
					time.AfterFunc(700*time.Millisecond, func() { cancel(c.cause) })
					time.AfterFunc(1500*time.Millisecond, func() { b.mu.Lock(); b.mute = 0; b.mu.Unlock() })
				}
			}
			Install(ctx, o)
			b.updateEnds()
			b.event = nil
			if is, _ := os.ReadFile(b.target()); string(is) != c.is || !b.works() {
				t.Errorf("the program is %q, runs: %v\n%s", is, b.works(), b.text())
			}
		})
	}
}

// Some file systems have no locks. That is no reason to leave a computer as it is, but whoever installs has to know it.
func TestWhereNothingKeepsASecondOneAway(t *testing.T) {
	said := ""
	o := turnIn(filepath.Join(t.TempDir(), "none"))
	o.Say = func(line string) { said += line }
	if !o.take(0) || !strings.HasPrefix(said, "Nothing keeps a second install, update or uninstall of dmc-agent away here (open ") || !strings.HasSuffix(said, "). Do not start one until this has ended.") {
		t.Errorf("it says %q", said)
	}
	o.turn.give()
}

// Between the program that asks for an update and the unit that makes it, somebody else can begin.
func TestAnotherInstallBetweenAProgramAndItsUnit(t *testing.T) {
	was := unitMost
	unitMost = 300 * time.Millisecond
	defer func() { unitMost = was }()
	for name, c := range map[string]struct {
		at   func(b *bench, line string) bool // when the other one begins
		is   string
		code int
		says string
	}{
		"before the unit": {func(_ *bench, line string) bool { return strings.HasPrefix(line, "systemd-run ") }, goodAgent, Away,
			"The agent was not installed: nobody can tell here how the update has ended, because " + takenThen + "\n"},
		"after it": {func(b *bench, line string) bool {
			if update.ended == nil || !strings.Contains(line, " show dmc-agent-update") {
				return false
			}
			b.turn.Unlock() // the unit says things too on its way to its end
			defer b.turn.Lock()
			b.updateEnds()
			return true
		}, otherAgent, Failed, ". This ends here, because " + takenThen + ".\n"},
	} {
		t.Run(name, func(t *testing.T) {
			b, d := newBench(t), newDoor(t)
			b.installed(d, nil)
			o := b.optionsOf(b.program(otherAgent))
			o.Terminal = false
			other := o
			other.turn = new(turn)
			defer other.turn.give()
			begun := false
			b.event = func(line string, command bool) {
				if command && !begun && c.at(b, line) {
					if begun = true; !other.take(0) {
						t.Error("it is not its turn")
					}
				}
			}
			b.ends(c.code, o)
			b.updateEnds()
			b.has(c.says)
			b.hasNot("Checked again")
			if is, _ := os.ReadFile(b.target()); string(is) != c.is || !b.works() {
				t.Errorf("the program is %q, runs: %v", is, b.works())
			}
		})
	}
}

// The unit of an update can be ended by force at any moment. Then systemd starts the agent again, which nobody else would.
func TestAnUpdateThatIsEndedByForce(t *testing.T) {
	const starts = "systemctl --user start dmc-agent.service"
	for name, c := range map[string]struct {
		before func(line string) bool // the command that does not come any more
		is     string
		says   string
	}{
		"before the stop": {func(line string) bool { return strings.HasSuffix(line, " stop dmc-agent.service") }, goodAgent,
			"The agent was not installed: the one before stays, because the new one could not be started or was ended. "},
		"before the start": {func(line string) bool { return line == starts }, otherAgent,
			"The agent was not installed: the update was ended before it was done. An agent runs, and "},
	} {
		t.Run(name, func(t *testing.T) {
			b, d := newBench(t), newDoor(t)
			b.installed(d, nil)
			o := b.optionsOf(b.program(otherAgent))
			o.Terminal = false
			done := false
			b.event = func(line string, command bool) {
				if command && !done && c.before(line) {
					done = true
					runtime.Goexit()
				}
			}
			b.ends(Away, o)
			b.has(c.says)
			b.hasNot("No agent runs")
			if is, _ := os.ReadFile(b.target()); string(is) != c.is || !b.works() {
				t.Errorf("the program is %q, runs: %v", is, b.works())
			}
			b.event = nil
			b.forget()
			b.ends(Unasked, o) // the same line again
			b.has("Checked again: agent runs, controller takes its reports.")
		})
	}

	// One that has come to its end by itself has left all as it has to be, also when somebody stops the agent then.
	b, d := newBench(t), newDoor(t)
	b.installed(d, nil)
	for _, c := range []struct {
		code, status string
		starts       bool
	}{{"exited", "0", false}, {"exited", "1", false}, {"exited", "2", true}, {"killed", "9", true}, {"", "", true}} { // Go ends with 2 when it breaks
		b.kill()
		if b.afterwards(afterUpdate, c.code, c.status); b.works() != c.starts {
			t.Errorf("after %s %s the agent runs: %v", c.code, c.status, b.works())
		}
	}
}

func TestUninstallSeesAJobInAHomeBehindALink(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	b.linked()
	o := b.installed(d, nil)
	must(t, os.Remove(b.target()))
	must(t, copyFile(os.Args[0], b.target()))
	job := b.sleeper(b.target(), "hold", "not a name")
	b.waitsFor(1, func(path string) bool { return strings.HasPrefix(path, b.dir) })
	o.Terminal = false
	before := b.service()
	if code := Uninstall(t.Context(), o); code != Unasked {
		t.Errorf("it ends with %d", code)
	}
	b.has(fmt.Sprintf("Jobs run here: one of dmc run --there, process %d. They end when dmc-agent is taken away.", job.Process.Pid))
	if _, err := os.Lstat(b.target()); err != nil || b.service() != before {
		t.Errorf("something was taken away: %v", err)
	}
}

func TestCtrlCAtAQuestion(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	o := b.installed(d, nil)
	port, _ := sshServer(t)
	b.sshPort(port)
	linux.linger = true
	o.Key, o.Docker = publicKey(t, 1), true
	must(t, os.Mkdir(filepath.Join(b.home, ".ssh"), 0o700))
	must(t, os.WriteFile(filepath.Join(b.home, ".ssh", "authorized_keys"), []byte(o.Key.line()), 0o600))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	o.Ask = func(_ context.Context, question string) string { b.say(question); cancel(); return "" }
	if code := Install(ctx, o); code != Failed {
		t.Errorf("it ends with %d", code)
	}
	b.has("Stopped. What was not done until now is not done. The same line again goes on with it.\n", "SSH server answers, the key is in place.",
		"Ready for Linux jobs, also while nobody is signed in. No container jobs: Docker is not installed.\n")
}

// ---- names with a space ----

func TestCommand(t *testing.T) {
	for want, c := range map[string]command{
		"sudo apt-get install docker.io":           installDocker,
		"sudo usermod -aG docker 'anna smith'":     {"sudo", "usermod", "-aG", "docker", "anna smith"},
		`sudo usermod -aG docker 'anna o'\''hara'`: {"sudo", "usermod", "-aG", "docker", "anna o'hara"},
		"sudo usermod -aG docker anna.smith-2":     {"sudo", "usermod", "-aG", "docker", "anna.smith-2"},
		"echo ''":                                  {"echo", ""},
	} {
		if c.String() != want {
			t.Errorf("%q becomes %s", []string(c), c)
		}
	}
}

func TestAnAccountWithASpace(t *testing.T) {
	b := newBench(t)
	b.tool("docker")
	linux.docker, linux.dockErr = "permission denied while trying to connect", errors.New("exit status 1")
	b.put("/dev/kvm", "", 0)
	var ran []string
	o := b.options()
	o.Docker, o.Key = true, publicKey(t, 1)
	o.System.Show = func(_ context.Context, name string, args ...string) error {
		ran = append([]string{name}, args...)
		return nil
	}
	s, _ := begin(o)
	s.user, linux.name = "anna smith", "anna smith"
	for _, p := range s.parts(t.Context()) {
		switch p.Name {
		case "Docker right":
			if p.ask.what != "sudo usermod -aG docker 'anna smith'" {
				t.Errorf("it shows %s", p.ask.what)
			}
			must(t, p.do(t.Context()))
		case "KVM":
			if !strings.Contains(p.Text, "sudo usermod -aG kvm 'anna smith', then") {
				t.Errorf("it says %s", p.Text)
			}
		}
	}
	if !slices.Equal(ran, []string{"sudo", "usermod", "-aG", "docker", "anna smith"}) {
		t.Errorf("it has run %q", ran)
	}
}

// ---- the file that sshd reads its keys from ----

func TestOnlyTheFirstLineForTheKeysCounts(t *testing.T) {
	b := newBench(t)
	o := b.options()
	o.Key = publicKey(t, 1)
	s, _ := begin(o)
	b.put("/etc/ssh/sshd_config", "Include /etc/ssh/sshd_config.d/*.conf\nAuthorizedKeysFile .ssh/authorized_keys\n", 0o644)
	if p := s.keyForJobs(); p.ask == nil {
		t.Errorf("one line with the usual file: %+v", p.Step)
	}
	b.put("/etc/ssh/sshd_config.d/10-a.conf", "AuthorizedKeysFile /etc/ssh/keys/%u /etc/ssh/more/%u\n", 0o644)
	if v := sshdValues(b.root, "AuthorizedKeysFile"); !slices.Equal(v, []string{"/etc/ssh/keys/%u", "/etc/ssh/more/%u"}) {
		t.Errorf("the files are %q", v)
	}
	if p := s.keyForJobs(); p.ask != nil || !strings.Contains(p.Text, "the SSH server here reads its keys from /etc/ssh/keys/%u /etc/ssh/more/%u, and not from ") {
		t.Errorf("sshd reads another file, and it says: %+v", p.Step)
	}
}

// ---- a unit that is of somebody else ----

func TestAUnitOfAnotherProgram(t *testing.T) {
	const ours = "ExecStart=%h/.local/bin/dmc-agent run\n"
	for name, c := range map[string]struct {
		text  string
		other string // empty: it is ours
	}{
		"as it is written":     {unitText, ""},
		"with spaces":          {"[Service]\n  ExecStart = %h/.local/bin/dmc-agent run \n", ""},
		"another with spaces":  {"[Service]\nExecStart = /opt/other/agent serve\n", "/opt/other/agent serve"},
		"nothing to start":     {"[Service]\nType=oneshot\n", "unknown"},
		"empty":                {"", "unknown"},
		"only in a comment":    {"[Service]\n#" + ours, "unknown"},
		"taken back":           {"[Service]\n" + ours + "ExecStart=\n", "unknown"},
		"ours before another":  {"[Service]\n" + ours + "ExecStart=/opt/other/agent serve\n", "/opt/other/agent serve"},
		"another before ours":  {"[Service]\nExecStart=/opt/other/agent serve\n" + ours, "/opt/other/agent serve"},
		"goes on in a line":    {"[Service]\nExecStart=\\\n/opt/other/agent serve\n", `\`},
		"another way to start": {"[Service]\nExecStart=/opt/other/dmc-agent run --fast\n", "/opt/other/dmc-agent run --fast"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			must(t, os.MkdirAll(filepath.Dir(b.unit()), 0o755))
			must(t, os.WriteFile(b.unit(), []byte(c.text), 0o644))
			s, _ := begin(b.options())
			if d, err := s.defined(t.Context(), agentName); err != nil || !d.there || d.other != c.other {
				t.Fatalf("%+v, %v", d, err)
			}
			if c.other != "" {
				b.staysAsItIs()
			}
		})
	}
	for name, to := range map[string]func(b *bench) string{
		"kept away":      func(*bench) string { return "/dev/null" },
		"nothing behind": func(b *bench) string { return filepath.Join(b.dir, "gone") },
		"a file of ours": func(b *bench) string {
			b.put("/dmc-agent.service", unitText, 0o644)
			return b.root + "/dmc-agent.service"
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			must(t, os.MkdirAll(filepath.Dir(b.unit()), 0o755))
			at := to(b)
			b.link(at, b.unit())
			b.staysAsItIs()
			b.has(b.unit() + " is no file, but leads to " + at)
			if now, err := os.Readlink(b.unit()); err != nil || now != at {
				t.Errorf("the link leads to %q, %v", now, err)
			}
		})
	}
}

// staysAsItIs installs and uninstalls beside a unit of another program.
func (b *bench) staysAsItIs() {
	b.Helper()
	before := b.snapshot()
	b.ends(Away, b.options())
	b.has("has the name dmc-agent and is of another program: ")
	Uninstall(b.Context(), b.options())
	b.has("It stays.")
	b.same(before)
	if c := b.changes(); len(c) > 0 {
		b.Errorf("it has run %q", c)
	}
}

// ---- agent.toml in a folder that somebody has chosen ----

// shell is a new one of the user: another XDG_CONFIG_HOME, and the files that a command finds there.
func (b *bench) shell(config string) Options {
	b.Helper()
	b.Setenv("XDG_CONFIG_HOME", config)
	files, err := host.UserFiles()
	must(b.T, err)
	b.files = Files(files, b.home)
	return b.options()
}

// The service does not get the environment of who has installed it, and nobody has to install or remove it from the same shell again.
func TestAFolderForSettingsOfTheUser(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	config := filepath.Join(b.dir, `my "own" 100% \h`)
	own := filepath.Join(config, "dmc-agent", "agent.toml")
	o := b.shell(config)
	o.Terminal, o.Join = false, d.code("linux-2")
	b.ends(Unasked, o)
	b.has("Connected: the controller took the first report of linux-2 at ", "controller takes its reports")
	if _, err := os.Lstat(own); err != nil {
		t.Fatalf("agent.toml: %v", err)
	}
	began := b.began

	for _, other := range []string{"", filepath.Join(b.dir, "another")} {
		again := b.shell(other)
		if b.files.Config != own {
			t.Fatalf("a command from another shell takes %s", b.files.Config)
		}
		again.Terminal, again.Join = false, o.Join
		b.forget()
		b.ends(Unasked, again)
		b.has("used here before, for linux-2: this is a repair", "In place: ")
		if b.began != began {
			t.Error("what was right was started again")
		}
	}

	again := b.shell("")
	b.program(otherAgent)
	again.Terminal = false
	b.forget()
	b.ends(Unasked, again)
	b.has("Updated: ", "controller takes its reports")
	if b.config() != own {
		t.Errorf("after the update the agent reads %s", b.config())
	}

	if code := Uninstall(t.Context(), b.shell("")); code != OK {
		t.Errorf("uninstall ends with %d:\n%s", code, b.text())
	}
	b.has("dmc agent remove linux-2")
	if _, err := os.Lstat(filepath.Dir(own)); err == nil {
		t.Error("the settings are still there")
	}
}

func TestWhereTheAgentHasItsSettings(t *testing.T) {
	const starts = "[Service]\nExecStart=%h/.local/bin/dmc-agent run\n"
	for name, c := range map[string]struct {
		unit   string // empty: there is none
		has    string // a folder with an agent.toml
		config string // under the folder of the test
	}{
		"no unit":                 {"", "home/.config", "mine"},
		"the unit says it":        {starts + "Environment=\"XDG_CONFIG_HOME=/srv/one\"\nEnvironment=\"XDG_CONFIG_HOME=/srv/100%% \\\"two\\\" \\\\\"\n", "mine", `/srv/100% "two" \`},
		"without quotes":          {starts + "Environment = XDG_CONFIG_HOME=/srv/one\n", "", "/srv/one"},
		"it says nothing":         {starts, "", "mine"},
		"nothing, and used there": {starts, "home/.config", "home/.config"},
		"nothing, and used here":  {starts, "mine", "mine"},
		"no whole path":           {starts + "Environment=\"XDG_CONFIG_HOME=one\"\n", "", "mine"},
		"of another program":      {"[Service]\nExecStart=/opt/other/agent serve\nEnvironment=\"XDG_CONFIG_HOME=/srv/one\"\n", "home/.config", "mine"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			in := func(config string) string {
				if !filepath.IsAbs(config) {
					config = filepath.Join(b.dir, config)
				}
				return filepath.Join(config, "dmc-agent", "agent.toml")
			}
			if c.unit != "" {
				must(t, os.MkdirAll(filepath.Dir(b.unit()), 0o755))
				must(t, os.WriteFile(b.unit(), []byte(c.unit), 0o644))
			}
			if c.has != "" {
				must(t, os.MkdirAll(filepath.Dir(in(c.has)), 0o700))
				must(t, os.WriteFile(in(c.has), nil, 0o600))
			}
			if b.shell(filepath.Join(b.dir, "mine")); b.files.Config != in(c.config) || b.files.Pause != filepath.Join(filepath.Dir(in(c.config)), "pause.json") {
				t.Errorf("it is %s, and %s", b.files.Config, b.files.Pause)
			}
		})
	}
}

// ---- rights ----

// staysThere lets nobody remove the unit.
func (b *bench) staysThere() {
	if os.Geteuid() == 0 {
		b.Skip("root may remove everything")
	}
	dir := filepath.Dir(b.unit())
	b.Cleanup(func() { os.Chmod(dir, 0o755) })
	b.reply = func(line string) (string, error, bool) {
		if strings.Contains(line, " disable ") {
			os.Chmod(dir, 0o500)
		}
		return "", nil, false
	}
}

// The other one of root and a normal user is a copy of this test. Root of a user namespace is no root for the rest of the computer.
func TestTheRightsOfRoot(t *testing.T) {
	root, user := RealSystem().Refuse, func() string { return "" }
	other := func(is *syscall.SysProcAttr) func() string {
		c := exec.Command("/proc/self/exe")
		c.Env, c.SysProcAttr = append(os.Environ(), "DMC_TEST_RIGHTS=1"), is
		out, err := c.Output()
		if err != nil {
			t.Skip("nobody else can be asked here: ", err)
		}
		return func() string { return string(out) }
	}
	if os.Geteuid() == 0 {
		user = other(&syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 65534, Gid: 65534}})
	} else {
		user = root
		one := []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}}
		root = other(&syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUSER, UidMappings: one})
	}
	if got := root(); got != "Type this as the person who uses this computer, without sudo." {
		t.Errorf("as root: %q", got)
	}
	if got := user(); got != "" {
		t.Errorf("as a user: %q", got)
	}
}

// A no to the key leaves the port away: the agent would else carry sessions that nobody has agreed to.
func TestNoPortWithoutTheKey(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	linux.linger = true
	port, _ := sshServer(t)
	b.sshPort(port)
	o := b.options()
	o.Join, o.Key = d.code("linux-2"), publicKey(t, 1)
	b.answers = []string{"n"}
	b.ends(OK, o)
	b.has("Add the key? [y/N] n", "SSH server answers", "takes no job: the key for jobs is missing")
	if c := b.own(); c.SSHPort != nil {
		t.Errorf("ssh_port is %d", *c.SSHPort)
	}
}

// ---- Ctrl-C ----

// anotherTerminal is as good as one: a Ctrl-C goes to the programs in the group of the one that is in front.
func anotherTerminal() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }

func hearCtrlC() {}

func pressCtrlC() error { return syscall.Kill(0, syscall.SIGINT) }

// The one before is kept under another name, and somebody can go back with it. That name goes to the version after it meanwhile.
func TestBackWithTheOneBefore(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	b.installed(d, nil)
	o := b.optionsOf(b.program(otherAgent))
	o.Terminal = false
	b.ends(Unasked, o)
	b.forget()
	o = b.optionsOf(beforeName(b.target(), 0))
	o.Terminal = false
	b.ends(Unasked, o)
	b.has("Updated: " + b.target())
	b.runsHere(goodAgent)
	if is, _ := os.ReadFile(beforeName(b.target(), 0)); string(is) != otherAgent {
		t.Errorf("the one before is %q now", is)
	}
}

// The bus of the user can go away for good. Then nobody looks for the unit any more.
func TestAUnitThatNobodyCanSee(t *testing.T) {
	was := unseenMost
	unseenMost = 500 * time.Millisecond
	t.Cleanup(func() { unseenMost = was })
	b, _, o := runsOne(t)
	asked := 0
	b.reply = func(line string) (string, error, bool) {
		if strings.HasPrefix(line, "systemd-run ") {
			return "", nil, true
		}
		if strings.Contains(line, " show dmc-agent-update") {
			asked++
			return "", errors.New("no bus"), true
		}
		return "", nil, false
	}
	done := make(chan error, 1)
	go func() { done <- b.renews(o, b.brings(ofVersion(goodAgent, "0.0.2"))) }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "no bus") || asked < 2 {
			t.Errorf("%v, asked %d times", err, asked)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("it asks for ever")
	}
}

// When the program of before cannot start its agent for as long as it tries, systemd does it once more after the end of the unit.
func TestTheEndOfAUnitThatHasLeftNoAgent(t *testing.T) {
	was := backMost
	backMost = time.Second
	t.Cleanup(func() { backMost = was })
	b, _, o := runsOne(t)
	b.waits = &Waits{Start: 300 * time.Millisecond, Door: 300 * time.Millisecond, Server: time.Second}
	const before = "good, version 0.0.1"
	b.reply = func(line string) (string, error, bool) {
		update.Lock()
		over := strings.Contains(strings.Join(update.journal, "\n"), "was not put in place")
		update.Unlock()
		return "", errors.New("start failed"), !over && b.startsIt(line, before)
	}
	b.renews(o, b.brings(ofVersion(endsAgent, "0.0.2")))
	b.updateEnds()
	b.runsHere(before)
	if l := b.update().Last; l == nil || !strings.Contains(l.Why, "The one before could not be brought back within 1 s") {
		t.Errorf("%+v", l)
	}
}
