package board

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// mostMoments is how many steps of a job are kept.
const mostMoments = 20

// Shorten returns the steps of a job that are kept: the newest, and always the first of those from which its times and the reason of
// its seat are read. steps stays as it was.
func Shorten(steps []view.Moment) []view.Moment {
	over := len(steps) - mostMoments
	if over <= 0 {
		return steps
	}
	var out []view.Moment
	seen := map[string]bool{view.PhaseQueued: false, view.PhaseGranted: false, view.PhaseRunning: false}
	for _, m := range steps {
		had, needed := seen[m.What]
		if needed && !had {
			seen[m.What] = true
		} else if over > 0 {
			over--
			continue
		}
		out = append(out, m)
	}
	return out
}

// Job returns one job as an answer or a push gives it, without Moments, Earlier and HoldsUp: that one takes a look at all others. It
// knows no history, so the caller adds [Notice] to the answer to a submit.
func Job(n *Now, id string) (view.Job, bool) {
	j, known := n.State.Job(id)
	if !known {
		return view.Job{}, false
	}
	v := n.job(j)
	if j.Position > 0 {
		v.Choices = n.choices(id)
	}
	return v, true
}

// split returns the jobs with a seat in the order they got it, and the queue.
func split(n *Now) (running, waiting []view.Job) {
	running, waiting = []view.Job{}, []view.Job{}
	for _, j := range n.State.Jobs() {
		switch j.Phase {
		case sched.PhaseEnded:
		case sched.PhaseQueued, sched.PhaseParked:
			waiting = append(waiting, n.job(j))
		default:
			running = append(running, n.job(j))
		}
	}
	for i := range min(len(waiting), mostChoices) {
		waiting[i].Choices, waiting[i].HoldsUp = n.choices(waiting[i].ID), []view.HeldUp{}
	}
	for _, j := range waiting {
		for _, c := range j.Choices {
			for _, b := range c.Blocks {
				if b.Kind != string(sched.BlockDelays) {
					continue
				}
				if i := slices.IndexFunc(waiting, func(o view.Job) bool { return o.ID == b.Job }); i >= 0 {
					waiting[i].HoldsUp = append(waiting[i].HoldsUp, view.HeldUp{ID: j.ID, Name: j.Name, Runner: c.Runner})
				}
			}
		}
	}
	return running, waiting
}

// live is split with what the history knows.
func live(n *Now, p Past) (running, waiting []view.Job) {
	running, waiting = split(n)
	for _, jobs := range [][]view.Job{running, waiting} {
		for i := range jobs {
			if w, known := p.Work(jobs[i].Project, jobs[i].Name); known {
				if text := Notice(jobs[i].Asked, w); text != "" {
					jobs[i].Notices = append(jobs[i].Notices, text)
				}
			}
		}
	}
	return running, waiting
}

// Notice says that a request is for more than twice the highest use of earlier runs of the same work, or nothing.
func Notice(asked view.Amount, w view.Work) string {
	var wants, used []string
	if w.Peak.CPU > 0 && asked.CPU > 2*w.Peak.CPU {
		wants, used = append(wants, short(view.Threads(asked.CPU))+" threads"), append(used, short(view.Threads(w.Peak.CPU))+" threads")
	}
	if w.Peak.Mem > 0 && asked.Mem > 2*w.Peak.Mem {
		wants, used = append(wants, short(view.GiB(asked.Mem))+" GiB"), append(used, short(view.GiB(w.Peak.Mem))+" GiB")
	}
	if wants == nil {
		return ""
	}
	runs := "last run"
	if w.Runs > 1 {
		runs = fmt.Sprintf("last %d runs", min(w.Runs, 5))
	}
	return fmt.Sprintf("it asks for %s; the %s used at most %s", strings.Join(wants, " and "), runs, strings.Join(used, " and "))
}

func short(number string) string { return strings.TrimSuffix(number, ".0") }

