package e2e

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// stands are what this test program can be beside a test, by its first argument. TestMain starts them.
var stands = map[string]func(args []string) int{
	"stand-work":  standWork,
	"stand-relay": standRelay,
	"stand-ssh":   standSSH,
	"stand-hello": standHello,
	"stand-door":  standDoor,
	"stand-agent": standAgent,
	"stand-page":  standPage,

	"stand-linger":   standLinger,
	"stand-terminal": standTerminal,
	"stand-steps":    standSteps,
	"-T":             standThere, // the first word that dmc says to ssh
}

// self is this test program.
func (d *desk) self() string {
	d.Helper()
	path, err := os.Executable()
	if err != nil {
		d.Fatal(err)
	}
	return path
}

// ---- the work of a job ----

// standWork is the work of a dmc run. It writes the DMC_* that it got into <folder>/<label>.began, with its stdin and its further
// arguments beside them, waits for <label>.go and ends with
// the exit code that stands there. It also ends when the folder is gone: then the test is over.
func standWork(args []string) int {
	path := filepath.Join(args[0], args[1])
	stdin, _ := io.ReadAll(os.Stdin)
	env := map[string]string{"stdin": string(stdin), "args": fmt.Sprintf("%q", args[2:])}
	for _, e := range os.Environ() {
		if name, value, _ := strings.Cut(e, "="); strings.HasPrefix(name, "DMC_") {
			env[name] = value
		}
	}
	b, _ := json.Marshal(env)
	if err := os.WriteFile(path+".new", b, 0o600); err != nil {
		return 98
	}
	if err := os.Rename(path+".new", path+".began"); err != nil {
		return 98
	}
	for {
		if b, err := os.ReadFile(path + ".go"); err == nil {
			if code, err := strconv.Atoi(string(b)); err == nil { // it can be there and still be empty
				fmt.Print("the work is done") // without an end of the line: dmc has to begin a new one
				return code
			}
		}
		if _, err := os.Stat(args[0]); errors.Is(err, fs.ErrNotExist) {
			return 97
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// work is the command behind -- for a work with this label and these further arguments.
func (d *desk) work(label string, more ...string) []string {
	d.Helper()
	return append([]string{"--", d.self(), "stand-work", d.dir, label}, more...)
}

// job starts dmc run for a work of its own. flags are those beside --project, --name and --desc, with a space between them.
func (d *desk) job(label, flags string) *process {
	d.Helper()
	return d.jobAs("client.toml", label, flags)
}

func (d *desk) jobAs(config, label, flags string) *process {
	d.Helper()
	args := append([]string{"run", "--project", "shop", "--name", label, "--desc", "A work of the tests"}, strings.Fields(flags)...)
	return d.startAs(config, append(args, d.work(label)...)...)
}

// began tells whether the work has begun, and with what environment.
func (d *desk) began(label string) (env map[string]string, yes bool) {
	d.Helper()
	b, err := os.ReadFile(filepath.Join(d.dir, label+".began"))
	if err != nil {
		return nil, false // Windows also refuses to open it while it gets its name
	}
	if err := json.Unmarshal(b, &env); err != nil {
		d.Fatal(err)
	}
	return env, true
}

// begins waits until the work has begun, and returns its environment.
func (d *desk) begins(label string) (env map[string]string) {
	d.Helper()
	d.until("the work "+label+" begins", func() string {
		var yes bool
		if env, yes = d.began(label); !yes {
			return "it has not begun"
		}
		return ""
	})
	return env
}

// end lets the work end with this code.
func (d *desk) end(label string, code int) {
	d.Helper()
	d.write(label+".go", strconv.Itoa(code))
}

// id waits for the line JOB= and returns what it names.
func (p *process) id() (id string) {
	p.d.Helper()
	p.d.until("dmc names its job", func() string {
		m := jobID.FindStringSubmatch(strings.ReplaceAll(p.out.String(), "\r\n", "\n"))
		if m == nil {
			return "it has printed: " + p.out.String() + p.text()
		}
		id = m[1]
		return ""
	})
	return id
}

// ends waits for the end of a dmc run, and looks for its exit code and for these fields in the last line.
func (p *process) ends(code int, fields string) {
	p.d.Helper()
	got := p.code()
	lines := strings.Split(strings.TrimSpace(p.out.String()), "\n")
	last := lines[len(lines)-1]
	if got != code || !strings.HasPrefix(last, "DMC_RESULT id=") || !strings.Contains(last+" ", " "+fields+" ") {
		p.d.Errorf("%s:\nit ends with code %d, %q\nwant         %d, %q\n%s", strings.Join(p.cmd.Args[1:], " "), got, last, code, fields, p.text())
	}
}

// ---- the way to the controller ----

// shut is a file in the folder of a test: while it is there no relay lets anybody through.
const shut = "way-is-shut"

// standRelay starts a gateway and writes its process ID into a file of its own in the folder, so that a test can end the gateway of one
// command. It ends with it, as ssh does. While the way is shut it only waits, as ssh does when nothing answers.
func standRelay(args []string) int {
	for _, err := os.Stat(filepath.Join(args[0], shut)); err == nil; _, err = os.Stat(filepath.Join(args[0], shut)) {
		time.Sleep(20 * time.Millisecond)
	}
	cmd := exec.Command(args[1], args[2:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return 98
	}
	name := filepath.Join(args[0], fmt.Sprintf("gateway-%d", cmd.Process.Pid))
	if err := os.WriteFile(name, nil, 0o600); err != nil {
		cmd.Process.Kill()
	}
	cmd.Wait()
	os.Remove(name)
	return cmd.ProcessState.ExitCode()
}

// relayed writes a configuration whose gateways cut can end.
func (d *desk) relayed(name, machine string) {
	d.Helper()
	d.connect(name, machine, d.self(), "stand-relay", d.dir, dmc, "gateway", "--socket", d.socket)
}

// cut ends every gateway behind a relay without a warning, and says how many there were.
func (d *desk) cut() (count int) {
	d.Helper()
	found, _ := filepath.Glob(filepath.Join(d.dir, "gateway-*"))
	for _, f := range found {
		pid, err := strconv.Atoi(strings.TrimPrefix(filepath.Base(f), "gateway-"))
		if err != nil {
			d.Fatal(err)
		}
		if p, err := os.FindProcess(pid); err == nil && p.Kill() == nil {
			count++
		}
	}
	return count
}

// standSSH fails as ssh does: with its own code when there is no way, with that of the shell over there when dmc is not found.
func standSSH(args []string) int {
	code, _ := strconv.Atoi(args[0])
	fmt.Fprintln(os.Stderr, map[int]string{255: "ssh: connect to host lab-1 port 22: Connection refused", 127: "sh: 1: dmc: not found"}[code])
	return code
}

// standHello says what it is told first, and that there is no way.
func standHello([]string) int {
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	fmt.Fprint(os.Stderr, line)
	return 255
}

// ---- the machines ----

func windows() wire.Report {
	return wire.Report{Works: []wire.Work{}, Strays: []view.Stray{{Machine: "win-1/wsl", Name: "shop-stack", Containers: 14, Use: view.Amount{CPU: 1500, Mem: 6 << 30}}},
		Readings: []wire.Reading{
			{Machine: "win-1", Boot: "55-3e7a91", Total: view.Level{CPU: 24000, Mem: 96 << 30, Commit: 112 << 30}, Used: view.Level{CPU: 5200, Mem: 51 << 30, Commit: 82 << 30}, Disk: 0},
			{Machine: "win-1/wsl", Boot: "c0ffee", Docker: "b1c0a6de", Total: view.Level{CPU: 24000, Mem: 48 << 30}, Used: view.Level{CPU: 2100, Mem: 11 << 30}, Disk: 400 << 30},
		}}
}

func linux() wire.Report {
	return wire.Report{Works: []wire.Work{}, Strays: []view.Stray{}, Readings: []wire.Reading{
		{Machine: "linux-1", Boot: "6d0f9a52", Docker: "9f2e", Total: view.Level{CPU: 64000, Mem: 64 << 30}, Used: view.Level{CPU: 11000, Mem: 33 << 30}, Disk: 210 << 30}}}
}
