package sched

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// tree is one outermost machine with everything inside, as pools, while the queue is being looked at.
type tree struct {
	pools []pool
	room  load // now
	best  load // the largest of the last half hour
	size  load // without any load
	taken load // by all seats
	doors map[string][]*slack
}

func (s *State) tree(root int) *tree {
	t := &tree{doors: map[string][]*slack{}}
	for _, m := range s.lay.machines[root].tree {
		now, best, size := s.machines[m].Room, s.bestRoom(m), s.size(m)
		t.pools = append(t.pools, pool{m, "threads"}, pool{m, "memory"})
		t.room = append(t.room, now.CPU, now.Mem)
		t.best = append(t.best, best.CPU, best.Mem)
		t.size = append(t.size, size.CPU, size.Mem)
		if s.lay.machines[m].CountCommit {
			t.pools = append(t.pools, pool{m, "commit"})
			t.room, t.best, t.size = append(t.room, now.Commit), append(t.best, best.Commit), append(t.size, size.Commit)
		}
	}
	t.taken = make(load, len(t.pools))
	for _, l := range s.leases {
		if s.lay.machines[l.at].root == root {
			t.taken = t.taken.plus(s.spread(t.pools, l.at, s.hold(l)))
		}
	}
	return t
}

// spread writes an amount on a machine as a load on the pools of its tree.
func (s *State) spread(pools []pool, m int, a Amount) load {
	out := make(load, len(pools))
	for i, on := range s.marks(pools, m) {
		if on && pools[i].kind == "threads" {
			out[i] = a.CPU
		} else if on {
			out[i] = a.Mem
		}
	}
	return out
}

// marks tells which pools lie on the path of a machine.
func (s *State) marks(pools []pool, m int) []bool {
	out := make([]bool, len(pools))
	for i, p := range pools {
		out[i] = s.lay.under(m, p.machine)
	}
	return out
}

// admit goes through the queue once, from the front, and gives a seat to every ticket that may have one.
func (t *turn) admit() {
	trees := map[int]*tree{}
	treeOf := func(root int) *tree {
		if trees[root] == nil {
			trees[root] = t.tree(root)
		}
		return trees[root]
	}
	for _, k := range t.tickets {
		k.options = t.options(&k.request)
	}
	for _, k := range slices.Clone(t.tickets) {
		if k.Parked || len(k.waiters) == 0 {
			k.why = "no command waits for it"
			continue
		}
		var best *offer
		var fit, whys []string
		tie := ""
		for _, name := range t.goneRunners(k) {
			whys = append(whys, name+": "+goneBlock().Why)
		}
		for _, may := range k.options {
			r, name := may.runner, may.runner.Name
			if may.miss != nil {
				if slices.Contains(k.Runners, name) { // it could take the ticket once, and the reason must say why not now
					whys = append(whys, name+": "+may.miss.Why)
				}
				continue
			}
			o, blocks := t.offer(k, r, treeOf(t.lay.machines[r.machine].root))
			if blocks != nil {
				whys = append(whys, name+": "+sentence(blocks))
				continue
			}
			fit = append(fit, name)
			better := 1
			if best != nil {
				better = o.compare(best, k)
			}
			if better > 0 {
				best, tie = o, ""
			} else if better == 0 && tie == "" {
				tie = name
			}
		}
		if best == nil {
			if k.why = strings.Join(whys, "; "); k.why == "" {
				k.why = "no runner is left that could take it"
			}
			continue
		}
		t.grant(k, best, chosen(fit, best.runner.Name, tie, k.CPUMax || k.MemMax))
		clear(trees) // the seat takes room, and the ticket is no longer ahead of others on any machine
	}
}

