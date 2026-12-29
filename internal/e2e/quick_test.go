package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/cli"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/read"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// Files in the folder of a computer, by which a test changes what its ssh does.
const (
	hangs     = "sign-in-hangs"
	wrongCode = "code-is-lost"
)

// standShell is ssh with a command for the shell over there: whoami, or the one of dmc test for a machine without dmc-agent. yes is false for
// anything else. What dmc sets for a job here does not get there, as with a real one.
func standShell(base string, args []string) (code int, yes bool) {
	n := len(args)
	if base == "" || n < 3 || args[n-2] != "linux-1" || args[n-3] != "--" {
		return 0, false
	}
	exists := func(name string) bool { _, err := os.Stat(filepath.Join(base, name)); return err == nil }
	if exists(shut) {
		fmt.Fprintln(os.Stderr, "anna@linux-1: Permission denied (publickey).")
		return 255, true
	}
	for args[n-1] == "whoami" && exists(hangs) {
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(base); errors.Is(err, fs.ErrNotExist) { // the test is over
		return 97, true
	}
	if args[n-1] == "whoami" {
		fmt.Println("anna")
		return 0, true
	}
	shell := []string{"sh", "-c"}
	if runtime.GOOS == "windows" {
		shell = []string{"cmd.exe", "/d", "/c"}
	}
	cmd := exec.Command(shell[0], append(shell[1:], args[n-1])...)
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "DMC_") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Run()
	if exists(wrongCode) {
		return 0, true
	}
	return cmd.ProcessState.ExitCode(), true
}

// oldAgent names a dmc-agent of an earlier version for TestQuickThere, built with a name that begins with testName:
// go build -ldflags "-X <module>/internal/host.agentName=Local\dmc-test-old" ./cmd/dmc-agent
const oldAgent = "DMC_TEST_OLD_AGENT"

// binFolder is the folder of the stands for wsl.exe and for the shell of the test command. Files in it change what they do.
const binFolder = "DMC_TEST_BIN"

const (
	ubuntuRuns = "ubuntu-runs"
	wrongByte  = "a-byte-is-changed"
	noLabel    = "a-variable-is-lost"
	stays      = "command-stays"
	begun      = "command-has-begun"
	heardStop  = "command-has-heard-a-signal"
)

// asDmc is for tests in which a command is held over there. Its name has the project, which is always dmc here, and the number of the job, which
// begins with 1 in each test, and there is only one with such a name on a computer.
var asDmc sync.Mutex

// ownShell is the program that the test command needs on this system.
var ownShell = map[bool]string{true: "powershell.exe", false: "sh"}[runtime.GOOS == "windows"]

// moreBin has those stands that the real shell shall find too.
const moreBin = "more"

func inBin(name string) bool {
	_, err := os.Stat(filepath.Join(os.Getenv(binFolder), name))
	return err == nil
}

