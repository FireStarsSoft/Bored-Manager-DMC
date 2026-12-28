package e2e

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/host"
	"github.com/FireStarsSoft/DevMachinesController/internal/pin"
)

// What an agent of these tests says in place of doing it to this computer.
const (
	startsSSH  = "stand-agent: the task of the ssh server is started"
	staysAwake = "stand-agent: the computer is kept awake"
	maySleep   = "stand-agent: the computer may sleep"
)

// takesJobs is joined for a computer with an ssh server for jobs, and with drives.
func (c *computer) takesJobs(w *way, address string, port int, drives ...conf.Drive) {
	c.Helper()
	p := int64(port)
	a := conf.OwnAgent{Machine: "linux-1", Address: address, Door: []pin.Fingerprint{w.door}, SSHPort: &p, Drives: drives}
	if err := a.Save(c.file("agent.toml")); err != nil {
		c.Fatal(err)
	}
}

// standing waits until the door can call the agent.
func (d *desk) standing() {
	d.Helper()
	d.until("the agent waits at the door", func() string {
		if m := d.at(); !m.Stands {
			return fmt.Sprintf("%+v", m)
		}
		return ""
	})
}

// echo is an ssh server as far as its first words. Then it says what it hears, and at the end that this was all.
type echo struct {
	port int
	l    net.Listener
}

const greeting, farewell = "SSH-2.0-echo\r\n", "that was all"

func (d *desk) echo(address string) echo {
	d.Helper()
	l, err := net.Listen("tcp", address)
	if err != nil {
		d.Fatal(err)
	}
	d.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				io.WriteString(c, greeting)
				if _, err := io.Copy(struct{ io.Writer }{c}, c); err == nil {
					io.WriteString(c, farewell)
				}
			}()
		}
	}()
	return echo{l.Addr().(*net.TCPAddr).Port, l}
}

// line is a dmc connect that goes on.
type line struct {
	*process
	in  io.WriteCloser
	out *bufio.Reader
}

func (d *desk) line(machine string) line {
	d.Helper()
	p := &process{d: d, ended: make(chan struct{}), cmd: d.command(context.Background(), "none.toml", "connect", "--socket", d.socket, machine)}
	in, err := p.cmd.StdinPipe()
	if err != nil {
		d.Fatal(err)
	}
	out, w := io.Pipe()
	p.cmd.Stdout, p.cmd.Stderr = w, &p.errs
	if err := p.cmd.Start(); err != nil {
		d.Fatal(err)
	}
	go func() {
		p.cmd.Wait()
		w.Close()
		close(p.ended)
	}()
	d.Cleanup(func() { out.Close(); p.kill() })
	return line{p, in, bufio.NewReader(out)}
}

// greeted waits for the first words of the server over there.
func (l line) greeted() line {
	l.d.Helper()
	if got, err := l.out.ReadString('\n'); got != greeting {
		l.d.Fatalf("%q, %v; %s", got, err, l.text())
	}
	return l
}

func (c *computer) carries(n int) {
	c.Helper()
	c.until(fmt.Sprintf("the agent carries %d connections", n), func() string {
		if s := c.status(); s.Carried != n {
			return fmt.Sprintf("%+v", s)
		}
		return ""
	})
}

