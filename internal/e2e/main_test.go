// Package e2e has only tests. They run the real program, as people and other machines do, in a folder of their own.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// dmc is the program that is tested. $DMC_TEST_PROGRAM names one that was built before, for a system without Go. As an agent, the one from here
// looks for another of the tests, and not for the one that this computer may have.
var dmc string

// agent is dmc-agent, and $DMC_TEST_AGENT one that was built before. The one from here looks for others as dmc does.
var agent string

// testName is what the name of such an agent begins with. On Windows only a program with it is started as an agent: another one has an icon.
const testName = `Local\dmc-test-`

// release is the version of dmc, set as for a release. A program that was built before has its own.
var release = "9.9.9"

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		if stand := stands[os.Args[1]]; stand != nil { // dmc or a test has started this program as something else
			os.Exit(stand(os.Args[2:]))
		}
		if os.Args[1] == "install" && os.Getenv("DMC_TEST_SYSTEM") != "" { // the line that somebody pastes knows nothing of stands
			os.Exit(standSetup(os.Args[1:]))
		}
		switch filepath.Base(os.Args[0]) {
		case "wsl.exe":
			os.Exit(standWSL())
		case ownShell:
			os.Exit(standShellHere())
		case "docker", "docker.exe", "systemd-run", "systemctl":
			os.Exit(standFull(os.Args))
		}
		if filepath.Base(os.Args[0]) == "curl" {
			os.Exit(standCurl(os.Args[1:]))
		}
	}
	for _, name := range []string{"JOB", "RUNNER", "MACHINE", "CPUS", "MEM", "PREFIX", "LABEL"} {
		os.Unsetenv("DMC_" + name) // these tests may run in a seat themselves
	}
	os.Exit(func() int {
		if dmc = os.Getenv("DMC_TEST_PROGRAM"); dmc != "" {
			out, _ := exec.Command(dmc, "version").Output() // dmc 0.2.0, protocol 1, linux/amd64
			release, _, _ = strings.Cut(strings.TrimPrefix(string(out), "dmc "), ",")
			agent = os.Getenv("DMC_TEST_AGENT")
			return m.Run()
		}
		dir, err := os.MkdirTemp("", "dmc-test-")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		defer os.RemoveAll(dir)
		dmc, agent = filepath.Join(dir, "dmc"), filepath.Join(dir, "dmc-agent")
		if runtime.GOOS == "windows" {
			dmc, agent = dmc+".exe", agent+".exe"
		}
		const module = "github.com/FireStarsSoft/Bored-Manager-DMC/"
		self, err := os.Executable() // it is ssh too, see standThere. Linux finds that in PATH
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		flags := "-X " + module + "internal/host.Version=" + release
		for path, more := range map[string]string{dmc: fmt.Sprintf(" -X '%sinternal/link.sshProgram=%s' -X %sinternal/cli.ownAddress=127.0.0.1 -X %sinternal/host.agentName=%s%d-dmc", module, self, module, module, testName, os.Getpid()), agent: fmt.Sprintf(` -X %sinternal/host.agentName=%s%d`, module, testName, os.Getpid())} {
			name := strings.TrimSuffix(filepath.Base(path), ".exe")
			if out, err := exec.Command("go", "build", "-ldflags", flags+more, "-o", path, module+"cmd/"+name).CombinedOutput(); err != nil {
				fmt.Fprintf(os.Stderr, "go build: %v\n%s", err, out)
				return 1
			}
		}
		return m.Run()
	}())
}

// noSpeed: a measurement that begins by itself would be in the way of what a test looks at. Those of gauge_test.go take it out.
const noSpeed = "measure_speed = false\n"

// machines is the configuration of every test. The times are short, but each that means "gone" is several times as long as the signs
// that it waits for: a busy computer must not make a test fail.
const machines = `
utc_offset = "+07:00"
refresh_ms = 200
` + noSpeed + `

[node.win-1]
kind    = "windows"
reserve = { cpu = 2, ram = 10, commit = 10 }

[node."win-1/wsl"]
kind    = "wsl-vm"
parent  = "win-1"
reserve = { cpu = 2, ram = 2 }

[node.linux-1]
kind    = "linux"
reserve = { cpu = 2, ram = 2 }

[runner.win-1]
node   = "win-1"
labels = ["windows", "x64"]

[runner.wsl]
node   = "win-1/wsl"
labels = ["linux", "x64", "docker"]

[runner.linux-1]
node   = "linux-1"
labels = ["linux", "x64", "docker"]
ssh    = "linux-1"

[times]
end_readings = 2
beat        = "500ms"
answer      = "1500ms"
tick        = "200ms"
late        = "2s"
stale       = "3s"
warm_agent  = "500ms"
holder_lost = "5s"
`

// desk is a folder with all that one controller needs. The controller comes and goes.
type desk struct {
	*testing.T
	dir, socket string
}

func newDesk(t *testing.T) *desk {
	dir, err := os.MkdirTemp("", "dmc-test-") // shorter than t.TempDir: the path of a socket has little room
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	d := &desk{T: t, dir: dir, socket: filepath.Join(dir, "run", "control.sock")} // the controller makes run, closed to others
	d.write("cluster.toml", machines)
	d.client("client.toml", "win-1")
	return d
}

// client writes the configuration of somebody on a machine. more are flags of the gateway, as a key with a forced command fixes them.
func (d *desk) client(name, machine string, more ...string) {
	d.Helper()
	d.connect(name, machine, append([]string{dmc, "gateway", "--socket", d.socket}, more...)...)
}

// connect writes one that reaches the controller with a command of its own.
func (d *desk) connect(name, machine string, command ...string) {
	d.Helper()
	words, err := json.Marshal(command) // for these texts TOML has the same form
	if err != nil {
		d.Fatal(err)
	}
	d.write(name, fmt.Sprintf("machine = %q\nconnect = %s\n", machine, words))
}

