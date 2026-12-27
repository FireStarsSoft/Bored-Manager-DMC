package sched

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// format is the version of a Snapshot.
const format = 4

type stored struct {
	Format   int
	Now      Point // the time line goes on from here
	Count    int64
	Machines map[string]machine
	Tickets  []*ticket
	Leases   []*lease
	Finished []*finished
}

// Snapshot returns what must outlive a restart: the queue, the seats, the ended jobs that are still remembered, and the
// identity, the last room and the pauses of the machines. Store it whenever a [Result] says Save.
func (s *State) Snapshot() []byte {
	v := stored{Format: format, Now: s.now, Count: s.count, Machines: map[string]machine{}, Tickets: s.tickets, Leases: s.leases, Finished: s.finished}
	for i := range s.machines {
		v.Machines[s.lay.machines[i].Name] = s.machines[i]
	}
	b, err := json.Marshal(v)
	if err != nil {
		panic("sched: a state cannot be written: " + err.Error()) // only plain values: cannot happen
	}
	return b
}

// check refuses what no Snapshot can hold: a damaged state must not be taken for an empty or a smaller one.
func (v *stored) check() error {
	if v.Machines == nil {
		return errors.New("it has no machines")
	}
	if v.Now <= 0 {
		return errors.New("it has no moment")
	}
	ids := map[string]bool{}
	one := func(r *request) error {
		switch {
		case r.ID == "" || r.Num <= 0:
			return errors.New("a job in it has no ID or no number")
		case r.ID != jobID(r.Num):
			return fmt.Errorf("%s has the number %d", r.ID, r.Num)
		case ids[r.ID]:
			return fmt.Errorf("%s is in it twice", r.ID)
		case r.Num > v.Count:
			return fmt.Errorf("%s has a higher number than the count of %d", r.ID, v.Count)
		}
		ids[r.ID] = true
		return nil
	}
	missing := errors.New("a job in it is missing")
	for _, k := range v.Tickets {
		if k == nil {
			return missing
		} else if err := one(&k.request); err != nil {
			return err
		}
	}
	for _, l := range v.Leases {
		if l == nil {
			return missing
		} else if err := one(&l.request); err != nil {
			return err
		}
	}
	for _, f := range v.Finished {
		if f == nil {
			return missing
		} else if err := one(&f.request); err != nil {
			return err
		}
	}
	return nil
}

// Restore returns the state from a Snapshot, as it is after a restart of the caller. The time line goes on from the moment of the
// Snapshot, so nobody loses a place in the queue or an age, but the time since then does not count.
//
// The commands that worked in a seat count as if they had just given a sign: they have [Times.HolderLost] to come back, and
// until then nobody takes their places. Commands that wait for a ticket have to send [Wait] again. All machines are closed
// until they have been read and have rested, and the short limits of time start again. A Snapshot that is damaged is
// refused.
//
// The configuration may have changed, but a machine on which a job still has a seat must be in it. For other runners while the
// caller runs, use [State.Reconfigure].
func Restore(c Config, snapshot []byte) (*State, error) {
	s, err := New(c)
	if err != nil {
		return nil, err
	}
	var v stored
	if err := json.Unmarshal(snapshot, &v); err != nil {
		return nil, fmt.Errorf("the stored state cannot be read: %w", err)
	}
	if v.Format != format {
		return nil, fmt.Errorf("the stored state has format %d, this program knows %d", v.Format, format)
	}
	if err := v.check(); err != nil {
		return nil, fmt.Errorf("the stored state is damaged: %w", err)
	}
	s.now, s.saved, s.count, s.tickets, s.leases, s.finished = v.Now, v.Now, v.Count, v.Tickets, v.Leases, v.Finished
	slices.SortStableFunc(s.tickets, s.order) // the head start may be another one
	for i := range s.machines {
		m := v.Machines[s.lay.machines[i].Name]
		if s.lay.machines[i].CountCommit && m.Total.Commit <= 0 { // it did not count before: the size is not known until the first reading
			m.Total, m.Room = Level{}, Level{}
		}
		if m.known() {
			m.rooms = []sample{{v: m.Room}}
		}
		s.machines[i] = m
	}
	for _, k := range s.tickets {
		k.left = s.now
		k.why = "no command waits for it"
		if k.Parked {
			k.ParkedAt = s.now
		}
	}
	for _, l := range s.leases {
		if l.at = s.lay.machine(l.Machine); l.at < 0 {
			return nil, fmt.Errorf("%s has a seat on %s, which is not configured any more", l.ID, l.Machine)
		}
		if l.kept = l.Peak; !l.First.IsZero() {
			l.First = s.now
		}
		for i := range l.Steps {
			l.Steps[i].sign = s.now
		}
	}
	return s, nil
}

// Reconfigure returns the state with other runners, for example after an approval was given or taken back. Nothing is cut off:
// jobs that have a seat keep it, also when their runner is gone. The queue is then looked at with the new runners, as after a
// [Tick]; see [Result.Changes]. s stays as it was.
//
// Everything else in the configuration, and the order of the machines in it, must be as it was; otherwise the answer is an error.
// For that the caller starts again, with [Restore].
func (s *State) Reconfigure(now Point, c Config) (*State, Result, error) {
	l, err := newLayout(c)
	if err != nil {
		return nil, Result{}, err
	}
	if l.times != s.lay.times {
		return nil, Result{}, errors.New("the limits of time have changed: that needs a restart")
	}
	if !slices.EqualFunc(l.machines, s.lay.machines, func(a, b place) bool { return a.MachineConfig == b.MachineConfig }) {
		return nil, Result{}, errors.New("the machines have changed: that needs a restart")
	}
	n := *s
	n.lay = l
	next, res := n.Apply(now, Tick{})
	return next, res, nil
}