// standWSL is wsl.exe. While nothing runs in it, it must be asked for nothing else than that: everything else would start it. Ubuntu is the
// real sh of this computer, and gets only those variables that a real one would.
func standWSL() int {
	args := os.Args[1:]
	if strings.Join(args, " ") == "-l --running --quiet" {
		if !inBin(ubuntuRuns) {
			fmt.Println("There are no running distributions.")
			return 1
		}
		if os.Getenv("WSL_UTF8") != "1" {
			return 95
		}
		fmt.Print("docker-desktop\r\nUbuntu\r\n")
		return 0
	}
	if len(args) < 4 || strings.Join(args[:3], " ") != "-d Ubuntu --exec" || !inBin(ubuntuRuns) {
		fmt.Fprintf(os.Stderr, "wsl.exe was called with %q\n", args)
		return 96
	}
	sh, err := exec.LookPath(args[3])
	if err != nil {
		return 94
	}
	os.Setenv("PATH", filepath.Dir(sh)+string(os.PathListSeparator)+os.Getenv("PATH")) // Windows has a timeout of its own
	cmd := exec.Command(sh, args[4:]...)
	through := map[string]bool{}
	for _, n := range strings.Split(os.Getenv("WSLENV"), ":") {
		n, _, _ = strings.Cut(n, "/")
		through[n] = true
	}
	for _, e := range os.Environ() {
		name, _, _ := strings.Cut(e, "=")
		if runtime.GOOS != "windows" || !strings.HasPrefix(name, "DMC_") || through[name] {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Run()
	return cmd.ProcessState.ExitCode()
}

// standShellHere is the shell of this system with a fault: the real one does the work.
func standShellHere() int {
	bin := os.Getenv(binFolder)
	if inBin(stays) {
		stop := make(chan os.Signal, 8)
		signal.Notify(stop, os.Interrupt)
		os.WriteFile(filepath.Join(bin, begun), nil, 0o600)
		for inBin(stays) {
			select {
			case <-stop:
				os.WriteFile(filepath.Join(bin, heardStop), nil, 0o600)
			case <-time.After(20 * time.Millisecond):
			}
		}
		return 97
	}
	var path []string
	for _, p := range filepath.SplitList(os.Getenv("PATH")) {
		if p == bin {
			p = filepath.Join(bin, moreBin)
		}
		path = append(path, p)
	}
	os.Setenv("PATH", strings.Join(path, string(os.PathListSeparator)))
	if inBin(noLabel) {
		os.Unsetenv("DMC_LABEL")
	}
	if script := os.Args[len(os.Args)-1]; standLoad(bin, script) {
		return 7
	} else if inBin(deaf) {
		standDeaf(bin, script)
	}
	var out bytes.Buffer
	cmd := exec.Command(ownShell, os.Args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if inBin(wrongByte) {
		cmd.Stdout = &out
	}
	cmd.Run()
	if b := out.Bytes(); inBin(wrongByte) && len(b) > 9 {
		b[len(b)-9] ^= 1
	}
	os.Stdout.Write(out.Bytes())
	return cmd.ProcessState.ExitCode()
}

// bin puts these programs, which are this one, in front of the real ones.
func (d *desk) bin(names ...string) {
	d.Helper()
	dir := filepath.Join(d.dir, "bin")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		d.Fatal(err)
	}
	for _, name := range names {
		b, err := os.ReadFile(d.self())
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, name), b, 0o700)
		}
		if err != nil {
			d.Fatal(err)
		}
	}
}

func (d *desk) mark(name string)   { d.Helper(); d.write(filepath.Join("bin", name), "") }
func (d *desk) unmark(name string) { os.Remove(filepath.Join(d.dir, "bin", name)) }

func (d *desk) marked(name string) bool {
	_, err := os.Stat(filepath.Join(d.dir, "bin", name))
	return err == nil
}

// likeHere is the configuration with a linux-1 that has the system of this computer: the test command is for that of the machine.
func (d *desk) likeHere() (report func() wire.Report) {
	d.Helper()
	if runtime.GOOS != "windows" {
		return linux
	}
	own := strings.Replace(machines, "[node.linux-1]\nkind    = \"linux\"\nreserve = { cpu = 2, ram = 2 }", "[node.linux-1]\nkind    = \"windows\"\nreserve = { cpu = 2, ram = 2, commit = 2 }", 1)
	own = strings.Replace(own, "node   = \"linux-1\"\nlabels = [\"linux\", \"x64\", \"docker\"]", "node   = \"linux-1\"\nlabels = [\"windows\", \"x64\"]", 1)
	if strings.Count(own, `"windows"`) != 4 {
		d.Fatal("the configuration of the tests is another one now:\n" + own)
	}
	d.write("cluster.toml", own)
	return func() wire.Report {
		r := linux()
		r.Readings[0].Docker, r.Readings[0].Total.Commit, r.Readings[0].Used.Commit = "", 64<<30, 33<<30
		return r
	}
}

// outfit is the environment of a dmc test. It never gets the real wsl.exe. there is the folder of the other computer, or nothing.
func (d *desk) outfit(there string) []string {
	d.Helper()
	bin := filepath.Join(d.dir, "bin")
	if !d.marked("wsl.exe") {
		d.bin("wsl.exe")
	}
	env := []string{"DMC_TEST_THERE=" + there, binFolder + "=" + bin, "PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH")}
	if _, err := os.Stat(filepath.Join(d.dir, fastSSH)); err == nil {
		env = append(env, waysOf+"="+d.socket)
	}
	return env
}

// tests starts a dmc test that a test wants to end.
func (d *desk) tests(config, there string, args ...string) *process {
	d.Helper()
	p := &process{d: d, ended: make(chan struct{}), cmd: d.command(context.Background(), config, append([]string{"test", "--json"}, args...)...)}
	p.cmd.Env = append(p.cmd.Env, d.outfit(there)...)
	inGroup(p.cmd)
	return d.watch(p)
}

