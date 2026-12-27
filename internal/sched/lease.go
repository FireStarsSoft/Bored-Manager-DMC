package sched

import (
	"fmt"
	"slices"
	"time"
)

// maxFinished is how many ended jobs are remembered at most, the newest ones: a script that asks and cancels in a loop must
// not make every Snapshot larger.
const maxFinished = 2000

// saveEvery is the longest time without a Save, also when there is no ticket and no seat: a restart takes no more than this from
// an age, a pause with an end or the time that ended jobs are kept.
const saveEvery = 5 * time.Minute

// maxReplaced is how many replaced commands a ticket or a seat remembers, the newest ones.
const maxReplaced = 50

// mostSteps is how many further commands can be in one seat, far above what one build starts at once: each stays in the state.
const mostSteps = 1000

// held: a command works in the seat, or is about to.
func (l *lease) held() bool { return !l.First.IsZero() || len(l.Steps) > 0 }

// forget makes the readings without work start again: only those that follow each other after now count.
func (l *lease) forget() { l.empty, l.quiet = 0, 0 }

// hold is what the seat takes from its machine and from those around it.
func (s *State) hold(l *lease) Amount {
	return Amount{max(l.Given.CPU, l.Use.CPU), max(l.Given.Mem, l.Use.Mem)}
}

// there names the command that does the work of the ticket in the seat, or nothing.
func (l *lease) there() string {
	if l.First.IsZero() {
		return ""
	}
	return l.Holder
}

// see takes in one round of readings. in is nil when the job was not listed; covered tells whether its machine was read.
func (l *lease) see(in *JobReading, covered bool, s *State) {
	if !covered {
		l.forget()
		return
	}
	if in != nil {
		l.Use = in.Use
		l.Peak = Amount{max(l.Peak.CPU, in.Use.CPU), max(l.Peak.Mem, in.Use.Mem)}
	}
	if in != nil && len(in.Work) > 0 {
		l.Work = slices.Clone(in.Work)
		l.forget()
		return
	}
	if l.empty++; l.empty >= s.lay.times.EndReadings {
		l.Work = nil
		if in == nil {
			l.Use = Amount{}
		}
	}
}

// catchUp lets time pass before the event is looked at: commands that said nothing for too long are gone, and a pause with
// an end may be over.
func (t *turn) catchUp() {
	lost := func(sign Point) bool { return t.past(sign, t.lay.times.HolderLost) }
	for i := range t.machines {
		if m := &t.machines[i]; m.Paused && !m.PausedUntil.IsZero() && t.now >= m.PausedUntil {
			m.Paused, m.PausedUntil, t.res.Save = false, 0, true
		}
	}
	for _, k := range slices.Clone(t.tickets) {
		k.waiters = slices.DeleteFunc(k.waiters, func(w waiter) bool {
			if !lost(w.sign) {
				return false
			}
			k.left = max(k.left, w.sign)
			return true
		})
		if !k.Parked && len(k.waiters) == 0 && t.past(k.left, t.lay.times.Grace) {
			k.Parked, k.ParkedAt = true, t.now
			t.changed(k.ID, PhaseParked, "")
		}
		if k.Parked && t.past(k.ParkedAt, t.lay.times.KeepParked) {
			t.endTicket(k, CauseExpired)
		}
	}
	for _, l := range t.leases {
		if !l.First.IsZero() && lost(l.First) {
			l.First, t.res.Save = 0, true
			l.forget() // it may have started work that no reading has shown yet
		}
		l.Steps = slices.DeleteFunc(l.Steps, func(w step) bool {
			if !lost(w.sign) {
				return false
			}
			l.Cut = append(l.Cut, cut{Name: w.Name, Who: w.Who})
			l.forget()
			t.res.Save = true
			return true
		})
		if !t.heard(l.at) {
			l.forget()
		}
		if t.shut(l.at) != nil {
			l.quiet = 0
			for i := range l.Cut {
				l.Cut[i].since = 0
			}
		}
	}
	t.finished = slices.DeleteFunc(t.finished, func(f *finished) bool { return t.past(f.Ended, t.lay.times.KeepFinished) })
	if extra := len(t.finished) - maxFinished; extra > 0 {
		t.finished = slices.Delete(t.finished, 0, extra)
	}
	t.noteClosed()
}

