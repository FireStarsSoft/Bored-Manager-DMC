package sched

import (
	"testing"
	"time"
	"unsafe"
)

// stepped is what time.Now returns when the wall clock has been set by d meanwhile: the monotonic reading stays.
func stepped(at time.Time, d time.Duration) time.Time {
	out := at
	(*[3]uint64)(unsafe.Pointer(&out))[0] += uint64(int64(d/time.Second)) << 30
	if out.Sub(at) != 0 || out.Unix()-at.Unix() != int64(d/time.Second) {
		panic("this Go version stores a time in another way")
	}
	return out
}

// TestClockHelper: a Clock goes on from the point that it got, by the monotonic reading, and shows times of day by the wall
// clock of now.
func TestClockHelper(t *testing.T) {
	const from = Point(100 * time.Hour)
	start := time.Now()
	c := StartClock(from, start)
	for _, step := range []time.Duration{0, 5 * time.Hour, -5 * time.Hour} {
		now := stepped(start.Add(time.Minute), step)
		if at := c.At(now); at != from.Add(time.Minute) {
			t.Errorf("a wall clock set by %v: a minute later it is %v after the start", step, at.Sub(from))
		}
		if wall, want := c.Wall(from.Add(-time.Hour), now), now.Add(-61*time.Minute); wall.Unix() != want.Unix() || wall.Nanosecond() != want.Nanosecond() {
			t.Errorf("a wall clock set by %v: an hour before the start is shown as %v, expected %v", step, wall, want)
		}
	}
	if !c.Wall(0, start).IsZero() {
		t.Error("a point that is none has a time of day")
	}
}

// TestTheTimeOffDoesNotCount: ages, a pause and the week of an ended job stand still while the controller does not run, whatever
// the wall clock says then.
func TestTheTimeOffDoesNotCount(t *testing.T) {
	const day = 24 * time.Hour
	for _, off := range []time.Duration{time.Second, 30 * day, -30 * day} {
		c := one(10, 10)
		s, err := New(c.cfg)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		clock := StartClock(s.Now(), now)
		send := func(ev Event) (r Result) {
			s, r = s.Apply(clock.At(now), ev)
			return r
		}
		ask := func(what string, important bool) string {
			return send(Submit{Who: what, From: "m", Runs: true, Project: "demo", Name: what, Description: "a test", CPU: Thread, Mem: GiB, Important: important, Reason: "a test"}).Job.ID
		}
		gone, old := ask("gone", false), ask("old", false)
		send(Cancel{ID: gone})
		send(Pause{Machine: "m", Paused: true, Until: clock.At(now).Add(2 * day)})
		now = now.Add(day)
		send(Wait{ID: old, Who: "old", From: "m", Runs: true})
		stored := s.Snapshot()

		now = stepped(now.Add(max(off, 0)), min(off, 0))
		if s, err = Restore(c.cfg, stored); err != nil {
			t.Fatal(err)
		}
		clock = StartClock(s.Now(), now)
		urgent := ask("urgent", true)
		if a, _ := s.Job(old); a.Position != 1 || s.Now().Sub(a.Arrived) != day {
			t.Errorf("off for %v: the old ticket has place %d and an age of %v", off, a.Position, s.Now().Sub(a.Arrived))
		}
		if b, _ := s.Job(urgent); b.Position != 2 || b.Arrived != s.Now() {
			t.Errorf("off for %v: the new ticket has place %d", off, b.Position)
		}
		now = now.Add(day - time.Second)
		if send(Tick{}); !s.Machines()[0].Paused {
			t.Errorf("off for %v: the pause ends too early", off)
		}
		now = now.Add(time.Second)
		if send(Tick{}); s.Machines()[0].Paused {
			t.Errorf("off for %v: the pause ends too late", off)
		}
		now = now.Add(5*day - time.Second)
		send(Tick{})
		if _, known := s.Job(gone); !known {
			t.Errorf("off for %v: the ended job is forgotten too early", off)
		}
		now = now.Add(time.Second)
		send(Tick{})
		if _, known := s.Job(gone); known {
			t.Errorf("off for %v: the ended job is kept too long", off)
		}
	}
}