// asHere is somebody on a machine with the system of this computer, and the name of the machine. The WSL there gets no runner.
func (d *desk) asHere() (config, machine string) {
	d.Helper()
	const runner = "[runner.wsl]\nnode   = \"win-1/wsl\"\nlabels = [\"linux\", \"x64\", \"docker\"]\n"
	if !strings.Contains(machines, runner) {
		d.Fatal("the configuration of the tests is another one now:\n" + machines)
	}
	d.write("cluster.toml", strings.Replace(machines, runner, "", 1))
	if runtime.GOOS == "windows" {
		return "client.toml", "win-1"
	}
	d.client("linux.toml", "linux-1")
	return "linux.toml", "linux-1"
}

// fastSSH is the ssh for jobs of a test that has one, in the folder of its desk.
const fastSSH = "fast.exe"

// quick runs dmc test --json. there is the folder of the other computer, or nothing.
func (d *desk) quick(config, there string, args ...string) (by map[string]cli.Tested, code int, said string) {
	d.Helper()
	return d.quickWithin(80*time.Second, config, there, args...)
}

func (d *desk) quickWithin(most time.Duration, config, there string, args ...string) (by map[string]cli.Tested, code int, said string) {
	d.Helper()
	ctx, stop := context.WithTimeout(context.Background(), most)
	defer stop()
	cmd := d.command(ctx, config, append([]string{"test", "--json"}, args...)...)
	cmd.Env = append(cmd.Env, d.outfit(there)...)
	var out, errs text
	cmd.Stdout, cmd.Stderr = &out, &errs
	cmd.Run()
	var all struct{ Runners []cli.Tested }
	if err := json.Unmarshal([]byte(out.String()), &all); err != nil {
		d.Fatalf("dmc test: %v: %s\n%s", err, out.String(), errs.String())
	}
	by = map[string]cli.Tested{}
	for _, r := range all.Runners {
		by[r.Runner] = r
	}
	return by, cmd.ProcessState.ExitCode(), out.String() + errs.String()
}

// left tells what is in the queue and has a seat.
func (d *desk) left(what string) {
	d.Helper()
	if a := d.queue(); len(a.Running)+len(a.Waiting) != 0 {
		d.Errorf("%s: something is left: %+v %+v", what, a.Running, a.Waiting)
	}
}

func steps(r cli.Tested) string {
	var all []string
	for _, s := range r.Steps {
		all = append(all, s.Name+"="+s.Result)
	}
	return strings.Join(all, " ")
}

// A runner on this computer, and one in a WSL in which nothing runs.
func TestQuickHere(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	config, machine := d.asHere()
	d.write("cluster.toml", machines)
	d.controller()
	d.fleet()
	by, code, said := d.quick(config, "", machine)
	if r := by[machine]; r.Result != "ok" || steps(r) != "controller=ok seat=ok command=ok back=ok" {
		t.Errorf("code %d: %s", code, said)
	} else {
		d.ended(r.Job, view.ResultFinished)
	}
	d.left("here")

	if read.InWSL() {
		t.Skip("here a command for WSL needs no wsl.exe")
	}
	by, code, said = d.quick("client.toml", "", "win-1/wsl")
	r := by["wsl"]
	if code != 75 || r.Result != "not_tested" || steps(r) != "controller=ok seat=ok command=skipped back=ok" || !strings.Contains(r.Why, "no distribution runs") {
		t.Fatalf("code %d: %s", code, said)
	}
	if j := d.find(r.Job); j.Exit == nil || *j.Exit != 75 || j.Name != "test-quick" || j.Project != "dmc" {
		t.Errorf("%+v", j)
	}
	d.left("WSL")

	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("there is no sh to take for the one of Ubuntu")
	}
	d.mark(ubuntuRuns)
	by, code, said = d.quick("client.toml", "", "win-1/wsl")
	if r := by["wsl"]; code != 0 || r.Result != "ok" || steps(r) != "controller=ok seat=ok command=ok back=ok" {
		t.Errorf("code %d: %s", code, said)
	}
	d.left("Ubuntu")
}

