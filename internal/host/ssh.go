package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// sshSilent is why a computer takes no new job while nobody could get to it.
const sshSilent = "the SSH server for jobs does not answer"

// greetMost is how long it may take to say its first words. A busy computer needs a moment for that: it starts a process first.
const greetMost = 10 * time.Second

// greets asks a port of this computer for the words with which every ssh server begins.
func greets(ctx context.Context, port int) error {
	ctx, stop := context.WithTimeout(ctx, greetMost)
	defer stop()
	c, err := new(net.Dialer).DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return err
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	const want = "SSH-2.0"
	b := make([]byte, len(want))
	n, err := io.ReadFull(c, b)
	switch {
	case string(b[:n]) == want:
		return nil
	case ctx.Err() != nil:
		return fmt.Errorf("it takes connections and says nothing for %s", view.Lasts(greetMost))
	case err != nil:
		var op *net.OpError
		if errors.As(err, &op) {
			err = op.Err // its own text has the port of this side in it, another one with each look, and would be news each time
		}
		return fmt.Errorf("it takes connections and ends them at once: %w", err)
	}
	return fmt.Errorf("something else than SSH is there: it begins with %q", b)
}

// watch asks the ssh server for jobs now and then whether it is there, and starts it again when it is not, until ctx ends.
func (l *line) watch(ctx context.Context, every time.Duration, start func(context.Context) error, say func(string)) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	said := ""
	for {
		if port := l.port(); port != 0 {
			err := greets(ctx, port)
			if ctx.Err() != nil {
				return
			}
			text := ""
			if l.heard(port, err == nil); err != nil {
				text = fmt.Sprintf("%s at port %d: %v", sshSilent, port, err)
				if start != nil {
					if err := start(ctx); err != nil {
						text += ". " + err.Error()
					} else {
						text += ". Its task was asked to start"
					}
				}
			} else if said != "" {
				say("the SSH server for jobs answers again")
			}
			if text != said && text != "" {
				say(text)
			}
			said = text
		}
		select {
		case <-tick.C:
		case <-l.ask:
		case <-ctx.Done():
			return
		}
	}
}

// port is that of the ssh server for jobs; 0: there is none.
func (l *line) port() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ssh
}

// heard notes whether the server at this port has answered.
func (l *line) heard(port int, answers bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.silent = port; answers {
		l.silent = 0
	}
}

// trouble is why this computer shall get no job, although it can be read.
func (l *line) trouble() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.silent != 0 && l.silent == l.ssh { // what another port has not said does not count
		return sshSilent
	}
	return ""
}
