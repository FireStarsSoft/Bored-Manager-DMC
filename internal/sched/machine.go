package sched

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// overheated: from this temperature on, the jobs on the machine are told.
const overheated = 90

// offReadings in a row that a machine does not run mean that it is gone.
const offReadings = 2

// machine is what is known of one machine.
type machine struct {
	Boot   string
	Total  Level
	Room   Level // Total - reserve - outside load, at the last reading
	Paused bool  // by the person who runs the machines
	Opens  Point // closed before this: it rests

	PausedUntil Point // zero: until further notice
	Restarts    int   // new identities seen

	says     string // the identity in the last report about it, used or not; see twin
	docker   string // that of the container service, from the same report
	said     Point  // when that was
	trouble  string // why it shall take no job, from the last report
	reported Point  // outermost machines: last report of the agent
	read     Point  // last good reading; zero: what is known of its load says nothing about now
	disk     int64
	temp     float64
	off      int // readings in a row that it does not run
	loads    []sample
	rooms    []sample // each room and since when, for the largest one in the window
	closed   Point
}

// sample is a level and when it was read.
type sample struct {
	at Point
	v  Level
}

func (m *machine) known() bool { return m.Total != Level{} }

func (l Level) minus(o Level) Level { return Level{l.CPU - o.CPU, l.Mem - o.Mem, l.Commit - o.Commit} }

func (l Level) plus(o Level) Level { return Level{l.CPU + o.CPU, l.Mem + o.Mem, l.Commit + o.Commit} }

func (l Level) most(o Level) Level {
	return Level{max(l.CPU, o.CPU), max(l.Mem, o.Mem), max(l.Commit, o.Commit)}
}

// size is what a machine has for jobs when nothing else runs.
func (s *State) size(m int) Level { return s.machines[m].Total.minus(s.lay.machines[m].Reserve) }

// counted is a level without what does not count on the machine.
func (p *place) counted(l Level) Level {
	if !p.CountCommit {
		l.Commit = 0
	}
	return l
}

// heard: the last reading is fresh enough.
func (s *State) heard(m int) bool {
	at := s.machines[m].read
	return !at.IsZero() && s.now.Sub(at) <= s.lay.times.Stale
}

// shut says why a machine takes no new job, looking at it and at every machine around it. nil: it is open. One that is silent because one
// around it is silent has the block of that one: there is the cause.
func (s *State) shut(m int) *Block {
	var silent *Block
	for _, i := range s.lay.machines[m].path {
		closed := s.shutItself(i)
		switch {
		case closed != nil && closed.Kind == BlockSilent:
			silent = closed
		case closed != nil && silent == nil:
			return closed
		}
	}
	return silent
}

func (s *State) shutItself(i int) *Block {
	m, p := &s.machines[i], &s.lay.machines[i]
	closed := func(kind BlockKind, ends Point, why string) *Block {
		return &Block{Kind: kind, Machine: p.Name, Ends: ends, Why: why}
	}
	switch {
	case s.twin(i) >= 0:
		return closed(BlockDuplicate, 0, s.duplicate(i))
	case m.off > 0:
		return closed(BlockOff, 0, p.Name+" does not run")
	case m.trouble != "" && s.now.Sub(s.machines[p.root].reported) <= s.lay.times.Stale:
		return closed(BlockTrouble, 0, p.Name+": "+m.trouble)
	case !s.heard(i):
		return closed(BlockSilent, 0, "no contact with "+p.Name)
	case p.Untested: // before the pause: who only reads this one shall not think that the end of the pause opens it
		return closed(BlockUntested, 0, p.Name+" is not tested yet: dmc agent add "+p.Name)
	case m.Paused && !m.PausedUntil.IsZero():
		return closed(BlockPaused, m.PausedUntil, fmt.Sprintf("%s is paused for another %s", p.Name, left(m.PausedUntil.Sub(s.now))))
	case m.Paused:
		return closed(BlockPaused, 0, p.Name+" is paused")
	case s.now < m.Opens:
		return closed(BlockResting, m.Opens, fmt.Sprintf("%s rests for %s after a restart, a gap in its readings or a dropped job", p.Name, left(m.Opens.Sub(s.now))))
	case m.disk < p.MinDisk:
		return closed(BlockDisk, 0, fmt.Sprintf("%s has %s of free disk, less than %s", p.Name, gib(m.disk), gib(p.MinDisk)))
	case p.MaxTempC > 0 && !(m.temp > 0):
		return closed(BlockNoTemp, 0, "the temperature of "+p.Name+" is not known")
	case p.MaxTempC > 0 && m.temp > p.MaxTempC:
		return closed(BlockHot, 0, fmt.Sprintf("%s is at %.1f degrees, above %.1f", p.Name, m.temp, p.MaxTempC))
	}
	return nil
}

