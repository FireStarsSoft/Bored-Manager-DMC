package setup

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

const folderOfTest = `D:\anna\AppData\Local\dmc-agent`

// named is what was said with the names of this test replaced by those of an example.
func (b *bench) named() string {
	return strings.NewReplacer(filepath.Dir(b.files.Config), folderOfTest, b.home, `D:\anna`, b.who, "anna",
		fmt.Sprintf(":%d", firstPort), ":7422", os.Getenv("ProgramFiles"), `C:\Program Files`).Replace(b.text())
}

func (b *bench) hasNamed(want ...string) {
	b.Helper()
	for _, w := range want {
		if text := b.named(); !strings.Contains(text, w) {
			b.Errorf("it does not say:\n%s\nbut:\n%s", w, text)
		}
	}
}

func (b *bench) ssh() openssh { return (&setup{Options: b.options()}).openssh() }

// withServer installs all that jobs need on win-2.
func (b *bench) withServer() Options {
	b.Helper()
	d := newDoor(b.T)
	o := b.options()
	o.Join, o.Key = d.code("win-2"), publicKey(b.T, 1)
	b.answers = []string{"y"}
	b.ends(OK, o)
	return o
}

// An update is typed here alone, and no dmc agent add waits for it. With the key for jobs alone one does.
func TestWhoTestsTheSignInAfterIt(t *testing.T) {
	b := newBench(t)
	o := b.withServer()
	const says = "Ready for Windows jobs while anna is signed in and the computer does not sleep.\n"
	key := o.Key
	for _, one := range []PublicKey{{}, key} {
		b.forget()
		o.Join, o.Key = nil, one
		b.ends(OK, o)
		if one.text != "" {
			b.hasNamed(says + "Your PC tests the sign-in now, then opens win-2.\n")
		} else {
			b.hasNamed(says)
			b.hasNot("Your PC")
		}
	}
}

func TestTheServerForJobs(t *testing.T) {
	b := newBench(t)
	o := b.withServer()
	print := o.Key.Fingerprint()
	b.hasNamed(`  --    SSH for jobs   not found: no task dmc-ssh, nothing in `+folderOfTest+`\openssh
`, `
1 part for jobs is missing. Each part is installed only if you say yes. Enter means no.

SSH server for jobs
  Found     none that belongs to dmc-agent: no task dmc-ssh, no folder openssh
  Installs  OpenSSH `+openSSH.version+` by Microsoft, 6 MB from github.com/PowerShell/Win32-OpenSSH
  Changes   files in `+folderOfTest+`, and the task dmc-ssh. It listens on 127.0.0.1:7422 only.
            The key `+print+` can then sign in here as anna.
  Without   win-2 is measured but takes no job
Install the SSH server for jobs? [y/N] y
`, `Checked again: agent runs, controller takes its reports, SSH server answers, the key is in place.
Fingerprint of this SSH server: `+publicKey(t, 9).Fingerprint()+`
Ready for Windows jobs while anna is signed in and the computer does not sleep.
Your PC tests the sign-in now, then opens win-2.
`, `Installed: `+folderOfTest+`\dmc-agent.exe, and the task dmc-agent (starts at sign-in).
`)
	ssh := b.ssh()
	if c, _ := os.ReadFile(ssh.config); configPort(string(c)) != firstPort || !strings.Contains(string(c), "ListenAddress 127.0.0.1\n") {
		t.Errorf("sshd_config:\n%s", c)
	}
	if c := b.own(); c.SSHPort == nil || *c.SSHPort != firstPort {
		t.Errorf("ssh_port: %v", c.SSHPort)
	}
	if c, _ := os.ReadFile(ssh.keys); string(c) != o.Key.line() {
		t.Errorf("authorized_keys: %q", c)
	}
	for _, name := range []string{agentName, serverName} {
		task, err := readTask(tasks[name])
		if err != nil || task.Principal.LogonType != "InteractiveToken" || task.Settings.ExecutionTimeLimit != "PT0S" || !strings.HasPrefix(task.Exec.Arguments, `--headless "`) {
			t.Errorf("the task %s: %+v, %v", name, task, err)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(b.files.Config), "*.xml")); len(left) > 0 {
		t.Errorf("left: %q", left)
	}

	// The same line again: all is right, and nothing is touched.
	b.forget()
	before := b.snapshot()
	b.answers = []string{"y", "y"}
	b.ends(OK, o)
	b.hasNamed("  ok    SSH for jobs   OpenSSH " + openSSH.version + " answers on 127.0.0.1:7422\n")
	b.hasNot("[y/N]")
	b.same(before)
	if c := b.changes(); len(c) > 0 {
		t.Errorf("it has run %q", c)
	}

	// Another key is a question of its own.
	b.forget()
	b.answers = []string{"y"}
	o.Key = publicKey(t, 2)
	b.ends(OK, o)
	b.hasNamed(`
Key for jobs
  Found     ` + folderOfTest + `\openssh\authorized_keys without this key
  Adds      one line, ` + o.Key.Fingerprint() + `
  Changes   who has that key can sign in here as anna
            1 other key may sign in here already:
              ` + publicKey(t, 1).Fingerprint() + ` "dmc-jobs"
  Without   nobody can send jobs to win-2 with this key
Add the key? [y/N] y
`)
	if c, _ := os.ReadFile(ssh.keys); string(c) != publicKey(t, 1).line()+o.Key.line() {
		t.Errorf("authorized_keys: %q", c)
	}
}

