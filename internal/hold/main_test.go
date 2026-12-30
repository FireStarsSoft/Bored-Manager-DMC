package hold

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	mathrand "math/rand/v2"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The program of the tests is also dmc-agent, and every command that the tests let it hold: "in <folder of the test> <word> ...".
func TestMain(m *testing.M) {
	if len(os.Args) > 3 && os.Args[1] == "in" {
		// Not os.Exit: with -race that waits for a second when the exit code is 0, and what this program has left undone goes on in the meantime.
		syscall.Exit(actAs(os.Args[2], os.Args[3], os.Args[4:]))
	}
	os.Exit(m.Run())
}

// setup is what a test decides for the programs that it starts, in a file of its folder.
type setup struct {
	Times Times
	Agent int
	Full  string // while this file is there, the disk is full
	Firm  bool   // the system does not suspend
	Names string // a file with the names of programs that seem to be in the tree
	Blind string // while this file is there, the system does not say what is in the tree
	Bare  bool   // the system gives no tree at all
	Slow  time.Duration
	Stuck bool // from the start of the command on its record cannot be written, until somebody removes stuck
	Tough bool // the system ends nothing of the command, by asking or by force, while the file tough is there
}

// stuck is a folder in the way of the next record.
const stuck = fileJob + ".tmp"

