package cli

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	mathrand "math/rand/v2"
	"os/exec"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/hold"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// probes are how dmc agent add tries the way from this computer to a new machine. Tests put others in their place.
type probes struct {
	// config returns what ssh -G says of an alias.
	config func(ctx context.Context, alias string) (string, error)
	// tried returns what it would say if its configuration were in this file.
	tried func(ctx context.Context, file, alias string) (string, error)
	// keygen returns the ssh-keygen of this computer, or nothing, and makeKey runs it.
	keygen  func() string
	makeKey func(ctx context.Context, program string, args ...string) error
	// signIn runs whoami there and returns what it says. ssh can ask about the key of the server, on the terminal. errs gets what else it says.
	signIn func(ctx context.Context, alias string, errs io.Writer) (string, error)
	// silent signs in once more, and nobody can be asked: this is how dmc run and all jobs do it. Its error is what ssh has said.
	silent func(ctx context.Context, alias string) error
	// start runs whoami in the way of dmc run --there, and returns the drive where it was started. dial and m are from wayTo.
	// note gets what a person has to know while he waits.
	start func(ctx context.Context, dial link.Dialer, m *view.Machine, project string, note func(string)) (string, error)
	// status asks dmc-agent there what it says about its computer.
	status func(ctx context.Context, alias, kind string) (*host.Status, error)
}

var way = probes{sshConfig, sshTried, findKeygen, runKeygen, signIn, signInSilently, startThere, statusThere}

// A command for a machine that nobody has tested can hang. After startWithin it is ended, and after leaveWithin more nobody waits for that.
const (
	startWithin = 3 * time.Minute
	leaveWithin = 20 * time.Second
)

// testCommand says who it is, and in its last line on which drive it was started.
func testCommand(kind string) []string {
	if kind == view.KindWindows {
		return []string{"cmd", "/d", "/c", "whoami && echo %DMC_DRIVE%"}
	}
	return []string{"sh", "-c", `whoami && echo "$DMC_DRIVE"`}
}

// startThere asks for no seat: the machine is closed, and this takes nothing. The number of the job is far above those of the controller, and
// another one each time. It works in the folder of a project that will work there, and its output is fetched, so only that folder stays.
func startThere(ctx context.Context, dial link.Dialer, m *view.Machine, project string, note func(string)) (string, error) {
	ctx, stop := context.WithTimeout(ctx, startWithin)
	defer stop()
	var out, errs bytes.Buffer
	call := hold.Start(hold.Asked{
		Request: hold.Request{Name: hold.Name{Project: cmp.Or(project, "dmc"), Job: fmt.Sprint("j", 9e17+mathrand.Int64N(1e17))}, Key: rand.Text(), Machine: m.Name, Args: testCommand(m.Kind), Spare: m.MinDisk},
		Dial:    dial, Said: link.Said, Times: hold.DefaultTimes(), In: strings.NewReader(""), Out: &out, Err: &errs, Note: note,
	})
	over, said := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(said)
		select {
		case <-over:
			return
		case <-ctx.Done():
			note(fmt.Sprintf("Ending the test command; this can take up to %d seconds.", leaveWithin/time.Second))
			call.Stop()
		}
		select {
		case <-over:
		case <-time.After(leaveWithin):
			call.Leave()
		}
	}()
	e := call.Wait()
	close(over)
	<-said // two do not write at once
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "", fmt.Errorf("the test command has not ended within %s", view.Lasts(startWithin))
	case ctx.Err() != nil:
		return "", ctx.Err()
	case e.What == hold.Ended && e.Unable == 0 && e.Exit == 0:
		said := strings.TrimSpace(out.String())
		return strings.TrimSpace(said[strings.LastIndex(said, "\n")+1:]), nil
	case e.What == hold.Ended && e.Unable == 0:
		return "", fmt.Errorf("whoami has ended with the code %d. %s", e.Exit, strings.TrimSpace(errs.String()))
	}
	return "", errors.New(cmp.Or(e.Why, "no answer has come"))
}

// lines passes on what ssh says, one line at a time and fit for a terminal: part of it comes from a machine that nobody has tested. What ssh
// asks a person does not come this way. It goes to the terminal itself, also when its stderr is a pipe.
type lines struct {
	to   io.Writer
	rest []byte
}

const mostLineSaid = 4 << 10

func (l *lines) Write(b []byte) (int, error) {
	for _, c := range b {
		if c == '\n' || len(l.rest) == mostLineSaid {
			l.flush()
		}
		if c != '\n' {
			l.rest = append(l.rest, c)
		}
	}
	return len(b), nil
}

func (l *lines) flush() {
	if text := strings.TrimSpace(view.Clean(string(l.rest), 2000)); text != "" {
		fmt.Fprintln(l.to, text)
	}
	l.rest = l.rest[:0]
}

// sshTo prepares ssh to a machine for jobs. As for the controller, no connection of another key is shared, and nothing leads back.
func sshTo(ctx context.Context, options []string, alias, command string) (*exec.Cmd, error) {
	ssh, err := link.SSH()
	if err != nil {
		return nil, err
	}
	args := append([]string{"-T", "-o", "ConnectTimeout=20", "-o", "ControlMaster=no", "-o", "ControlPath=none", "-o", "ClearAllForwardings=yes",
		"-o", "ForwardAgent=no", "-o", "ForwardX11=no"}, options...)
	return exec.CommandContext(ctx, ssh, append(args, "--", alias, command)...), nil
}

