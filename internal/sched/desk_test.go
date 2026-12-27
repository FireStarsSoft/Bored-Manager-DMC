package sched

import (
	"cmp"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// A desk plays the world around a State, one step at a time (a minute, or five seconds): machines with agents, commands that wait and work. It
// speaks to the State only through events. Checks are collected instead of failing at once, so that a
// failure shows everything that went wrong in the story.
type desk struct {
	cfg      Config
	s        *State
	unit     time.Duration
	t        int // steps since the start
	sites    map[string]*site
	tasks    map[string]*task
	seats    map[string]stamp // when and where a job got its seat
	ends     map[string]stamp
	checks   int
	fails    []string
	restarts int
}

type site struct {
	total, room Level // room: what outside load leaves for jobs
	boot        string
	away        bool // the agent sends nothing
	unread      bool // the agent cannot read this machine
	off         bool // the agent sees that it does not run
	fresh       bool // the next report is the first of a connection
	disk        int64
	temp        float64
}

type task struct {
	name, id, from string
	who            string // the command that waits, or does the work
	runs           bool
	waits          bool
	holders        map[string]bool
	use            Amount
	work           bool
}

type stamp struct {
	t      int
	runner string
	given  Amount
	cause  Cause
}

// epoch is step 0 of every story. Some look a week back.
const epoch = Point(1000 * time.Hour)

// th and gb turn threads and GiB into units. Tenths stay exact: ten tenths of a GiB are 4 bytes short of one.
func th(v float64) int64 { return int64(math.Round(v*10)) * (Thread / 10) }
func gb(v float64) int64 { return int64(math.Round(v*10)) * (GiB / 10) }

// box is a machine with a reserve of 2 threads and 2 GiB; free is what outside load leaves on it at the start.
func box(name string, size, free [2]float64) (MachineConfig, *site) {
	return MachineConfig{Name: name, Reserve: Level{CPU: th(2), Mem: gb(2)}}, &site{
		total: Level{CPU: th(size[0] + 2), Mem: gb(size[1] + 2)}, room: Level{CPU: th(free[0]), Mem: gb(free[1])}, boot: "boot-" + name}
}

type setup struct {
	cfg   Config
	sites map[string]*site
	unit  time.Duration // one step; 0: a minute
}

// real makes a set-up run with the usual limits, in steps of five seconds.
func (c setup) real() setup {
	c.cfg.Times, c.unit = DefaultTimes(), 5*time.Second
	return c
}

// minutes are the usual limits, made to fit a world that moves in steps of one minute.
func minutes() Times {
	t := DefaultTimes()
	t.Stale = 90 * time.Second
	t.LoadWindow = time.Nanosecond // only the newest reading: outside load changes at once
	t.EndReadings = 1
	return t
}

func one(cpu, mem float64) setup {
	m, s := box("m", [2]float64{cpu, mem}, [2]float64{cpu, mem})
	return setup{cfg: Config{Machines: []MachineConfig{m}, Runners: []RunnerConfig{linuxRunner("r-m", "m")}, Times: minutes()}, sites: map[string]*site{"m": s}}
}

func linuxRunner(name, machine string) RunnerConfig {
	return RunnerConfig{Name: name, Machine: machine, SSH: machine, Labels: []string{"linux", "x64", "docker", "kvm"}}
}

// nested is a Windows machine with a virtual machine inside. Sizes and free room are {threads, GiB, commit} and
// {threads, GiB}.
func nested(size, free [3]float64, inSize, inFree [2]float64) setup {
	in, inSite := box("win-1/wsl", inSize, inFree)
	in.Parent = "win-1"
	r := Level{CPU: th(2), Mem: gb(8), Commit: gb(8)}
	return setup{cfg: Config{
		Machines: []MachineConfig{{Name: "win-1", Reserve: r, CountCommit: true}, in},
		Runners: []RunnerConfig{
			{Name: "win", Machine: "win-1", Labels: []string{"windows", "x64"}},
			{Name: "wsl", Machine: "win-1/wsl", Labels: []string{"linux", "x64", "docker", "wsl"}}},
		Times: minutes(),
	}, sites: map[string]*site{
		"win-1": {total: Level{CPU: th(size[0]) + r.CPU, Mem: gb(size[1]) + r.Mem, Commit: gb(size[2]) + r.Commit},
			room: Level{CPU: th(free[0]), Mem: gb(free[1]), Commit: gb(free[2])}, boot: "boot-win-1"},
		"win-1/wsl": inSite}}
}

func flatNested(cpu, mem, commit, inCPU, inMem float64) setup {
	a, b := [3]float64{cpu, mem, commit}, [2]float64{inCPU, inMem}
	return nested(a, a, b, b)
}

// desktop is a Windows machine in use: 18 threads, 30 GiB and only 13.5 GiB of commit are free.
func desktop() setup {
	return nested([3]float64{22, 56, 64}, [3]float64{18, 30, 13.5}, [2]float64{22, 44}, [2]float64{22, 36})
}

// office is everything: a Linux machine first, then the desktop, then the small controller with an exclusive runner.
func office(allow ...string) setup {
	d := desktop()
	l, ls := box("linux-1", [2]float64{48, 32}, [2]float64{40, 20})
	c, cs := box("controller", [2]float64{4, 8}, [2]float64{3, 5.5})
	d.cfg.Machines = append([]MachineConfig{l}, append(d.cfg.Machines, c)...)
	d.cfg.Runners = append([]RunnerConfig{linuxRunner("linux", "linux-1")}, append(d.cfg.Runners,
		RunnerConfig{Name: "lab", Machine: "controller", SSH: "controller", Labels: []string{"linux", "x64", "docker", "lab"}, Exclusive: "lab", Allow: allow})...)
	d.sites["linux-1"], d.sites["controller"] = ls, cs
	return d
}

func newDesk(c setup) *desk {
	s, err := New(c.cfg)
	if err != nil {
		panic(err)
	}
	if c.unit == 0 {
		c.unit = time.Minute
	}
	d := &desk{cfg: c.cfg, s: s, unit: c.unit, t: -1 - int(c.cfg.Times.WarmAgent/c.unit), sites: c.sites, tasks: map[string]*task{}, seats: map[string]stamp{}, ends: map[string]stamp{}}
	d.at(0) // the agents connect and the machines open
	return d
}

func (d *desk) clock() Point { return epoch.Add(time.Duration(d.t) * d.unit) }

func (d *desk) apply(ev Event) Result {
	next, res := d.s.Apply(d.clock(), ev)
	d.s = next
	d.take(res)
	return res
}

// take notes the changes. A command that waited and got the seat starts its work at once.
func (d *desk) take(res Result) {
	var starts []*task
	for _, c := range res.Changes {
		k := d.byID(c.ID)
		if k == nil { // the ticket of a Submit that is being answered
			continue
		}
		had := k.holders[""]
		if d.note(k, c); k.holders[""] && !had {
			starts = append(starts, k)
		}
	}
	for _, k := range starts {
		d.apply(Hold{ID: k.id, Who: k.who, From: k.from})
	}
}

func (d *desk) note(k *task, c Change) {
	switch c.Phase {
	case PhaseGranted, PhaseRunning:
		if _, had := d.seats[k.name]; !had {
			j, _ := d.s.Job(c.ID)
			d.seats[k.name] = stamp{t: d.t, runner: j.Runner, given: j.Given}
			if k.waits && k.runs {
				k.holders[""] = true
			}
			k.waits = false
		}
	case PhaseEnded:
		d.ends[k.name] = stamp{t: d.t, cause: c.Cause}
		k.waits, k.holders = false, map[string]bool{}
	}
}

func (d *desk) byID(id string) *task {
	for _, k := range d.tasks {
		if k.id == id {
			return k
		}
	}
	return nil
}

// command names what holds the seat: a step is known by its own name.
func (k *task) command(step string) string {
	if step == "" {
		return k.who
	}
	return step
}

func (d *desk) sorted() []*task {
	var out []*task
	for _, k := range d.tasks {
		out = append(out, k)
	}
	slices.SortFunc(out, func(a, b *task) int { return strings.Compare(a.id, b.id) })
	return out
}

// report sends one round of readings of the tree below root.
func (d *desk) report(root string) Result {
	r := Report{Machine: root}
	for _, m := range d.cfg.Machines {
		if outermost(m.Name) != root {
			continue
		}
		s := d.sites[m.Name]
		if m.Name == root {
			r.NewConnection, s.fresh = s.fresh, false
		}
		if s.off {
			r.NotRunning = append(r.NotRunning, m.Name)
			continue
		}
		if s.unread {
			continue
		}
		used := s.total.minus(m.Reserve).minus(s.room)
		for _, k := range d.tasks {
			if j, ok := d.s.Job(k.id); ok && j.Machine != "" && j.Phase != PhaseEnded && strings.HasPrefix(j.Machine+"/", m.Name+"/") && !d.sites[j.Machine].unread {
				used.CPU, used.Mem = used.CPU+k.use.CPU, used.Mem+k.use.Mem
				if m.CountCommit {
					used.Commit += k.use.Mem
				}
			}
		}
		r.Readings = append(r.Readings, Reading{Machine: m.Name, Boot: s.boot, Total: s.total, Used: used, FreeDisk: s.disk, TempC: s.temp})
	}
	for _, k := range d.sorted() {
		if k.work || k.use != (Amount{}) {
			j := JobReading{ID: k.id, Use: k.use}
			if k.work {
				j.Work = []string{k.name}
			}
			r.Jobs = append(r.Jobs, j)
		}
	}
	return d.apply(r)
}

func outermost(m string) string { r, _, _ := strings.Cut(m, "/"); return r }

func (d *desk) roots() []string {
	var out []string
	for _, m := range d.cfg.Machines {
		if m.Parent == "" {
			out = append(out, m.Name)
		}
	}
	return out
}

// read lets every agent report once more in the same minute. An inner machine that is off is not read twice.
func (d *desk) read() {
	for _, r := range d.roots() {
		off := slices.ContainsFunc(d.cfg.Machines, func(m MachineConfig) bool { return outermost(m.Name) == r && d.sites[m.Name].off })
		if !d.sites[r].away && !off {
			d.report(r)
		}
	}
}

// at lets the time pass up to step t.
func (d *desk) at(t int) {
	if t < d.t {
		panic("time goes back")
	}
	for d.t < t {
		d.t++
		for _, k := range d.sorted() {
			if k.waits {
				d.apply(Wait{ID: k.id, Who: k.who, From: k.from, Runs: k.runs})
			}
			for _, h := range sortedKeys(k.holders) {
				d.apply(Hold{ID: k.id, Who: k.command(h), Step: h, From: k.from})
			}
		}
		for _, r := range d.roots() {
			if !d.sites[r].away {
				d.report(r)
			}
		}
		d.apply(Tick{})
	}
}

func sortedKeys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// ask holds what a request says besides its size.
type ask struct {
	important, cpuMax, memMax bool
	seatOnly                  bool // `dmc lease`: nobody holds the seat
	need                      []string
	runner, from, project     string
	key                       string
	most                      int     // the share of the caller
	use                       float64 // GiB in use from the start
	work                      bool    // visible work from the start
}

func (d *desk) submit(name string, cpu, mem float64, a ask) Submit {
	if a.from == "" {
		a.from = d.cfg.Machines[0].Name
		if d.sites["win-1"] != nil {
			a.from = "win-1"
		}
	}
	if a.project == "" {
		a.project = "p-" + strings.ToLower(name)
	}
	ev := Submit{Key: a.key, Who: name, From: a.from, Runs: !a.seatOnly, Project: a.project, Name: "test", Description: "a test", Important: a.important,
		CPU: th(cpu), Mem: gb(mem), CPUMax: a.cpuMax, MemMax: a.memMax, Runner: a.runner, Need: a.need, Most: a.most}
	if a.important {
		ev.Reason = "a test"
	}
	return ev
}

// sub sends a request. The answer to it is also given when it is refused.
func (d *desk) sub(name string, cpu, mem float64, a ask) Result {
	ev := d.submit(name, cpu, mem, a)
	next, res := d.s.Apply(d.clock(), ev)
	d.s = next
	if res.Code != CodeOK || res.Repeated {
		return res
	}
	d.tasks[name] = &task{name: name, who: name, id: res.Job.ID, from: ev.From, runs: ev.Runs, waits: true, holders: map[string]bool{}, use: Amount{Mem: gb(a.use)}, work: a.work}
	d.take(res)
	if a.work || a.use != 0 {
		d.read()
	}
	return res
}

// run places a job that must get its seat at once.
func (d *desk) run(name string, cpu, mem float64, a ask) {
	d.sub(name, cpu, mem, a)
	d.ok(d.has(name), "%s runs from the start (%s)", name, d.reason(name))
}

func (d *desk) ok(good bool, format string, a ...any) {
	d.checks++
	if !good {
		d.fails = append(d.fails, fmt.Sprintf("step %d: ", d.t)+fmt.Sprintf(format, a...))
	}
}

func (d *desk) job(name string) Job {
	if k := d.tasks[name]; k != nil {
		j, _ := d.s.Job(k.id)
		return j
	}
	return Job{}
}

func (d *desk) has(names ...string) bool {
	return !slices.ContainsFunc(names, func(n string) bool {
		p := d.job(n).Phase
		return p != PhaseGranted && p != PhaseRunning
	})
}

func (d *desk) waits(names ...string) {
	for _, n := range names {
		d.ok(d.job(n).Phase == PhaseQueued, "%s waits (it is %s)", n, d.job(n).Phase)
	}
}

func (d *desk) granted(name string, t int, runner string) {
	g, ok := d.seats[name]
	d.ok(ok && g.t == t && (runner == "" || runner == g.runner), "%s got its seat at %d %s (%v %+v; %s)", name, t, runner, ok, g, d.reason(name))
}

func (d *desk) ended(name string, cause Cause, t int) {
	e, ok := d.ends[name]
	d.ok(ok && e.t == t && e.cause == cause, "%s ended as %s at %d (%v %+v)", name, cause, t, ok, e)
}

func (d *desk) lives(names ...string) {
	for _, n := range names {
		_, gone := d.ends[n]
		d.ok(!gone, "%s has not ended (%+v)", n, d.ends[n])
	}
}

// reason is why a job waits, with the names of the test in place of the IDs.
func (d *desk) reason(name string) string { return d.named(d.job(name).Why) }

func (d *desk) named(s string) string {
	names := map[string]string{}
	for _, k := range d.tasks {
		names[k.id] = k.name
	}
	return anID.ReplaceAllStringFunc(s, func(id string) string { return cmp.Or(names[id], id) })
}

// anID finds IDs. They are replaced all at once, because the test may use the ID of one job as the name of another.
var anID = regexp.MustCompile("\\bj[0-9]+\\b")

func (d *desk) why(name, pattern string) {
	d.ok(regexp.MustCompile(pattern).MatchString(d.reason(name)), "the reason of %s matches %q: %q", name, pattern, d.reason(name))
}

func (d *desk) code(r Result, c Code, what string) {
	d.ok(r.Code == c && (c == CodeOK) == (r.Reason == ""), "%s answers %d (%d %q)", what, c, r.Code, r.Reason)
}

// done ends one command in the seat; finish ends the first command and the work.
func (d *desk) done(name, step string) Result {
	k := d.tasks[name]
	delete(k.holders, step)
	r := d.apply(Done{ID: k.id, Who: k.command(step), Step: step})
	d.read()
	return r
}

func (d *desk) finish(name string) {
	d.tasks[name].work, d.tasks[name].use = false, Amount{}
	d.done(name, "")
}

func (d *desk) hold(name, step string) Result {
	k := d.tasks[name]
	r := d.apply(Hold{ID: k.id, Who: k.command(step), Step: step, From: k.from})
	if r.Code == CodeOK {
		k.holders[step] = true
	}
	return r
}

// cut stops a command from sending anything. It counts as gone two minutes later, after 90 seconds of silence.
func (d *desk) cut(name, step string) { delete(d.tasks[name].holders, step) }

func (d *desk) release(name string) Result {
	r := d.apply(Release{ID: d.tasks[name].id})
	d.read()
	return r
}

func (d *desk) cancel(name string) Result { return d.apply(Cancel{ID: d.tasks[name].id}) }

func (d *desk) leave(name string) {
	d.tasks[name].waits = false
	d.apply(Leave{ID: d.tasks[name].id, Who: d.tasks[name].who})
}

func (d *desk) back(name string) Result {
	k := d.tasks[name]
	r := d.apply(Wait{ID: k.id, Who: k.who, From: k.from, Runs: k.runs})
	k.waits = r.Code == CodeOK && !d.has(name)
	return r
}

func (d *desk) work(name string, on bool) { d.tasks[name].work = on; d.read() }

func (d *desk) room(machine string, set func(*Level)) { set(&d.sites[machine].room); d.read() }

func (d *desk) pause(machine string, on bool) { d.apply(Pause{Machine: machine, Paused: on}) }

func (d *desk) agent(machine string, connected bool) {
	d.sites[machine].away, d.sites[machine].fresh = !connected, connected
	if connected {
		d.report(machine)
	}
}

// reboot gives a machine and everything inside it a new identity.
func (d *desk) reboot(machine string) {
	d.newBoot(machine)
	d.read()
}

func (d *desk) newBoot(machine string) {
	d.restarts++
	for n, s := range d.sites {
		if n == machine || strings.HasPrefix(n, machine+"/") {
			s.boot = fmt.Sprintf("boot-%s-%d", n, d.restarts)
		}
	}
}

// inner switches the machine inside win-1 off or on. One reading follows.
func (d *desk) inner(on bool) {
	d.sites["win-1/wsl"].off = !on
	if on {
		d.newBoot("win-1/wsl")
	}
	d.report("win-1")
}

// restart stores the State and loads it again. No command comes back by itself; tests connect them again.
func (d *desk) restart() {
	s, err := Restore(d.cfg, d.s.Snapshot())
	if err != nil {
		d.ok(false, "restore: %v", err)
		return
	}
	d.s = s
	for _, k := range d.tasks {
		k.waits, k.holders = false, map[string]bool{}
	}
	d.read()
}

// reconfigure changes the runners while everything goes on.
func (d *desk) reconfigure(change func(*Config)) Result {
	c := d.cfg
	c.Machines, c.Runners = slices.Clone(c.Machines), slices.Clone(c.Runners)
	change(&c)
	s, res, err := d.s.Reconfigure(d.clock(), c)
	if err != nil {
		d.ok(false, "reconfigure: %v", err)
		return res
	}
	d.cfg, d.s = c, s
	d.take(res)
	return res
}

func (d *desk) open(machine string) bool { return d.machine(machine).Open }

func (d *desk) machine(name string) Machine {
	for _, m := range d.s.Machines() {
		if m.Name == name {
			return m
		}
	}
	return Machine{}
}

func (d *desk) queue() string {
	var out []string
	for _, j := range d.s.Jobs() {
		if j.Phase == PhaseQueued || j.Phase == PhaseParked {
			out = append(out, d.byID(j.ID).name)
		}
	}
	return strings.Join(out, ",")
}

func (l Level) near(cpu, mem float64) bool { return l.CPU == th(cpu) && l.Mem == gb(mem) }

// sequence is one hand-built story.
type sequence struct {
	name string
	run  func() *desk
}

func seq(name string, c func() setup, f func(*desk)) sequence {
	return sequence{name, func() (d *desk) {
		d = &desk{}
		defer func() {
			if r := recover(); r != nil { // a wrong rule can leave the story without a job that it needs
				d.ok(false, "the story stops: %v", r)
			}
		}()
		d = newDesk(c())
		f(d)
		return d
	}}
}

func TestSequences(t *testing.T) {
	for _, s := range slices.Concat(sequences(), examples(), limitSequences(), caseSequences(), identitySequences(), restartSequences(), gapSequences(), shareSequences(), choiceSequences()) {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			d := s.run()
			for _, f := range d.fails {
				t.Error(f)
			}
			if d.checks == 0 {
				t.Error("nothing was checked")
			}
		})
	}
}