// dmc-ssh belongs to dmc-agent, so a part of it is offered for repair.
func TestRepairOfTheServer(t *testing.T) {
	for name, c := range map[string]struct {
		spoil func(b *bench)
		found string
		gets  int
	}{
		"no task": {func(b *bench) { delete(tasks, serverName); server.Close(); server = nil }, "Missing or not as it has to be: the task dmc-ssh", 0},
		"task changed": {func(*bench) { tasks[serverName] = strings.Replace(tasks[serverName], "IgnoreNew", "Parallel", 1) },
			"Missing or not as it has to be: the task dmc-ssh", 0},
		"no program": {func(b *bench) { must(b.T, os.Remove(b.ssh().program("sshd-session.exe"))) },
			"Missing or not as it has to be: the programs of OpenSSH " + openSSH.version, 1},
		"a damaged program": {func(b *bench) {
			must(b.T, os.WriteFile(b.ssh().program("sshd-session.exe"), []byte("this is not sshd-session.exe"), 0o700))
		}, "Missing or not as it has to be: the programs of OpenSSH " + openSSH.version, 1},
		"configuration changed": {func(b *bench) {
			c, _ := os.ReadFile(b.ssh().config)
			must(b.T, os.WriteFile(b.ssh().config, append(c, "GatewayPorts yes\n"...), 0o600))
		}, "Missing or not as it has to be: its configuration", 0},
		"no key of its own": {func(b *bench) { must(b.T, os.Remove(b.ssh().key)) }, "Missing or not as it has to be: its own key", 0},
		"keys open to others": {func(b *bench) { b.openToAll(b.ssh().keys) },
			"Missing or not as it has to be: the file of the keys that may sign in, closed to others", 0},
		"does not answer": {func(*bench) { server.Close(); server = nil }, "It does not answer", 0},
		"another version": {func(b *bench) {
			old := func(text string) string { return strings.ReplaceAll(text, openSSH.version, "9.9.0.0p1-Preview") }
			must(b.T, os.Rename(b.ssh().programs(), filepath.Join(b.ssh().dir, "9.9.0.0p1-Preview")))
			c, _ := os.ReadFile(b.ssh().config)
			must(b.T, os.WriteFile(b.ssh().config, []byte(old(string(c))), 0o600))
			tasks[serverName], serverPath = old(tasks[serverName]), old(serverPath)
		}, "OpenSSH 9.9.0.0p1-Preview, and this dmc-agent brings " + openSSH.version, 1},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			o := b.withServer()
			c.spoil(b)

			b.forget()
			before := b.snapshot()
			b.answers = nil
			b.ends(OK, o)
			b.hasNamed("  Found     a part of it. "+c.found+"\n  Repairs   what is not right, and starts it again", "Repair the SSH server for jobs? [y/N] ")
			b.same(before)
			if got := b.changes(); len(got) > 0 {
				t.Errorf("after a no it has run %q", got)
			}

			b.forget()
			b.answers = []string{"y"}
			b.ends(OK, o)
			b.has("SSH server answers, the key is in place.")
			if own := b.own(); *own.SSHPort != firstPort {
				t.Errorf("the port became %d, and that of the server was right", *own.SSHPort)
			}
			if len(b.gets) != c.gets {
				t.Errorf("it got %q", b.gets)
			}
			s, _ := begin(b.options())
			if f, err := s.seen(t.Context()); err != nil || len(f.lacks()) > 0 || !f.answers {
				t.Errorf("after it: %+v, it lacks %q", f, f.lacks())
			}
			entries, _ := os.ReadDir(b.ssh().dir)
			for _, e := range entries {
				if e.IsDir() && e.Name() != openSSH.version {
					t.Errorf("the folder %s is left", e.Name())
				}
			}
		})
	}
}

