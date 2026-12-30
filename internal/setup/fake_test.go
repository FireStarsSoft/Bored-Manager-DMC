package setup

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/far"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// bench is a computer as far as a folder can be one. Its system only writes down what it is told, and what stands for the agent is a
// goroutine that writes the status.
type bench struct {
	*testing.T
	dir, home string
	files     host.Files
	root      string // of the system
	who       string // this account, without the computer
	answers   []string
	terminal  bool
	refuse    string
	place     error

	turn    sync.Mutex // is held while event works: this program and the unit of an update speak at the same time
	mu      sync.Mutex
	said    []string
	runs    []string // commands that only ask or that belong to the user
	shows   []string // commands in the terminal
	gets    []string
	waits   *Waits                                                // nil: short ones
	event   func(line string, command bool)                       // is called with all that is said, and with each command before it runs, one after the other. It says and runs nothing itself
	reply   func(line string) (out string, err error, known bool) // what the system of a test says; nil: as usual
	shown   func(line string) error                               // what a command in the terminal does
	stop    func()                                                // ends the agent; nil: it does not run
	began   int                                                   // how often it was started
	force   bool                                                  // it is ended as Windows ends a program, so its status stays
	keeps   string                                                // why no agent is connected just now, whatever its version; empty: nothing keeps it out
	apart   sync.WaitGroup                                        // the programs of begin
	carried int                                                   // SSH connections through the agent
	mute    int                                                   // the start with this number makes an agent that has no connection yet, and says nothing of it
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newBench(t *testing.T) *bench {
	t.Helper()
	b := &bench{T: t, dir: t.TempDir(), terminal: true}
	b.home, b.root = filepath.Join(b.dir, "home"), filepath.Join(b.dir, "root")
	for _, dir := range []string{b.home, b.root, filepath.Join(b.dir, "bin"), filepath.Join(b.dir, "down")} {
		must(t, os.MkdirAll(dir, 0o700))
	}
	t.Setenv("PATH", filepath.Join(b.dir, "bin"))
	t.Setenv("LocalAppData", b.dir)
	t.Setenv("HOME", b.home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(b.home, ".config"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(b.dir, "run"))
	t.Setenv("ProgramFiles", filepath.Join(b.dir, "programs"))
	var err error
	b.files, err = host.UserFiles()
	must(t, err)
	if !strings.HasPrefix(b.files.Config, b.dir) || !strings.HasPrefix(b.files.Status, b.dir) || !strings.HasPrefix(b.files.Key, b.dir) {
		t.Fatalf("these are real files: %+v", b.files)
	}
	u, err := user.Current()
	must(t, err)
	b.who = u.Username[strings.LastIndexByte(u.Username, '\\')+1:]
	b.prepare()
	t.Cleanup(b.kill)
	return b
}

// livesIn gives the user a home folder with another name, and what lies beside it on Windows. It comes before all else.
func (b *bench) livesIn(name string) {
	b.Helper()
	b.home = filepath.Join(b.dir, name)
	must(b.T, os.MkdirAll(b.home, 0o700))
	b.Setenv("LocalAppData", filepath.Join(b.dir, "data "+name))
	b.Setenv("HOME", b.home)
	b.Setenv("XDG_CONFIG_HOME", filepath.Join(b.home, ".config"))
	var err error
	b.files, err = host.UserFiles()
	must(b.T, err)
}

// program makes the file that somebody has downloaded. What stands in it says how the agent works that is made of it.
func (b *bench) program(text string) string {
	path := filepath.Join(b.dir, "down", "dmc-agent")
	must(b.T, os.WriteFile(path, []byte(text), 0o700))
	return path
}

const (
	goodAgent  = "good" // it connects as soon as it has joined
	otherAgent = "good, and newer"
	lostAgent  = "lost" // it runs, and never connects
	deadAgent  = "dead" // it does not even run
	endsAgent  = "ends" // it says its version, and as an agent it does not run
)

// ofVersion is such a program that says its version, and versionOf reads what the file of one says.
func ofVersion(kind, version string) string { return kind + ", version " + version }

// A whole program is a copy of this test, perhaps with something at its end. Its version is short, and another one for another file: the status
// has it in it, and is written many times in a second.
func versionOf(text string) (kind, version string) {
	if len(text) > 1<<20 {
		h := sha256.Sum256([]byte(text))
		return "whole", "0.0.0-" + hex.EncodeToString(h[:4])
	}
	kind, version, ok := strings.Cut(text, ", version ")
	if !ok {
		version = text
	}
	return kind, version
}

// says is what a program prints that is started with the word version.
func (b *bench) says(path string) (string, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	kind, version := versionOf(string(text))
	proto, system := 1, runtime.GOOS+"/"+runtime.GOARCH
	switch kind {
	case deadAgent:
		return "", errors.New("exit status 1")
	case "of tomorrow":
		proto = 9
	case "of another system":
		system = "plan9/mips"
	case "no agent":
		return "BusyBox v1.36.1", nil
	}
	return fmt.Sprintf("dmc-agent %s, protocol %d, %s\n", version, proto, system), nil
}

// begin starts a program that changes that of the agent, and does not end with it. On Linux a unit does that.
func (b *bench) begin(program string, args ...string) (ended func() error, err error) {
	if len(args) != 3 || args[0] != SwapWord {
		b.Errorf("it starts %s %q", program, args)
		return nil, errors.New("unknown")
	}
	o := b.optionsOf(program)
	o.Terminal = false
	code := make(chan int, 1)
	b.apart.Go(func() { code <- Swap(context.Background(), o, conf.Program{Version: args[1], SHA256: args[2]}) })
	return func() error {
		if n := <-code; n != OK {
			return fmt.Errorf("exit status %d", n)
		}
		return nil
	}, nil
}

func (b *bench) options() Options { return b.optionsOf(b.program(goodAgent)) }

// optionsOf are those of an install that is started with this program.
func (b *bench) optionsOf(self string) Options {
	waits := Waits{Start: 2 * time.Second, Door: 700 * time.Millisecond, Server: time.Second}
	if b.waits != nil {
		waits = *b.waits
	}
	return Options{
		Self: self, Files: b.files, Home: b.home, Terminal: b.terminal,
		Place: func() (func(), error) { return func() {}, b.place },
		Times: host.Times{Door: far.Times{Dial: 3 * time.Second, Ping: time.Second, Silent: 3 * time.Second, Stuck: 3 * time.Second}},
		Waits: waits,
		Say:   b.say,
		Ask: func(_ context.Context, question string) string {
			answer := "\n"
			if len(b.answers) > 0 {
				answer, b.answers = b.answers[0], b.answers[1:]
			}
			b.say(question + answer)
			return strings.ToLower(strings.TrimSpace(answer))
		},
		System: System{Refuse: func() string { return b.refuse }, Run: b.run, Show: b.show, Get: b.get, Start: b.begin, Root: b.root},
	}
}

// happens tells event of something. A test may end the goroutine in it.
func (b *bench) happens(line string, command bool) {
	b.turn.Lock()
	defer b.turn.Unlock()
	if b.event != nil {
		b.event(line, command)
	}
}

func (b *bench) say(line string) {
	b.happens(line, false)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.said = append(b.said, strings.TrimRight(line, "\n"))
}

func (b *bench) text() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Join(b.said, "\n") + "\n"
}

// has makes sure that each of these was said.
func (b *bench) has(want ...string) {
	b.Helper()
	for _, w := range want {
		if text := b.text(); !strings.Contains(text, w) {
			b.Errorf("it does not say %q:\n%s", w, text)
		}
	}
}

func (b *bench) hasNot(want ...string) {
	b.Helper()
	for _, w := range want {
		if text := b.text(); strings.Contains(text, w) {
			b.Errorf("it says %q:\n%s", w, text)
		}
	}
}

func (b *bench) forget() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.said, b.runs, b.shows, b.gets = nil, nil, nil, nil
}