// A machine with dmc-agent: the command goes the way of dmc run --there.
func TestQuickThere(t *testing.T) {
	t.Parallel()
	asDmc.Lock()
	defer asDmc.Unlock()
	d := newDesk(t)
	report := d.likeHere()
	free := int64(100 << 30)
	c := d.thereSaying(func() wire.Report {
		r := report()
		r.Readings[0].Drives = []view.Drive{{Name: "home", Size: 200 << 30, Free: &free}}
		return r
	})
	by, code, said := d.quick("client.toml", c.dir, "linux-1")
	if r := by["linux-1"]; code != 0 || r.Result != "ok" || steps(r) != "controller=ok seat=ok way=ok command=ok back=ok" {
		t.Fatalf("code %d: %s", code, said)
	}
	c.keeps("")
	d.left("there")

	// With an ssh for jobs it takes that one. When that is broken the machine is still a good one, and the result says why.
	b, err := os.ReadFile(d.self())
	if err == nil {
		err = os.WriteFile(filepath.Join(d.dir, fastSSH), b, 0o700)
	}
	if err != nil {
		t.Fatal(err)
	}
	d.write("fast.toml", fmt.Sprintf("machine = \"win-1\"\ncontroller = \"lab-1\"\nprogram = '%s'\nssh_for_jobs = '%s'\n", filepath.ToSlash(dmc), filepath.Join(d.dir, fastSSH)))
	for _, want := range []struct{ ways, more string }{
		{"usual, fast past dmc", ""}, // the first one is the step way
		{"usual, fast past dmc, usual", "The ssh for jobs in client.toml does not get to linux-1, and the usual one takes its place: this ssh is broken"},
	} {
		by, code, said = d.quick("fast.toml", c.dir, "linux-1")
		if r := by["linux-1"]; code != 0 || r.Result != "ok" || len(r.Steps) != 5 || r.Steps[3].More != want.more {
			t.Errorf("code %d: %s", code, said)
		}
		if got := c.ways(); got != want.ways {
			t.Errorf("it has tried %s, want %s", got, want.ways)
		}
		d.write(filepath.Join("there", broken), "")
	}
	c.keeps("")
	d.left("with an ssh for jobs")

	// One that hangs is ended there, by force when it does not listen, and the seat goes back.
	d.bin(ownShell)
	d.mark(stays)
	by, code, said = d.quick("client.toml", c.dir, "linux-1")
	r := by["linux-1"]
	if code != 1 || r.Why != "command: not over within 15 s" || steps(r) != "controller=ok seat=ok way=ok command=failed back=ok" || !d.marked(begun) {
		t.Errorf("code %d: %s", code, said)
	}
	c.keeps("")
	d.left("a command that hangs there")
}

// farWSL is a linux-1 with dmc-agent and a WSL in it, whose runner is far-wsl.
func (d *desk) farWSL() *place {
	d.Helper()
	report := d.likeHere()
	b, err := os.ReadFile(filepath.Join(d.dir, "cluster.toml"))
	if err != nil {
		d.Fatal(err)
	}
	d.write("cluster.toml", string(b)+`
[node."linux-1/wsl"]
kind    = "wsl-vm"
parent  = "linux-1"
reserve = { cpu = 2, ram = 2 }

[runner.far-wsl]
node   = "linux-1/wsl"
labels = ["linux", "x64", "docker"]
ssh    = "linux-1"
`)
	free := int64(100 << 30)
	return d.thereSaying(func() wire.Report {
		r := report()
		r.Readings[0].Drives = []view.Drive{{Name: "home", Size: 200 << 30, Free: &free}}
		inside := windows().Readings[1]
		inside.Machine, inside.Boot, inside.Docker = "linux-1/wsl", "c0ffee-2", "b1c0a6df"
		r.Readings = append(r.Readings, inside)
		return r
	})
}

// A WSL on another computer: dmc-agent over there starts wsl.exe.
func TestQuickThereInWSL(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("WSL is only on Windows")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("there is no sh to take for the one of Ubuntu")
	}
	t.Parallel()
	asDmc.Lock()
	defer asDmc.Unlock()
	d := newDesk(t)
	c := d.farWSL()
	by, code, said := d.quick("client.toml", c.dir, "linux-1/wsl")
	if r := by["far-wsl"]; code != 75 || r.Result != "not_tested" || steps(r) != "controller=ok seat=ok way=ok command=skipped back=ok" {
		t.Errorf("code %d: %s", code, said)
	}
	d.mark(ubuntuRuns)
	by, code, said = d.quick("client.toml", c.dir, "linux-1/wsl")
	if r := by["far-wsl"]; code != 0 || r.Result != "ok" || steps(r) != "controller=ok seat=ok way=ok command=ok back=ok" {
		t.Errorf("code %d: %s", code, said)
	}
	c.keeps("")
	d.left("a WSL there")
}

