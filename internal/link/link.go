// Package link connects a command or an agent with the controller, again and again.
package link

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// Dialer opens one connection, before the first line. An ssh that it starts must not hear a Ctrl-C from the terminal: the command
// still has to say that it leaves, or how its work ended. It ends when its stdin is closed.
type Dialer func(ctx context.Context) (io.ReadWriteCloser, error)

// Errors of Ask.
var (
	ErrAway = errors.New("the controller does not answer")            // nothing was sent
	ErrCut  = errors.New("the connection was cut before the answer")  // it may have arrived: send it again
	ErrBye  = errors.New("the controller does not want this program") // too old, a wrong name, no right, replaced: final
	ErrLong = errors.New("the answer or the request is too long")     // sending it again does not help
)

// State is the state of the connection.
type State struct {
	Up      bool
	Since   time.Time // since when it is so
	Next    time.Time // when the next try is
	Err     error     // of the last try, with words of ssh or of the controller as they came: not fit for a terminal, see view.Clean
	Exit    int       // of ssh in the last try: 255, 127; 0: another reason
	Welcome wire.Welcome
}

// Link is a connection that is made again whenever it is cut. The waits between the tries differ by chance, so that not all
// commands come back in the same second.
type Link interface {
	// Ask sends a request and waits for its answer, at most as long as ctx says. It waits for a connection first.
	Ask(ctx context.Context, kind string, body any) (wire.Answer, error)
	// Up gives each new connection: say Wait or Hold again. One that nobody took is replaced by the next.
	Up() <-chan wire.Welcome
	// Lines gives what the controller says on its own. When nobody takes them, the connection is cut and made again. What was not
	// taken when a connection ends is lost, also before a Bye: the next answer to Wait or Hold says the same.
	Lines() <-chan wire.Line
	State() State
	Close() error
}
