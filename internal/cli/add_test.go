package cli

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/door"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/site"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// yard is everything around dmc agent add: a real site with a controller and a door that are stand-ins, and a way to the new machine.
type yard struct {
	*testing.T
	mu      sync.Mutex // guards all below
	dir     string
	site    *site.Site
	home    string
	running *conf.Machines
	refuses func(m *conf.Machines) bool
	paused  map[string]time.Time // machines; zero: until resume. Only the owner does that
	closed  []string             // the marks as the controller has read them last
	closedT time.Time            // when that was
	tick    time.Duration        // so often it does
	older   bool                 // it does not know what a mark is
	rights  []view.Runner        // what dmc allow has given: Machine and Allow
	jobs    []view.Job
	events  []string // what was asked of the controller and the door, in order

	joined  map[string]*door.Machine
	codes   int
	onCode  func(y *yard)          // somebody pastes the line
	sshd    func() string          // empty: it answers
	docker  *bool                  // what the agent says
	trouble string                 // of the machine
	inner   string                 // trouble of the one inside it
	reports func(m *view.Machine)  // changes what the controller shows
	known   bool                   // ssh has the entry for this machine
	other   string                 // it has another one: what it says of that
	stays   bool                   // what somebody shall add to the configuration of ssh is not added
	looked  bool                   // the configuration of ssh was looked at in this run
	login   error                  // of the sign-in
	silent  error                  // of the one where nobody can be asked
	project string                 // for which the last test command was started
	leads   map[string]string      // aliases that ssh takes to a machine of another name, through dmc connect
	through map[string]string      // the alias with which the last test of a machine has passed
	tried   []string               // the aliases that this run has given to ssh
	start   func() (string, error) // of the test command
	user    string
	onLook  func(y *yard) // before the controller shows the machines

	read    map[string]bool             // these have sent a reading since the controller started
	passed  map[string]time.Time        // the test has passed for the computer that had joined then
	overSSH map[string]bool             // their agents come over ssh
	left    int64                       // seconds for a code
	away    int                         // so many questions get no answer
	status  error                       // of the question what dmc-agent there says
	asked   *fake                       // the connection to the controller
	keeps   string                      // why the door does not forget a key
	slow    func(m *conf.Machines) bool // with this it starts, and does not answer the other half in time
	lost    string                      // the controller does not know this machine
	good    string                      // the machine for which a code is good
	onEnd   func(y *yard) string        // just before the door says that the code has ended, or why it has not. Not before the first code
	cut     string                      // the connection to the other half breaks when this has been asked, once
	halves  sync.WaitGroup              // the other halves that are at work
	deaf    int                         // so many questions the door does not answer
	broken  int                         // so many restarts do their work, and say that they have not

	stepMu sync.Mutex   // guards onStep. Not mu: what it calls takes that itself
	onStep func(string) // before each thing that is asked of something here. nil: nothing
}

// step is called before each thing that is asked of something here, without mu. What a run has begun can do that also after Ctrl+C has ended the run.
func (y *yard) step(what string) {
	y.stepMu.Lock()
	act := y.onStep
	y.stepMu.Unlock()
	if act != nil {
		act(what)
	}
}

// eachStep lets act be called in each step from now on.
func (y *yard) eachStep(act func(what string)) {
	y.stepMu.Lock()
	defer y.stepMu.Unlock()
	y.onStep = act
}

func newYard(t *testing.T) *yard {
	dir, err := os.MkdirTemp("", "dmc-add-") // short, for the socket
	if err != nil {
		t.Fatal(err)
	}
	y := &yard{T: t, dir: dir, home: filepath.Join(dir, "home"), paused: map[string]time.Time{}, joined: map[string]*door.Machine{},
		sshd: func() string { return "" }, start: func() (string, error) { return "C:", nil }, user: "anna",
		read: map[string]bool{}, passed: map[string]time.Time{}, overSSH: map[string]bool{}, left: 900, tick: 3 * time.Millisecond, leads: map[string]string{}, through: map[string]string{}}
	t.Cleanup(func() { y.halves.Wait(); os.RemoveAll(dir) }) // one that is still at work has a file open
	y.onCode = func(y *yard) { y.join("win-2") }
	y.write("machines.toml", "[node.pc]\nid = \"m4\"\nkind = \"windows\"\nreserve = { cpu = 2, ram = 10, commit = 10 }\n[runner.pc]\nnode = \"pc\"\nlabels = [\"windows\"]\n")
	y.write("door.toml", "listen = \"192.0.2.10:7443\"\n")
	y.write("agents/agent-linux", "for linux")
	y.write("agents/agent-windows.exe", "for windows")
	y.write("home/.ssh/id_ed25519.pub", newPublicKey(t)+" anna@pc\n")
	y.write("home/.ssh/id_ed25519", "nobody opens this\n")
	y.site = &site.Site{Config: filepath.Join(dir, "machines.toml"), Door: filepath.Join(dir, "door.toml"), Agents: filepath.Join(dir, "agents"),
		Socket: filepath.Join(dir, "door.sock"), Service: y, Back: 300 * time.Millisecond}
	y.running, err = conf.LoadMachines(y.site.Config)
	if err != nil {
		t.Fatal(err)
	}
	y.listen()

	t.Setenv("USERPROFILE", y.home)
	t.Setenv("HOME", y.home)
	oldSite, oldWay, looks, sshds, most, ticks := openSite, way, lookPause, sshdPause, openMost, tickMost
	lookPause, sshdPause, openMost, tickMost = 5*time.Millisecond, 5*time.Millisecond, 200*time.Millisecond, 200*time.Millisecond
	openSite = func(ctx context.Context, _ conf.Link) (io.ReadWriteCloser, error) {
		ours, theirs := net.Pipe()
		y.halves.Go(func() { defer theirs.Close(); y.site.Serve(context.WithoutCancel(ctx), theirs, theirs) })
		return &sshConn{ours, y}, nil
	}
	way = probes{
		config: func(_ context.Context, alias string) (string, error) {
			y.step("config")
			y.mu.Lock()
			defer y.mu.Unlock()
			first := !y.looked
			y.looked, y.tried = true, append(y.tried, alias)
			switch {
			case y.known || !first && !y.stays:
				return "hostname " + alias + "\nproxycommand /opt/dmc connect " + cmp.Or(y.leads[alias], "%h") + "\nhostkeyalias " + alias + "\nidentityfile ~/.ssh/id_ed25519\n", nil
			case y.other != "":
				return y.other, nil
			}
			return "hostname " + alias + "\nproxycommand none\n", nil
		},
		tried:  sshTried,
		keygen: func() string { return "" },
		makeKey: func(context.Context, string, ...string) error {
			t.Error("a key is made, and nobody has asked for that")
			return nil
		},
		signIn: func(_ context.Context, alias string, _ io.Writer) (string, error) {
			y.step("sign in")
			y.did("sign in")
			y.tries(alias)
			return "anna", y.login
		},
		silent: func(_ context.Context, alias string) error {
			y.step("sign in silently")
			y.tries(alias)
			return y.silent
		},
		start: func(_ context.Context, _ link.Dialer, m *view.Machine, project string, note func(string)) (string, error) {
			y.step("start")
			y.did("start")
			y.project = project
			note("the line is down: x\nTrying again")
			key := y.key(m.Name)
			drive, err := y.start()
			if err == nil {
				y.mu.Lock()
				y.passed[m.Name], y.through[m.Name] = key, y.tried[len(y.tried)-1]
				y.mu.Unlock()
			}
			return drive, err
		},
		status: func(context.Context, string, string) (*host.Status, error) {
			y.step("status")
			return &host.Status{Docker: y.docker}, y.status
		},
	}
	y.asked = with(t, y.controller)
	t.Cleanup(func() {
		openSite, way, lookPause, sshdPause, openMost, tickMost = oldSite, oldWay, looks, sshds, most, ticks
	})
	return y
}

