package link

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// The test program is also the stand-in for ssh. Its first arguments say so.
func TestMain(m *testing.M) {
	if what := os.Getenv("LINK_TEST_SSH"); what != "" && len(os.Args) > 1 && os.Args[1] == "-T" {
		asSSH(what)
		os.Exit(0)
	}
	if len(os.Args) > 2 && os.Args[1] == "stand-in" {
		standIn(os.Args[2], os.Args[3:])
		os.Exit(0)
	}
	lastWords = 2 * time.Second // before anything runs: a gateway that nobody waits for any more can still read it
	os.Exit(m.Run())
}

func standIn(what string, args []string) {
	switch what {
	case "echo": // until stdin ends, as ssh does; then a code
		io.Copy(os.Stdout, os.Stdin)
		if len(args) > 0 {
			code, _ := strconv.Atoi(args[0])
			os.Exit(code)
		}
	case "exit": // a code and what to say before it
		fmt.Fprint(os.Stderr, args[1])
		code, _ := strconv.Atoi(args[0])
		os.Exit(code)
	case "helper": // says nothing until stdin ends, and leaves somebody behind who has its stderr
		self, _ := os.Executable()
		cmd := exec.Command(self, "stand-in", "sleep")
		cmd.Stderr = os.Stderr
		cmd.Start()
		io.Copy(io.Discard, os.Stdin)
		os.Exit(7)
	case "sleep":
		time.Sleep(3 * time.Second)
	case "hang": // reads nothing and does not care for the end of stdin
		fmt.Println("here")
		time.Sleep(time.Minute)
	case "greet": // a controller that says hello and then breaks
		bufio.NewReader(os.Stdin).ReadString('\n')
		wire.Write(os.Stdout, wire.KindWelcome, 0, welcome)
		fmt.Fprintln(os.Stderr, "the network is gone")
		os.Exit(255)
	case "deaf": // a gateway that says yes to a key, and from then on reads nothing and does not care for the end of stdin
		bufio.NewReader(os.Stdin).ReadString('\n')
		wire.Write(os.Stdout, wire.KindAnswer, 0, wire.Answer{})
		time.Sleep(time.Minute)
	case "terminal":
		terminal()
	case "lives": // as long as its stdin, and the test sees that; with a word more it goes on for a minute
		lives()
		if len(args) > 0 {
			time.Sleep(time.Minute)
		}
		io.Copy(io.Discard, os.Stdin)
	case "gauge": // the other end of a measurement, behind a shell that talks; with a reason it does not measure
		fmt.Print("Welcome to win-2\n{\"motd\":true}\n")
		if _, err := GaugeHere(context.Background(), os.Stdin, os.Stdout, "9.9.9", strings.Join(args, " ")); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(69)
		}
	case "dmc": // that has an ssh, until it is killed
		self, _ := os.Executable()
		if _, err := ThereWith(context.Background(), "win-2", true, With{SSH: self}); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		time.Sleep(time.Minute)
	}
}

func standInFor(t *testing.T, args ...string) Dialer {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return To(conf.Link{Connect: append([]string{self, "stand-in"}, args...)})
}

// until asks again until it is so. For real processes there is no other clock.
func until(t *testing.T, what string, so func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !so(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not within 20 s: %s", what)
		}
	}
}

