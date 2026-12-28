package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/read"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// The smallest limits that are taken from the controller. Docker itself refuses less memory than this.
const (
	leastCPU = 100
	leastMem = 6 << 20
)

const (
	limitMost = 2 * time.Second // for all limits of one round
	lateMost  = 3               // rounds in which Docker may be too late with one container: then it is given up, for the sake of the others
	lateFor   = 2 * read.Usual  // and not before this time, however fast the rounds come
)

// limit gives the containers that a job has started without a limit the amount of its seat, each once. It touches only what Match
// says is Bound, and of that nothing that may be older than the seat. As soon as the controller has said something new it stops: the
// seat may be gone, and the next round knows. It also stops when the time is over, and the next round goes on. A new container
// gets only its memory limit at once: nobody knows yet whether it uses more CPU than the limit.
func (a *agent) limit(ctx context.Context, m *machine, r read.Round, bound []string) {
	at, seats := a.changes, on(m.Name, a.watches())
	for _, c := range r.Containers {
		t := m.tried[c.ID]
		if !slices.Contains(bound, c.ID) || t.done {
			continue
		}
		i, _ := containerOwner(seats, c)
		w := seats[i]
		if slices.ContainsFunc(a.seats, func(s *seat) bool { return s.ID == w.ID && s.Machine == m.Name && slices.Contains(s.there, c.ID) }) {
			continue
		}
		to, not, why := missing(c, w.Given, r.Total)
		if c.New {
			to.CPU, not, why = 0, view.Amount{}, nil // the rest, and what is wrong, when it is no longer new
		}
		say := func(limit view.Amount, err error) {
			said := wire.Limited{ID: w.ID, Container: c.ID, Name: c.Name, Limit: limit}
			if err != nil {
				said.Error = err.Error()
				a.log(fmt.Sprintf("%s: no limit on the container %s of %s: %v", m.Name, c.Name, said.ID, err))
			}
			a.notes = append(a.notes, &note{kind: wire.KindLimited, body: said})
		}
		if landed := t.landed(c.Limit); landed != (view.Amount{}) {
			say(landed, nil)
			t = attempt{done: !c.New && to == (view.Amount{}) && why == nil, set: landed}
			m.tried[c.ID] = t
		}
		if to == (view.Amount{}) && why == nil {
			continue
		}
		var err error
		if to != (view.Amount{}) {
			if a.drain(); a.changes != at || a.end != nil || ctx.Err() != nil || !a.o.Link.State().Up {
				return
			}
			begun := time.Now()
			if err = m.reader.Limit(ctx, c.ID, to); err != nil && ctx.Err() != nil {
				if t.late++; t.late == 1 {
					t.from = begun
				}
				if t.late < lateMost || begun.Sub(t.from) < lateFor-read.Jitter {
					t.to = to
					m.tried[c.ID] = t
					return
				}
			}
		}
		m.tried[c.ID] = attempt{done: !c.New || err != nil, set: to}
		// What was set comes last: of two lines about one container the later one tells who has set its limit.
		if why != nil {
			say(not, why)
		}
		if to != (view.Amount{}) {
			say(to, err)
		}
		if t.set != (view.Amount{}) && (err != nil || to == (view.Amount{})) {
			say(t.set, nil)
		}
	}
}

// landed is what Docker has set after all, of what it was asked for and did not answer in time. Another amount is one that the job has
// set. The kernel rounds memory down to whole pages.
func (t attempt) landed(now view.Amount) (l view.Amount) {
	if t.late == 0 {
		return l
	}
	if now.CPU == t.to.CPU {
		l.CPU = t.to.CPU
	}
	if now.Mem>>16 == t.to.Mem>>16 {
		l.Mem = t.to.Mem
	}
	return l
}

// missing returns the limits that a container lacks, and apart from them those that it lacks and does not get, and why. An amount
// that makes no sense is not used at all. Each resource is decided by itself, and none gets a limit below what the container uses
// already. Memory that the kernel can take back is not in that use, so a limit may make the kernel take it back.
func missing(c read.Container, given view.Amount, total view.Level) (to, not view.Amount, why error) {
	if c.Limit.CPU == 0 {
		to.CPU = given.CPU
	}
	if c.Limit.Mem == 0 {
		to.Mem = given.Mem
	}
	switch {
	case c.Limit.CPU != 0 && c.Limit.Mem != 0:
		return to, not, nil
	case given.CPU < leastCPU || given.CPU > total.CPU || given.Mem < leastMem || given.Mem > total.Mem:
		return not, to, errors.New("the amount of the seat makes no sense for this machine")
	}
	if to.CPU != 0 && to.CPU < c.Use.CPU {
		to.CPU, not.CPU = 0, to.CPU
	}
	if to.Mem != 0 && to.Mem < c.Use.Mem {
		to.Mem, not.Mem = 0, to.Mem
	}
	if not != (view.Amount{}) {
		why = errors.New("it uses more already")
	}
	return to, not, why
}