// sshConn is a connection to the other half.
type sshConn struct {
	net.Conn
	y *yard
}

func (w *sshConn) Write(b []byte) (int, error) {
	var q site.Ask
	json.Unmarshal(b, &q)
	w.y.step("to the other half: " + q.Want)
	n, err := w.Conn.Write(b)
	w.y.mu.Lock()
	defer w.y.mu.Unlock()
	if w.y.cut != "" && (w.y.cut == q.Want || w.y.cut == "any") {
		w.y.cut = ""
		w.Close()
	}
	return n, err
}

func newPublicKey(t *testing.T) string {
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var b []byte
	for _, part := range []string{"ssh-ed25519", string(public)} {
		b = append(binary.BigEndian.AppendUint32(b, uint32(len(part))), part...)
	}
	return "ssh-ed25519 " + base64.StdEncoding.EncodeToString(b)
}

func (y *yard) write(name, text string) {
	y.Helper()
	path := filepath.Join(y.dir, name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o600)); err != nil {
		y.Fatal(err)
	}
}

func (y *yard) file(name string) string {
	b, _ := os.ReadFile(filepath.Join(y.dir, "machines.d", name))
	return string(b)
}

func (y *yard) marks() (names []string) {
	list, _ := os.ReadDir(filepath.Join(y.dir, "machines.d"))
	for _, e := range list {
		if strings.HasSuffix(e.Name(), ".add") {
			names = append(names, e.Name())
		}
	}
	return names
}

func (y *yard) did(what string) {
	y.mu.Lock()
	defer y.mu.Unlock()
	y.events = append(y.events, what)
}

func (y *yard) tries(alias string) {
	y.mu.Lock()
	defer y.mu.Unlock()
	y.tried = append(y.tried, alias)
}

// join is what the install line does. The caller holds mu.
func (y *yard) join(name string) {
	since := time.Now()
	if d := y.joined[name]; d != nil && !since.After(d.Since) {
		since = d.Since.Add(time.Second) // the clock of Windows is slow
	}
	y.joined[name] = &door.Machine{Machine: name, Since: since, User: y.user, Reports: 1, Stands: true}
	if y.good == name {
		y.good = "" // it is used up
	}
}

// key is when the computer has joined that has the name now; zero: none has.
func (y *yard) key(name string) time.Time {
	y.mu.Lock()
	defer y.mu.Unlock()
	if d := y.joined[name]; d != nil {
		return d.Since
	}
	return time.Time{}
}

// marksNow are the machines that the controller keeps closed. The caller holds mu.
func (y *yard) marksNow() []string {
	if time.Since(y.closedT) >= y.tick {
		y.closed, _ = conf.Untested(y.site.Config)
		y.closedT = time.Now()
	}
	if y.older {
		return nil
	}
	return y.closed
}

// The service of the controller.
func (y *yard) Runs(context.Context) error {
	y.mu.Lock()
	defer y.mu.Unlock()
	if y.running == nil {
		return errors.New("it does not run as the user service")
	}
	return nil
}

func (y *yard) Restart(context.Context) error {
	y.step("restart")
	y.mu.Lock()
	defer y.mu.Unlock()
	y.events = append(y.events, "restart")
	if y.asked != nil && y.asked.isOpen() {
		y.Error("the controller restarts while a connection to it is open")
	}
	m, err := conf.LoadMachines(y.site.Config)
	if err != nil || y.refuses != nil && y.refuses(m) || slices.ContainsFunc(y.jobs, func(j view.Job) bool { return m.Tree(j.Machine) == nil }) {
		m = nil
	}
	y.running = m
	y.closedT = time.Time{} // it reads the marks before it listens
	clear(y.read)
	if m != nil { // like the real one, it keeps nothing of a machine that it does not know
		maps.DeleteFunc(y.paused, func(name string, _ time.Time) bool { return m.Tree(name) == nil })
	}
	if y.broken > 0 {
		y.broken--
		return errors.New("systemctl was cut")
	}
	return nil
}

func (y *yard) Pause(_ context.Context, name string, left time.Duration) error {
	y.mu.Lock()
	defer y.mu.Unlock()
	if y.running == nil || y.running.Tree(name) == nil {
		return errors.New("it does not know " + name)
	}
	y.events = append(y.events, "pause "+name)
	if y.paused[name] = (time.Time{}); left > 0 {
		y.paused[name] = time.Now().Add(left)
	}
	return nil
}