// A server that answers takes jobs, also when something of it is not as this version wants it. That is so on each computer with an older one.
func TestAServerThatOnlyIsNotAsItHasToBe(t *testing.T) {
	const (
		asks    = "Repair the SSH server for jobs? [y/N] "
		without = "  Without   the server goes on as it is, and win-2 takes jobs through it as before\n"
		says    = "The SSH server for jobs answers, and is not as it has to be: its configuration. Jobs go through it as before. To put that right: "
	)
	older := func(b *bench) {
		c, _ := os.ReadFile(b.ssh().config)
		must(b.T, os.WriteFile(b.ssh().config, []byte(strings.Replace(string(c), "DisableForwarding yes\n", "", 1)), 0o600))
	}
	for name, c := range map[string]struct {
		terminal, line bool
		code           int
	}{"a no": {true, false, OK}, "a no to a line": {true, true, OK}, "nobody to ask": {false, false, Unasked}} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			o := b.withServer()
			key := o.Key
			older(b)
			b.forget()
			if o.Terminal = c.terminal; !c.line {
				o.Join, o.Key = nil, PublicKey{}
			}
			b.ends(c.code, o)
			again := folderOfTest + `\dmc-agent.exe install`
			ready := "Ready for Windows jobs while anna is signed in and the computer does not sleep.\n"
			if c.line {
				b.hasNamed(says + again + " --jobs " + key.text + "\n" + ready + "Your PC tests the sign-in now, then opens win-2.\n")
			} else {
				b.hasNamed(says + again + "\n" + ready)
			}
			if b.has(without); c.terminal {
				b.has(asks)
			}
			b.hasNot("takes no job", "there is no SSH server")
		})
	}

	// Another key cannot sign in there yet, and nobody can with a file that is open to others.
	for what, spoil := range map[string]func(b *bench, o *Options){
		"its configuration, and the key of this line is missing":  func(b *bench, o *Options) { older(b); o.Key = publicKey(t, 2) },
		"the file of the keys that may sign in, closed to others": func(b *bench, _ *Options) { b.openToAll(b.ssh().keys) },
	} {
		b := newBench(t)
		o := b.withServer()
		spoil(b, &o)
		b.forget()
		b.ends(OK, o)
		b.has("  Without   win-2 is measured but takes no job\n", "win-2 is measured but takes no job: the SSH server for jobs answers, and is not as it has to be: "+what+".\n",
			"To change that later: ")
	}
}

