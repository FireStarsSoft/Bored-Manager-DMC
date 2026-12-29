package e2e

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/agentcli"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/door"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/far"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
)

// standAgent is dmc-agent as it is, with less time for everything, and in a place where many agents may run.
func standAgent(args []string) int {
	if path := os.Getenv(wordsFile); path != "" {
		if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			fmt.Fprintf(f, "%q\n", args)
			f.Close()
		}
	}
	return agentcli.Main(quick(), args, os.Stdin, os.Stdout, os.Stderr)
}

// quick is the setup of that agent.
func quick() agentcli.Setup {
	host.Version = cmp.Or(os.Getenv("DMC_TEST_VERSION"), host.Version)
	s := agentcli.Usual()
	s.Place = func() (func(), error) { return func() {}, nil }
	s.Times = host.Times{Look: 200 * time.Millisecond, Write: 500 * time.Millisecond, Rest: 2 * time.Second, SSH: 500 * time.Millisecond, Alone: time.Minute,
		Door: far.Times{Dial: 3 * time.Second, Ping: 500 * time.Millisecond, Silent: 3 * time.Second, Stuck: 3 * time.Second, End: time.Minute}}
	if version, _ := marks(); version == "" {
		s.Self = append(s.Self, "stand-agent")
	}
	// These say what they would do. The real ones are those of this computer.
	say := func(text string) { fmt.Fprintln(os.Stderr, text) }
	s.StartSSH = func(context.Context) error { say(startsSSH); return nil }
	s.Awake = func() (func(), error) { say(staysAwake); return func() { say(maySleep) }, nil }
	if dir := os.Getenv("DMC_TEST_SYSTEM"); dir != "" { // it is installed there
		s.Installing = standInstalling(dir)
	}
	return s
}

// computer is one with a dmc-agent, as far as a folder can be one.
type computer struct {
	*desk
	dir     string
	program []string
	more    []string // of its environment
}

// computer makes one whose agent is quick.
func (d *desk) computer(name string) *computer {
	d.Helper()
	return d.computerWith(name, d.self(), "stand-agent")
}

func (d *desk) computerWith(name string, program ...string) *computer {
	d.Helper()
	c := &computer{desk: d, dir: filepath.Join(d.dir, name), program: program}
	for _, sub := range []string{"home", "run"} {
		if err := os.MkdirAll(filepath.Join(c.dir, sub), 0o700); err != nil {
			d.Fatal(err)
		}
	}
	return c
}

// patient is oneMachine with a controller that waits longer for a first report: CPU needs two rounds, five seconds apart. With the usual
// time of these tests it would cut every new agent once, and leave the place of a machine to somebody else for a moment.
func (d *desk) patient() {
	d.Helper()
	d.oneMachine("")
	b, err := os.ReadFile(filepath.Join(d.dir, "cluster.toml"))
	if err != nil {
		d.Fatal(err)
	}
	d.write("cluster.toml", strings.Replace(string(b), `holder_lost = "5s"`, `holder_lost = "30s"`, 1))
}

// file is one of dmc-agent there.
func (c *computer) file(name string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(c.dir, "dmc-agent", name)
	}
	return filepath.Join(c.dir, map[string]string{"agent.toml": "config", "pause.json": "config", "update.json": "config", "key": filepath.Join("home", ".local", "share"), "status.json": "run"}[name], "dmc-agent", name)
}

func (c *computer) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, c.program[0], append(c.program[1:len(c.program):len(c.program)], args...)...)
	cmd.Env = append(os.Environ(), "LocalAppData="+c.dir, "USERPROFILE="+filepath.Join(c.dir, "home")) // never the home of who runs this test
	if runtime.GOOS != "windows" {
		cmd.Env = append(cmd.Env, "HOME="+filepath.Join(c.dir, "home"), "XDG_CONFIG_HOME="+filepath.Join(c.dir, "config"), "XDG_RUNTIME_DIR="+filepath.Join(c.dir, "run"))
	}
	cmd.Env = append(cmd.Env, c.more...)
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

// begin starts a command that goes on.
func (c *computer) begin(args ...string) *process {
	c.Helper()
	return c.watch(&process{d: c.desk, ended: make(chan struct{}), cmd: c.command(context.Background(), args...)})
}

// typist is somebody who types a line as soon as a question is there. What comes before its question is no answer.
type typist struct {
	out   bytes.Buffer
	in    io.WriteCloser
	lines []string
	seen  int
}

func (t *typist) Write(b []byte) (int, error) {
	t.out.Write(b)
	for {
		_, rest, asked := strings.Cut(t.out.String()[t.seen:], "[y/N] ")
		if !asked {
			return len(b), nil
		}
		t.seen = t.out.Len() - len(rest)
		t.next()
	}
}