// dmc connect from end to end, and each part that can be missing.
func TestConnect(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	c := d.computer("far")
	w := d.knows(c.key())
	no := func(what string, code int, why string) {
		t.Helper()
		if out, errs, got := d.run("connect", "--socket", d.socket, "linux-1"); got != code || out != "" || !strings.Contains(errs, why) {
			t.Errorf("%s: code %d, %s%s", what, got, out, errs)
		}
	}
	no("no door", 69, "no door runs here, start dmc door")
	d.standDoor(w, "15m")
	no("no agent", 69, "no agent of linux-1 waits at the door")
	c.joined("linux-1", w.address, w.door)
	p := c.begin("run")
	d.standing()
	no("no port", 3, "linux-1 says: there is no SSH for jobs on this computer")
	if out, _, _ := c.types("", "status"); strings.Contains(out, "through this agent") {
		t.Errorf("status: %s", out)
	}
	ssh := d.echo("127.0.0.1:0")
	c.takesJobs(w, w.address, ssh.port)
	d.until("the agent has read its port", func() string {
		_, errs, code := d.run("connect", "--socket", d.socket, "linux-1") // its stdin is at its end
		if code != 0 {
			return errs
		}
		return ""
	})
	if _, errs, code := d.run("connect", "--socket", d.socket, "linux-9"); code != 3 || !strings.Contains(errs, "no machine with the name linux-9") {
		t.Errorf("another machine: code %d, %s", code, errs)
	}

	// Much, both ways at once, and the last bytes after the end of stdin.
	l := d.line("linux-1").greeted()
	c.carries(1)
	big := make([]byte, 20<<20)
	rand.Read(big)
	go func() { l.in.Write(big); l.in.Close() }()
	got, err := io.ReadAll(l.out)
	if err != nil || !bytes.Equal(got, append(big, farewell...)) || l.code() != 0 || l.text() != "" {
		t.Errorf("%d of %d bytes, %v; %s", len(got), len(big)+len(farewell), err, l.text())
	}
	c.carries(0)
	d.until("the computer was awake, and may sleep", func() string {
		if s := p.text(); strings.Count(s, staysAwake) == 0 || strings.Count(s, staysAwake) != strings.Count(s, maySleep) {
			return s
		}
		return ""
	})

	// Eight, and no more. When one has ended the next one gets its place.
	var lines []line
	for range 8 {
		lines = append(lines, d.line("linux-1").greeted())
	}
	c.carries(8)
	no("the ninth", 75, "linux-1 has 8 connections through the door already")
	if out, _, _ := c.types("", "status"); !strings.Contains(out, "SSH connections through this agent: 8.") || strings.Contains(out, "only measured") {
		t.Errorf("status: %s", out)
	}
	lines[0].kill()
	d.until("there is a place again", func() string {
		_, errs, code := d.run("connect", "--socket", d.socket, "linux-1")
		if code != 0 {
			return errs
		}
		return ""
	})

	// The server ends: so does the line, with the code of a connection that is over. And when the agent is killed they are all over.
	ssh.l.Close()
	no("no server", 69, "linux-1 says: the SSH server for jobs does not answer")
	d.until("it starts the server", func() string {
		if !strings.Contains(p.text(), startsSSH) {
			return p.text()
		}
		return ""
	})
	p.kill()
	for _, l := range lines[1:] {
		l.code()
	}
}

// A server that says much and ends at once, as at the end of a result, while words of ssh are still on their way to it. Real connections take
// back what was sent last when they are closed with something unread in them.
func TestTheEndOfAResult(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	c := d.computer("far")
	w := d.knows(c.key())
	d.standDoor(w, "15m")
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	result := make([]byte, 4<<20)
	rand.Read(result)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				io.WriteString(c, greeting)
				if _, err := c.Read(make([]byte, 1)); err == nil { // not one that only looks whether it is there
					c.Write(result)
					c.(*net.TCPConn).CloseWrite()
					io.Copy(io.Discard, c)
				}
				c.Close()
			}()
		}
	}()
	n := d.lane(w.address)
	c.takesJobs(w, n.l.Addr().String(), l.Addr().(*net.TCPAddr).Port)
	c.begin("run")
	d.standing()
	// So the end is still on its way when the server has ended. With the last one it is for longer than an agent may be silent, unless the
	// system takes all of it into its buffers.
	for _, slow := range []time.Duration{200 * time.Microsecond, 200 * time.Microsecond, 3 * time.Millisecond} {
		n.set(slow, false)
		l := d.line("linux-1").greeted()
		go func() {
			for err := error(nil); err == nil; time.Sleep(time.Millisecond) {
				_, err = l.in.Write([]byte("window"))
			}
		}()
		if got, err := io.ReadAll(l.out); err != nil || !bytes.Equal(got, result) {
			t.Errorf("%d of %d bytes, %v; %s", len(got), len(result), err, l.text())
		}
		if code := l.code(); code != 0 {
			t.Errorf("code %d, %s", code, l.text())
		}
	}
}