// Somebody may have unpacked an OpenSSH of his own beside it. It is no former version of this one.
func TestTheOpenSSHOfSomebodyElseStays(t *testing.T) {
	b := newBench(t)
	o := b.withServer()
	write(t, b.ssh().dir, "OpenSSH-Win64/sshd.exe", "OpenSSH-Win64/ssh.exe")
	must(t, os.Remove(b.ssh().program("sshd-session.exe")))
	b.answers = []string{"y"}
	b.forget()
	b.ends(OK, o)
	b.has("Missing or not as it has to be: the programs of OpenSSH "+openSSH.version, "SSH server answers, the key is in place.")
	b.hasNot("OpenSSH OpenSSH-Win64")
	if left := inside(t, filepath.Join(b.ssh().dir, "OpenSSH-Win64")); !slices.Equal(left, []string{"ssh.exe", "sshd.exe"}) {
		t.Errorf("of it there is %q", left)
	}
}

// openToAll gives everybody the right to write, as a folder with loose rights would.
func (b *bench) openToAll(path string) {
	sd, err := windows.SecurityDescriptorFromString("D:(A;;FA;;;WD)")
	must(b.T, err)
	list, _, err := sd.DACL()
	must(b.T, err)
	must(b.T, windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, list, nil))
}

func TestTheRightsOfTheFileOfKeys(t *testing.T) {
	b := newBench(t)
	s, _ := begin(b.options())
	path := filepath.Join(b.dir, "keys")
	must(t, os.WriteFile(path, []byte("one"), 0o600))
	b.openToAll(path)
	if s.closed(path) {
		t.Error("everybody can write to it, and it counts as closed")
	}
	must(t, s.closeFile(path))
	if !s.closed(path) {
		t.Error("it was closed, and does not count as that")
	}
	out, err := exec.Command(filepath.Join(filepath.Dir(conhost()), "icacls.exe"), path).Output() // what Windows itself says
	must(t, err)
	if n := strings.Count(string(out), ":(F)"); n != 3 || strings.Contains(string(out), "(I)") {
		t.Errorf("Windows says:\n%s", out)
	}
	if err := os.WriteFile(path, []byte("two"), 0o600); err != nil {
		t.Errorf("this account cannot write to it any more: %v", err)
	}
}

// What fails is taken back, and what was there works as before.
func TestAServerThatDoesNotWork(t *testing.T) {
	for name, c := range map[string]struct {
		spoil func(b *bench)
		says  string
	}{
		"wrong file": {func(*bench) { openSSH.sum = strings.Repeat("0", 64) }, "its SHA-256 is another one. Nothing of it was used"},
		"no site":    {func(b *bench) { openSSH.from = "http://" + closedPort(b.T) }, "OpenSSH cannot be downloaded: "},
		"configuration refused": {func(b *bench) {
			b.reply = func(line string) (string, error, bool) {
				return "", errors.New("exit status 255: line 7"), strings.Contains(line, "sshd.exe -t")
			}
		}, "the SSH server does not take its configuration: exit status 255: line 7"},
		"no answer": {func(*bench) { sshdDead = true }, "the SSH server does not answer on port "},
		"no task": {func(b *bench) {
			b.reply = func(line string) (string, error, bool) {
				return "", errors.New("Access is denied."), strings.Contains(line, "/create /tn dmc-ssh")
			}
		}, "Access is denied."},
	} {
		t.Run(name, func(t *testing.T) {
			b, d := newBench(t), newDoor(t)
			o := b.installed(d, nil)
			before := b.snapshot()
			c.spoil(b)
			o.Key = publicKey(t, 1)
			b.answers = []string{"y"}
			b.ends(Failed, o)
			b.has("That did not work: ", c.says, "win-2 is measured but takes no job")
			if name == "no answer" {
				b.has(" within 1 s")
			}
			after := slices.DeleteFunc(b.snapshot(), func(line string) bool { return line == filepath.Join("home", jobsFolder) })
			if !slices.Equal(before, after) {
				t.Errorf("before:\n%s\nafter:\n%s", strings.Join(before, "\n"), strings.Join(after, "\n"))
			}
			if tasks[serverName] != "" || !b.works() {
				t.Error("its task is left, or the agent does not run")
			}
		})
	}
}

