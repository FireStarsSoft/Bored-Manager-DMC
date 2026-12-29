package sched

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Units of [Amount] and [Level].
const (
	// Thread is one CPU thread. CPU is counted in thousandths of a thread.
	Thread int64 = 1000
	// GiB is one gibibyte. Memory is counted in bytes.
	GiB int64 = 1 << 30
)

// Amount is what one job asks for or uses.
type Amount struct {
	CPU int64 // thousandths of a thread
	Mem int64 // bytes
}

// Level is an amount of every resource of a machine.
type Level struct {
	CPU    int64 // thousandths of a thread
	Mem    int64 // bytes
	Commit int64 // bytes of memory promised to programs; only on a machine with CountCommit
}

// Config describes the machines, the runners and the limits of time. While the caller runs, only the runners can change, and which
// machines are untested; see [State.Reconfigure].
type Config struct {
	Machines []MachineConfig
	// Runners in order of preference: when two are equally good for a job, the earlier one gets it.
	Runners []RunnerConfig
	Times   Times
}

// MachineConfig is one machine. Its size is measured, not configured.
type MachineConfig struct {
	Name string
	// Parent is the machine around this one, or empty. Only the agent on the outermost machine reports for all of them.
	Parent string
	// Reserve is never given to jobs. It is checked on this machine only and not added up over parents.
	Reserve Level
	// CountCommit: the system refuses memory at a commit limit (Windows), so that limit is a resource too.
	CountCommit bool
	// MinDisk in bytes: with less free disk the machine takes no new job. 0: not looked at.
	MinDisk int64
	// MaxTempC: when hotter than this, or not measured, the machine takes no new job. 0: not looked at.
	MaxTempC float64
	// Untested: nobody has seen yet that jobs reach the machine, so it takes none, and neither do those inside it. See [State.Reconfigure].
	Untested bool
}

// TakesJobs tells whether a machine or one inside it has a runner. Without one it is only measured, and there is nothing to test.
func (c Config) TakesJobs(machine string) bool {
	inside := map[string]bool{machine: true}
	for range c.Machines { // whatever their order is
		for _, m := range c.Machines {
			inside[m.Name] = inside[m.Name] || m.Parent != "" && inside[m.Parent]
		}
	}
	return slices.ContainsFunc(c.Runners, func(r RunnerConfig) bool { return inside[r.Machine] })
}

// RunnerConfig is one place where jobs start. When several runners inside one outermost machine suit a job, only the
// first of them is considered.
type RunnerConfig struct {
	Name    string
	Machine string
	Labels  []string
	// SSH is the alias that other machines reach this one by. Without it only commands typed on the same outermost
	// machine can get this runner.
	SSH string
	// Exclusive is a label that a job must name (or name the runner itself) to get this runner. Empty: open to all.
	Exclusive string
	// Allow lists the projects that may use an exclusive runner.
	Allow []string
}

// Times holds every limit of time. Start from [DefaultTimes].
type Times struct {
	Stale        time.Duration // a machine without a fresh reading for longer than this takes no job
	WarmAgent    time.Duration // rest of a machine that is read again after more than Stale, or for the first time
	WarmBoot     time.Duration // rest after the machine has restarted
	WarmDrop     time.Duration // rest of a machine, and of those around it, after a seat on it was dropped
	LoadWindow   time.Duration // outside load: peak of memory and mean of CPU over this time
	EndReadings  int           // readings in a row without work before the work counts as ended
	HolderLost   time.Duration // a command that sent nothing for this long counts as gone
	Idle         time.Duration // a seat without holder and without work ends after this
	Grace        time.Duration // a ticket that no command waits for is parked after this
	KeepParked   time.Duration // a parked ticket ends after this
	DoorWindow   time.Duration // the door is also tested against the largest room in this time
	HeadStart    time.Duration // an important ticket is placed as if it had come this much earlier
	LongRun      time.Duration // a job that has run this long is expected to stay
	LongWait     time.Duration // a ticket that has waited this long keeps its door also behind such jobs
	ClosedDoor   time.Duration // a ticket keeps no door on a machine that has been closed for this long
	KeepFinished time.Duration // how long ended jobs and their request keys are remembered, the newest 2,000 of them
}

// DefaultTimes returns the usual limits.
func DefaultTimes() Times {
	return Times{
		Stale:        15 * time.Second,
		WarmAgent:    time.Minute,
		WarmBoot:     5 * time.Minute,
		WarmDrop:     5 * time.Minute,
		LoadWindow:   5 * time.Minute,
		EndReadings:  2,
		HolderLost:   90 * time.Second,
		Idle:         15 * time.Minute,
		Grace:        2 * time.Minute,
		KeepParked:   24 * time.Hour,
		DoorWindow:   30 * time.Minute,
		HeadStart:    time.Hour,
		LongRun:      4 * time.Hour,
		LongWait:     72 * time.Hour,
		ClosedDoor:   30 * time.Minute,
		KeepFinished: 7 * 24 * time.Hour,
	}
}

