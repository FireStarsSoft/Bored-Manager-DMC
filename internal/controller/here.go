package controller

import (
	"slices"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/board"
	"github.com/FireStarsSoft/DevMachinesController/internal/sched"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// here is what the agent of a connection has not heard yet of its machines, or nil. It is asked once for each answer to a report.
func (c *Controller) here(k *conn) []wire.Here {
	n := c.now.Load()
	var list []wire.Here
	for i, m := range n.State.Machines() { // in the order of the configuration, as Labels
		if !c.inside(m.Name, k.gate.Machine) {
			continue
		}
		h := wire.Here{Machine: m.Name, ID: n.Conf.Label(i).ID}
		if m.Closed != nil {
			h.Closed = string(m.Closed.Kind)
			if m.Closed.Kind == sched.BlockPaused {
				h.Until = shown(n, m.Closed.Ends)
			}
		}
		if at := slices.IndexFunc(k.here, func(old wire.Here) bool { return old.Machine == h.Machine }); at >= 0 {
			h.Until = steady(h.Until, k.here[at].Until)
		}
		list = append(list, h)
	}
	if slices.Equal(list, k.here) {
		return nil
	}
	k.here = list
	return list
}

// shown is the time of day of a point, for people who read it.
func shown(n *board.Now, p sched.Point) time.Time {
	return n.Clock.Wall(p, n.Made).UTC().Truncate(time.Second)
}

// steady keeps the time that was said before when the new one is almost the same. The time of a point is made anew from the clock of this
// computer, which is set right again and again: without this an agent would hear of it each time.
func steady(now, before time.Time) time.Time {
	if !now.IsZero() && !before.IsZero() && now.Sub(before).Abs() < 2*time.Second {
		return before
	}
	return now
}