// A repair that fails must not cost the server that worked.
func TestAFailedRepairGivesTheServerBack(t *testing.T) {
	b := newBench(t)
	o := b.withServer()
	tasks[serverName] = strings.Replace(tasks[serverName], "IgnoreNew", "Parallel", 1)
	was := tasks[serverName]
	before := b.snapshot()
	b.reply = func(line string) (string, error, bool) {
		if strings.Contains(line, "/create /tn dmc-ssh") {
			b.reply = nil
			return "", errors.New("Access is denied."), true
		}
		return "", nil, false
	}
	b.answers = []string{"y"}
	b.ends(Failed, o)
	b.same(before)
	if tasks[serverName] != was || server == nil || !greets(firstPort) {
		t.Errorf("the server that worked is gone. Its task:\n%s", tasks[serverName])
	}
}

func TestAPortThatIsTaken(t *testing.T) {
	b := newBench(t)
	first := firstPort
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", first))
	must(t, err)
	defer l.Close()
	b.withServer()
	c, _ := os.ReadFile(b.ssh().config)
	port := configPort(string(c))
	if own := b.own(); port <= first || own.SSHPort == nil || *own.SSHPort != port {
		t.Errorf("sshd_config has %d, agent.toml %v, and %d is taken", port, own.SSHPort, first)
	}
	b.has(fmt.Sprintf("It listens on 127.0.0.1:%d only.", port))
}

func TestATaskOfAnotherProgramStays(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	other := taskText("another", "S-1-5-21-1", `C:\Tools\ssh.exe`, "")
	tasks[serverName] = other
	o := b.options()
	o.Join, o.Key = d.code("win-2"), publicKey(t, 1)
	b.answers = []string{"y"}
	b.ends(OK, o)
	b.has(`a task with the name dmc-ssh is of another program: C:\Tools\ssh.exe. Take that one away first`)
	b.hasNot("[y/N]")
	Uninstall(t.Context(), b.options())
	if tasks[serverName] != other {
		t.Error("the task was changed")
	}
}

// WSL and Docker Desktop are only named, with the command.
func TestWSL(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	o := b.withServer()
	_ = d
	o.WSL = true
	const later = "After that, on your PC:\n  dmc agent add win-2\n"
	b.forget()
	b.ends(OK, o)
	b.hasNamed("  --    WSL            not found: no distribution of WSL for anna. To add one, as administrator: wsl --install -d Ubuntu, then restart this computer and paste this line again\n",
		`  --    Docker Desktop not found in C:\Program Files\Docker\Docker. To add it: winget install Docker.DockerDesktop, then start it and read its terms, and paste this line again`+"\n",
		"Ready for Windows jobs while anna is signed in and the computer does not sleep. No Linux jobs: Docker Desktop is not installed.\n", later)

	distros = func() []distro {
		return []distro{{"Ubuntu", `D:\anna\wsl`}, {"docker-desktop", filepath.VolumeName(b.dir) + `\docker`}}
	}
	program := filepath.Join(os.Getenv("ProgramFiles"), "Docker", "Docker", "Docker Desktop.exe")
	must(t, os.MkdirAll(filepath.Dir(program), 0o700))
	must(t, os.WriteFile(program, nil, 0o700))
	b.forget()
	b.ends(OK, o)
	b.hasNamed("  ok    WSL            Ubuntu\n", `Docker Desktop.exe is there, and does not answer. Start it, and let it start at the sign-in`, "No Linux jobs: Docker Desktop does not run.\nYour PC", later)

	dockerAnswers = func() bool { return true }
	b.forget()
	b.ends(OK, o)
	b.hasNamed("  ok    Docker Desktop answers\n", "Ready for Windows and Linux jobs while anna is signed in and the computer does not sleep.\n")
	b.hasNot("Docker keeps its data") // it is on the drive of the home folder, which is watched
	if len(b.changes()) > 0 {
		t.Errorf("it has run %q", b.changes())
	}

	distros = func() []distro { return []distro{{"Ubuntu", ""}, {"docker-desktop", `\\?\Q:\docker\main`}} }
	b.forget()
	b.ends(OK, o)
	b.hasNamed(`Docker keeps its data on Q:, 0 GiB free. Container jobs write there, and dmc does not watch Q:. To let jobs use Q: too, type ` + folderOfTest + `\dmc-agent.exe drive add Q:` + "\n")

	distros = func() []distro { return []distro{{"Ubuntu", ""}} }
	b.forget()
	b.ends(OK, o)
	b.hasNot("Docker keeps its data")
}

