package sched

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand"
	"slices"
	"strings"
	"time"
)

// The oracle checks a State from the outside. It keeps its own books from the events alone, works out by itself which
// machines are open, how much room they have and which jobs must have ended, and tests every seat that was given against
// all combinations of jobs. It decides nothing by the rules of the package. It looks inside a State only to see whether the old
// one has changed and whether a Save was missing.
type oracle struct {
	cfg   Config
	s     *State
	now   Point
	hosts map[string]*host
	last  map[string]Point // last report of each agent; zero: none since the start
	jobs  map[string]*entry
	keys  map[string]string // request key -> job
	order int
	saved Point // the last Save
	fails []string
	seen  map[string]int // what the stories have reached
	r     *rand.Rand
}

type host struct {
	cfg         MachineConfig
	total       Level
	outside     Level // truth, as the world has it
	boot        string
	agentAway   bool
	unread, off bool
	paused      bool
	says        string // the identity in the last report, used or not
	said        Point
	until       Point  // the end of the pause; zero: none
	why         string // what the agent will say against the machine
	trouble     string // what it said in its last report
	restarts    int
	offCount    int
	warm        Point // closed before this
	read        Point // last good reading
	outs, rooms []moment
	closed      *Point
	disk        int64
}

// moment is a value and the time from which it holds.
type moment struct {
	at Point
	v  Level
}

type entry struct {
	id, from  string
	num       int
	ask       Submit
	names     []string // runners it may get
	arrived   Point
	waiters   map[string]Point // last sign of each
	runs      map[string]bool  // which of them would do the work
	runner    string           // the latest command that came to do the work
	replaced  map[string]bool  // those before it
	waitDead  bool             // the waiting command says nothing any more
	left      Point            // when the last one was gone
	parked    *Point
	cancelled bool
	outed     bool // it makes room for a newer job

	// with a seat
	machine       string
	given         Amount
	granted       Point
	started       *Point
	holder        string            // who does the work, or did it last
	followed      map[string]bool   // holders before it: they are among the replaced ones too
	holders       map[string]Point  // by step; the first command has none
	dead          map[string]bool   // holders that say nothing any more
	cut           map[string]Point  // steps that were cut off, and since when they can come back; zero: the time does not run
	by            map[string]string // whose step it is, also of one that was cut off
	closing, lost bool
	dropped       bool
	use, known    Amount
	peak          Amount
	work          bool
	empty         int // readings in a row without work, since the last holder left
	quiet         *Point
}

func inside(m, outer string) bool { return m == outer || strings.HasPrefix(m, outer+"/") }

func newOracle(c setup, seed int64) *oracle {
	s, err := New(c.cfg)
	if err != nil {
		panic(err)
	}
	o := &oracle{cfg: c.cfg, s: s, now: epoch, hosts: map[string]*host{}, last: map[string]Point{}, jobs: map[string]*entry{},
		keys: map[string]string{}, seen: map[string]int{}, r: rand.New(rand.NewSource(seed))}
	for _, m := range c.cfg.Machines {
		st := c.sites[m.Name]
		out := Level{CPU: st.total.CPU - m.Reserve.CPU - st.room.CPU, Mem: st.total.Mem - m.Reserve.Mem - st.room.Mem, Commit: st.total.Commit - m.Reserve.Commit - st.room.Commit}
		o.hosts[m.Name] = &host{cfg: m, total: st.total, outside: out, boot: st.boot, disk: 100 * GiB}
	}
	return o
}

func (o *oracle) fail(format string, a ...any) {
	o.fails = append(o.fails, o.now.Sub(epoch).String()+": "+fmt.Sprintf(format, a...))
}

func (o *oracle) fresh(m string) bool {
	return !o.hosts[m].read.IsZero() && o.now.Sub(o.hosts[m].read) <= o.cfg.Times.Stale
}

// twin: another agent gives the same identity now.
func (o *oracle) twin(m string) bool {
	now := func(h *host) bool { return !h.said.IsZero() && o.now.Sub(h.said) <= o.cfg.Times.Stale }
	for n, h := range o.hosts {
		if n != m && now(h) && now(o.hosts[m]) && h.says == o.hosts[m].says {
			return true
		}
	}
	return false
}

// unused: m is read in the report of now, and that is not used because of a twin.
func (o *oracle) unused(m string) bool {
	h := o.hosts[m]
	return !h.off && !h.unread && o.twin(m)
}

func (o *oracle) open(m string) bool {
	for n, h := range o.hosts {
		troubled := h.trouble != "" && o.now.Sub(o.last[outermost(n)]) <= o.cfg.Times.Stale
		if inside(m, n) && (!o.fresh(n) || troubled || o.now < h.warm || h.paused || o.twin(n) || h.offCount > 0 || h.disk < h.cfg.MinDisk) {
			return false
		}
	}
	return true
}