func (t *typist) next() {
	if len(t.lines) > 0 {
		io.WriteString(t.in, t.lines[0])
		t.lines = t.lines[1:]
	}
	if len(t.lines) == 0 {
		t.in.Close()
	}
}

// types runs a command to its end, and types these lines: the first one of connect at once, and each other one when it is asked for.
func (c *computer) types(stdin string, args ...string) (stdout, stderr string, code int) {
	c.Helper()
	ctx, stop := context.WithTimeout(context.Background(), 80*time.Second) // connect waits for a minute
	defer stop()
	cmd := c.command(ctx, args...)
	in, err := cmd.StdinPipe()
	if err != nil {
		c.Fatal(err)
	}
	var errs bytes.Buffer
	person := &typist{in: in, lines: slices.DeleteFunc(strings.SplitAfter(stdin, "\n"), func(line string) bool { return line == "" })}
	if cmd.Stdout, cmd.Stderr = person, &errs; len(person.lines) == 0 || args[0] == "connect" {
		person.next()
	}
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		c.Fatal(err)
	}
	return person.out.String(), errs.String(), cmd.ProcessState.ExitCode()
}

// status is dmc-agent status --json. It is empty when no agent runs.
func (c *computer) status() (s host.Status) {
	c.Helper()
	out, errs, code := c.types("", "status", "--json")
	if code == 69 {
		return s
	}
	r := json.NewDecoder(strings.NewReader(out))
	r.DisallowUnknownFields()
	if err := r.Decode(&s); err != nil || code != 0 || errs != "" || s.Format != 1 || s.Jobs == nil {
		c.Fatalf("status --json: code %d, %v, %s%s", code, err, out, errs)
	}
	return s
}

// is waits until the agent says that this is its state, and returns all that it says then.
func (c *computer) is(state string) (s host.Status) {
	c.Helper()
	c.until("the agent is "+state, func() string {
		if s = c.status(); s.State != state {
			return fmt.Sprintf("%+v", s)
		}
		return ""
	})
	return s
}

// joined writes the key and agent.toml, as after a connect.
func (c *computer) joined(machine, address string, door pin.Fingerprint) {
	c.Helper()
	a := conf.OwnAgent{Machine: machine, Address: address, Door: []pin.Fingerprint{door}}
	if err := a.Save(c.file("agent.toml")); err != nil {
		c.Fatal(err)
	}
}

// key makes the key file, or reads the one that is there.
func (c *computer) key() pin.Key {
	c.Helper()
	k, err := pin.OpenKey(c.file("key"))
	if err != nil {
		c.Fatal(err)
	}
	return k
}

// knows makes a way with a door that knows linux-1 by this key.
func (d *desk) knows(k pin.Key) *way {
	d.Helper()
	w := d.way()
	d.write("door/pins.json", fmt.Sprintf(`{"format":1,"pins":[{"machine":"linux-1","role":"agent","key":%q,"since":"2026-12-28T10:00:00Z"}]}`, k.Fingerprint()))
	return w
}

// invite is a new code, as the owner gets it.
func (d *desk) invite(machine string) string {
	d.Helper()
	_, a := d.owner(door.Ask{Want: door.AskCode, Machine: machine})
	if !a.OK {
		d.Fatal(a.Why)
	}
	return a.Code
}

// at is one of the machines that joined, as the door sees it.
func (d *desk) at() door.Machine {
	d.Helper()
	_, a := d.owner(door.Ask{Want: door.AskWho})
	if len(a.Machines) != 1 {
		d.Fatalf("the door knows %+v", a)
	}
	return a.Machines[0]
}

// again waits until this computer is measured by a report that comes from now on.
func (d *desk) again() {
	d.Helper()
	now := time.Now()
	d.until("this computer is measured again", func() string {
		if m := d.queue().Machines[0]; !m.Read.After(now) || m.Total.CPU == 0 {
			return fmt.Sprintf("%+v", m)
		}
		return ""
	})
}

func (d *desk) realDoor(w *way) *process {
	d.Helper()
	return d.listens(d.start("door", "--config", filepath.Join(d.dir, "door.toml"), "--dir", filepath.Join(d.dir, "door"), "--socket", d.socket), w)
}

// guardAgain is how long a guard on Windows waits.
const guardAgain = 5 * time.Second

var works = regexp.MustCompile(`works as process (\d+)`)

// worker waits until so many processes have begun to work under one run, and returns the newest.
func (p *process) worker(many int) *os.Process {
	p.d.Helper()
	var all [][]string
	p.d.until("the agent works", func() string {
		if all = works.FindAllStringSubmatch(p.text(), -1); len(all) < many {
			return "it has said: " + p.text()
		}
		return ""
	})
	pid, _ := strconv.Atoi(all[len(all)-1][1])
	w, err := os.FindProcess(pid)
	if err != nil {
		p.d.Fatal(err)
	}
	return w
}