// Behind a link there can be programs of somebody else. An uninstall leaves them there, and running.
func TestUninstallLeavesTheProgramsOfOthers(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	b.installed(d, nil)
	b.kill()
	real := b.moved(filepath.Dir(b.files.Config), "drive")
	other := filepath.Join(real, "editor.exe")
	must(t, copyFile(os.Args[0], other))
	must(t, os.Remove(filepath.Join(real, "dmc-agent.exe"))) // that of a test cannot run
	must(t, copyFile(os.Args[0], filepath.Join(real, "dmc-agent.exe")))
	stranger, icon := b.sleeper(other), b.sleeper(filepath.Join(real, "dmc-agent.exe"), wordIcon)
	if code := Uninstall(t.Context(), b.options()); code != OK {
		t.Errorf("it ends with %d", code)
	}
	for name, c := range map[string]*exec.Cmd{"the program of somebody else": stranger, "its icon": icon} {
		h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(c.Process.Pid))
		must(t, err)
		if e, _ := windows.WaitForSingleObject(h, 0); (e == uint32(windows.WAIT_TIMEOUT)) != (c == stranger) {
			t.Errorf("%s: it runs %v", name, e == uint32(windows.WAIT_TIMEOUT))
		}
		windows.CloseHandle(h)
	}
	if !there(other) || there(filepath.Join(real, "dmc-agent.exe")) {
		t.Errorf("there is %q", inside(t, real))
	}
}

// A task that is ended leaves its programs, so they are ended by their path. What keeps a job goes on, with the program as it was.
func TestStopEndsByPathAndLeavesJobs(t *testing.T) {
	b := newBench(t)
	s, _ := begin(b.options())
	must(t, copyFile(os.Args[0], s.target()))
	agent, hold := b.sleeper(s.target(), "run"), b.sleeper(s.target(), "hold", `D:\dmc-jobs\.dmc\shop-j142`)
	other := filepath.Join(b.dir, "down", "dmc-agent.exe") // of the same name, somewhere else
	must(t, copyFile(os.Args[0], other))
	stranger := b.sleeper(other, "run")
	for end := time.Now().Add(10 * time.Second); len(slices.DeleteFunc(processes(), func(p process) bool { return !strings.HasPrefix(p.path, b.dir) })) < 3; {
		if time.Now().After(end) {
			t.Fatal("not all three programs are seen")
		}
		time.Sleep(50 * time.Millisecond)
	}
	s.stop(t.Context(), agentName)
	ended := make(chan struct{})
	go func() { agent.Wait(); close(ended) }()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Error("the agent still runs")
	}
	for name, c := range map[string]*exec.Cmd{"the job": hold, "another program": stranger} {
		h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(c.Process.Pid))
		must(t, err)
		if e, _ := windows.WaitForSingleObject(h, 0); e != uint32(windows.WAIT_TIMEOUT) {
			t.Errorf("%s was ended too", name)
		}
		windows.CloseHandle(h)
	}
	if got := s.running(); !slices.Equal(got, []string{"j142 of shop"}) {
		t.Errorf("the jobs are %q", got)
	}

	// The file of a program at work can be renamed, and the next one takes its place.
	before, err := aside(s.target())
	must(t, err)
	must(t, copyFile(other, s.target()))
	again, err := aside(s.target())
	if err != nil || again == before {
		t.Errorf("the file that the job uses is %s, and the next one became %s, %v", before, again, err)
	}
}

