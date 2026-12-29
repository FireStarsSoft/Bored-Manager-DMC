package run

import (
	"cmp"
	"errors"
	"fmt"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// work runs the command in the seat and says how it ended. gone is the state, when the seat is gone before the work has ended.
func (r *runner) work(gone string) result {
	r.quiet = true
	r.ended = nil
	there, far := r.o.Child.(*There)
	if far {
		there.seat, there.step, there.say = *r.seat, r.step, r.note
	}
	if err := r.o.Child.Start(r.env()); err != nil {
		r.note(err.Error())
		state := r.report(nil)
		return result{state: state, code: codeOf(err), exit: cannotStart(err)}
	}
	r.exit = make(chan int64, 1)
	go func() { r.exit <- r.o.Child.Wait() }()

	if gone == "" {
		r.say(wire.KindHold, r.held(), r.beat())
	}
	for {
		switch e := r.next(); e.what {
		case answered:
			switch a := e.answer; a.Code {
			case 4, 5, 76:
				gone = endState(a, idle)
				r.note(fmt.Sprintf("%s. The work goes on without a seat", cmp.Or(a.Reason, r.id+" has ended")))
				r.hush()
				continue
			case 0:
			default:
				r.once(cmp.Or(a.Reason, fmt.Sprintf("the controller answers with code %d", a.Code)))
			}
			r.say(wire.KindHold, r.held(), r.beat())
		case stopped:
			r.o.Child.Pass(e.sig)
		case final:
			r.once(e.err.Error() + ". The work goes on")
			if errors.Is(e.err, link.ErrBye) {
				r.hush()
			} else {
				r.say(wire.KindHold, r.held(), r.beat())
			}
		case exited:
			if far {
				return r.afar(there, gone)
			}
			if back, ok := r.o.Child.(*Back); ok {
				return r.returned(back, gone)
			}
			state := gone
			if state == "" {
				state = r.report(&e.exit)
			}
			return result{started: true, state: state, exit: e.exit}
		case late, seated: // both were for the time before the work
		}
	}
}

// report says that the work has ended, and returns the state for the last line. exit is nil when it never started.
func (r *runner) report(exit *int64) string {
	r.exit = nil
	r.until(time.Now().Add(doneTime))
	r.say(wire.KindDone, wire.Done{ID: r.id, Step: r.step, Exit: exit}, 0)
	for hurry := false; ; {
		e := r.next()
		switch e.what {
		case answered:
			switch a := e.answer; {
			case a.Code == 0:
				return released
			case a.Code == 4 && r.unsure:
				return endState(a, released) // the first one had arrived
			case a.Code == 4 || a.Code == 5 || a.Code == 76:
				r.note(a.Reason)
				return endState(a, idle)
			default:
				r.note(a.Reason)
			}
		case stopped:
			if !hurry { // a window that closes sends its signal when the work has ended already
				hurry = true
				r.until(time.Now().Add(leaveTime))
				continue
			}
		case final:
			r.note(e.err.Error())
		case late:
			if r.trouble != "" {
				r.note(r.trouble)
			}
		case seated, exited:
			continue
		}
		r.note(fmt.Sprintf("the work of %s has ended, but the controller does not know. Tell it with dmc release %s", r.id, r.id))
		return unknown
	}
}
