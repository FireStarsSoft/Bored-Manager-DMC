package sched

import (
	"cmp"
	"math"
	"slices"
)

// maxOthers is how many jobs and tickets the door is worked out for. Each one more doubles the combinations.
const maxOthers = 16

// pool is one resource of one machine. A tree of machines is a list of pools, and a job takes something from each pool
// on its path and nothing from the others.
type pool struct {
	machine int
	kind    string // "threads", "memory" or "commit"
}

// load is an amount for each pool of a tree.
type load []int64

func (a load) plus(b load) load {
	c := slices.Clone(a)
	for i := range c {
		c[i] += b[i]
	}
	return c
}

// add puts b on top of a, in place.
func (a load) add(b load) {
	for i := range a {
		a[i] += b[i]
	}
}

// within tells whether a stays inside room in the marked pools.
func (a load) within(room load, marked []bool) bool {
	for i := range a {
		if marked[i] && a[i] > room[i] {
			return false
		}
	}
	return true
}

// other is a job or a ticket that may hold places when the ticket at the door gets its turn.
type other struct {
	id string
	a  load
}

// slack is how much a newcomer may take from each pool without delaying the ticket at the door.
type slack struct {
	most load
	left [][]string // for each pool: with these others left, no more than that is free beside the ticket

	beside, when string // for the reason: the jobs that are there in any case, and which room it is
}

// door works out the slack beside a ticket p for one room.
//
// The rule is: whatever part of the others is left when p gets its turn, if p fits then, it must also fit with the
// newcomer. So in each pool the newcomer may take what is free beside p and the largest part of the others that still
// lets p in. stay is what is there in any case. nil: p does not get in even when all others are gone, so nobody can delay
// it.
func door(p, stay, room load, marked []bool, others []other) *slack {
	free := make(load, len(p))
	for i := range free {
		if free[i] = room[i] - p[i] - stay[i]; marked[i] && free[i] < 0 {
			return nil
		}
	}
	s := &slack{most: make(load, len(p)), left: make([][]string, len(p))}
	for i := range p {
		s.most[i] = math.MaxInt64
		if !marked[i] {
			continue
		}
		// The largest sum in pool i of a part that fits in every pool. Big ones first, so that a good part is found early.
		order := slices.DeleteFunc(slices.Clone(others), func(o other) bool { return o.a[i] == 0 })
		slices.SortStableFunc(order, func(a, b other) int { return cmp.Compare(b.a[i], a.a[i]) })
		rest := make(load, len(order)+1)
		for j := len(order) - 1; j >= 0; j-- {
			rest[j] = rest[j+1] + order[j].a[i]
		}
		best, bestPart := int64(-1), uint32(0)
		var try func(j int, sum load, part uint32)
		try = func(j int, sum load, part uint32) {
			if sum[i] > best {
				best, bestPart = sum[i], part
			}
			if j == len(order) || best == free[i] || sum[i]+rest[j] <= best {
				return
			}
			if with := sum.plus(order[j].a); with.within(free, marked) {
				try(j+1, with, part|1<<j)
			}
			try(j+1, sum, part)
		}
		try(0, make(load, len(p)), 0)
		s.most[i] = free[i] - best
		for _, o := range others { // in the order of the caller
			if j := slices.IndexFunc(order, func(q other) bool { return q.id == o.id }); j >= 0 && bestPart&(1<<j) != 0 {
				s.left[i] = append(s.left[i], o.id)
			}
		}
	}
	return s
}
