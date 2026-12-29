package view

import "time"

// Apart says how a job stands to which nobody is connected, for the text of a command, or nothing. at is where times of day are shown.
func (j *Job) Apart(now time.Time, at *time.Location) string {
	clock := func(t time.Time) string { return Clock(t, now, at) }
	switch {
	case !j.Suspended.IsZero() && !j.Ends.IsZero():
		return "suspended since " + clock(j.Suspended) + ", ends " + clock(j.Ends) + ", nobody is connected to it"
	case !j.Suspended.IsZero():
		return "suspended since " + clock(j.Suspended) + ", nobody is connected to it"
	case !j.Cut.IsZero() && !j.Suspends.IsZero():
		return "cut off at " + clock(j.Cut) + ", suspends " + clock(j.Suspends)
	case !j.Cut.IsZero():
		return "cut off at " + clock(j.Cut) + ", runs on"
	}
	return ""
}

// Later returns what becomes of two commands together: they go on for as long as the one that goes on longest.
func (h *Held) Later(o *Held) *Held {
	switch {
	case h == nil:
		return o
	case o == nil:
		return h
	case h.Suspend == nil || o.Suspend == nil:
		return &Held{Stays: h.Stays || o.Stays}
	}
	suspend := max(*h.Suspend, *o.Suspend)
	both := &Held{Suspend: &suspend}
	if h.End != nil && o.End != nil {
		end := max(*h.End, *o.End)
		both.End = &end
	}
	return both
}

// Clock writes a time of day, with the day when it is not today.
func Clock(t, now time.Time, at *time.Location) string { return clock(t.In(at), now) }
