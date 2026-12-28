package tray

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// QuitCode is the exit code of an icon whose user has said Quit. The agent then ends too.
const QuitCode = 90

const (
	mostAgain = 3 // times in an hour an icon that has died is started again
	againIn   = 5 * time.Second
	closeTime = 3 * time.Second // for an icon to go when the agent ends
)

// Keep starts the icon beside an agent and starts it again when it dies, until ctx ends. quit: the user has said that the agent is to end.
//
// A pipe goes from this process to the icon. Nothing is ever written into it. When it breaks, however this process has ended, the icon goes:
// so there is never one of an agent that is not there, and never a second one beside that of the next agent.
func Keep(ctx context.Context, icon func() *exec.Cmd, say func(string)) (quit bool) {
	return keep(ctx, func(ctx context.Context) (int, error) { return attend(ctx, icon(), say) }, say)
}

func keep(ctx context.Context, show func(context.Context) (int, error), say func(string)) (quit bool) {
	var again []time.Time // when it was started again
	for {
		code, err := show(ctx)
		switch {
		case ctx.Err() != nil:
			return false
		case err == nil && code == QuitCode:
			return true
		case err != nil:
			say("the icon has ended: " + err.Error())
		default:
			say("the icon has ended")
		}
		wait := againIn
		again = slices.DeleteFunc(again, func(at time.Time) bool { return time.Since(at) >= time.Hour })
		if len(again) >= mostAgain {
			wait = max(wait, time.Hour-time.Since(again[0]))
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(wait):
		}
		again = append(again, time.Now())
	}
}

// attend starts an icon and waits for its end, which comes soon after that of ctx.
func attend(ctx context.Context, c *exec.Cmd, say func(string)) (code int, err error) {
	pipe, err := c.StdinPipe()
	if err != nil {
		return 0, err
	}
	defer pipe.Close()
	c.Stderr, c.WaitDelay = &lines{say: say}, time.Second
	if err := c.Start(); err != nil {
		return 0, err
	}
	ended := make(chan error, 1)
	go func() { ended <- c.Wait() }()
	select {
	case err = <-ended:
	case <-ctx.Done():
		pipe.Close()
		select {
		case err = <-ended:
		case <-time.After(closeTime):
			c.Process.Kill()
			err = <-ended
		}
	}
	if x := (*exec.ExitError)(nil); errors.As(err, &x) && x.ExitCode() == QuitCode {
		return QuitCode, nil
	}
	return 0, err
}

// lines gives each whole line on.
type lines struct {
	say  func(string)
	rest string
}

func (l *lines) Write(b []byte) (int, error) {
	text := l.rest + string(b)
	for {
		line, rest, whole := strings.Cut(text, "\n")
		if !whole {
			break
		}
		if line = strings.TrimSpace(line); line != "" {
			l.say(strings.TrimPrefix(view.Clean(line, 1000), "dmc-agent: "))
		}
		text = rest
	}
	l.rest = text[max(0, len(text)-4096):]
	return len(b), nil
}