func (t Times) check() error {
	if t.EndReadings < 1 {
		return errors.New("times: EndReadings must be at least 1; start from DefaultTimes")
	}
	for _, d := range []time.Duration{t.Stale, t.WarmAgent, t.WarmBoot, t.WarmDrop, t.LoadWindow, t.HolderLost, t.Idle, t.Grace,
		t.KeepParked, t.DoorWindow, t.HeadStart, t.LongRun, t.LongWait, t.ClosedDoor, t.KeepFinished} {
		if d <= 0 {
			return errors.New("times: every limit must be above zero; start from DefaultTimes")
		}
	}
	return nil
}

// layout is the checked configuration with the paths worked out. All states of one run share it.
type layout struct {
	machines []place
	runners  []runner
	times    Times
}

// place is a machine and its position in the tree. Machines are known by their index in layout.machines.
type place struct {
	MachineConfig
	root int
	path []int // the machine itself, then every machine around it
	tree []int // on an outermost machine: every machine of the tree, parents before children
}

type runner struct {
	RunnerConfig
	machine int
}

func newLayout(c Config) (*layout, error) {
	if err := c.Times.check(); err != nil {
		return nil, err
	}
	l := &layout{times: c.Times}
	for _, m := range c.Machines {
		switch {
		case m.Name == "":
			return nil, errors.New("a machine has no name")
		case l.machine(m.Name) >= 0:
			return nil, fmt.Errorf("machine %s is there twice", m.Name)
		case m.Reserve.CPU < 0 || m.Reserve.Mem < 0 || m.Reserve.Commit < 0 || m.MinDisk < 0 || !(m.MaxTempC >= 0):
			return nil, fmt.Errorf("machine %s has a negative limit", m.Name)
		}
		l.machines = append(l.machines, place{MachineConfig: m})
	}
	for i := range l.machines {
		at := i
		for {
			p := &l.machines[i]
			p.path = append(p.path, at)
			if len(p.path) > len(l.machines) {
				return nil, fmt.Errorf("machine %s lies inside itself", p.Name)
			}
			up := l.machines[at].Parent
			if up == "" {
				p.root = at
				break
			}
			next := l.machine(up)
			if next < 0 {
				return nil, fmt.Errorf("machine %s lies in %s, which is not configured", l.machines[at].Name, up)
			}
			at = next
		}
	}
	for i := range l.machines {
		r := &l.machines[l.machines[i].root]
		r.tree = append(r.tree, i)
	}
	for i := range l.machines {
		slices.SortStableFunc(l.machines[i].tree, func(a, b int) int {
			return len(l.machines[a].path) - len(l.machines[b].path)
		})
	}
	for _, r := range c.Runners {
		m := l.machine(r.Machine)
		switch {
		case r.Name == "":
			return nil, errors.New("a runner has no name")
		case l.runner(r.Name) != nil:
			return nil, fmt.Errorf("runner %s is there twice", r.Name)
		case m < 0:
			return nil, fmt.Errorf("runner %s is on %s, which is not configured", r.Name, r.Machine)
		case r.Exclusive != "" && !slices.Contains(r.Labels, r.Exclusive):
			return nil, fmt.Errorf("runner %s is exclusive to the label %s but does not have it", r.Name, r.Exclusive)
		}
		r.Labels, r.Allow = slices.Clone(r.Labels), slices.Clone(r.Allow)
		l.runners = append(l.runners, runner{RunnerConfig: r, machine: m})
	}
	return l, nil
}

// machine returns the index of the machine, or -1.
func (l *layout) machine(name string) int {
	return slices.IndexFunc(l.machines, func(p place) bool { return p.Name == name })
}

func (l *layout) runner(name string) *runner {
	for i := range l.runners {
		if l.runners[i].Name == name {
			return &l.runners[i]
		}
	}
	return nil
}

// sameTree tells whether two machines share their outermost machine: a command typed on one can work on the other.
func (l *layout) sameTree(a, b string) bool {
	i, j := l.machine(a), l.machine(b)
	if i < 0 || j < 0 {
		return a == b
	}
	return l.machines[i].root == l.machines[j].root
}

// under tells whether machine m is outer or lies inside it.
func (l *layout) under(m, outer int) bool { return slices.Contains(l.machines[m].path, outer) }

// threads and gib write amounts the way people type them.
func threads(v int64) string {
	s := fmt.Sprintf("%.3f", float64(v)/float64(Thread))
	return strings.TrimSuffix(strings.TrimRight(s, "0"), ".")
}

// left writes how long something still lasts, in the form that people see elsewhere: 40 s, 5 min, 1 h 00. It is rounded up, so what
// is not over is never 0 s.
func left(d time.Duration) string {
	up := func(unit time.Duration) int64 { return int64((d + unit - 1) / unit) }
	if s := up(time.Second); s < 60 {
		return fmt.Sprintf("%d s", s)
	}
	m := up(time.Minute)
	if m < 60 {
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%d h %02d", m/60, m%60)
}

func gib(v int64) string {
	s := fmt.Sprintf("%.1f", float64(v)/float64(GiB))
	return strings.TrimSuffix(s, ".0") + " GiB"
}