// What a shell can get wrong: it is the step command that has failed, and the seat is given back with code 1.
func TestQuickFaults(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	config, machine := d.asHere()
	d.bin(ownShell)
	d.controller()
	d.fleet()
	for fault, why := range map[string]string{wrongByte: "command: its data came back changed", noLabel: "command: DMC_LABEL is not there", stays: "command: not over within 15 s"} {
		d.mark(fault)
		by, code, said := d.quick(config, "", machine)
		d.unmark(fault)
		r := by[machine]
		if code != 1 || r.Why != why || steps(r) != "controller=ok seat=ok command=failed back=ok" {
			t.Errorf("%s: code %d: %s", fault, code, said)
		}
		if j := d.find(r.Job); j.Exit == nil || *j.Exit != 1 {
			t.Errorf("%s: the code of the job: %+v", fault, j)
		}
		d.left(fault)
	}
	if by, code, said := d.quick(config, "", machine); code != 0 || by[machine].Result != "ok" {
		t.Errorf("without a fault: code %d: %s", code, said)
	}
}

// A dmc test is killed while it waits, while the command runs and while the seat goes back. The next one clears up, and passes.
func TestQuickIsKilled(t *testing.T) {
	t.Parallel()
	passes := func(d *desk, config, there, machine, left string) {
		d.Helper()
		var said string
		d.until("a later test passes", func() string {
			by, code, now := d.quick(config, there, machine)
			said += now
			if code != 0 || by[machine].Result != "ok" {
				return now
			}
			return ""
		})
		if !strings.Contains(said, left) {
			d.Errorf("%q is not said:\n%s", left, said)
		}
		d.left("after the kill")
	}
	busy := func(d *desk, config, there, machine string) {
		d.Helper()
		if by, code, said := d.quick(config, there, machine); code != 75 || by[machine].Result != "busy" || by[machine].Job != "" {
			d.Errorf("right after the kill: code %d: %s", code, said)
		}
	}
	begins := func(d *desk) {
		d.Helper()
		d.until("the command begins", func() string {
			if !d.marked(begun) {
				return "not yet"
			}
			return ""
		})
	}

	t.Run("seat", func(t *testing.T) {
		t.Parallel()
		d := newDesk(t)
		config, machine := d.asHere()
		b, err := os.ReadFile(filepath.Join(d.dir, "cluster.toml"))
		if err != nil {
			t.Fatal(err)
		}
		d.write("cluster.toml", string(b)+"grace = \"2s\"\n") // after that the ticket is parked
		d.controller()
		d.fleet()
		works := d.job("works", "--runner "+machine+map[string]string{"win-1": " --cpus 16.5 --mem 8g", "linux-1": " --cpus 51 --mem 8g"}[machine])
		d.begins("works")
		p := d.tests(config, "", machine)
		waits := func(phase string) {
			d.until("the ticket is "+phase, func() string {
				if a := d.queue(); len(a.Waiting) != 1 || a.Waiting[0].Phase != phase {
					return fmt.Sprintf("%+v", a.Waiting)
				}
				return ""
			})
		}
		waits(view.PhaseQueued)
		p.kill()
		waits(view.PhaseParked)
		d.end("works", 0)
		works.ends(0, "started=yes state=released exit=0 code=0")
		passes(d, config, "", machine, "which a dmc test had left behind, is out of the queue")
	})
	t.Run("command", func(t *testing.T) {
		t.Parallel()
		d := newDesk(t)
		config, machine := d.asHere()
		d.bin(ownShell)
		d.mark(stays)
		d.controller()
		d.fleet()
		p := d.tests(config, "", machine)
		begins(d)
		p.kill()
		d.unmark(stays)
		busy(d, config, "", machine)
		passes(d, config, "", machine, "which a dmc test had left behind, gives its seat back")
	})
	t.Run("command there", func(t *testing.T) {
		t.Parallel()
		asDmc.Lock()
		defer asDmc.Unlock()
		d := newDesk(t)
		report := d.likeHere()
		free := int64(100 << 30)
		c := d.thereSaying(func() wire.Report {
			r := report()
			r.Readings[0].Drives = []view.Drive{{Name: "home", Size: 200 << 30, Free: &free}}
			return r
		})
		d.bin(ownShell)
		d.mark(stays)
		p := d.tests("client.toml", c.dir, "linux-1")
		begins(d)
		p.kill()
		busy(d, "client.toml", c.dir, "linux-1")
		d.unmark(stays)
		c.keeps("ended")
		passes(d, "client.toml", c.dir, "linux-1", "which a dmc test had left behind, gives its seat back")
	})
	t.Run("back", func(t *testing.T) {
		t.Parallel()
		d := newDesk(t)
		config, machine := d.asHere()
		d.bin(ownShell)
		d.mark(stays)
		d.controller()
		f := d.fleet()
		p := d.tests(config, "", machine)
		begins(d)
		id := d.queue().Running[0].ID
		normal := map[string]func() wire.Report{"win-1": windows, "linux-1": linux}[machine]
		f.say(machine, func() wire.Report { // something of it is still seen
			r := normal()
			use := view.Amount{CPU: 100, Mem: 1 << 20}
			r.Works = []wire.Work{{ID: id, Use: use, Parts: []view.Part{{Kind: "container", Name: "dmc-left", Use: use}}}}
			return r
		})
		d.until("it is seen", func() string {
			if j := d.find(id); len(j.Parts) == 0 {
				return fmt.Sprintf("%+v", j)
			}
			return ""
		})
		d.unmark(stays)
		d.phase(id, view.PhaseClosing)
		p.kill()
		if j := d.find(id); j.Phase != view.PhaseClosing {
			t.Errorf("%+v", j)
		}
		if by, code, said := d.quick(config, "", machine); code != 0 {
			t.Errorf("beside a seat that goes back: code %d, %+v: %s", code, by, said)
		}
		f.say(machine, normal)
		d.ended(id, view.ResultFailed)
		d.left("back")
	})
}

