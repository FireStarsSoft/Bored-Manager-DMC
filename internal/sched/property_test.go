package sched

import (
	"flag"
	"fmt"
	"math/rand"
	"slices"
	"sync"
	"testing"
	"time"
)

// The tests in this file do not know the rules. Each one states a property that must hold whatever the rules are: Truth
// compares the State with what physically runs, Names and Restart and Clock compare two situations that must come to the same.

var properties = flag.Int("props", 40, "how many seeds each property test runs (400 and more for a long run); the first one is -seed")

// everySeed runs a property on four goroutines. try returns what went wrong, or nothing.
func everySeed(t *testing.T, try func(seed int64) string) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	var bad []string
	for g := range int64(4) {
		wg.Go(func() {
			for seed := *firstSeed + g; seed < *firstSeed+int64(*properties); seed += 4 {
				why := func() (why string) {
					defer func() {
						if r := recover(); r != nil {
							why = fmt.Sprint("it stops: ", r)
						}
					}()
					return try(seed)
				}()
				if why != "" {
					mu.Lock()
					bad = append(bad, fmt.Sprintf("seed %d: %s", seed, why))
					mu.Unlock()
				}
			}
		})
	}
	wg.Wait()
	slices.Sort(bad)
	for _, b := range bad[:min(3, len(bad))] {
		t.Error(b)
	}
	t.Logf("%d of %d seeds fail", len(bad), *properties)
}

// labour is one job as it really is, apart from what the State believes.
type labour struct {
	id, who, at string // at: the machine it got; empty: none yet
	need        Amount
	runs        bool // physically
	held        bool // its command gives signs
	got         int  // the round in which it got its seat
}

// reality is what physically happens on a Windows machine with a virtual machine inside, and on a Linux machine. One round
// is five seconds.
type reality struct {
	cfg    Config
	s      *State
	stored []byte // what a restart goes on from: the State of the last Save
	now    Point
	round  int
	r      *rand.Rand
	jobs   []*labour
	total  map[string]Level
	top    map[string]Level // outside load at its highest
	dip    map[string]int64 // how much less memory it takes every other time
	half   int              // rounds until it goes up or down
	boot   map[string]string
	says   map[string]string // the identity that the agent gives
	unread int               // the virtual machine cannot be read before this round
	away   map[string]bool   // agents that send nothing
}

func newReality(seed int64) *reality {
	small := Level{CPU: 2 * Thread, Mem: 2 * GiB}
	w := &reality{now: epoch, r: rand.New(rand.NewSource(seed)), total: map[string]Level{}, top: map[string]Level{}, dip: map[string]int64{},
		boot: map[string]string{}, says: map[string]string{}, away: map[string]bool{},
		cfg: Config{Times: DefaultTimes(), Machines: []MachineConfig{
			{Name: "win", Reserve: Level{CPU: 2 * Thread, Mem: 2 * GiB, Commit: 2 * GiB}, CountCommit: true},
			{Name: "win/wsl", Parent: "win", Reserve: small},
			{Name: "lin", Reserve: small}},
			Runners: []RunnerConfig{
				{Name: "w", Machine: "win", Labels: []string{"windows"}, SSH: "win"},
				{Name: "l", Machine: "win/wsl", Labels: []string{"linux", "wsl"}, SSH: "win"},
				{Name: "t", Machine: "lin", Labels: []string{"linux", "kvm"}, SSH: "lin"}}}}
	w.half = 1 + w.r.Intn(6)
	for _, m := range w.cfg.Machines {
		w.total[m.Name] = Level{CPU: 26 * Thread, Mem: 34 * GiB}
		w.top[m.Name] = Level{CPU: int64(w.r.Intn(6)) * Thread, Mem: int64(w.r.Intn(8)) * GiB}
		w.boot[m.Name], w.says[m.Name] = "boot-"+m.Name, "boot-"+m.Name
	}
	size, top := w.total["win"], w.top["win"]
	if w.r.Intn(2) == 0 { // so much that the virtual machine is full first; its load is larger too, so that its swings matter
		size.CPU, size.Mem = size.CPU+30*Thread, size.Mem+50*GiB
		w.top["win/wsl"] = Level{CPU: w.top["win/wsl"].CPU, Mem: int64(8+w.r.Intn(9)) * GiB}
	}
	size.Commit, top.Commit = size.Mem-4*GiB, top.Mem
	w.total["win"], w.top["win"] = size, top
	w.s, _ = New(w.cfg)
	w.stored = w.s.Snapshot()
	return w
}

