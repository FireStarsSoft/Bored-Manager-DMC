package e2e

import (
	"bufio"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// lab is the machine of a controller that is reached over ssh and where systemd looks after the controller. Both are scripts here, which
// write down what they were told.
type lab struct {
	*desk
	home, bin string
}

func (d *desk) lab() *lab {
	d.Helper()
	l := &lab{d, filepath.Join(d.dir, "home"), filepath.Join(d.dir, "bin")}
	for _, dir := range []string{l.home, l.bin, filepath.Join(d.dir, "config", "dmc"), filepath.Join(d.dir, "xdg"), filepath.Join(l.home, ".local", "share", "dmc-door", "agents")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			d.Fatal(err)
		}
	}
	d.write("home/.local/share/dmc-door/agents/agent-linux", "the agent")
	d.write("config/dmc/door.toml", "")
	script := func(name, text string) {
		if err := os.WriteFile(filepath.Join(l.bin, name), []byte("#!/bin/sh\n"+strings.NewReplacer("DIR", d.dir, "DMC", dmc).Replace(text)), 0o700); err != nil {
			d.Fatal(err)
		}
	}
	// A key with a forced command starts that, whatever it is asked for.
	script("ssh", `echo "$@" >> DIR/ssh.log
if [ "$1" = -G ]; then echo "hostname $3"; echo "proxycommand dmc connect %h"; echo "identityfile ~/.ssh/id_ed25519"; exit; fi
while true; do case "$1" in -T|--) shift;; -o) shift 2;; *) break;; esac; done
if [ -e DIR/$1.env ]; then . DIR/$1.env; fi
shift
if [ -e DIR/forced ]; then exec sh -c "$(cat DIR/forced)"; fi
exec sh -c "$*"
`)
	script("systemctl", `echo "$@" >> DIR/systemctl.log
[ "$2" = restart ] || exit 0
if [ -e DIR/pid ]; then
	kill $(cat DIR/pid)
	while kill -0 $(cat DIR/pid) 2>/dev/null; do sleep 0.05; done
fi
DMC controller --dir DIR/state </dev/null >>DIR/controller.log 2>&1 &
echo $! > DIR/pid
`)
	return l
}

// command is dmc on the computer of the owner. What ssh starts gets the same environment.
func (l *lab) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := l.desk.command(ctx, "pc.toml", args...)
	cmd.Env = append(cmd.Env, "HOME="+l.home, "XDG_CONFIG_HOME="+filepath.Join(l.dir, "config"), "XDG_RUNTIME_DIR="+filepath.Join(l.dir, "xdg"), "PATH="+l.bin+":"+os.Getenv("PATH"))
	return cmd
}

func (l *lab) begin(stdin string, args ...string) *process {
	l.Helper()
	cmd := l.command(context.Background(), args...)
	cmd.Stdin = strings.NewReader(stdin)
	return l.watch(&process{d: l.desk, ended: make(chan struct{}), cmd: cmd})
}

func (l *lab) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(l.dir, name))
	return string(b)
}

// controller starts the one of this lab as systemd would, and ends the newest one with the test.
func (l *lab) controller() {
	l.Helper()
	t, d := l.T, l.desk
	t.Cleanup(func() {
		if pid := strings.TrimSpace(l.read("pid")); pid != "" {
			exec.Command("kill", pid).Run() // the controller that the script has started last
			// It writes into the folder of the test until its end, and that folder is removed next.
			for range 100 {
				if exec.Command("kill", "-0", pid).Run() != nil {
					return
				}
				time.Sleep(50 * time.Millisecond)
			}
			t.Errorf("the controller %s has not ended", pid)
		}
	})
	if out, err := l.commandOf("systemctl", "--user", "restart", "dmc-controller.service").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	d.until("the controller listens", func() string {
		if strings.Contains(l.read("controller.log"), "listens on") {
			return ""
		}
		return "it has said: " + l.read("controller.log")
	})
}

