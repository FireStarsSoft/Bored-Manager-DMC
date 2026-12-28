package controller

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/board"
	"github.com/FireStarsSoft/DevMachinesController/internal/sched"
	"github.com/FireStarsSoft/DevMachinesController/internal/store"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// ---- what a command asks for ----

// decide gives one event to package sched and answers with what it says of the job. f makes the event in the change itself, when it
// depends on the time or the state of then. done is false when nothing could be stored.
func (c *Controller) decide(f func(n *board.Now) sched.Event) (res sched.Result, a wire.Answer, done bool) {
	res, err := c.change(func(n *board.Now) sched.Result { return apply(n, f(n)) })
	if err != nil {
		return res, unstored(err), false
	}
	a = wire.Answer{Code: int(res.Code), Reason: res.Reason}
	n := c.now.Load()
	if j, known := board.Job(n, res.Job.ID); known {
		if a.Job = &j; j.Position > 0 {
			a.QueueLength = waiting(n)
		}
	}
	return res, a, true
}

// event is decide for an event that is always the same.
func event(ev sched.Event) func(*board.Now) sched.Event {
	return func(*board.Now) sched.Event { return ev }
}

// mostOfCI is how many jobs that CI on one machine asked for may wait or have a seat. One more ends the oldest of them that is parked, or
// is refused. Several such keys together leave room for the owner: see Most in [sched.Submit], and the limit for all jobs there.
const mostOfCI = 50

func (c *Controller) submit(k *conn, l wire.Line) wire.Answer {
	s, problem := body[wire.Submit](l)
	if problem == "" && s.Key == "" {
		problem = "the request has no key: sent again it would make a second job"
	}
	if problem != "" {
		return wire.Answer{Code: codeInvalid, Reason: problem}
	}
	ev := sched.Submit{Key: s.Key, Who: k.hello.Who, From: k.hello.Machine, Runs: s.Runs, Project: s.Project, Name: s.Name, Description: s.Description,
		Important: s.Important, Reason: s.Reason, Size: sched.Size(s.Size), CPU: s.Asked.CPU, Mem: s.Asked.Mem, Runner: s.Runner, Need: s.Need,
		Containers: s.Containers, ComposeProject: s.Compose}
	if k.gate.Role == wire.CI {
		ev.Most = mostOfCI
	}
	earlier, known := c.past.Work(s.Project, s.Name)
	if ev.Size == sched.SizeAuto && known {
		ev.Peak = sched.Amount(earlier.Peak)
	}
	old := c.now.Load()
	res, a, done := c.decide(event(ev))
	if !done {
		return a
	}
	if len(res.Choices) > 0 {
		a.Choices = c.now.Load().Choices(res.Choices)
	}
	if a.Job != nil && known {
		if text := board.Notice(a.Job.Asked, earlier); text != "" {
			a.Job.Notices = append(a.Job.Notices, text)
		}
	}
	return c.waited(old, k, s.Runs, res, a)
}

func (c *Controller) wait(k *conn, l wire.Line) wire.Answer {
	w, problem := body[wire.Wait](l)
	if problem != "" {
		return wire.Answer{Code: codeInvalid, Reason: problem}
	}
	old := c.now.Load()
	res, a, done := c.decide(event(sched.Wait{ID: w.ID, Who: k.hello.Who, From: k.hello.Machine, Runs: w.Runs}))
	if !done {
		return a
	}
	return c.waited(old, k, w.Runs, res, a)
}

// waited goes on with the answer to a command that waits: it has the seat when there is one, and the connection hears of it later.
func (c *Controller) waited(old *board.Now, k *conn, runs bool, res sched.Result, a wire.Answer) wire.Answer {
	k.job, k.waits = "", false
	if a.Code != 0 || a.Job == nil || a.Job.Phase == view.PhaseEnded {
		return a
	}
	was, known := old.State.Job(a.Job.ID)
	if !runs && (!known || was.Position > 0) {
		// Nobody holds the seat of such a command, so only this tells later whose it is: see giveUp.
		if c.waits[a.Job.ID] == nil {
			c.waits[a.Job.ID] = map[string]bool{}
		}
		c.waits[a.Job.ID][k.hello.Who] = true
	}
	return c.enter(k, res, a)
}