// An agent from its first start: it waits, joins with a code, is measured, and lives through what people write into its file.
func TestAnAgentOfItsOwn(t *testing.T) {
	t.Run("quick", func(t *testing.T) {
		t.Parallel()
		testOwnAgent(t, func(d *desk) *computer { return d.computer("new") })
	})
	// Not parallel: these look for each other on this computer.
	t.Run("the program", func(t *testing.T) {
		if agent == "" {
			t.Skip("DMC_TEST_AGENT names no program")
		}
		if showsIcon(t) {
			t.Skip("the program of DMC_TEST_AGENT would show its icon on this screen")
		}
		testOwnAgent(t, func(d *desk) *computer { return d.computerWith("new", agent) })
	})
}

// showsIcon tells whether run of agent has an icon on Windows. One that was built with the name of a test has none, and has that name in it.
func showsIcon(t *testing.T) bool {
	t.Helper()
	if runtime.GOOS != "windows" {
		return false
	}
	b, err := os.ReadFile(agent)
	if err != nil {
		t.Fatal(err)
	}
	return !bytes.Contains(b, []byte(testName))
}

// The program that is built here has another name for its agent, and refuses to show an icon. If it did not, there would still be none: its
// pipe is at its end from the start, and there is no status.
func TestNoIconOfATest(t *testing.T) {
	if runtime.GOOS != "windows" || agent == "" || os.Getenv("DMC_TEST_PROGRAM") != "" {
		t.Skip("only for a program that is built here, on Windows")
	}
	if showsIcon(t) {
		t.Error("the tests take it for a program with an icon, and leave it out")
	}
	c := newDesk(t).computerWith("new", agent)
	if out, errs, code := c.types("", "tray", "--pipe"); code != 2 || !strings.Contains(errs, "shows no icon") {
		t.Errorf("code %d, %s%s", code, out, errs)
	}
}