// A real Ctrl-C ends the test command, here and over there, and gives the seat back. The command here does not hear it itself.
func TestQuickCtrlC(t *testing.T) {
	t.Parallel()
	for _, there := range []bool{false, true} {
		d := newDesk(t)
		config, machine, folder := "client.toml", "linux-1", ""
		if there {
			asDmc.Lock()
			defer asDmc.Unlock()
			report := d.likeHere()
			free := int64(100 << 30)
			folder = d.thereSaying(func() wire.Report {
				r := report()
				r.Readings[0].Drives = []view.Drive{{Name: "home", Size: 200 << 30, Free: &free}}
				return r
			}).dir
		} else {
			config, machine = d.asHere()
			d.controller()
			d.fleet()
		}
		d.bin(ownShell)
		d.mark(stays)
		p := d.tests(config, folder, machine)
		d.until("the command begins", func() string {
			if !d.marked(begun) {
				return "not yet: " + p.text()
			}
			return ""
		})
		if err := interrupt(p.cmd); err != nil {
			t.Skip("there is no console: ", err)
		}
		code := p.code()
		var all struct{ Runners []cli.Tested }
		if err := json.Unmarshal([]byte(p.out.String()), &all); err != nil || code != 130 || len(all.Runners) != 1 {
			t.Fatalf("code %d, %v: %s\n%s", code, err, p.out.String(), p.text())
		}
		r := all.Runners[0]
		want := "controller=ok seat=ok command=skipped back=skipped"
		if there {
			want = "controller=ok seat=ok way=ok command=skipped back=skipped"
		}
		if r.Result != "not_tested" || r.Why != "stopped" || steps(r) != want {
			t.Errorf("%+v", r)
		}
		if !there && d.marked(heardStop) {
			t.Error("the command has heard the Ctrl-C too")
		}
		d.ended(r.Job, view.ResultFailed)
		if j := d.find(r.Job); j.Exit == nil || *j.Exit != 75 {
			t.Errorf("%+v", j)
		}
		d.left("Ctrl-C")
	}
}

