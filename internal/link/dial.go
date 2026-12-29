package link

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// grace is how long ssh may take to end after its stdin was closed. Then it is killed.
const grace = 2 * time.Second

// To returns the way for a command that the configuration names: a program of its own, the socket on this machine, or ssh.
func To(l conf.Link) Dialer { return to(l, wire.Gate{Role: wire.Owner}) }

// ToAgent is To for the agent of a machine. It asks for no more than the role of an agent. A key with a forced command decides that
// by itself; but when ssh comes in with another key of this user, the agent must not be the owner for it.
func ToAgent(l conf.Link, machine string) Dialer {
	return to(l, wire.Gate{Role: wire.Agent, Machine: machine})
}

func to(l conf.Link, g wire.Gate) Dialer {
	return func(ctx context.Context) (io.ReadWriteCloser, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(l.Connect) > 0 {
			return open(l.Connect[0], l.Connect[1:])
		}
		if l.Controller == "local" {
			return local(ctx, g)
		}
		args, err := sshArgs(l, g)
		if err != nil {
			return nil, err
		}
		ssh, err := sshPath()
		if err != nil {
			return nil, err
		}
		return open(ssh, args)
	}
}

func open(name string, args []string) (io.ReadWriteCloser, error) {
	p, err := start(name, args)
	if err != nil {
		return nil, err // and not p: that would be an interface that is not nil
	}
	return p, nil
}

// local connects over the socket, where no gateway writes the first line. Who can open the socket may do everything.
func local(ctx context.Context, g wire.Gate) (io.ReadWriteCloser, error) {
	path, err := SocketPath()
	if err != nil {
		return nil, err
	}
	conn, err := dialSocket(ctx, path)
	if err != nil {
		return nil, err
	}
	if err := wire.Write(conn, wire.KindGate, 0, g); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// sshOptions are those of every ssh that dmc starts. It never asks for a password, gives up after 10 seconds without a network, and ends when
// nothing has come back for 45.
//
// The key decides the role, so this connection must not travel over one that was opened with another key: the sharing of connections
// is off, whatever the configuration of the user says. Off too is what would give the controller a way back to this machine, or
// fail because a port is taken by the connection before.
var sshOptions = []string{
	"-T",
	"-o", "BatchMode=yes",
	"-o", "ConnectTimeout=10",
	"-o", "ServerAliveInterval=15",
	"-o", "ServerAliveCountMax=3",
	"-o", "ControlMaster=no",
	"-o", "ControlPath=none",
	"-o", "ClearAllForwardings=yes",
	"-o", "ForwardAgent=no",
	"-o", "ForwardX11=no",
}

// Options are those with which a job gets to its machine: a test of that way with others would say nothing about it.
func Options() []string { return slices.Clone(sshOptions) }

func sshArgs(l conf.Link, g wire.Gate) ([]string, error) {
	words := []string{"gateway"}
	if g.Role == wire.Agent {
		words = append(words, "--role", string(g.Role), "--machine", quoted(g.Machine))
	}
	return sshFor(l, words...)
}

// quoted is for a shell on the controller, which reads the arguments: nothing says what a name may have in it.
func quoted(name string) string { return "'" + strings.ReplaceAll(name, "'", `'\''`) + "'" }

// sshFor is for a dmc on the controller with these words behind it.
func sshFor(l conf.Link, words ...string) ([]string, error) {
	switch {
	case l.Controller == "" || strings.HasPrefix(l.Controller, "-"): // ssh would take the second one as an option
		return nil, fmt.Errorf("%q is no SSH alias: set controller in client.toml", l.Controller)
	case l.Program == "":
		return nil, errors.New("set program in client.toml: the full path of dmc on the controller")
	}
	return append(append(slices.Clone(sshOptions), l.Controller, l.Program), words...), nil
}

// process is a program whose stdin and stdout are the connection.
type process struct {
	io.Writer
	io.Reader
	cmd   *exec.Cmd
	stdin io.Closer
	out   io.Closer // stdout
	said  tail
	tied  *tied // nil: only the program itself is killed, when it has to be
	once  sync.Once
	ended error // guarded by once, as cut
	cut   bool  // see Cut

	mu   sync.Mutex // guards gone, and tied until then
	gone bool       // it was waited for. Its number and its job object can be those of others from now on
}

// kill ends the program, with what it has started when they are tied. It does nothing when the program has gone.
func (p *process) kill() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.gone {
		return
	}
	if p.tied != nil {
		p.tied.kill()
	}
	p.cmd.Process.Kill()
}