// starts notes the first sign of the work.
func (t *turn) starts(l *lease) {
	if l.Started.IsZero() {
		l.Started, t.res.Save = t.now, true
		if !l.Closing {
			t.changed(l.ID, PhaseRunning, "")
		}
	}
}

// endSeats ends the seats whose work has ended.
func (t *turn) endSeats() {
	idle := t.lay.times.Idle
	for _, l := range slices.Clone(t.leases) {
		if len(l.Work) > 0 {
			t.starts(l)
		}
		shut := t.shut(l.at) != nil
		still := !l.held() && l.empty >= t.lay.times.EndReadings
		if l.held() || shut {
			l.quiet = 0
		} else if still && l.quiet.IsZero() {
			l.quiet = t.now
		}
		l.Cut = slices.DeleteFunc(l.Cut, func(c cut) bool { // one that had its time to come back is forgotten
			over := !shut && !c.since.IsZero() && t.past(c.since, idle)
			t.res.Save = t.res.Save || over
			return over
		})
		for i := range l.Cut {
			if shut {
				l.Cut[i].since = 0
			} else if l.Cut[i].since.IsZero() {
				l.Cut[i].since = t.now
			}
		}
		long := !l.quiet.IsZero() && t.past(l.quiet, idle)
		switch {
		case !t.heard(l.at): // silence does not mean that the work has ended
		case l.Closing:
			if still && len(l.Cut) == 0 {
				t.endLease(l, CauseReleased)
			}
		case long && l.Started.IsZero():
			t.endLease(l, CauseNeverStarted)
		case long:
			t.endLease(l, CauseIdle)
		}
	}
}

// keep asks for a Save when a job has used noticeably more than what was stored of it: a tenth more, and at least a quarter of a
// GiB or half a thread. Without it a restart would forget the peak, and with it the size for the next run. It also asks when
// the last Save is long ago, because a restart goes on from there.
func (t *turn) keep() {
	grown := func(now, kept, least int64) bool { return now-kept >= max(kept/10, least) }
	for _, l := range t.leases {
		if grown(l.Peak.Mem, l.kept.Mem, GiB/4) || grown(l.Peak.CPU, l.kept.CPU, Thread/2) {
			t.res.Save = true
		}
	}
	if t.past(t.saved, saveEvery) {
		t.res.Save = true
	}
	if t.res.Save { // it stores all of them
		t.saved = t.now
		for _, l := range t.leases {
			l.kept = l.Peak
		}
	}
}

func (t *turn) endLease(l *lease, c Cause) *finished {
	t.leases = slices.DeleteFunc(t.leases, func(o *lease) bool { return o == l })
	f := &finished{request: l.request, Runner: l.Runner, Machine: l.Machine, Given: l.Given, Peak: l.Peak, Cause: c, Exit: l.Exit, Granted: l.Granted, Started: l.Started, Ended: t.now}
	t.finish(f)
	return f
}

func (t *turn) endTicket(k *ticket, c Cause) {
	t.tickets = slices.DeleteFunc(t.tickets, func(o *ticket) bool { return o == k })
	t.finish(&finished{request: k.request, Cause: c, Ended: t.now})
}

func (t *turn) finish(f *finished) {
	t.finished = append(t.finished, f)
	t.changed(f.ID, PhaseEnded, f.Cause)
}

// gone answers for a job that is neither a ticket nor a seat.
func (t *turn) gone(id string) string {
	for _, f := range t.finished {
		if f.ID != id {
			continue
		}
		if f.Cause == CauseLost {
			t.refuse(CodeLost, fmt.Sprintf("%s was lost: %s restarted or stopped", id, f.LostWith))
		} else {
			t.refuse(CodeGone, fmt.Sprintf("%s has ended: %s", id, f.Cause))
		}
		return id
	}
	t.refuse(CodeGone, "there is no ticket or seat "+id)
	return ""
}

// elsewhere refuses a command that was typed on another machine than the ticket: it might not reach the runner.
func (t *turn) elsewhere(r *request, from string) bool {
	if from != "" && t.lay.sameTree(r.From, from) {
		return false
	}
	t.refuse(CodeImpossible, fmt.Sprintf("%s was made on %s and can only be used there", r.ID, r.From))
	return true
}

