package setup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
)

// named is what was said with the names of this test replaced by those of an example.
func (b *bench) named() string {
	return strings.NewReplacer(b.root, "", filepath.Join(b.dir, "bin"), "/usr/bin", b.home, "/home/user", b.who, "anna").Replace(b.text())
}

func (b *bench) hasNamed(want ...string) {
	b.Helper()
	for _, w := range want {
		if text := b.named(); !strings.Contains(text, w) {
			b.Errorf("it does not say:\n%s\nbut:\n%s", w, text)
		}
	}
}

// Every question, word for word, and what a yes to all of them runs.
func TestQuestionsOfLinux(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	port, _ := sshServer(t)
	does := b.shown
	b.shown = func(line string) error {
		if line == installServer.String() {
			b.sshPort(port)
			b.put("/usr/sbin/sshd", "", 0o755)
			linux.units["ssh.service"] = "active"
		}
		return does(line)
	}
	b.answers = []string{"y", "yes", "Y", " y ", "y", "n", "n"}
	o := b.options()
	o.Join, o.Key, o.Docker = d.code("linux-2"), publicKey(t, 1), true
	b.ends(OK, o)
	print := o.Key.Fingerprint()
	b.hasNamed(`
4 parts are missing. Each part is installed only if you say yes. Enter means no.

Start without sign-in
  Found     lingering is off for anna
  Runs      loginctl enable-linger
  Changes   services of anna start with the computer and go on after sign-out
  Without   linux-2 is connected only while anna is signed in
Let the agent start with the computer? [y/N] y

SSH server
  Found     no sshd in PATH or /usr/sbin, no ssh.service
  Installs  openssh-server, with: sudo apt-get install openssh-server
  Changes   a system service, and port 22 is open in every network of this computer
            Who knows the password of an account here can sign in with it too, unless this system forbids that.
  Without   linux-2 is measured but takes no job
Install the SSH server? [y/N] yes

Key for jobs
  Found     /home/user/.ssh/authorized_keys without this key
  Adds      one line, `+print+`
  Changes   who has that key can sign in here as anna
  Without   linux-2 is measured but takes no job
Add the key? [y/N] Y

Docker
  Found     no docker in PATH or /usr/bin, no docker.service
  Installs  docker.io, with: sudo apt-get install docker.io
  Changes   a system service, virtual networks and firewall rules of Docker
  Without   no container jobs here
Install Docker? [y/N]  y 

Right to use Docker
  Found     /usr/bin/docker, and anna is not in the group docker
  Runs      sudo usermod -aG docker anna
  Changes   anna gets into the group docker, which is as good as root.
            The agent sees Docker only after a restart of this computer.
  Without   no container jobs here
Let anna use Docker? [y/N] y

`, `Checked again: agent runs, controller takes its reports, SSH server answers, the key is in place.
Ready for Linux jobs, also while nobody is signed in. No container jobs: the right to use Docker counts only after a restart of this computer.
Your PC tests the sign-in now, then opens linux-2.
Restart this computer. After that, on your PC:
  dmc agent add linux-2
`,
		"  --    SSH server     not found: no sshd in PATH or /usr/sbin, no ssh.service\n",
		"  --    Start          only when anna signs in: lingering is off\n",
		"  --    Key for jobs   not in /home/user/.ssh/authorized_keys\n",
		"  --    Docker         not found: no docker in PATH or /usr/bin, no docker.service\n",
		"  ok    Linux          Ubuntu 24.04, 64-bit\n", "  ok    Account        anna, not root\n",
		"Installed: /home/user/.local/bin/dmc-agent, and the service dmc-agent of anna.\n")
	if want := []string{"loginctl enable-linger", "sudo apt-get install openssh-server", "sudo apt-get install docker.io", "sudo usermod -aG docker " + b.who}; !slices.Equal(b.shows, want) {
		t.Errorf("it has run %q", b.shows)
	}
	if c := b.own(); c.SSHPort == nil || *c.SSHPort != port {
		t.Errorf("ssh_port: %v", c.SSHPort)
	}
	if c := strings.Replace(b.service(), b.home, "/home/user", 1); c != `# Written by dmc-agent install. dmc-agent uninstall removes it.
[Unit]
Description=dmc-agent: measures this computer for its controller
StartLimitIntervalSec=0

[Service]
ExecStart=%h/.local/bin/dmc-agent run
Restart=always
RestartSec=5
MemoryMax=64M
Environment=GOMEMLIMIT=40MiB
Environment="XDG_CONFIG_HOME=/home/user/.config"
UMask=0077
NoNewPrivileges=yes

[Install]
WantedBy=default.target
` {
		t.Errorf("the unit is\n%s", c)
	}
}