func testOwnAgent(t *testing.T, on func(*desk) *computer) {
	d := newDesk(t)
	d.patient()
	w := d.way()
	c := on(d)
	real := c.program[0] == agent

	// Before it has joined it sends nothing, and says so.
	if out, errs, code := c.types("", "status"); code != 69 || !strings.Contains(errs, "not connected to a controller, and the agent does not run") {
		t.Errorf("status before all: code %d, %s%s", code, out, errs)
	}
	p := c.begin("run")
	if s := c.is(host.New); s.Machine != "" || s.Version == "" {
		t.Errorf("%+v", s)
	}
	if out, _, code := c.types("", "status"); code != 0 || !strings.Contains(out, "This computer is not connected to a controller, and sends nothing.") {
		t.Errorf("status of a new one: code %d, %s", code, out)
	}
	if !real {
		d.until("it measures by itself", func() string {
			if s := c.status(); s.Total == nil || s.Total.CPU == 0 || s.Used.Mem == 0 || *s.Disk == 0 || (s.Docker == nil) != (runtime.GOOS == "windows") {
				return fmt.Sprintf("%+v", s)
			}
			return ""
		})
	}

	// connect checks, and nothing happens without a yes. There is no controller first.
	d.realDoor(w)
	code := d.invite("linux-1")
	out, errs, exit := c.types(code+"\n", "connect")
	if exit != 69 || !strings.Contains(out, "it does not run, only its door does") || !strings.Contains(errs, "Nothing was changed") {
		t.Errorf("without a controller: code %d, %s%s", exit, out, errs)
	}
	if real && strings.Contains(out, "no agent runs inside WSL") {
		t.Skip(out) // the refusal is what counts there
	}
	d.controller()
	line := fmt.Sprintf("  ./dmc-agent install --join %s --jobs AAAA\r\n", code)
	for _, answer := range []string{"\n", "maybe\n"} {
		out, errs, exit = c.types(line+answer, "connect")
		if exit != 1 || !strings.Contains(out, "Connect this computer as linux-1? [y/N]") || !strings.Contains(out, "for linux-1, 14 min left") {
			t.Fatalf("answer %q: code %d, %s%s", answer, exit, out, errs)
		}
	}
	for _, s := range []string{"ok    Address        127.0.0.1\n", " answers in ", "ok    Identity       the controller of this code, door " + release, "ok    Controller     runs\n", " threads, ", "--    Jobs           none, only measured"} {
		if !strings.Contains(out, s) {
			t.Errorf("connect does not say %q:\n%s", s, out)
		}
	}
	if strings.Contains(out+errs, code) || strings.Contains(out+errs, code[len(code)-22:]) {
		t.Errorf("the code is shown: %s%s", out, errs)
	}
	if _, err := os.Stat(c.file("agent.toml")); err == nil || c.status().State != host.New {
		t.Error("the agent has changed without a yes")
	}
	before := time.Now()
	out, errs, exit = c.types(line+"y\n", "connect")
	if exit != 0 || !strings.Contains(out, "Connected as linux-1. The controller took the first report at ") {
		t.Fatalf("connect: code %d, %s%s\n%s", exit, out, errs, p.text())
	}
	s := c.is(host.Up)
	if s.Machine != "linux-1" || s.Address != w.address || s.Since.Before(before) || s.Why != "" || s.Total == nil || s.Total.CPU == 0 {
		t.Errorf("%+v", s)
	}
	if len(s.Here) != 1 || s.Here[0].Machine != "linux-1" || s.Here[0].Closed != "resting" {
		t.Errorf("what the controller says of it: %+v", s.Here)
	}
	d.measured()
	d.until("it can be called", func() string {
		if m := d.at(); !m.Stands || m.Reports != 1 || m.User == "" {
			return fmt.Sprintf("%+v", m)
		}
		return ""
	})
	if out, _, code := c.types("", "status"); code != 0 || !strings.HasPrefix(out, "linux-1 is connected to "+w.address) || !strings.Contains(out, ". No job runs here. It is only measured.") {
		t.Errorf("status: code %d, %s", code, out)
	}
	if out, errs, code := c.types(line, "connect"); code != 0 || !regexp.MustCompile(`This computer has joined with this code already, as linux-1\. See .*[/\\].* status\.`).MatchString(out) {
		t.Errorf("the same code again: code %d, %s%s", code, out, errs)
	}

	// A file of a newer version, and one with a slip: the agent goes on over the connection that is there.
	file, err := os.ReadFile(c.file("agent.toml"))
	if err != nil {
		t.Fatal(err)
	}
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(c.file("agent.toml"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	newer := string(file) + "job_later = \"30m\"\n\n[[later]]\nname = \"d\"\n"
	write(newer)
	d.until("the agent names the keys", func() string {
		if s := c.status(); !slices.Equal(s.Skipped, []string{"job_later", "later"}) {
			return fmt.Sprintf("%+v", s)
		}
		return ""
	})
	if out, _, _ := c.types("", "status"); !strings.Contains(out, "Not used in "+c.file("agent.toml")+": job_later; later") {
		t.Errorf("status: %s", out)
	}
	if out, errs, code := c.types(line+"y\n", "connect"); code != 2 || !strings.Contains(errs, "unknown key") || strings.Contains(out, "code") {
		t.Errorf("connect with a file of a newer version: code %d, %s%s", code, out, errs)
	}
	write("machine = ")
	d.until("the agent says that the file is wrong", func() string {
		if s := c.status(); !strings.Contains(s.Wrong, "agent.toml") {
			return fmt.Sprintf("%+v", s)
		}
		return ""
	})
	write(newer)
	d.again()
	if now := c.is(host.Up); !now.Since.Equal(s.Since) || now.Wrong != "" {
		t.Errorf("the connection was made again at %s, or %q", now.Since, now.Wrong)
	}

	if runtime.GOOS != "windows" {
		p.terminate()
		if code := p.code(); code != 0 {
			t.Errorf("it ends with code %d", code)
		}
		if _, err := os.Stat(c.file("status.json")); err == nil {
			t.Error("the status is still there")
		}
		if _, errs, code := c.types("", "status"); code != 69 || !strings.Contains(errs, "the agent does not run. This computer is linux-1") {
			t.Errorf("status of one that was stopped: code %d, %s", code, errs)
		}
		return
	}

	// Windows: the agent has a guard.
	if real { // and there is one of them, for all users of this computer
		other := d.computerWith("other", agent)
		idle := other.begin("run")
		other.is(host.New) // it has not joined, and keeps nobody out
		again := d.computerWith("again", agent)
		again.joined("linux-1", w.address, w.door)
		second := again.begin("run")
		if code := second.code(); code != 0 || !strings.Contains(second.text(), "another agent runs on this computer already") || strings.Contains(second.text(), "starts again") {
			t.Errorf("a second agent: code %d, %s", code, second.text())
		}
		_, errs, code := other.types(d.invite("linux-1")+"\ny\n", "connect")
		if code != 69 || !strings.Contains(errs, "Nothing was changed") {
			t.Errorf("connect beside another agent: code %d, %s", code, errs)
		}
		idle.kill()
	}
	first := p.worker(1)
	killed := time.Now()
	if err := first.Kill(); err != nil {
		t.Fatal(err)
	}
	next := p.worker(2)
	if after := time.Since(killed); after < guardAgain || after > guardAgain+5*time.Second {
		t.Errorf("the guard has started it again after %s", after)
	}
	d.again()
	p.kill()
	d.until("the agent ends with its guard", func() string {
		next.Release()
		w, err := os.FindProcess(next.Pid)
		if err != nil {
			return ""
		}
		w.Release()
		return "it is still there"
	})
}

// Two computers have a copy of one key. The controller and the door take the newer one. The older one lets it be, and is there again when
// that one has gone.
func TestTwoAgentsWithOneKey(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.patient()
	old := d.computer("old")
	k := old.key()
	w := d.knows(k)
	d.controller()
	d.standDoor(w, "15m")
	copied, err := os.ReadFile(old.file("key"))
	if err != nil {
		t.Fatal(err)
	}
	old.joined("linux-1", w.address, w.door)
	first := old.begin("run")
	d.measured()
	old.is(host.Up)

	young := d.computer("young")
	young.key() // makes the file with the rights that it needs
	if err := os.WriteFile(young.file("key"), copied, 0o600); err != nil {
		t.Fatal(err)
	}
	young.joined("linux-1", w.address, w.door)
	second := young.begin("run")
	since := young.is(host.Up).Since
	if s := old.is(host.Lost); !strings.Contains(s.Why, "a newer connection with the same name has taken its place") && !strings.Contains(s.Why, "another agent of linux-1 is here") {
		t.Errorf("the old one does not say why: %q", s.Why)
	}
	// Three times as long as it rests: it has tried, and found the place taken.
	d.until("the old one tries again", func() string {
		if s := old.status(); s.State != host.Lost || !strings.Contains(s.Why, "another agent of linux-1 is here") {
			return fmt.Sprintf("%+v", s)
		}
		return ""
	})
	time.Sleep(4 * time.Second)
	if s := young.status(); s.State != host.Up || !s.Since.Equal(since) {
		t.Errorf("the new one was pushed out: %+v\n%s", s, second.text())
	}
	if m := d.at(); m.Reports != 1 || !m.Stands {
		t.Errorf("at the door: %+v", m)
	}
	second.worker(1).Kill()
	second.kill()
	d.until("the old one is back", func() string { // the waits between its tries go up to 30 s
		if s := old.status(); s.State != host.Up {
			return fmt.Sprintf("%+v\n%s", s, first.text())
		}
		return ""
	})
	d.again()
}

// ---- a false way ----

// lane is a network between an agent and the door that can be cut, be slow or go silent.
type lane struct {
	l  net.Listener
	to string

	mu    sync.Mutex
	conns map[net.Conn]bool // guarded by mu, as all below
	all   int
	slow  time.Duration // for each piece
	mute  bool
}

func (d *desk) lane(to string) *lane {
	d.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		d.Fatal(err)
	}
	n := &lane{l: l, to: to, conns: map[net.Conn]bool{}}
	d.Cleanup(func() { l.Close(); n.cut() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go n.serve(c)
		}
	}()
	return n
}

func (n *lane) serve(c net.Conn) {
	o, err := net.Dial("tcp", n.to)
	if err != nil {
		c.Close()
		return
	}
	n.mu.Lock()
	n.conns[c], n.conns[o] = true, true
	n.all++
	n.mu.Unlock()
	pass := func(to, from net.Conn) {
		b := make([]byte, 1<<10)
		for {
			k, err := from.Read(b)
			n.mu.Lock()
			slow, mute := n.slow, n.mute
			n.mu.Unlock()
			if mute && err == nil {
				continue // nobody hears of what is lost
			}
			if mute {
				return // nor of an end: a cable that is out does not tell it
			}
			time.Sleep(slow)
			if err == nil {
				_, err = to.Write(b[:k])
			}
			if err != nil {
				to.(*net.TCPConn).CloseWrite()
				return
			}
		}
	}
	var both sync.WaitGroup
	both.Go(func() { pass(o, c) })
	both.Go(func() { pass(c, o) })
	both.Wait()
	c.Close()
	o.Close()
	n.mu.Lock()
	delete(n.conns, c)
	delete(n.conns, o)
	n.mu.Unlock()
}

// cut ends all connections, and says how many there were.
func (n *lane) cut() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	for c := range n.conns {
		c.Close()
	}
	return len(n.conns) / 2
}