func (ev Wait) apply(t *turn) string {
	if t.ticket(ev.ID) == nil && t.lease(ev.ID) == nil {
		return t.gone(ev.ID)
	}
	t.wait(ev.ID, ev.Who, ev.From, ev.Runs)
	return ev.ID
}

// wait takes in the sign of a command that waits for a ticket, or for a seat that it may have already.
func (t *turn) wait(id, who, from string, runs bool) {
	k, l := t.ticket(id), t.lease(id)
	var r *request
	var replaced []string
	if k != nil {
		r, replaced = &k.request, k.Replaced
	} else {
		r, replaced = &l.request, l.Replaced
	}
	switch {
	case t.elsewhere(r, from):
	case who == "":
		t.refuse(CodeInvalid, "the waiting command has no name")
	case l != nil && l.Closing:
		t.refuse(CodeGone, id+" is closing")
	case runs && slices.Contains(replaced, who):
		t.replaced(id)
	case l != nil:
		if by := l.there(); runs && by != "" && by != who {
			t.refuse(CodeHeld, "another command has the seat "+id+" already") // its name stays unsaid, here and below: see Hold
		} else if by == who {
			l.First = t.now
		}
	default:
		if runs && k.Worker != who {
			t.replace(k)
			k.Worker, t.res.Save = who, true
		}
		w := waiter{who, t.now, runs}
		if i := slices.IndexFunc(k.waiters, func(o waiter) bool { return o.who == who }); i >= 0 {
			k.waiters[i] = w
		} else {
			k.waiters = append(k.waiters, w)
		}
		if k.Parked {
			k.Parked, k.ParkedAt = false, 0
			t.changed(k.ID, PhaseQueued, "")
		}
	}
}

// replaced refuses a command that another one has replaced. That one may have worked in the seat and be gone again, so this holds
// also while nobody is there.
func (t *turn) replaced(id string) {
	t.refuse(CodeReplaced, "another command has taken the place of this one for "+id)
}

// replace takes the place of the command that came to do the work before. It is remembered, because it may only be asleep.
func (t *turn) replace(k *ticket) {
	if k.Worker == "" {
		return
	}
	k.Replaced = remember(k.Replaced, k.Worker)
	k.waiters = slices.DeleteFunc(k.waiters, func(w waiter) bool {
		if w.runs {
			t.res.Replaced = w.who
		}
		return w.runs
	})
}

// remember adds a command to the replaced ones, and forgets the oldest when there are too many.
func remember(replaced []string, who string) []string {
	replaced = append(replaced, who)
	return slices.Delete(replaced, 0, max(0, len(replaced)-maxReplaced))
}

func (ev Leave) apply(t *turn) string {
	k := t.ticket(ev.ID)
	if k == nil {
		if t.lease(ev.ID) == nil {
			return t.gone(ev.ID)
		}
		return ev.ID
	}
	n := len(k.waiters)
	k.waiters = slices.DeleteFunc(k.waiters, func(w waiter) bool { return w.who == ev.Who })
	if len(k.waiters) < n {
		k.left = t.now
	}
	return ev.ID
}

// seat finds the seat that a command works in. nil: the event is answered already.
func (t *turn) seat(id, who string) (l *lease, answer string) {
	l = t.lease(id)
	switch {
	case l == nil && t.ticket(id) == nil:
		return nil, t.gone(id)
	case l == nil:
		t.refuse(CodeInvalid, id+" still waits for its seat")
		return nil, id
	case who == "":
		t.refuse(CodeInvalid, "the command has no name")
		return nil, id
	}
	return l, id
}