func actAs(base, word string, args []string) int {
	var s setup
	b, err := os.ReadFile(filepath.Join(base, "setup.json"))
	if err == nil {
		err = json.Unmarshal(b, &s)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 90
	}
	o := options(base, s)
	mounted = func(folder string) (string, error) {
		for { // the temporary files take as long to go as a test wants
			if _, err := os.Stat(filepath.Join(base, "stuck")); err != nil {
				return mountedIn(folder)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	hangs := func(path string) { // while the file is there, no file answers that has its text in its path
		for {
			b, err := os.ReadFile(filepath.Join(base, "hangs"))
			if err != nil || !strings.Contains(filepath.ToSlash(path), string(b)) {
				return
			}
			os.WriteFile(filepath.Join(base, "waits"), nil, 0o600)
			time.Sleep(5 * time.Millisecond)
		}
	}
	writes = hangs
	readFile = func(path string) ([]byte, error) { hangs(path); return os.ReadFile(path) }
	openFile = func(path string) (*os.File, error) { hangs(path); return os.Open(path) }
	switch word {
	case "job":
		err = Job(o, os.Stdin, os.Stdout)
	case "hold":
		o.test = func(h *holder) { replace(h, base, s) }
		err = Hold(o, args[0])
	default:
		return command(word, args)
	}
	if err != nil {
		os.WriteFile(filepath.Join(base, word+"-said"), []byte(err.Error()), 0o600)
		return 91
	}
	return 0
}

func options(base string, s setup) Options {
	self, err := os.Executable()
	if err != nil {
		panic(err)
	}
	return Options{Home: base, Config: filepath.Join(base, "agent.toml"), Self: []string{self, "in", base}, Agent: s.Agent, Version: "0.0-test", Times: s.Times, Look: looking(base)}
}

// replace puts what a computer cannot be made to do into the holder.
func replace(h *holder, base string, s setup) {
	os.WriteFile(filepath.Join(base, h.rec.Name.String()+".pid"), []byte(strconv.Itoa(os.Getpid())), 0o600)
	write := h.write
	h.write = func(f *os.File, b []byte) (int, error) {
		if _, err := os.Stat(s.Full); s.Full != "" && err == nil {
			return 0, &os.PathError{Op: "write", Path: f.Name(), Err: noSpace}
		}
		time.Sleep(s.Slow)
		return write(f, b)
	}
	sync := h.sync
	h.sync = func(f *os.File) error { // while a file with its name is there, this one does not get to the disk
		for name := "no-" + filepath.Base(f.Name()); ; time.Sleep(5 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(base, name)); err != nil {
				return sync(f)
			}
			os.WriteFile(filepath.Join(base, name+"-waits"), nil, 0o600)
		}
	}
	grow := h.grow
	h.grow = func(name string) (tree, error) {
		if s.Stuck {
			os.Mkdir(filepath.Join(h.dir, stuck), 0o700)
		}
		if s.Bare {
			return nil, errors.New("there is no tree")
		}
		t, err := grow(name)
		if t == nil {
			return nil, err
		}
		return &altered{t, s, filepath.Join(base, "tough")}, err
	}
}

type altered struct {
	tree
	s     setup
	tough string
}

func (a *altered) lasts() bool {
	_, err := os.Stat(a.tough)
	return a.s.Tough && err == nil
}

func (a *altered) ask() error {
	if a.lasts() {
		return nil
	}
	return a.tree.ask()
}

func (a *altered) kill() {
	for a.lasts() {
		time.Sleep(5 * time.Millisecond)
	}
	a.tree.kill()
}

func (a *altered) freeze(on bool) error {
	if a.s.Firm {
		return fmt.Errorf("%w: it was refused", errFirm)
	}
	if late := a.s.Names + "-late"; on {
		os.Rename(late, a.s.Names) // a program that starts while nobody looks
	}
	return a.tree.freeze(on)
}

func (a *altered) probe() error {
	if a.s.Firm {
		return fmt.Errorf("%w: it was refused", errFirm)
	}
	return a.tree.probe()
}

func (a *altered) names() ([]string, error) {
	if _, err := os.Stat(a.s.Blind); err == nil {
		return nil, errors.New("who knows")
	}
	b, _ := os.ReadFile(a.s.Names)
	names, err := a.tree.names()
	return append(names, strings.Fields(string(b))...), err
}

// command is what a job does.
func command(word string, args []string) int {
	add := func(file, text string) {
		f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(92)
		}
		f.WriteString(text)
		f.Close()
	}
	self := os.Args[0]
	switch word {
	case "exit": // code, and where to write that it ran
		if len(args) > 1 {
			add(args[1], "ran\n")
		}
		n, _ := strconv.ParseUint(args[0], 0, 32)
		return int(uint32(n))
	case "echo": // stdin comes back, and stderr has another text of its own
		done := make(chan struct{})
		go func() {
			for i := range 20000 {
				fmt.Fprintf(os.Stderr, "line %d of stderr\n", i)
			}
			close(done)
		}()
		io.Copy(os.Stdout, os.Stdin)
		<-done
		if len(args) > 1 {
			long, _ := time.ParseDuration(args[1])
			time.Sleep(long)
		}
		n, _ := strconv.Atoi(args[0])
		return n
	case "args":
		json.NewEncoder(os.Stdout).Encode(args)
	case "env":
		dir, _ := os.Getwd()
		fmt.Printf("%s\n%s\n", dir, os.Getenv(args[0]))
	case "litter": // leaves temporary files behind, and says where
		dir := os.Getenv(args[0])
		if os.WriteFile(filepath.Join(dir, "left"), nil, 0o400) != nil || os.MkdirAll(filepath.Join(dir, "a", "b"), 0o700) != nil {
			return 95
		}
		fmt.Print(dir)
	case "gate": // leaves a temporary file, and ends when it may: where to write that it ran, and what has to be there first
		if os.WriteFile(filepath.Join(os.Getenv("TMPDIR"), "left"), nil, 0o600) != nil {
			return 95
		}
		fmt.Print("all of it")
		add(args[0]+".pid", strconv.Itoa(os.Getpid()))
		add(args[0], "ran\n")
		for {
			if _, err := os.Stat(args[1]); err == nil {
				return 7
			}
			time.Sleep(5 * time.Millisecond)
		}
	case "tick", "deaf": // works and says so, until it is ended
		if word == "deaf" {
			signal.Ignore(os.Interrupt)
			c := make(chan os.Signal, 9)
			signal.Notify(c, os.Interrupt)
		}
		add(args[0], fmt.Sprintf("pid %d\n", os.Getpid()))
		for {
			for end := time.Now().Add(10 * time.Millisecond); time.Now().Before(end); {
			}
			add(args[0], ".")
			fmt.Print("tick ")
			time.Sleep(10 * time.Millisecond)
		}
	case "clean": // cleans up when it is asked to end: a file, the exit code, and how long it takes
		c := make(chan os.Signal, 1)
		signal.Notify(c, os.Interrupt)
		fmt.Print("ready ")
		add(args[0], "ready\n")
		<-c
		if len(args) > 2 {
			long, _ := time.ParseDuration(args[2])
			time.Sleep(long)
		}
		fmt.Print("cleaned")
		add(args[0], "cleaned\n")
		n, _ := strconv.Atoi(args[1])
		return n
	case "leave": // something stays behind
		c := exec.Command(self, os.Args[1], os.Args[2], "tick", args[0])
		apart(c)
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		if c.Start() != nil {
			return 93
		}
		for {
			if b, _ := os.ReadFile(args[0]); bytes.Count(b, []byte(".")) > 2 {
				return 6
			}
			time.Sleep(5 * time.Millisecond)
		}
	case "brood": // new processes all the time, and always some that are just beginning: more at once only use up a small computer
		room := make(chan struct{}, 16)
		for {
			room <- struct{}{}
			go func() {
				exec.Command(self, os.Args[1], os.Args[2], "exit", "0", args[0]).Run()
				<-room
			}()
			time.Sleep(2 * time.Millisecond)
		}
	case "grow":
		return growing()
	case "lines": // how many, and how long each is if not short
		n, _ := strconv.Atoi(args[0])
		long := ""
		if len(args) > 1 {
			most, _ := strconv.Atoi(args[1])
			long = " " + strings.Repeat("x", most)
		}
		for i := range n {
			fmt.Printf("line %d%s\n", i, long)
			time.Sleep(time.Millisecond)
		}
		return 7
	default:
		return 94
	}
	return 0
}

// place is one other computer, with all of its times short.
type place struct {
	t    *testing.T
	base string
	s    setup

	mu    sync.Mutex
	lines []*wireTap
	dead  bool     // nobody can connect
	shell []string // starts dmc-agent job there, for a test that needs one
}

func newPlace(t *testing.T, change func(*setup)) *place {
	t.Helper()
	able(t)
	base, err := os.MkdirTemp("", "dmc-test-")
	if err != nil {
		t.Fatal(err)
	}
	p := &place{t: t, base: base}
	p.s = setup{Agent: os.Getpid(), Full: p.path("full"), Names: p.path("names"), Blind: p.path("blind"), Times: DefaultTimes()}
	p.s.Times.Beat, p.s.Times.Silence, p.s.Times.First = 200*time.Millisecond, 3*time.Second, 20*time.Second
	p.s.Times.Again = []time.Duration{10 * time.Millisecond, 50 * time.Millisecond}
	p.s.Times.Grace, p.s.Times.Look, p.s.Times.Inside, p.s.Times.Room = 2*time.Second, 50*time.Millisecond, 200*time.Millisecond, 50*time.Millisecond
	p.s.Times.Sure = 200 * time.Millisecond
	if change != nil {
		change(&p.s)
	}
	b, _ := json.Marshal(p.s)
	p.file("setup.json", string(b))
	t.Cleanup(p.clean)
	return p
}

func (p *place) path(name string) string { return filepath.Join(p.base, name) }

func (p *place) file(name, text string) {
	p.t.Helper()
	err := os.WriteFile(p.path(name), []byte(text), 0o600)
	for range 20 { // Windows: somebody else can have it open for a moment
		if err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
		err = os.WriteFile(p.path(name), []byte(text), 0o600)
	}
	if err != nil {
		p.t.Fatal(err)
	}
}

func (p *place) read(name string) string {
	b, _ := os.ReadFile(p.path(name))
	return string(b)
}

// clean ends the holders that this test has started, each by its process, and with it goes what they hold.
func (p *place) clean() {
	pids, _ := filepath.Glob(p.path("*.pid"))
	for _, f := range pids {
		if pid, err := strconv.Atoi(p.read(filepath.Base(f))); err == nil && isHolder(pid, p.base) {
			if h, err := os.FindProcess(pid); err == nil {
				h.Kill()
			}
		}
	}
	var err error
	for range 100 {
		if err = os.RemoveAll(p.base); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	p.t.Error("left behind: ", err)
}

// do is the command line of something that command does.
func (p *place) do(args ...string) []string {
	self, _ := os.Executable()
	return append([]string{self, "in", p.base}, args...)
}

// wireTap is a dmc-agent job in place of ssh, that can be cut and silenced.
type wireTap struct {
	c    *exec.Cmd
	in   io.WriteCloser
	out  io.ReadCloser
	mute chan struct{}
	gone chan struct{}
	once sync.Once
	hush sync.Once

	mu  sync.Mutex
	cut int // after so many bytes from there it is cut; 0: never
}

// fromOutside makes the command for what a test itself starts. It is not where this program is just then: that can be the folder of a command of another test, see
// dial in job.go, and on Windows nobody can remove a folder in which somebody is.
func fromOutside(args []string) *exec.Cmd {
	c := exec.Command(args[0], args[1:]...)
	c.Dir = os.TempDir()
	return c
}

func (p *place) dial(ctx context.Context) (io.ReadWriteCloser, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	self, _ := os.Executable()
	args := []string{"in", p.base, "job"}
	if p.dead {
		args = []string{"in", p.base, "exit", "3"}
	}
	args = append(append(p.shell[:len(p.shell):len(p.shell)], self), args...)
	w := &wireTap{c: fromOutside(args), mute: make(chan struct{}), gone: make(chan struct{})}
	w.c.Env = append(os.Environ(), "DMC_TEST_THERE=yes")
	var err error
	if w.in, err = w.c.StdinPipe(); err != nil {
		return nil, err
	}
	if w.out, err = w.c.StdoutPipe(); err != nil {
		return nil, err
	}
	if err := w.c.Start(); err != nil {
		return nil, err
	}
	p.lines = append(p.lines, w)
	return w, nil
}

func (w *wireTap) Read(b []byte) (int, error) {
	n, err := w.out.Read(b)
	select {
	case <-w.mute:
		<-w.gone
		return 0, io.EOF
	default:
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cut > 0 {
		if w.cut -= n; w.cut <= 0 {
			w.c.Process.Kill()
			return 0, io.EOF // what was on its way is lost
		}
	}
	return n, err
}

func (w *wireTap) Write(b []byte) (int, error) {
	select {
	case <-w.mute:
		return len(b), nil
	default:
		return w.in.Write(b)
	}
}

func (w *wireTap) Close() error {
	w.once.Do(func() {
		close(w.gone)
		w.in.Close()
		time.AfterFunc(time.Second, func() { w.c.Process.Kill() })
		w.c.Wait()
	})
	return nil
}

// kill is the death of ssh. silence is a cable that somebody has pulled out.
func (w *wireTap) kill()    { w.c.Process.Kill() }
func (w *wireTap) silence() { w.hush.Do(func() { close(w.mute) }) }

// talk is a connection by hand, for what a Call does not do.
func (p *place) talk(q any) *line {
	p.t.Helper()
	l := p.greeted()
	if err := writeLine(l.c, q); err != nil {
		p.t.Fatal(err)
	}
	return l
}

// greeted is a connection over which nothing was asked yet.
func (p *place) greeted() *line {
	p.t.Helper()
	c, err := p.dial(context.Background())
	if err != nil {
		p.t.Fatal(err)
	}
	l := newLine(c, 10*time.Second)
	p.t.Cleanup(l.close)
	if _, err := greeting(l.r); err != nil {
		p.t.Fatal(err)
	}
	return l
}

// hears waits for the next State.
func hears(t *testing.T, l *line) (s State) {
	t.Helper()
	for {
		kind, data, err := l.get()
		if err != nil {
			t.Fatal(err)
		}
		if kind == toldKind {
			if err := json.Unmarshal(data, &s); err != nil {
				t.Fatal(err)
			}
			return s
		}
	}
}

func (p *place) record(q Request) string {
	return filepath.Join(p.base, "dmc-jobs", ".dmc", q.String())
}

func (p *place) last() *wireTap {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.lines) == 0 {
		return nil
	}
	return p.lines[len(p.lines)-1]
}

func (p *place) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.lines)
}

