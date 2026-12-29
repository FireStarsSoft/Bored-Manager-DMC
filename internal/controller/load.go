package controller

import (
	"math"
	"slices"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/board"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/store"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// span is one line over time while it is being made.
type span struct {
	kind  store.Kind
	long  time.Duration
	start time.Time

	ticks          int64 // since start
	open           map[string]int64
	machines, jobs map[string]*mean
	drives         map[string][]view.Drive // by machine, with the lowest free space so far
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

// lowest takes one sample of the drives of a machine into those of a line. One that is gone says nothing, and one more than a computer can
// offer has no room: other names each time would make a line without an end.
func lowest(line, now []view.Drive) []view.Drive {
	for _, d := range now {
		if d.Gone {
			continue
		}
		i := slices.IndexFunc(line, func(o view.Drive) bool { return o.Name == d.Name })
		switch {
		case i >= 0:
		case len(line) < conf.MostDrives:
			line = append(line, view.Drive{Name: d.Name, Size: d.Size, Free: d.Free})
			continue
		default:
			continue
		}
		o := &line[i]
		if o.Size != d.Size { // it got larger, or another one has its place: of the newest size as much is used as was
			free := max(d.Size-(o.Size-*o.Free), 0)
			o.Size, o.Free = d.Size, &free
		}
		if *d.Free < *o.Free {
			o.Free = d.Free
		}
	}
	return line
}

// disks are the drives of a machine now, or its one disk, which has no name. Without a size its free space alone would say nothing in a chart.
func disks(n *board.Now, m sched.Machine) []view.Drive {
	if size := n.Live.Sizes[m.Name]; size > 0 {
		return []view.Drive{{Size: size, Free: &m.FreeDisk}}
	}
	return n.Live.Drives[m.Name]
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
			*s = span{kind: s.kind, long: s.long, start: start, open: map[string]int64{}, machines: map[string]*mean{}, jobs: map[string]*mean{}, drives: map[string][]view.Drive{}}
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
				if list := lowest(s.drives[m.Name], disks(n, m)); list != nil {
					s.drives[m.Name] = list
				}
			}
		}
	}
}

// flush writes a line, as far as it has come. One that cannot be written is lost.
func (c *Controller) flush(s *span) {
	if !c.writes() || len(s.machines)+len(s.jobs) == 0 {
		return
	}
	l := store.Load{Time: s.start, Machines: map[string]view.LoadRow{}, Jobs: map[string]view.LoadRow{}, Drives: s.drives}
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