// The configuration goes through the real server, when a test is told where the archive of it lies.
func TestSSHDTakesTheConfiguration(t *testing.T) {
	path := os.Getenv("DMC_TEST_OPENSSH")
	if path == "" {
		t.Skip("DMC_TEST_OPENSSH does not name OpenSSH-Win64.zip")
	}
	real := openSSH // before the bench puts its own there
	b := newBench(t)
	dir := filepath.Join(b.dir, "100% anna's folder")
	f, err := os.Open(path)
	must(t, err)
	defer f.Close()
	archive, err := real.fetch(f)
	must(t, err)
	o := openssh{dir: dir, config: filepath.Join(dir, "sshd_config"), key: filepath.Join(dir, "host_key"), keys: filepath.Join(dir, "authorized_keys")}
	must(t, real.unpack(archive, o.programs()))
	for _, name := range serverPrograms {
		if _, err := os.Stat(o.program(name)); err != nil {
			t.Error(err)
		}
	}
	system := RealSystem()
	_, err = system.Run(t.Context(), o.program("ssh-keygen.exe"), "-q", "-t", "ed25519", "-N", "", "-C", "dmc-agent", "-f", o.key)
	must(t, err)
	must(t, os.WriteFile(o.config, []byte(o.wanted(7422)), 0o600))
	if _, err := system.Run(t.Context(), o.program("sshd.exe"), "-t", "-f", o.config); err != nil {
		t.Errorf("%v\n%s", err, o.wanted(7422))
	}
	out, err := system.Run(t.Context(), o.program("sshd.exe"), "-T", "-f", o.config)
	must(t, err)
	for _, want := range []string{"port 7422", "listenaddress 127.0.0.1:7422", "authenticationmethods publickey", "passwordauthentication no", "disableforwarding yes", "allowtcpforwarding no",
		"allowagentforwarding no", "persourcepenalties no", "logingracetime 20", "clientaliveinterval 15", "clientalivecountmax 3"} {
		if !strings.Contains(strings.ToLower(out), want) {
			t.Errorf("sshd does not say %q:\n%s", want, out)
		}
	}
	if hostKey(o.key+".pub") == "" {
		t.Error("the fingerprint of its key cannot be read")
	}
	must(t, os.WriteFile(o.config, []byte(o.wanted(7422)+"NoSuchWord yes\n"), 0o600))
	if _, err := system.Run(t.Context(), o.program("sshd.exe"), "-t", "-f", o.config); err == nil {
		t.Error("it takes anything")
	}
}

// A yes takes away what was named, so each line is, however many there are, and also when nobody can tell two of them apart.
func TestEveryKeyThatGoesIsNamed(t *testing.T) {
	b := newBench(t)
	o := b.withServer()
	keys, last := b.ssh().keys, publicKey(t, 20)
	file, want := "\ufeff", "  Changes   who has one of these cannot sign in here any more:\n"
	for n := byte(1); n < 13; n++ {
		k := publicKey(t, n)
		file += k.line()
		want += "              " + k.Fingerprint() + " \"dmc-jobs\"\n"
	}
	long := strings.Repeat("x", 70)
	file += publicKey(t, 1).line() + long + "1\n" + long + "2\n"
	want += "              " + publicKey(t, 1).Fingerprint() + " \"dmc-jobs\", again in line 13\n"
	for _, n := range []string{"14", "15"} {
		want += "              line " + n + ", which cannot be read here: \"" + long[:mostComment-1] + "…\"\n"
	}
	must(t, os.WriteFile(keys, []byte(file), 0o600))
	b.forget()
	o.Key = last
	b.answers = []string{"y", "y"}
	b.ends(OK, o)
	b.has("Other keys that may sign in\n  Found     15 other keys in "+keys+"\n", want+"  Without   ")
	if is, _ := os.ReadFile(keys); string(is) != last.line() {
		t.Errorf("the file is %q", is)
	}
}

