package controller

import (
	"math"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/board"
	"github.com/FireStarsSoft/DevMachinesController/internal/sched"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// held takes from an agent how a job of dmc run --there stands. It is only shown, so what makes no sense is left out.
func held(w wire.Work) board.Held {
	h := board.Held{Cut: whole(w.Heard), Suspended: whole(w.Suspended)}
	if t := w.Held; t != nil && !strange(t.Suspend) && !strange(t.End) {
		h.Then = t
	}
	switch {
	case !h.Suspended.IsZero():
		h.Ends = whole(w.Ends)
	case !h.Cut.IsZero():
		h.Suspends = whole(w.Suspends)
	}
	return h
}

// strange tells a time of agent.toml from one that can be in none: it would be no time any more.
func strange(s *int64) bool { return s != nil && (*s < 0 || *s > int64(math.MaxInt64/time.Second)) }

// whole is a time as it is given out. With another year than JSON can have, no answer could be written any more.
func whole(t time.Time) time.Time {
	if t = t.UTC().Truncate(time.Second); t.Year() < 1 || t.Year() > 9999 {
		return time.Time{}
	}
	return t
}

// giveBack gives back the seats of which their own agent says that the last command was ended because nobody came back. The caller that would
// have done so is gone. While a dmc run or a step still speaks for the seat, or when it cannot be stored, nothing happens: the next report
// says it again, until the seat is gone.
func (c *Controller) giveBack(k *conn, works []wire.Work) {
	for _, w := range works {
		if !w.Over || len(w.Parts) > 0 {
			continue
		}
		if j, known := c.now.Load().State.Job(w.ID); known && j.Machine != "" && j.Phase != sched.PhaseEnded && c.inside(j.Machine, k.gate.Machine) {
			c.change(func(n *board.Now) sched.Result { return apply(n, sched.Release{ID: w.ID}) })
		}
	}
}
