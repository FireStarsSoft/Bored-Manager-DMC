package tray

import (
	"fmt"
	"time"
)

// Question is what is asked before the agent ends together with its icon, on Windows. Nothing is asked when no job is here. times says how
// long a job of dmc run --there goes on whose caller is gone, and how long it is then suspended until it ends; less than zero: without an
// end. Without times, or when it fails, the question does not speak of that. They are for a line that is there until now: a job whose
// caller is cut off already has its own.
func Question(st *Status, times func() (suspend, end time.Duration, err error)) string {
	if st == nil {
		return ""
	}
	var cut []Job
	suspended, ends := 0, time.Time{} // of the first that ends
	held, stay := 0, 0                // of those whose caller is connected; stay: they are not suspended without it
	for _, j := range st.Jobs {
		switch {
		case !j.Suspended.IsZero():
			suspended++
			ends = sooner(ends, j.Ends)
		case !j.Cut.IsZero():
			cut = append(cut, j)
		case j.Held != nil:
			if held++; j.Held.Suspend == nil {
				stay++
			}
		}
	}
	at := clock(ends, st.At)
	text := ""
	switch {
	case st.Carried > 0:
		// What goes through the line is not known: ssh, scp and docker end with it, and only the holder of a job keeps that one.
		text = "A job reaches this computer through this agent. Quit cuts the line."
		then := alone(times)
		switch {
		case stay > 0 && stay == held:
			then = toItsEnd
		case stay > 0 && then != "":
			then += ", and one that cannot be suspended " + toItsEnd
		}
		if then != "" {
			text += " A job of dmc run --there " + then + "; anything else ends with the line."
		}
	case len(st.Jobs) == 0:
		return ""
	case suspended == len(st.Jobs):
		text, last := "A job is suspended here. Nobody can connect to it again", " It ends at "
		if suspended > 1 {
			text, last = fmt.Sprintf("%d jobs are suspended here. Nobody can connect to them again", suspended), " The first ends at "
		}
		if text += " while the agent is off, and this computer takes no new job."; !ends.IsZero() {
			text += last + at + "."
		}
		return text
	default:
		text = "A job runs here. It goes on, but nobody measures it, and this computer takes no new job."
		if len(cut) > 0 {
			text += " Its caller is cut off, and cannot connect again while the agent is off. " + left(cut, st.At, times) + "."
		}
	}
	switch {
	case suspended == 1 && !ends.IsZero():
		text += " A suspended job here ends at " + at + ", and nobody can connect to it while the agent is off."
	case suspended == 1:
		text += " Nobody can connect to the suspended job here while the agent is off."
	case suspended > 1 && !ends.IsZero():
		text += fmt.Sprintf(" The first of %d suspended jobs here ends at %s, and nobody can connect to them while the agent is off.", suspended, at)
	case suspended > 1:
		text += fmt.Sprintf(" Nobody can connect to the %d suspended jobs here while the agent is off.", suspended)
	}
	return text
}

// sooner returns the earlier one. Zero: it does not come.
func sooner(a, b time.Time) time.Time {
	if a.IsZero() || !b.IsZero() && b.Before(a) {
		return b
	}
	return a
}

// left says what becomes of jobs whose caller is cut off, of the one that is suspended first. One without that time goes on to its end,
// whatever agent.toml says: it cannot be suspended.
func left(cut []Job, now time.Time, times func() (suspend, end time.Duration, err error)) string {
	at := time.Time{}
	for _, j := range cut {
		at = sooner(at, j.Suspends)
	}
	if at.IsZero() {
		return "Without it the job goes on to its end"
	}
	text := "It is suspended at " + clock(at, now)
	if times == nil {
		return text
	}
	switch _, end, err := times(); {
	case err != nil:
		return text
	case end < 0:
		return text + ", and waits until its caller is back"
	default:
		return text + ", and ends if its caller is not back " + long(end) + " after that"
	}
}

const toItsEnd = "goes on to its end"

// alone says what a job of dmc run --there does without its caller. Empty: that is not known.
func alone(times func() (suspend, end time.Duration, err error)) string {
	if times == nil {
		return ""
	}
	suspend, end, err := times()
	switch {
	case err != nil:
		return ""
	case suspend < 0:
		return toItsEnd
	case suspend == 0 && end < 0:
		return "is suspended at once, and waits until its caller is back"
	case suspend == 0:
		return "is suspended at once, and ends if its caller is not back in " + long(end)
	case end < 0:
		return "goes on for " + long(suspend) + ", then it is suspended, and waits until its caller is back"
	}
	return "goes on for " + long(suspend) + ", then it is suspended, and ends if its caller is not back " + long(end) + " after that"
}

// long writes a time as a person says it, in the largest unit in which it is a whole number.
func long(d time.Duration) string {
	for _, u := range []struct {
		name string
		unit time.Duration
	}{{"hour", time.Hour}, {"minute", time.Minute}, {"second", time.Second}} {
		if n := d / u.unit; n > 0 && d%u.unit == 0 {
			if n == 1 {
				return "1 " + u.name
			}
			return fmt.Sprintf("%d %ss", n, u.name)
		}
	}
	return d.String()
}