func (y *yard) Look(context.Context) (*view.Answer, error) {
	y.step("the other half looks")
	y.mu.Lock()
	defer y.mu.Unlock()
	if y.running == nil || y.slow != nil && y.slow(y.running) {
		return nil, errors.New("it does not run")
	}
	return y.shown(), nil
}

// shown is the answer of the controller. The caller holds mu.
func (y *yard) shown() *view.Answer {
	a, marks := &view.Answer{Format: view.Version, Made: time.Now(), Running: y.jobs, Controller: view.Controller{Machine: y.running.Here}}, slices.Clone(y.marksNow())
	marks = slices.DeleteFunc(marks, func(name string) bool { return !y.running.Sched.TakesJobs(name) })
	for i, c := range y.running.Sched.Machines {
		if c.Name == y.lost {
			continue
		}
		m := view.Machine{Name: c.Name, Kind: y.running.Kinds[i], Parent: c.Parent, Lost: true}
		free := int64(96 << 30)
		if d := y.joined[c.Name]; d != nil && d.Reports > 0 {
			m.Lost, m.Agent, m.Open = false, "9.9.9", true
			if y.trouble == "" { // with one the agent sends no reading
				y.read[c.Name] = true
			}
			if y.read[c.Name] {
				m.Read = time.Now()
			}
			m.Total = view.Level{CPU: 16000, Mem: 64 << 30}
			m.Disk, m.Drives = &free, []view.Drive{{Name: "C:", Kind: view.DriveNVMe, Size: 475 << 30, Free: &free}}
			if y.trouble != "" {
				m.Open, m.Closed = false, &view.Block{Kind: "trouble", Why: y.trouble}
			}
			if y.reports != nil {
				y.reports(&m)
			}
		} else {
			m.Closed = &view.Block{Kind: "off", Why: "its agent is not connected"}
		}
		if y.overSSH[c.Name] {
			m.Lost, m.Agent, m.Open, m.Closed = false, "0.2.0", true, nil
			if y.read[c.Name] {
				m.Read = time.Now()
			}
		}
		if m.Untested = slices.Contains(marks, c.Name); m.Untested || slices.Contains(marks, c.Parent) {
			if m.Open = false; m.Closed == nil || m.Closed.Kind == "disk" {
				m.Closed = &view.Block{Kind: "untested", Why: c.Name + " is not tested yet: dmc agent add " + c.Name}
			}
		} else if c.Parent != "" {
			m.Open, m.Closed = y.inner == "", nil
			if y.inner != "" {
				m.Closed = &view.Block{Kind: "off", Why: y.inner}
			}
		}
		if until, ok := y.paused[c.Name]; ok && !until.IsZero() && until.Before(time.Now()) {
			delete(y.paused, c.Name)
		} else if ok {
			m.Paused, m.PausedUntil, m.Open = true, until, false
			if m.Closed == nil || m.Closed.Kind == "disk" {
				m.Closed = &view.Block{Kind: "paused", Why: "it is paused"}
			}
		}
		a.Machines = append(a.Machines, m)
	}
	for _, r := range y.running.Sched.Runners {
		one := view.Runner{Name: r.Name, Machine: r.Machine, Labels: r.Labels, SSH: r.SSH, Exclusive: r.Exclusive}
		for _, p := range r.Allow {
			one.Allow = append(one.Allow, view.Allow{Project: p})
		}
		for _, right := range y.rights {
			if right.Machine == r.Machine {
				one.Allow = append(one.Allow, right.Allow...)
			}
		}
		a.Runners = append(a.Runners, one)
	}
	return a
}

// controller answers the commands of this computer.
func (y *yard) controller(kind string, body []byte) (wire.Answer, error) {
	y.step("to the controller")
	y.mu.Lock()
	defer y.mu.Unlock()
	if y.away > 0 {
		y.away--
		return wire.Answer{Code: codeAway, Reason: "away"}, nil
	}
	if y.running == nil {
		return wire.Answer{Code: codeAway, Reason: "away"}, nil
	}
	switch kind {
	case wire.KindRead:
		if y.onLook != nil {
			y.onLook(y)
		}
		return pack(y.shown()), nil
	case wire.KindPause:
		y.Errorf("dmc agent has asked for a pause, or for the end of one: %s", body)
	case wire.KindAllow:
		var p wire.Allow
		json.Unmarshal(body, &p)
		y.events = append(y.events, fmt.Sprintf("take %s from %s: %v", p.Machine, p.Project, !p.Until.IsZero() && p.Until.Before(time.Now())))
	}
	return wire.Answer{}, nil
}

// listen is the door for its owner.
func (y *yard) listen() {
	l, err := net.Listen("unix", y.site.Socket)
	if err != nil {
		y.Fatal(err)
	}
	y.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go y.atTheDoor(c)
		}
	}()
}

func (y *yard) atTheDoor(c net.Conn) {
	defer c.Close()
	var q door.Ask
	line, _ := bufio.NewReader(c).ReadBytes('\n')
	json.Unmarshal(line, &q)
	a, rest := door.Answer{OK: true}, ""
	y.step("to the door: " + q.Want)
	y.mu.Lock()
	if y.deaf > 0 {
		y.deaf--
		y.mu.Unlock()
		return
	}
	switch q.Want {
	case door.AskWho:
		for _, m := range y.joined {
			a.Machines = append(a.Machines, *m)
		}
	case door.AskCode:
		y.codes++
		y.good = q.Machine
		y.events = append(y.events, "code")
		a.Code, a.LeftS = fmt.Sprintf("dmc-join-1.code%d", y.codes), y.left
		if y.onCode != nil {
			y.onCode(y)
		}
	case door.AskCarry:
		if why := y.sshd(); why != "" {
			a = door.Answer{Why: why}
		} else {
			rest = "SSH-2.0-OpenSSH_9.9\r\n"
		}
	case door.AskEnd:
		if y.good == q.Machine {
			y.good = ""
		}
		if y.onEnd != nil && y.codes > 0 {
			if why := y.onEnd(y); why != "" {
				a = door.Answer{Why: why}
			}
		}
	case door.AskRemove:
		y.events = append(y.events, "unpin")
		if y.keeps != "" {
			a = door.Answer{Why: y.keeps}
		} else {
			if delete(y.joined, q.Machine); y.good == q.Machine {
				y.good = ""
			}
		}
	}
	y.mu.Unlock()
	b, _ := json.Marshal(a)
	io.WriteString(c, string(b)+"\n"+rest)
}

