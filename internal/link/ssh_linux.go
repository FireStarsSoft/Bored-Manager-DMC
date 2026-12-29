package link

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"
)

func sshPath() (string, error) {
	path, err := exec.LookPath("ssh")
	if err != nil {
		return "", errors.New("there is no ssh here: install the OpenSSH client")
	}
	return path, nil
}

// pipes are stdin and stdout of a program that is not started yet. theirs are the ends that it gets, when nobody else closes them here.
func pipes(cmd *exec.Cmd) (in io.WriteCloser, out io.ReadCloser, theirs []*os.File, err error) {
	if in, err = cmd.StdinPipe(); err == nil {
		out, err = cmd.StdoutPipe()
	}
	return in, out, nil, err
}

// tied is the group of a program, see Apart: what it has started is in it too.
type tied struct{ group int }

func tieUp(p *os.Process) (*tied, error) { return &tied{p.Pid}, nil }

// kill is only for a program that was not waited for yet: afterwards its number can be that of another one.
func (t *tied) kill() { syscall.Kill(-t.group, syscall.SIGKILL) }

func (t *tied) free() {}

// Apart starts a program in a group of its own: the terminal sends a Ctrl-C to the whole group in front.
func Apart() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }
