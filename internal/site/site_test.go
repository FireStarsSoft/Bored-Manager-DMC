package site

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/door"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/far"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

const main = `
[node.linux-1]
id      = "m3"
kind    = "linux"
reserve = { cpu = 2, ram = 2 }

[runner.linux-1]
node   = "linux-1"
labels = ["linux", "x64"]
ssh    = "linux-1"
`

// place is the machine of a controller: a folder, a service that only reads the configuration, and a real door.
type place struct {
	*testing.T
	*Site
	dir      string
	running  *conf.Machines // nil: the controller does not run
	restarts int
	refuses  func(m *conf.Machines) bool // it does not start with this
	starts   func()                      // before each start
	foreign  bool                        // it is not run by the service
	other    bool                        // it goes on with the configuration from before: its service names another file
	seen     []string                    // the files in machines.d at each start
	paused   map[string]time.Time        // machines; zero: without an end
	mute     bool                        // it takes no pause
	pauses   []string                    // what was asked for
	old      bool                        // it knows nothing of marks
	later    func()                      // before its next answer, once
	settled  []string                    // the files that were written, in this order
	broken   []error                     // what the next restarts say after their work
	dumb     int                         // so many looks get no answer
	slow     func(m *conf.Machines) bool // it starts with this, and does not say anything in time
	jobs     []view.Job                  // those with a seat: without the machine of one it does not start
}

func newPlace(t *testing.T) *place {
	dir, err := os.MkdirTemp("", "dmc-site-") // shorter than t.TempDir: the path of a socket has little room
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	p := &place{T: t, dir: dir, paused: map[string]time.Time{}}
	p.Site = &Site{
		Config: filepath.Join(dir, "machines.toml"), Door: filepath.Join(dir, "door.toml"), Agents: filepath.Join(dir, "agents"),
		Socket: filepath.Join(dir, "run", door.SocketName), Service: p, Back: time.Second,
	}
	p.put("machines.toml", main)
	p.put("door.toml", "listen = \"192.0.2.10:7443\"\n")
	p.put("agents/agent-linux", "the agent for linux")
	p.put("agents/agent-windows.exe", "the agent for windows")
	if p.running, err = conf.LoadMachines(p.Config); err != nil {
		t.Fatal(err)
	}
	return p
}

func (p *place) put(name, text string) {
	p.Helper()
	path := filepath.Join(p.dir, name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o600)); err != nil {
		p.Fatal(err)
	}
}

// files are those of the folder, with their texts, without the two that belong to no machine.
func (p *place) files() map[string]string {
	p.Helper()
	list, _ := os.ReadDir(filepath.Join(p.dir, "machines.d"))
	files := map[string]string{}
	for _, e := range list {
		if e.Name() == lockName || e.Name() == lastName {
			continue
		}
		b, err := os.ReadFile(filepath.Join(p.dir, "machines.d", e.Name()))
		if err != nil {
			p.Fatal(err)
		}
		files[e.Name()] = string(b)
	}
	return files
}

func (p *place) Runs(context.Context) error {
	if p.foreign || p.running == nil {
		return errors.New("the controller does not run as the user service")
	}
	return nil
}

func (p *place) Restart(ctx context.Context) (said error) {
	if err := ctx.Err(); err != nil { // like a program that is started with it
		return err
	}
	p.restarts++
	if len(p.broken) > 0 {
		var err error
		if err, p.broken = p.broken[0], p.broken[1:]; err != nil {
			defer func() { said = err }()
		}
		if err == errNothing {
			return err
		}
	}
	if p.other {
		return nil
	}
	p.running = nil
	if p.starts != nil {
		p.starts()
	}
	p.seen = append(p.seen, strings.Join(slices.Sorted(func(yield func(string) bool) {
		for name := range p.files() {
			if !yield(name) {
				return
			}
		}
	}), " "))
	m, err := conf.LoadMachines(p.Config)
	if err != nil || p.refuses != nil && p.refuses(m) || seated(m, &view.Answer{Running: p.jobs}) != nil {
		return nil // systemd does not say it
	}
	p.running = m
	maps.DeleteFunc(p.paused, func(name string, _ time.Time) bool { return m.Tree(name) == nil }) // like the real one
	return nil
}

