package sched

import (
	"slices"
	"strings"
)

// BlockKind is the kind of a [Block].
type BlockKind string

// The kinds.
const (
	// Why a machine is closed, in the order in which they are looked at.
	BlockDuplicate BlockKind = "duplicate" // two machines report one identity
	BlockOff       BlockKind = "off"       // an inner machine does not run
	BlockTrouble   BlockKind = "trouble"   // the agent or the caller has a reason: see Why
	BlockSilent    BlockKind = "silent"    // no fresh reading
	BlockUntested  BlockKind = "untested"  // see MachineConfig.Untested
	BlockPaused    BlockKind = "paused"
	BlockResting   BlockKind = "resting" // after a restart, a gap in the readings or a drop
	BlockDisk      BlockKind = "disk"
	BlockNoTemp    BlockKind = "no-temperature"
	BlockHot       BlockKind = "hot"

	// Why a ticket does not get a seat on an open machine.
	BlockFull    BlockKind = "full"    // the jobs there leave too little
	BlockOutside BlockKind = "outside" // even without any job there is too little
	BlockDelays  BlockKind = "delays"  // it fits, but Job would then wait longer
	BlockCrowd   BlockKind = "crowd"   // too many jobs to see whether Job would wait longer

	// Why a runner can never take it, as things are.
	BlockLabel     BlockKind = "label"
	BlockExclusive BlockKind = "exclusive"
	BlockApproval  BlockKind = "approval"
	BlockReach     BlockKind = "reach" // not from the machine that it was typed on
	BlockSize      BlockKind = "size"
	BlockGone      BlockKind = "gone" // the runner is no longer configured
)

// Block is one thing that stands between a ticket and a runner, or that keeps a machine closed.
type Block struct {
	Kind       BlockKind
	Machine    string   // the machine that it is about, which may be one around that of the runner
	Resource   string   // full, outside, size: "threads", "memory" or "commit"; label, exclusive: the label
	Need, Free int64    // full, outside, size: thousandths of a thread, or bytes. outside: Free is what there is without any job
	Job        string   // delays, crowd: the ticket ahead
	Left       []string // delays: the jobs that are left when that ticket fits
	Ends       Point    // paused, resting: it is over then by itself; zero: not known
	Why        string   // the same as a sentence
}

// Choice is what one runner means for a ticket.
type Choice struct {
	Runner, Machine string
	Never           bool    // as things are it can never take the ticket: Blocks say why
	Blocks          []Block // what is in the way now; none for a parked ticket
	// After: when all jobs of one of these sets have ended, the ticket has a seat, unless the load outside grows or another ticket gets a
	// place first: a new one that is ahead of it or, when they end one by one, one behind it. That can happen as long as the ticket waits
	// for a job older than [Times.LongRun], because nobody keeps places free behind such a job. The smallest sets come first, at most
	// three. nil: the end of no job helps, or the machine is closed.
	After [][]string
}

// sentence joins the reasons of one runner.
func sentence(blocks []Block) string {
	var whys []string
	for _, b := range blocks {
		whys = append(whys, b.Why)
	}
	return strings.Join(whys, ", ")
}

// never is the choice of a runner that cannot take the ticket. Machine is empty for one that is no longer configured.
func never(runner, machine string, why Block) Choice {
	return Choice{Runner: runner, Machine: machine, Never: true, Blocks: []Block{why}}
}

// goneRunners returns those runners that could take the ticket when it came and are no longer configured.
func (s *State) goneRunners(k *ticket) (names []string) {
	for _, name := range k.Runners {
		if s.lay.runner(name) == nil {
			names = append(names, name)
		}
	}
	return names
}

func goneBlock() Block { return Block{Kind: BlockGone, Why: "it is no longer configured"} }

// Choices says what each runner means for a ticket, in the order of the runners; those that are no longer configured come first. A
// runner that the ticket cannot get because it named another one, or because an earlier one in the same tree of machines suits, is
// left out. nil: there is no such ticket. It takes much longer than Job, so ask only when somebody looks.
func (s *State) Choices(id string) []Choice {
	k := s.ticket(id)
	if k == nil {
		return nil
	}
	var out []Choice
	for _, name := range s.goneRunners(k) {
		out = append(out, never(name, "", goneBlock()))
	}
	for _, o := range s.options(&k.request) { // those in the ticket may be missing: nothing has looked at the queue since a Restore
		if o.miss != nil {
			out = append(out, never(o.runner.Name, o.runner.Machine, *o.miss))
			continue
		}
		c := Choice{Runner: o.runner.Name, Machine: o.runner.Machine}
		if !k.Parked {
			t := s.tree(s.lay.machines[o.runner.machine].root)
			_, c.Blocks = s.offer(k, o.runner, t)
			if len(k.waiters) > 0 && s.shut(o.runner.machine) == nil { // without a command it gets no seat, whatever ends
				c.After = s.after(k, o.runner.machine, t)
			}
		}
		out = append(out, c)
	}
	return out
}

