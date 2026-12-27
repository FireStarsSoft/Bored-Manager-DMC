// Package run is dmc run, dmc lease and dmc wait: what a command says to the controller while it waits and while the work runs.
package run

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// Child is the command of the user. Its stdin, stdout and stderr are those of dmc.
type Child interface {
	// Start gives an *Unable when it cannot be started. env comes on top of the environment of dmc.
	Start(env []string) error
	// Pass gives a signal on, where the system has not done so already.
	Pass(os.Signal)
	// Wait returns the whole exit code. On Linux it is 128 and the signal when one has ended it.
	Wait() (exit int64)
}

// Unable says why a command cannot be started.
type Unable struct {
	Code int // 126: it is there but cannot run; 127: it is not there
	Err  error
}

func (u *Unable) Error() string { return u.Err.Error() }

func (u *Unable) Unwrap() error { return u.Err }

// Options are what one command works with.
type Options struct {
	Link   link.Link
	Submit wire.Submit      // or (Run fills in Key and Runs)
	Ticket string           // go on waiting for this one, or
	Lease  string           // a further step in this seat
	Child  Child            // nil: dmc lease, dmc wait
	Most   time.Duration    // how long to wait for the seat; below 0: no end
	Stop   <-chan os.Signal // from Signals
	Out    io.Writer        // JOB=, the seat, DMC_RESULT
	Err    io.Writer        // everything else; one that nobody reads holds nothing up
}

// Run does one command and returns the exit code of the program. With a Child that is the one of the work, or, when it was not
// started, 125 or the code of the *Unable from Start. It never stops the work: whatever the controller says, it waits until the work
// has ended.
//
// The end of ctx counts as a signal to stop while there is no work yet, and as nothing after that.
func Run(ctx context.Context, o Options) int {
	r := newRunner(ctx, o)
	defer r.close()
	if out := r.nest(); out != nil {
		return r.finish(*out)
	}
	if r.o.Lease == "" {
		if out := r.wait(); out != nil {
			return r.finish(*out)
		}
		if o.Child == nil {
			if out := r.doubt(); out != nil {
				return r.finish(*out)
			}
			if err := r.block(); err != nil {
				r.note(fmt.Sprintf("%s has its seat, but it cannot be printed: %v. dmc wait %s shows it again, dmc release %s gives it back", r.id, err, r.id, r.id))
				return 1
			}
			return 0
		}
	}
	if out := r.enter(); out != nil {
		return r.finish(*out)
	}
	r.errs.flush() // from now on stderr is that of the work too
	if out := r.doubt(); out != nil {
		return r.finish(*out)
	}
	if r.stopping() { // it came together with the answer to the hold
		return r.finish(*r.giveBack())
	}
	return r.finish(r.work())
}