func (d *desk) write(name, text string) {
	d.Helper()
	if err := os.WriteFile(filepath.Join(d.dir, name), []byte(text), 0o600); err != nil {
		d.Fatal(err)
	}
}

// text is what a process has printed until now. Two goroutines use it.
type text struct {
	mu sync.Mutex
	b  bytes.Buffer // guarded by mu
}

func (t *text) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.b.Write(b)
}

func (t *text) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.b.String()
}

// process is a dmc that goes on while the test does something else.
type process struct {
	d         *desk
	cmd       *exec.Cmd
	out, errs text
	ended     chan struct{} // closed when it has ended; then cmd.ProcessState can be read
}

// text is all that it has said to people.
func (p *process) text() string { return p.errs.String() }

// kill ends it without a warning, as a power cut does.
func (p *process) kill() {
	p.cmd.Process.Kill()
	<-p.ended
}

// code waits for its end.
func (p *process) code() int {
	p.d.Helper()
	select {
	case <-p.ended:
	case <-time.After(20 * time.Second):
		p.d.Fatalf("dmc %s has not ended after 20 s", strings.Join(p.cmd.Args[1:], " "))
	}
	return p.cmd.ProcessState.ExitCode()
}

// start runs a dmc that goes on until its end or that of the test.
func (d *desk) start(args ...string) *process {
	d.Helper()
	return d.startAs("client.toml", args...)
}

// startAs is start for somebody with another configuration.
func (d *desk) startAs(config string, args ...string) *process {
	d.Helper()
	p := &process{d: d, ended: make(chan struct{})}
	p.cmd = d.command(context.Background(), config, args...)
	return d.watch(p)
}

// watch starts a process and keeps what it says.
func (d *desk) watch(p *process) *process {
	d.Helper()
	p.cmd.Stdout, p.cmd.Stderr = &p.out, &p.errs
	if err := p.cmd.Start(); err != nil {
		d.Fatal(err)
	}
	go func() {
		p.cmd.Wait() // how it ended is in cmd.ProcessState
		close(p.ended)
	}()
	d.Cleanup(func() {
		p.kill()
		if d.Failed() {
			d.Logf("dmc %s said:\n%s%s", p.cmd.Args[1], p.out.String(), p.text())
		}
	})
	return p
}

func (d *desk) command(ctx context.Context, config string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, dmc, args...)
	cmd.Env = append(os.Environ(), "DMC_CONFIG="+filepath.Join(d.dir, config))
	cmd.WaitDelay = 2 * time.Second // the work of a dmc run that was killed goes on, and has its stdout
	return cmd
}

// serve is the command line of a controller.
func (d *desk) serve(more ...string) []string {
	return append([]string{"controller", "--config", filepath.Join(d.dir, "cluster.toml"), "--dir", filepath.Join(d.dir, "state"), "--socket", d.socket}, more...)
}

// controller starts one and waits until it listens.
func (d *desk) controller(more ...string) *process {
	d.Helper()
	p := d.start(d.serve(more...)...)
	d.until("the controller listens", func() string {
		if strings.Contains(p.text(), "listens on") {
			return ""
		}
		return "it has said: " + p.text()
	})
	return p
}

// agent comes in through a real gateway and says what it is told to.
func (d *desk) agent(machine string) *link.Client {
	d.Helper()
	l := link.To(conf.Link{Connect: []string{dmc, "gateway", "--role", "agent", "--machine", machine, "--socket", d.socket}})
	c := link.Start(context.Background(), l, wire.Hello{Proto: wire.Proto, Version: "0.1.0", Machine: machine})
	d.Cleanup(func() { c.Close() })
	return c
}

func (d *desk) report(c *link.Client, r wire.Report) wire.Answer {
	d.Helper()
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	a, err := c.Ask(ctx, wire.KindReport, r)
	if err != nil {
		d.Fatalf("a report: %v; %v", err, c.State().Err)
	}
	return a
}

// run runs one command to its end.
func (d *desk) run(args ...string) (stdout, stderr string, code int) {
	d.Helper()
	return d.runAs("client.toml", args...)
}

func (d *desk) runAs(config string, args ...string) (stdout, stderr string, code int) {
	d.Helper()
	ctx, stop := context.WithTimeout(context.Background(), 25*time.Second)
	defer stop()
	cmd := d.command(ctx, config, args...)
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		d.Fatal(err)
	}
	return out.String(), errs.String(), cmd.ProcessState.ExitCode()
}

// queue is dmc queue --json, read by the types that other programs use.
func (d *desk) queue() view.Answer {
	d.Helper()
	out, errs, code := d.run("queue", "--json")
	if code != 0 || errs != "" || strings.Count(out, "\n") != 1 {
		d.Fatalf("dmc queue --json: code %d, %q\n%s", code, errs, out)
	}
	return decode(d.T, out)
}

func decode(t *testing.T, out string) (a view.Answer) {
	t.Helper()
	r := json.NewDecoder(strings.NewReader(out))
	r.DisallowUnknownFields()
	if err := r.Decode(&a); err != nil || a.Format != view.Version {
		t.Fatalf("format %d: %v\n%s", a.Format, err, out)
	}
	return a
}

// until asks again until f has nothing to say.
func (d *desk) until(what string, f func() string) {
	d.Helper()
	d.within(20*time.Second, what, f)
}

func (d *desk) within(most time.Duration, what string, f func() string) {
	d.Helper()
	end := time.Now().Add(most)
	for {
		why := f()
		if why == "" {
			return
		}
		if time.Now().After(end) {
			d.Fatalf("%s: not after %s: %s", what, most, why)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