// What goes on around a line that is carried: the controller starts again, and the computer gets another port for its server. Only the door
// takes it along, and lets the next one through when it is back.
func TestWhatALineOutlives(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.patient()
	c := d.computer("far")
	w := d.knows(c.key())
	controller := d.controller()
	p := d.standDoor(w, "15m")
	one, two := d.echo("127.0.0.1:0"), d.echo("127.0.0.1:0")
	c.takesJobs(w, w.address, one.port)
	c.begin("run")
	d.measured()
	d.standing()
	l := d.line("linux-1").greeted()
	c.carries(1)
	still := func(what string) {
		t.Helper()
		got := make(chan string, 1)
		go func() {
			io.WriteString(l.in, what+"\n")
			text, err := l.out.ReadString('\n')
			got <- fmt.Sprintf("%s %v", strings.TrimSpace(text), err)
		}()
		select {
		case text := <-got:
			if text != what+" <nil>" {
				t.Fatalf("%s: the line says %q; %s", what, text, l.text())
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("%s: the line says nothing", what)
		}
	}
	still("before all")
	controller.kill()
	still("without a controller")
	d.controller()
	d.again()
	still("with another controller")
	c.takesJobs(w, w.address, two.port)
	one.l.Close() // from now on a new line comes about only at the new port
	d.until("the agent has read the new port", func() string {
		_, errs, code := d.run("connect", "--socket", d.socket, "linux-1")
		if code != 0 {
			return errs
		}
		return ""
	})
	c.carries(1)
	still("with another port")

	p.kill()
	ends, why := 69, "the connection was cut"
	if runtime.GOOS == "linux" {
		ends, why = 0, "" // there the socket of a process that was killed ends as one that was closed
	}
	if code := l.code(); code != ends || !strings.Contains(l.text(), why) {
		t.Errorf("without its door the line ends with code %d, %s", code, l.text())
	}
	c.carries(0)
	d.standDoor(w, "15m")
	d.standing()
	l = d.line("linux-1").greeted()
	c.carries(1)
	still("after all")
}

// An ssh server that is silent closes the computer for jobs, and its numbers go on. A second trouble stands beside it in one sentence.
func TestTheSSHServerIsSilent(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.patient()
	c := d.computer("far")
	w := d.knows(c.key())
	d.controller()
	d.standDoor(w, "15m")
	ssh := d.echo("127.0.0.1:0")
	address := ssh.l.Addr().String()
	drive := conf.Drive{Name: "d", Folder: filepath.Join(d.dir, "jobs")}
	if err := os.Mkdir(drive.Folder, 0o700); err != nil {
		t.Fatal(err)
	}
	c.takesJobs(w, w.address, ssh.port, drive)
	p := c.begin("run")
	d.measured()
	closed := func(what string, want ...string) {
		t.Helper()
		d.until(what, func() string {
			m := d.queue().Machines[0]
			if m.Refused != "" {
				t.Fatalf("the controller refuses: %s", m.Refused)
			}
			why := ""
			if m.Closed != nil {
				why = m.Closed.Why
			}
			for _, part := range want {
				if !strings.Contains(why, part) {
					return why
				}
			}
			if len(want) == 0 && !m.Open {
				return why
			}
			return ""
		})
	}
	const silent = "the SSH server for jobs does not answer"
	closed("it is open")
	ssh.l.Close()
	closed("it is closed", silent)
	d.again() // and still measured
	if s := c.is(host.Up); s.Why != "" {
		t.Errorf("%+v", s)
	}
	if err := os.Remove(drive.Folder); err != nil {
		t.Fatal(err)
	}
	closed("both are said", "none of its drives for jobs is there: d", "; "+silent)
	if err := os.Mkdir(drive.Folder, 0o700); err != nil {
		t.Fatal(err)
	}
	d.echo(address)
	closed("it is open again")
	if s := p.text(); !strings.Contains(s, "the SSH server for jobs answers again") {
		t.Error(s)
	}
}

// ---- with the real ssh ----

// standLinger is a work that nobody waits for, and that does not care for its stdin.
func standLinger([]string) int {
	time.Sleep(10 * time.Minute)
	return 0
}

// standTerminal says whether it has a terminal, and what it gets there.
func standTerminal([]string) int {
	s, err := os.Stdin.Stat()
	fmt.Printf("terminal %v\n", err == nil && s.Mode()&os.ModeCharDevice != 0)
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	fmt.Printf("it gets %q\n", strings.TrimSpace(line))
	return 7
}

// tool finds a program of ssh. That of Windows is taken, and not the one of a shell that has its own.
func tool(name string) (string, error) {
	if runtime.GOOS == "windows" {
		name = filepath.Join(os.Getenv("SystemRoot"), "System32", "OpenSSH", name+".exe")
	}
	return exec.LookPath(name)
}

// server is an sshd of the test alone, with the configuration that the design has for a computer with jobs, and an ssh that knows it.
type server struct {
	*desk
	port   int
	pid    int
	config string // of ssh. The host direct is the server, and linux-1 the same one through the door
}

// sshd starts one. $DMC_TEST_SSHD names the program, with its helpers beside it; on Linux it is also looked for.
func (d *desk) sshd() *server {
	d.Helper()
	program := os.Getenv("DMC_TEST_SSHD")
	if program == "" && runtime.GOOS == "linux" {
		for _, path := range []string{"/usr/sbin/sshd", "/usr/bin/sshd"} {
			if _, err := os.Stat(path); err == nil {
				program = path
			}
		}
	}
	if program == "" {
		d.Skip("DMC_TEST_SSHD names no sshd")
	}
	keygen, err := tool("ssh-keygen")
	if err != nil {
		d.Skip(err)
	}
	dir := filepath.Join(d.dir, "ssh")
	if err := os.Mkdir(dir, 0o700); err != nil {
		d.Fatal(err)
	}
	slash := func(name string) string { return filepath.ToSlash(filepath.Join(dir, name)) }
	public := map[string]string{}
	for _, name := range []string{"host", "user"} {
		if out, err := exec.Command(keygen, "-q", "-t", "ed25519", "-N", "", "-C", "dmc-test", "-f", slash(name)).CombinedOutput(); err != nil {
			d.Fatalf("ssh-keygen: %v: %s", err, out)
		}
		b, err := os.ReadFile(slash(name + ".pub"))
		if err != nil {
			d.Fatal(err)
		}
		public[name] = string(b)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		d.Fatal(err)
	}
	s := &server{desk: d, port: l.Addr().(*net.TCPAddr).Port, config: slash("config")}
	l.Close()
	more := fmt.Sprintf("PerSourcePenalties no\nSubsystem sftp \"%s/sftp-server.exe\"\n", filepath.ToSlash(filepath.Dir(program)))
	if runtime.GOOS == "linux" {
		more = "StrictModes no\nSubsystem sftp internal-sftp\n" // everybody may write into /tmp; and an older sshd does not know the penalties
	}
	d.write("ssh/known_hosts", "test "+public["host"])
	d.write("ssh/authorized_keys", public["user"])
	d.write("ssh/sshd_config", fmt.Sprintf(`Port %d
ListenAddress 127.0.0.1
HostKey "%s"
PidFile none
AuthorizedKeysFile "%s"
AuthenticationMethods publickey
PasswordAuthentication no
AllowTcpForwarding no
AllowAgentForwarding no
LoginGraceTime 20
ClientAliveInterval 15
ClientAliveCountMax 3
%s`, s.port, slash("host"), slash("authorized_keys"), more))
	d.write("ssh/config", fmt.Sprintf(`Host direct
  HostName 127.0.0.1
  Port %d
Host linux-1
  ProxyCommand "%s" connect --socket "%s" %%h
Host *
  User %s
  HostKeyAlias test
  UserKnownHostsFile "%s"
  GlobalKnownHostsFile none
  IdentityFile "%s"
  IdentitiesOnly yes
  BatchMode yes
  ForwardAgent no
  ServerAliveInterval 30
`, s.port, filepath.ToSlash(dmc), filepath.ToSlash(d.socket), account(d.T), slash("known_hosts"), slash("user")))
	for _, name := range []string{"host", "user", "authorized_keys"} {
		onlyMine(d.T, filepath.Join(dir, name))
	}
	p := &process{d: d, ended: make(chan struct{}), cmd: exec.Command(program, "-D", "-e", "-f", slash("sshd_config"))}
	d.watch(p)
	s.pid = p.cmd.Process.Pid
	d.until("the sshd listens", func() string {
		c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", s.port))
		if err != nil {
			return err.Error() + p.text()
		}
		c.Close()
		return ""
	})
	d.Cleanup(func() { // what a session has left would keep the folder
		for pid := range below(d.T, s.pid) {
			if o, err := os.FindProcess(pid); err == nil {
				o.Kill()
			}
		}
	})
	return s
}

// ssh is a program of ssh with the configuration of the test.
func (s *server) ssh(ctx context.Context, name string, args ...string) *exec.Cmd {
	s.Helper()
	path, err := tool(name)
	if err != nil {
		s.Skip(err)
	}
	cmd := exec.CommandContext(ctx, path, append([]string{"-F", s.config}, args...)...)
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

func (s *server) runs(stdin io.Reader, name string, args ...string) (stdout, stderr string, code int) {
	s.Helper()
	ctx, stop := context.WithTimeout(context.Background(), 60*time.Second)
	defer stop()
	cmd := s.ssh(ctx, name, args...)
	var out, errs bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, &out, &errs
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		s.Fatal(err)
	}
	return out.String(), errs.String(), cmd.ProcessState.ExitCode()
}

// far makes an agent before the sshd, over a network that can go silent.
func (s *server) far() (*computer, *lane) {
	s.Helper()
	c := s.computer("far")
	w := s.knows(c.key())
	s.standDoor(w, "15m")
	n := s.lane(w.address)
	c.takesJobs(w, n.l.Addr().String(), s.port)
	c.begin("run")
	s.standing()
	return c, n
}

func TestSSH(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	s := d.sshd()
	c, _ := s.far()
	self := filepath.ToSlash(d.self())
	docker := exec.Command("docker", "version").Run() == nil
	for _, to := range []string{"direct", "linux-1"} {
		t.Run(to, func(t *testing.T) {
			if out, errs, code := s.runs(nil, "ssh", to, "echo hello&& exit 7"); code != 7 || strings.TrimSpace(out) != "hello" {
				t.Fatalf("a command: code %d, %q, %s", code, out, errs)
			}

			// A file there and back, with the old way of scp, its new one and sftp.
			big := make([]byte, 30<<20)
			rand.Read(big)
			d.write("big", string(big))
			path := func(name string) string { return filepath.ToSlash(filepath.Join(d.dir, name)) }
			same := func(what, name string, errs string, code int) {
				t.Helper()
				b, err := os.ReadFile(path(name))
				if err != nil || code != 0 || !bytes.Equal(b, big) {
					t.Errorf("%s: code %d, %v, %d of %d bytes, %s", what, code, err, len(b), len(big), errs)
				}
				os.Remove(path(name))
			}
			_, errs, code := s.runs(nil, "scp", "-q", path("big"), to+":"+path("there"))
			_, more, last := s.runs(nil, "scp", "-q", to+":"+path("there"), path("back"))
			same("scp there", "there", errs, code)
			same("scp back", "back", more, last)
			at := path("there")
			if runtime.GOOS == "windows" {
				at = "/" + at
			}
			_, errs, code = s.runs(strings.NewReader(fmt.Sprintf("put %q %q\nget %q %q\n", path("big"), at, at, path("back"))), "sftp", "-q", "-b", "-", to)
			same("sftp there", "there", errs, code)
			same("sftp back", "back", errs, code)
			t.Run("rsync", func(t *testing.T) {
				if _, err := exec.LookPath("rsync"); err != nil || runtime.GOOS == "windows" {
					t.Skip("no rsync for both sides here")
				}
				out, err := exec.Command("rsync", "-e", "ssh -F "+s.config, path("big"), to+":"+path("there")).CombinedOutput()
				if err != nil {
					t.Error(err)
				}
				same("rsync", "there", string(out), 0)
			})

			// Somebody types when he sees something. The end of stdin would end the terminal at once.
			cmd := s.ssh(t.Context(), "ssh", "-tt", to, self+" stand-terminal")
			in, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			p := d.watch(&process{d: d, ended: make(chan struct{}), cmd: cmd})
			d.until("the terminal is there", func() string {
				if s := p.out.String(); !strings.Contains(s, "terminal true") {
					return fmt.Sprintf("%q %s", s, p.text())
				}
				return ""
			})
			io.WriteString(in, "typed\r")
			ends := 7
			if runtime.GOOS == "windows" {
				ends = 0 // the sshd of Windows does not pass on the code of a program in a terminal
			}
			if code := p.code(); code != ends || !strings.Contains(p.out.String(), `it gets "typed"`) {
				t.Errorf("a terminal: code %d, %q, %s", code, p.out.String(), p.text())
			}
			t.Run("docker", func(t *testing.T) {
				if !docker {
					t.Skip("Docker does not answer")
				}
				r, w := io.Pipe()
				go func() {
					io.WriteString(w, "GET /_ping HTTP/1.1\r\nHost: docker\r\nConnection: close\r\n\r\n")
					time.Sleep(3 * time.Second)
					w.Close()
				}()
				if out, errs, code := s.runs(r, "ssh", to, "docker system dial-stdio"); code != 0 || !strings.HasPrefix(out, "HTTP/1.1 200 OK") || !strings.Contains(out, "\r\nOK") {
					t.Errorf("code %d, %q, %s", code, out, errs)
				}
			})
		})
	}
	var all sync.WaitGroup
	for range 7 { // it is one below the limit: the place of the last one may not be free yet
		all.Go(func() {
			if out, errs, code := s.runs(nil, "ssh", "linux-1", "echo hello"); code != 0 || strings.TrimSpace(out) != "hello" {
				t.Errorf("at once: code %d, %q, %s", code, out, errs)
			}
		})
	}
	all.Wait()
	c.carries(0)
}

// remains is how long something of a session may be there after its ssh has gone, or after the line has gone silent.
const remains = 65 * time.Second

// What is left of a session whose other side is not there any more. A work without a terminal that never looks at its stdin is not among
// these: no sshd ends it, whatever the way to it.
func TestWhatASessionLeaves(t *testing.T) {
	type try struct{ what, to, how string }
	var tries []try
	for _, what := range []string{"terminal", "sftp", "scp", "docker"} {
		for _, to := range []string{"direct", "linux-1"} {
			tries = append(tries, try{what, to, "killed"}, try{what, to, "silent"})
		}
	}
	for _, c := range tries {
		what, how := c.what, c.how
		t.Run(what+" "+c.to+" "+how, func(t *testing.T) {
			t.Parallel()
			if what == "docker" && exec.Command("docker", "version").Run() != nil {
				t.Skip("Docker does not answer")
			}
			d := newDesk(t)
			s := d.sshd()
			var far *computer // nil: the way is direct
			var n *lane
			var args []string
			if c.to == "direct" {
				n = d.lane(fmt.Sprintf("127.0.0.1:%d", s.port))
				args = []string{"-o", fmt.Sprintf("Port=%d", n.l.Addr().(*net.TCPAddr).Port)}
			} else {
				far, n = s.far()
			}
			carries := func(count int) {
				t.Helper()
				if far != nil {
					far.carries(count)
				}
			}
			self, there := d.self(), filepath.Join(d.dir, "there")
			name, program := "ssh", "sftp-server" // the second is over there: with it the session is complete
			if runtime.GOOS == "linux" {
				program = "sshd" // it does that itself
			}
			switch what {
			case "terminal":
				program, args = filepath.Base(self), append(args, "-tt", c.to, filepath.ToSlash(self)+" stand-linger")
			case "docker":
				program, args = "docker", append(args, c.to, "docker system dial-stdio")
			case "sftp":
				name, args = "sftp", append(args, "-q", c.to)
			case "scp": // at 100 kB in a second it is far from its end after all of this
				d.write("big", strings.Repeat("0123456789abcdef", 20<<20/16))
				name, args = "scp", append(args, "-q", "-l", "800", filepath.ToSlash(filepath.Join(d.dir, "big")), c.to+":"+filepath.ToSlash(there))
			}
			cmd := s.ssh(context.Background(), name, args...)
			in, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			defer in.Close()
			p := d.watch(&process{d: d, ended: make(chan struct{}), cmd: cmd})
			var left map[int]string
			d.until("the session is there", func() string {
				left = below(t, s.pid)
				if f, err := os.Stat(there); what == "scp" && (err != nil || f.Size() == 0) {
					return fmt.Sprintf("nothing has arrived: %v %s", err, p.text())
				}
				for _, one := range left {
					if strings.HasPrefix(one, program) || strings.HasPrefix(program, one) { // Linux cuts a long name
						return ""
					}
				}
				return fmt.Sprintf("%v %s", left, p.text())
			})
			time.Sleep(time.Second) // all of it
			left = below(t, s.pid)
			carries(1)
			t.Logf("the session: %v", left)
			still := func() bool {
				here := processes(t)
				for pid, program := range left {
					if here[pid].name != program {
						delete(left, pid)
					}
				}
				return len(left)+len(below(t, s.pid)) > 0
			}
			defer func() { // they have lost their sshd, so nobody else would find them
				for still(); len(left) > 0; still() {
					for pid := range left {
						if o, err := os.FindProcess(pid); err == nil {
							o.Kill()
						}
					}
					time.Sleep(50 * time.Millisecond)
				}
			}()
			began := time.Now()
			if how == "killed" {
				cmd.Process.Kill()
			} else {
				n.set(0, true)
			}
			for still() {
				if time.Since(began) > remains {
					t.Fatalf("after %s there are still %v", remains, left)
				}
				time.Sleep(100 * time.Millisecond)
			}
			t.Logf("nothing is left after %s", time.Since(began).Round(100*time.Millisecond))
			// A line that only says nothing looks alive to the system, so the agent waits for as long as the end of a result may take.
			for ended := time.Now(); far != nil && how == "silent" && far.status().Carried > 0 && time.Since(ended) < quick().Times.Door.End; {
				time.Sleep(100 * time.Millisecond)
			}
			carries(0)
		})
	}
}

// one is a process of this computer.
type one struct {
	parent int
	name   string
}

// below is all that this process has started, and what that has started.
func below(t *testing.T, pid int) map[int]string {
	t.Helper()
	all, found := processes(t), map[int]string{}
	for more := true; more; {
		more = false
		for p, o := range all {
			if _, known := found[p]; !known && (o.parent == pid || found[o.parent] != "") {
				found[p], more = o.name, true
			}
		}
	}
	return found
}
