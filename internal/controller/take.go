package controller

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/FireStarsSoft/DevMachinesController/internal/board"
	"github.com/FireStarsSoft/DevMachinesController/internal/sched"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// take answers one line in the loop. [Controller.listen] has looked at the role already.
func (c *Controller) take(k *conn, l wire.Line) {
	if !c.conns[k] {
		return // a newer connection has replaced it while the line was on its way
	}
	if why := c.foreign(k, l); why != "" {
		k.answer(l.N, wire.Answer{Code: int(sched.CodeImpossible), Reason: why})
		return
	}
	c.by = k
	a := c.handle(k, l)
	c.by = nil
	k.answer(l.N, a)
	c.settle() // only now: the lines take as long as the state
}

// handle does what a line asks for.
func (c *Controller) handle(k *conn, l wire.Line) wire.Answer {
	switch l.Kind {
	case wire.KindSubmit:
		return c.submit(k, l)
	case wire.KindWait:
		return c.wait(k, l)
	case wire.KindLeave:
		return c.giveUp(k, l)
	case wire.KindHold:
		return c.hold(k, l)
	case wire.KindDone:
		return c.done(k, l)
	case wire.KindRelease:
		return c.one(l, func(id string) sched.Event { return sched.Release{ID: id} })
	case wire.KindCancel:
		return c.one(l, func(id string) sched.Event { return sched.Cancel{ID: id} })
	case wire.KindDrop:
		return c.drop(k, l)
	case wire.KindPause:
		return c.pause(k, l)
	case wire.KindAllow:
		return c.allow(k, l)
	case wire.KindReport:
		return c.report(k, l)
	case wire.KindSeen:
		return c.seen(l)
	case wire.KindLimited:
		return c.limited(l)
	}
	return wire.Answer{Code: codeInvalid, Reason: fmt.Sprintf("this controller does not know %q", l.Kind)} // wire.May has more than this
}

// foreign says why a connection may not speak of the job that a line names. A key with a machine speaks only for that one and what
// is inside it: CI for the jobs that were typed there, an agent for the seats there. Every line that names a job has its ID in the
// same field, and it is read here as it is read later; a body that cannot be read, or a job that is not known, is refused there.
func (c *Controller) foreign(k *conn, l wire.Line) string {
	if k.gate.Role == wire.Owner {
		return ""
	}
	var one wire.One
	if json.Unmarshal(l.Body, &one) != nil || one.ID == "" {
		return ""
	}
	j, known := c.now.Load().State.Job(one.ID)
	if !known {
		return ""
	}
	where, what := j.From, "was asked for on"
	if k.gate.Role == wire.Agent {
		where, what = j.Machine, "has its seat on"
	}
	if c.inside(where, k.gate.Machine) {
		return ""
	}
	return fmt.Sprintf("%s %s %s, and this key speaks only for %s", j.ID, what, cmp.Or(where, "no machine"), k.gate.Machine)
}

// body reads the body of a line. problem is empty when it could be read.
func body[T any](l wire.Line) (v T, problem string) {
	if err := json.Unmarshal(l.Body, &v); err != nil {
		return v, fmt.Sprintf("the body of %q cannot be read: %v", l.Kind, err)
	}
	return v, ""
}

// report takes in one round of an agent.
func (c *Controller) report(k *conn, l wire.Line) wire.Answer {
	r, problem := body[wire.Report](l)
	root := k.gate.Machine
	var killed map[string]map[string]int64
	used := false
	res, err := c.change(func(n *board.Now) sched.Result {
		res := sched.Result{Code: sched.CodeInvalid, Reason: problem}
		if problem == "" {
			res = apply(n, c.event(k, r))
		}
		n.Live = copied(n.Live)
		if used = len(res.Used) > 0; used {
			// Of a report that names a twin only the other machines count, here as in package sched.
			r.Readings = slices.DeleteFunc(r.Readings, func(in wire.Reading) bool { return !slices.Contains(res.Used, in.Machine) })
			r.NotRunning = slices.DeleteFunc(r.NotRunning, func(m string) bool { return !slices.Contains(res.Used, m) })
			seen(n, r)
			killed = c.kills(n, r)
		}
		n.Live.Agents[root] = board.Heard{Version: k.hello.Version, Refused: res.Reason}
		return res
	})
	if err != nil {
		return unstored(err)
	}
	if used {
		k.reported = true
		maps.Copy(c.oom, killed)
		for _, in := range r.Readings {
			c.used[in.Machine] = in.Used
		}
	}
	return wire.Answer{Code: int(res.Code), Reason: res.Reason}
}

// event makes the report that package sched knows. That one refuses it when it names a machine of another agent.
func (c *Controller) event(k *conn, r wire.Report) sched.Report {
	ev := sched.Report{Machine: k.gate.Machine, NewConnection: !k.reported, NotRunning: r.NotRunning}
	for _, in := range r.Readings {
		ev.Readings = append(ev.Readings, sched.Reading{Machine: in.Machine, Boot: in.Boot, Docker: in.Docker,
			Total: sched.Level(in.Total), Used: sched.Level(in.Used), FreeDisk: in.Disk, TempC: in.TempC})
	}
	for _, t := range r.Troubles {
		ev.Troubles = append(ev.Troubles, sched.Trouble(t))
	}
	if k.outdated {
		ev.Troubles = nil // in their place: of two for one machine the whole report would be refused
		for _, w := range c.watched(k.gate.Machine) {
			if !slices.Contains(r.NotRunning, w.Name) {
				ev.Troubles = append(ev.Troubles, sched.Trouble{Machine: w.Name, Reason: "its agent needs an update"})
			}
		}
	}
	for _, w := range r.Works {
		j := sched.JobReading{ID: w.ID, Use: sched.Amount(w.Use)}
		for _, p := range w.Parts {
			j.Work = append(j.Work, p.Name)
		}
		ev.Jobs = append(ev.Jobs, j)
	}
	return ev
}

// seen puts the work of a report that was used in the place of what was seen on the same machines before. Of a machine that was not
// read, the last work stays, as in package sched.
func seen(n *board.Now, r wire.Report) {
	read := slices.Clone(r.NotRunning)
	for _, in := range r.Readings {
		read = append(read, in.Machine)
	}
	here := func(id string) bool {
		j, known := n.State.Job(id)
		return !known || j.Phase == sched.PhaseEnded || slices.Contains(read, j.Machine)
	}
	maps.DeleteFunc(n.Live.Parts, func(id string, _ []view.Part) bool { return here(id) })
	for _, w := range r.Works {
		if j, _ := n.State.Job(w.ID); j.Phase != sched.PhaseEnded && slices.Contains(read, j.Machine) {
			n.Live.Parts[w.ID] = w.Parts
		}
	}
	n.Live.Strays = slices.DeleteFunc(n.Live.Strays, func(s view.Stray) bool { return slices.Contains(read, s.Machine) })
	for _, s := range r.Strays {
		if slices.Contains(read, s.Machine) {
			n.Live.Strays = append(n.Live.Strays, s)
		}
	}
	at := func(s view.Stray) int {
		return slices.IndexFunc(n.Conf.Sched.Machines, func(m sched.MachineConfig) bool { return m.Name == s.Machine })
	}
	// Whichever agent spoke last, the list looks the same.
	slices.SortStableFunc(n.Live.Strays, func(a, b view.Stray) int { return cmp.Compare(at(a), at(b)) })
}

// copied returns a Live whose lists can be changed.
func copied(l *board.Live) *board.Live {
	return &board.Live{Agents: maps.Clone(l.Agents), Parts: maps.Clone(l.Parts), Strays: slices.Clone(l.Strays)}
}