// chosen says why this runner was taken of those that fit. most: the job takes all it can get.
func chosen(fit []string, name, tie string, most bool) string {
	n := len(fit)
	if n == 1 {
		return name + " fits"
	}
	how := "keeps the largest share free"
	switch {
	case tie != "" && most:
		how = "gives as much as " + tie + " and comes first"
	case tie != "":
		how = "keeps as much free as " + tie + " and comes first"
	case most:
		how = "gives the most"
	case n == 2:
		how = "keeps the larger share free"
	}
	return fmt.Sprintf("%s and %s fit; %s %s", strings.Join(fit[:n-1], ", "), fit[n-1], name, how)
}

// offer is a seat that a ticket could have.
type offer struct {
	runner *runner
	a      Amount
	share  float64 // the smallest part of any resource that stays free
}

// compare tells whether this offer is better (above zero) than another one for the ticket. A job that takes all it can get
// leaves no share to compare, so there the amounts count, memory first.
func (o *offer) compare(other *offer, k *ticket) int {
	if k.CPUMax || k.MemMax {
		return cmp.Or(cmp.Compare(o.a.Mem, other.a.Mem), cmp.Compare(o.a.CPU, other.a.CPU))
	}
	return cmp.Compare(o.share, other.share)
}

// offer looks at one runner for one ticket. It returns the seat, or what is in the way.
func (s *State) offer(k *ticket, r *runner, t *tree) (*offer, []Block) {
	if closed := s.shut(r.machine); closed != nil {
		return nil, []Block{*closed}
	}
	marked, least := s.marks(t.pools, r.machine), s.spread(t.pools, r.machine, k.Asked)
	if blocks := s.full(t, least, marked); blocks != nil {
		return nil, blocks
	}
	most := make(load, len(t.pools)) // what this ticket may take from each pool
	for i := range most {
		most[i] = t.room[i] - t.taken[i]
	}
	for _, p := range s.tickets {
		if p == k {
			break
		}
		at := s.runnerIn(p, r.machine)
		if p.Parked || at < 0 || s.doorless(at) {
			continue
		}
		slacks, known := t.doors[p.ID]
		if !known {
			var tooMany bool
			if slacks, tooMany = s.slacks(p, at, t); tooMany {
				return nil, []Block{{Kind: BlockCrowd, Machine: r.Machine, Job: p.ID,
					Why: fmt.Sprintf("it may delay %s: more than %d jobs and tickets to look at", p.ID, maxOthers)}}
			}
			t.doors[p.ID] = slacks
		}
		for _, d := range slacks {
			for i := range least {
				if least[i] > d.most[i] {
					return nil, []Block{{Kind: BlockDelays, Machine: s.lay.machines[t.pools[i].machine].Name, Job: p.ID, Left: d.left[i],
						Why: fmt.Sprintf("it would delay %s: with %s left%s, %s fits%s, but not together with this job", p.ID, only(d.left[i]), d.beside, p.ID, d.when)}}
				}
				most[i] = min(most[i], d.most[i])
			}
		}
	}
	a := k.Asked
	if k.CPUMax {
		a.CPU = smallest(t.pools, most, marked, true)
	}
	if k.MemMax {
		a.Mem = smallest(t.pools, most, marked, false)
	}
	o := &offer{runner: r, a: a, share: 1}
	for i, v := range s.spread(t.pools, r.machine, a) {
		if marked[i] {
			o.share = min(o.share, float64(t.room[i]-t.taken[i]-v)/float64(t.size[i]))
		}
	}
	return o, nil
}

func only(ids []string) string {
	if len(ids) == 0 {
		return "nothing"
	}
	return "only " + listed(ids)
}

func listed(ids []string) string {
	if n := len(ids); n > 1 {
		return strings.Join(ids[:n-1], ", ") + " and " + ids[n-1]
	}
	return ids[0]
}

func smallest(pools []pool, most load, marked []bool, threads bool) int64 {
	v := int64(-1)
	for i := range pools {
		if marked[i] && (pools[i].kind == "threads") == threads && (v < 0 || most[i] < v) {
			v = most[i]
		}
	}
	return v
}