// Only what somebody has agreed to goes through sudo.
func TestOnlyWhatWasAgreedToRuns(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	b.answers = []string{"n", "n", "n", "y"}
	o := b.options()
	o.Join, o.Key, o.Docker = d.code("linux-2"), publicKey(t, 1), true
	Install(t.Context(), o)
	if want := []string{"sudo apt-get install docker.io"}; !slices.Equal(b.shows, want) {
		t.Errorf("it has run %q", b.shows)
	}
	if _, err := os.Lstat(filepath.Join(b.home, ".ssh")); err == nil {
		t.Error("the key was added after a no")
	}
	for _, line := range b.runs {
		if strings.Contains(line, "sudo") || strings.Contains(line, "apt") {
			t.Errorf("without a question: %s", line)
		}
	}
}

func TestNoSudo(t *testing.T) {
	b := newBench(t)
	must(t, os.Remove(filepath.Join(b.dir, "bin", "sudo")))
	if _, err := os.Stat("/usr/bin/sudo"); err == nil {
		b.Setenv("PATH", filepath.Join(b.dir, "bin"))
	}
	o := b.options()
	o.Docker = true
	b.answers = []string{"n", "y"}
	b.ends(Failed, o)
	b.has("That did not work: there is no sudo here. An administrator can type: apt-get install docker.io")
	if len(b.shows) > 0 {
		t.Errorf("it has run %q", b.shows)
	}
}

func TestLingerRefused(t *testing.T) {
	b := newBench(t)
	b.shown = func(string) error { return errors.New("loginctl: exit status 1") }
	b.answers = []string{"y"}
	b.ends(Failed, b.options())
	b.hasNamed("That did not work: loginctl: exit status 1. An administrator can type: sudo loginctl enable-linger anna\n")
}

// A part that is there, whole or not, is never installed over: what was seen is said, and nobody is asked.
func TestPartsThatAreThereOnLinux(t *testing.T) {
	denied := func(b *bench) {
		b.tool("docker")
		linux.units["docker.service"] = "active"
		linux.docker, linux.dockErr = "permission denied while trying to connect", errors.New("exit status 1")
	}
	for name, c := range map[string]struct {
		change func(b *bench)
		says   []string
		asks   int
	}{
		"sshd whole": {func(b *bench) {
			b.put("/usr/sbin/sshd", "", 0o755)
			linux.units["ssh.service"] = "active"
			port, _ := sshServer(b.T)
			b.sshPort(port)
		}, []string{"  ok    SSH server     /usr/sbin/sshd, ssh.service runs, port "}, 0},
		"sshd with passwords": {func(b *bench) {
			b.put("/usr/sbin/sshd", "", 0o755)
			port, _ := sshServer(b.T)
			b.put("/etc/ssh/sshd_config", fmt.Sprintf("Port %d\n", port), 0o644)
		}, []string{"  --    Passwords      this SSH server also lets people in with a password. To end that: PasswordAuthentication no in /etc/ssh/sshd_config\n"}, 0},
		"sshd is off": {func(b *bench) {
			b.put("/usr/sbin/sshd", "", 0o755)
			linux.units["ssh.service"] = "inactive"
		}, []string{"  --    SSH server     there in part: /usr/sbin/sshd, ssh.service does not run, and nothing answers on port 1. Put that right yourself, for example: sudo systemctl enable --now ssh.service\n"}, 0},
		"no apt": {func(b *bench) {
			must(b.T, os.Remove(filepath.Join(b.dir, "bin", "apt-get")))
			b.tool("dnf")
		}, []string{"no ssh.service. To add it: sudo dnf install openssh-server\n", "no docker.service. To add it: sudo dnf install moby-engine\n"}, 0},
		"docker whole": {func(b *bench) {
			b.tool("docker")
			linux.docker = "29.1.3\n"
		}, []string{"  ok    Docker         /usr/bin/docker, version 29.1.3 answers\n"}, 0},
		"docker is off": {func(b *bench) {
			b.tool("docker")
			linux.units["docker.service"] = "inactive"
			linux.dockErr = errors.New("Cannot connect to the Docker daemon")
		}, []string{"  --    Docker         there in part: /usr/bin/docker, docker.service does not run, and Docker does not answer. Put that right yourself, for example: sudo systemctl enable --now docker\n"}, 0},
		"docker without its program": {func(b *bench) { linux.units["docker.service"] = "active" },
			[]string{"  --    Docker         there in part: docker.service, and no docker in PATH or /usr/bin. Put that right yourself\n"}, 0},
		"docker not allowed": {denied, []string{"  --    Docker right   /usr/bin/docker is there, and anna may not use it\n"}, 1},
		"docker before the restart": {func(b *bench) {
			denied(b)
			linux.groups += " docker"
		}, []string{"and anna is in the group docker since the last start. That counts after a restart of this computer\n"}, 0},
		"kvm": {func(b *bench) { b.put("/dev/kvm", "", 0) }, []string{"sudo usermod -aG kvm anna, then restart this computer\n"}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			linux.linger = true
			o := b.options()
			o.Docker, o.Key = true, publicKey(t, 1)
			must(t, os.MkdirAll(filepath.Join(b.home, ".ssh"), 0o700))
			must(t, os.WriteFile(filepath.Join(b.home, ".ssh", "authorized_keys"), []byte(o.Key.line()), 0o600))
			c.change(b)
			s, _ := begin(o)
			parts := s.parts(t.Context())
			for _, p := range parts {
				s.step(p.Step)
			}
			b.hasNamed(c.says...)
			what := strings.Fields(name)[0]
			if what == "no" {
				what = ""
			}
			asks := 0
			for _, p := range missing(parts) {
				if strings.HasPrefix(p.Name, map[string]string{"sshd": "SSH", "docker": "Docker"}[what]) || what == "" {
					asks++
				}
			}
			if what != "kvm" && asks != c.asks {
				t.Errorf("it asks %d questions about that", asks)
			}
		})
	}
}

