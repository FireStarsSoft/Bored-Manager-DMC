package board

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/store"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// Course is what a question for curves asks for, and how far they go now. Until that is another one, the curves stay the same.
type Course struct {
	Machine string // its name; empty: the CPU of all of them
	view.Span
	End time.Time // of the last step
}

// CourseOf reads such a question. The error is a [Refused].
func CourseOf(n *Now, q wire.Read) (Course, error) {
	i := slices.IndexFunc(view.Spans[:], func(s view.Span) bool { return s.Long == q.Span })
	switch {
	case i < 0:
		return Course{}, &Refused{sched.CodeInvalid, fmt.Sprintf("there are no curves over %d seconds", q.Span)}
	case q.Machine == "" && i > 0:
		return Course{}, &Refused{sched.CodeInvalid, fmt.Sprintf("say of which machine: those of all go back only %d seconds", view.Spans[0].Long)}
	}
	c := Course{Span: view.Spans[i]}
	if q.Machine != "" {
		c.Machine = n.Conf.Named(q.Machine)
		if !slices.ContainsFunc(n.Conf.Sched.Machines, func(m sched.MachineConfig) bool { return m.Name == c.Machine }) {
			return Course{}, &Refused{sched.CodeGone, fmt.Sprintf("there is no machine %q", q.Machine)}
		}
	}
	_, long := c.lines()
	// A line is written with the first tick after its time, and that can be a little late.
	c.End = n.Made.UTC().Add(-2 * n.Conf.Timing.Tick).Truncate(time.Duration(long) * time.Second)
	return c, nil
}

// lines says where the steps come from, and how long a line there is, in seconds.
func (c Course) lines() (store.Kind, int64) {
	if c.Step < quarter {
		return store.Minutes, minute
	}
	return store.Quarters, quarter
}

// courses reads the curves from the files: of one machine all, of all machines only the CPU.
func courses(n *Now, p Past, q wire.Read) ([]view.Curve, error) {
	c, err := CourseOf(n, q)
	if err != nil {
		return nil, err
	}
	kind, _ := c.lines()
	from, all := c.End.Add(-time.Duration(c.Long)*time.Second), map[string]*course{}
	err = p.Each(kind, from, c.End, func(line []byte) error {
		var l struct { // a store.Load without the jobs
			Time     time.Time               `json:"time"`
			Machines map[string]view.LoadRow `json:"machines"`
			Drives   map[string][]view.Drive `json:"drives"`
		}
		if json.Unmarshal(line, &l) != nil || l.Time.Before(from) || !l.Time.Before(c.End) {
			return nil
		}
		for name, r := range l.Machines {
			if c.Machine != "" && name != c.Machine {
				continue
			}
			if all[name] == nil {
				all[name] = &course{steps: int(c.Long / c.Step), now: n.Live.Drives[name]}
			}
			all[name].add(int(int64(l.Time.Sub(from)/time.Second)/c.Step), r, l.Drives[name])
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("cannot read the load: %w", err)
	}
	out := []view.Curve{}
	for _, m := range n.Conf.Sched.Machines {
		o := all[m.Name]
		if o == nil || o.cpu.count == nil {
			continue
		}
		curve := view.Curve{Machine: m.Name, From: from, Step: c.Step, CPU: o.cpu.taken()}
		if c.Machine != "" {
			curve.Mem, curve.Drives = o.mem.taken(), o.free()
		}
		out = append(out, curve)
	}
	return out, nil
}

// course is one curve while the lines are read.
type course struct {
	steps    int
	cpu, mem amounts
	now      []view.Drive // those of the machine
	drives   []drive
}

// drive is one of them while the lines are read. What was used is the same whatever size it has later.
type drive struct {
	name string
	size int64   // the newest
	used []int64 // the most of each step; -1: nothing is known
}

func (o *course) add(step int, r view.LoadRow, drives []view.Drive) {
	o.cpu.add(o.steps, step, r.Total.CPU, r.Outside.CPU, r.Held.CPU)
	o.mem.add(o.steps, step, r.Total.Mem, r.Outside.Mem, r.Held.Mem)
	for _, d := range drives {
		if d.Free == nil || d.Size <= 0 {
			continue
		}
		i := slices.IndexFunc(o.drives, func(c drive) bool { return c.name == d.Name })
		if i < 0 {
			if !o.room(d.Name) {
				continue
			}
			i, o.drives = len(o.drives), append(o.drives, drive{name: d.Name, used: slices.Repeat([]int64{-1}, o.steps)})
		}
		c := &o.drives[i]
		c.size, c.used[step] = d.Size, max(c.used[step], d.Size-*d.Free, 0)
	}
}

// room makes room for one more drive, if it can. The lines of a time can name more than a computer can offer: then those that the machine has
// now come before others.
func (o *course) room(name string) bool {
	if len(o.drives) < conf.MostDrives {
		return true
	}
	has := func(name string) bool {
		if len(o.now) == 0 {
			return name == "" // its one disk
		}
		return o.place(name) < len(o.now)
	}
	i := slices.IndexFunc(o.drives, func(c drive) bool { return !has(c.name) })
	if i < 0 || !has(name) {
		return false
	}
	o.drives = slices.Delete(o.drives, i, i+1)
	return true
}

// place is that of a drive in the list that the machine has now, or the one after them all.
func (o *course) place(name string) int {
	if i := slices.IndexFunc(o.now, func(d view.Drive) bool { return d.Name == name }); i >= 0 {
		return i
	}
	return len(o.now)
}

// free gives the drives in the order in which the machine has them now. Those that it no longer has come last.
func (o *course) free() (all []view.DriveCurve) {
	slices.SortStableFunc(o.drives, func(a, b drive) int { return o.place(a.name) - o.place(b.name) })
	for _, d := range o.drives {
		for i, used := range d.used {
			if used >= 0 {
				d.used[i] = max(d.size-used, 0)
			}
		}
		all = append(all, view.DriveCurve{Name: d.name, Size: d.size, Free: d.used})
	}
	return all
}

// amounts adds up the lines of each step, for one resource.
type amounts struct {
	total         int64
	outside, held []int64
	count         []int64 // the lines of each step; nil: there is none
}

func (a *amounts) add(steps, step int, total, outside, held int64) {
	if total <= 0 {
		return // it has no numbers, and there is nothing to compare them with
	}
	if a.count == nil {
		a.outside, a.held, a.count = make([]int64, steps), make([]int64, steps), make([]int64, steps)
	}
	a.total = total // the newest
	a.outside[step], a.held[step], a.count[step] = a.outside[step]+outside, a.held[step]+held, a.count[step]+1
}

func (a *amounts) taken() *view.Taken {
	if a.count == nil {
		return nil
	}
	for i, n := range a.count {
		if n == 0 {
			a.outside[i], a.held[i] = -1, -1
		} else {
			a.outside[i], a.held[i] = a.outside[i]/n, a.held[i]/n
		}
	}
	return &view.Taken{Total: a.total, Outside: a.outside, Held: a.held}
}