// job puts a job of the state together with what stands beside it.
func (n *Now) job(j sched.Job) view.Job {
	extra := n.Side.Jobs[j.ID]
	v := view.Job{
		ID: j.ID, Project: j.Project, Name: j.Name, Description: j.Description, From: j.From, Important: j.Important, Reason: j.Reason,
		Need: j.Need, Only: j.Only, Phase: string(j.Phase), Exit: j.Exit, Lost: j.LostWith, Why: j.Why,
		Asked: view.Amount(j.Asked), Runner: j.Runner, Machine: j.Machine, OOM: extra.OOM, Command: j.Held, Sign: n.wall(j.Sign), Position: j.Position,
		Notices: j.Notices, Overheated: j.Overheated,
		Arrived: n.when(j.ID, view.PhaseQueued, j.Arrived), Granted: n.when(j.ID, view.PhaseGranted, j.Granted),
		Started: n.when(j.ID, view.PhaseRunning, j.Started), Ended: n.when(j.ID, view.PhaseEnded, j.Ended), Expires: n.wall(j.Expires),
	}
	end := n.Clock.At(n.Made)
	if !j.Ended.IsZero() {
		end = j.Ended
	}
	if !j.Started.IsZero() {
		v.Ran = seconds(end.Sub(j.Started))
	}
	if !j.Granted.IsZero() {
		given := view.Amount(j.Given)
		v.Given, end = &given, j.Granted
	}
	v.Waited = seconds(end.Sub(j.Arrived))
	// Without visible work there is nothing to measure, and 0 would look like a job that does nothing.
	if seen := n.Live.Parts[j.ID]; len(j.Work) > 0 && (len(seen) == 0 || slices.ContainsFunc(seen, func(p view.Part) bool { return p.Kind != view.PartHeld })) {
		used := view.Amount(j.Used)
		v.Used = &used
	}
	if j.Peak != (sched.Amount{}) {
		peak := view.Amount(j.Peak)
		v.Peak = &peak
	}
	switch j.Phase {
	case sched.PhaseEnded:
		v.Result = view.Result(string(j.Cause), !j.Started.IsZero(), j.Exit)
		// The state no longer knows why it got this runner.
		if i := slices.IndexFunc(extra.Moments, func(m view.Moment) bool { return m.What == view.PhaseGranted }); i >= 0 {
			v.Why = extra.Moments[i].Text
		}
	case sched.PhaseQueued, sched.PhaseParked:
		v.Command, v.Notices = !j.Sign.IsZero(), list(j.Notices)
	default:
		v.Parts, v.Notices = parts(n.Live.Parts[j.ID], extra.Limits), list(j.Notices)
		h := n.Live.Held[j.ID]
		v.Cut, v.Suspends, v.Suspended, v.Ends = h.Cut, h.Suspends, h.Suspended, h.Ends
		v.Held, v.Drive = h.Then, h.Drive
	}
	return v
}

// when is the time of day of a step, the first one with that name: a parked job is queued again when a command comes back. The Side has
// noted it when it happened, and the point alone gives a wrong one after a restart.
func (n *Now) when(id, what string, p sched.Point) time.Time {
	at, steps := n.wall(p), n.Side.Jobs[id].Moments
	i := slices.IndexFunc(steps, func(m view.Moment) bool { return m.What == what })
	if p.IsZero() || i < 0 {
		return at
	}
	return day(steps[i].Time)
}

// parts are what is seen of a job, with the one who set each limit.
func parts(seen []view.Part, limits []Limit) []view.Part {
	out := []view.Part{}
	for _, p := range seen {
		if p.Limit != nil && *p.Limit != (view.Amount{}) {
			p.LimitBy = "job"
			for _, l := range limits { // a container that was made again has a later one
				if l.Name == p.Name && l.Error == "" {
					p.LimitBy = "dmc"
				} else if l.Name == p.Name {
					p.LimitBy = "job"
				}
			}
		}
		out = append(out, p)
	}
	return out
}