func (b *bench) get(_ context.Context, url string) (io.ReadCloser, error) {
	b.mu.Lock()
	b.gets = append(b.gets, url)
	b.mu.Unlock()
	return RealSystem().Get(b.Context(), url) // the tests name only their own server
}

func (b *bench) show(_ context.Context, name string, args ...string) error {
	line := strings.Join(append([]string{name}, args...), " ")
	b.mu.Lock()
	b.shows = append(b.shows, line)
	b.mu.Unlock()
	if b.shown == nil {
		return nil
	}
	return b.shown(line)
}

func (b *bench) run(ctx context.Context, name string, args ...string) (string, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	b.happens(line, true)
	if err := ctx.Err(); err != nil { // as exec does it: the command does not even start
		return "", err
	}
	b.mu.Lock()
	b.runs = append(b.runs, line)
	b.mu.Unlock()
	if b.reply != nil {
		if out, err, known := b.reply(line); known {
			return out, err
		}
	}
	if slices.Equal(args, []string{"version"}) {
		return b.says(name)
	}
	return b.system(ctx, name, args...)
}

// began and ended are what the service or the task does with the agent.
func (b *bench) start() {
	b.kill()
	text, err := os.ReadFile(b.target())
	b.mu.Lock()
	b.began++
	nth := b.began
	b.mu.Unlock()
	kind, version := versionOf(string(text))
	if err != nil || kind == deadAgent || kind == endsAgent {
		return
	}
	config, status := b.config(), b.files.Status // it keeps them, whatever another shell of the user has later
	over, ended := make(chan struct{}), make(chan struct{})
	b.mu.Lock()
	b.stop = func() { close(over); <-ended }
	b.mu.Unlock()
	go func() {
		defer close(ended)
		up := time.Time{}
		as := ""
		for {
			now := time.Now()
			c, _ := conf.WatchOwnAgent(config)
			s := host.Status{Format: host.StatusFormat, At: now, Version: version, State: host.New, Since: now, Jobs: []host.Job{}}
			if c != nil && c.HasJoined() {
				s.Machine, s.Address, s.State, s.Why = c.Machine, c.Address, host.Lost, "nobody answers"
				if as != c.Machine+c.Joined {
					as, up = c.Machine+c.Joined, now
				}
				if s.Since = up; kind != lostAgent {
					s.State, s.Why, s.ControllerVersion, s.ControllerProto = host.Up, "", "0.0.2", 1
				}
				b.mu.Lock()
				if b.keeps != "" && (s.State == host.Up || !strings.HasPrefix(b.keeps, "the door says")) { // else it does not come so far
					s.State, s.Why = host.Lost, b.keeps
				}
				s.Carried = b.carried
				if b.mute == nth {
					s.State, s.Why = host.Lost, ""
				}
				b.mu.Unlock()
			}
			j, _ := json.Marshal(s)
			os.MkdirAll(filepath.Dir(status), 0o700)
			if os.WriteFile(status+".half", j, 0o600) == nil {
				os.Rename(status+".half", status)
			}
			select {
			case <-over:
				if !b.force {
					os.Remove(status)
				}
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
}

// isKept says from now on why no agent is connected.
func (b *bench) isKept(why string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.keeps = why
}

func (b *bench) kill() {
	b.mu.Lock()
	stop := b.stop
	b.stop = nil
	b.mu.Unlock()
	if stop != nil {
		stop()
	}
}

func (b *bench) works() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stop != nil
}

func (b *bench) target() string {
	return (&setup{Options: Options{Files: b.files, Home: b.home}}).target()
}

func (b *bench) own() *conf.OwnAgent {
	b.Helper()
	c, err := conf.LoadOwnAgent(b.files.Config)
	must(b.T, err)
	return c
}

// snapshot is all that is in the folders of the user, without what changes by itself.
func (b *bench) snapshot() (all []string) {
	b.Helper()
	filepath.WalkDir(b.dir, func(path string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(b.dir, path)
		if err != nil || strings.HasPrefix(rel, "down") || strings.Contains(rel, "status.json") || rel == "run" || strings.HasPrefix(rel, filepath.Join("run", "")) {
			return nil
		}
		text := rel
		if !d.IsDir() {
			c, _ := os.ReadFile(path)
			if path == b.files.Key { // what differs is printed, and no key is, also none of a test
				c = fmt.Appendf(nil, "%x", sha256.Sum256(c))
			}
			text += fmt.Sprintf(" %q", c)
		}
		all = append(all, text)
		return nil
	})
	return all
}

func (b *bench) same(before []string) {
	b.Helper()
	if after := b.snapshot(); !slices.Equal(before, after) {
		b.Errorf("the computer has changed.\nbefore:\n%s\nafter:\n%s", strings.Join(before, "\n"), strings.Join(after, "\n"))
	}
}

// changes are the commands that change something.
func (b *bench) changes() (list []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, line := range b.runs {
		if !slices.ContainsFunc(asking, func(a string) bool { return strings.Contains(line, a) }) {
			list = append(list, line)
		}
	}
	return append(append(list, b.shows...), b.gets...)
}

// ---- a door ----

type fakeDoor struct {
	*testing.T
	key     pin.Key
	address string
	mu      sync.Mutex
	secret  string
	machine string
	used    bool
	refuses string // what it says to join
	silent  bool   // it takes the code, and the connection breaks before it says so
	away    bool   // the controller
	joins   int
	keys    []pin.Fingerprint
	close   func() // nothing answers at its address any more
}

func newDoor(t *testing.T) *fakeDoor {
	t.Helper()
	k, err := pin.NewKey()
	must(t, err)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	t.Cleanup(func() { l.Close() })
	d := &fakeDoor{T: t, key: k, address: l.Addr().String(), close: func() { l.Close() }}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go d.serve(c)
		}
	}()
	return d
}