// full says where there is no place for a load, or nothing.
func (s *State) full(t *tree, a load, marked []bool) (where []Block) {
	alone := !a.within(t.room, marked)
	for i, p := range t.pools {
		free := t.room[i] - t.taken[i]
		if !marked[i] || a[i] <= free || alone && a[i] <= t.room[i] {
			continue
		}
		write := gib
		if p.kind == "threads" {
			write = threads
		}
		b := Block{Kind: BlockFull, Machine: s.lay.machines[p.machine].Name, Resource: p.kind, Need: a[i], Free: free}
		if alone {
			b.Kind, b.Free = BlockOutside, t.room[i]
			b.Why = fmt.Sprintf("%s %s: outside load leaves %s, %s needed", b.Machine, p.kind, write(t.room[i]), write(a[i]))
		} else {
			b.Why = fmt.Sprintf("%s %s: %s free, %s needed", b.Machine, p.kind, write(free), write(a[i]))
		}
		where = append(where, b)
	}
	return where
}

// runnerIn returns the machine of the runner that a ticket could get in the tree of m, or -1.
func (s *State) runnerIn(k *ticket, m int) int {
	for _, o := range k.options {
		if o.miss == nil && s.lay.machines[o.runner.machine].root == s.lay.machines[m].root {
			return o.runner.machine
		}
	}
	return -1
}

// slacks works out the door of a ticket on a machine: once for the room of now and once for the largest of the last half
// hour, because outside load comes and goes.
func (s *State) slacks(p *ticket, at int, t *tree) (out []*slack, tooMany bool) {
	var others []other
	var long []string // the jobs that are expected to stay
	stay := make(load, len(t.pools))
	patient := s.past(p.Arrived, s.lay.times.LongWait)
	for _, l := range s.leases {
		if s.lay.machines[l.at].root != s.lay.machines[at].root {
			continue
		}
		if a := s.spread(t.pools, l.at, s.hold(l)); s.longRun(l) && !patient {
			stay, long = stay.plus(a), append(long, l.ID)
		} else {
			others = append(others, other{l.ID, a})
		}
	}
	for _, q := range s.tickets {
		if q == p {
			break
		}
		if m := s.runnerIn(q, at); m >= 0 && !q.Parked && !s.doorless(m) {
			others = append(others, other{q.ID, s.spread(t.pools, m, q.Asked)})
		}
	}
	marked, need := s.marks(t.pools, at), s.spread(t.pools, at, p.Asked)
	beside := ""
	if len(long) > 0 {
		beside = " beside the long-running " + listed(long)
	}
	for i, room := range []load{t.room, t.best} {
		if len(others) > maxOthers {
			if need.plus(stay).within(room, marked) {
				return nil, true
			}
			continue
		}
		d := door(need, stay, room, marked, others)
		if d == nil {
			continue
		}
		if d.beside = beside; i > 0 {
			d.when = fmt.Sprintf(" in the largest room of the last %.0f minutes", s.lay.times.DoorWindow.Minutes())
		}
		out = append(out, d)
	}
	return out, false
}

// longRun: the job has run for so long that nobody waits for its end.
func (s *State) longRun(l *lease) bool {
	return !l.Started.IsZero() && s.past(l.Started, s.lay.times.LongRun)
}

// grant turns a ticket into a seat. The command that came to do the work holds it from its last sign on, although it does
// not know it yet; the job runs from its first Hold.
func (t *turn) grant(k *ticket, o *offer, why string) {
	t.tickets = slices.DeleteFunc(t.tickets, func(q *ticket) bool { return q == k })
	l := &lease{request: k.request, Runner: o.runner.Name, Machine: o.runner.Machine, Given: o.a, Why: why, Granted: t.now, Replaced: k.Replaced, at: o.runner.machine}
	if i := slices.IndexFunc(k.waiters, func(w waiter) bool { return w.runs }); i >= 0 {
		l.Holder, l.First = k.waiters[i].who, k.waiters[i].sign
	}
	t.leases = append(t.leases, l)
	t.changed(l.ID, PhaseGranted, "")
}