// swings lets the outside memory of every machine go up and down. The threads stay, because only their mean counts. Each low is
// shorter than Times.WarmAgent: a longer one after a gap is believed, as doc.go says.
func (w *reality) swings() {
	for _, m := range []string{"win", "win/wsl", "lin"} {
		if w.r.Intn(4) > 0 && w.top[m].Mem > 0 {
			w.dip[m] = w.top[m].Mem - w.r.Int63n(w.top[m].Mem+1)/2
		}
	}
}

// used is what runs on a machine, with the outside load at its highest or as it is now.
func (w *reality) used(m string, highest bool) Level {
	l := w.top[m]
	if !highest && w.round/w.half%2 == 0 {
		l.Mem, l.Commit = l.Mem-w.dip[m], l.Commit-w.dip[m]
	}
	for _, j := range w.jobs {
		if j.runs && (j.at == m || m == "win" && j.at == "win/wsl") {
			l.CPU, l.Mem, l.Commit = l.CPU+j.need.CPU, l.Mem+j.need.Mem, l.Commit+j.need.Mem
		}
	}
	if m != "win" {
		l.Commit = 0
	}
	return l
}

// over names a machine that has less left than its reserve, even if only when the outside load is at its highest.
func (w *reality) over() string {
	for m, t := range w.total {
		if u := w.used(m, true); u.CPU > t.CPU-2*Thread || u.Mem > t.Mem-2*GiB || m == "win" && u.Commit > t.Commit-2*GiB {
			return fmt.Sprintf("%s is given away twice: %+v of %+v really in use", m, u, t)
		}
	}
	return ""
}

func (w *reality) take(s *State, r Result) Result {
	w.s = s
	if r.Save {
		w.stored = s.Snapshot()
	}
	for _, c := range r.Changes {
		if c.Phase != PhaseGranted && c.Phase != PhaseRunning {
			continue
		}
		for _, j := range w.jobs {
			if (j.id == c.ID || j.id == "" && r.Job.ID == c.ID) && j.at == "" { // its command starts the work at once
				x, _ := s.Job(c.ID)
				j.at, j.runs, j.held, j.got = x.Machine, true, true, w.round
			}
		}
	}
	return r
}

func (w *reality) send(ev Event) Result {
	s, r := w.s.Apply(w.now, ev)
	return w.take(s, r)
}

// step lets five seconds pass: every agent reports and every command gives a sign.
func (w *reality) step() {
	w.now = w.now.Add(5 * time.Second)
	w.round++
	for _, root := range []string{"win", "lin"} {
		if w.away[root] {
			continue
		}
		r := Report{Machine: root}
		for _, m := range []string{"win", "win/wsl", "lin"} {
			if outermost(m) != root || m == "win/wsl" && w.round < w.unread {
				continue
			}
			r.Readings = append(r.Readings, Reading{Machine: m, Boot: w.says[m], Total: w.total[m], Used: w.used(m, false)})
			for _, j := range w.jobs {
				if j.at == m && j.runs {
					r.Jobs = append(r.Jobs, JobReading{ID: j.id, Use: j.need, Work: []string{"c"}})
				}
			}
		}
		w.send(r)
	}
	for _, j := range w.jobs {
		if j.at == "" {
			w.send(Wait{ID: j.id, Who: j.who, From: "win", Runs: true})
		} else if j.runs && j.held {
			w.send(Hold{ID: j.id, Who: j.who, From: "win"})
		}
	}
}

func (w *reality) steps(n int) {
	for range n {
		w.step()
	}
}

func (w *reality) ask() {
	n := len(w.jobs)
	if n >= 40 {
		return
	}
	j := &labour{who: fmt.Sprint("c", n), need: Amount{CPU: int64(1+w.r.Intn(pick(w.r, []int{3, 16}))) * Thread, Mem: int64(1+w.r.Intn(16)) * GiB}}
	w.jobs = append(w.jobs, j)
	r := w.send(Submit{Who: j.who, From: "win", Runs: true, Project: "p", Name: "x", Description: "a test", CPU: j.need.CPU, Mem: j.need.Mem, Need: pick(w.r, [][]string{{"windows"}, {"wsl"}, {"kvm"}})})
	if j.id = r.Job.ID; j.id == "" { // too large
		w.jobs = w.jobs[:n]
	}
}