// noteClosed keeps since when each machine has been closed without a break.
func (t *turn) noteClosed() {
	for i := range t.machines {
		if t.shut(i) == nil {
			t.machines[i].closed = 0
		} else if t.machines[i].closed.IsZero() {
			t.machines[i].closed = t.now
		}
	}
}

// doorless: closed for so long that tickets waiting for it hold no door there.
func (s *State) doorless(m int) bool {
	since := s.machines[m].closed
	return !since.IsZero() && s.past(since, s.lay.times.ClosedDoor)
}

// bestRoom is the largest room, resource by resource, that was there at some time in the window.
func (s *State) bestRoom(m int) Level {
	best, start := s.machines[m].Room, s.now.Add(-s.lay.times.DoorWindow)
	for _, r := range slices.Backward(s.machines[m].rooms) {
		best = best.most(r.v)
		if r.at <= start {
			break
		}
	}
	return best
}

func (ev Pause) apply(t *turn) string {
	i, until := t.lay.machine(ev.Machine), ev.Until
	if !ev.Paused {
		until = 0
	}
	switch {
	case i < 0:
		t.refuse(CodeInvalid, fmt.Sprintf("machine %s is not configured", ev.Machine))
	case !until.IsZero() && until <= t.now:
		t.refuse(CodeInvalid, "the end of the pause has passed already")
	case t.machines[i].Paused != ev.Paused || t.machines[i].PausedUntil != until:
		t.machines[i].Paused, t.machines[i].PausedUntil, t.res.Save = ev.Paused, until, true
	}
	return ""
}

func (Tick) apply(*turn) string { return "" }

func (r Report) apply(t *turn) string {
	if problem := t.checkReport(r); problem != "" {
		t.refuse(CodeInvalid, problem)
		return ""
	}
	root := t.lay.machine(r.Machine)
	skip := t.twins(r)
	if slices.Contains(skip, root) {
		return "" // nothing that the agent says is used
	}
	t.connect(root, r.NewConnection)
	for _, m := range t.lay.machines[root].tree {
		if !slices.Contains(skip, m) {
			t.res.Used = append(t.res.Used, t.lay.machines[m].Name)
		}
	}

	readings := map[int]*Reading{}
	for i := range r.Readings {
		if m := t.lay.machine(r.Readings[i].Machine); !slices.Contains(skip, m) {
			readings[m] = &r.Readings[i]
		}
	}
	troubles := map[string]string{}
	for _, p := range r.Troubles {
		troubles[p.Machine] = p.Reason
	}
	for _, m := range t.lay.machines[root].tree { // outer machines first
		t.machines[m].trouble = troubles[t.lay.machines[m].Name]
		if in := readings[m]; in != nil {
			t.identify(m, in)
			t.machines[m].off = 0
		} else if slices.Contains(r.NotRunning, t.lay.machines[m].Name) {
			t.notRunning(m)
		} else {
			t.machines[m].off = 0
		}
	}
	jobs := map[string]*JobReading{}
	for i := range r.Jobs {
		jobs[r.Jobs[i].ID] = &r.Jobs[i]
	}
	for _, l := range t.leases {
		if readings[l.at] == nil { // it says nothing about the jobs of a machine that was not read
			delete(jobs, l.ID)
		}
	}
	for m, in := range readings {
		t.measure(m, in, jobs)
	}
	for _, l := range t.leases {
		if t.lay.machines[l.at].root == root {
			l.see(jobs[l.ID], readings[l.at] != nil, t.State)
		}
	}
	return ""
}

