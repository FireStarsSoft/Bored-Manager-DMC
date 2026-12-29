package setup

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// link makes a junction: that needs no rights.
func (b *bench) link(to, at string) {
	b.Helper()
	c := exec.Command(filepath.Join(filepath.Dir(conhost()), "cmd.exe"))
	c.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /c mklink /J "` + at + `" "` + to + `"`}
	if out, err := c.CombinedOutput(); err != nil {
		b.Fatalf("%v, %s", err, out)
	}
}

func gone(c *exec.Cmd) bool {
	ended := make(chan struct{})
	go func() { c.Wait(); close(ended) }()
	select {
	case <-ended:
		return true
	case <-time.After(2 * time.Second):
		return false
	}
}

// The configuration of the SSH server, line by line: with one of them wrong, too many people come in or nobody does.
func TestTheConfigurationOfTheServer(t *testing.T) {
	o := openssh{dir: `D:\100% anna`, config: "", key: `D:\100% anna\host_key`, keys: `D:\100% anna\authorized_keys`}
	want := `# Written by dmc-agent install.
Port 7423
ListenAddress 127.0.0.1
HostKey "D:/100% anna/host_key"
PidFile none
AuthorizedKeysFile "D:/100%% anna/authorized_keys"
AuthenticationMethods publickey
PasswordAuthentication no
DisableForwarding yes
AllowTcpForwarding no
AllowAgentForwarding no
PerSourcePenalties no
LoginGraceTime 20
ClientAliveInterval 15
ClientAliveCountMax 3
Subsystem sftp "D:/100% anna/` + openSSH.version + `/sftp-server.exe"
`
	if got := o.wanted(7423); got != want {
		t.Errorf("it is\n%s", got)
	}
}

// A new version of OpenSSH comes because the former one is not good enough. That one must not go on, and its sessions may.
func TestTheServerOfAFormerVersionEnds(t *testing.T) {
	b := newBench(t)
	s, _ := begin(b.options())
	former := filepath.Join(s.openssh().dir, "9.9.0.0p1-Preview")
	for _, name := range []string{"sshd.exe", "sshd-session.exe"} {
		must(t, copyFile(os.Args[0], filepath.Join(former, name)))
	}
	other := filepath.Join(b.dir, "down", "sshd.exe")
	must(t, copyFile(os.Args[0], other))
	server, session, stranger := b.sleeper(filepath.Join(former, "sshd.exe")), b.sleeper(filepath.Join(former, "sshd-session.exe")), b.sleeper(other)
	b.waitsFor(3, func(path string) bool { _, ok := within(b.dir)(path); return ok })
	s.stop(t.Context(), serverName)
	if !gone(server) {
		t.Error("the former server still runs")
	}
	if gone(session) || gone(stranger) {
		t.Error("a session or the server of another program was ended")
	}
}

// Windows says the path of a program without the links on the way to it.
func TestAFolderBehindALink(t *testing.T) {
	b := newBench(t)
	real := filepath.Join(b.dir, "another disk")
	must(t, os.Mkdir(real, 0o700))
	b.link(real, filepath.Dir(b.files.Config))
	s, _ := begin(b.options())
	must(t, copyFile(os.Args[0], s.target()))
	must(t, copyFile(os.Args[0], s.openssh().program("sshd.exe")))
	agent, hold, server := b.sleeper(s.target(), "run"), b.sleeper(s.target(), "hold", `D:\dmc-jobs\.dmc\shop-j142`), b.sleeper(s.openssh().program("sshd.exe"))
	b.waitsFor(3, func(path string) bool { _, ok := within(b.dir)(path); return ok })
	if got := s.running(); !slices.Equal(got, []string{"j142 of shop"}) {
		t.Errorf("the jobs are %q", got)
	}
	s.stop(t.Context(), agentName)
	s.stop(t.Context(), serverName)
	if !gone(agent) || !gone(server) {
		t.Error("the agent or its server still runs")
	}
	if gone(hold) {
		t.Error("the job was ended too")
	}
}

// One program that is missing does not mean that the server does not work.
func TestAFailedRepairKeepsTheProgramsThatWorked(t *testing.T) {
	for name, c := range map[string]struct {
		spoil func(b *bench) // beside the program that is missing
		says  string
	}{
		"before the server is stopped": {func(b *bench) {
			b.reply = func(line string) (string, error, bool) {
				return "", errors.New("exit status 255: line 7"), strings.Contains(line, "sshd.exe -t")
			}
		}, "the SSH server does not take its configuration"},
		"after it": {func(b *bench) {
			tasks[serverName] = strings.Replace(tasks[serverName], "IgnoreNew", "Parallel", 1)
			b.reply = func(line string) (string, error, bool) {
				if strings.Contains(line, "/create /tn dmc-ssh") {
					b.reply = nil
					return "", errors.New("Access is denied."), true
				}
				return "", nil, false
			}
		}, "Access is denied."},
		"while its folder is in use": {func(b *bench) {
			f, err := os.Open(b.ssh().program("libcrypto.dll")) // so it cannot be moved, also not after the server was stopped
			must(b.T, err)
			b.Cleanup(func() { f.Close() })
		}, "That did not work: "},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			o := b.withServer()
			must(t, os.Remove(b.ssh().program("sftp-server.exe")))
			c.spoil(b)
			was, before := tasks[serverName], b.snapshot()
			b.answers = []string{"y"}
			b.forget()
			b.ends(Failed, o)
			b.has(c.says)
			b.same(before)
			if tasks[serverName] != was || server == nil || !greets(firstPort) {
				t.Errorf("the server that worked is gone. Its task:\n%s\n%s", tasks[serverName], b.text())
			}
		})
	}
}

func TestWhatIsLeftOfTheServerIsNamed(t *testing.T) {
	b := newBench(t)
	o := b.withServer()
	tasks[serverName] = strings.Replace(tasks[serverName], "IgnoreNew", "Parallel", 1)
	b.reply = func(line string) (string, error, bool) {
		return "", errors.New("Access is denied."), strings.Contains(line, "/create /tn dmc-ssh") || strings.Contains(line, "/run /tn dmc-ssh")
	}
	b.answers = []string{"y"}
	b.ends(Failed, o)
	b.has("That did not work: Access is denied.. Not all could be taken back: a task of Windows with the name dmc-ssh is not as it was: Access is denied.. " +
		"Type the same line again, which puts it right; the server of before was not started again: Access is denied.. To start it: schtasks /run /tn dmc-ssh\n")
}

// What is said after a Ctrl-C at a question is true, and it does not end as if all had been asked.
func TestCtrlCAtAQuestion(t *testing.T) {
	b := newBench(t)
	o := b.withServer()
	b.forget()
	o.Key = publicKey(t, 2)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	o.Ask = func(_ context.Context, question string) string { b.say(question); cancel(); return "" }
	if code := Install(ctx, o); code != Failed {
		t.Errorf("it ends with %d", code)
	}
	b.has("Stopped. What was not done until now is not done. The same line again goes on with it.\n", "SSH server answers", "the key for jobs is missing")
	b.hasNot("there is no SSH server")
}

// What is printed to be typed later works in both shells of Windows, also for an account with a space in its name.
func TestACommandForBothShells(t *testing.T) {
	b := newBench(t)
	for _, name := range []string{"dmc-agent", "Anna B", "Anna O'B & co"} {
		s := &setup{Options: Options{Files: b.files}}
		s.Files.Config = filepath.Join(b.dir, name, "agent.toml")
		must(t, copyFile(os.Args[0], s.target()))
		words, want := "install --jobs AAAA+/b==", []string{"install", "--jobs", "AAAA+/b=="}
		if strings.Contains(name, " ") { // then a word with a space has these quotes
			words, want = words+` "'D:\my work'"`, append(want, `D:\my work`)
		}
		line := s.typed(words)
		file := filepath.Join(b.dir, "typed.ps1")
		must(t, os.WriteFile(file, []byte(line+"\r\n"), 0o600))
		windows := filepath.Dir(conhost())
		cmd := exec.Command(filepath.Join(windows, "cmd.exe"))
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /d /s /c "` + line + `"`} // /s: the line is taken as it stands
		shell := filepath.Join(windows, "WindowsPowerShell", "v1.0", "powershell.exe")
		for which, c := range map[string]*exec.Cmd{"cmd": cmd, "PowerShell": exec.Command(shell, "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", file)} {
			c.Env = append(os.Environ(), "DMC_TEST_WORDS=1", "PATH="+filepath.Dir(shell)+";"+windows, "PSModuleAnalysisCachePath="+filepath.Join(b.dir, "modules"))
			out, err := c.CombinedOutput()
			if got := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(out), "\r", "")), "\n"); err != nil || !slices.Equal(got, want) {
				t.Errorf("%s does not take %s\n%v, %s", which, line, err, out)
			}
		}
	}
}