// enter puts the seat into an answer, or lets the connection wait for it.
func (c *Controller) enter(k *conn, res sched.Result, a wire.Answer) wire.Answer {
	n := c.now.Load()
	a.Seat = c.given(n, res.Job)
	k.job, k.waits = a.Job.ID, a.Seat == nil
	k.place, k.heard = place(*a.Job), n.Made
	return a
}

// giveUp takes a command from those that wait. When the seat was given while the line was on its way, nobody will work in it: it is given
// back, or it would stand empty until the time of an idle one is over. That must never hit a seat that somebody else counts on.
//
// With Runs package sched knows whose seat it is, and a Done of another command changes nothing there. Without, the seat belongs to all
// that waited for it while it was a ticket: only when the last of them leaves it is given back. After a restart they are not known any
// more, and then the seat stays.
func (c *Controller) giveUp(k *conn, l wire.Line) wire.Answer {
	one, problem := body[wire.One](l)
	if problem != "" {
		return wire.Answer{Code: codeInvalid, Reason: problem}
	}
	who, others := k.hello.Who, c.waits[one.ID]
	_, a, done := c.decide(func(n *board.Now) sched.Event {
		j, _ := n.State.Job(one.ID)
		switch {
		case j.Phase != sched.PhaseGranted || who == "":
		case j.Holder == who:
			return sched.Done{ID: one.ID, Who: who}
		case !j.Held && others[who] && len(others) == 1:
			return sched.Release{ID: one.ID}
		}
		return sched.Leave{ID: one.ID, Who: who}
	})
	if done {
		delete(others, who)
		k.job, k.waits = "", false
	}
	return a
}

func (c *Controller) hold(k *conn, l wire.Line) wire.Answer {
	h, problem := body[wire.Hold](l)
	if problem != "" {
		return wire.Answer{Code: codeInvalid, Reason: problem}
	}
	res, a, done := c.decide(event(sched.Hold{ID: h.ID, Who: k.hello.Who, Step: h.Step, From: k.hello.Machine}))
	if !done {
		return a
	}
	if k.job, k.waits = "", false; a.Code != 0 || a.Job == nil {
		return a
	}
	return c.enter(k, res, a)
}

func (c *Controller) done(k *conn, l wire.Line) wire.Answer {
	d, problem := body[wire.Done](l)
	if problem != "" {
		return wire.Answer{Code: codeInvalid, Reason: problem}
	}
	_, a, done := c.decide(event(sched.Done{ID: d.ID, Who: k.hello.Who, Step: d.Step, Exit: d.Exit}))
	if done {
		k.job, k.waits = "", false
	}
	return a
}

// one answers release and cancel.
func (c *Controller) one(l wire.Line, ev func(id string) sched.Event) wire.Answer {
	one, problem := body[wire.One](l)
	if problem != "" {
		return wire.Answer{Code: codeInvalid, Reason: problem}
	}
	_, a, _ := c.decide(event(ev(one.ID)))
	return a
}

// ---- what only the owner may ask for ----

// ordered notes what the owner did, before the answer: when the controller dies between the two, there is still a trace of it.
func (c *Controller) ordered(k *conn, e store.Event) {
	e.Time, e.From, e.Role = c.now.Load().Made.UTC().Round(0).Truncate(time.Millisecond), k.hello.Machine, string(k.gate.Role)
	c.owe(e)
	c.settle()
}

func (c *Controller) drop(k *conn, l wire.Line) wire.Answer {
	a := c.one(l, func(id string) sched.Event { return sched.Drop{ID: id} })
	if a.Code == 0 && a.Job != nil {
		c.ordered(k, store.Event{What: "drop", Job: a.Job.ID, Machine: a.Job.Machine, Project: a.Job.Project})
	}
	return a
}

// longestPause is far above what somebody means, and far below what a time can hold.
const longestPause = 10 * 365 * 24 * time.Hour