func (n *lane) set(slow time.Duration, mute bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.slow, n.mute = slow, mute
}

func (n *lane) count() (open, all int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.conns) / 2, n.all
}

func TestAnAgentOverABadWay(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.patient()
	c := d.computer("far")
	w := d.knows(c.key())
	d.controller()
	d.standDoor(w, "15m")
	n := d.lane(w.address)
	c.joined("linux-1", n.l.Addr().String(), w.door)
	p := c.begin("run")
	d.measured()
	since := c.is(host.Up).Since
	stands := func(what string) {
		t.Helper()
		d.until(what, func() string {
			if m := d.at(); !m.Stands || m.Reports != 1 {
				return fmt.Sprintf("%+v; %s", m, p.text())
			}
			return ""
		})
	}
	stands("both connections are there")

	if cut := n.cut(); cut != 2 {
		t.Errorf("%d connections were cut", cut)
	}
	d.again()
	if s := c.is(host.Up); !s.Since.After(since) {
		t.Errorf("it is up since %s, and was cut", s.Since)
	}
	stands("both are there again")

	n.set(100*time.Millisecond, false)
	d.again()
	time.Sleep(4 * time.Second)
	if s := c.status(); s.State != host.Up || s.Ping < 200_000 {
		t.Errorf("over a slow way: %+v", s)
	}
	n.set(0, false)

	_, all := n.count()
	n.set(0, true)
	d.until("it takes the silent door for gone", func() string {
		if s := c.status(); s.State != host.Lost || s.Why == "" {
			return fmt.Sprintf("%+v", s)
		}
		if !strings.Contains(p.text(), "nothing has come from it for 3 s") {
			return p.text()
		}
		return ""
	})
	n.set(0, false)
	d.again()
	stands("both are there after the silence")
	if _, now := n.count(); now < all+2 {
		t.Errorf("%d connections before the silence, %d after it", all, now)
	}

	// Another address, with a name in place of numbers, while it runs.
	o := d.lane(w.address)
	_, port, _ := net.SplitHostPort(o.l.Addr().String())
	address := net.JoinHostPort("localhost", port)
	c.joined("linux-1", address, w.door)
	d.until("it is at the new address", func() string {
		if s := c.status(); s.State != host.Up || s.Address != address {
			return fmt.Sprintf("%+v\n%s", s, p.text())
		}
		return ""
	})
	d.again()
	if open, _ := o.count(); open != 2 {
		t.Errorf("%d connections at the new address", open)
	}
	d.until("nothing is left at the old address", func() string {
		if open, _ := n.count(); open != 0 {
			return fmt.Sprintf("%d connections", open)
		}
		return ""
	})
}

// What a person reads when it does not work. None of it is a word of TLS.
func TestCodesThatDoNotWork(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.patient()
	c := d.computer("new")
	w := d.knows(c.key())
	d.controller()
	p := d.standDoor(w, "1s")
	fails := func(what, stdin string, code int, want ...string) {
		t.Helper()
		out, errs, got := c.types(stdin, "connect")
		if got != code || strings.Contains(out+errs, "tls:") || strings.Contains(out+errs, "certificate") {
			t.Errorf("%s: code %d, %s%s", what, got, out, errs)
		}
		for _, text := range want {
			if !strings.Contains(out+errs, text) {
				t.Errorf("%s: it does not say %q: %s%s", what, text, out, errs)
			}
		}
	}
	old := d.invite("linux-1")
	time.Sleep(1200 * time.Millisecond)
	fails("the time is over, with a key that the door knows", old+"\ny\n", 69, "fail  Invite code    the door says: this code is not valid", "Nothing was changed")
	stranger := d.computer("stranger")
	c, known := stranger, c
	fails("the time is over", old+"\ny\n", 69, "ok    Identity       the controller of this code\n", "fail  Invite code ", "this code is not valid any more. Its time is over", "Nothing was changed")
	fails("nothing", "\n", 2, "the line is empty")
	fails("something else", "hello\n", 2, "there is no join code in this text")
	fails("a slip", old[:30]+old[31:]+"\n", 2, "a character of the join code is wrong")
	j, err := pin.NewJoin(w.address, c.key().Fingerprint())
	if err != nil {
		t.Fatal(err)
	}
	fails("the code of another door", j.Code()+"\n", 69, "fail  Identity       the door at "+w.address+" has another key", "--    Invite code    not checked")

	// The machine is removed while its agent runs.
	c = known
	c.joined("linux-1", w.address, w.door)
	c.begin("run")
	d.measured()
	c.is(host.Up)
	d.until("the machine is removed", func() string {
		_, a := d.owner(door.Ask{Want: door.AskRemove, Machine: "linux-1"})
		return a.Why
	})
	d.until("the agent says that the door does not know it", func() string {
		s := c.status()
		if s.State != host.Lost || !strings.Contains(s.Why, "the door does not know the key of this computer") || strings.Contains(s.Why, "tls:") {
			return fmt.Sprintf("%+v", s)
		}
		return ""
	})

	p.kill()
	fails("no door", old+"\n", 69, "fail  Port", "--    Identity       not checked", "Does dmc-door run on the controller")
}