// The number of a process that has ended may be that of any other program when its turn comes.
func TestAnotherProgramWithTheNumberStays(t *testing.T) {
	c := exec.Command(filepath.Join(filepath.Dir(conhost()), "cmd.exe"))
	in, err := c.StdinPipe()
	must(t, err)
	must(t, c.Start())
	defer c.Wait()
	defer in.Close()
	var here process
	for _, p := range processes() {
		if p.id == c.Process.Pid {
			here = p
		}
	}
	if terminate(process{id: here.id, path: here.path + "x"}) {
		t.Error("it was ended for another one")
	}
	if !terminate(here) {
		t.Errorf("%+v was not ended", here)
	}
}

// ---- what belongs to somebody else ----

// staysThere lets nobody remove the task.
func (b *bench) staysThere() {
	b.reply = func(line string) (string, error, bool) {
		return "", errors.New("exit status 1: Access is denied."), strings.Contains(line, "/delete")
	}
}

// Two accounts of one computer can both have an agent, in folders with the same names at their ends.
func TestATaskOfAnotherAccount(t *testing.T) {
	const other = "S-1-5-21-1-2-3-1002"
	for _, name := range []string{agentName, serverName} {
		b := newBench(t)
		s, _ := begin(b.options())
		tasks[name] = s.wanted(name)
		if d, err := s.defined(t.Context(), name); err != nil || !d.there || !d.right || d.other != "" {
			t.Errorf("%s: that of this account is %+v, %v", name, d, err)
		}
		tasks[name] = strings.ReplaceAll(tasks[name], s.sid(), other)
		if d, err := s.defined(t.Context(), name); err != nil || d.right || !strings.HasSuffix(d.other, ", for another account") {
			t.Errorf("%s: that of another account is %+v, %v", name, d, err)
		}
	}
	b := newBench(t)
	o := b.options()
	s, _ := begin(o)
	theirs := strings.ReplaceAll(s.wanted(agentName), s.sid(), other)
	tasks[agentName] = theirs
	b.ends(Away, o)
	b.has("has the name dmc-agent and is of another program: ", ", for another account. Take that one away first")
	if Uninstall(t.Context(), o); tasks[agentName] != theirs {
		t.Error("the task of another account was changed")
	}
}