// add types dmc agent add with these answers.
func (y *yard) add(name string, answers ...string) (out, errs string, code int) {
	y.Helper()
	answers = slices.Clip(answers) // it can be a part of a list that other tests use too
	return y.addWith(context.Background(), name, strings.NewReader(strings.Join(append(answers, ""), "\n")))
}

func (y *yard) addWith(ctx context.Context, name string, in io.Reader) (out, errs string, code int) {
	y.Helper()
	ctx, stop := context.WithTimeout(ctx, 20*time.Second)
	defer stop()
	var o, e bytes.Buffer
	y.mu.Lock()
	y.events, y.looked, y.tried = nil, false, nil
	y.mu.Unlock()
	a, err := newAdding(ctx, streams{in, &o, &e}, name)
	if err != nil {
		y.Fatal(err)
	}
	defer a.close()
	a.self = filepath.Join(y.home, ".local", "bin", "dmc.exe")
	code = a.end(ctx, a.run(ctx))
	return o.String(), e.String(), code
}

func (y *yard) happened() string {
	y.mu.Lock()
	defer y.mu.Unlock()
	return strings.Join(y.events, ", ")
}

func (y *yard) isPaused(name string) bool {
	y.mu.Lock()
	defer y.mu.Unlock()
	_, ok := y.paused[name]
	return ok
}

// see checks that these texts come in this order.
func see(t *testing.T, text string, parts ...string) {
	t.Helper()
	rest := text
	for _, part := range parts {
		_, after, ok := strings.Cut(rest, part)
		if !ok {
			t.Fatalf("%q is missing, or not in its place, in:\n%s", part, text)
		}
		rest = after
	}
}

func unseen(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if strings.Contains(text, part) {
			t.Errorf("%q should not be in:\n%s", part, text)
		}
	}
}

var windowsJobs = []string{"windows", "1", "", "shop", "1", "", "y", "2"} // the last one is for the configuration of ssh

func TestAddingAMachine(t *testing.T) {
	y := newYard(t)
	out, errs, code := y.add("win-2", windowsJobs...)
	if code != codeOK {
		t.Fatalf("exit code %d\n%s", code, errs)
	}
	see(t, errs,
		"What system does win-2 run?\n  1  Windows\n  2  Linux\nYour choice: ", "What is win-2 for?\n  1  It runs jobs that other computers send\n  2  It is only measured\nYour choice [1]: ",
		"Which SSH key do jobs sign in with? win-2 gets only its public half.\n  1  ~/.ssh/id_ed25519.pub\n  2  Another .pub file\nA key with a passphrase works for jobs only while ssh-agent holds it.\nYour choice [1]: ",
		"Projects that may send jobs there, with commas:", "Which jobs?\n  1  Windows jobs\n  2  Windows jobs, and Linux jobs through Docker Desktop and WSL\nYour choice [1]: ",
		"What stays free for the person at win-2?\n  1  2 threads, 10 GiB of RAM, 20 GiB of each drive\n  2  Other numbers\nYour choice [1]: ",
		"\nwin-2:\n  System     Windows\n  For        It runs jobs that other computers send\n  Key        ~/.ssh/id_ed25519.pub\n  Projects   shop\n  Jobs       Windows jobs\n  Kept free  2 threads, 10 GiB of RAM, 20 GiB of each drive\n",
		"win-2 becomes m5, in ~/.config/dmc/machines.d/win-2.toml on the controller.", "The controller restarts", "Create it? [y/N]",
		"Smart App Control", "On win-2, as the person who uses it", "It works once, until ", "Waiting for win-2. Ctrl+C only ends the waiting",
		"  ok    Joined         and calls its account \"anna\"", "  ok    First report   16 threads, 64 GiB of RAM, 96 GiB of disk free", "  ok    SSH server     answers on win-2",
		"Add this to ", "  1  Add it for me\n  2  I have added it myself\nYour choice: ", "If ssh asks about a fingerprint, it must be the one on the screen of win-2.", "Starting a test command on win-2. This can take up to 3 minutes.", "the line is down: x", "Trying again", "  ok    ssh win-2      works, as anna; jobs start on the drive C:",
		"win-2 is open for jobs. dmc run gets the seat and starts the command there:",
		`dmc run --project shop --name build --desc "Build" --size m --runner win-2 --there -- <command>`, "Jobs use C: (NVMe, 96 of 475 GiB free)", "on win-2, in cmd:\n", `  "%LocalAppData%\dmc-agent\dmc-agent.exe" drive`)
	if got, want := y.happened(), "restart, code, sign in, start"; got != want {
		t.Errorf("the order was %s\nwant %s", got, want)
	}
	key, _ := os.ReadFile(filepath.Join(y.home, ".ssh", "id_ed25519.pub"))
	see(t, out, "powershell -NoProfile", "http://192.0.2.10:7443/w;", "install --join dmc-join-1.code1 --jobs "+strings.Fields(string(key))[1]+" }",
		"  Host win-2\n    User anna\n    ProxyCommand ", "dmc.exe connect %h\n    HostKeyAlias win-2\n    IdentityFile ~/.ssh/id_ed25519\n    IdentitiesOnly yes\n    ServerAliveInterval 30\n    ForwardAgent no\n")
	unseen(t, errs, "FAILED") // the line for Windows says that itself
	if n := strings.Count(out+errs, "dmc-join-1."); n != 1 {
		t.Errorf("the code was shown %d times", n)
	}
	if marks := y.marks(); len(marks) > 0 {
		t.Errorf("left behind: %q", marks)
	}
}