func (p *place) reachable(yes bool) {
	p.mu.Lock()
	p.dead = !yes
	p.mu.Unlock()
}

// caller is one dmc run --there.
type caller struct {
	*Call
	t        *testing.T
	out, err safe
	notes    safe
}

type safe struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safe) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(b)
}

func (s *safe) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func newRequest(args []string) Request {
	return Request{Name: Name{Project: "test", Job: "j" + strconv.Itoa(1e8+mathrand.IntN(9e8))}, Key: rand.Text(), Machine: "win-2", Args: args}
}

func (p *place) call(q Request, in io.Reader) *caller {
	if in == nil {
		in = strings.NewReader("")
	}
	return p.begin(Start, Asked{Request: q, Dial: p.dial, In: in})
}

func (p *place) begin(start func(Asked) *Call, a Asked) *caller {
	c := &caller{t: p.t}
	a.Times, a.Out, a.Err, a.Note = p.s.Times, &c.out, &c.err, func(s string) { fmt.Fprintln(&c.notes, s) }
	c.Call = start(a)
	p.t.Cleanup(c.Leave)
	return c
}

func (c *caller) ends(what string, exit int64) End {
	c.t.Helper()
	select {
	case e := <-c.end:
		if e.What != what || e.Exit != exit {
			c.t.Fatalf("got %+v, want %s with exit code %d\nstderr: %.500s\nnotes: %s", e, what, exit, c.err.String(), c.notes.String())
		}
		return e
	case <-time.After(40 * time.Second):
		c.t.Fatalf("it does not end\nstdout: %.500s\nnotes: %s", c.out.String(), c.notes.String())
	}
	return End{}
}