// again starts the caller again from what it has stored.
func (w *reality) again() {
	s, err := Restore(w.cfg, w.stored)
	if err != nil {
		panic(err)
	}
	w.s, w.now = s, s.Now()
}

// other gives the caller a configuration in which another machine lies in the Windows machine, or none.
func (w *reality) other() {
	c := w.cfg
	if c.Machines = slices.Clone(c.Machines); len(c.Machines) == 3 {
		c.Machines = append(c.Machines, MachineConfig{Name: "win/other", Parent: "win"})
	} else {
		c.Machines = c.Machines[:3]
	}
	if s, r, err := w.s.Reconfigure(w.now, c); err == nil {
		w.cfg = c
		w.take(s, r)
	}
}

// TestTruth: whatever people and agents do, no place is given away twice. Jobs come and end, a person drops seats whose work
// goes on, the virtual machine cannot be read for seconds or for many minutes while its agent goes on, an agent is away or gives
// another identity although nothing has restarted, the caller starts again, and the outside load of every machine goes up and down.
func TestTruth(t *testing.T) {
	everySeed(t, func(seed int64) string {
		w, last := newReality(seed), "the start"
		if seed%4 > 0 {
			w.swings()
		}
		w.steps(24)
		for range 300 {
			var j *labour
			if len(w.jobs) > 0 {
				j = pick(w.r, w.jobs)
			}
			switch k := w.r.Intn(64); {
			case k < 8:
				w.ask()
			case k < 11 && j != nil && j.runs: // an ordinary end, or that of work which has no seat any more
				j.runs, last = false, "an end"
				w.send(Done{ID: j.id, Who: j.who})
			case k >= 11 && k < 13 && j != nil && j.runs && j.held:
				j.held, last = false, "a drop"
				w.send(Drop{ID: j.id})
			case k >= 13 && k < 16 && w.round >= w.unread: // for some seconds, some minutes, or longer than the load is remembered
				w.unread, last = w.round+pick(w.r, []int{1 + w.r.Intn(6), 7 + w.r.Intn(54), 61 + w.r.Intn(60), 61 + w.r.Intn(12)}), "a virtual machine that is not read for a while"
			case k == 16:
				w.again()
				last = "a restart"
			case k == 17:
				w.other()
				last = "another configuration"
			case k == 18:
				root := pick(w.r, []string{"win", "lin"})
				w.away[root], last = !w.away[root], "an agent that comes or goes"
			case k > 19 && k < 23 && (w.away["win"] || w.away["lin"]):
				w.away, last = map[string]bool{}, "all agents are there"
			case k == 19:
				w.says["lin"], last = fmt.Sprint("boot-", w.round), "another identity"
			}
			w.step()
			if why := w.over(); why != "" {
				return fmt.Sprintf("after %s: %s", last, why)
			}
		}
		return ""
	})
}

// TestNames: agents speak under wrong names for a while, or say nothing, and the caller starts again meanwhile. When all names
// are right and no machine restarts, every machine whose agent speaks is open within seven minutes, and no seat that was given
// since then is lost. An agent may stay silent for good, and its last word may have been a wrong name.
func TestNames(t *testing.T) {
	names := []string{"win", "win/wsl", "lin"}
	everySeed(t, func(seed int64) string {
		w := newReality(seed)
		w.steps(w.r.Intn(3))
		for range 6 {
			for _, m := range names {
				if w.says[m] = w.boot[m]; w.r.Intn(2) == 0 {
					w.says[m] = w.boot[pick(w.r, names)]
				}
			}
			root := pick(w.r, []string{"win", "lin"})
			w.away[root] = w.r.Intn(3) == 0
			if w.r.Intn(2) == 0 {
				w.again()
			}
			w.ask()
			w.steps(w.r.Intn(80))
		}
		for _, m := range names {
			w.says[m] = w.boot[m]
		}
		if w.away["win"] && w.away["lin"] {
			w.away["win"] = false
		}
		w.step()
		right := w.round
		w.steps(12 * 7)
		for _, m := range w.s.Machines() {
			if !m.Open && !w.away[outermost(m.Name)] {
				return fmt.Sprintf("7 minutes after all names are right %s is closed: %s", m.Name, m.Why)
			}
		}
		for _, j := range w.jobs {
			if x, _ := w.s.Job(j.id); x.Cause == CauseLost && j.got > right {
				return fmt.Sprintf("%s got its seat after all names were right and is lost", j.id)
			}
		}
		return ""
	})
}