func TestWhatATaskHasToBe(t *testing.T) {
	const command, arguments = `C:\Windows\System32\conhost.exe`, `--headless "D:\anna\dmc-agent.exe" run`
	text := taskText("a test", "S-1-5-21-1", command, arguments)
	right := func(text string) bool {
		t.Helper()
		k, err := readTask(text)
		must(t, err)
		return k.right(command, arguments)
	}
	if !right(text) || !right(usualLeftOut(strings.ReplaceAll(text, "\n", "\r\n"))) {
		t.Error("it is not right as it is written")
	}
	off := strings.Replace(text, "    <Enabled>true</Enabled>\n    <Exec", "    <Enabled>false</Enabled>\n    <Exec", 1)
	if off == text || !right(off) {
		t.Error("one that somebody has turned off is not right, or that was not in it")
	}
	for from, to := range map[string]string{
		"<RunLevel>LeastPrivilege<": "<RunLevel>HighestAvailable<", "InteractiveToken": "Password", "IgnoreNew": "Parallel", "PT0S": "PT72H", `D:\anna`: `D:\shop`,
		"<DisallowStartIfOnBatteries>false": "<DisallowStartIfOnBatteries>true", "<StopIfGoingOnBatteries>false": "<StopIfGoingOnBatteries>true",
		"      <Enabled>true": "      <Enabled>false",
	} {
		if changed := strings.Replace(text, from, to, 1); changed == text || right(changed) {
			t.Errorf("with %s it still counts as right, or that was not in it", to)
		}
	}
}