func sshConfig(ctx context.Context, alias string) (string, error) {
	return sshSays(ctx, "-G", "--", alias)
}

func sshTried(ctx context.Context, file, alias string) (string, error) {
	return sshSays(ctx, "-G", "-F", file, "--", alias)
}

func sshSays(ctx context.Context, args ...string) (string, error) {
	ssh, err := link.SSH()
	if err != nil {
		return "", err
	}
	out, err := exec.CommandContext(ctx, ssh, args...).Output()
	var e *exec.ExitError
	if errors.As(err, &e) { // it names the line that it does not understand
		var why []string
		for line := range strings.Lines(string(e.Stderr)) {
			if line = strings.TrimSpace(line); line != "" {
				why = append(why, line)
			}
		}
		if len(why) > 0 {
			err = fmt.Errorf("%w: %s", err, view.Clean(strings.Join(why, "; "), 1000))
		}
	}
	return string(out), err
}

// trySignIn tries only keys: a password at this place would open the machine here and for no job. And a person compares the key of the server,
// whatever his configuration says.
func trySignIn(ctx context.Context, alias string) (*exec.Cmd, error) {
	return sshTo(ctx, []string{"-o", "PreferredAuthentications=publickey", "-o", "StrictHostKeyChecking=ask"}, alias, "whoami")
}

func signIn(ctx context.Context, alias string, errs io.Writer) (string, error) {
	cmd, err := trySignIn(ctx, alias)
	if err != nil {
		return "", err
	}
	said := &lines{to: errs}
	defer said.flush()
	cmd.Stderr = said
	cmd.WaitDelay = 2 * time.Second // what ssh has started can still hold the pipe
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	return strings.TrimSpace(string(out)), err
}

// silently is the sign-in of a job, with whoami in its place.
func silently(ctx context.Context, alias string) (*exec.Cmd, error) {
	ssh, err := link.SSH()
	if err != nil {
		return nil, err
	}
	return exec.CommandContext(ctx, ssh, append(link.Options(), "--", alias, "whoami")...), nil
}

// These are what ssh says when it would have had to ask a person.
const (
	noKey  = "Permission denied"
	noHost = "Host key verification failed"
)

const silentWithin = 40 * time.Second

// errSlow is the end of a sign-in that has taken all its time. Nobody knows then whether it would have worked.
var errSlow = fmt.Errorf("has not ended within %s", view.Lasts(silentWithin))

// signInSilently says nothing of what fails there after the sign-in: that is not its question.
func signInSilently(ctx context.Context, alias string) error {
	ctx, stop := context.WithTimeout(ctx, silentWithin)
	defer stop()
	cmd, err := silently(ctx, alias)
	if err != nil {
		return err
	}
	return signsIn(ctx, cmd)
}

// signsIn runs that ssh, and returns why it has not signed in.
func signsIn(ctx context.Context, cmd *exec.Cmd) error {
	var errs bytes.Buffer
	cmd.Stderr = &errs
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	var e *exec.ExitError
	switch {
	case err == nil, errors.Is(err, exec.ErrWaitDelay):
		return nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded): // it was ended for that, and on Windows its exit code does not say so
		return errSlow
	case ctx.Err() != nil:
		return ctx.Err()
	case refusedBySSH(err):
		return errors.New(cmp.Or(reason(errs.String()), err.Error()))
	case errors.As(err, &e) && e.Exited(): // that is the code of whoami
		return nil
	}
	return err
}

// reason is the line that says why ssh has failed: the last one, but dmc connect can say something after it.
func reason(said string) (why string) {
	for line := range strings.Lines(said) {
		line = strings.TrimSpace(line)
		if line != "" && !strings.Contains(why, noKey) && !strings.Contains(why, noHost) {
			why = line
		}
	}
	return why
}

func statusThere(ctx context.Context, alias, kind string) (*host.Status, error) {
	ctx, stop := context.WithTimeout(ctx, 40*time.Second)
	defer stop()
	cmd, err := sshTo(ctx, []string{"-o", "BatchMode=yes"}, alias, link.Agent(kind == view.KindWindows)+" status --json")
	if err != nil {
		return nil, err
	}
	var errs bytes.Buffer
	cmd.Stderr = &errs
	out, err := cmd.Output()
	s := &host.Status{}
	if json.Unmarshal(out, s) == nil && s.Format == host.StatusFormat {
		return s, nil // its exit code says how the agent is, which is no reason not to read it
	}
	if err == nil {
		err = errors.New("its answer cannot be read")
	}
	if text := strings.TrimSpace(errs.String()); text != "" {
		err = fmt.Errorf("%w: %s", err, text)
	}
	return nil, err
}

// refusedBySSH tells whether ssh itself has failed, and not what it started.
func refusedBySSH(err error) bool {
	var e *exec.ExitError
	return errors.As(err, &e) && e.ExitCode() == 255
}