func TestAMachineThatIsOnlyMeasured(t *testing.T) {
	y := newYard(t)
	out, errs, code := y.add("win-2", "windows", "2", "4 16 50", "y")
	if code != codeOK || strings.Contains(out, "--jobs") || strings.Contains(y.file("win-2.toml"), "runner") {
		t.Errorf("exit code %d\n%s\n%s", code, out, errs)
	}
	see(t, y.file("win-2.toml"), "cpu = 4, ram = 16, commit = 16", "min_disk_gib = 50")
	see(t, errs, "First report", "win-2 is measured, and takes no jobs")
	if y.happened() != "restart, code" || len(y.marks()) > 0 {
		t.Errorf("%s, marks %q", y.happened(), y.marks())
	}
	// Later it shall take jobs: a runner, and a new line with the key.
	out, errs, code = y.add("win-2", "1", "", "shop", "1", "y", "2")
	if code != codeOK {
		t.Fatalf("exit code %d\n%s", code, errs)
	}
	see(t, errs, "win-2 is only measured.\nWhat is win-2 for?\n", "\nwin-2:\n  For        It runs jobs that other computers send\n  Key        ~/.ssh/id_ed25519.pub\n  Projects   shop\n  Jobs       Windows jobs\nwin-2 gets a runner", "win-2 is open for jobs")
	see(t, out, " --jobs ")
	see(t, y.file("win-2.toml"), "[node.win-2]", "min_disk_gib = 50", "[runner.win-2]")
	if got := y.happened(); got != "restart, code, sign in, start" {
		t.Error(got)
	}
}

func TestNo(t *testing.T) {
	y := newYard(t)
	_, errs, code := y.add("win-2", "windows", "1", "", "shop", "1", "", "n")
	see(t, errs, "Create it? [y/N]", "Nothing was changed.")
	if code != codeWrite || y.happened() != "" || y.file("win-2.toml") != "" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
	// Nobody at the keyboard is no yes.
	if _, errs, code = y.add("win-2", "windows", "1"); code != codeWrong || y.happened() != "" {
		t.Errorf("exit code %d, %s\n%s", code, y.happened(), errs)
	}
	see(t, errs, "nobody answers here")
}

func TestTheControllerDoesNotComeBack(t *testing.T) {
	y := newYard(t)
	y.refuses = func(m *conf.Machines) bool { return m.Tree("win-2") != nil }
	out, errs, code := y.add("win-2", windowsJobs...)
	see(t, errs, "the controller did not come back. win-2 was taken out again and the controller runs as before")
	if code != codeAway || out != "" || y.file("win-2.toml") != "" || len(y.marks()) > 0 || y.happened() != "restart, restart" {
		t.Errorf("exit code %d, %s, marks %q", code, y.happened(), y.marks())
	}
}

// Ctrl+C ends the waiting only, and the same command goes on.
func TestGoingOn(t *testing.T) {
	y := newYard(t)
	ctx, stop := context.WithCancel(context.Background())
	y.onCode = func(*yard) { time.AfterFunc(50*time.Millisecond, stop) }
	_, errs, code := y.addWith(ctx, "win-2", strings.NewReader(strings.Join(windowsJobs, "\n")+"\n"))
	see(t, errs, "Waiting for win-2", "Stopped. What is done stays; dmc agent add win-2 goes on from here.")
	if code != codeStopped || y.isOpen("win-2") || len(y.marks()) != 1 {
		t.Fatalf("exit code %d, open %v, marks %q", code, y.isOpen("win-2"), y.marks())
	}
	y.lock(func() { y.onCode = func(y *yard) { y.join("win-2") } })
	out, errs, code := y.add("win-2", "", "2")
	see(t, errs, "Which SSH key", "Joined", "win-2 is open for jobs")
	unseen(t, errs, "has to be ended first") // there was never one
	see(t, out, "dmc-join-1.code2")
	if code != codeOK || y.happened() != "code, sign in, start" || len(y.marks()) > 0 {
		t.Errorf("exit code %d, %s, marks %q\n%s", code, y.happened(), y.marks(), errs)
	}
}

func TestTheSignInFails(t *testing.T) {
	y := newYard(t)
	y.login = errors.New("exit status 255")
	_, errs, code := y.add("win-2", windowsJobs...)
	see(t, errs, "ssh win-2 does not work yet. win-2 stays closed. Type dmc agent add win-2 to go on.")
	unseen(t, errs, "is open")
	if code != codeAway || y.isOpen("win-2") || y.happened() != "restart, code, sign in" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
	// Then it works. The machine is there and well, so a new line comes only after a question.
	y.login = nil
	out, errs, code := y.add("win-2", "n", "", "2")
	see(t, errs, "Make a new line for win-2? [y/N]", "win-2 is open for jobs")
	if code != codeOK || strings.Contains(out, "powershell") || y.happened() != "sign in, start" {
		t.Errorf("exit code %d, %s\n%s", code, y.happened(), out)
	}
}

func TestTheTestCommandDoesNotStart(t *testing.T) {
	y := newYard(t)
	y.start = func() (string, error) { return "", errors.New("D:\\dmc-jobs is not there.\x1b[2J") }
	_, errs, code := y.add("win-2", windowsJobs...)
	see(t, errs, `ssh win-2 signs in, but the test command did not start. win-2 said: D:\dmc-jobs is not there.`, "win-2 stays closed. To see how the agent is, on win-2, in cmd:\n  "+link.Agent(true)+" status\nThen type dmc agent add win-2 to go on.")
	unseen(t, errs, "\x1b", "is open")
	if code != codeAway || y.isOpen("win-2") {
		t.Errorf("exit code %d", code)
	}
}

