package sched

import (
	"slices"
	"time"
)

// State is everything that is known at one moment. It never changes; [State.Apply] returns the next one. Make the first
// one with [New] or [Restore].
type State struct {
	lay      *layout
	now      Point
	saved    Point // when a Save was asked for last
	count    int64 // of tickets so far
	machines []machine
	tickets  []*ticket   // in the order of the queue
	leases   []*lease    // in the order they were given
	finished []*finished // oldest first; an entry never changes
}

// request is what stays known of a Submit. Its fields, like those of the other stored types, have capital letters
// because they are written to a Snapshot.
type request struct {
	ID             string
	Num            int64
	Key            string
	From           string
	Project, Name  string
	Description    string
	Important      bool
	Reason         string
	Asked          Amount
	CPUMax, MemMax bool
	MemSoft        int64
	Only           string   // the runner that was named, if any
	Need           []string // the labels, with the one that was added
	Runners        []string // that could take it when it came; the reason of the ticket speaks of these
	Containers     []string
	ComposeProject string
	Shared         bool // it was asked for with a share of the queue: see Most in Submit
	Arrived        Point
}

type ticket struct {
	request
	Parked   bool
	ParkedAt Point
	Worker   string   // the latest command that came to do the work
	Replaced []string // those that it and others took the place of, the newest last

	why     string
	waiters []waiter // at most one of them runs: the Worker
	left    Point    // when the last waiting command was gone
	options []option // while the queue is being looked at
}

type waiter struct {
	who  string
	sign Point
	runs bool
}

// step is a further command in a seat.
type step struct {
	Name, Who string
	sign      Point
}

// cut is a step whose command was cut off and may come back.
type cut struct {
	Name  string
	Who   string // that command
	since Point  // zero: the machine is closed, so the time does not run
}

type lease struct {
	request
	Runner, Machine string
	Given           Amount
	Why             string
	Granted         Point
	Started         Point // zero: nothing has run yet
	Closing         bool
	Holder          string   // the last command that did the work of the ticket, or was about to
	First           Point    // last sign of the Holder; zero: it is not there
	Replaced        []string // of the ticket, and Holders that another one followed: they never do its work, whoever is there
	Steps           []step
	Cut             []cut
	Use, Peak       Amount
	Work            []string
	Exit            *int64 // of the command that closed the seat, if it is known

	at    int    // index of the machine
	kept  Amount // the Peak that was stored last
	empty int    // readings in a row without work, counted while the last holder is gone
	quiet Point  // since when there is neither holder nor work on an open machine; zero: not so
}

type finished struct {
	request
	Runner, Machine         string
	Given, Peak             Amount
	Cause                   Cause
	Exit                    *int64
	LostWith                string // CauseLost: the machine that restarted or stopped
	Granted, Started, Ended Point
}

// New returns the state before anything has happened.
func New(c Config) (*State, error) {
	l, err := newLayout(c)
	if err != nil {
		return nil, err
	}
	return &State{lay: l, now: 1, saved: 1, machines: make([]machine, len(l.machines))}, nil // 0 would mean never
}

// Now returns the last moment that the State knows. The time line of the caller goes on from here; see [StartClock].
func (s *State) Now() Point { return s.now }

// SkipTo returns the state in which the next job gets a higher number than num. For a caller that goes on from an older Snapshot, or
// from none, and knows from its history which IDs were given. A number that no count reaches comes from a spoiled ID and changes
// nothing. s stays as it was.
func (s *State) SkipTo(num int64) *State {
	n := *s
	if num <= mostJobs {
		n.count = max(n.count, num)
	}
	return &n
}

// mostJobs is far above every real count: a million jobs a day for more than two thousand years.
const mostJobs int64 = 1e12

// Apply returns the state after an event that happened at now, and what was decided. s stays as it was.
//
// Every event is followed by a look at all limits of time and at the whole queue, so any job can change, not only the one
// that the event names; see [Result.Changes].
func (s *State) Apply(now Point, ev Event) (*State, Result) {
	t := &turn{State: s.clone()}
	t.now = max(t.now, now)
	t.catchUp()
	id := ""
	if ev == nil {
		t.refuse(CodeInvalid, "no event")
	} else {
		id = ev.apply(t)
	}
	t.endSeats()
	t.noteClosed()
	t.admit()
	t.keep()
	if id != "" {
		t.res.Job, _ = t.Job(id)
	}
	return t.State, t.res
}

// turn is one call of Apply: the next state while it is being made, and the answer.
type turn struct {
	*State
	res Result
}

func (t *turn) refuse(c Code, reason string) {
	t.res.Code, t.res.Reason = c, reason
}

func (t *turn) changed(id string, p Phase, c Cause) {
	t.res.Changes = append(t.res.Changes, Change{ID: id, Phase: p, Cause: c})
	t.res.Save = true
}

// clone copies everything that a turn may change in place. Lists of readings are only ever replaced.
func (s *State) clone() *State {
	n := *s
	n.machines = slices.Clone(s.machines)
	n.tickets = make([]*ticket, len(s.tickets))
	for i, k := range s.tickets {
		c := *k
		c.waiters, c.Replaced = slices.Clone(k.waiters), slices.Clone(k.Replaced)
		n.tickets[i] = &c
	}
	n.leases = make([]*lease, len(s.leases))
	for i, l := range s.leases {
		c := *l
		c.Steps, c.Cut, c.Replaced = slices.Clone(l.Steps), slices.Clone(l.Cut), slices.Clone(l.Replaced)
		n.leases[i] = &c
	}
	n.finished = slices.Clone(s.finished)
	return &n
}

func (s *State) ticket(id string) *ticket {
	for _, k := range s.tickets {
		if k.ID == id {
			return k
		}
	}
	return nil
}

func (s *State) lease(id string) *lease {
	for _, l := range s.leases {
		if l.ID == id {
			return l
		}
	}
	return nil
}

// past reports whether at least d has gone by since at.
func (s *State) past(at Point, d time.Duration) bool { return s.now.Sub(at) >= d }