func TestTheKeyGoesIntoTheFile(t *testing.T) {
	b := newBench(t)
	linux.linger = true
	path := filepath.Join(b.home, ".ssh", "authorized_keys")
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	must(t, os.WriteFile(path, []byte("ssh-ed25519 AAAAone anna@win-1"), 0o600)) // without an end
	o := b.options()
	o.Key = publicKey(t, 1)
	b.answers = []string{"n", "y"}
	b.ends(OK, o)
	c, err := os.ReadFile(path)
	must(t, err)
	if want := "ssh-ed25519 AAAAone anna@win-1\nssh-ed25519 " + o.Key.text + " dmc-jobs\n"; string(c) != want {
		t.Errorf("the file is %q", c)
	}
	b.forget()
	b.answers = []string{"n", "y"}
	b.ends(OK, o)
	b.hasNamed("  ok    Key for jobs   in /home/user/.ssh/authorized_keys\n")
	if now, _ := os.ReadFile(path); string(now) != string(c) {
		t.Errorf("the second time it became %q", now)
	}

	// sshd does not trust a file that others can write to, and says so only in its own log.
	must(t, os.Chmod(path, 0o666))
	b.forget()
	b.ends(OK, o)
	b.hasNamed("Type: chmod go-w /home/user/.ssh/authorized_keys\n", "takes no job")
}

func TestTheFileOfTheKeyIsNew(t *testing.T) {
	b := newBench(t)
	linux.linger = true
	o := b.options()
	o.Key = publicKey(t, 1)
	b.answers = []string{"n", "y"}
	b.ends(OK, o)
	for path, mode := range map[string]os.FileMode{".ssh": 0o700, ".ssh/authorized_keys": 0o600} {
		if i, err := os.Stat(filepath.Join(b.home, path)); err != nil || i.Mode().Perm() != mode {
			t.Errorf("%s: %v, %v", path, i, err)
		}
	}
}

func TestSSHDValues(t *testing.T) {
	root := t.TempDir()
	put := func(path, text string) {
		must(t, os.MkdirAll(filepath.Dir(root+path), 0o755))
		must(t, os.WriteFile(root+path, []byte(text), 0o644))
	}
	put("/etc/ssh/sshd_config", "Include /etc/ssh/sshd_config.d/*.conf\n#Port 1\nport=2222\nPasswordAuthentication yes\nMatch User shop\nPort 3\n")
	put("/etc/ssh/sshd_config.d/10-a.conf", "PasswordAuthentication no # said first, so it counts\nMatch all\nPort 9\n")
	put("/etc/ssh/sshd_config.d/20-b.conf", "Port 2200\nInclude sshd_config.d/20-b.conf\n")
	if v := sshdValues(root, "Port"); !slices.Contains(v, "2222") || !slices.Contains(v, "2200") || slices.Contains(v, "9") || slices.Contains(v, "3") || slices.Contains(v, "1") {
		t.Errorf("ports %q", v)
	}
	if v := sshdValues(root, "passwordauthentication"); len(v) == 0 || v[0] != "no" {
		t.Errorf("passwords %q", v)
	}
}

