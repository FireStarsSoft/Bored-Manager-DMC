package run

import (
	"cmp"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// wait asks for a seat, or goes on with a ticket, until the work may start. nil: it may, and r.seat says where.
func (r *runner) wait() *result {
	r.id = r.o.Ticket
	turn := func() wire.Wait { return wire.Wait{ID: r.id, Runs: r.o.Child != nil} }
	if r.id == "" {
		s := r.o.Submit
		s.Runs = r.o.Child != nil
		if s.Key == "" {
			s.Key = rand.Text()
		}
		r.say(wire.KindSubmit, s, 0)
		r.until(r.start.Add(firstTime))
	} else {
		r.say(wire.KindWait, turn(), 0)
		r.patience(r.start)
	}
	given, again := false, false
	for first := true; ; {
		switch e := r.next(); e.what {
		case answered:
			a := e.answer
			if a.Code != 0 {
				return r.refused(a)
			}
			if r.id == "" {
				if a.Job == nil || a.Job.ID == "" {
					return r.fault(errors.New("the answer names no job"))
				}
				r.enqueued(a.Job)
				if r.early != nil && r.early.ID == r.id {
					a.Seat = r.early
				}
			}
			if a.Seat != nil {
				r.seat = a.Seat
				return nil
			}
			r.show(a.QueueLength)
			if first { // from now on only --wait counts
				first = false
				r.limit.Stop()
				if r.o.Most >= 0 {
					r.until(r.start.Add(r.o.Most))
				}
			}
			if again && !given { // the time is over, and this is the last word
				if !hasSeat(a.Job) {
					return r.tooLate()
				}
				given = true
				r.until(time.Now().Add(r.grantTime()))
			}
			after := r.beat()
			switch {
			case a.Job != nil && (a.Job.Phase == view.PhaseEnded || a.Job.Phase == view.PhaseClosing):
				after = 0 // the answer to a submit that was sent again: only a Wait says how it ended
			case hasSeat(a.Job):
				after = troubleTime // the controller still looks what was there before
			}
			r.say(wire.KindWait, turn(), after)
		case seated:
			return nil
		case late:
			switch {
			case given:
			case hasSeat(r.job): // to leave now would give it back
				given = true
				r.until(time.Now().Add(r.grantTime()))
				continue
			case !again && r.id != "" && r.trouble == "" && r.o.Link.State().Up:
				// While an agent looks what was there before, the controller does not say on its own that the job has a seat. So ask.
				again = true
				r.until(time.Now().Add(leaveTime))
				r.say(wire.KindWait, turn(), 0)
				continue
			}
			return r.tooLate()
		case stopped:
			return r.leave()
		case final:
			return r.fault(e.err)
		}
	}
}

func hasSeat(j *view.Job) bool {
	return j != nil && (j.Phase == view.PhaseGranted || j.Phase == view.PhaseRunning)
}

// patience sets the time for the first answer about a job that is there already, counted from since. Such a job keeps its place, so
// only --wait ends the trying.
func (r *runner) patience(since time.Time) {
	r.limit.Stop()
	if r.o.Most < 0 {
		return
	}
	end := r.start.Add(r.o.Most)
	if first := since.Add(firstTime); first.After(end) {
		end = first
	}
	r.until(end)
}

// enter says that the command is about to work in the seat. nil: the controller knows, and the work may start.
func (r *runner) enter() *result {
	since := time.Now()
	if r.o.Lease != "" {
		// A further command in a seat has a name of its own: its end must not give the seat back.
		r.id, r.step, since = r.o.Lease, rand.Text(), r.start
	}
	r.patience(since)
	r.say(wire.KindHold, r.held(), 0)
	for {
		switch e := r.next(); e.what {
		case answered:
			if e.answer.Code != 0 {
				return r.refused(e.answer)
			}
			if e.answer.Seat != nil {
				r.seat = e.answer.Seat
			}
			if r.seat != nil {
				return nil
			}
			r.say(wire.KindHold, r.held(), troubleTime) // the controller still looks what was there before
		case seated:
			r.say(wire.KindHold, r.held(), 0) // a step: the push has no word on whether this command may work there
		case late: // the controller may have the hold: the seat must not wait for a command that is gone
			r.note(r.silence() + ". The work is not started")
			return r.giveBack()
		case stopped:
			return r.giveBack()
		case final:
			return r.fault(e.err)
		}
	}
}

func (r *runner) held() wire.Hold { return wire.Hold{ID: r.id, Step: r.step} }

// leave ends the waiting after a signal.
func (r *runner) leave() *result {
	r.until(time.Now().Add(leaveTime))
	if r.id == "" {
		// The ticket may be there already: then its ID is worth a moment.
		if !r.sent() {
			return &result{state: refused, code: 69}
		}
		e := r.next()
		if e.what != answered || e.answer.Code != 0 || e.answer.Job == nil {
			r.note("stopped before the controller had answered. It may have the request: see dmc mine --project " + r.o.Submit.Project)
			return &result{state: refused, code: 69}
		}
		r.enqueued(e.answer.Job)
	}
	return r.part(false)
}

// part says that this command no longer waits, so that its ticket gets no seat that nobody uses. The ticket keeps its place: without
// a command it is parked after a while, and it ends much later.
//
// The seat may have been given while the leave was on its way. Then the controller has taken it back, except when somebody else
// counts on it: with want that is the end of the waiting like any other, r.seat has it, and the answer is nil.
func (r *runner) part(want bool) *result {
	a, ok := r.last(wire.KindLeave, wire.One{ID: r.id})
	switch {
	case !ok:
		r.note(r.id + ": could not tell the controller; the ticket keeps its place all the same")
	case a.Code == 4 || a.Code == 76, a.Job != nil && (a.Job.Phase == view.PhaseClosing || a.Job.Phase == view.PhaseEnded):
		a.Reason = cmp.Or(a.Reason, "the seat of "+r.id+" came at the same moment and is given back. Ask for a new one")
		return r.over(a)
	case want && hasSeat(a.Job):
		if a, ok = r.last(wire.KindWait, wire.Wait{ID: r.id}); ok && a.Code == 0 && a.Seat != nil {
			r.seat = a.Seat
			return nil
		}
	}
	r.note(fmt.Sprintf("%s keeps its place. Go on with dmc wait %s, or end it with dmc cancel %s", r.id, r.id, r.id))
	return &result{state: queued, code: 75}
}

// doubt looks at the names of the seat before a script gets them. One that begins with - would be an option there: ssh takes
// -oProxyCommand=... for an order. A seat with such a name is given back.
func (r *runner) doubt() *result {
	for _, n := range [][2]string{{"runner", r.seat.Runner}, {"SSH alias", r.seat.SSH}, {"machine", r.seat.Machine}, {"project", r.seat.Project}, {"ID", r.id}} {
		if !strings.HasPrefix(word(n[1]), "-") && !strings.ContainsFunc(n[1], unicode.IsControl) {
			continue
		}
		r.note(fmt.Sprintf("the controller gave a seat with a wrong %s: %s. It is not used. Tell the owner", n[0], word(n[1])))
		out := &result{state: released}
		if r.o.Child != nil {
			out = r.giveBack()
		} else { // nobody holds the seat of dmc lease
			r.until(time.Now().Add(leaveTime))
			if a, ok := r.last(wire.KindRelease, wire.One{ID: r.id}); !ok || a.Code != 0 {
				r.note(cmp.Or(a.Reason, r.id+": could not tell the controller; give the seat back with dmc release "+r.id))
			}
		}
		out.code = 69
		return out
	}
	return nil
}

// giveBack ends a seat, or a step in it, before the work has started. Whether the controller took the Hold is not
// known, so a seat needs both: a Done counts when it did, a leave when it did not. A step must not leave, that would end the seat.
func (r *runner) giveBack() *result {
	r.until(time.Now().Add(leaveTime))
	_, ok := r.last(wire.KindDone, wire.Done{ID: r.id, Step: r.step})
	if r.step != "" { // the seat is still there
		if !ok {
			r.note("could not tell the controller that nothing runs in " + r.id)
			return &result{state: unknown, code: 69}
		}
		return &result{state: released, code: 75}
	}
	if ok {
		_, ok = r.last(wire.KindLeave, wire.One{ID: r.id})
	}
	if !ok {
		r.note(r.id + ": could not tell the controller; give the seat back with dmc release " + r.id)
		return &result{state: unknown, code: 69}
	}
	return &result{state: released, code: 4}
}

// last says something for which there is only the time that is left, or until a second signal.
func (r *runner) last(kind string, body any) (wire.Answer, bool) {
	r.say(kind, body, 0)
	for {
		switch e := r.next(); e.what {
		case answered:
			return e.answer, true
		case late, stopped, final:
			return wire.Answer{}, false
		}
	}
}

// tooLate ends the waiting because its time is over. nil: the seat is there after all.
func (r *runner) tooLate() *result {
	s := r.o.Link.State()
	if s.Up && r.trouble == "" && r.id != "" {
		r.until(time.Now().Add(leaveTime))
		return r.part(r.o.Child == nil)
	}
	r.note(r.silence())
	if r.id != "" {
		return &result{state: queued, code: 69}
	}
	if r.sent() {
		r.note("it may have the request: see dmc mine --project " + r.o.Submit.Project)
	}
	return &result{state: refused, code: 69}
}

// silence says why there was no answer in time.
func (r *runner) silence() string {
	s := r.o.Link.State()
	switch {
	case r.trouble != "":
		return "the controller cannot do it now: " + r.trouble
	case s.Up:
		return "the controller did not answer in time"
	}
	return noController(s)
}

// fault ends the waiting because of an error that stays.
func (r *runner) fault(err error) *result {
	r.note(err.Error())
	out := &result{state: refused, code: 69}
	if errors.Is(err, link.ErrLong) {
		out.code = 2
	}
	if errors.Is(err, link.ErrBye) {
		if s := r.o.Link.State(); s.Err != nil && s.Err.Error() != err.Error() {
			r.note(s.Err.Error())
		}
	}
	if r.id != "" {
		out.state = queued
	}
	return out
}

// refused ends the waiting because the controller said no.
func (r *runner) refused(a wire.Answer) *result {
	if a.Code == 4 || a.Code == 76 {
		return r.over(a)
	}
	reason := cmp.Or(a.Reason, fmt.Sprintf("the controller refuses it with code %d", a.Code))
	if len(a.Choices) > 0 {
		reason, _, _ = strings.Cut(reason, ". ") // behind that stands what now follows, all in one line
	}
	r.note(reason)
	for _, c := range a.Choices {
		for _, b := range c.Blocks {
			r.note("  " + c.Runner + ": " + b.Why)
		}
	}
	if a.Code == 75 { // a newer command waits for the ticket
		return &result{state: queued, code: 75}
	}
	return &result{state: refused, code: a.Code}
}

// over is for a job that has ended before the work started.
func (r *runner) over(a wire.Answer) *result {
	r.note(cmp.Or(a.Reason, r.id+" has ended"))
	if r.nested {
		r.note("DMC_JOB names it. Unset DMC_JOB to ask for a new seat")
	}
	out := &result{state: endState(a, refused), code: a.Code}
	if a.Code == 0 {
		out.code = 4
	}
	return out
}