func TestLinuxWithContainers(t *testing.T) {
	yes, no := true, false
	answers := []string{"linux", "1", "", "shop", "2", "", "y", "2"}
	y := newYard(t)
	y.start = func() (string, error) { return "/home", nil }
	y.onCode = func(y *yard) {
		if strings.Contains(y.file("linux-2.toml"), "docker") {
			t.Error("the first file has the label docker")
		}
		y.join("linux-2")
	}
	y.docker = &no
	out, errs, code := y.add("linux-2", answers...)
	see(t, errs, "Which jobs?\n  1  Commands and scripts\n  2  These, and jobs in containers\n", "2 threads, 2 GiB of RAM, 15 GiB of each drive", "without sudo", "If it says FAILED there, the controller has another file now: Ctrl+C, then dmc agent add linux-2 for a new line.", "Waiting for", "linux-2 takes no container jobs: Docker does not answer there. When it does, type dmc agent add linux-2 again.", "linux-2 is open for jobs")
	unseen(t, errs, "dmc-agent install --docker") // the line had it
	see(t, out, "http://192.0.2.10:7443/l && ", " --docker\n")
	if code != codeOK || strings.Contains(y.file("linux-2.toml"), "docker") {
		t.Errorf("exit code %d\n%s", code, y.file("linux-2.toml"))
	}

	// Again, and still no Docker: what to type there.
	_, errs, code = y.add("linux-2", "2", "n", "", "2")
	see(t, errs, "Which jobs?", "Make a new line for linux-2? [y/N]", "takes no container jobs", "on linux-2:", "  ~/.local/bin/dmc-agent install --docker", "is open")
	if code != codeOK {
		t.Errorf("exit code %d", code)
	}

	// Docker answers, but the controller does not start with the label: the file from before is back, and the machine stays as it was.
	y.docker = &yes
	before := y.file("linux-2.toml")
	y.refuses = func(m *conf.Machines) bool {
		return slices.Contains(m.Sched.Runners[len(m.Sched.Runners)-1].Labels, "docker")
	}
	_, errs, code = y.add("linux-2", "2", "n", "", "2")
	see(t, errs, "the file of linux-2 from before is back and the controller runs as before", "linux-2 is open for jobs")
	if code != codeAway || y.file("linux-2.toml") != before || y.happened() != "sign in, start, restart, restart" {
		t.Errorf("exit code %d, %s\n%s", code, y.happened(), y.file("linux-2.toml"))
	}

	y.refuses = nil
	_, errs, code = y.add("linux-2", "2", "n", "", "2")
	see(t, errs, "Docker         answers on linux-2", "linux-2 is open for jobs")
	if code != codeOK || !strings.Contains(y.file("linux-2.toml"), `"remote", "docker"]`) {
		t.Errorf("exit code %d\n%s", code, y.file("linux-2.toml"))
	}

	// Docker has answered once and is silent now: the agent closes the machine, and nobody says that it is open.
	y.trouble = "docker does not answer"
	_, errs, code = y.add("linux-2", "n", "", "2")
	see(t, errs, "linux-2 works, but it is not open: docker does not answer", "start Docker, or restart dmc-agent if Docker was removed")
	unseen(t, errs, "is open for jobs", "Which jobs?") // it has the label
	if code != codeAway {
		t.Errorf("exit code %d", code)
	}
}

// The label comes while the machine is still closed.
func TestTheLabelComesBeforeTheOpening(t *testing.T) {
	yes := true
	y := newYard(t)
	y.docker = &yes
	y.onCode = func(y *yard) { y.join("linux-2") }
	y.refuses = func(*conf.Machines) bool {
		if len(y.marks()) != 1 {
			t.Error("the controller restarts for the label, and the machine has no mark")
		}
		return false
	}
	_, errs, code := y.add("linux-2", "linux", "1", "", "shop", "2", "", "y", "2")
	if code != codeOK || y.happened() != "restart, code, sign in, start, restart" {
		t.Errorf("exit code %d, %s\n%s", code, y.happened(), errs)
	}
}