func TestEstablished(t *testing.T) {
	const text = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:1CFE 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 1 1
   1: 0100007F:1CFE 0100007F:D1B0 01 00000000:00000000 00:00000000 00000000  1000        0 2 1
   2: 0100007F:D1B0 0100007F:1CFE 01 00000000:00000000 00:00000000 00000000  1000        0 3 1
   3: 0100007F:1CFE 0100007F:D1B2 06 00000000:00000000 00:00000000 00000000  1000        0 4 1
   4: 0A02000A:1CFE 0B02000A:D1B2 01 00000000:00000000 00:00000000 00000000  1000        0 5 1
`
	if n := established(text, 7422); n != 1 {
		t.Errorf("%d", n)
	}
}

// The update of a connected agent runs in a unit of its own, and the program that asks for it can end with the session.
func TestAnUpdateFromAfarHasItsOwnUnit(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	o := b.installed(d, nil)
	b.program(otherAgent)
	o.Terminal = false
	b.ends(Unasked, o)
	b.has("Updated: " + b.target())
	want := "systemd-run --user --quiet --unit=dmc-agent-update --property=ExecStopPost=" +
		`-/bin/sh -c '[ "$EXIT_CODE" = exited ] && [ "$EXIT_STATUS" -le 1 ] || systemctl --user start dmc-agent.service' ` + b.target() + ".new swap"
	if !slices.Contains(b.runs, want) {
		t.Errorf("it has run %q", b.runs)
	}
	if _, err := os.Lstat(b.target() + ".new"); err == nil {
		t.Error("the file of the update is still there")
	}
}

func TestDockerOnADriveThatNobodyWatches(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	linux.linger = true
	b.tool("docker")
	linux.docker = "29.1.3"
	o := b.installed(d, func(o *Options) { o.Docker = true })
	o.Terminal = false
	b.ends(OK, o)
	b.hasNot("Docker keeps its data") // there is no folder of Docker, so nobody knows

	must(t, os.MkdirAll(b.root+"/var/lib/docker", 0o755))
	b.ends(OK, o)
	b.hasNot("Docker keeps its data") // it is on the drive of the home folder, which is watched

	if mountPoint("/dev/shm") == mountPoint(b.root) {
		t.Skip("there is only one file system here")
	}
	c := b.own()
	c.Drives = []conf.Drive{{Name: "data", Folder: "/dev/shm/dmc-jobs"}} // nothing is made there
	must(t, c.Save(b.files.Config))
	b.ends(OK, o)
	where := mountPoint(b.root)
	b.has("Docker keeps its data on "+where+", ", "GiB free. Container jobs write there, and dmc does not watch "+where+".")
}

func TestUninstallNamesWhatStays(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	b.put("/usr/sbin/sshd", "", 0o755)
	linux.linger = true
	o := b.options()
	o.Join, o.Key = d.code("linux-2"), publicKey(t, 1)
	b.answers = []string{"y"}
	b.ends(OK, o)
	b.tool("docker")
	linux.groups += " docker"
	keys, _ := os.ReadFile(filepath.Join(b.home, ".ssh", "authorized_keys"))
	b.forget()
	if code := Uninstall(t.Context(), b.options()); code != OK {
		t.Fatalf("it ends with %d:\n%s", code, b.text())
	}
	b.hasNamed("Left as it is, for you to decide:\n  lingering of anna. To end it: loginctl disable-linger\n" +
		"  the key for jobs, in /home/user/.ssh/authorized_keys: the line that ends with dmc-jobs\n  the SSH server, /usr/sbin/sshd\n" +
		"  Docker, /usr/bin/docker, and anna in the group docker\n  its name at the controller. On your PC: dmc agent remove linux-2\n")
	if after, _ := os.ReadFile(filepath.Join(b.home, ".ssh", "authorized_keys")); len(keys) == 0 || string(after) != string(keys) {
		t.Errorf("authorized_keys was %q and is %q", keys, after)
	}
	if len(b.shows) > 0 {
		t.Errorf("it has run %q", b.shows)
	}
}

// Who adds a key learns who else can sign in, before and after it. Nothing is taken away here: the file is that of the account.
func TestTheOtherKeysAreNamed(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	linux.linger = true
	port, _ := sshServer(t)
	b.sshPort(port)
	path := filepath.Join(b.home, ".ssh", "authorized_keys")
	one, two := publicKey(t, 2), publicKey(t, 3)
	file := one.kind + " " + one.text + " anna@\x1b[31mwin-1\n" + two.kind + " " + two.text + "\n"
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	must(t, os.WriteFile(path, []byte(file), 0o600))
	o := b.options()
	o.Join, o.Key = d.code("linux-2"), publicKey(t, 1)
	b.answers = []string{"y"}
	b.ends(OK, o)
	list := "  " + one.Fingerprint() + " \"anna@win-1\"\n@  " + two.Fingerprint() + " without a comment\n"
	b.hasNamed("  Changes   who has that key can sign in here as anna\n            2 other keys may sign in here already:\n            "+
		strings.ReplaceAll(list, "@  ", "              ")+"  Without   ",
		"\n2 other keys in /home/user/.ssh/authorized_keys may sign in here too:\n"+strings.ReplaceAll(list, "@  ", "  ")+"To take one away, delete its line there.\n")
	if c, _ := os.ReadFile(path); string(c) != file+o.Key.line() {
		t.Errorf("the file is %q", c)
	}
	b.forget()
	b.ends(OK, o)
	b.hasNot("[y/N]")
	b.has("2 other keys in ")
}

// The name in the environment can be another one than that of the account, and what is asked and typed has to be about the account.
func TestLingeringIsForThisAccount(t *testing.T) {
	for name, says := range map[string]string{
		"anna.real": "exit status 1. An administrator can type: sudo loginctl enable-linger anna.real",
		"":          "exit status 1. An administrator can turn on lingering for this account. The system does not tell its name, so there is no command here",
	} {
		b := newBench(t)
		linux.name, linux.groups = name, name
		b.shown = func(string) error { return errors.New("exit status 1") }
		b.reply = func(line string) (string, error, bool) {
			return "", errors.New("exit status 1"), strings.HasPrefix(line, "loginctl show-user ") // it knows only who is signed in
		}
		s, _ := begin(b.options())
		if err := s.linger(t.Context()).do(t.Context()); err == nil || err.Error() != says {
			t.Errorf("it says %v", err)
		}
		if name == "" {
			continue
		}
		b.put("/var/lib/systemd/linger/"+name, "", 0o644)
		b.tool("docker")
		if left := s.leaves(t.Context()); !strings.HasPrefix(left[0], "lingering of ") {
			t.Errorf("lingering is on, and it says %q", left)
		}
		b.mu.Lock()
		asks := strings.Join(b.runs, "\n")
		b.mu.Unlock()
		if !strings.Contains(asks, "loginctl show-user anna.real --property=Linger") || !strings.Contains(asks, "id -nG anna.real") {
			t.Errorf("it asks\n%s", asks)
		}
	}
}

func TestThePasswordsAreNamedBefore(t *testing.T) {
	b := newBench(t)
	o := b.options()
	o.Key = publicKey(t, 1)
	b.ends(OK, o)
	b.has("  Changes   a system service, and port 22 is open in every network of this computer\n" +
		"            Who knows the password of an account here can sign in with it too, unless this system forbids that.\n")
}

func TestThePathInAHintIsQuoted(t *testing.T) {
	b := newBench(t)
	b.home = filepath.Join(b.dir, "anna's home")
	o := b.options()
	o.Key = publicKey(t, 1)
	path := filepath.Join(b.home, ".ssh", "authorized_keys")
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	must(t, os.WriteFile(path, []byte(o.Key.line()), 0o600))
	must(t, os.Chmod(path, 0o666))
	s, _ := begin(o)
	if p, want := s.keyForJobs(), "Type: chmod go-w '"+strings.ReplaceAll(path, "'", `'\''`)+"'"; !strings.HasSuffix(p.Text, want) {
		t.Errorf("it says %q, and not %q", p.Text, want)
	}
}

// The name of an account can come from the environment, and a right must not go to somebody else.
func TestTheRightsAreForThisAccount(t *testing.T) {
	for name, real := range map[string]string{"another name": "anna.real", "nobody can tell": ""} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.tool("docker")
			linux.docker, linux.dockErr = "permission denied while trying to connect", errors.New("exit status 1")
			linux.name = real
			b.put("/dev/kvm", "", 0)
			o := b.options()
			o.Docker, o.Key = true, publicKey(t, 1)
			s, _ := begin(o)
			for _, p := range s.parts(t.Context()) {
				if p.Name != "Docker right" && p.Name != "KVM" {
					continue
				}
				text := p.Text
				if p.ask != nil {
					text += p.ask.what
				}
				if real == "" && (p.ask != nil || strings.Contains(text, "usermod")) || real != "" && !strings.Contains(text, " anna.real") {
					t.Errorf("%s: %s, asked: %v", p.Name, text, p.ask != nil)
				}
			}
		})
	}
}