func (e *entry) seat() bool { return e.machine != "" }

// hold is what a seat takes: the larger of what was asked and what is used.
func (e *entry) hold() Amount {
	return Amount{max(e.given.CPU, e.known.CPU), max(e.given.Mem, e.known.Mem)}
}

// there is the command that does the work, or nothing.
func (e *entry) there() string {
	if _, there := e.holders[""]; there {
		return e.holder
	}
	return ""
}

// waits takes in the sign of a command that waits, and says what the answer to it must be.
func (o *oracle) waits(e *entry, who, from string, runs bool) (code Code, out string) {
	switch {
	case outermost(from) != outermost(e.from):
		return CodeImpossible, ""
	case e.seat() && e.closing:
		return CodeGone, ""
	case runs && e.replaced[who]:
		o.seen["replaced and asks again"]++
		if e.seat() {
			o.seen["replaced and asks for the seat"]++
		}
		return CodeReplaced, ""
	case e.seat():
		by := e.there()
		if runs && by != "" && by != who {
			o.seen["run for a seat that is taken"]++
			return CodeHeld, ""
		}
		if by == who {
			e.holders[""] = o.now
		}
		return CodeOK, ""
	}
	if runs && e.runner != who {
		if e.runner != "" {
			e.replaced[e.runner] = true
		}
		for w := range e.waiters {
			if e.runs[w] {
				out = w
				delete(e.waiters, w)
				o.seen["replaced"]++
			}
		}
		e.runner = who
	}
	e.waiters[who], e.runs[who], e.parked = o.now, runs, nil
	return CodeOK, out
}

// silent lets the commands that have said nothing for too long be gone, and with them what follows by time alone.
func (o *oracle) silent() {
	for _, h := range o.hosts {
		if h.paused && !h.until.IsZero() && o.now >= h.until {
			h.paused, h.until = false, 0
			o.seen["pause over"]++
		}
	}
	for _, e := range o.jobs {
		if e.seat() {
			for h, at := range e.holders {
				if o.now.Sub(at) >= o.cfg.Times.HolderLost {
					delete(e.holders, h)
					e.empty, e.quiet = 0, nil
					if h != "" {
						e.cut[h] = 0
					}
				}
			}
			if !o.fresh(e.machine) {
				e.empty = 0
			}
			if !o.open(e.machine) {
				e.quiet = nil
				for step := range e.cut {
					e.cut[step] = 0
				}
			}
			continue
		}
		for w, at := range e.waiters {
			if o.now.Sub(at) >= o.cfg.Times.HolderLost {
				delete(e.waiters, w)
				e.left = max(e.left, at)
			}
		}
		if e.parked == nil && len(e.waiters) == 0 && o.now.Sub(e.left) >= o.cfg.Times.Grace {
			at := o.now
			e.parked = &at
			o.seen["parked"]++
		}
	}
	for n, h := range o.hosts {
		if o.open(n) {
			h.closed = nil
		} else if h.closed == nil {
			at := o.now
			h.closed = &at
		}
	}
}

// send applies an event, after the books have been written, and checks the outcome.
func (o *oracle) send(ev Event) Result {
	var before []byte
	var whole string
	probe := o.r.Intn(200) == 0
	switch ev.(type) {
	case Report, Tick, Wait:
	case Hold: // most are signs of life
		probe = o.r.Intn(40) == 0
	default: // these change what must be stored
		probe = o.r.Intn(4) == 0
	}
	if probe {
		before, whole = o.s.Snapshot(), dump(o.s)
	}
	old := o.s
	next, res := old.Apply(o.now, ev)
	if probe {
		if whole != dump(old) {
			o.fail("Apply changed the old state")
		}
		if !res.Save && !bytes.Equal(lasting(before), lasting(next.Snapshot())) {
			o.fail("%T changed what must be stored, without Save:\n%s\n%s", ev, lasting(before), lasting(next.Snapshot()))
		}
	}
	o.s = next
	if s, ok := ev.(Submit); ok {
		o.submitted(s, res)
	}
	o.check(res)
	return res
}

// dump writes everything that a State holds, also what is not stored.
func dump(s *State) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%v %d %+v\n", s.now, s.count, s.machines)
	for _, k := range s.tickets {
		fmt.Fprintf(&b, "%+v\n", *k)
	}
	for _, l := range s.leases {
		fmt.Fprintf(&b, "%+v\n", *l)
	}
	for _, f := range s.finished {
		fmt.Fprintf(&b, "%+v\n", *f)
	}
	return b.String()
}