func (ev Hold) apply(t *turn) string {
	l, id := t.seat(ev.ID, ev.Who)
	if l == nil || t.elsewhere(&l.request, ev.From) {
		return id
	}
	at := slices.IndexFunc(l.Steps, func(w step) bool { return w.Name == ev.Step })
	off := slices.IndexFunc(l.Cut, func(c cut) bool { return c.Name == ev.Step })
	switch {
	case ev.Step == "" && l.Closing:
		t.refuse(CodeGone, id+" is closing")
		return id
	case ev.Step == "" && slices.Contains(l.Replaced, ev.Who):
		t.replaced(id)
		return id
	case ev.Step == "":
		by := l.there()
		if by != "" && by != ev.Who {
			t.refuse(CodeHeld, "another command works in "+id+" already")
			return id
		}
		if by == "" {
			if l.Holder != "" && l.Holder != ev.Who { // it may come back, or never have heard that the seat was its own
				l.Replaced = remember(l.Replaced, l.Holder)
			}
			l.Holder, t.res.Save = ev.Who, true
		}
		l.First = t.now
	case at >= 0:
		if by := l.Steps[at].Who; by != ev.Who {
			t.refuse(CodeHeld, fmt.Sprintf("another command works in %s as %s already", id, ev.Step))
			return id
		}
		l.Steps[at].sign = t.now
	case off < 0 && l.Closing:
		t.refuse(CodeGone, id+" is closing")
		return id
	case len(ev.Step) > LongestName:
		t.refuse(CodeInvalid, fmt.Sprintf("the name of the step has more than %d bytes", LongestName))
		return id
	case off < 0 && len(l.Steps)+len(l.Cut) >= mostSteps:
		t.refuse(CodeInvalid, fmt.Sprintf("%d further commands work in %s already, more are not taken", mostSteps, id))
		return id
	default:
		l.Steps = append(l.Steps, step{ev.Step, ev.Who, t.now})
		if off >= 0 {
			l.Cut = slices.Delete(l.Cut, off, off+1)
		}
		t.res.Save = true
	}
	t.starts(l)
	return id
}

func (ev Done) apply(t *turn) string {
	l, id := t.seat(ev.ID, ev.Who)
	if l == nil {
		return id
	}
	if ev.Step == "" {
		if by := l.there(); by != "" && by != ev.Who {
			t.refuse(CodeHeld, "another command works in "+id+", not this one")
			return id
		}
		if l.Holder != ev.Who {
			return id // it was followed by another one, or it never had the seat
		}
		if !l.Closing {
			l.Exit = copied(ev.Exit)
		}
		if !l.First.IsZero() {
			l.First = 0
			l.forget()
		}
		t.close(l)
		return id
	}
	if at := slices.IndexFunc(l.Steps, func(w step) bool { return w.Name == ev.Step }); at >= 0 {
		if by := l.Steps[at].Who; by != ev.Who {
			t.refuse(CodeHeld, fmt.Sprintf("another command works in %s as %s, not this one", id, ev.Step))
			return id
		}
		l.Steps, t.res.Save = slices.Delete(l.Steps, at, at+1), true
		l.forget()
	}
	if off := slices.IndexFunc(l.Cut, func(c cut) bool { return c.Name == ev.Step && c.Who == ev.Who }); off >= 0 {
		l.Cut, t.res.Save = slices.Delete(l.Cut, off, off+1), true
	}
	return id
}

// close starts the end of a seat. Only readings from now on show that no work is left. The time that a step which was cut
// off has to come back goes on.
func (t *turn) close(l *lease) {
	if !l.Closing {
		l.Closing = true
		l.empty = 0
		t.changed(l.ID, PhaseClosing, "")
	}
}

// copied keeps the state apart from what the caller has.
func copied(v *int64) *int64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func (ev Release) apply(t *turn) string {
	l := t.lease(ev.ID)
	switch {
	case l == nil && t.ticket(ev.ID) == nil:
		return t.gone(ev.ID)
	case l == nil:
		t.refuse(CodeInvalid, ev.ID+" still waits for its seat: cancel it")
	case l.held():
		t.refuse(CodeHeld, "a command still works in "+ev.ID)
	default:
		if len(l.Cut) > 0 {
			l.Cut, t.res.Save = nil, true
		}
		t.close(l)
	}
	return ev.ID
}

func (ev Cancel) apply(t *turn) string {
	if k := t.ticket(ev.ID); k != nil {
		t.endTicket(k, CauseCancelled)
		return ev.ID
	}
	if t.lease(ev.ID) == nil {
		return t.gone(ev.ID)
	}
	t.refuse(CodeInvalid, ev.ID+" has its seat already: release it")
	return ev.ID
}

func (ev Drop) apply(t *turn) string {
	if k := t.ticket(ev.ID); k != nil {
		t.endTicket(k, CauseDropped)
	} else if l := t.lease(ev.ID); l != nil {
		t.measureAgain(l.at)
		t.endLease(l, CauseDropped)
	} else {
		return t.gone(ev.ID)
	}
	return ev.ID
}
