package sched

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// A request counts as too large when it is more than wasteful times the highest use. That is only said once the job has
// run for settled, or has ended: before, it may not have come to its largest part yet.
const (
	wasteful = 3
	settled  = 30 * time.Minute
)

func (r *request) view() Job {
	return Job{ID: r.ID, Project: r.Project, Name: r.Name, Description: r.Description, From: r.From, Important: r.Important, Reason: r.Reason,
		Asked: r.Asked, CPUMax: r.CPUMax, MemMax: r.MemMax, MemSoft: r.MemSoft, Arrived: r.Arrived,
		Only: r.Only, Need: slices.Clone(r.Need), Containers: slices.Clone(r.Containers), ComposeProject: r.ComposeProject}
}

// tooMuch says that a job asked for far more than it used.
func (r *request) tooMuch(peak Amount) string {
	var parts []string
	if peak.CPU > 0 && r.Asked.CPU > wasteful*peak.CPU {
		parts = append(parts, fmt.Sprintf("%s threads, more than %d times its highest use of %s", threads(r.Asked.CPU), wasteful, threads(peak.CPU)))
	}
	if peak.Mem > 0 && r.Asked.Mem > wasteful*peak.Mem {
		parts = append(parts, fmt.Sprintf("%s, more than %d times its highest use of %s", gib(r.Asked.Mem), wasteful, gib(peak.Mem)))
	}
	if parts == nil {
		return ""
	}
	return "it asked for " + strings.Join(parts, ", and for ")
}

// everything names what the request takes completely on a machine or one around it, or nothing.
func (s *State) everything(r *request, at int) string {
	var parts []string
	for _, m := range s.lay.machines[at].path {
		if !s.machines[m].known() {
			continue
		}
		size, name := s.size(m), s.lay.machines[m].Name
		if r.Asked.CPU >= size.CPU {
			parts = append(parts, fmt.Sprintf("all %s threads that %s has for jobs", threads(size.CPU), name))
		}
		if r.Asked.Mem >= size.Mem {
			parts = append(parts, fmt.Sprintf("all %s of memory that %s has for jobs", gib(size.Mem), name))
		}
		if s.lay.machines[m].CountCommit && r.Asked.Mem >= size.Commit {
			parts = append(parts, fmt.Sprintf("all %s of commit that %s has for jobs", gib(size.Commit), name))
		}
	}
	if parts == nil {
		return ""
	}
	return "it asks for " + strings.Join(parts, " and ") + ": it fits only while nothing else runs there"
}

func (s *State) viewTicket(k *ticket, place int) Job {
	j := k.request.view()
	j.Phase, j.Why, j.Position = PhaseQueued, k.why, place
	if k.Parked {
		j.Phase, j.Expires = PhaseParked, k.ParkedAt.Add(s.lay.times.KeepParked)
	}
	for _, w := range k.waiters {
		j.Sign = max(j.Sign, w.sign)
	}
	var all []string
	for _, o := range s.options(&k.request) {
		if o.miss != nil {
			continue
		}
		why := s.everything(&k.request, o.runner.machine)
		if why == "" { // there is a runner with more than that
			return j
		}
		all = append(all, o.runner.Name+": "+why)
	}
	if all != nil {
		j.Notices = append(j.Notices, strings.Join(all, "; "))
	}
	return j
}