func TestCheckWithoutACode(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	w := d.way()
	p := d.realDoor(w) // no controller, no code, and no machine that has joined
	c := d.computer("new")
	if agent != "" {
		c = d.computerWith("new", agent)
	}
	if out, errs, code := c.types("", "check", w.address); code != 0 || errs != "" || !strings.Contains(out, "ok    Door           a dmc door, with the key "+w.door.String()+"\n") {
		t.Errorf("code %d, %s%s", code, out, errs)
	}
	if left, _ := os.ReadDir(filepath.Dir(c.file("key"))); len(left) != 0 {
		t.Errorf("check has written %v", left)
	}
	p.kill()
	if out, _, code := c.types("", "check", w.address); code != 69 || !strings.Contains(out, "fail  Port") || !strings.Contains(out, "--    Door           not checked\nDoes dmc-door run") {
		t.Errorf("a closed port: code %d, %s", code, out)
	}
	l, err := net.Listen("tcp", w.address)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			o, err := l.Accept()
			if err != nil {
				return
			}
			io.WriteString(o, "SSH-2.0-other\r\n")
			go func() { io.Copy(io.Discard, o); o.Close() }()
		}
	}()
	if out, _, code := c.types("", "check", w.address); code != 69 || !strings.Contains(out, "fail  Door           what answers at "+w.address+" is no dmc door") {
		t.Errorf("something else: code %d, %s", code, out)
	}
	for _, words := range [][]string{{"check"}, {"check", "192.0.2.10"}, {"check", "a", "b"}, {"status", "x"}, {"run", "x"}, {"connect", "dmc-join-1.x"}, {"chek"}, {}} {
		if out, errs, code := c.types("", words...); code != 2 || out != "" || errs == "" {
			t.Errorf("%q: code %d, %s%s", words, code, out, errs)
		}
	}
	if out, _, code := c.types("", "version"); code != 0 || agent != "" && !strings.HasPrefix(out, "dmc-agent "+release+", protocol 1, ") {
		t.Errorf("version: code %d, %s", code, out)
	}
}

// The code is used up although nobody runs the agent, so that has to be said; and it is enough to start it.
func TestConnectBeforeTheAgentRuns(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.patient()
	w := d.way()
	d.controller()
	d.realDoor(w)
	c := d.computer("new")
	out, errs, code := c.types(d.invite("linux-1")+"\ny\n", "connect")
	// Its name alone is not found here, so it says its path.
	if code != 69 || !regexp.MustCompile(`this computer has joined as linux-1, but its agent does not run\. Start it: .*[/\\].* run\n`).MatchString(errs) {
		t.Fatalf("code %d, %s%s", code, out, errs)
	}
	c.begin("run")
	c.is(host.Up)
	d.measured()
}

