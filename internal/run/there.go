package run

import (
	"cmp"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"

	"github.com/FireStarsSoft/DevMachinesController/internal/hold"
	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// There is a command that runs on the machine of the seat, over ssh. Unlike a command here it outlives this program and the connection.
type There struct {
	Args     []string
	Way      func(wire.Seat) (link.Dialer, error) // to that machine
	Drive    string                               // the name of a drive there, or a kind; empty: any
	Disk     int64                                // bytes that the command needs on it
	Spare    int64                                // bytes that have to stay free besides; to be set at the latest by Way
	Times    hold.Times
	In       io.Reader
	Out, Err io.Writer

	seat wire.Seat
	step string
	say  func(string)
	call *hold.Call
	code int // of this program, when a signal ends it before the command
	end  hold.End
}

// NewThere looks at nothing but whether there is a command: what programs that machine has is seen when it starts there.
func NewThere(args []string) (*There, error) {
	if len(args) == 0 || args[0] == "" {
		return nil, errors.New("there is no command: put it behind --, as in dmc run --project shop ... --runner win-2 --there -- go build ./...")
	}
	return &There{Args: args, Times: hold.DefaultTimes(), In: os.Stdin, Out: os.Stdout, Err: os.Stderr}, nil
}

// Start returns before there is a connection: the seat has to be held while ssh tries.
func (t *There) Start(env []string) error {
	dial, err := t.Way(t.seat)
	if err != nil {
		return err
	}
	background()
	name := hold.Name{Project: t.seat.Project, Job: t.seat.ID}
	if t.step != "" { // without a j in it, so that it never looks like the ID of a job; 1 is in no such text
		name.Step = "s" + strings.ToLower(strings.ReplaceAll(t.step, "J", "1"))[:min(len(t.step), 20)]
	}
	env = append([]string(nil), env...)
	for i, v := range env {
		if strings.HasPrefix(v, "DMC_MACHINE=") {
			env[i] = "DMC_MACHINE=local" // it is there already
		}
	}
	t.say(fmt.Sprintf("the command of %s runs on %s and does not end with this program: dmc job %s says how it goes on then. To come back to it: dmc attach %s. To end it: dmc stop %s", name.Job, cmp.Or(t.seat.SSH, t.seat.Machine), name.Job, name.Job, name.Job))
	t.call = hold.Start(hold.Asked{
		Request: hold.Request{Name: name, Key: rand.Text(), Machine: t.seat.Machine, Args: t.Args, Env: env, CPU: t.seat.Given.CPU, Mem: t.seat.Given.Mem,
			Drive: t.Drive, Disk: t.Disk, Spare: t.Spare},
		Dial: dial, Said: link.Said, Times: t.Times, In: t.In, Out: t.Out, Err: t.Err, Note: t.say,
	})
	return nil
}

// Pass: a Ctrl-C is the wish to end the command. Everything else only ends this program.
func (t *There) Pass(sig os.Signal) {
	switch s := sig.(type) {
	case nil:
	case syscall.Signal:
		t.code = 128 + int(s)
		if sig == os.Interrupt {
			t.call.Stop()
		} else {
			t.call.Leave()
		}
	default:
		t.call.Stop()
	}
}

func (t *There) Wait() int64 {
	t.end = t.call.Wait()
	return t.end.Exit
}

// afar says how a command on the machine of the seat has ended. gone is the state of a seat that was gone before.
func (r *runner) afar(t *There, gone string) result {
	e, id := t.end, r.id
	r.exit = nil
	told := func(exit *int64) string {
		if gone != "" {
			return gone
		}
		return r.report(exit)
	}
	// never is for a command that was not started: the seat goes back.
	never := func(code int) result {
		if gone != "" {
			return result{state: gone, code: code}
		}
		out := r.giveBack()
		if out.state == released && code != 0 {
			out.code = code
		}
		return *out
	}
	switch e.What {
	case hold.Ended:
		if e.Unable != 0 {
			r.note(e.Why)
			return result{state: told(nil), code: 2, exit: int64(e.Unable)}
		}
		out := result{started: true, exit: e.Exit, asked: e.Stops+e.Asked > 0 || e.Limit > 0}
		if e.Short {
			r.note("the end of the output of " + id + " is missing: there was no space for it")
		}
		if out.state = told(&e.Exit); e.Limit > 0 {
			r.note(fmt.Sprintf("%s was ended after %s suspended, because nobody came back to it", id, hold.Lasted(e.Limit)))
			out.code, out.leave = 76, 76
		}
		return out
	case hold.Lost:
		r.note(id + " is lost: " + e.Why + ". Look at what it has left behind before you run it again")
		told(nil)
		return result{started: true, state: lost, none: true, code: 76, leave: 76}
	case hold.Refused:
		r.note(e.Why)
		if e.Else {
			return result{started: true, state: cmp.Or(gone, working), none: true, code: e.Code, leave: e.Code}
		}
		if e.Never || t.step != "" { // a step has a name of its own, so what was there before is not in its way
			return never(e.Code)
		}
		// An earlier dmc run has sent a command for this seat, and nobody has seen its end.
		text := "this command was not started. The one from before may still run there"
		if gone == "" {
			text += ", so " + id + " keeps its seat"
		}
		r.note(text + ". To end it: dmc stop " + id)
		return result{state: cmp.Or(gone, working), code: e.Code}
	case hold.Away:
		r.note(fmt.Sprintf("%s has no answer from %s, so nothing was started there: %s", id, cmp.Or(t.seat.SSH, t.seat.Machine), e.Why))
		return never(69)
	case hold.Called:
		return never(0)
	}
	text := id + " goes on"
	if !e.Seen {
		text = id + " may run there"
	}
	if gone == "" {
		text += " and keeps its seat"
	}
	text += ". To end it: dmc stop " + id
	if t.code == 128+int(syscall.SIGINT) { // it could not be told to end
		text = cmp.Or(e.Why, "the line is down") + ": " + text
	}
	r.note(text)
	return result{started: true, state: cmp.Or(gone, working), none: true, code: 69, leave: t.code}
}