// The file of the keys belongs to dmc-agent alone, so the other keys can go. Only a yes takes them away, and only those that were shown.
func TestTheOtherKeysCanGo(t *testing.T) {
	const asks = "Keep only the key of this line? [y/N] "
	one, two := publicKey(t, 1), publicKey(t, 2)
	for name, c := range map[string]struct {
		answer string
		keeps  bool
	}{"no": {"n", true}, "Enter": {"", true}, "yes": {"y", false}, "changed": {"y", true}} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			o := b.withServer()
			keys := b.ssh().keys
			both := one.line() + two.line()
			b.forget()
			o.Key = two
			b.answers = []string{"y", c.answer}
			b.event = func(line string, _ bool) {
				if name == "changed" && strings.HasPrefix(line, asks) {
					both += publicKey(t, 3).line()
					must(t, os.WriteFile(keys, []byte(both), 0o600))
				}
			}
			code := map[bool]int{true: Failed, false: OK}[name == "changed"]
			b.ends(code, o)
			b.event = nil
			file := folderOfTest + `\openssh\authorized_keys`
			b.hasNamed("  Changes   who has that key can sign in here as anna\n            1 other key may sign in here already:\n              "+one.Fingerprint()+" \"dmc-jobs\"\n", `
Other keys that may sign in
  Found     1 other key in `+file+`
  Removes   their lines, and keeps that of `+two.Fingerprint()+`
  Changes   who has one of these cannot sign in here any more:
              `+one.Fingerprint()+` "dmc-jobs"
  Without   they may sign in here as anna, as before
`+asks+c.answer+"\n")
			after := "1 other key in " + file + " may sign in here too:\n  " + one.Fingerprint() + " \"dmc-jobs\"\nTo take one away, delete its line there.\n"
			want := both
			switch {
			case name == "changed":
				b.hasNamed("That did not work: "+file+" has changed meanwhile, and nothing was removed. Type the same line again\n", "2 other keys in "+file+" may sign in here too:\n")
			case c.keeps:
				b.hasNamed(after)
			default:
				want = two.line()
				b.hasNot("may sign in here too")
			}
			if is, _ := os.ReadFile(keys); string(is) != want {
				t.Errorf("the file is %q", is)
			}
			if s, _ := begin(b.options()); !s.closed(keys) {
				t.Error("others can open the file")
			}
			b.forget() // the same line again
			b.ends(OK, o)
			b.hasNot("[y/N]")
		})
	}
}

// The hashes are those of the real programs, and the names are all that lies in the archive.
func TestTheProgramsOfTheArchive(t *testing.T) {
	path := os.Getenv("DMC_TEST_OPENSSH")
	if path == "" {
		t.Skip("DMC_TEST_OPENSSH does not name OpenSSH-Win64.zip")
	}
	f, err := os.Open(path)
	must(t, err)
	defer f.Close()
	archive, err := openSSH.fetch(f)
	must(t, err)
	dir := filepath.Join(t.TempDir(), "agent")
	to := filepath.Join(dir, "openssh", openSSH.version)
	must(t, openSSH.unpack(archive, to))
	for _, name := range serverPrograms {
		if is, err := sum(filepath.Join(to, name)); err != nil || hex.EncodeToString(is) != openSSH.sums[name] {
			t.Errorf("%s: %x, %v", name, is, err)
		}
	}
	if strange, _, err := clearOwn(dir, "", ""); err != nil || len(strange) > 0 || len(inside(t, dir)) > 0 {
		t.Errorf("not known: %q, %v", strange, err)
	}
}

// This program cannot be removed while it runs. Where it has no other place, it stays in the real folder, which has its name.
func TestTheProgramThatStaysBehindTheLink(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "real/dmc-agent-removed-7.exe", "real/key")
	b := &bench{T: t}
	b.link(filepath.Join(dir, "real"), filepath.Join(dir, "link"))
	left, err := clearLinks(filepath.Join(dir, "link"), filepath.Join(dir, "real", "dmc-agent-removed-7.exe"))
	if err != nil || len(left) != 1 || !strings.Contains(left[0], `\real, in which there is only this program now. `) || !slices.Equal(inside(t, filepath.Join(dir, "real")), []string{"dmc-agent-removed-7.exe"}) {
		t.Errorf("%q, %v, and there is %q", left, err, inside(t, dir))
	}
}