// Whoever owns a file can change its rights at any time. A file of another account cannot be made without the rights of an administrator.
func TestTheOwnerOfTheFileOfKeys(t *testing.T) {
	b := newBench(t)
	s, _ := begin(b.options())
	for owner, want := range map[string]bool{s.sid(): true, "S-1-5-18": true, "S-1-5-32-544": true, "S-1-5-21-1-2-3-1002": false, "S-1-1-0": false} {
		sd, err := windows.SecurityDescriptorFromString("O:" + owner + "D:P(A;;FA;;;" + s.sid() + ")(A;;FA;;;S-1-5-18)")
		must(t, err)
		if s.closes(sd) != want {
			t.Errorf("a file of %s counts as closed: %v", owner, !want)
		}
	}
}

// Windows keeps the full rights of an administrator beside those that he works with. They can be looked at, and not used.
func TestTheRightsOfAnAdministrator(t *testing.T) {
	own := windows.GetCurrentProcessToken()
	linked, err := own.GetLinkedToken()
	if err != nil {
		t.Skip("this account has only one kind of rights: ", err)
	}
	defer linked.Close()
	full, usual := linked, own
	if own.IsElevated() {
		full, usual = own, linked
	}
	if got := refuse(full); got != "Type this in an ordinary window, not as administrator." {
		t.Errorf("as administrator: %q", got)
	}
	if got := refuse(usual); got != "" {
		t.Errorf("in an ordinary window: %q", got)
	}
	if got := RealSystem().Refuse(); got != refuse(own) {
		t.Errorf("here: %q", got)
	}
}

// A no to the key leaves the port away: the agent would else carry sessions that nobody has agreed to.
func TestNoPortWithoutTheKey(t *testing.T) {
	b := newBench(t)
	o := b.withServer()
	c := b.own()
	c.SSHPort = nil
	must(t, c.Save(b.files.Config))
	o.Key = publicKey(t, 2)
	b.answers = []string{"n"}
	b.forget()
	b.ends(OK, o)
	b.has("Add the key? [y/N] n", "SSH server answers", "takes no job: the key for jobs is missing")
	if c := b.own(); c.SSHPort != nil {
		t.Errorf("ssh_port is %d", *c.SSHPort)
	}
}

// ---- Ctrl-C ----

// anotherTerminal gives a program a console of its own that nobody sees.
func anotherTerminal() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NEW_CONSOLE}
}

// hearCtrlC is for this program and those that it starts: who has started these tests may keep Ctrl-C away from them, and that is passed on.
func hearCtrlC() {
	windows.NewLazySystemDLL("kernel32.dll").NewProc("SetConsoleCtrlHandler").Call(0, 0)
}

func pressCtrlC() error { return windows.GenerateConsoleCtrlEvent(windows.CTRL_C_EVENT, 0) }