// lasting is a Snapshot without what every reading or sign changes.
func lasting(snapshot []byte) []byte {
	var v stored
	if err := json.Unmarshal(snapshot, &v); err != nil {
		panic(err)
	}
	v.Now = 0
	for n, m := range v.Machines {
		m.Room, m.Total = Level{}, Level{}
		v.Machines[n] = m
	}
	for _, l := range v.Leases {
		l.Use, l.Peak, l.Work = Amount{}, Amount{}, nil
		l.First = min(l.First, 1) // there or not
	}
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// submitted compares the answer to a request with the rules about labels, size, reach and approval.
func (o *oracle) submitted(ev Submit, res Result) {
	if id, known := o.keys[ev.Key]; known && ev.Key != "" {
		var code Code // of a job that has ended: nothing to say
		var out string
		if e := o.jobs[id]; e != nil && (e.seat() || o.ending(e) == "") {
			code, out = o.waits(e, ev.Who, ev.From, ev.Runs)
		}
		if res.Code != code || !res.Repeated || res.Job.ID != id || res.Replaced != out {
			o.fail("a known key gave %+v instead of %s with code %d, replacing %q", res, id, code, out)
		}
		o.seen[fmt.Sprintf("repeated key %d", code)]++
		return
	}
	code, names := o.mayGet(ev)
	if ev.Important && (ev.CPUMax || ev.MemMax) {
		code = CodeInvalid
	}
	if code == CodeOK && ev.Important {
		for _, e := range o.jobs {
			if !e.seat() && e.ask.Important && e.ask.Project == ev.Project {
				code = CodeInvalid
				o.seen["second important"]++
			}
		}
	}
	if full, out := o.shareOf(ev); full && out == nil {
		code = CodeInvalid
		o.seen["share is full"]++
	} else if full && code == CodeOK {
		out.outed = true
		o.seen["share makes room"]++
	} else if full {
		o.seen["share makes no room for a refused one"]++
	}
	o.seen[fmt.Sprintf("code %d", code)]++
	if res.Code != code {
		o.fail("%+v answers %d (%s), expected %d", ev, res.Code, res.Reason, code)
		return
	}
	if code != CodeOK {
		return
	}
	o.order++
	e := &entry{id: res.Job.ID, from: ev.From, num: o.order, ask: ev, names: names, arrived: o.now,
		waiters: map[string]Point{ev.Who: o.now}, runs: map[string]bool{ev.Who: ev.Runs}, replaced: map[string]bool{}}
	if ev.Runs {
		e.runner = ev.Who
	}
	o.jobs[res.Job.ID] = e
	if ev.Key != "" {
		o.keys[ev.Key] = res.Job.ID
	}
}

// shareOf tells whether the share of a request is used up, and which ticket then ends for it. The stories never have as many jobs as the
// limit for all: TestSequences looks at that one.
func (o *oracle) shareOf(ev Submit) (full bool, out *entry) {
	if ev.Most == 0 {
		return false, nil
	}
	count := 0
	for _, e := range o.jobs {
		if e.ask.Most == 0 || e.from != ev.From || !e.seat() && o.ending(e) != "" {
			continue
		}
		if count++; !e.seat() && e.parked != nil && (out == nil || e.num < out.num) {
			out = e
		}
	}
	return count >= ev.Most, out
}

// mayGet works out the runners for a request from the configuration alone.
func (o *oracle) mayGet(ev Submit) (Code, []string) {
	windows, linux := slices.Contains(ev.Need, "windows"), slices.Contains(ev.Need, "linux")
	if windows && linux {
		return CodeInvalid, nil
	}
	need := slices.Clone(ev.Need)
	if ev.Runner == "" && !windows && !linux {
		need = append(need, "linux")
	}
	var names []string
runners:
	for _, r := range o.cfg.Runners {
		if ev.Runner != "" && ev.Runner != r.Name {
			continue
		}
		for _, l := range need {
			if !slices.Contains(r.Labels, l) {
				continue runners
			}
		}
		if r.Exclusive != "" && (!slices.Contains(r.Allow, ev.Project) || ev.Runner == "" && !slices.Contains(ev.Need, r.Exclusive)) {
			continue
		}
		if r.SSH == "" && outermost(ev.From) != outermost(r.Machine) {
			o.seen["out of reach"]++
			continue
		}
		for n, h := range o.hosts {
			if inside(r.Machine, n) && (ev.CPU > h.total.CPU-h.cfg.Reserve.CPU || ev.Mem > h.total.Mem-h.cfg.Reserve.Mem ||
				h.cfg.CountCommit && ev.Mem > h.total.Commit-h.cfg.Reserve.Commit) {
				continue runners
			}
		}
		names = append(names, r.Name)
	}
	if len(names) == 0 {
		return CodeImpossible, nil
	}
	return CodeOK, names
}

// report is one round of the agent of root. The books take it in before the State does.
func (o *oracle) report(root string, fresh bool) Result {
	r := Report{Machine: root, NewConnection: fresh}
	o.silent()
	if o.unused(root) {
		for _, m := range o.cfg.Machines {
			if h := o.hosts[m.Name]; outermost(m.Name) == root && !h.off && !h.unread {
				r.Readings = append(r.Readings, Reading{Machine: m.Name, Boot: h.boot, Total: h.total, Used: m.Reserve})
			}
		}
		return o.send(r) // nothing of it is used
	}
	gap := o.last[root].IsZero() || o.now.Sub(o.last[root]) > o.cfg.Times.Stale
	o.last[root] = o.now
	covered := map[string]bool{}
	for _, m := range o.cfg.Machines {
		n, h := m.Name, o.hosts[m.Name]
		if outermost(n) != root {
			continue
		}
		if fresh || gap {
			h.offCount = 0
			for _, e := range o.jobs {
				if e.machine == n {
					e.empty, e.quiet = 0, nil
				}
			}
		}
		if h.trouble = h.why; h.off {
			h.trouble = ""
		} else if h.why != "" {
			r.Troubles = append(r.Troubles, Trouble{n, h.why})
			o.seen["trouble"]++
		}
		switch {
		case h.off:
			r.NotRunning = append(r.NotRunning, n)
			if h.offCount++; h.offCount >= 2 {
				o.lose(n)
				o.seen["found off twice"]++
			}
		case h.unread:
			h.offCount = 0
		case o.unused(n):
			h.offCount = 0
			r.Readings = append(r.Readings, Reading{Machine: n, Boot: h.boot, Total: h.total, Used: m.Reserve})
		default:
			h.offCount = 0
			covered[n] = true
		}
	}
	for _, m := range o.cfg.Machines {
		n, h := m.Name, o.hosts[m.Name]
		if outermost(n) != root {
			continue
		}
		if !covered[n] {
			for _, e := range o.jobs {
				if e.machine == n {
					e.empty, e.quiet = 0, nil
				}
			}
			continue
		}
		used := h.outside
		for _, e := range o.jobs {
			if e.seat() && covered[e.machine] && inside(e.machine, n) && !e.lost {
				used.CPU, used.Mem = used.CPU+e.use.CPU, used.Mem+e.use.Mem
				used.Commit += e.use.Mem
			}
		}
		if !m.CountCommit {
			used.Commit = 0
		}
		r.Readings = append(r.Readings, Reading{Machine: n, Boot: h.boot, Total: h.total, Used: used, FreeDisk: h.disk})
		if !o.fresh(n) { // no usable reading for longer than Stale, or none yet
			h.warm = max(h.warm, o.now.Add(o.cfg.Times.WarmAgent))
			if !fresh && !gap {
				o.seen["read again by an agent that was there"]++
			}
		} else if fresh {
			o.seen["a new connection without a gap"]++
		}
		h.read = o.now
		h.outs = renew(h.outs, moment{o.now, h.outside})
		h.outs = slices.DeleteFunc(h.outs, func(m moment) bool { return o.now.Sub(m.at) >= o.cfg.Times.LoadWindow })
		h.rooms = renew(h.rooms, moment{o.now, h.room()})
	}
	for _, e := range o.jobs {
		if !covered[e.machine] || e.lost {
			continue
		}
		j := JobReading{ID: e.id, Use: e.use}
		e.peak = Amount{max(e.peak.CPU, e.use.CPU), max(e.peak.Mem, e.use.Mem)}
		if e.work {
			j.Work = []string{"c"}
			e.empty, e.known, e.quiet = 0, e.use, nil
			if e.started == nil {
				at := o.now
				e.started = &at
			}
		} else {
			e.empty++
			if e.use != (Amount{}) {
				e.known = e.use
			} else if e.empty >= o.cfg.Times.EndReadings {
				e.known = Amount{}
			}
		}
		if e.work || e.use != (Amount{}) {
			r.Jobs = append(r.Jobs, j)
		}
	}
	return o.send(r)
}

func renew(list []moment, m moment) []moment {
	if n := len(list); n > 0 && list[n-1].at == m.at {
		list = list[:n-1]
	}
	return append(list, m)
}

// room is what outside load has left: the peak of memory and the mean of CPU over the window.
func (h *host) room() Level {
	var sum, mem, commit int64
	for _, m := range h.outs {
		sum, mem, commit = sum+m.v.CPU, max(mem, m.v.Mem), max(commit, m.v.Commit)
	}
	n := int64(len(h.outs))
	l := Level{CPU: h.total.CPU - h.cfg.Reserve.CPU - (sum+n-1)/n, Mem: h.total.Mem - h.cfg.Reserve.Mem - mem}
	if h.cfg.CountCommit {
		l.Commit = h.total.Commit - h.cfg.Reserve.Commit - commit
	}
	return l
}

func (o *oracle) lose(m string) {
	for _, e := range o.jobs {
		if e.seat() && inside(e.machine, m) {
			e.lost = true
		}
	}
}

// dropping ends a job by hand. Where it had a seat, the load is measured from the start again.
func (o *oracle) dropping(e *entry) {
	e.dropped = true
	for n, h := range o.hosts {
		if e.seat() && inside(e.machine, n) {
			h.outs, h.read, h.warm = nil, 0, max(h.warm, o.now.Add(5*time.Minute))
		}
	}
}

// reboot: a new identity of m and of everything inside, reported at once if the agent is there.
func (o *oracle) reboot(m string) {
	for n, h := range o.hosts {
		if inside(n, m) {
			h.boot = fmt.Sprintf("%s-%d", n, o.r.Int63())
		}
	}
}

// noteBoots must run before a report: what is newly identified has lost its jobs. It says whether two machines say the same.
func (o *oracle) noteBoots(root string, known map[string]string) (twins bool) {
	for n, h := range o.hosts {
		if outermost(n) == root && !h.off && !h.unread {
			h.says, h.said = h.boot, o.now
		}
	}
	for n := range o.hosts {
		twins = twins || outermost(n) == root && o.unused(n)
	}
	if o.unused(root) {
		return true
	}
	for _, m := range o.cfg.Machines {
		n, h := m.Name, o.hosts[m.Name]
		if outermost(n) != root || h.off || h.unread || o.unused(n) || known[n] == h.boot {
			continue
		}
		if known[n] != "" {
			h.restarts++
			o.lose(n)
			for i, g := range o.hosts {
				if inside(i, n) {
					g.warm = max(g.warm, o.now.Add(o.cfg.Times.WarmBoot))
				}
			}
			o.seen["restarted"]++
		}
		known[n] = h.boot
	}
	return twins
}

// check compares the State with the books after an event.
func (o *oracle) check(res Result) {
	o.silent()
	want := map[string]Cause{}
	for id, e := range o.jobs {
		if c := o.ending(e); c != "" {
			want[id] = c
		}
	}
	var grants []*entry
	for _, c := range res.Changes {
		e := o.jobs[c.ID]
		if e == nil {
			o.fail("a change of an unknown job: %+v", c)
			continue
		}
		switch c.Phase {
		case PhaseEnded:
			o.seen["ended "+string(c.Cause)]++
			if want[c.ID] != c.Cause {
				o.fail("%s ended as %s, expected %q (%+v)", c.ID, c.Cause, want[c.ID], *e)
			}
			delete(want, c.ID)
			delete(o.jobs, c.ID)
		case PhaseGranted, PhaseRunning:
			if !e.seat() {
				o.grant(e, grants)
				grants = append(grants, e)
			}
		}
	}
	if res.Save {
		o.saved = o.now
	} else if o.now.Sub(o.saved) >= 5*time.Minute {
		o.fail("nothing was stored for %v", o.now.Sub(o.saved))
	}
	for id, c := range want {
		o.fail("%s should have ended as %s: %+v", id, c, *o.jobs[id])
		delete(o.jobs, id)
	}
	o.compare(res)
	if len(res.Changes) > 0 || o.r.Intn(20) == 0 {
		o.nobodyForgotten()
	}
}

// ending says how a job must end now, or nothing.
func (o *oracle) ending(e *entry) Cause {
	t := o.cfg.Times
	switch {
	case e.dropped:
		return CauseDropped
	case !e.seat() && e.cancelled:
		return CauseCancelled
	case !e.seat() && e.outed:
		return CauseExpired
	case !e.seat():
		if e.parked != nil && o.now.Sub(*e.parked) >= t.KeepParked {
			return CauseExpired
		}
		return ""
	case e.lost:
		return CauseLost
	}
	still := len(e.holders) == 0 && e.empty >= t.EndReadings
	if len(e.holders) > 0 || !o.open(e.machine) {
		e.quiet = nil
	} else if still && e.quiet == nil {
		at := o.now
		e.quiet = &at
	}
	long := e.quiet != nil && o.now.Sub(*e.quiet) >= t.Idle
	for step, since := range e.cut {
		switch {
		case !o.open(e.machine):
			e.cut[step] = 0
		case since.IsZero():
			e.cut[step] = o.now
		case o.now.Sub(since) >= t.Idle:
			delete(e.cut, step)
			o.seen["step given up"]++
		}
	}
	if e.closing {
		if still && o.fresh(e.machine) && len(e.cut) == 0 {
			return CauseReleased
		}
		return ""
	}
	if long && e.started == nil {
		return CauseNeverStarted
	}
	if long {
		return CauseIdle
	}
	return ""
}

func (o *oracle) before(a, b *entry) bool {
	rank := func(e *entry) Point {
		if e.ask.Important {
			return e.arrived.Add(-o.cfg.Times.HeadStart)
		}
		return e.arrived
	}
	if rank(a) != rank(b) {
		return rank(a) < rank(b)
	}
	return a.num < b.num
}

type claim struct {
	machine string
	a       Amount
}

// fits adds up everything on every machine around m and compares it with the rooms.
func (o *oracle) fits(jobs []claim, rooms map[string]Level, m string) bool {
	for n, h := range o.hosts {
		if !inside(m, n) {
			continue
		}
		var c, g int64
		for _, j := range jobs {
			if inside(j.machine, n) {
				c, g = c+j.a.CPU, g+j.a.Mem
			}
		}
		if c > rooms[n].CPU || g > rooms[n].Mem || h.cfg.CountCommit && g > rooms[n].Commit {
			return false
		}
	}
	return true
}

func (o *oracle) roomsNow() map[string]Level {
	out := map[string]Level{}
	for n, h := range o.hosts {
		if len(h.rooms) > 0 {
			out[n] = h.rooms[len(h.rooms)-1].v
		}
	}
	return out
}

// roomsBest is the largest room that was there at any time in the window.
func (o *oracle) roomsBest() map[string]Level {
	out := map[string]Level{}
	for n, h := range o.hosts {
		var best *Level
		for i, m := range h.rooms {
			if i+1 < len(h.rooms) && h.rooms[i+1].at <= o.now.Add(-o.cfg.Times.DoorWindow) {
				continue // replaced before the window began
			}
			if best == nil {
				v := m.v
				best = &v
			} else {
				best.CPU, best.Mem, best.Commit = max(best.CPU, m.v.CPU), max(best.Mem, m.v.Mem), max(best.Commit, m.v.Commit)
			}
		}
		if best != nil {
			out[n] = *best
		}
	}
	return out
}

func (o *oracle) runnerIn(e *entry, root string) string {
	for _, r := range o.cfg.Runners {
		if slices.Contains(e.names, r.Name) && outermost(r.Machine) == root {
			return r.Machine
		}
	}
	return ""
}

func (o *oracle) seats(root string, but *entry) (stay, may []claim, old []*entry) {
	for _, e := range o.jobs {
		if e.seat() && e != but && outermost(e.machine) == root {
			if e.started != nil && o.now.Sub(*e.started) >= o.cfg.Times.LongRun {
				stay, old = append(stay, claim{e.machine, e.hold()}), append(old, e)
			} else {
				may = append(may, claim{e.machine, e.hold()})
			}
		}
	}
	return stay, may, old
}

// spoils tries every part of open: is there one with which the fixed jobs, the ticket at the door among them, fit on m and
// around it, but not together with k?
func (o *oracle) spoils(fixed, open []claim, k claim, rooms map[string]Level, m string) bool {
	var on []string
	var limit []int64
	for n, h := range o.hosts {
		if inside(m, n) {
			most := rooms[n].Mem
			if h.cfg.CountCommit {
				most = min(most, rooms[n].Commit)
			}
			on, limit = append(on, n), append(limit, rooms[n].CPU, most)
		}
	}
	if len(limit) > 4 {
		panic("the oracle knows only one machine in another")
	}
	type sums [4]int64
	add := func(s sums, c claim) sums {
		for i, n := range on {
			if inside(c.machine, n) {
				s[2*i], s[2*i+1] = s[2*i]+c.a.CPU, s[2*i+1]+c.a.Mem
			}
		}
		return s
	}
	fits := func(s sums) bool {
		for i, most := range limit {
			if s[i] > most {
				return false
			}
		}
		return true
	}
	var try func(i int, s sums) bool
	try = func(i int, s sums) bool {
		if !fits(s) { // nor with more
			return false
		}
		if !fits(add(s, k)) {
			return true
		}
		return i < len(open) && (try(i+1, add(s, open[i])) || try(i+1, s))
	}
	var s sums
	for _, c := range fixed {
		s = add(s, c)
	}
	return try(0, s)
}

// delays names a ticket that k with amount a on m would delay: there is a combination of jobs and tickets with which that
// ticket gets in without k, but not with k, or there are more than 16 to look at.
func (o *oracle) delays(k *entry, m string, a Amount) (whom string) {
	root := outermost(m)
	stay, may, _ := o.seats(root, k)
	now, best := o.roomsNow(), o.roomsBest()
	for _, p := range o.jobs {
		if p.seat() || p == k || p.parked != nil || !o.before(p, k) {
			continue
		}
		pm := o.runnerIn(p, root)
		if pm == "" {
			continue
		}
		if o.closedLong(pm) {
			o.seen["door away"]++
			continue
		}
		fixed, open := slices.Clone(stay), slices.Clone(may)
		if o.now.Sub(p.arrived) >= o.cfg.Times.LongWait {
			fixed, open = nil, append(open, stay...)
			o.seen["door after a long wait"]++
		} else if len(stay) > 0 {
			o.seen["door behind a long job"]++
		}
		for _, q := range o.jobs {
			if !q.seat() && q != p && q.parked == nil && o.before(q, p) {
				if qm := o.runnerIn(q, root); qm != "" && o.closedLong(qm) {
					o.seen["ahead on a closed machine"]++
				} else if qm != "" {
					open = append(open, claim{qm, Amount{q.ask.CPU, q.ask.Mem}})
				}
			}
		}
		fixed = append(fixed, claim{pm, Amount{p.ask.CPU, p.ask.Mem}})
		alone := o.fits(fixed, now, pm) || o.fits(fixed, best, pm)
		if !alone {
			continue
		}
		if len(open) > 16 {
			o.seen["door of more than 16"]++
			return p.id
		}
		if len(open) > 10 {
			o.seen["door of 11 to 16"]++
		}
		o.seen["door"]++
		for _, rooms := range []map[string]Level{now, best} {
			if o.spoils(fixed, open, claim{m, a}, rooms, pm) {
				return p.id
			}
		}
	}
	return ""
}

func (o *oracle) closedLong(m string) bool {
	c := o.hosts[m].closed
	return c != nil && o.now.Sub(*c) >= o.cfg.Times.ClosedDoor
}

// grant checks one seat at the moment it was given: before it, only the seats of the same event.
func (o *oracle) grant(e *entry, with []*entry) {
	j, ok := o.s.Job(e.id)
	o.seen["seat"]++
	if !ok {
		o.fail("%s has a seat and no view", e.id)
		return
	}
	if e.parked != nil || len(e.waiters) == 0 {
		o.fail("%s got a seat although no command waits", e.id)
	}
	if !o.open(j.Machine) {
		o.fail("%s got a seat on %s, which is closed", e.id, j.Machine)
	}
	if !slices.Contains(e.names, j.Runner) || !slices.ContainsFunc(o.cfg.Runners, func(r RunnerConfig) bool { return r.Name == j.Runner && r.Machine == j.Machine }) {
		o.fail("%s got %s on %s, allowed %v", e.id, j.Runner, j.Machine, e.names)
	}
	g := j.Given
	if g.CPU < e.ask.CPU || g.Mem < e.ask.Mem || g.CPU > e.ask.CPU && !e.ask.CPUMax || g.Mem > e.ask.Mem && !e.ask.MemMax {
		o.fail("%s asked for %d/%d and got %+v", e.id, e.ask.CPU, e.ask.Mem, g)
	}
	if !o.allowed(e, j.Machine, g) {
		o.fail("%s with %+v on %s does not fit or delays %q", e.id, g, j.Machine, o.delays(e, j.Machine, g))
	}
	more := func(m string, least int64) bool { // could it get more on m? memory counts first
		return e.ask.MemMax && o.allowed(e, m, Amount{least, g.Mem + 1}) || e.ask.CPUMax && o.allowed(e, m, Amount{g.CPU + 1, g.Mem})
	}
	if more(j.Machine, g.CPU) {
		o.fail("%s could have more than %+v", e.id, g)
	}
	if g != (Amount{e.ask.CPU, e.ask.Mem}) {
		o.seen["more than the least"]++
	}
	for _, r := range o.cfg.Runners { // no better runner was free
		if !slices.Contains(e.names, r.Name) || r.Name == j.Runner || !o.open(r.Machine) {
			continue
		}
		if e.ask.CPUMax || e.ask.MemMax {
			if more(r.Machine, e.ask.CPU) {
				o.fail("%s got %+v on %s, but %s gives more", e.id, g, j.Runner, r.Name)
			}
			o.seen["choice of the most"]++
			continue
		}
		if o.allowed(e, r.Machine, g) && o.share(e, r.Machine) > o.share(e, j.Machine) {
			o.fail("%s got %s, but %s keeps more free", e.id, j.Runner, r.Name)
		}
		o.seen["choice"]++
	}
	e.machine, e.given, e.granted = j.Machine, g, o.now
	e.holders, e.dead, e.cut, e.by = map[string]Point{}, map[string]bool{}, map[string]Point{}, map[string]string{}
	for w, sign := range e.waiters {
		if e.runs[w] { // it does not know it yet, so the job has not started
			e.holder, e.holders[""] = w, sign
		}
	}
	e.waiters, e.followed = nil, map[string]bool{}
}

func (o *oracle) allowed(e *entry, m string, a Amount) bool {
	stay, may, _ := o.seats(outermost(m), e)
	if !o.fits(append(append(stay, may...), claim{m, a}), o.roomsNow(), m) {
		return false
	}
	return o.delays(e, m, a) == ""
}

// share is the smallest part of any resource that stays free on the machines around m.
func (o *oracle) share(e *entry, m string) float64 {
	stay, may, _ := o.seats(outermost(m), e)
	rooms, low := o.roomsNow(), 2.0
	for n, h := range o.hosts {
		if !inside(m, n) {
			continue
		}
		c, g := e.ask.CPU, e.ask.Mem
		for _, j := range append(stay, may...) {
			if inside(j.machine, n) {
				c, g = c+j.a.CPU, g+j.a.Mem
			}
		}
		low = min(low, float64(rooms[n].CPU-c)/float64(h.total.CPU-h.cfg.Reserve.CPU), float64(rooms[n].Mem-g)/float64(h.total.Mem-h.cfg.Reserve.Mem))
		if h.cfg.CountCommit {
			low = min(low, float64(rooms[n].Commit-g)/float64(h.total.Commit-h.cfg.Reserve.Commit))
		}
	}
	return low
}

// nobodyForgotten: a ticket that waits must have a reason to.
func (o *oracle) nobodyForgotten() {
	for _, e := range o.jobs {
		if e.seat() || e.parked != nil || len(e.waiters) == 0 {
			continue
		}
		for _, r := range o.cfg.Runners {
			if !slices.Contains(e.names, r.Name) || !o.open(r.Machine) {
				continue
			}
			a := Amount{e.ask.CPU, e.ask.Mem}
			if o.allowed(e, r.Machine, a) {
				o.fail("%s waits although it could have %s", e.id, r.Name)
			}
			o.seen["waits for a reason"]++
		}
	}
}

// compare looks at the views: the same jobs, the same order, the same amounts.
func (o *oracle) compare(res Result) {
	var queue []*entry
	live := 0
	for _, e := range o.jobs {
		if e.seat() {
			live++
		} else {
			queue = append(queue, e)
		}
	}
	slices.SortFunc(queue, func(a, b *entry) int {
		if o.before(a, b) {
			return -1
		}
		return 1
	})
	n := 0
	for _, j := range o.s.Jobs() {
		if j.Phase == PhaseEnded {
			continue
		}
		e := o.jobs[j.ID]
		if e == nil {
			o.fail("%s lives on as %s", j.ID, j.Phase)
			continue
		}
		if !e.seat() {
			if n >= len(queue) || queue[n] != e || j.Position != n+1 {
				o.fail("%s is at place %d", j.ID, j.Position)
			}
			n++
			if (j.Phase == PhaseParked) != (e.parked != nil) {
				o.fail("%s is %s, parked since %v", j.ID, j.Phase, e.parked)
			}
			if j.Why == "" {
				o.fail("%s waits without a reason", j.ID)
			}
			continue
		}
		live--
		steps := slices.Collect(maps.Keys(e.cut))
		for step := range e.holders {
			if step != "" {
				steps = append(steps, step)
			}
		}
		if !slices.Equal(slices.Sorted(slices.Values(j.Steps)), slices.Sorted(slices.Values(steps))) {
			o.fail("%s has the steps %q, expected %q", j.ID, j.Steps, steps)
		}
		want := PhaseGranted
		if e.closing {
			want = PhaseClosing
		} else if e.started != nil {
			want = PhaseRunning
		}
		holder := e.there()
		if j.Holder != holder || j.Peak != e.peak {
			o.fail("%s is held by %q with a peak of %+v; expected %q %+v", j.ID, j.Holder, j.Peak, holder, e.peak)
		}
		if j.Phase != want || j.Held != (len(e.holders) > 0) || j.Used != e.known || j.Why == "" {
			o.fail("%s is %s, held %v, uses %+v, why %q; expected %s %v %+v", j.ID, j.Phase, j.Held, j.Used, j.Why, want, len(e.holders) > 0, e.known)
		}
	}
	if n != len(queue) || live != 0 {
		o.fail("%d of %d tickets shown, %d seats missing", n, len(queue), live)
	}
	rooms := o.roomsNow()
	for _, m := range o.s.Machines() {
		if m.Open != o.open(m.Name) || m.Open != (m.Why == "") {
			o.fail("%s open: %v (%s), expected %v", m.Name, m.Open, m.Why, o.open(m.Name))
		}
		if h := o.hosts[m.Name]; m.Restarts != h.restarts || m.Paused != h.paused || m.PausedUntil != h.until {
			o.fail("%s has %d restarts, paused %v until %v; expected %d %v %v", m.Name, m.Restarts, m.Paused, m.PausedUntil, h.restarts, h.paused, h.until)
		}
		if _, read := rooms[m.Name]; !read {
			continue
		}
		free := rooms[m.Name]
		for _, e := range o.jobs {
			if e.seat() && inside(e.machine, m.Name) {
				h := e.hold()
				free.CPU, free.Mem = free.CPU-h.CPU, free.Mem-h.Mem
				if o.hosts[m.Name].cfg.CountCommit {
					free.Commit -= h.Mem
				}
			}
		}
		if m.Free != free {
			o.fail("%s has %+v free, expected %+v", m.Name, m.Free, free)
		}
	}
}