// errNothing is a restart that has done nothing at all.
var errNothing = errors.New("no way to systemd")

func (p *place) Pause(ctx context.Context, machine string, left time.Duration) error {
	p.pauses = append(p.pauses, fmt.Sprintf("%s %s", machine, left.Round(time.Minute)))
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case p.mute || p.running == nil:
		return errors.New("no answer")
	case p.running.Tree(machine) == nil:
		return errors.New("it is not configured")
	}
	if p.paused[machine] = (time.Time{}); left > 0 {
		p.paused[machine] = time.Now().Add(left)
	}
	return nil
}

func (p *place) Look(ctx context.Context) (*view.Answer, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.dumb > 0 {
		p.dumb--
		return nil, context.DeadlineExceeded
	}
	if p.running == nil || p.slow != nil && p.slow(p.running) {
		return nil, errors.New("the controller does not run here")
	}
	if later := p.later; later != nil {
		p.later = nil
		later()
	}
	a := &view.Answer{Running: p.jobs, Controller: view.Controller{Machine: p.running.Here}}
	untested, err := conf.Untested(p.Config) // the real one does that at each tick
	if err != nil {
		return nil, err
	}
	for _, m := range p.running.Sched.Machines {
		until, paused := p.paused[m.Name]
		v := view.Machine{Name: m.Name, Parent: m.Parent, Paused: paused, PausedUntil: until, Untested: !p.old && slices.Contains(untested, m.Name) && p.running.Sched.TakesJobs(m.Name)}
		v.Open = !v.Paused && !v.Untested
		a.Machines = append(a.Machines, v)
	}
	for _, r := range p.running.Sched.Runners {
		a.Runners = append(a.Runners, view.Runner{Name: r.Name, Machine: r.Machine, Labels: r.Labels, SSH: r.SSH})
	}
	return a, nil
}

// machine is what the controller says of one.
func (p *place) machine(name string) view.Machine {
	p.Helper()
	a, err := p.Look(context.Background())
	if err != nil {
		p.Fatal(err)
	}
	m := machine(a, name)
	if m == nil {
		p.Fatalf("there is no %s", name)
	}
	return *m
}

// join is another computer that uses the line with this code.
func (p *place) join(code string) error {
	p.Helper()
	j, err := pin.ReadJoin(code)
	if err != nil {
		p.Fatal(err)
	}
	key, err := pin.NewKey()
	if err != nil {
		p.Fatal(err)
	}
	_, err = far.Way{Address: j.Address, Doors: []pin.Fingerprint{j.Door}, Key: key, Times: far.DefaultTimes()}.Join(context.Background(), j.Secret, "anna")
	return err
}

// notes writes down which files change from now on, and in which order.
func (p *place) notes() {
	before, real := p.files(), settle
	p.Cleanup(func() { settle = real })
	settle = func(folder string) error {
		now := p.files()
		for name, text := range now {
			if before[name] != text {
				p.settled = append(p.settled, name)
			}
		}
		before = now
		return real(folder)
	}
}