// A session with a terminal ends at once when the agent stops, and all that was typed in it. So what stops the agent does not begin there.
func TestWhatIsTypedInASessionThroughTheAgent(t *testing.T) {
	const rest = " stops that, and can be cut with the session before it is done. Type this at the computer or through Remote Desktop. Nothing was changed.\n"
	for name, c := range map[string]struct {
		change func(b *bench, o *Options)
		run    func(context.Context, Options) int
		code   int
		says   string
	}{
		"uninstall":                    {nil, Uninstall, Wrong, "This session comes through dmc-agent. An uninstall" + rest},
		"uninstall without a terminal": {func(_ *bench, o *Options) { o.Terminal = false }, Uninstall, Wrong, "This session comes through dmc-agent. An uninstall" + rest},
		"another version":              {func(b *bench, o *Options) { o.Self = b.program(otherAgent) }, Install, Wrong, "This session comes through dmc-agent. An update" + rest},
		"another version without a terminal": {func(b *bench, o *Options) { o.Self, o.Terminal = b.program(otherAgent), false }, Install, Wrong,
			"This session comes through dmc-agent. An update" + rest},
		"a task that is wrong": {func(b *bench, _ *Options) { b.spoil() }, Install, Wrong, "This session comes through dmc-agent. A repair" + rest},
		"nothing to do":        {nil, Install, OK, "In place: "},
		"a server that is gone": {func(b *bench, _ *Options) {
			server.Close()
			server = nil
			b.answers = []string{"y"}
		}, Install, OK, "Repair the SSH server for jobs? [y/N] y"},
		"an agent that does not run": {func(b *bench, _ *Options) { b.kill() }, Install, OK, "Repaired: "},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			o := b.withServer()
			old := above
			t.Cleanup(func() { above = old })
			ssh := b.ssh()
			above = func() []string {
				return []string{ofWindows("cmd.exe"), strings.ToUpper(ssh.program("sshd-session.exe")), ssh.program("sshd.exe")}
			}
			if c.change != nil {
				c.change(b, &o)
			}
			before := b.snapshot()
			b.forget()
			if code := c.run(t.Context(), o); code != c.code {
				t.Errorf("it ends with %d:\n%s", code, b.text())
			}
			if b.has(c.says); !b.works() {
				t.Error("no agent runs")
			}
			if c.code == Wrong {
				b.same(before)
				b.hasNot("[y/N]", "Nobody can be asked")
				if list := b.changes(); len(list) > 0 {
					t.Errorf("it has run %q", list)
				}
			}
		})
	}
}

// Which programs have started this one is read from Windows.
func TestAProgramKnowsItsSession(t *testing.T) {
	b := newBench(t)
	session := b.ssh().program("sshd-session.exe")
	must(t, copyFile(os.Args[0], session))
	for first, want := range map[string]string{session: "true", os.Args[0]: "false"} {
		c := exec.Command(first, os.Args[0], os.Args[0])
		c.Env = append(os.Environ(), "DMC_TEST_ABOVE="+filepath.Dir(b.files.Config))
		if out, err := c.CombinedOutput(); err != nil || string(out) != want {
			t.Errorf("below %s it says %s, %v", first, out, err)
		}
	}
}

// The server of the sessions counts as back when it answers, and not when its task was started.
func TestAServerThatDoesNotComeBack(t *testing.T) {
	for name, dead := range map[string]bool{"it comes": false, "it does not come": true} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			o := b.withServer()
			b.real()
			o.Terminal = false
			var job *exec.Cmd
			b.event = func(line string, command bool) {
				if job == nil && command && strings.HasSuffix(line, stops()) {
					job = b.sleeper(b.target(), wordHold, "shop-j142")
					b.waitsFor(1, func(path string) bool { return path == b.target() })
					sshdDead = dead
				}
			}
			if code := Uninstall(t.Context(), o); code != Unasked || !b.works() || (server == nil) != dead {
				t.Errorf("it ends with %d, the agent runs: %v, and the server: %v", code, b.works(), server != nil)
			}
			b.event = nil
			if dead {
				b.has("A job has begun while dmc-agent was being stopped. dmc-ssh was not started again: it does not answer. To start it: schtasks /run /tn dmc-ssh")
				b.hasNot("so it was started again")
			} else {
				b.has("so it was started again.")
			}
		})
	}
}