// A machine without it: a line for its shell, with the values in it.
func TestQuickOverSSH(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	report := d.likeHere()
	d.sshThere()
	d.controller()
	d.fleetWith(report)
	there := filepath.Join(d.dir, "there")
	if err := os.Mkdir(there, 0o700); err != nil {
		t.Fatal(err)
	}
	mark := func(name string) { d.Helper(); d.write(filepath.Join("there", name), "") }
	job := func(r cli.Tested, exit int64) {
		d.Helper()
		if j := d.find(r.Job); j.Exit == nil || *j.Exit != exit {
			t.Errorf("the code of the job: %+v", j)
		}
	}

	by, code, said := d.quick("client.toml", there, "linux-1")
	if r := by["linux-1"]; code != 0 || r.Result != "ok" || steps(r) != "controller=ok seat=ok way=ok command=ok back=ok" {
		t.Fatalf("code %d: %s", code, said)
	}

	mark(wrongCode)
	by, code, said = d.quick("client.toml", there, "linux-1")
	r := by["linux-1"]
	if code != 1 || r.Why != "command: exit code 0, not 7" || steps(r) != "controller=ok seat=ok way=ok command=failed back=ok" {
		t.Errorf("code %d: %s", code, said)
	}
	job(r, 1)
	os.Remove(filepath.Join(there, wrongCode))

	mark(shut)
	by, code, said = d.quick("client.toml", there, "linux-1")
	r = by["linux-1"]
	if code != 1 || !strings.Contains(r.Why, "way: anna@linux-1: Permission denied") || steps(r) != "controller=ok seat=ok way=failed back=ok" {
		t.Errorf("code %d: %s", code, said)
	}
	job(r, 1)
	os.Remove(filepath.Join(there, shut))

	mark(hangs)
	by, code, said = d.quick("client.toml", there, "linux-1")
	r = by["linux-1"]
	if code != 1 || r.Why != "way: not over within 15 s" || steps(r) != "controller=ok seat=ok way=failed back=ok" {
		t.Errorf("code %d: %s", code, said)
	}
	job(r, 1)
	d.left("a sign-in that hangs")

	// It is killed in that step. As long as the controller counts it as there the machine is busy; then the next one gives the seat back.
	p := &process{d: d, ended: make(chan struct{}), cmd: d.command(context.Background(), "client.toml", "test", "linux-1")}
	p.cmd.Env = append(p.cmd.Env, d.outfit(there)...)
	d.watch(p)
	d.until("it has a seat", func() string {
		if !strings.Contains(p.text(), "dmc release j") {
			return "it has said: " + p.text()
		}
		return ""
	})
	p.kill()
	os.Remove(filepath.Join(there, hangs))
	by, code, said = d.quick("client.toml", there, "linux-1")
	if r = by["linux-1"]; code != 75 || r.Result != "busy" || r.Job != "" {
		t.Errorf("code %d: %s", code, said)
	}
	d.until("the one before counts as gone", func() string {
		if by, code, said = d.quick("client.toml", there, "linux-1"); code != 0 {
			return said
		}
		return ""
	})
	if !strings.Contains(said, "which a dmc test had left behind, gives its seat back") {
		t.Error(said)
	}
	d.left("it was killed")
}

// Somebody else has all of the machine: the ticket goes at once when the time is over.
func TestQuickBusy(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.controller()
	d.fleet()
	works := d.job("works", "--runner linux-1 --cpus 51 --mem 8g") // the 11 that others use, and the 2 in reserve, are the rest
	d.begins("works")
	by, code, said := d.quick("client.toml", d.dir, "linux-1")
	if r := by["linux-1"]; code != 75 || r.Result != "busy" || !strings.Contains(r.Why, works.id()+" of shop") {
		t.Errorf("code %d: %s", code, said)
	}
	if a := d.queue(); len(a.Waiting) != 0 || len(a.Running) != 1 {
		t.Errorf("%+v %+v", a.Running, a.Waiting)
	}

	// Somebody takes the ticket away while it waits: that is not the time.
	p := d.tests("client.toml", d.dir, "linux-1")
	id := ""
	d.until("it waits", func() string {
		if a := d.queue(); len(a.Waiting) == 1 {
			id = a.Waiting[0].ID
			return ""
		}
		return "not yet: " + p.text()
	})
	d.do("cancel "+id, 0)
	if code := p.code(); code != 75 || !strings.Contains(p.out.String(), `"result":"not_tested","why":"seat: `+id) || strings.Contains(p.out.String(), "no seat within") {
		t.Errorf("code %d: %s%s", code, p.out.String(), p.text())
	}
	d.end("works", 0)
	works.ends(0, "started=yes state=released exit=0 code=0")
}