func start(name string, args []string) (*process, error) {
	return startAs(exec.Command(name, args...), false)
}

// startAs is start for a program that starts others. With tie none of them stays when it ends or is killed.
func startAs(cmd *exec.Cmd, tie bool) (*process, error) {
	in, out, theirs, err := pipes(cmd)
	if err != nil {
		return nil, err
	}
	p := &process{cmd: cmd, Writer: in, stdin: in, Reader: out, out: out}
	p.cmd.Stderr = &p.said // not on the terminal: the work of the user or the screen is there
	p.cmd.SysProcAttr = Apart()
	p.cmd.WaitDelay = time.Second // a program that ssh has started may keep stderr open
	err = p.cmd.Start()
	for _, end := range theirs { // it has them now. With one that is left here nobody would see that it has gone
		end.Close()
	}
	if err != nil {
		in.Close()
		out.Close()
		return nil, err
	}
	if tie {
		if p.tied, err = tieUp(p.cmd.Process); err != nil {
			p.cmd.Process.Kill()
			p.Close()
			return nil, err
		}
	}
	return p, nil
}

// exited is how the program has ended by itself.
type exited struct {
	name string
	code int
	said string // the last line
	all  string
}

func (e *exited) Error() string {
	text := fmt.Sprintf("%s ended with code %d", e.name, e.code)
	if e.said != "" {
		text += ": " + e.said
	}
	return text
}

// ExitCode is that of the program. A dmc over there gives its own, ssh 255.
func (e *exited) ExitCode() int { return e.code }

// CloseWrite closes stdin. What the program still says can be read.
func (p *process) CloseWrite() error { return p.stdin.Close() }

// Said is all that the program behind a connection has said about its end, when err is that of its Close. For another error it is that one.
func Said(err error) string {
	var e *exited
	switch {
	case err == nil:
		return ""
	case errors.As(err, &e) && e.all != "":
		return e.all
	}
	return err.Error()
}

// Close closes stdin and waits until the program has ended. It returns an *exited when that was with a code other than 0. A program
// that had to be killed, or was killed by somebody, has none. Everybody may call it, also at once, and gets the same: of two calls of
// Wait one could wait for ever.
func (p *process) Close() error {
	p.once.Do(func() { p.ended = p.end() })
	return p.ended
}

func (p *process) end() error {
	p.stdin.Close()
	killed := make(chan struct{})
	kill := time.AfterFunc(grace, func() {
		defer close(killed)
		p.kill()
	})
	p.cmd.Wait()
	p.mu.Lock()
	p.gone = true
	if p.tied != nil {
		p.tied.free()
	}
	p.mu.Unlock()
	p.out.Close() // this frees a Read
	stopped, code := kill.Stop(), p.cmd.ProcessState.ExitCode()
	if !stopped {
		<-killed
	}
	p.cut = !stopped || code == 255 || code < 0
	if stopped && code > 0 {
		name := strings.TrimSuffix(filepath.Base(p.cmd.Path), ".exe")
		return &exited{name, code, p.said.last(), string(bytes.TrimSpace(p.said.b))}
	}
	return nil
}

// Cut closes a connection and tells whether it was the ssh behind it that has failed: it has given up its line, or had to be killed.
func Cut(conn io.Closer) bool {
	conn.Close()
	p, ok := conn.(*process)
	return ok && p.cut
}

// tail keeps the end of what was written to it. It belongs to the goroutine that copies stderr, and after Wait to who called that.
type tail struct{ b []byte }

func (t *tail) Write(b []byte) (int, error) {
	const most = 2 << 10
	t.b = append(t.b, b...)
	if len(t.b) > most {
		t.b = append([]byte(nil), t.b[len(t.b)-most:]...)
	}
	return len(b), nil
}

// last returns the last line with something on it: that is where ssh says why.
func (t *tail) last() string {
	b := bytes.TrimSpace(t.b)
	return string(bytes.TrimSpace(b[bytes.LastIndexAny(b, "\r\n")+1:]))
}