func (d *fakeDoor) serve(c net.Conn) {
	defer c.Close()
	conn, who, err := d.key.Accept(context.Background(), c, nil, true)
	if err != nil {
		return
	}
	var ask wire.DoorAsk
	line, _ := bufio.NewReader(conn).ReadBytes('\n')
	if json.Unmarshal(line, &ask) != nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	say := func(a any) { json.NewEncoder(conn).Encode(a); conn.CloseWrite() }
	switch {
	case ask.Want != wire.WantCheck && ask.Want != wire.WantJoin:
		say(wire.DoorAnswer{Why: "not here"})
	case ask.Secret != d.secret:
		say(wire.DoorAnswer{Why: "this code is not valid"})
	case d.used && ask.Want == wire.WantCheck:
		say(wire.DoorAnswer{Why: "this code was used", Used: d.machine})
	case d.used:
		say(wire.DoorAnswer{Why: "this code was used"})
	case ask.Want == wire.WantCheck:
		say(wire.DoorCheck{DoorAnswer: wire.DoorAnswer{OK: true, Machine: d.machine}, LeftS: 660, Version: "9.9.9", Now: time.Now(), Controller: !d.away})
	case d.refuses != "":
		say(wire.DoorAnswer{Why: d.refuses})
	default:
		if d.used, d.joins, d.keys = true, d.joins+1, append(d.keys, who); d.silent {
			return
		}
		say(wire.DoorAnswer{OK: true, Machine: d.machine})
	}
}