// The whole way of a new machine: over ssh to the other half, a controller that restarts, a real door and a real agent. And back out.
func TestAddingOverSSH(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	l := d.lab()
	d.write("pc.toml", fmt.Sprintf("machine = \"win-1\"\ncontroller = \"lab-1\"\nprogram = %q\n", dmc))
	d.write("config/dmc/machines.toml", strings.Replace(machines, `holder_lost = "5s"`, `holder_lost = "30s"`, 1))
	if err := os.MkdirAll(filepath.Join(d.dir, "door"), 0o700); err != nil {
		t.Fatal(err)
	}
	w := d.way()
	d.write("config/dmc/door.toml", fmt.Sprintf("listen = %q\n", w.address))
	l.controller()
	d.listens(l.begin("", "door"), w)

	// A key for CI or an agent only ever gets its gateway.
	for _, role := range []string{"ci --machine linux-1", "agent --machine linux-1", "view"} {
		d.write("forced", dmc+" gateway --role "+role)
		for _, args := range [][]string{{"agent", "add", "linux-2"}, {"agent", "remove", "linux-1"}, {"agent", "line", "linux"}} {
			p := l.begin("linux\n2\n\ny\n", args...)
			if code := p.code(); code == 0 || !strings.Contains(p.text(), "is one for CI or for an agent") || p.out.String() != "" {
				t.Errorf("%s with the key for %s: code %d\n%s%s", strings.Join(args, " "), role, code, p.out.String(), p.text())
			}
		}
	}
	if err := os.Remove(filepath.Join(d.dir, "forced")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(d.dir, "config", "dmc", "machines.d")); err == nil || strings.Count(l.read("systemctl.log"), "restart") != 1 {
		t.Fatalf("a key that may not has changed something: %v\n%s", err, l.read("systemctl.log"))
	}

	p := l.begin("linux\n2\n\ny\n", "agent", "add", "linux-2")
	var code string
	d.until("the line is there", func() string {
		if code = regexp.MustCompile(`dmc-join-1\.\S+`).FindString(p.out.String()); code == "" {
			return "it has said: " + p.out.String() + p.text()
		}
		return ""
	})
	c := d.computer("two")
	if out, errs, n := c.types(code+"\ny\n", "connect"); n != 0 && n != 69 { // no agent runs yet to say more
		t.Fatalf("connect: code %d\n%s%s", n, out, errs)
	}
	c.begin("run")
	if n := p.code(); n != 0 || !strings.Contains(p.text(), "First report") || !strings.Contains(p.text(), "linux-2 is measured") {
		t.Fatalf("code %d\n%s", n, p.text())
	}
	if f := l.read("config/dmc/machines.d/linux-2.toml"); !strings.Contains(f, "[node.linux-2]") {
		t.Errorf("the file: %s", f)
	}
	// Only fixed words, and never the code.
	for line := range strings.Lines(l.read("ssh.log")) {
		if words := strings.Fields(line); strings.Contains(line, "agent there") != (words[len(words)-1] == "there") || strings.Contains(line, "linux-2") || strings.Contains(line, "dmc-join-1") {
			t.Errorf("ssh was told %s", line)
		}
	}
	if strings.Contains(l.read("controller.log")+p.text(), code) {
		t.Error("the code stands in what was logged")
	}

	p = l.begin("", "agent", "remove", "linux-2")
	if n := p.code(); n != 0 || !strings.Contains(p.text(), "linux-2 is removed") || l.read("config/dmc/machines.d/linux-2.toml") != "" {
		t.Errorf("code %d\n%s", n, p.text())
	}
	c.is("lost")
}

