package sched

import (
	"flag"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var doorCases = flag.Int("doors", 1000, "how many cases TestDoorAgainstEveryOrder builds; a tenth as many whole runs")

// need is a job on one or two nested machines, for the count by hand below.
type need struct {
	inner bool
	cpu   int64
	mem   int64
	long  bool // expected to stay
}

func needsFit(jobs []need, rooms map[string]Level, inner bool) bool {
	var out, in need
	for _, j := range jobs {
		out.cpu, out.mem = out.cpu+j.cpu, out.mem+j.mem
		if j.inner {
			in.cpu, in.mem = in.cpu+j.cpu, in.mem+j.mem
		}
	}
	if o, nested := rooms["win-1"]; nested {
		w := rooms["win-1/wsl"]
		return out.cpu <= o.CPU && out.mem <= min(o.Mem, o.Commit) && (!inner || in.cpu <= w.CPU && in.mem <= w.Mem)
	}
	return out.cpu <= rooms["m"].CPU && out.mem <= rooms["m"].Mem
}

// orders calls f with every order of the jobs, until it returns true.
func orders(jobs []need, done int, f func([]need) bool) bool {
	if done == len(jobs) {
		return f(jobs)
	}
	for i := done; i < len(jobs); i++ {
		jobs[done], jobs[i] = jobs[i], jobs[done]
		stop := orders(jobs, done+1, f)
		jobs[done], jobs[i] = jobs[i], jobs[done]
		if stop {
			return true
		}
	}
	return false
}

// endings is how many jobs must end, in this order, until p gets in beside those that never end.
func endings(order []need, p need, stay []need, rooms map[string]Level) int {
	for n := range len(order) + 1 {
		if needsFit(append(append(slices.Clone(order[n:]), stay...), p), rooms, p.inner) {
			return n
		}
	}
	return len(order) + 1
}

// delaysByOrder: is there an order of ending in which p must wait for more jobs when k is there?
func delaysByOrder(jobs []need, p, k need, rooms map[string]Level) bool {
	var may, stay []need
	for _, j := range jobs {
		if j.long {
			stay = append(stay, j)
		} else {
			may = append(may, j)
		}
	}
	return orders(may, 0, func(order []need) bool {
		return endings(order, p, append(slices.Clone(stay), k), rooms) > endings(order, p, stay, rooms)
	})
}

// delaysByPart is the same question for many jobs, where the orders are too many to go through: is there a part of them
// beside which p gets in without k, but not with k?
func delaysByPart(jobs []need, p, k need, rooms map[string]Level) bool {
	var may, there []need
	for _, j := range jobs {
		if j.long {
			there = append(there, j)
		} else {
			may = append(may, j)
		}
	}
	there = append(there, p)
	var try func(i int) bool
	try = func(i int) bool {
		if !needsFit(there, rooms, p.inner) { // nor with more of them
			return false
		}
		if i == len(may) {
			there = append(there, k)
			delays := !needsFit(there, rooms, p.inner)
			there = there[:len(there)-1]
			return delays
		}
		there = append(there, may[i])
		delays := try(i + 1)
		there = there[:len(there)-1]
		return delays || try(i+1)
	}
	return try(0)
}

type doorCount struct {
	sync.Mutex
	many, cases, decisions, delaying, behindLong, afterWait, most, runs, promises, tickets int
	bad                                                                                    []string
}

func (c *doorCount) fail(format string, a ...any) {
	c.Lock()
	defer c.Unlock()
	c.bad = append(c.bad, fmt.Sprintf(format, a...))
}

func smallPlace(between func(a, b int) int, r *rand.Rand, extra float64) setup {
	f := func(a, b int) float64 { return float64(between(a, b)) }
	if r.Intn(2) == 0 {
		cpu, mem := f(6, 16), f(6, 16)
		m, s := box("m", [2]float64{cpu + extra, mem + extra}, [2]float64{cpu, mem})
		return setup{cfg: Config{Machines: []MachineConfig{m}, Runners: []RunnerConfig{linuxRunner("wsl", "m")}, Times: minutes()}, sites: map[string]*site{"m": s}}
	}
	a, b := [3]float64{f(6, 16), f(8, 18), f(6, 16)}, [2]float64{f(6, 16), f(6, 18)}
	return nested([3]float64{a[0] + extra, a[1] + extra, a[2] + extra}, a, [2]float64{b[0] + extra, b[1] + extra}, b)
}

// aged moves the start of a job, or the arrival of a ticket, into the past.
func (d *desk) aged(name string, by time.Duration) {
	for _, l := range d.s.leases {
		if l.ID == d.tasks[name].id {
			l.Started = l.Started.Add(-by)
		}
	}
	for _, k := range d.s.tickets {
		if k.ID == d.tasks[name].id {
			k.Arrived = k.Arrived.Add(-by)
		}
	}
}

// doorCase puts jobs on a machine, one ticket behind them and then small requests, and compares every answer with the
// count over all orders. With dropped, the room was larger until some minutes ago.
func doorCase(seed int64, dropped bool, out *doorCount) {
	r := rand.New(rand.NewSource(seed))
	between := func(a, b int) int { return a + r.Intn(b-a+1) }
	c := smallPlace(between, r, 6)
	if seed%2 == 0 {
		c.cfg.Times = shorter(c.cfg.Times)
	}
	T := c.cfg.Times
	if in := c.sites["win-1/wsl"]; in != nil && r.Intn(6) == 0 { // outside load has overdrawn the inner machine
		in.room.Mem = -gb(float64(between(0, 4)))
	}
	rooms, best := map[string]Level{}, map[string]Level{}
	for n, s := range c.sites {
		rooms[n], best[n] = s.room, s.room
	}
	isNested := len(rooms) == 2
	d := newDesk(c)
	if dropped {
		for _, m := range d.cfg.Machines { // not the map: its order would change what a seed means
			n, s := m.Name, d.sites[m.Name]
			up := func(v *int64, unit int64) {
				if r.Intn(10) < 7 {
					*v += unit * int64(between(1, 6))
				}
			}
			up(&s.room.CPU, Thread)
			up(&s.room.Mem, gb(1))
			if isNested && n == "win-1" {
				up(&s.room.Commit, gb(1))
			}
			best[n] = s.room
		}
		d.at(1)
		for n, s := range d.sites {
			s.room = rooms[n]
		}
		d.at(2)
	}
	random := func(maxCPU, minMem, maxMem int) need {
		return need{inner: !isNested || r.Intn(2) == 0, cpu: th(float64(between(0, maxCPU)) + 0.1), mem: gb(float64(between(minMem, maxMem)))}
	}
	request := func(k need) ask {
		if k.inner {
			return ask{runner: "wsl"}
		}
		return ask{runner: "win"}
	}
	submit := func(name string, k need, a ask) Result {
		return d.sub(name, float64(k.cpu)/float64(Thread), float64(k.mem)/float64(GiB), a)
	}
	var jobs []need
	for i, want := 0, between(1, 5); i < 30 && len(jobs) < want; i++ {
		j := random(5, 1, 6)
		eff, a := j, request(j)
		if r.Intn(4) == 0 {
			a.use = float64(between(1, 7))
			eff.mem = max(eff.mem, gb(a.use))
		}
		if !needsFit(append(slices.Clone(jobs), eff), rooms, eff.inner) {
			continue
		}
		name := fmt.Sprintf("L%d", len(jobs))
		submit(name, j, a)
		if !d.has(name) {
			out.fail("seed %d: %s did not start on a free machine: %s", seed, name, d.reason(name))
			return
		}
		age := time.Duration(r.Int63n(int64(2 * T.LongRun)))
		d.aged(name, age)
		eff.long = age >= T.LongRun
		jobs = append(jobs, eff)
	}
	if dropped {
		d.at(d.t + between(5, 25))
	}
	var p need
	found := false
	for range 20 {
		if p = random(9, 2, 12); needsFit([]need{p}, rooms, p.inner) && !needsFit(append(slices.Clone(jobs), p), rooms, p.inner) {
			found = true
			break
		}
	}
	if !found {
		return
	}
	submit("p", p, request(p))
	if d.has("p") {
		out.fail("seed %d: p started without room", seed)
		return
	}
	waited := time.Duration(r.Int63n(int64(2 * T.LongWait)))
	d.aged("p", waited)
	patient := waited >= T.LongWait
	for i := range jobs { // minutes have passed since the ages were set
		for _, l := range d.s.leases {
			if l.ID == d.tasks[fmt.Sprintf("L%d", i)].id {
				jobs[i].long = !patient && d.clock().Sub(l.Started) >= T.LongRun
			}
		}
	}
	d.apply(Tick{})
	if d.has("p") {
		out.fail("seed %d: p started without room", seed)
		return
	}
	out.Lock()
	out.cases++
	out.Unlock()
	for i := 0; i < 8 && len(jobs) < 6; i++ {
		k := random(5, 1, 5)
		name, a := fmt.Sprintf("k%d", i), request(k)
		if r.Intn(10) < 3 {
			a.memMax, a.cpuMax = r.Intn(10) < 6, r.Intn(10) < 6
		}
		allowed := func(k need) (fits, delays bool) {
			return needsFit(append(slices.Clone(jobs), k), rooms, k.inner), delaysByOrder(jobs, p, k, rooms) || delaysByOrder(jobs, p, k, best)
		}
		fits, delays := allowed(k)
		submit(name, k, a)
		got := d.has(name)
		out.Lock()
		if fits {
			out.decisions++
			if delays {
				out.delaying++
			}
			if slices.ContainsFunc(jobs, func(j need) bool { return j.long }) {
				out.behindLong++
			}
			if patient {
				out.afterWait++
			}
		}
		out.Unlock()
		if got != (fits && !delays) {
			out.fail("seed %d dropped %v: %s %+v has a seat: %v, fits %v, delays p %+v: %v; jobs %+v, rooms %+v, best %+v; %s", seed, dropped, name, k, got, fits, p, delays, jobs, rooms, best, d.reason(name))
			return
		}
		if !got {
			d.cancel(name)
			continue
		}
		g := d.seats[name].given
		if a.memMax || a.cpuMax {
			out.Lock()
			out.most++
			out.Unlock()
			okay := func(cpu, mem int64) bool {
				f, bad := allowed(need{inner: k.inner, cpu: cpu, mem: mem})
				return f && !bad
			}
			if !okay(g.CPU, g.Mem) || !a.cpuMax && g.CPU != k.cpu || !a.memMax && g.Mem != k.mem {
				out.fail("seed %d dropped %v: %s got %+v for %+v, which is too much", seed, dropped, name, g, k)
				return
			}
			if a.memMax && okay(k.cpu, g.Mem+1) || a.cpuMax && okay(g.CPU+1, g.Mem) {
				out.fail("seed %d dropped %v: %s got %+v for %+v, and there was more", seed, dropped, name, g, k)
				return
			}
			k.cpu, k.mem = g.CPU, g.Mem
		}
		jobs = append(jobs, k)
	}
}

// manyCase is doorCase with 11 to 16 jobs of different sizes behind which a ticket waits, on one machine or two.
func manyCase(seed int64, out *doorCount) {
	r := rand.New(rand.NewSource(seed + 5e6))
	between := func(a, b int) int { return a + r.Intn(b-a+1) }
	size := func(few, many int) float64 { return float64(between(few, many)) / 10 }
	c := one(200, float64(between(20, 40)))
	names := []string{"r-m"}
	if r.Intn(2) == 0 {
		outer := float64(between(20, 40))
		c = flatNested(200, 80, outer, 200, float64(between(12, 40)))
		names = []string{"win", "wsl"}
	}
	d := newDesk(c)
	rooms := map[string]Level{}
	for n, s := range d.sites {
		rooms[n] = s.room
	}
	random := func(few, many int) (need, ask) {
		n := names[r.Intn(len(names))]
		return need{inner: n == "wsl", cpu: th(0.1), mem: gb(size(few, many))}, ask{runner: n}
	}
	submit := func(name string, k need, a ask) { d.sub(name, 0.1, float64(k.mem)/float64(GiB), a) }
	var jobs []need
	for i, want := 0, between(11, 16); i < 60 && len(jobs) < want; i++ {
		j, a := random(3, 40)
		if !needsFit(append(slices.Clone(jobs), j), rooms, j.inner) {
			continue
		}
		name := fmt.Sprintf("L%d", len(jobs))
		if submit(name, j, a); !d.has(name) {
			out.fail("many, seed %d: %s did not start on a free machine: %s", seed, name, d.reason(name))
			return
		}
		jobs = append(jobs, j)
	}
	p, a := random(60, 200)
	if len(jobs) < 11 || !needsFit([]need{p}, rooms, p.inner) || needsFit(append(slices.Clone(jobs), p), rooms, p.inner) {
		return
	}
	submit("p", p, a)
	for i := 0; i < 6 && len(jobs) <= 16; i++ {
		k, a := random(1, 30)
		name := fmt.Sprintf("k%d", i)
		submit(name, k, a)
		fits, delays := needsFit(append(slices.Clone(jobs), k), rooms, k.inner), delaysByPart(jobs, p, k, rooms)
		if got := d.has(name); got != (fits && !delays) {
			out.fail("many, seed %d: %s %+v has a seat: %v, fits %v, delays p %+v: %v; jobs %+v, rooms %+v; %s", seed, name, k, got, fits, p, delays, jobs, rooms, d.reason(name))
			return
		}
		if fits {
			out.Lock()
			out.many++
			out.Unlock()
		}
		if d.has(name) {
			jobs = append(jobs, k)
		} else {
			d.cancel(name)
		}
	}
}

type timed struct {
	name     string
	ev       Submit
	at, lots int // arrival and length in minutes
}

// play runs whole lives with fixed lengths and gives the minute in which each job got its seat.
func play(c setup, jobs []timed) map[string]int {
	c.cfg.Times.Stale, c.cfg.Times.HolderLost = 1e6*time.Hour, 1e6*time.Hour // nothing is lost, so only events matter
	d := newDesk(c)
	starts, ends := map[string]int{}, map[string]int{}
	look := func() {
		for n, g := range d.seats {
			if _, known := starts[n]; !known {
				starts[n] = g.t
				for _, j := range jobs {
					if j.name == n {
						ends[n] = g.t + j.lots
					}
				}
			}
		}
	}
	for next := 0; ; {
		t := -1
		for _, e := range ends {
			if t < 0 || e < t {
				t = e
			}
		}
		if next < len(jobs) && (t < 0 || jobs[next].at < t) {
			t = jobs[next].at
		}
		if t < 0 {
			return starts
		}
		d.t = max(d.t, t)
		for _, j := range jobs {
			if e, runs := ends[j.name]; runs && e <= t {
				delete(ends, j.name)
				d.finish(j.name)
				look()
			}
		}
		for ; next < len(jobs) && jobs[next].at <= t; next++ {
			ev := jobs[next].ev
			var res Result
			d.s, res = d.s.Apply(d.clock(), ev)
			d.tasks[jobs[next].name] = &task{name: jobs[next].name, who: "w", id: res.Job.ID, from: ev.From, runs: true, waits: true, holders: map[string]bool{}}
			d.take(res)
			look()
		}
	}
}

// promiseCase takes one job out of a whole run: no job that came before it may have started later because of it.
func promiseCase(seed int64, out *doorCount) {
	r := rand.New(rand.NewSource(seed + 7e6))
	between := func(a, b int) int { return a + r.Intn(b-a+1) }
	c := smallPlace(between, r, 0)
	var jobs []timed
	at := 0
	for i := range 9 {
		at += between(0, 6)
		runner := "wsl"
		if len(c.sites) == 2 && r.Intn(2) == 0 {
			runner = "win"
		}
		j := timed{name: fmt.Sprintf("j%d", i), at: at, lots: between(1, 40), ev: Submit{Who: "w", From: c.cfg.Machines[0].Name, Runs: true, Project: "demo", Name: "test", Description: "a test",
			CPU: th(float64(between(1, 6))), Mem: gb(float64(between(1, 12))), Runner: runner}}
		if _, r := newDesk(c).s.Apply(epoch, j.ev); r.Code == CodeOK {
			jobs = append(jobs, j)
		}
	}
	if len(jobs) < 4 {
		return
	}
	x := between(1, len(jobs)-1)
	with, without := play(c, jobs), play(c, slices.Delete(slices.Clone(jobs), x, x+1))
	out.Lock()
	out.runs++
	out.promises += x
	out.Unlock()
	for _, j := range jobs[:x] {
		if with[j.name] > without[j.name] {
			out.fail("seed %d: %s makes %s start at %d instead of %d", seed, jobs[x].name, j.name, with[j.name], without[j.name])
			return
		}
	}
}

// lifeCase: when every job ends, every ticket gets its seat.
func lifeCase(seed int64, out *doorCount) {
	r := rand.New(rand.NewSource(seed + 9e6))
	between := func(a, b int) int { return a + r.Intn(b-a+1) }
	f := func(a, b int) float64 { return float64(between(a, b)) }
	c := flatNested(f(8, 24), f(10, 36), f(8, 32), f(8, 24), f(10, 48))
	for _, n := range []string{"a", "b"} {
		if r.Intn(2) == 0 {
			m, s := box2(n, f(6, 40), f(6, 40))
			c.cfg.Machines, c.cfg.Runners, c.sites[n] = append(c.cfg.Machines, m), append(c.cfg.Runners, linuxRunner("r-"+n, n)), s
		}
	}
	var jobs []timed
	at := 0
	for i := range 26 {
		at += between(0, 5)
		j := timed{name: fmt.Sprintf("j%d", i), at: at, lots: between(1, 90), ev: Submit{Who: "w", From: "win-1", Runs: true, Project: fmt.Sprintf("p%d", i), Name: "test", Description: "a test",
			Important: r.Intn(4) == 0, Reason: "a test", CPU: th(f(1, 14)), Mem: gb(f(1, 26))}}
		if r.Intn(10) < 3 {
			j.ev.Need = []string{"windows"}
		}
		if _, r := newDesk(c).s.Apply(epoch, j.ev); r.Code == CodeOK {
			jobs = append(jobs, j)
		}
	}
	got := play(c, jobs)
	out.Lock()
	out.tickets += len(jobs)
	out.Unlock()
	if len(got) != len(jobs) {
		out.fail("seed %d: %d of %d tickets got a seat", seed, len(got), len(jobs))
	}
}

// guarded: a wrong rule can leave a case without a job that it needs.
func guarded(seed int64, out *doorCount, f func()) {
	defer func() {
		if r := recover(); r != nil {
			out.fail("seed %d: the case stops: %v", seed, r)
		}
	}()
	f()
}

func doors(first int64, count int) *doorCount {
	out := &doorCount{}
	var wg sync.WaitGroup
	for g := range int64(4) {
		wg.Go(func() {
			for seed := first + g; seed < first+int64(count); seed += 4 {
				guarded(seed, out, func() {
					doorCase(seed, false, out)
					doorCase(seed, true, out)
				})
				if (seed-first)/4%10 == 0 {
					guarded(seed, out, func() { manyCase(seed, out) })
					guarded(seed, out, func() { promiseCase(seed, out) })
					guarded(seed, out, func() { lifeCase(seed, out) })
				}
			}
		})
	}
	wg.Wait()
	slices.Sort(out.bad)
	return out
}

func TestDoorAgainstEveryOrder(t *testing.T) {
	c := doors(*firstSeed, *doorCases)
	if len(c.bad) > 0 {
		t.Errorf("%d wrong, the first:\n%s", len(c.bad), strings.Join(c.bad[:min(5, len(c.bad))], "\n"))
	}
	t.Logf("%d cases, %d decisions with room: %d would delay the head, %d beside a long job, %d after a long wait; %d took the most there is", c.cases, c.decisions, c.delaying, c.behindLong, c.afterWait, c.most)
	t.Logf("%d decisions with 11 to 16 jobs to look at", c.many)
	t.Logf("%d whole runs with %d promises kept, %d tickets that all got a seat", c.runs, c.promises, c.tickets)
	if *doorCases >= 1000 && (c.delaying == 0 || c.behindLong == 0 || c.afterWait == 0 || c.most == 0 || c.many == 0) {
		t.Error("a kind of case is missing")
	}
}
