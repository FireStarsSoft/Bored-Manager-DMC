package controller

import (
	"math"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/store"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// span is one line over time while it is being made.
type span struct {
	kind  store.Kind
	long  time.Duration
	start time.Time

	ticks          int64 // since start
	open           map[string]int64
	machines, jobs map[string]*mean
}

// mean adds up samples.
type mean struct {
	count int64
	row   view.LoadRow
}

func (m *mean) add(total, outside, held, used, most view.Level, temp float64) {
	m.count++
	r := &m.row
	for _, l := range []struct {
		to *view.Level
		by view.Level
	}{{&r.Outside, outside}, {&r.Held, held}, {&r.Used, used}} {
		l.to.CPU, l.to.Mem, l.to.Commit = l.to.CPU+l.by.CPU, l.to.Mem+l.by.Mem, l.to.Commit+l.by.Commit
	}
	r.Total = total
	r.Most = view.Level{CPU: max(r.Most.CPU, most.CPU), Mem: max(r.Most.Mem, most.Mem), Commit: max(r.Most.Commit, most.Commit)}
	r.TempC = max(r.TempC, temp)
}

func (m *mean) line() view.LoadRow {
	r := m.row
	for _, l := range []*view.Level{&r.Outside, &r.Held, &r.Used} {
		l.CPU, l.Mem, l.Commit = l.CPU/m.count, l.Mem/m.count, l.Commit/m.count
	}
	return r
}

func at(m map[string]*mean, name string) *mean {
	if m[name] == nil {
		m[name] = &mean{}
	}
	return m[name]
}

// measure takes one sample of all machines and jobs for the lines over time, once a Tick. A line is written when the wall clock has
// left its time. A machine that nobody has read in that time has no row, and neither has a job of which nothing was seen.
func (c *Controller) measure() {
	n := c.now.Load()
	for _, s := range c.spans {
		if start := n.Made.UTC().Round(0).Truncate(s.long); !start.Equal(s.start) {
			c.flush(s)
			*s = span{kind: s.kind, long: s.long, start: start, open: map[string]int64{}, machines: map[string]*mean{}, jobs: map[string]*mean{}}
		}
		s.ticks++
	}
	fresh, used := map[string]bool{}, map[string]view.Level{}
	machines := n.State.Machines()
	for _, m := range machines {
		fresh[m.Name] = !m.Read.IsZero() && n.Clock.At(n.Made).Sub(m.Read) <= n.Conf.Sched.Times.Stale
	}
	for _, id := range c.seated {
		j, _ := n.State.Job(id)
		if len(j.Work) == 0 || !fresh[j.Machine] {
			continue
		}
		use := view.Level{CPU: j.Used.CPU, Mem: j.Used.Mem}
		for _, s := range c.spans {
			at(s.jobs, id).add(view.Level{}, view.Level{}, view.Level{}, use, use, 0)
		}
		for i, m := range machines {
			if c.inside(j.Machine, m.Name) {
				sum := used[m.Name]
				sum.CPU, sum.Mem = sum.CPU+use.CPU, sum.Mem+use.Mem
				if n.Conf.Sched.Machines[i].CountCommit {
					sum.Commit += use.Mem
				}
				used[m.Name] = sum
			}
		}
	}
	for _, m := range machines {
		for _, s := range c.spans {
			if m.Open {
				s.open[m.Name]++
			}
			if fresh[m.Name] {
				at(s.machines, m.Name).add(view.Level(m.Total), view.Level(m.Outside), view.Level(m.Held), used[m.Name], c.used[m.Name], m.TempC)
			}
		}
	}
}

// flush writes a line, as far as it has come. One that cannot be written is lost.
func (c *Controller) flush(s *span) {
	if !c.writes() || len(s.machines)+len(s.jobs) == 0 {
		return
	}
	l := store.Load{Time: s.start, Machines: map[string]view.LoadRow{}, Jobs: map[string]view.LoadRow{}}
	for name, m := range s.machines {
		r := m.line()
		r.Open = math.Round(float64(s.open[name])/float64(s.ticks)*1000) / 1000
		l.Machines[name] = r
	}
	for id, m := range s.jobs {
		l.Jobs[id] = m.line()
	}
	_ = c.add(s.kind, s.start, l) // the trouble says it
}