// The same for a machine that takes jobs: it is closed until a real command has run there, in the way of dmc run --there.
func TestAddingAMachineForJobs(t *testing.T) {
	t.Parallel()
	if out, err := exec.Command("systemctl", "--user", "show", "--property=Version").CombinedOutput(); err != nil {
		t.Skipf("systemd does not run for this user: %v: %s", err, out)
	}
	d := newDesk(t)
	l := d.lab()
	d.write("pc.toml", fmt.Sprintf("machine = \"win-1\"\ncontroller = \"lab-1\"\nprogram = %q\n", dmc))
	d.write("config/dmc/machines.toml", strings.Replace(machines, `holder_lost = "5s"`, `holder_lost = "30s"`, 1))
	c := d.computer("two")
	for _, dir := range []string{filepath.Join(l.home, ".ssh"), filepath.Join(c.dir, "home", ".local", "bin")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	d.write("home/.ssh/id_ed25519.pub", "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAABAgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4f anna@win-1\n")
	d.write("home/.ssh/id_ed25519", "nobody opens this\n")
	w := d.way()
	d.write("config/dmc/door.toml", fmt.Sprintf("listen = %q\n", w.address))
	l.controller()
	d.listens(l.begin("", "door", "--dir", filepath.Join(d.dir, "door")), w)

	d.write("two/home/.local/bin/dmc-agent", "#!/bin/sh\nexec "+d.self()+" stand-agent \"$@\"\n")
	if err := os.Chmod(filepath.Join(c.dir, "home", ".local", "bin", "dmc-agent"), 0o700); err != nil {
		t.Fatal(err)
	}
	d.write("linux-2.env", fmt.Sprintf("export HOME=%s XDG_CONFIG_HOME=%s XDG_RUNTIME_DIR=%q PATH=%q\n", filepath.Join(c.dir, "home"), filepath.Join(c.dir, "config"), os.Getenv("XDG_RUNTIME_DIR"), os.Getenv("PATH")))
	shown := func() (m view.Machine) {
		t.Helper()
		out, err := l.command(context.Background(), "queue", "--json").Output()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		for _, m := range decode(t, string(out)).Machines {
			if m.Name == "linux-2" {
				return m
			}
		}
		return m
	}

	project := "test-" + strings.ToLower(rand.Text()[:8])
	p := l.begin("linux\n1\n\n"+project+"\n1\n\ny\n\n", "agent", "add", "linux-2")
	var code string
	d.until("the line is there", func() string {
		if code = regexp.MustCompile(`dmc-join-1\.\S+`).FindString(p.out.String()); code == "" {
			return "it has said: " + p.out.String() + p.text()
		}
		return ""
	})
	if m := shown(); m.Open || !m.Untested || m.Paused {
		t.Errorf("the line is good, and the machine is %+v", m)
	}
	if out, errs, n := c.types(code+"\ny\n", "connect"); n != 0 && n != 69 {
		t.Fatalf("connect: code %d\n%s%s", n, out, errs)
	}
	port := d.echo("127.0.0.1:0").port
	own, err := os.ReadFile(c.file("agent.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.file("agent.toml"), append([]byte(fmt.Sprintf("ssh_port = %d\n", port)), own...), 0o600); err != nil {
		t.Fatal(err)
	}
	c.begin("run")
	if n := p.code(); n != 0 || !strings.Contains(p.text(), "jobs start on the drive home") || !strings.Contains(p.text(), "linux-2 is open for jobs") {
		t.Fatalf("code %d\n%s", n, p.text())
	}
	if m := shown(); !m.Open || m.Untested || l.read("config/dmc/machines.d/.linux-2.add") != "" {
		t.Errorf("after the test it is %+v, %+v", m, m.Closed)
	}
	// The command has run there, and nobody has to fetch anything.
	at := &place{computer: c}
	if left := at.held(); left != "" {
		t.Errorf("left behind: %s", left)
	}
	if list, _ := os.ReadDir(filepath.Join(c.dir, "home", "dmc-jobs", project)); len(list) > 0 {
		t.Errorf("in the folder of the project: %v", list)
	}
	if out, err := l.command(context.Background(), "queue", "--json").Output(); err != nil || len(decode(t, string(out)).Running) > 0 {
		t.Errorf("the test has a seat: %v %s", err, out)
	}
}

// The connection is cut, or somebody ends the session, while the other half is at work: it goes on until it has said all.
func TestTheOtherHalfIsNotEndedInTheMiddle(t *testing.T) {
	t.Parallel()
	l := newDesk(t).lab()
	cmd := l.command(context.Background(), "agent", "there")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(out)
	ask := func(when string) {
		t.Helper()
		io.WriteString(in, "{\"want\":\"dance\",\"machine\":\"linux-2\"}\n")
		if line, err := r.ReadString('\n'); !strings.Contains(line, "does not know what") {
			t.Errorf("%s: %q, %v", when, line, err)
		}
	}
	ask("before") // so it has begun
	for _, s := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		if err := cmd.Process.Signal(s); err != nil {
			t.Error(err)
		}
		time.Sleep(200 * time.Millisecond)
		ask("after " + s.String())
	}
	in.Close()
	if err := cmd.Wait(); err != nil {
		t.Error(err)
	}
}

// The other half with a real controller and a real door. The machine was only measured and gets a runner. Its agent is there all the time, and nobody
// hears the answer.
func TestTheAnswerOfTheOtherHalfIsLost(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	l := d.lab()
	d.write("pc.toml", "machine = \"win-1\"\ncontroller = \"local\"\n")
	d.write("config/dmc/machines.toml", machines)
	if err := os.MkdirAll(filepath.Join(d.dir, "config", "dmc", "machines.d"), 0o700); err != nil {
		t.Fatal(err)
	}
	d.write("config/dmc/machines.d/linux-2.toml", "[node.linux-2]\nid = \"m9\"\nkind = \"linux\"\nreserve = { cpu = 0, ram = 0 }\n")
	w := d.way("linux-2")
	d.write("config/dmc/door.toml", fmt.Sprintf("listen = %q\n", w.address))
	c := d.computer("old")
	if err := os.MkdirAll(filepath.Dir(c.file("key")), 0o700); err != nil {
		t.Fatal(err)
	}
	k := c.key()
	d.write("door/pins.json", fmt.Sprintf(`{"format":1,"pins":[{"machine":"linux-2","role":"agent","key":%q,"since":"2026-12-28T10:00:00Z"}]}`, k.Fingerprint()))
	c.joined("linux-2", w.address, w.door)
	l.controller()
	d.listens(l.begin("", "door", "--dir", filepath.Join(d.dir, "door")), w)
	c.begin("run")

	cmd := l.command(context.Background(), "agent", "there")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	out.Close()
	io.WriteString(in, `{"want":"put","machine":"linux-2","plan":{"machine":"linux-2","kind":"linux","id":"m9","cpu":0,"ram_gib":0,"disk_gib":0,"jobs":true,"projects":["shop"]}}`+"\n")
	in.Close()
	cmd.Wait() // it cannot say its answer, and that is all that fails
	d.until("the agent from before is measured", func() string {
		b, err := l.command(context.Background(), "queue", "--json").Output()
		if err != nil {
			return fmt.Sprintf("%v: %s", err, b)
		}
		for _, m := range decode(t, string(b)).Machines {
			if m.Name != "linux-2" {
				continue
			}
			if m.Open || !m.Untested || m.Paused {
				t.Fatalf("it is not closed as it should be: %+v", m)
			}
			if !m.Read.IsZero() && m.Closed != nil && m.Closed.Kind == "untested" { // nothing else keeps it shut
				return ""
			}
			return fmt.Sprintf("%+v, %+v", m, m.Closed)
		}
		return "it is not there"
	})
	// Nothing that ends a pause opens it, and no restart: also not one without the machine, whose file is there again after that.
	closed := func(when string) {
		t.Helper()
		b, err := l.command(context.Background(), "queue", "--json").Output()
		if err != nil {
			t.Fatalf("%s: %v: %s", when, err, b)
		}
		for _, m := range decode(t, string(b)).Machines {
			if m.Name == "linux-2" && (m.Open || !m.Untested || m.Paused) {
				t.Errorf("%s: %+v, %+v", when, m, m.Closed)
			}
		}
	}
	out2, err := l.command(context.Background(), "resume", "linux-2").CombinedOutput()
	if !strings.Contains(string(out2), "it stays closed: linux-2 is not tested yet. dmc agent add linux-2 tests it and opens it") {
		t.Errorf("dmc resume: %v: %s", err, out2)
	}
	closed("after dmc resume")
	again := func() {
		t.Helper()
		n := strings.Count(l.read("controller.log"), "listens on")
		if out, err := l.commandOf("systemctl", "--user", "restart", "dmc-controller.service").CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		d.until("the controller listens again", func() string {
			if strings.Count(l.read("controller.log"), "listens on") > n {
				return ""
			}
			return "it has said: " + l.read("controller.log")
		})
	}
	again()
	closed("after a restart")
	file, away := filepath.Join(d.dir, "config", "dmc", "machines.d", "linux-2.toml"), filepath.Join(d.dir, "linux-2.toml")
	for _, from := range []string{file, away} {
		if err := os.Rename(from, map[string]string{file: away, away: file}[from]); err != nil {
			t.Fatal(err)
		}
		again()
	}
	closed("after a start without the machine")
}

// commandOf is another program in the same surroundings.
func (l *lab) commandOf(name string, args ...string) *exec.Cmd {
	cmd := l.command(context.Background(), args...)
	cmd.Path, cmd.Args, cmd.Err = filepath.Join(l.bin, name), append([]string{name}, args...), nil
	return cmd
}