// explains adds to a failure of the test what the caller was told, and what more says.
func (c *caller) explains(more func() string) {
	c.t.Cleanup(func() {
		if c.t.Failed() {
			c.t.Logf("%s\nnotes: %s", more(), c.notes.String())
		}
	})
}

// fares tells for a failure how a command of the word tick stands, whose dots are in file. One that is there and prints nothing is suspended, gets
// no time or waits because nobody takes its output, whatever its record says. The exit code of one that has ended says who has ended it: 1 is a
// kill from outside, 92 is no file for its dots.
func (p *place) fares(q Request, dir, file string, c *caller) string {
	var pid int
	fmt.Sscanf(p.read(file), "pid %d", &pid)
	r, err := readRecord(dir)
	n := p.dots(file)
	time.Sleep(300 * time.Millisecond)
	text := fmt.Sprintf("the record says %q since %v (%v), its holder is there: %v, the command is there: %v, %d dots and then %d",
		r.State, r.Since, err, isHolder(p.pid(q), p.base), isHolder(pid, p.base), n, p.dots(file))
	select {
	case e := <-c.end:
		text += fmt.Sprintf(", the caller has heard the end %+v", e)
	default:
	}
	return text + fmt.Sprintf("\nstderr: %.500s", c.err.String())
}

// calm is what the caller was told, without the words about a line in trouble: on a slow computer they can come at any time.
func (c *caller) calm() string {
	var rest strings.Builder
	for l := range strings.Lines(c.notes.String()) {
		if !trouble.MatchString(l) {
			rest.WriteString(l)
		}
	}
	return rest.String()
}

