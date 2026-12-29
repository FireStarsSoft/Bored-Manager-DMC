package controller

import (
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/board"
	"github.com/FireStarsSoft/DevMachinesController/internal/sched"
	"github.com/FireStarsSoft/DevMachinesController/internal/store"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// The words of a view.Moment that are no phase.
const (
	commandGone = "command-gone"
	commandBack = "command-back"
	replaced    = "replaced"
	stepBegan   = "step"
	stepEnded   = "step-ended"
)

// edited puts a copy of the Side into n that can be changed: its map and its list of Allow, not what is in an Extra.
func edited(n *board.Now) *board.Side {
	s := *n.Side
	if s.Jobs = maps.Clone(s.Jobs); s.Jobs == nil {
		s.Jobs = map[string]board.Extra{}
	}
	s.Allow = slices.Clone(s.Allow)
	n.Side = &s
	return n.Side
}

// happened puts the steps of all jobs into the Side and returns them as lines for the history. What the state alone does not know
// comes from two places: which commands are there is compared with the state before; that one was replaced is in the result.
func (c *Controller) happened(old, n *board.Now, res sched.Result) (out []store.Event) {
	if n.State == old.State {
		return nil
	}
	var side *board.Side
	note := func(id, what, text string) {
		j, known := n.State.Job(id)
		if !known {
			return
		}
		if side == nil {
			side = edited(n)
		}
		at, x := n.Made.UTC().Round(0).Truncate(time.Millisecond), side.Jobs[id]
		x.Moments = board.Shorten(append(slices.Clone(x.Moments), view.Moment{Time: at, What: what, Text: text}))
		side.Jobs[id] = x
		e := store.Event{Time: at, What: what, Job: id, Machine: j.Machine, Project: j.Project, Text: text}
		if c.by != nil && id == res.Job.ID {
			e.From, e.Role = c.by.hello.Machine, string(c.by.gate.Role)
		}
		out = append(out, e)
	}
	for _, ch := range res.Changes {
		text := ""
		switch j, _ := n.State.Job(ch.ID); ch.Phase {
		case sched.PhaseGranted:
			text = j.Why
		case sched.PhaseEnded:
			if text = view.Result(string(j.Cause), !j.Started.IsZero(), j.Exit); j.Cause == sched.CauseLost {
				text += ": " + j.LostWith + " restarted or stopped"
			}
		}
		note(ch.ID, string(ch.Phase), text)
	}
	for _, id := range c.seated {
		was, _ := old.State.Job(id)
		j, _ := n.State.Job(id)
		switch {
		case j.Phase == sched.PhaseClosing || j.Phase == sched.PhaseEnded:
		case was.Holder != "" && j.Holder == "":
			note(id, commandGone, "")
		case was.Holder == "" && j.Holder != "" && last(n.Side.Jobs[id].Moments, commandGone, commandBack) == commandGone:
			note(id, commandBack, "")
		}
		if j.Phase == sched.PhaseEnded {
			continue
		}
		for _, s := range j.Steps {
			if !slices.Contains(was.Steps, s) {
				note(id, stepBegan, s)
			}
		}
		for _, s := range was.Steps {
			if !slices.Contains(j.Steps, s) {
				note(id, stepEnded, s)
			}
		}
	}
	if res.Replaced != "" {
		note(res.Job.ID, replaced, "")
	}
	return out
}

// last returns the newest of these words in a list of steps, or nothing.
func last(steps []view.Moment, words ...string) string {
	for _, m := range slices.Backward(steps) {
		if slices.Contains(words, m.What) {
			return m.What
		}
	}
	return ""
}

// forget takes the ended jobs whose lines are written out of the Side. It waits for a state that is stored anyway: until then they
// do no harm.
func (c *Controller) forget(n *board.Now) {
	if len(c.written) > 0 {
		side := edited(n)
		maps.DeleteFunc(side.Jobs, func(id string, _ board.Extra) bool { return c.written[id] })
	}
}

// ---- what an agent says of one job ----

// seat finds the job of a line from an agent. [Controller.foreign] has looked at its machine already.
func seat(n *board.Now, id string) (sched.Job, sched.Result) {
	j, known := n.State.Job(id)
	switch {
	case !known || j.Phase == sched.PhaseEnded:
		return j, sched.Result{Code: sched.CodeGone, Reason: "there is no seat " + id}
	case j.Machine == "":
		return j, sched.Result{Code: sched.CodeInvalid, Reason: id + " still waits for its seat"}
	}
	return j, sched.Result{}
}

// seen stores which containers had a fixed name of the job before its seat. The first answer counts: a later one can have those of
// the job itself.
func (c *Controller) seen(l wire.Line) wire.Answer {
	s, problem := body[wire.Seen](l)
	if problem == "" && s.Containers == nil {
		problem = "the containers are missing: [] when there is none"
	}
	// None is left out: it would count as one of the job, and get its limit. Refused, the job starts all the same, and nothing with such a name
	// is taken for its work: see given.
	if long := func(id string) bool { return len(id) > mostName }; problem == "" && (len(s.Containers) > mostParts || slices.ContainsFunc(s.Containers, long)) {
		problem = fmt.Sprintf("at most %d containers can be named, each with an ID of at most %d bytes", mostParts, mostName)
	}
	return c.edit(problem, func(n *board.Now) sched.Result {
		_, res := seat(n, s.ID)
		if x := n.Side.Jobs[s.ID]; res.Code == sched.CodeOK && x.Old == nil {
			x.Old = s.Containers
			edited(n).Jobs[s.ID] = x
		}
		return res
	})
}

// limited stores that dmc has set a limit, or could not. Of two lines about one container the later one counts, so both stay in
// their order; one that is said again is there already.
func (c *Controller) limited(l wire.Line) wire.Answer {
	s, problem := body[wire.Limited](l)
	if problem == "" && s.Container == "" {
		problem = "the container is missing"
	}
	return c.edit(problem, func(n *board.Now) sched.Result {
		_, res := seat(n, s.ID)
		x, one := n.Side.Jobs[s.ID], board.Limit{Container: short(s.Container), Name: short(s.Name), Limit: s.Limit, Error: cut(s.Error)}
		for _, known := range slices.Backward(x.Limits) {
			if known.Container == one.Container {
				if known == one {
					return res
				}
				break
			}
		}
		if res.Code == sched.CodeOK {
			x.Limits = append(slices.Clone(x.Limits), one)
			x.Limits = x.Limits[max(0, len(x.Limits)-mostLimits):]
			edited(n).Jobs[s.ID] = x
		}
		return res
	})
}

// edit answers a line that changes only what stands beside the state.
func (c *Controller) edit(problem string, f func(n *board.Now) sched.Result) wire.Answer {
	if problem != "" {
		return wire.Answer{Code: codeInvalid, Reason: problem}
	}
	res, err := c.change(f)
	if err != nil {
		return unstored(err)
	}
	return wire.Answer{Code: int(res.Code), Reason: res.Reason}
}

// ---- killed for memory ----

// kills counts how often something of a job was killed for memory. The number of a container begins again when it is made again, and is
// gone with it, so what was seen before stays in the sum. Only a job on a machine with a reading in this report counts: an agent has
// nothing to say of the others. It returns the numbers of this round: [Controller.report] keeps them once the sum is stored.
//
// A name whose number is 0 is not kept, because it counts the same as one that was never seen. So only a job of which more than mostParts
// containers were killed, each with a name of its own, comes to the bound. Then the names that are not in this report are forgotten: when one
// of them comes back with its old number, that is counted a second time. The sum is too high then, never too low.
func (c *Controller) kills(n *board.Now, r wire.Report) map[string]map[string]int64 {
	next := map[string]map[string]int64{}
	for _, w := range r.Works {
		j, res := seat(n, w.ID)
		if res.Code != sched.CodeOK || !slices.ContainsFunc(r.Readings, func(in wire.Reading) bool { return in.Machine == j.Machine }) {
			continue
		}
		before, known := c.oom[w.ID]
		now, x := maps.Clone(before), n.Side.Jobs[w.ID]
		if now == nil {
			now = map[string]int64{}
		}
		sum, all := x.OOM, int64(0)
		for _, p := range w.Parts {
			count := max(p.OOM, 0)
			all += count
			if count >= before[p.Name] {
				sum += count - before[p.Name]
			} else {
				sum += count
			}
			if now[p.Name] = count; count == 0 {
				delete(now, p.Name)
			}
		}
		if len(now) > mostParts {
			maps.DeleteFunc(now, func(name string, _ int64) bool {
				return !slices.ContainsFunc(w.Parts, func(p view.Part) bool { return p.Name == name })
			})
		}
		if !known { // the first look since the start: what is stored may have these already
			sum = max(x.OOM, all)
		}
		if sum != x.OOM {
			x.OOM = sum
			edited(n).Jobs[w.ID] = x
		}
		next[w.ID] = now
	}
	return next
}

// ---- dmc allow ----

// approved is the configuration for package sched: that of the file with what dmc allow has added, and with the machines that are untested.
// One without a runner is not: it can have a mark too, and takes no jobs anyway. With its first runner the mark counts.
func (c *Controller) approved(n *board.Now) sched.Config {
	conf := c.o.Conf.Sched
	conf.Machines = slices.Clone(conf.Machines)
	for i := range conf.Machines {
		name := conf.Machines[i].Name
		conf.Machines[i].Untested = slices.Contains(n.Untested, name) && conf.TakesJobs(name)
	}
	conf.Runners = slices.Clone(conf.Runners)
	for i := range conf.Runners {
		r := &conf.Runners[i]
		r.Allow = slices.Clone(r.Allow)
		for _, a := range n.Side.Allow {
			if a.Machine == r.Machine && !over(a, n.Made) && !slices.Contains(r.Allow, a.Project) {
				r.Allow = append(r.Allow, a.Project)
			}
		}
	}
	return conf
}

// over says whether the time of an Allow is over, by the wall clock: a person has named a day.
func over(a board.Allow, now time.Time) bool { return !a.Until.IsZero() && !a.Until.After(now) }

// expire ends what dmc allow gave until now, and returns it as lines for the history. It comes before the event, so that this one gives
// no seat any more that follows from it.
func (c *Controller) expire(n *board.Now) (res sched.Result, gone []store.Event, err error) {
	for _, a := range n.Side.Allow {
		if over(a, n.Made) {
			gone = append(gone, store.Event{Time: n.Made.UTC().Round(0), What: "allow", Machine: a.Machine, Project: a.Project, Text: "its time is over"})
		}
	}
	if gone == nil {
		return res, nil, nil
	}
	side := edited(n)
	side.Allow = slices.DeleteFunc(side.Allow, func(a board.Allow) bool { return over(a, n.Made) })
	res, err = c.reconfigure(n)
	return res, gone, err
}

// reconfigure gives the runners of now to package sched, and which machines are untested. It looks at the whole queue with that.
func (c *Controller) reconfigure(n *board.Now) (res sched.Result, err error) {
	next, res, err := n.State.Reconfigure(n.Clock.At(n.Made), c.approved(n))
	if err != nil { // nothing else is another, so it does not happen
		return res, fmt.Errorf("the approvals and the untested machines cannot be used: %w", err)
	}
	n.State = next
	return res, nil
}
