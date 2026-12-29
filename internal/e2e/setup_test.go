package e2e

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/agentcli"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/setup"
)

// standSetup is dmc-agent as somebody types it, on a computer whose services and tasks are files in $DMC_TEST_SYSTEM. What they start are
// real programs.
func standSetup(args []string) int {
	dir := os.Getenv("DMC_TEST_SYSTEM")
	if dir == "" {
		fmt.Fprintln(os.Stderr, "DMC_TEST_SYSTEM is empty, and the real system must not be touched")
		return 1
	}
	s := quick()
	if self := os.Getenv("DMC_TEST_SELF"); self != "" {
		s.Self = []string{self}
	}
	return agentcli.Main(s, args, os.Stdin, os.Stdout, os.Stderr)
}

// standInstalling is what installs on that computer.
func standInstalling(dir string) agentcli.Installing {
	y := standSystem(dir)
	return agentcli.Installing{
		System: setup.System{Refuse: func() string { return "" }, Run: y.run, Show: y.show, Get: y.get, Start: setup.RealSystem().Start, Root: filepath.Join(dir, "root")},
		Waits:  setup.Waits{Start: 20 * time.Second, Door: 20 * time.Second, Server: 20 * time.Second},
		Terminal: func(io.Reader, io.Writer) bool {
			return os.Getenv("DMC_TEST_TERMINAL") != ""
		},
	}
}

// standSystem is a folder with what the system knows: a definition for each service, and the process that it has started.
type standSystem string

func (y standSystem) file(name string) string { return filepath.Join(string(y), name) }

func (y standSystem) show(_ context.Context, name string, args ...string) error {
	return fmt.Errorf("nobody has agreed to %s %v", name, args)
}

// get takes the archive of OpenSSH from this computer.
func (y standSystem) get(context.Context, string) (io.ReadCloser, error) {
	return os.Open(os.Getenv("DMC_TEST_OPENSSH"))
}