const (
	maxSets = 3 // so many sets in After
	maxSet  = 4 // jobs in a set that is looked for by trying all; 16 jobs have 2,516 sets up to this size
)

// rival is a seat, or a ticket ahead, whose end may help a ticket.
type rival struct {
	id     string
	a      load
	long   bool    // a seat of a job that is expected to stay
	ticket *ticket // nil: a seat
	at     int     // the machine of the runner that the ticket could get
	marked []bool  // the pools on its path
}

// after returns the smallest sets of jobs whose end lets a ticket in on the open machine at.
func (s *State) after(k *ticket, at int, t *tree) (out [][]string) {
	marked, need := s.marks(t.pools, at), s.spread(t.pools, at, k.Asked)
	if !need.within(t.room, marked) {
		return nil // the load outside is in the way
	}
	rivals := s.rivals(k, at, t)
	gone := make([]bool, len(rivals))
	enough := func() bool { return s.fitsWithout(need, marked, rivals, gone, t) }
	take := func() {
		var ids []string
		for i, r := range rivals {
			if gone[i] {
				ids = append(ids, r.id)
			}
		}
		for _, o := range out {
			if !slices.ContainsFunc(o, func(id string) bool { return !slices.Contains(ids, id) }) {
				return // it holds a smaller set
			}
		}
		out = append(out, ids)
	}
	if len(rivals) <= maxOthers { // with more, the sets are too many to try
		var pick func(from, size int)
		pick = func(from, size int) {
			if size == 0 {
				if enough() {
					take()
				}
				return
			}
			for i := from; i <= len(rivals)-size && len(out) < maxSets; i++ {
				gone[i] = true
				pick(i+1, size-1)
				gone[i] = false
			}
		}
		for size := 1; size <= maxSet; size++ {
			pick(0, size)
		}
	}
	if out != nil {
		return out
	}
	for i := range gone {
		gone[i] = true
	}
	if !enough() {
		return nil
	}
	for i := len(gone) - 1; i >= 0; i-- { // leave out what is not needed
		gone[i] = false
		gone[i] = !enough()
	}
	take()
	return out
}

// rivals returns the seats in a tree and the tickets ahead that may get one there.
func (s *State) rivals(k *ticket, at int, t *tree) (out []rival) {
	for _, l := range s.leases {
		if s.lay.machines[l.at].root == s.lay.machines[at].root {
			out = append(out, rival{id: l.ID, a: s.spread(t.pools, l.at, s.hold(l)), long: s.longRun(l)})
		}
	}
	for _, q := range s.tickets {
		if q == k {
			break
		}
		if m := s.runnerIn(q, at); m >= 0 && !q.Parked && !s.doorless(m) {
			out = append(out, rival{id: q.ID, a: s.spread(t.pools, m, q.Asked), ticket: q, at: m, marked: s.marks(t.pools, m)})
		}
	}
	return out
}

// fitsWithout tells whether a load gets its place when some of its rivals are gone. Those that are left may all take their places
// first. A ticket ahead takes none when it holds no door: the jobs that are expected to stay, or the load outside, are in its way.
//
// If all of them fit together with the load, no door keeps it out. One case needs care: a ticket that holds a door and cannot get its
// seat. Its door counts all tickets ahead of it, also those that hold none.
func (s *State) fitsWithout(need load, marked []bool, rivals []rival, gone []bool, t *tree) bool {
	sum, stay, none := make(load, len(need)), make(load, len(need)), make(load, len(need))
	passed := make(load, len(need)) // the tickets so far that hold no door
	others, long := 0, 0
	for i, r := range rivals { // the seats, then the tickets in their order
		if gone[i] {
			continue
		}
		others++
		if r.ticket == nil {
			sum.add(r.a)
			if r.long {
				stay.add(r.a)
				long++
			}
			continue
		}
		beside, look := stay, others-1-long
		if s.past(r.ticket.Arrived, s.lay.times.LongWait) {
			beside, look = none, others-1
		}
		if with := r.a.plus(beside); !with.within(t.room, r.marked) && !with.within(t.best, r.marked) {
			passed.add(r.a)
			continue
		}
		if look > maxOthers || r.ticket.CPUMax || r.ticket.MemMax { // its door lets nobody through, or it takes all that it can get
			return false
		}
		sum.add(r.a)
		if len(r.ticket.waiters) == 0 || s.shut(r.at) != nil || !sum.within(t.room, r.marked) {
			sum.add(passed)
			clear(passed)
		}
	}
	sum.add(need)
	return sum.within(t.room, marked)
}