// code opens a new one.
func (d *fakeDoor) code(machine string) *pin.Join {
	d.Helper()
	j, err := pin.NewJoin(d.address, d.key.Fingerprint())
	must(d.T, err)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.secret, d.machine, d.used = j.Secret.Text(), machine, false
	return &j
}

// ---- an SSH server, as far as somebody only says hello to it ----

func sshServer(t *testing.T) (port int64, conns chan net.Conn) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	t.Cleanup(func() { l.Close() })
	conns = make(chan net.Conn, 100)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			io.WriteString(c, "SSH-2.0-test\r\n")
			conns <- c
		}
	}()
	return int64(l.Addr().(*net.TCPAddr).Port), conns
}

// publicKey makes one that nobody has the other half of.
func publicKey(t *testing.T, fill byte) PublicKey {
	t.Helper()
	var b []byte
	for _, word := range []string{"ssh-ed25519", strings.Repeat(string(rune('a'+fill)), 32)} {
		b = binary.BigEndian.AppendUint32(b, uint32(len(word)))
		b = append(b, word...)
	}
	k, err := ReadKey(base64.StdEncoding.EncodeToString(b))
	must(t, err)
	return k
}

// sleeper starts a copy of this test that only waits.
func (b *bench) sleeper(program string, args ...string) *exec.Cmd {
	b.Helper()
	c := exec.Command(program, args...)
	c.Env = append(os.Environ(), "DMC_TEST_SLEEP=1")
	must(b.T, c.Start())
	b.Cleanup(func() { c.Process.Kill(); c.Wait() })
	return c
}

func onWindows() bool { return runtime.GOOS == "windows" }

func closedPort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	l.Close()
	return l.Addr().String()
}

func dial(t *testing.T, port int64) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	must(t, err)
	return c
}

func now() string { return time.Now().Format(time.RFC3339Nano) }