func (y standSystem) run(ctx context.Context, name string, args ...string) (string, error) {
	line := strings.Join(append([]string{filepath.Base(name)}, args...), " ")
	if f, err := os.OpenFile(y.file("log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		fmt.Fprintln(f, line)
		f.Close()
	}
	switch filepath.Base(name) {
	case "schtasks.exe":
		return y.schtasks(args)
	case "systemctl":
		return y.systemctl(args)
	case "systemd-run": // it says only that the unit was started
		at := slices.Index(args, setup.SwapWord)
		self, err := filepath.EvalSymlinks(args[at-1]) // as Linux says it to a program
		if err != nil {
			return "", err
		}
		c := exec.Command(self, append([]string{"stand-setup"}, args[at:]...)...)
		c.Env = append(os.Environ(), "DMC_TEST_SELF="+self)
		state := "inactive"
		if c.Run() != nil {
			state = "failed"
		}
		return "", os.WriteFile(y.file("update"), []byte(state), 0o600)
	case "loginctl":
		return "Linger=yes\n", nil
	case "ssh-keygen.exe", "sshd.exe": // those of the test itself
		return setup.RealSystem().Run(ctx, name, args...)
	}
	if slices.Equal(args, []string{"version"}) { // a program that wants to take the place of the agent
		return setup.RealSystem().Run(ctx, name, args...)
	}
	return "", errors.New("this system does not know " + line)
}

// noTask is how schtasks ends with /hresult when it does not know a task.
type noTask struct{}

func (noTask) Error() string { return "the system cannot find the file specified" }
func (noTask) ExitCode() int { return 0x80070002 }

var execOfTask = regexp.MustCompile(`<Command>(.*)</Command>\s*<Arguments>(.*)</Arguments>`)

func (y standSystem) schtasks(args []string) (string, error) {
	file := y.file(args[2] + ".xml")
	if args[0] == "/create" {
		b, err := os.ReadFile(args[4])
		if err != nil {
			return "", err
		}
		var wide []uint16
		for i := 2; i+1 < len(b); i += 2 {
			wide = append(wide, binary.LittleEndian.Uint16(b[i:]))
		}
		return "", os.WriteFile(file, []byte(string(utf16.Decode(wide))), 0o600)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return "", noTask{}
	}
	switch args[0] {
	case "/query":
		return string(b), nil
	case "/delete":
		return "", os.Remove(file)
	case "/end":
		y.kill(args[2])
	case "/change":
		if args[3] == "/disable" {
			return "", errors.New("Access is denied")
		}
	case "/run":
		m := execOfTask.FindStringSubmatch(strings.NewReplacer("&#34;", `"`, "&#39;", "'", "&amp;", "&").Replace(string(b)))
		words := strings.Split(m[2], `"`) // --headless "<program>" and the rest
		all := []string{strings.TrimSpace(words[0])}
		for i, w := range words[1:] {
			if i%2 == 0 {
				all = append(all, w)
			} else {
				all = append(all, strings.Fields(w)...)
			}
		}
		return "", y.start(args[2], m[1], all)
	}
	return "", nil
}

func (y standSystem) systemctl(args []string) (string, error) {
	switch {
	case args[0] != "--user":
		return "LoadState=not-found\nActiveState=inactive\n", nil
	case args[1] == "show" && strings.HasPrefix(args[2], "dmc-agent-update"):
		b, err := os.ReadFile(y.file("update"))
		return "ActiveState=" + string(b) + "\n", err
	case args[1] == "is-enabled":
		return "enabled\n", nil
	case args[1] == "stop":
		y.kill("dmc-agent")
	case args[1] == "start":
		home, _ := os.UserHomeDir()
		return "", y.start("dmc-agent", filepath.Join(home, ".local", "bin", "dmc-agent"), []string{"run"})
	}
	return "", nil
}

// start starts what the definition says, with a word more for the agent: the program of these tests is many things.
func (y standSystem) start(name, program string, args []string) error {
	if name == "dmc-agent" && !released(program, args) {
		args = append(args[:len(args)-1:len(args)-1], "stand-agent", "run")
	}
	pid, err := launch(program, args, y.file(name+".log"))
	if err != nil {
		return err
	}
	f, err := os.OpenFile(y.file(name+".pids"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	fmt.Fprintln(f, tag(pid))
	return f.Close()
}

// kill ends what start has started, and nothing else: a number is forgotten when it was used. On Windows what that has started goes on, as
// after a task is ended.
func (y standSystem) kill(name string) {
	b, _ := os.ReadFile(y.file(name + ".pids"))
	os.Remove(y.file(name + ".pids"))
	for _, text := range strings.Fields(string(b)) {
		endTagged(text)
	}
}

// installs is a computer where dmc-agent can be installed. Its file is a copy of this program, so that another version can be made of it.
func (d *desk) installs(name string) (c *computer, y standSystem, file string) {
	d.Helper()
	c = d.computerWith(name, d.self(), "stand-setup")
	y = standSystem(filepath.Join(c.dir, "system"))
	for _, dir := range []string{string(y), filepath.Join(c.dir, "down")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			d.Fatal(err)
		}
	}
	file = filepath.Join(c.dir, "down", "dmc-agent.exe")
	d.copies(d.self(), file, "")
	c.more = []string{"DMC_TEST_SYSTEM=" + string(y), "DMC_TEST_SELF=" + file, "HOME=" + filepath.Join(c.dir, "home"), "USERPROFILE=" + filepath.Join(c.dir, "home"),
		"XDG_CONFIG_HOME=" + filepath.Join(c.dir, "home", ".config"), "XDG_RUNTIME_DIR=" + filepath.Join(c.dir, "run")}
	d.Cleanup(func() {
		c.types("", "uninstall")
		y.fall(d.T, "dmc-ssh")
		y.fall(d.T, "dmc-agent")
		if d.Failed() {
			for _, name := range []string{"log", "dmc-agent.log", "dmc-ssh.log"} {
				b, _ := os.ReadFile(y.file(name))
				d.Logf("%s:\n%s", name, b)
			}
		}
	})
	return c, y, file
}

// copies makes a program with something behind its end, which changes its hash and nothing else.
func (d *desk) copies(from, to, more string) {
	d.Helper()
	b, err := os.ReadFile(from)
	if err == nil {
		err = os.WriteFile(to, append(b, more...), 0o700)
	}
	if err != nil {
		d.Fatal(err)
	}
}

func (y standSystem) log(t *testing.T) string {
	b, err := os.ReadFile(y.file("log"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The whole way of a computer: one line installs it, the same line repairs it, another file updates it, and uninstall takes it away.
func TestInstallRepairUpdateUninstall(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.patient()
	w := d.way()
	d.controller()
	d.realDoor(w)
	c, y, file := d.installs("new")
	line := []string{"install", "--join", d.invite("linux-1")}

	out, errs, code := c.types("", line...)
	if code != 0 || !strings.Contains(out, "Connected: the controller took the first report of linux-1 at ") ||
		!strings.Contains(out, "Checked again: agent runs, controller takes its reports.") {
		t.Fatalf("code %d, %s%s", code, out, errs)
	}
	d.measured()
	first := c.is(host.Up)

	os.Remove(y.file("log"))
	out, errs, code = c.types("", line...)
	if code != 0 || !strings.Contains(out, "used here before, for linux-1: this is a repair") || !strings.Contains(out, "In place: ") {
		t.Fatalf("again: code %d, %s%s", code, out, errs)
	}
	if now := c.is(host.Up); !now.Since.Equal(first.Since) {
		t.Errorf("the connection was cut: up since %s, and before since %s", now.Since, first.Since)
	}
	for _, word := range []string{"/create", "/end", "/run", " stop ", " start ", " enable "} {
		if strings.Contains(y.log(t), word) {
			t.Errorf("nothing was wrong, and it has run:\n%s", y.log(t))
		}
	}

	d.copies(d.self(), file, "another version")
	out, errs, code = c.types("", line...)
	if code != 0 || !strings.Contains(out, "Updated: ") {
		t.Fatalf("an update: code %d, %s%s", code, out, errs)
	}
	if now := c.is(host.Up); now.Since.Equal(first.Since) {
		t.Error("the former agent still runs")
	}

	// The new file is no program at all: the one before works again.
	if err := os.WriteFile(file, []byte("this is no program"), 0o700); err != nil {
		t.Fatal(err)
	}
	out, errs, code = c.types("", line...)
	if code != 69 || !strings.Contains(out, "The one before is back, and runs") && !strings.Contains(out, "the one before stays") {
		t.Fatalf("a bad update: code %d, %s%s", code, out, errs)
	}
	c.is(host.Up)

	// It is typed with the program that goes away, and on Windows that one is in use.
	installed := filepath.Join(c.dir, "home", ".local", "bin", "dmc-agent")
	if runtime.GOOS == "windows" {
		installed = filepath.Join(c.dir, "dmc-agent", "dmc-agent.exe")
	}
	c.program[0] = installed
	c.more = append(c.more, "DMC_TEST_SELF="+installed, "TEMP="+filepath.Join(c.dir, "down"), "TMP="+filepath.Join(c.dir, "down"))
	out, errs, code = c.types("", "uninstall")
	c.program[0] = d.self()
	if code != 0 || !strings.Contains(out, "dmc agent remove linux-1") {
		t.Fatalf("uninstall: code %d, %s%s", code, out, errs)
	}
	if s := c.status(); s.State != "" {
		t.Errorf("an agent still runs: %+v", s)
	}
	for _, path := range []string{installed, c.setupFile("agent.toml"), c.setupFile("key"), c.setupFile("status.json")} {
		if _, err := os.Lstat(path); err == nil {
			t.Errorf("%s is still there", path)
		}
	}
}

// setupFile is file for a computer with the usual folders of its system.
func (c *computer) setupFile(name string) string {
	if runtime.GOOS != "windows" && name == "agent.toml" {
		return filepath.Join(c.dir, "home", ".config", "dmc-agent", name)
	}
	return c.file(name)
}

// connect starts the agent when it is installed and does not run.
func TestConnectStartsWhatIsInstalled(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.patient()
	w := d.way()
	d.controller()
	d.realDoor(w)
	c, y, _ := d.installs("new")
	out, errs, code := c.types("", "install")
	if code != 0 || !strings.Contains(out, "It is not connected and sends nothing yet.") {
		t.Fatalf("code %d, %s%s", code, out, errs)
	}
	c.is(host.New)
	y.fall(d.T, "dmc-agent")
	d.until("the agent has ended", func() string {
		if s := c.status(); s.State == "" || time.Since(s.At) > 2*time.Second {
			return ""
		}
		return "its status is still new"
	})
	os.Remove(c.file("status.json")) // a killed agent leaves it, and it counts for half a minute
	if runtime.GOOS == "windows" {   // somebody has turned Start at Sign-In off
		file := y.file("dmc-agent.xml")
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		const on = "<Enabled>true</Enabled>"
		at := strings.LastIndex(string(b), on)
		if err := os.WriteFile(file, []byte(string(b[:at])+"<Enabled>false</Enabled>"+string(b[at+len(on):])), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, errs, code = c.types(d.invite("linux-1")+"\ny\n", "connect")
	if code != 0 || !strings.Contains(out, "Connected as linux-1.") {
		t.Fatalf("connect: code %d, %s%s", code, out, errs)
	}
	last := out[strings.LastIndexByte(strings.TrimSpace(out), '\n')+1:] // that is all the page shows
	if strings.Contains(last, "Start at Sign-In was off: ") != (runtime.GOOS == "windows") || !strings.Contains(last, "Connected as linux-1.") {
		t.Errorf("the last line of connect is %q", last)
	}
	d.measured()
}

// agentsOfDoor puts files where the door looks for them.
func (d *desk) agentsOfDoor(from string) (hash string) {
	d.Helper()
	dir := filepath.Join(d.dir, "door", "agents")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		d.Fatal(err)
	}
	for _, name := range []string{"agent-linux", "agent-windows.exe"} {
		d.copies(from, filepath.Join(dir, name), "")
	}
	b, err := os.ReadFile(filepath.Join(dir, "agent-linux"))
	if err != nil {
		d.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// The line that people paste, with the door as the server of the file. Only the folder and the word for the system of the test differ.
func TestThePastedLine(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.patient()
	w := d.way()
	d.controller()
	d.realDoor(w)
	c, _, _ := d.installs("new")
	hash := d.agentsOfDoor(d.self())
	down := filepath.Join(c.dir, "down")
	paste := func(address, hash, join string) (string, error) {
		var cmd *exec.Cmd
		if runtime.GOOS == "windows" {
			if _, err := exec.LookPath("powershell"); err != nil {
				t.Skip("there is no PowerShell here")
			}
			cmd = exec.Command("powershell", "-NoProfile", "-Command", "cd '"+down+"'; rm dmc-agent.exe -ea 0; curl.exe -fsSo dmc-agent.exe http://"+address+
				"/w; if (-not (Test-Path dmc-agent.exe)) { 'The controller did not give the file. Wait a minute, check the network, then paste this line again.' } elseif ((Get-FileHash dmc-agent.exe).Hash -eq '"+
				hash+"') { .\\dmc-agent.exe stand-setup install --join "+join+" } else { 'Not the file that the controller named, or not all of it. Paste this line again. When that does not help, get a new line on your PC.' }")
		} else {
			if _, err := exec.LookPath("curl"); err != nil {
				if _, err := exec.LookPath("wget"); err != nil {
					t.Skip("there is neither curl nor wget here")
				}
			}
			cmd = exec.Command("sh", "-c", "cd ~ && rm -f dmc-agent && u=http://"+address+"/l && (curl -fsS $u || wget -qO- $u) > dmc-agent && echo '"+hash+
				"  dmc-agent' | sha256sum -c && chmod +x dmc-agent && ./dmc-agent stand-setup install --join "+join)
		}
		cmd.Env = append(append(os.Environ(), "LocalAppData="+c.dir), c.more...)
		cmd.Dir = down
		// It installs the file that it is. PowerShell keeps a list of its modules, and would put it beside these tests.
		cmd.Env = append(cmd.Env, "DMC_TEST_SELF=", "PSModuleAnalysisCachePath="+filepath.Join(down, "modules"))
		if runtime.GOOS != "windows" {
			cmd.Env = append(cmd.Env, "HOME="+filepath.Join(c.dir, "home"))
		}
		cmd.WaitDelay = 2 * time.Second
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	join := d.invite("linux-1")
	nothing := func(what, out string) {
		t.Helper()
		if strings.Contains(out, "Looking at this computer") {
			t.Errorf("%s, and it was started:\n%s", what, out)
		}
	}

	out, err := paste("127.0.0.1:1", hash, join)
	if nothing("nobody answers", out); runtime.GOOS == "windows" && !strings.Contains(out, "The controller did not give the file.") || runtime.GOOS != "windows" && err == nil {
		t.Errorf("a closed port: %v, %s", err, out)
	}
	out, err = paste(w.address, strings.Repeat("0", 64), join)
	if nothing("it is another file", out); runtime.GOOS == "windows" && !strings.Contains(out, "Not the file that the controller named") || runtime.GOOS != "windows" && err == nil {
		t.Errorf("another hash: %v, %s", err, out)
	}
	out, err = paste(w.address, hash, join)
	if err != nil || !strings.Contains(out, "Connected: the controller took the first report of linux-1 at ") {
		t.Fatalf("%v, %s", err, out)
	}
	d.measured()
}

// The two files of the door are for everybody, and nothing else is.
func TestTheDoorHasTheFilesOfTheAgent(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.patient()
	w := d.way()
	d.controller()
	d.realDoor(w)
	d.agentsOfDoor(d.self())
	want, _ := os.ReadFile(d.self())
	for path, code := range map[string]int{"/l": 200, "/w": 200, "/": 404, "/door-key": 404, "/../door-key": 404} {
		a, err := http.Get("http://" + w.address + path)
		for range 100 { // the door may not have seen yet that the download before it, from the same address, has ended
			if err != nil || a.StatusCode != http.StatusTooManyRequests {
				break
			}
			a.Body.Close()
			time.Sleep(50 * time.Millisecond)
			a, err = http.Get("http://" + w.address + path)
		}
		if err != nil {
			t.Errorf("%s: %v", path, err)
			continue
		}
		b, err := io.ReadAll(a.Body)
		a.Body.Close()
		if a.StatusCode != code || err != nil || code == 200 && !bytes.Equal(b, want) {
			t.Errorf("%s: %s, %d bytes, %v", path, a.Status, len(b), err)
		}
	}
}

// standCurl is curl for a Linux that has neither that nor wget.
func standCurl(args []string) int {
	a, err := http.Get(args[len(args)-1])
	if err != nil || a.StatusCode != http.StatusOK {
		return 22
	}
	if _, err := io.Copy(os.Stdout, a.Body); err != nil {
		return 23
	}
	return 0
}

// The line as dmc agent add prints it, pasted into a shell without a change, up to the first report. The other half, the controller and the door
// have the usual places of their user, who lives in the folder of the test. On Linux it is a machine for jobs, so the line has their key too.
func TestThePrintedLine(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	user := filepath.Join(d.dir, "owner")
	config, agents, down := filepath.Join(d.dir, "config", "dmc"), filepath.Join(user, ".local", "share", "dmc-door", "agents"), filepath.Join(d.dir, "tools")
	for _, dir := range []string{config, agents, down, filepath.Join(user, ".ssh"), filepath.Join(d.dir, "dmc")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	more := []string{"HOME=" + user, "USERPROFILE=" + user, "XDG_CONFIG_HOME=" + filepath.Dir(config), "AppData=" + filepath.Dir(config), "XDG_RUNTIME_DIR=" + d.dir, "LocalAppData=" + d.dir}
	begin := func(stdin string, args ...string) *process {
		t.Helper()
		cmd := d.command(context.Background(), "local.toml", args...)
		cmd.Env, cmd.Stdin = append(cmd.Env, more...), strings.NewReader(stdin)
		return d.watch(&process{d: d, ended: make(chan struct{}), cmd: cmd})
	}

	jobs, kind, name, shells := runtime.GOOS == "linux", "windows", "agent-windows.exe", []string{"cmd", "powershell"}
	if jobs {
		kind, name, shells = "linux", "agent-linux", []string{"sh", "bash"}
		if _, err := exec.LookPath("curl"); err != nil {
			if err := os.Symlink(d.self(), filepath.Join(down, "curl")); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, shell := range shells {
		if _, err := exec.LookPath(shell); err != nil {
			t.Skip(err)
		}
	}
	d.patient()
	text, err := os.ReadFile(filepath.Join(d.dir, "cluster.toml"))
	if err != nil {
		t.Fatal(err)
	}
	at, end := strings.Index(string(text), "[runner."), strings.Index(string(text), "[times]")
	runner := ""
	if jobs {
		runner = "[runner.linux-1]\nnode = \"linux-1\"\nlabels = [\"linux\"]\nssh = \"linux-1\"\n"
	}
	d.write("config/dmc/machines.toml", string(text[:at])+runner+string(text[end:]))
	d.write("local.toml", "machine = \"win-1\"\ncontroller = \"local\"\n")
	d.socket = filepath.Join(d.dir, "dmc", "control.sock")
	d.client("client.toml", "win-1")
	w := d.way()
	d.write("config/dmc/door.toml", fmt.Sprintf("listen = %q\n", w.address))
	word := sshKey(t, filepath.Join(user, ".ssh", "id_ed25519"))
	if err := os.WriteFile(filepath.Join(user, ".ssh", "id_ed25519.pub"), []byte("ssh-ed25519 "+word+" anna@win-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.copies(d.self(), filepath.Join(agents, name), "")

	p := begin("", "controller", "--dir", filepath.Join(d.dir, "state"))
	d.until("the controller listens", func() string {
		if strings.Contains(p.text(), "listens on") {
			return ""
		}
		return "it has said: " + p.text()
	})
	d.listens(begin("", "door"), w)

	c, _, _ := d.installs("new")
	home := filepath.Join(c.dir, "home")
	paste := func(shell, line string) string {
		t.Helper()
		args := map[string][]string{"cmd": {"/d", "/q"}, "powershell": {"-NoProfile", "-Command", "-"}}[shell]
		ctx, stop := context.WithTimeout(t.Context(), 90*time.Second)
		defer stop()
		cmd := exec.CommandContext(ctx, shell, args...)
		cmd.Dir = home
		// It installs the file that it is. PowerShell keeps a list of its modules, and would put it beside these tests.
		cmd.Env = append(append(append(os.Environ(), "LocalAppData="+c.dir, "AppData="+c.dir), c.more...), "DMC_TEST_SELF=", "PSModuleAnalysisCachePath="+filepath.Join(down, "modules"),
			"HOMEDRIVE="+filepath.VolumeName(home), "HOMEPATH="+strings.TrimPrefix(home, filepath.VolumeName(home)), "PATH="+down+string(filepath.ListSeparator)+os.Getenv("PATH"))
		cmd.Stdin = strings.NewReader(line + "\n")
		cmd.WaitDelay = 2 * time.Second
		out, _ := cmd.CombinedOutput() // nobody reads the exit code of a line that he has pasted
		return string(out)
	}
	real, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	for _, shell := range shells {
		if at := paste(shell, map[bool]string{true: "cd; pwd", false: `powershell -NoProfile -Command "cd ~; (pwd).Path"`}[jobs]); !strings.Contains(at, home) && !strings.Contains(at, real) {
			t.Fatalf("%s: the home folder is not that of the test, so the line is not tried: %s", shell, at)
		}
	}
	printed := func(p *process) (line string) {
		t.Helper()
		d.until("the line is there", func() string {
			if line, _, _ = strings.Cut(strings.TrimSpace(p.out.String()), "\n"); !strings.Contains(line, "dmc-agent") || !strings.HasSuffix(p.out.String(), "\n") {
				return "it has said: " + p.out.String() + p.text()
			}
			return ""
		})
		return line
	}

	add := begin(map[bool]string{true: "1\n\n", false: "2\n"}[jobs], "agent", "add", "linux-1")
	line := printed(add)
	out := paste(shells[0], line)
	if !strings.Contains(out, "Connected: the controller took the first report of linux-1 at ") {
		t.Fatalf("%s\n%s", line, out)
	}
	if key, err := setup.ReadKey(word); err != nil || strings.Contains(out, key.Fingerprint()) != jobs {
		t.Errorf("the key for jobs: %v\n%s", err, out)
	}
	if jobs {
		d.until("the first report", func() string {
			if strings.Contains(add.text(), "First report") {
				return ""
			}
			return add.text()
		})
		add.kill() // no SSH server of this test answers there
	} else if n := add.code(); n != 0 || !strings.Contains(add.text(), "linux-1 is measured, and takes no jobs.") {
		t.Errorf("code %d\n%s", n, add.text())
	}
	first := c.is(host.Up)

	// The code is used up, and here that is no fault.
	if out := paste(shells[1], line); !strings.Contains(out, "used here before, for linux-1: this is a repair") {
		t.Errorf("the same line again: %s", out)
	}
	if now := c.is(host.Up); !now.Since.Equal(first.Since) {
		t.Errorf("the connection was cut: up since %s, and before since %s", now.Since, first.Since)
	}

	// The controller has another file now. The line from before names the old one, and dmc agent line prints one that updates.
	d.copies(d.self(), filepath.Join(agents, name), "another version")
	if out := paste(shells[0], line); strings.Contains(out, "Looking at this computer") || !strings.Contains(out, map[bool]string{true: "dmc-agent: FAILED", false: "Not the file that the controller named"}[jobs]) {
		t.Errorf("the line from before: %s", out)
	}
	p = begin("", "agent", "line", kind)
	if out := paste(shells[1], printed(p)); !strings.Contains(out, "Updated: ") {
		t.Errorf("%s\n%s", p.out.String(), out)
	}
	if now := c.is(host.Up); now.Since.Equal(first.Since) {
		t.Error("the former agent still runs")
	}
}

// sshKey is a key of SSH: the word for --jobs, and the file for ssh.
func sshKey(t *testing.T, path string) (word string) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	text := func(b []byte, words ...[]byte) []byte {
		for _, w := range words {
			b = append(binary.BigEndian.AppendUint32(b, uint32(len(w))), w...)
		}
		return b
	}
	blob := text(nil, []byte("ssh-ed25519"), public)
	secret := text([]byte{0, 0, 0, 7, 0, 0, 0, 7}, []byte("ssh-ed25519"), public, private, nil)
	for i := byte(1); len(secret)%8 != 0; i++ {
		secret = append(secret, i)
	}
	file := text([]byte("openssh-key-v1\x00"), []byte("none"), []byte("none"), nil)
	file = text(append(file, 0, 0, 0, 1), blob, secret)
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "OPENSSH PRIVATE KEY", Bytes: file}), 0o600); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(blob)
}
