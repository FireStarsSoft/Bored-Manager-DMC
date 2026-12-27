package sched

import "time"

// Point is a moment on the time line of the caller, in nanoseconds from its beginning. It is no time of day: the line never
// jumps, and it stands still while the caller does not run. Order and age come from it alone. 0 means never, or not yet.
//
// It is a type of its own so that a time from the wall clock cannot be given by mistake. [Clock] makes the points.
type Point int64

// Add returns the moment that is d later.
func (p Point) Add(d time.Duration) Point { return p + Point(d) }

// Sub returns how much later p is than q.
func (p Point) Sub(q Point) time.Duration { return time.Duration(p - q) }

// IsZero tells whether p is no moment at all.
func (p Point) IsZero() bool { return p == 0 }

// Clock turns the times of one run of the caller into points of its time line. Make one with [StartClock].
type Clock struct {
	from  Point
	start time.Time
}

// StartClock lets the time line go on from a point, which is [State.Now] of the State that the caller starts with. now is what
// time.Now returns.
func StartClock(from Point, now time.Time) Clock { return Clock{from, now} }

// At returns the point of now, which is what time.Now returns, as it is. Such a time carries a monotonic reading, and only
// that is used here, so it does not matter when somebody sets the wall clock. A time that was stored, parsed or rounded has
// lost it.
func (c Clock) At(now time.Time) Point { return c.from.Add(now.Sub(c.start)) }

// Wall returns the time of day of a point, by the wall clock of now, for people to read. A point from before the start of this
// Clock comes out too late by the time that the caller did not run since then, because the line does not know of it. 0 gives
// the zero time.
func (c Clock) Wall(p Point, now time.Time) time.Time {
	if p.IsZero() {
		return time.Time{}
	}
	return now.Add(p.Sub(c.At(now))).Round(0)
}