func TestAPauseOfTheOwner(t *testing.T) {
	y := newYard(t)
	y.add("win-2", windowsJobs...)
	y.paused["win-2"] = time.Time{}
	_, errs, code := y.add("win-2", "n", "", "2")
	see(t, errs, "win-2 works, but it stays paused: you have done that yourself. Open it with dmc resume win-2")
	unseen(t, errs, "is open")
	if code != codeOK || !y.isPaused("win-2") {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
	// Also one with an end that he has set while the machine was not finished.
	y.write("machines.d/.win-2.add", "{}\n")
	y.paused["win-2"] = time.Now().Add(time.Hour)
	if y.add("win-2", "n", "", "2"); !y.isPaused("win-2") || time.Until(y.paused["win-2"]) < 59*time.Minute {
		t.Errorf("a pause of the owner was ended or changed: %v", y.paused)
	}
	// And he may have ended it.
	y.write("machines.d/.win-2.add", "{}\n")
	delete(y.paused, "win-2")
	_, errs, _ = y.add("win-2", "n", "", "2")
	see(t, errs, "win-2 is open")
	if len(y.marks()) > 0 {
		t.Errorf("%s, marks %q", y.happened(), y.marks())
	}
}

// A machine that has joined, but has no ssh server for jobs yet, gets a line without a question.
func TestNoSSHServerYet(t *testing.T) {
	y := newYard(t)
	y.add("win-2", windowsJobs...)
	n := 0
	y.sshd = func() string {
		if n++; n > 3 {
			return ""
		}
		return "win-2 says: nothing listens for jobs"
	}
	y.onCode = nil
	out, errs, code := y.add("win-2", "", "2")
	unseen(t, errs, "Make a new line")
	see(t, errs, "  wait  SSH server     win-2 says: nothing listens for jobs", "  ok    SSH server", "is open")
	see(t, out, "powershell", " --jobs ")
	if code != codeOK || strings.Count(errs, "nothing listens") != 1 {
		t.Errorf("exit code %d\n%s", code, errs)
	}
}

// A new line for a machine that is well: it has to join once more before it is tested. It is closed before that, because another computer can use
// the line.
func TestANewLineForAMachineThatIsWell(t *testing.T) {
	y := newYard(t)
	y.add("win-2", windowsJobs...)
	y.onCode = func(y *yard) {
		time.AfterFunc(50*time.Millisecond, func() { y.mu.Lock(); defer y.mu.Unlock(); y.events = append(y.events, "joins"); y.join("win-2") })
	}
	out, errs, code := y.add("win-2", "y", "", "2")
	see(t, out, "dmc-join-1.code2")
	see(t, errs, "win-2 takes no new job from now on, until it is tested. Jobs that run there go on.")
	if code != codeOK || y.happened() != "code, joins, sign in, start" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
}

func TestWSLWithoutDockerDesktop(t *testing.T) {
	y := newYard(t)
	y.inner = "WSL is not running"
	out, errs, code := y.add("win-2", "windows", "1", "", "shop", "2", "", "y", "2")
	see(t, out, " --wsl }")
	see(t, errs, "  Jobs       Windows jobs, and Linux jobs through Docker Desktop and WSL\n", "win-2 is open for jobs", "Jobs for win-2/wsl wait until that is open too: WSL is not running")
	see(t, y.file("win-2.toml"), `[node."win-2/wsl"]`, `id      = "m6"`, "[runner.win-2-wsl]")
	if code != codeOK {
		t.Errorf("exit code %d", code)
	}
}

// One that goes by ssh today is closed too while its line is good: another computer can use that.
func TestAMachineThatComesOverSSH(t *testing.T) {
	y := newYard(t)
	y.other = "hostname 192.0.2.7\n"
	y.write("machines.d/linux-2.toml", "[node.linux-2]\nkind = \"linux\"\nreserve = { cpu = 2, ram = 2 }\n[runner.linux-2]\nnode = \"linux-2\"\nlabels = [\"linux\", \"docker\"]\nssh = \"linux-2\"\n")
	y.Restart(context.Background())
	y.onCode = func(y *yard) {
		if m := machineOf(y.shown(), "linux-2"); m.Open || !m.Untested {
			t.Errorf("it is open while its line is good: %+v", m)
		}
		y.join("linux-2")
	}
	y.overSSH["linux-2"] = true
	out, errs, code := y.add("linux-2", "", "")
	see(t, errs, "linux-2 takes no new job from now on", "An agent that somebody has started by hand there has to be ended first.", "Joined", "ssh linux-2 does not go through dmc connect linux-2 now, so it can lead to another computer than the one that has joined. In ",
		"put this in the place of what is there for linux-2:", "press Enter:", "If ssh asks about a fingerprint", "linux-2 is open")
	see(t, out, "--docker", "Host linux-2")
	if code != codeOK || y.happened() != "code, sign in, start" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
}

func TestNotOpenWithoutSpace(t *testing.T) {
	y := newYard(t)
	y.reports = func(m *view.Machine) {
		m.Open, m.Closed = false, &view.Block{Kind: "disk", Why: "each drive has less than 20 GiB free"}
	}
	_, errs, code := y.add("win-2", windowsJobs...)
	see(t, errs, "win-2 works, but it is not open: each drive has less than 20 GiB free")
	unseen(t, errs, "open for jobs")
	if code != codeAway || y.isPaused("win-2") {
		t.Errorf("exit code %d", code)
	}
}

func TestRestingPasses(t *testing.T) {
	y := newYard(t)
	n := 0
	y.reports = func(m *view.Machine) {
		if n++; n < 8 {
			m.Open, m.Closed = false, &view.Block{Kind: "resting", Why: "its agent has just connected"}
		}
	}
	_, errs, code := y.add("win-2", windowsJobs...)
	see(t, errs, "win-2 opens soon: its agent has just connected", "win-2 is open for jobs")
	if code != codeOK {
		t.Errorf("exit code %d", code)
	}
}

func TestNamesThatCannotBeAdded(t *testing.T) {
	y := newYard(t)
	y.write("machines.toml", "here = \"lab-1\"\n[node.lab-1]\nid = \"m1\"\nkind = \"windows\"\nreserve = { cpu = 1, ram = 1, commit = 1 }\n[node.\"lab-1/wsl\"]\nkind = \"wsl-vm\"\nparent = \"lab-1\"\nreserve = { cpu = 1, ram = 1 }\n")
	for name, want := range map[string]string{
		"Win 2":     "cannot be the name of a new machine",
		"local":     "has another meaning",
		"m9":        "there is no machine with the ID m9",
		"lab-1/wsl": "is inside lab-1",
		"m1":        "the controller runs on lab-1",
	} {
		_, errs, code := y.add(name)
		see(t, errs, want)
		if code != codeWrong || y.happened() != "" {
			t.Errorf("%s: exit code %d, %s", name, code, y.happened())
		}
	}
}

func (y *yard) remove(name string) (errs string, code int) {
	y.Helper()
	y.mu.Lock()
	y.events = nil
	y.mu.Unlock()
	var out, e bytes.Buffer
	code = Main([]string{"agent", "remove", name}, strings.NewReader(""), &out, &e)
	if out.Len() > 0 {
		y.Errorf("on stdout: %s", out.String())
	}
	return e.String(), code
}

func TestRemovingAMachine(t *testing.T) {
	y := newYard(t)
	y.add("win-2", "windows", "1", "", "shop", "2", "", "y", "2")
	y.rights = []view.Runner{{Machine: "win-2/wsl", Allow: []view.Allow{{Project: "chat", Until: time.Now().Add(time.Hour)}}}}
	y.jobs = []view.Job{{ID: "j7", Name: "build", Project: "shop", Machine: "win-2/wsl", Phase: view.PhaseRunning}, {ID: "j8", Machine: "pc"}}
	errs, code := y.remove("win-2")
	see(t, errs, "The key of win-2 is forgotten, and all its connections are cut.", "chat may no longer use win-2/wsl.", "win-2 stays in the configuration, closed, because jobs have a seat there:", "  j7 build of shop on win-2/wsl", "type dmc agent remove win-2 again")
	unseen(t, errs, "j8")
	if code != codeAway || y.happened() != "unpin, take win-2/wsl from chat: true" || y.file("win-2.toml") == "" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
	y.jobs, y.rights = nil, nil
	errs, code = y.remove("win-2")
	see(t, errs, "win-2 is removed.", `on win-2, in cmd: "%LocalAppData%\dmc-agent\dmc-agent.exe" uninstall`, "Host win-2", "ssh-keygen -R win-2")
	if code != codeOK || y.happened() != "unpin, restart, unpin" || y.file("win-2.toml") != "" || len(y.marks()) > 0 {
		t.Errorf("exit code %d, %s, marks %q", code, y.happened(), y.marks())
	}
	errs, code = y.remove("win-2")
	see(t, errs, `there is no machine "win-2"`)
	if code != codeWrong {
		t.Errorf("exit code %d", code)
	}
}

// What a key with a forced command gets is a gateway, and an older dmc says something else.
func TestWhoMayNot(t *testing.T) {
	y := newYard(t)
	for _, says := range []string{"", "{\"t\":\"bye\",\"b\":{\"reason\":\"the first line is no hello\"}}\n", "Welcome to linux-1\n"} {
		openSite = func(context.Context, conf.Link) (io.ReadWriteCloser, error) {
			ours, theirs := net.Pipe()
			go func() { defer theirs.Close(); bufio.NewReader(theirs).ReadString('\n'); io.WriteString(theirs, says) }()
			return ours, nil
		}
		out, errs, code := y.add("win-2", windowsJobs...)
		see(t, errs, "is one for CI or for an agent, which may not do this")
		unseen(t, errs, "What system")
		if code != codeAway || out != "" || y.happened() != "" {
			t.Errorf("exit code %d, %s, %s", code, out, y.happened())
		}
	}
}

func TestTheWordsBehindAgent(t *testing.T) {
	t.Setenv("DMC_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
	for _, c := range []struct {
		args string
		code int
		want string
	}{
		{"agent add --help", 0, "Usage: dmc agent add [flags] <name>"},
		{"agent remove --help", 0, "Usage: dmc agent remove"},
		{"agent --help", 0, "dmc agent line <kind>"},
		{"agent add", 2, "agent add: <name> is missing: dmc agent add <name>"},
		{"agent line solaris", 2, "is not a kind of computer"},
		{"agent line linux", 2, "none.toml"},
		{"agent dance", 2, "there is no dmc agent dance"},
	} {
		out, errs, code := main(strings.Fields(c.args)...)
		if code != c.code || !strings.Contains(out+errs, c.want) {
			t.Errorf("%s: exit code %d\n%s%s", c.args, code, out, errs)
		}
	}
}

func TestTheirHelpFitsIntoAWindow(t *testing.T) {
	for _, c := range agentCommands {
		out, _, code := main(append(strings.Fields(c.name), "--help")...)
		if code != codeOK || strings.Count(out, "\n") > 30 {
			t.Errorf("%s: exit code %d\n%s", c.name, code, out)
		}
		for line := range strings.Lines(out) {
			if len(line) > 81 {
				t.Errorf("%s: too wide: %q", c.name, line)
			}
		}
	}
}

func TestOnlyAPublicKeyIsOpened(t *testing.T) {
	dir := t.TempDir()
	good := newPublicKey(t)
	for name, text := range map[string]string{"a.pub": good + " me\n", "b.pub": "ssh-rsa " + strings.Fields(good)[1], "c.pub": "some other text of two lines\nand no key\n", "d": good, "e.pub": ""} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if key, err := publicKey(filepath.Join(dir, "a.pub")); err != nil || key != strings.Fields(good)[1] {
		t.Errorf("%q, %v", key, err)
	}
	for name, want := range map[string]string{"b.pub": "is no public SSH key", "c.pub": "is no public SSH key", "e.pub": "is no public SSH key", "d": "is not opened"} {
		if _, err := publicKey(filepath.Join(dir, name)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if os.Symlink(filepath.Join(dir, "d"), filepath.Join(dir, "f.pub")) == nil { // Windows may not allow it
		if _, err := publicKey(filepath.Join(dir, "f.pub")); err == nil || !strings.Contains(err.Error(), "is not opened") {
			t.Errorf("a link to another file: %v", err)
		}
	}
}

// The printed part is read back by the real ssh.
func TestTheEntryForSSH(t *testing.T) {
	path, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("there is no ssh here")
	}
	paths := []string{path}
	if system := filepath.Join(os.Getenv("SystemRoot"), "System32", "OpenSSH", "ssh.exe"); system != path {
		if _, err := os.Stat(system); err == nil {
			paths = append(paths, system)
		}
	}
	home := filepath.Join(t.TempDir(), "Anna B")
	for _, ssh := range paths {
		for _, c := range []struct {
			e                entry
			user, proxy, key string
		}{
			{entry{alias: "win-2", machine: "win-2", user: "anna", program: "/opt/dmc", key: filepath.Join(home, ".ssh", "id_ed25519.pub"), home: home}, "anna", "/opt/dmc connect win-2", "~/.ssh/id_ed25519"},
			{entry{alias: "win-2", machine: "win-2", user: "Anna B", program: "/opt/with space/dmc", key: filepath.Join(home, "my keys", "k.pub"), home: home}, "Anna B", `"/opt/with space/dmc" connect win-2`, "~/my keys/k"},
			{entry{alias: "work", machine: "win-2", user: `SHOP\anna`, program: "/opt/dmc", key: filepath.Join(home, "k.pub"), home: home}, `SHOP\anna`, "/opt/dmc connect win-2", "~/k"},
		} {
			text, err := c.e.text()
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(t.TempDir(), "config")
			if err := os.WriteFile(file, []byte(text+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(ssh, "-G", "-F", file, c.e.alias)
			said, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%s: %v\n%s\n%s", ssh, err, said, text)
			}
			got := map[string]string{}
			for line := range strings.Lines(string(said)) {
				k, v, _ := strings.Cut(strings.TrimSpace(line), " ")
				got[k] = v
			}
			// ssh -G shows %h as it is written.
			if proxy := strings.ReplaceAll(got["proxycommand"], "%h", c.e.alias); got["user"] != c.user || proxy != c.proxy || got["identityfile"] != c.key || got["hostkeyalias"] != c.e.alias || got["identitiesonly"] != "yes" || got["serveraliveinterval"] != "30" || got["forwardagent"] != "no" {
				t.Errorf("%s reads user %q, proxycommand %q, identityfile %q, hostkeyalias %q\n%s", ssh, got["user"], got["proxycommand"], got["identityfile"], got["hostkeyalias"], text)
			}
			if !hasEntry(c.e.alias, string(said)) {
				t.Errorf("%s: the entry is not found again", c.e.alias)
			}
		}
		empty := filepath.Join(t.TempDir(), "none")
		os.WriteFile(empty, nil, 0o600)
		if said, err := exec.Command(ssh, "-G", "-F", empty, "win-2").Output(); err != nil || hasEntry("win-2", string(said)) {
			t.Errorf("without an entry: %v", err)
		}
	}
	for _, user := range []string{"100%", `a"b`, "${HOME}", "a\nb"} {
		if text, err := (entry{alias: "win-2", machine: "win-2", user: user, program: "/opt/dmc"}).text(); err == nil {
			t.Errorf("%q becomes\n%s", user, text)
		}
	}
}