func (s *State) viewLease(l *lease) Job {
	j := l.request.view()
	j.Phase, j.Why, j.Runner, j.Machine = PhaseRunning, l.Why, l.Runner, l.Machine
	if l.Closing {
		j.Phase = PhaseClosing
	} else if l.Started.IsZero() {
		j.Phase = PhaseGranted
	}
	j.Given, j.Used, j.Peak, j.Work, j.Held = l.Given, l.Use, l.Peak, slices.Clone(l.Work), l.held()
	j.Granted, j.Started, j.Exit = l.Granted, l.Started, copied(l.Exit)
	if !l.First.IsZero() {
		j.Holder, j.Sign = l.Holder, l.First
	}
	for _, w := range l.Steps {
		j.Steps = append(j.Steps, w.Name)
	}
	for _, c := range l.Cut {
		j.Steps = append(j.Steps, c.Name)
	}
	if all := s.everything(&l.request, l.at); all != "" {
		j.Notices = append(j.Notices, all)
	}
	if much := l.tooMuch(l.Peak); much != "" && !l.Started.IsZero() && s.past(l.Started, settled) {
		j.Notices = append(j.Notices, much)
	}
	if l.Use.CPU > l.Given.CPU || l.Use.Mem > l.Given.Mem {
		j.Notices = append(j.Notices, fmt.Sprintf("it uses %s threads and %s, more than it asked for", threads(l.Use.CPU), gib(l.Use.Mem)))
	}
	if t := s.machines[l.at].temp; t >= overheated && s.lay.machines[l.at].MaxTempC > 0 && s.heard(l.at) {
		j.Overheated = true
		j.Notices = append(j.Notices, fmt.Sprintf("overheated: %s is at %.1f degrees; stop the work", l.Machine, t))
	}
	return j
}

func (f *finished) view() Job {
	j := f.request.view()
	j.Phase, j.Cause, j.Runner, j.Machine, j.Given, j.Peak = PhaseEnded, f.Cause, f.Runner, f.Machine, f.Given, f.Peak
	j.Granted, j.Started, j.Ended, j.Exit, j.LostWith = f.Granted, f.Started, f.Ended, copied(f.Exit), f.LostWith
	if much := f.tooMuch(f.Peak); much != "" {
		j.Notices = append(j.Notices, much)
	}
	return j
}

// Job returns one job. An ended one is known for [Times.KeepFinished], if it is one of the newest 2,000.
func (s *State) Job(id string) (Job, bool) {
	for i, k := range s.tickets {
		if k.ID == id {
			return s.viewTicket(k, i+1), true
		}
	}
	if l := s.lease(id); l != nil {
		return s.viewLease(l), true
	}
	for _, f := range s.finished {
		if f.ID == id {
			return f.view(), true
		}
	}
	return Job{}, false
}

// Jobs returns every job: those with a seat in the order they got it, then the queue in its order, then the ended ones,
// the oldest first.
func (s *State) Jobs() []Job {
	var out []Job
	for _, l := range s.leases {
		out = append(out, s.viewLease(l))
	}
	for i, k := range s.tickets {
		out = append(out, s.viewTicket(k, i+1))
	}
	for _, f := range s.finished {
		out = append(out, f.view())
	}
	return out
}

// Machines returns every machine in the order of the configuration.
func (s *State) Machines() []Machine {
	var out []Machine
	for i := range s.machines {
		m, p := &s.machines[i], &s.lay.machines[i]
		v := Machine{Name: p.Name, Parent: p.Parent, Open: true, Read: m.read, Total: m.Total, Reserve: p.Reserve,
			FreeDisk: m.disk, TempC: m.temp, Paused: m.Paused, PausedUntil: m.PausedUntil, Untested: s.lay.machines[i].Untested, Restarts: m.Restarts}
		if v.Closed = s.shut(i); v.Closed != nil {
			v.Open, v.Why, v.Since = false, v.Closed.Why, cmp.Or(m.closed, s.now) // nothing has noted it before the first event
		}
		for _, l := range s.leases {
			if s.lay.under(l.at, i) {
				h := s.hold(l)
				v.Held.CPU, v.Held.Mem = v.Held.CPU+h.CPU, v.Held.Mem+h.Mem
				if p.CountCommit {
					v.Held.Commit += h.Mem
				}
			}
		}
		if m.known() {
			v.Outside = p.counted(s.size(i).minus(m.Room))
		}
		v.Free = m.Room.minus(v.Held)
		out = append(out, v)
	}
	return out
}