// TestRestart: the same commands go to a State and to the one that a restart would have made of it. The restored one never
// allows what the other one refuses. The opposite is right: a command that was silent before counts as there for a little
// longer.
func TestRestart(t *testing.T) {
	everySeed(t, func(seed int64) string {
		w := newReality(seed)
		w.steps(24)
		for range 5 {
			w.ask()
		}
		command := func(j *labour) Event {
			who, step := pick(w.r, []string{j.who, j.who, "x", "y"}), pick(w.r, []string{"", "", "s1", "s2"})
			switch w.r.Intn(7) {
			case 0:
				return Done{ID: j.id, Who: who, Step: step}
			case 1:
				return Release{ID: j.id}
			case 2:
				return Wait{ID: j.id, Who: who, From: "win", Runs: true}
			}
			return Hold{ID: j.id, Who: who, Step: step, From: "win"}
		}
		for range 20 {
			w.step()
			w.send(command(pick(w.r, w.jobs)))
		}
		a, now := w.s, w.now
		w.again()
		b, after := w.s, w.now
		for range 12 {
			now, after = now.Add(5*time.Second), after.Add(5*time.Second)
			j := pick(w.r, w.jobs)
			if x, _ := a.Job(j.id); x.Machine == "" {
				continue // a ticket: whether it gets its seat depends on the machines
			}
			ev := command(j)
			var one, two Result
			a, one = a.Apply(now, ev)
			b, two = b.Apply(after, ev)
			if one.Code == CodeOK && two.Code != CodeOK {
				return "" // from here on they are not the same
			}
			if one.Code != two.Code {
				return fmt.Sprintf("%T%+v answers %d %q, after a restart %d %q", ev, ev, one.Code, one.Reason, two.Code, two.Reason)
			}
		}
		return ""
	})
}

// TestClock: the same story by a clock that is right and by one that people and programs set forward and back, with restarts
// of the caller. Every decision is the same.
func TestClock(t *testing.T) {
	play := func(seed int64, jumps bool) (out []string) {
		r := rand.New(rand.NewSource(seed))
		c := one(24, 32).real()
		s, err := New(c.cfg)
		if err != nil {
			panic(err)
		}
		stored, real, wrong, n := s.Snapshot(), time.Now(), time.Duration(0), 0
		wall := func() time.Time { return stepped(real, wrong) }
		clock := StartClock(s.Now(), wall())
		do := func(ev Event) {
			var res Result
			if s, res = s.Apply(clock.At(wall()), ev); res.Save {
				stored = s.Snapshot()
			}
			out = append(out, fmt.Sprintf("%T %d %d %v", ev, res.Code, res.Job.Position, res.Changes))
		}
		for range 360 {
			real = real.Add(time.Duration(1+r.Intn(3)) * 30 * time.Second)
			do(Report{Machine: "m", Readings: []Reading{{Machine: "m", Boot: "b", Total: c.sites["m"].total}}})
			for _, j := range s.Jobs() {
				switch j.Phase {
				case PhaseQueued, PhaseParked:
					do(Wait{ID: j.ID, Who: "c", From: "m", Runs: true})
				case PhaseGranted, PhaseRunning:
					do(Hold{ID: j.ID, Who: "c", From: "m"})
				}
			}
			switch k := r.Intn(120); {
			case k < 5:
				n++
				do(Submit{Who: "c", From: "m", Runs: true, Project: fmt.Sprint("p", n), Name: "x", Description: "a test", CPU: Thread, Mem: int64(1+r.Intn(30)) * GiB, Important: r.Intn(3) == 0, Reason: "r"})
			case k < 6:
				if js := s.Jobs(); len(js) > 0 {
					do(Done{ID: js[0].ID, Who: "c"})
				}
			case k < 8:
				if d := time.Duration(r.Intn(20)-10) * time.Hour; jumps {
					wrong += d
				}
			case k < 9:
				if s, err = Restore(c.cfg, stored); err != nil {
					panic(err)
				}
				clock = StartClock(s.Now(), wall())
			}
		}
		return out
	}
	everySeed(t, func(seed int64) string {
		right, wrong := play(seed, false), play(seed, true)
		for i := range min(len(right), len(wrong)) {
			if right[i] != wrong[i] {
				return fmt.Sprintf("event %d: %q with a clock that is right, %q with one that jumps", i, right[i], wrong[i])
			}
		}
		if len(right) != len(wrong) {
			return fmt.Sprintf("%d events with a clock that is right, %d with one that jumps", len(right), len(wrong))
		}
		return ""
	})
}