// The key file was lost or damaged while the agent runs, and the owner has given a new code for the same machine. Only `joined` in the
// file is another one then, and the agent has the old key in memory.
// A new code with the key that the agent has already changes nothing for it: a good connection is not cut.
func TestConnectWithTheSameKeyWhileTheAgentRuns(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.patient()
	c := d.computer("far")
	w := d.knows(c.key())
	d.controller()
	d.standDoor(w, "15m")
	c.joined("linux-1", w.address, w.door)
	p := c.begin("run")
	d.measured()
	since := c.is(host.Up).Since
	if out, errs, code := c.types(d.invite("linux-1")+"\ny\n", "connect"); code != 0 {
		t.Fatalf("code %d, %s%s", code, out, errs)
	}
	b, err := os.ReadFile(c.file("agent.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.file("agent.toml"), append([]byte("later = 1\n"), b...), 0o600); err != nil { // to see that it has read what connect wrote
		t.Fatal(err)
	}
	var s host.Status
	d.until("the agent has read the file", func() string {
		if s = c.status(); len(s.Skipped) == 0 {
			return fmt.Sprintf("%+v; %s", s, p.text())
		}
		return ""
	})
	if s.State != host.Up || !s.Since.Equal(since) {
		t.Errorf("up since %v, and now %+v", since, s)
	}
}

func TestConnectWithANewKeyWhileTheAgentRuns(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.patient()
	c := d.computer("far")
	w := d.knows(c.key())
	d.controller()
	d.standDoor(w, "15m")
	c.joined("linux-1", w.address, w.door)
	p := c.begin("run")
	d.measured()
	c.is(host.Up)
	if err := os.Remove(c.file("key")); err != nil {
		t.Fatal(err)
	}
	before := time.Now()
	if out, errs, code := c.types(d.invite("linux-1")+"\ny\n", "connect"); code != 0 {
		t.Errorf("code %d, %s%s", code, out, errs)
	}
	d.until("the agent reports with the new key", func() string {
		s, m := c.status(), d.at()
		if s.State != host.Up || !s.Since.After(before) || !m.Stands || m.Reports != 1 {
			return fmt.Sprintf("%+v; %+v; %s", s, m, p.text())
		}
		return ""
	})
	d.again()
}

// Two folders stand for two drives. The machine is open while one of them is there, and whatever happens to them, the connection stays.
func TestTheDrivesOfAComputer(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.patient()
	c := d.computer("new")
	w := d.knows(c.key())
	d.controller()
	d.standDoor(w)
	folder := func(name string) string { return filepath.Join(c.dir, "home", "drive-"+name) }
	there := func(name string, yes bool) {
		t.Helper()
		var err error
		if yes {
			err = os.Mkdir(folder(name), 0o700)
		} else {
			err = os.Remove(folder(name))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	own := conf.OwnAgent{Machine: "linux-1", Address: w.address, Door: []pin.Fingerprint{w.door}, Drives: []conf.Drive{{Name: "one", Folder: folder("one"), Kind: "nvme"}, {Name: "two", Folder: folder("two")}}}
	save := func() {
		t.Helper()
		if err := own.Save(c.file("agent.toml")); err != nil {
			t.Fatal(err)
		}
	}
	there("one", true)
	there("two", true)
	save()
	c.begin("run")
	since := c.is(host.Up).Since

	// shows waits until dmc and the agent itself both say so. closed: a part of why the machine is.
	// Then dmc lists no drives: the reason names them.
	shows := func(what, want, closed string) {
		t.Helper()
		d.until(what, func() string {
			m, s := d.queue().Machines[0], c.status()
			seen, own := "", ""
			for _, e := range m.Drives {
				if seen += e.Name; e.Gone {
					seen += "-"
				}
				seen += " "
			}
			for _, e := range s.Drives {
				if own += e.Name; e.Gone {
					own += "-"
				}
				own += " "
			}
			switch {
			case closed == "" && (!m.Open || seen != want), closed != "" && (m.Open || seen != "" || !strings.Contains(m.Closed.Why, closed)), own != want:
				return fmt.Sprintf("want %s; dmc says %+v, %+v; the agent %+v", want, m, m.Closed, s)
			}
			return ""
		})
		if s := c.status(); s.State != host.Up || !s.Since.Equal(since) {
			t.Errorf("%s: the connection was cut: %+v", what, s)
		}
	}
	shows("both are there", "one two ", "")
	m := d.queue().Machines[0]
	for i, e := range m.Drives {
		if e.Size <= 0 || e.Free == nil || *e.Free > *m.Disk || i == 0 && e.Kind != "nvme" {
			t.Errorf("%+v, and %d on the machine", e, *m.Disk)
		}
	}
	out, _, code := d.run("machines", "--json")
	if code != 0 || !strings.Contains(out, `"drives":[{"name":"one","kind":"nvme","size_bytes":`) || strings.Contains(out, "drive-one") {
		t.Errorf("dmc machines --json: code %d, %s", code, out)
	}

	there("two", false)
	shows("one is gone", "one two- ", "")
	d.do("machines", 0, "Total (GiB)", "one    NVMe", "not there")
	if out, _, code := c.types("", "status"); code != 0 || !strings.Contains(out, "\nDrives for jobs, the preferred ones first:\n  one ") || !strings.Contains(out, "not there: the folder "+folder("two")+" cannot be opened: ") || !strings.Contains(out, "make the folder again\n") {
		t.Errorf("status: code %d, %s", code, out)
	}
	there("one", false)
	shows("both are gone", "one- two- ", "none of its drives for jobs is there: one, two")
	if out, _, _ := d.run("machines", "--json"); strings.Contains(out, "drive-one") || strings.Contains(out, `"drives"`) {
		t.Errorf("the controller knows the folder: %s", out)
	}
	there("two", true)
	shows("one is back", "one- two ", "")
	if _, err := os.Stat(folder("one")); err == nil {
		t.Error("the agent has made a folder")
	}

	there("three", true)
	own.Drives = append(own.Drives, conf.Drive{Name: "three", Folder: folder("three")})
	save()
	shows("one more", "one- two three ", "")
	own.Drives = own.Drives[1:]
	save()
	shows("one less", "two three ", "")

	good := own.Drives
	own.Drives = []conf.Drive{{Name: "two", Folder: folder("two"), Kind: "tape"}}
	save()
	shows("no entry can be used", "", "none of the drives in agent.toml can be used")
	if out, _, code := c.types("", "status"); code != 0 || !strings.Contains(out, `number 1: kind: "tape" is not known`) {
		t.Errorf("status: code %d, %s", code, out)
	}
	own.Drives = good
	save()
	shows("the entries are right again", "two three ", "")
}