// checkReport refuses a report that cannot be true.
func (s *State) checkReport(r Report) string {
	root := s.lay.machine(r.Machine)
	if root < 0 {
		problem := fmt.Sprintf("machine %s is not configured", r.Machine)
		for _, in := range r.Readings {
			for i := range s.machines {
				if in.Boot != "" && s.machines[i].Boot == in.Boot {
					problem += "; it runs on the kernel of " + s.lay.machines[i].Name
				}
			}
		}
		return problem
	}
	if s.lay.machines[root].root != root {
		return fmt.Sprintf("only the agent on %s may report %s", s.lay.machines[s.lay.machines[root].root].Name, r.Machine)
	}
	var seen []int
	see := func(name string) (int, string) {
		m := s.lay.machine(name)
		switch {
		case m < 0:
			return m, fmt.Sprintf("machine %s is not configured", name)
		case s.lay.machines[m].root != root:
			return m, fmt.Sprintf("the agent on %s may not report %s", r.Machine, name)
		case slices.Contains(seen, m):
			return m, name + " is in the report twice"
		}
		seen = append(seen, m)
		return m, ""
	}
	for _, in := range r.Readings {
		m, problem := see(in.Machine)
		switch {
		case problem != "":
			return problem
		case in.Boot == "":
			return in.Machine + " has no identity"
		case in.Total.CPU <= 0 || in.Total.Mem <= 0 || s.lay.machines[m].CountCommit && in.Total.Commit <= 0:
			return "the size of " + in.Machine + " is missing"
		case !s.lay.machines[m].CountCommit && in.Total.Commit > 0:
			return in.Machine + " has no commit limit, but the report gives one: it comes from the agent of another machine"
		case in.Used.CPU < 0 || in.Used.Mem < 0 || in.Used.Commit < 0:
			return "the use of " + in.Machine + " is below zero"
		case absurd(in.Total.CPU, in.Total.Mem, in.Total.Commit):
			return "the size of " + in.Machine + " is more than any machine has"
		case absurd(in.Used.CPU, in.Used.Mem, in.Used.Commit):
			return "the use of " + in.Machine + " is more than any machine has"
		}
	}
	for _, name := range r.NotRunning {
		if m, problem := see(name); problem != "" {
			return problem
		} else if m == root {
			return "an agent cannot report that its own machine does not run"
		}
	}
	var troubled []string
	for _, p := range r.Troubles {
		m := s.lay.machine(p.Machine)
		switch {
		case m < 0 || s.lay.machines[m].root != root:
			return fmt.Sprintf("the agent on %s may not report %s", r.Machine, p.Machine)
		case strings.TrimSpace(p.Reason) == "":
			return "the trouble of " + p.Machine + " has no reason"
		case slices.Contains(troubled, p.Machine):
			return "the trouble of " + p.Machine + " is in the report twice"
		case slices.Contains(r.NotRunning, p.Machine):
			return p.Machine + " cannot be in trouble and not running"
		}
		troubled = append(troubled, p.Machine)
	}
	for _, j := range r.Jobs {
		if j.Use.CPU < 0 || j.Use.Mem < 0 {
			return "the use of " + j.ID + " is below zero"
		} else if absurd(j.Use.CPU, j.Use.Mem) {
			return "the use of " + j.ID + " is more than any machine has"
		}
	}
	return ""
}

// twin returns another machine whose agent says the same identity as that of machine i, or -1. It compares only what both say
// now, so it is over as soon as one of them says something else, or nothing.
func (s *State) twin(i int) int {
	says := func(m int) bool {
		at := s.machines[m].said
		return !at.IsZero() && s.now.Sub(at) <= s.lay.times.Stale
	}
	m := &s.machines[i]
	for o := range s.machines {
		if other := &s.machines[o]; o != i && says(i) && says(o) && (other.says == m.says || m.docker != "" && other.docker == m.docker) {
			return o
		}
	}
	return -1
}

func (s *State) duplicate(i int) string {
	return fmt.Sprintf("duplicate kernel: %s and %s report the same identity", s.lay.machines[i].Name, s.lay.machines[s.twin(i)].Name)
}

// twins notes what the machines of a report say they are. It returns those that say the same as another one: their readings are
// not used, so no job ends by them.
func (t *turn) twins(r Report) (skip []int) {
	for _, in := range r.Readings {
		m := &t.machines[t.lay.machine(in.Machine)]
		m.says, m.docker, m.said = in.Boot, in.Docker, t.now
	}
	for _, in := range r.Readings {
		if m := t.lay.machine(in.Machine); t.twin(m) >= 0 {
			skip = append(skip, m)
			t.refuse(CodeInvalid, t.duplicate(m))
		}
	}
	return skip
}