// door starts a real one, and returns its address.
func (p *place) door() (address string) {
	p.Helper()
	owner, err := link.Listen(p.Socket)
	if err != nil {
		p.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		p.Fatal(err)
	}
	p.put("door.toml", "listen = \""+l.Addr().String()+"\"\n")
	d, err := door.New(door.Options{
		Folder: filepath.Join(p.dir, "door"), Socket: filepath.Join(p.dir, "run", "control.sock"), Owner: owner, Address: l.Addr().String(),
		Version: "9.9.9", Limits: door.DefaultLimits(), Log: func(string) {}, Listen: func() (net.Listener, error) { return l, nil },
	})
	if err != nil {
		p.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { d.Serve(ctx); close(ended) }()
	p.Cleanup(func() { stop(); <-ended })
	return l.Addr().String()
}

// ask is one line there and back, as over ssh.
func (p *place) ask(q Ask) Answer {
	p.Helper()
	b, err := json.Marshal(q)
	if err != nil {
		p.Fatal(err)
	}
	var out bytes.Buffer
	if err := p.Serve(context.Background(), bytes.NewReader(append(b, '\n')), &out); err != nil {
		p.Fatal(err)
	}
	var a Answer
	if err := json.Unmarshal(out.Bytes(), &a); err != nil || a.There != Format || strings.Count(out.String(), "\n") != 1 {
		p.Fatalf("%v: %s", err, out.String())
	}
	return a
}

func (p *place) ok(q Ask) Answer {
	p.Helper()
	a := p.ask(q)
	if !a.OK {
		p.Fatalf("%s: %s", q.Want, a.Why)
	}
	return a
}

func (p *place) refused(q Ask, parts ...string) {
	p.Helper()
	a := p.ask(q)
	for _, part := range parts {
		if a.OK || !strings.Contains(a.Why, part) {
			p.Errorf("%s: %q is missing in %q", q.Want, part, a.Why)
		}
	}
}

// tested is what the PC wants after a test of all that the controller has now.
func (p *place) tested(name string, since time.Time) Ask {
	p.Helper()
	a, err := p.Look(context.Background())
	if err != nil {
		p.Fatal(err)
	}
	return Ask{Want: Open, Machine: name, Tested: true, Since: since, Ways: Ways(a, name)}
}

func planned(name, kind string, jobs bool) *conf.Plan {
	p := conf.Propose(name, kind)
	p.ID, p.InnerID, p.Jobs = "m4", "m5", jobs
	if jobs {
		p.Projects = []string{"shop"}
	}
	return &p
}

func TestANewMachine(t *testing.T) {
	p := newPlace(t)
	p.ok(Ask{Want: Put, New: true, Machine: "win-2", Plan: planned("win-2", "windows", true)})
	files := p.files()
	if len(files) != 2 || files[".win-2.add"] != "{}\n" || !strings.Contains(files["win-2.toml"], "[runner.win-2]") || p.restarts != 1 || p.running.Tree("win-2") == nil {
		t.Errorf("%d restarts, files %q", p.restarts, files)
	}
	p.refused(Ask{Want: Put, Machine: "win-2", Plan: planned("win-2", "windows", true)}, "has the runner win-2 already")
	p.refused(Ask{Want: Put, Machine: "win-2", Plan: planned("win-2", "windows", false)}, "is there already")
	p.refused(Ask{Want: Put, New: true, Machine: "win-3", Plan: planned("win-2", "windows", true)}, "the plan of the machine is missing")
	// Its ID is taken.
	p.refused(Ask{Want: Put, New: true, Machine: "win-3", Plan: planned("win-3", "windows", true)}, `"m4" is the ID of win-2`, "nothing was changed")
	if p.restarts != 1 || len(p.files()) != 2 {
		t.Errorf("something was changed: %d restarts, %q", p.restarts, p.files())
	}
}

// Whatever the change was: when the controller does not come back with it, there is the file from before, byte by byte, and the controller
// was started with that.
func TestAControllerThatDoesNotComeBack(t *testing.T) {
	p := newPlace(t)
	p.put("machines.d/linux-9.toml", "[node.linux-9]\nid = \"m9\"\nkind = \"linux\"\nreserve = { cpu = 1, ram = 1 }\n\n[runner.linux-9]\nnode = \"linux-9\"\nlabels = [\"linux\"]\n")
	p.put("machines.d/linux-8.toml", "# only looked at\n[node.linux-8]\nkind = \"linux\"\nreserve = { cpu = 1, ram = 1 }\n")
	p.Restart(context.Background())
	p.door()
	before := p.files()
	for _, c := range []struct {
		ask  Ask
		says string
		bad  func(m *conf.Machines) bool
	}{
		{Ask{Want: Put, New: true, Machine: "win-2", Plan: planned("win-2", "windows", true)}, "the controller did not come back. win-2 was taken out again and the controller runs as before",
			func(m *conf.Machines) bool { return m.Tree("win-2") != nil }},
		{Ask{Want: Put, Machine: "linux-8", Plan: planned("linux-8", "linux", true)}, "linux-8 is only measured, as before and the controller runs as before",
			func(m *conf.Machines) bool { return m.Files["linux-8"] != "" }},
		{Ask{Want: Docker, Machine: "linux-9"}, "the file of linux-9 from before is back",
			func(m *conf.Machines) bool {
				return slices.Contains(m.Sched.Runners[len(m.Sched.Runners)-1].Labels, "docker")
			}},
		{Ask{Want: Remove, Machine: "linux-9"}, "the file of linux-9 is back", func(m *conf.Machines) bool { return m.Tree("linux-9") == nil }},
	} {
		p.refuses, p.restarts = c.bad, 0
		p.refused(c.ask, c.says)
		if c.ask.Want == Remove && p.marked("linux-9") == nil {
			t.Error("nobody knows what has come of it, so it stays closed")
		}
		os.Remove(p.path(".linux-9.add"))
		if after := p.files(); len(after) != len(before) || after["linux-9.toml"] != before["linux-9.toml"] || after["linux-8.toml"] != before["linux-8.toml"] {
			t.Errorf("%s: the files are %q", c.ask.Want, after)
		}
		if p.restarts != 2 || p.running == nil {
			t.Errorf("%s: %d restarts, runs %v", c.ask.Want, p.restarts, p.running != nil)
		}
	}
	p.refuses = func(*conf.Machines) bool { return true }
	p.refused(Ask{Want: Remove, Machine: "linux-9"}, "with the files from before it does not answer either", "journalctl")
	if len(p.files()) != 3 || p.marked("linux-9") == nil {
		t.Errorf("the files are %q", p.files())
	}
}

func TestNothingIsWrittenWithoutTheService(t *testing.T) {
	p := newPlace(t)
	p.foreign = true
	p.refused(Ask{Want: Put, New: true, Machine: "win-2", Plan: planned("win-2", "windows", true)}, "does not run as the user service", "nothing was changed")
	if len(p.files()) != 0 || p.restarts != 0 {
		t.Errorf("%d restarts, %q", p.restarts, p.files())
	}
}

// A half-written file and a mark begin with a dot, and a controller that starts beside them does not care.
func TestTheNamesInTheFolder(t *testing.T) {
	p := newPlace(t)
	p.ok(Ask{Want: Put, New: true, Machine: "win-2", Plan: planned("win-2", "windows", true)})
	if len(p.seen) != 1 || p.seen[0] != ".win-2.add win-2.toml" {
		t.Errorf("the controller started beside %q", p.seen)
	}
	if name := halfName("win-2.toml"); name[0] != '.' {
		t.Errorf("a file that is being written is called %q", name)
	}
	p.refused(Ask{Want: Open}, "the name of the machine is missing")
}

func TestRunnersForAMachineThatWasOnlyMeasured(t *testing.T) {
	p := newPlace(t)
	const mine = "# by hand\n[node.win-2]\nid = \"m7\"\nkind = \"windows\"\nreserve = { cpu = 1, ram = 5, commit = 5 }"
	p.put("machines.d/others.toml", mine)
	p.Restart(context.Background())
	p.ok(Ask{Want: Put, Machine: "win-2", Plan: planned("win-2", "windows", true)})
	if f := p.files(); len(f) != 2 || f[".win-2.add"] == "" || !strings.HasPrefix(f["others.toml"], mine+"\n[runner.win-2]\n") {
		t.Errorf("%q", f)
	}
	// One in machines.toml gets a file with its runner alone.
	p.put("machines.toml", main+"\n[node.linux-2]\nkind = \"linux\"\nreserve = { cpu = 2, ram = 2 }\n")
	p.Restart(context.Background())
	p.ok(Ask{Want: Put, Machine: "linux-2", Plan: planned("linux-2", "linux", true)})
	if f := p.files()["linux-2.toml"]; !strings.HasPrefix(f, "[runner.linux-2]\n") {
		t.Errorf("%q", f)
	}
	p.refused(Ask{Want: Remove, Machine: "linux-2"}, "stands in machines.toml", "with [runner.linux-2] in machines.d/linux-2.toml")
}

func TestTheLabelDocker(t *testing.T) {
	p := newPlace(t)
	p.ok(Ask{Want: Put, New: true, Machine: "linux-2", Plan: planned("linux-2", "linux", true)})
	if strings.Contains(p.files()["linux-2.toml"], "docker") {
		t.Error("the first file has the label already")
	}
	p.ok(Ask{Want: Docker, Machine: "linux-2"})
	if !strings.Contains(p.files()["linux-2.toml"], `labels    = ["linux", "x64", "remote", "docker"]`) || p.restarts != 2 {
		t.Errorf("%d restarts\n%s", p.restarts, p.files()["linux-2.toml"])
	}
	p.ok(Ask{Want: Docker, Machine: "linux-2"}) // again
	if p.restarts != 2 {
		t.Error("the controller restarts for nothing")
	}
	p.refused(Ask{Want: Docker, Machine: "linux-1"}, "dmc does not change machines.toml", `Write "docker" into the labels of [runner.linux-1] in machines.toml`)
	p.refused(Ask{Want: Docker, Machine: "linux-7"}, "linux-7 is not there any more")
	p.put("machines.d/linux-7.toml", "[node.linux-7]\nkind = \"linux\"\nreserve = { cpu = 2, ram = 2 }\n")
	p.Restart(context.Background())
	p.refused(Ask{Want: Docker, Machine: "linux-7"}, "has no runner")
	// Of two runners the one gets it through which the machine is tested.
	p.put("machines.d/linux-7.toml", "[node.linux-7]\nkind = \"linux\"\nreserve = { cpu = 2, ram = 2 }\n[runner.typed]\nnode = \"linux-7\"\nlabels = [\"linux\"]\n[runner.z]\nnode = \"linux-7\"\nlabels = [\"x64\"]\nssh = \"linux-7\"\n")
	p.Restart(context.Background())
	p.ok(Ask{Want: Docker, Machine: "linux-7"})
	if text := p.files()["linux-7.toml"]; !strings.Contains(text, `["x64", "docker"]`) {
		t.Errorf("%s", text)
	}
}

func TestRemoving(t *testing.T) {
	p := newPlace(t)
	p.door()
	win := planned("win-2", "windows", true)
	win.WSL = true
	p.ok(Ask{Want: Put, New: true, Machine: "win-2", Plan: win})
	p.ok(Ask{Want: Remove, Machine: "win-2"})
	if len(p.files()) != 0 || p.running.Tree("win-2") != nil {
		t.Errorf("%q", p.files())
	}
	p.ok(Ask{Want: Remove, Machine: "win-2"}) // again
	p.refused(Ask{Want: Remove, Machine: "linux-1"}, "stands in machines.toml, which dmc does not change")
	two := "[node.a]\nkind = \"linux\"\nreserve = { cpu = 1, ram = 1 }\n[node.b]\nkind = \"linux\"\nreserve = { cpu = 1, ram = 1 }\n"
	p.put("machines.d/two.toml", two)
	p.refused(Ask{Want: Remove, Machine: "a"}, "machines.d/two.toml also has b")
	if p.files()["two.toml"] != two || p.restarts != 2 {
		t.Errorf("%d restarts, %q", p.restarts, p.files())
	}
}

func TestWhatIsKnown(t *testing.T) {
	p := newPlace(t)
	p.refused(Ask{Want: Look, Machine: "win-2"}, "the door does not run on the controller")
	p.door()
	k := p.ok(Ask{Want: Look, Machine: "win-2"}).Look
	if k.There || k.Next != [2]string{"m4", "m5"} || k.Machine != "win-2" || k.Door != nil {
		t.Errorf("a new one: %+v", k)
	}
	win := planned("win-2", "windows", true)
	win.WSL = true
	p.ok(Ask{Want: Put, New: true, Machine: "win-2", Plan: win})
	k = p.ok(Ask{Want: Look, Machine: "m4"}).Look // by its ID
	if !k.There || k.Machine != "win-2" || k.Kind != "windows" || k.File != "machines.d/win-2.toml" || len(k.Tree) != 2 || len(k.Runners) != 2 || !k.Marked || k.Well {
		t.Errorf("one that is there: %+v", k)
	}
	if k = p.ok(Ask{Want: Look, Machine: "win-2/wsl"}).Look; k.Inside != "win-2" {
		t.Errorf("one inside another: %+v", k)
	}
	p.ok(p.tested("win-2", time.Time{}))
	if k = p.ok(Ask{Want: Look, Machine: "win-2"}).Look; k.Marked {
		t.Error("the mark is still there")
	}
	if k = p.ok(Ask{Want: Look, Machine: "linux-1"}).Look; k.File != "machines.toml" || k.Runners[0].File != "machines.toml" {
		t.Errorf("one of the main file: %+v", k)
	}
}

func TestTheProgramOfTheDoor(t *testing.T) {
	p := newPlace(t)
	address := p.door()
	sum := sha256.Sum256([]byte("the agent for windows"))
	want := hex.EncodeToString(sum[:])
	if a := p.ok(Ask{Want: File, Kind: "windows"}); a.Hash != want || a.Address != address || a.Code != "" {
		t.Errorf("the file: %+v", a)
	}
	os.Remove(filepath.Join(p.dir, "agents", "agent-linux"))
	p.refused(Ask{Want: File, Kind: "linux"}, "the door has no agent for linux to give away")
	p.put("agents/agent-linux", "")
	p.refused(Ask{Want: File, Kind: "linux"}, "is empty")
	p.refused(Ask{Want: File, Kind: "wsl-vm"}, "is not a kind")
	p.ok(Ask{Want: Unpin, Machine: "win-2"})
	p.refused(Ask{Want: "dance", Machine: "win-2"}, "does not know what \"dance\" is")
}

// The door is a stand-in here: no agent can carry yet.
func TestWhetherTheSSHServerAnswers(t *testing.T) {
	p := newPlace(t)
	l, err := link.Listen(p.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	says := ""
	asked := make(chan string, 10)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadString('\n')
			asked <- line
			io.WriteString(c, says)
			c.Close()
		}
	}()
	says = "{\"ok\":true}\nhello, this is a banner\r\nSSH-2.0-OpenSSH_9.9\r\n"
	p.ok(Ask{Want: SSHD, Machine: "win-2"})
	if line := <-asked; line != `{"want":"carry","machine":"win-2"}`+"\n" {
		t.Errorf("the door was asked %q", line)
	}
	says = "{\"ok\":true}\nHTTP/1.1 400 Bad Request\r\n"
	p.refused(Ask{Want: SSHD, Machine: "win-2"}, "no ssh server answers on win-2")
	says = "{\"ok\":false,\"why\":\"win-2 says: nothing listens on 127.0.0.1:7422\"}\n"
	p.refused(Ask{Want: SSHD, Machine: "win-2"}, "nothing listens on 127.0.0.1:7422")
	says = ""
	p.refused(Ask{Want: SSHD, Machine: "win-2"}, "the door does not answer")
}

// What comes over stdin is not from dmc.
func TestAnythingElse(t *testing.T) {
	p := newPlace(t)
	for _, text := range []string{"hello\n", strings.Repeat("x", mostLine+1) + "\n"} {
		var out bytes.Buffer
		if err := p.Serve(context.Background(), strings.NewReader(text), &out); err == nil || out.Len() > 0 {
			t.Errorf("%.20q: %v, %q", text, err, out.String())
		}
	}
	if err := p.Serve(context.Background(), strings.NewReader(""), io.Discard); err != nil {
		t.Error(err)
	}
}