func (c *Controller) pause(k *conn, l wire.Line) wire.Answer {
	p, problem := body[wire.Pause](l)
	switch {
	case problem != "":
	case p.For < 0 || p.For > int64(longestPause/time.Second):
		problem = fmt.Sprintf("a pause of %d seconds makes no sense: give a time up to ten years, or none", p.For)
	case p.For > 0 && !p.Paused:
		problem = "to open a machine again takes no time"
	}
	if problem != "" {
		return wire.Answer{Code: codeInvalid, Reason: problem}
	}
	p.Machine = c.o.Conf.Named(p.Machine)
	long := time.Duration(p.For) * time.Second
	_, a, done := c.decide(func(n *board.Now) sched.Event {
		ev := sched.Pause{Machine: p.Machine, Paused: p.Paused}
		if long > 0 {
			ev.Until = n.Clock.At(n.Made).Add(long)
		}
		return ev
	})
	if !done || a.Code != 0 {
		return a
	}
	e := store.Event{What: "resume", Machine: p.Machine}
	if p.Paused {
		if e.What = "pause"; long > 0 {
			e.Text = "for " + view.Ago(long)
		}
		n := c.now.Load()
		for _, id := range c.seated {
			if j, _ := board.Job(n, id); c.inside(j.Machine, p.Machine) {
				a.Left = append(a.Left, j)
			}
		}
	}
	c.ordered(k, e)
	return a
}

// allow gives a project the exclusive runners of a machine, or takes back what an earlier allow gave. What stands in the file is only
// changed there.
func (c *Controller) allow(k *conn, l wire.Line) wire.Answer {
	w, problem := body[wire.Allow](l)
	if problem != "" {
		return wire.Answer{Code: codeInvalid, Reason: problem}
	}
	w.Machine = c.o.Conf.Named(w.Machine)
	some, always := false, true
	var files []string // that have these runners
	for _, r := range c.o.Conf.Sched.Runners {
		if r.Machine == w.Machine && r.Exclusive != "" {
			some, always = true, always && slices.Contains(r.Allow, w.Project)
			if file := cmp.Or(c.o.Conf.Files[r.Name], "machines.toml"); !slices.Contains(files, file) {
				files = append(files, file)
			}
		}
	}
	always = some && always
	var bad error
	ends := false
	res, err := c.change(func(n *board.Now) sched.Result {
		one := board.Allow{Machine: w.Machine, Project: w.Project, Until: w.Until}
		ends = over(one, n.Made)
		invalid := func(text string) sched.Result { return sched.Result{Code: sched.CodeInvalid, Reason: text} }
		switch {
		case c.node(w.Machine) < 0:
			return invalid(fmt.Sprintf("the machine %q is not configured", w.Machine))
		case !some:
			return invalid(w.Machine + " has no exclusive runner: every project may use it already")
		case w.Project == "" || len(w.Project) > 16:
			return invalid("say which project: its name, of at most 16 characters")
		case always && !w.Until.IsZero():
			return invalid(w.Project + " is allowed in " + strings.Join(files, " and ") + ": change it there, and start the controller again")
		case always:
			return sched.Result{}
		}
		before := *n
		side := edited(n)
		side.Allow = slices.DeleteFunc(side.Allow, func(a board.Allow) bool { return a.Machine == w.Machine && a.Project == w.Project })
		if !ends {
			side.Allow = append(side.Allow, one)
		}
		var res sched.Result
		if res, bad = c.reconfigure(n); bad != nil {
			*n = before
		}
		return res
	})
	switch {
	case err != nil:
		return unstored(err)
	case bad != nil:
		return wire.Answer{Code: codeInvalid, Reason: bad.Error()}
	case res.Code == sched.CodeOK:
		text := ""
		if ends {
			text = "no longer"
		} else if !w.Until.IsZero() {
			text = "until " + w.Until.UTC().Format(time.RFC3339)
		}
		c.ordered(k, store.Event{What: "allow", Machine: w.Machine, Project: w.Project, Text: text})
	}
	return wire.Answer{Code: int(res.Code), Reason: res.Reason}
}