func TestProcess(t *testing.T) {
	conn, err := standInFor(t, "echo", "7")(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(conn)
	for range 3 {
		fmt.Fprintln(conn, "a line")
		if got, err := r.ReadString('\n'); got != "a line\n" {
			t.Fatalf("%q, %v", got, err)
		}
	}
	// Close frees a Read that waits.
	read := make(chan error, 1)
	go func() {
		_, err := r.ReadByte()
		read <- err
	}()
	// It ends by itself when its stdin does: one that was killed has no code.
	var e *exited
	if err := conn.Close(); !errors.As(err, &e) || e.code != 7 {
		t.Errorf("Close: %v", err)
	}
	if err := <-read; err == nil {
		t.Error("the Read got something")
	}
}

func TestProcessThatHangs(t *testing.T) {
	conn, err := standInFor(t, "hang")(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bufio.NewReader(conn).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	wrote := make(chan error, 1)
	go func() {
		_, err := conn.Write(make([]byte, 4<<20)) // much more than a pipe holds
		wrote <- err
	}()
	start := time.Now()
	if err := conn.Close(); err != nil {
		t.Errorf("that it was killed is no news: %v", err)
	}
	if took := time.Since(start); took < grace || took > grace+15*time.Second {
		t.Errorf("Close took %s", took)
	}
	if <-wrote == nil {
		t.Error("the Write came to an end without an error")
	}
}

// The limit of a command ends a program while the command itself does so because nothing comes any more. A program that ssh has started may
// still have its stderr then, as with a ProxyJump.
func TestProcessThatTwoClose(t *testing.T) {
	conn, err := standInFor(t, "helper")(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	const callers = 3
	ends := make(chan error, callers)
	for range callers {
		go func() { ends <- conn.Close() }()
	}
	late := time.After(20 * time.Second)
	for i := range callers {
		select {
		case err := <-ends:
			var e *exited
			if !errors.As(err, &e) || e.code != 7 {
				t.Errorf("Close: %v", err)
			}
		case <-late:
			t.Fatalf("%d of %d calls of Close have come back after 20 s", i, callers)
		}
	}
}

func TestHowSSHEnded(t *testing.T) {
	for _, x := range []struct {
		args []string
		exit int
		said string
	}{
		{[]string{"exit", "255", "Warning: a new key\r\nshop@lab-1: Permission denied (publickey).\r\n\r\n"}, 255, "ended with code 255: shop@lab-1: Permission denied (publickey)."},
		{[]string{"exit", "127", "sh: 1: /usr/local/bin/dmc: not found\n"}, 127, "ended with code 127: sh: 1: /usr/local/bin/dmc: not found"},
		{[]string{"exit", "255", ""}, 255, "ended with code 255"},
		{[]string{"exit", "0", "nothing wrong"}, 0, "the connection was cut"},
		{[]string{"greet"}, 255, "the network is gone"},
	} {
		c := Start(t.Context(), standInFor(t, x.args...), hello)
		var s State
		until(t, "the end of the first try", func() bool { s = c.State(); return !s.Next.IsZero() })
		if s.Exit != x.exit || s.Up {
			t.Errorf("%v: %+v", x.args, s)
		}
		contains(t, s.Err, x.said)
		c.Close()
	}
	c := Start(t.Context(), To(conf.Link{Connect: []string{"dmc-test-no-such-program"}}), hello)
	defer c.Close()
	until(t, "the end of the first try", func() bool { return !c.State().Next.IsZero() })
	if s := c.State(); s.Exit != 0 || !errors.Is(s.Err, exec.ErrNotFound) {
		t.Errorf("%+v", s)
	}
}

// The end of stdin is no end of the program: what it still says arrives.
func TestAProgramAfterItsStdin(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p, err := start(self, []string{"stand-in", "echo", "7"})
	if err != nil {
		t.Fatal(err)
	}
	size := 1 << 20
	go func() {
		p.Write(make([]byte, size))
		p.CloseWrite()
	}()
	if b, err := io.ReadAll(p); len(b) != size || err != nil {
		t.Errorf("%d bytes, %v", len(b), err)
	}
	var left interface{ ExitCode() int }
	if err := p.Close(); !errors.As(err, &left) || left.ExitCode() != 7 {
		t.Errorf("%v", err)
	}
}

// As much as a job may have to carry, both ways at once.
func TestEveryByteArrives(t *testing.T) {
	conn, err := standInFor(t, "echo")(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	sent, got := sha256.New(), sha256.New()
	const size = 16<<20 + 7
	wrote := make(chan error, 1)
	go func() {
		_, err := io.CopyN(io.MultiWriter(conn, sent), rand.NewChaCha8([32]byte{1}), size)
		conn.(Half).CloseWrite()
		wrote <- err
	}()
	n, err := io.Copy(got, conn)
	if wrong := <-wrote; n != size || err != nil || wrong != nil || !bytes.Equal(sent.Sum(nil), got.Sum(nil)) {
		t.Errorf("%d bytes of %d, %v, %v", n, size, err, wrong)
	}
}

// Somebody kills the ssh, or it ends by itself, while one side waits for its words and one for its ear.
func TestNothingWaitsForAProgramThatHasGone(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tie := range []bool{false, true} {
		p, err := startAs(exec.Command(self, "stand-in", "hang"), tie)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := bufio.NewReader(p).ReadString('\n'); err != nil {
			t.Fatal(err)
		}
		over := make(chan error, 2)
		go func() { _, err := p.Read(make([]byte, 1)); over <- err }()
		go func() { _, err := p.Write(make([]byte, 4<<20)); over <- err }()
		time.Sleep(100 * time.Millisecond) // both wait by now; if not, the test only shows less
		p.cmd.Process.Kill()
		for range 2 {
			select {
			case err := <-over:
				if err == nil {
					t.Error("it has worked, though nobody is there")
				}
			case <-time.After(20 * time.Second):
				t.Error("somebody still waits after 20 s")
			}
		}
		p.Close()
	}
}

func TestTail(t *testing.T) {
	var said tail
	for i := range 5000 {
		fmt.Fprintf(&said, "line %d\n", i)
	}
	if got := said.last(); got != "line 4999" || len(said.b) > 2<<10 {
		t.Errorf("%q of %d bytes", got, len(said.b))
	}
	if got := new(tail).last(); got != "" {
		t.Errorf("%q", got)
	}
}

func TestSSHArgs(t *testing.T) {
	got, err := sshArgs(conf.Link{Controller: "lab-1", Program: "/usr/local/bin/dmc"}, wire.Gate{Role: wire.Owner})
	want := "-T -o BatchMode=yes -o ConnectTimeout=10 -o ServerAliveInterval=15 -o ServerAliveCountMax=3" +
		" -o ControlMaster=no -o ControlPath=none -o ClearAllForwardings=yes -o ForwardAgent=no -o ForwardX11=no lab-1 /usr/local/bin/dmc gateway"
	if err != nil || strings.Join(got, " ") != want {
		t.Errorf("%v\n%s\nwant\n%s", err, strings.Join(got, " "), want)
	}
	// An agent asks for its role by itself: a key that is not tied to one must not make it the owner.
	for machine, more := range map[string]string{"linux-1": `'linux-1'`, "a b'; $c": `'a b'\''; $c'`} {
		got, err := sshArgs(conf.Link{Controller: "lab-1", Program: "/usr/local/bin/dmc"}, wire.Gate{Role: wire.Agent, Machine: machine})
		if want := want + " --role agent --machine " + more; err != nil || strings.Join(got, " ") != want {
			t.Errorf("%v\n%s\nwant\n%s", err, strings.Join(got, " "), want)
		}
	}
	// The question for the door goes the same way.
	got, err = sshFor(conf.Link{Controller: "lab-1", Program: "/usr/local/bin/dmc"}, "connect", "--pass", quoted("win-2"))
	if want := strings.TrimSuffix(want, "gateway") + "connect --pass 'win-2'"; err != nil || strings.Join(got, " ") != want {
		t.Errorf("%v\n%s\nwant\n%s", err, strings.Join(got, " "), want)
	}
	if _, err := Beside(conf.Link{Program: "/usr/local/bin/dmc"}, "win-2", "connect"); err == nil || !strings.Contains(err.Error(), "client.toml") {
		t.Errorf("without a controller: %v", err)
	}
	for _, l := range []conf.Link{{Program: "/usr/local/bin/dmc"}, {Controller: "-oProxyCommand=x", Program: "/usr/local/bin/dmc"}, {Controller: "lab-1"}} {
		if _, err := To(l)(t.Context()); err == nil || !strings.Contains(err.Error(), "client.toml") {
			t.Errorf("%+v: %v", l, err)
		}
	}
}

func TestThereArgs(t *testing.T) {
	for want, windows := range map[string]bool{
		`linux-1 ~/.local/bin/dmc-agent job`:                   false,
		`linux-1 "%LocalAppData%\dmc-agent\dmc-agent.exe" job`: true,
	} {
		got, err := thereArgs("linux-1", Agent(windows)+" job", nil)
		if text := strings.Join(got, " "); err != nil || !strings.HasSuffix(text, " -o ForwardX11=no "+want) || !strings.HasPrefix(text, "-T -o BatchMode=yes ") {
			t.Errorf("%v, %s", err, text)
		}
	}
	for _, alias := range []string{"", "-oProxyCommand=x"} {
		if _, err := There(alias, false)(t.Context()); err == nil || !strings.Contains(err.Error(), "SSH alias") {
			t.Errorf("%q: %v", alias, err)
		}
	}
}

// All that ssh has said is worth to be shown once, not only its last line.
func TestSaid(t *testing.T) {
	p, err := standInFor(t, "exit", "255", "Host key verification failed.\r\nsecond\n")(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, p)
	if got := Said(p.Close()); got != "Host key verification failed.\r\nsecond" {
		t.Errorf("%q", got)
	}
	if got := Said(errors.New("x")) + Said(nil); got != "x" {
		t.Errorf("%q", got)
	}
}

// shared is a configuration of a user that has everything in it that a connection of dmc must not take over: the two names of one
// machine, each with a key of its own, would share one connection.
const shared = `
Host lab-1 lab-1-agent
	HostName lab.example
	User demo
	LocalForward 18080 localhost:80
	RemoteForward 18081 localhost:81
	DynamicForward 18082
	ExitOnForwardFailure yes
Host *
	ControlMaster auto
	ControlPersist 10m
	ControlPath ~/.ssh/cm-%r@%h:%p
	ForwardAgent yes
	ForwardX11 yes
	BatchMode no
	ConnectTimeout 99
	ServerAliveInterval 0
	ServerAliveCountMax 99
	RequestTTY force
`

// With -G ssh says how it has understood the arguments, and connects to nothing.
func TestSSHUnderstands(t *testing.T) {
	ssh, err := sshPath()
	if err != nil {
		t.Skip(err)
	}
	config := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(config, []byte(shared), 0o600); err != nil {
		t.Fatal(err)
	}
	understood := func(args ...string) []string {
		t.Helper()
		out, err := exec.Command(ssh, append([]string{"-F", config, "-G"}, args...)...).Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.ReplaceAll(strings.ToLower(string(out)), "\r", ""), "\n")
	}
	sharing := func(line string) bool {
		return strings.HasPrefix(line, "controlpath ") && line != "controlpath none"
	}
	if !slices.ContainsFunc(understood("lab-1"), sharing) {
		t.Fatal("ssh does not take the configuration of the test, so the rest would say nothing")
	}
	for _, alias := range []string{"lab-1", "lab-1-agent"} {
		args, err := sshArgs(conf.Link{Controller: alias, Program: "/usr/local/bin/dmc"}, wire.Gate{Role: wire.Agent, Machine: "win-1"})
		if err != nil {
			t.Fatal(err)
		}
		lines := understood(args...)
		for _, want := range []string{"hostname lab.example", "requesttty false", "batchmode yes", "connecttimeout 10", "serveraliveinterval 15", "serveralivecountmax 3",
			"controlmaster false", "clearallforwardings yes", "forwardagent no", "forwardx11 no"} {
			if !slices.Contains(lines, want) {
				t.Errorf("%s: ssh does not say %s", alias, want)
			}
		}
		if slices.ContainsFunc(lines, sharing) {
			t.Errorf("%s: another connection can carry this one", alias)
		}
	}
}

func TestDialAfterTheEnd(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := standInFor(t, "echo")(ctx); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}

// TestCtrlC: a dmc of its own, away from the terminal of whoever runs the tests, gets a Ctrl-C together with everything that belongs
// to its terminal. The connection has to go on.
func TestCtrlC(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, "stand-in", "terminal")
	cmd.SysProcAttr = ownTerminal()
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "the connection goes on" {
		t.Errorf("%v: %s", err, out)
	}
}

// terminal is that dmc. It first makes sure that the Ctrl-C is a real one: a program that was started as usual has to end by it.
func terminal() {
	fail := func(what string, err error) {
		fmt.Println(what, err)
		os.Exit(1)
	}
	time.AfterFunc(30*time.Second, func() { fail("nothing happens", nil) })
	heard := hearCtrlC()
	self, err := os.Executable()
	if err != nil {
		fail("no name", err)
	}
	usual := exec.Command(self, "stand-in", "hang")
	said, _ := usual.StdoutPipe()
	if err := usual.Start(); err != nil {
		fail("cannot start", err)
	}
	bufio.NewReader(said).ReadString('\n') // it runs
	conn, err := To(conf.Link{Connect: []string{self, "stand-in", "echo"}})(context.Background())
	if err != nil {
		fail("cannot connect", err)
	}
	r := bufio.NewReader(conn)
	fmt.Fprintln(conn, "before")
	if _, err := r.ReadString('\n'); err != nil {
		fail("before the Ctrl-C", err)
	}
	if err := sendCtrlC(); err != nil {
		fail("cannot send", err)
	}
	<-heard
	if usual.Wait() == nil {
		fail("the usual program lives on", nil)
	}
	fmt.Fprintln(conn, "after")
	if got, err := r.ReadString('\n'); got != "after\n" {
		fail("the connection has ended:", err)
	}
	if err := conn.Close(); err != nil {
		fail("at the end:", err)
	}
	fmt.Println("the connection goes on")
}
