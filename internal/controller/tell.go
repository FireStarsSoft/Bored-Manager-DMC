package controller

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/board"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

const queueEvery = 5 * time.Second // a command hears of its place at most so often

// lookTime is how long a seat with a fixed name waits until an agent has looked for older containers: two rounds, and never less than
// 10 seconds.
func (c *Controller) lookTime() time.Duration { return max(10*time.Second, 2*c.o.Conf.Timing.Refresh) }

// follow brings everything that hangs on the state up to the new one, and tells those whom it concerns. All that is said here only
// makes a wait shorter: the next answer says the same.
func (c *Controller) follow(old, n *board.Now, res sched.Result) {
	for _, ch := range res.Changes {
		switch ch.Phase {
		case sched.PhaseGranted:
			c.seated = append(c.seated, ch.ID)
			c.granted(ch.ID)
		case sched.PhaseEnded:
			c.seated = slices.DeleteFunc(c.seated, func(id string) bool { return id == ch.ID })
			c.lines = append(c.lines, ch.ID)
			delete(c.waits, ch.ID)
			delete(c.oom, ch.ID)
			c.ended(ch.ID)
			if j, known := board.Job(n, ch.ID); known {
				c.past.add(j)
			}
		}
	}
	if k := c.names["command "+res.Replaced]; res.Replaced != "" && k != nil && k.job == res.Job.ID {
		k.ended(sched.CodeReplaced, "another command has taken its place for "+k.job)
	}
	for k := range c.conns {
		switch {
		case k.gate.Role == wire.Agent:
			if len(res.Changes) > 0 || n.Side != old.Side {
				c.show(k)
			}
		case k.job == "" || k == c.by: // the one who asked has the answer
		default:
			c.hint(n, k)
		}
	}
}

// hint tells a command that its job has ended, or that the work may start.
func (c *Controller) hint(n *board.Now, k *conn) {
	switch j, known := n.State.Job(k.job); {
	case !known:
		k.ended(sched.CodeGone, "there is no ticket or seat "+k.job+" any more")
	case j.Cause == sched.CauseLost:
		k.ended(sched.CodeLost, fmt.Sprintf("%s was lost: %s restarted or stopped", j.ID, j.LostWith))
	case j.Phase == sched.PhaseEnded:
		k.ended(sched.CodeGone, fmt.Sprintf("%s has ended: %s", j.ID, j.Cause))
	case k.waits && j.Phase != sched.PhaseClosing:
		if s := c.given(n, j); s != nil {
			k.waits = false
			k.say(wire.KindSeat, 0, wire.Granted{Seat: *s})
		}
	}
}

// ended tells a command that its job is over for it.
func (k *conn) ended(code sched.Code, reason string) {
	k.say(wire.KindEnded, 0, wire.Ended{ID: k.job, Code: int(code), Reason: reason})
	k.job, k.waits = "", false
}

// given returns the seat of a job when its work may start or goes on, or nil. A job with fixed names waits until it is stored which containers had
// one of them before: what the agent sees under such a name would otherwise count as its work, and be measured and limited as that. When
// nobody has looked in time it starts all the same. Then what is found later counts as older, which leaves out too much and never too
// little.
func (c *Controller) given(n *board.Now, j sched.Job) *wire.Seat {
	if j.Machine == "" || j.Phase == sched.PhaseEnded {
		return nil
	}
	if (len(j.Containers) > 0 || j.ComposeProject != "") && n.Side.Jobs[j.ID].Old == nil {
		if n.Clock.At(n.Made).Sub(max(j.Granted, n.Clock.At(n.Started))) < c.lookTime() {
			return nil
		}
	}
	s := &wire.Seat{ID: j.ID, Project: j.Project, Runner: j.Runner, Machine: j.Machine, Given: view.Amount(j.Given), Why: j.Why}
	for _, r := range n.Conf.Sched.Runners { // one that is gone from the file leaves the alias empty: a wrong one would be worse
		if r.Name == j.Runner {
			if s.SSH = r.SSH; s.SSH == "" || c.outermost(j.From) == c.outermost(j.Machine) {
				s.SSH = "local" // the alias is for other machines; on this one it may not be there
			}
		}
	}
	return s
}

// show sends an agent its seats when they are others than those it has.
func (c *Controller) show(k *conn) {
	seats := c.seats(k.gate.Machine)
	for i := range seats {
		if at := slices.IndexFunc(k.seats, func(old wire.Watch) bool { return old.ID == seats[i].ID }); at >= 0 {
			seats[i].Started = steady(seats[i].Started, k.seats[at].Started)
		}
	}
	b, err := json.Marshal(seats)
	if text := string(b); err == nil && text != k.shown {
		k.shown, k.seats = text, seats
		if !k.say(wire.KindSeats, 0, wire.Seats{Seats: seats}) {
			c.o.Log(fmt.Sprintf("the %d seats on %s do not fit on a line: its agent goes on with those that it knows", len(seats), k.gate.Machine))
		}
	}
}

// places tells the commands that wait when their place or the kinds of what stands in their way have changed.
func (c *Controller) places() {
	n, length := c.now.Load(), -1
	for k := range c.conns {
		if !k.waits || n.Made.Sub(k.heard) < queueEvery {
			continue
		}
		j, known := board.Job(n, k.job)
		if !known || j.Position == 0 {
			continue
		}
		if now := place(j); now != k.place {
			if length < 0 {
				length = waiting(n)
			}
			k.place, k.heard = now, n.Made
			k.say(wire.KindQueue, 0, wire.Queue{Job: j, QueueLength: length})
		}
	}
}

// place writes down where a job stands and why, without the amounts: they change with every reading.
func place(j view.Job) string {
	var b strings.Builder
	fmt.Fprint(&b, j.Position)
	for _, c := range j.Choices {
		fmt.Fprint(&b, " ", c.Runner, c.Never)
		for _, l := range c.Blocks {
			fmt.Fprint(&b, " ", l.Kind, l.Machine, l.Resource, l.Job)
		}
	}
	return b.String()
}

// waiting is how many jobs wait.
func waiting(n *board.Now) (count int) {
	for _, j := range n.State.Jobs() {
		if j.Position > 0 {
			count++
		}
	}
	return count
}