var trouble = regexp.MustCompile(`^((the line is down: )?(nothing came for \d+ s|the connection was cut)|` +
	`(j\d+ (may run|goes on over) there\. )?Trying again|the line is up again)\n$`)

func until(t *testing.T, what string, is func() bool) {
	t.Helper()
	within(t, 20*time.Second, what, is)
}

func within(t *testing.T, most time.Duration, what string, is func() bool) {
	t.Helper()
	for end := time.Now().Add(most); !is(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("waited for nothing: ", what)
		}
	}
}

func (p *place) dots(file string) int { return strings.Count(p.read(file), ".") }

func (p *place) state(q Request) string {
	r, err := readRecord(p.record(q))
	if errors.Is(err, os.ErrNotExist) {
		return "none"
	}
	return r.State
}

// gone tells whether only the name and the key are left.
func (p *place) gone(q Request) bool {
	for _, name := range []string{fileOut, fileErr, fileSocket} {
		if _, err := os.Lstat(filepath.Join(p.record(q), name)); err == nil {
			return false
		}
	}
	return p.state(q) == wasTaken
}

// still is a tree without a process.
type still struct{}

func (still) start(*exec.Cmd) error    { return nil }
func (still) ask() error               { return nil }
func (still) strays() []int            { return nil }
func (still) kill()                    {}
func (still) freeze(bool) error        { return nil }
func (still) probe() error             { return nil }
func (still) names() ([]string, error) { return nil, nil }
func (still) close()                   {}

func (p *place) pid(q Request) int {
	pid, _ := strconv.Atoi(p.read(q.String() + ".pid"))
	return pid
}

var noSpace = func() error {
	if os.PathSeparator == '\\' {
		return syscall.Errno(112) // ERROR_DISK_FULL
	}
	return syscall.Errno(28) // ENOSPC
}()