// connect notes a sign of the agent. After a new connection or a gap no row of readings goes on. Whether a machine rests is up to
// measure.
func (t *turn) connect(root int, first bool) {
	last := t.machines[root].reported
	t.machines[root].reported = t.now
	if !first && !last.IsZero() && t.now.Sub(last) <= t.lay.times.Stale {
		return
	}
	for _, m := range t.lay.machines[root].tree {
		t.machines[m].off = 0
	}
	for _, l := range t.leases {
		if t.lay.machines[l.at].root == root {
			l.forget()
		}
	}
}

func (t *turn) rest(m int, d time.Duration) {
	if until := t.now.Add(d); until > t.machines[m].Opens {
		t.machines[m].Opens, t.res.Save = until, true
	}
}

// identify compares the identity with the last one: a new one means that the machine has restarted.
func (t *turn) identify(i int, in *Reading) {
	m := &t.machines[i]
	if m.Boot != in.Boot {
		if m.Boot != "" {
			m.Restarts++
			t.lose(i)
			for o := range t.machines {
				if t.lay.under(o, i) {
					t.rest(o, t.lay.times.WarmBoot)
				}
			}
		}
		m.Boot, t.res.Save = in.Boot, true
	}
}

func (t *turn) notRunning(i int) {
	m := &t.machines[i]
	if m.off++; m.off >= offReadings {
		t.lose(i)
	}
}

// lose ends every seat on a machine and inside it.
func (t *turn) lose(i int) {
	for _, l := range slices.Clone(t.leases) {
		if t.lay.under(l.at, i) {
			t.endLease(l, CauseLost).LostWith = t.lay.machines[i].Name
		}
	}
}

// measure works out the outside load of one reading and the room that is left for jobs. The jobs are taken off before
// anything is smoothed: otherwise the memory of a job that has ended would count as outside load for the whole window.
//
// A machine that was not heard until now rests first, whatever the reason was: one reading does not show the peak.
func (t *turn) measure(i int, in *Reading, jobs map[string]*JobReading) {
	if !t.heard(i) {
		t.rest(i, t.lay.times.WarmAgent)
	}
	m, p := &t.machines[i], &t.lay.machines[i]
	load := in.Used
	for _, l := range t.leases {
		if j := jobs[l.ID]; j != nil && t.lay.under(l.at, i) {
			load = load.minus(Level{j.Use.CPU, j.Use.Mem, j.Use.Mem})
		}
	}
	m.loads = slices.DeleteFunc(put(m.loads, sample{t.now, p.counted(load.most(Level{}))}), func(s sample) bool { return t.past(s.at, t.lay.times.LoadWindow) })
	var peak Level
	var cpu int64
	for _, s := range m.loads {
		peak, cpu = peak.most(s.v), cpu+s.v.CPU
	}
	n := int64(len(m.loads))
	peak.CPU = (cpu + n - 1) / n // CPU: the mean, because too little of it only makes work slower
	m.Total, m.read, m.disk, m.temp = in.Total, t.now, in.FreeDisk, in.TempC
	m.Room = p.counted(in.Total.minus(p.Reserve).minus(peak))
	rooms, start := put(m.rooms, sample{t.now, m.Room}), t.now.Add(-t.lay.times.DoorWindow)
	for len(rooms) > 1 && rooms[1].at <= start {
		rooms = rooms[1:]
	}
	m.rooms = rooms
}

// measureAgain closes a machine and those around it until enough is known of their load. A seat there ends while its work may go
// on, and that work was taken off in every sample so far. The largest room of the door stays: when the work ends, that room
// is there again.
func (t *turn) measureAgain(i int) {
	for _, m := range t.lay.machines[i].path {
		t.machines[m].loads, t.machines[m].read = nil, 0
		t.rest(m, t.lay.times.WarmDrop)
	}
}

// put returns a new list with one more sample. One from the same moment is replaced.
func put(list []sample, s sample) []sample {
	if n := len(list); n > 0 && list[n-1].at == s.at {
		list = list[:n-1]
	}
	return append(slices.Clip(list), s)
}
