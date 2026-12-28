package tray

import (
	"fmt"
	"time"
)

// Question is what is asked before the agent ends together with its icon, on Windows. Nothing is asked when no job is here. times says how
// long a job goes on whose caller is gone, and how long it is then suspended until it ends; less than zero: without an end. Without times,
// or when it fails, the question does not speak of that.
func Question(st *Status, times func() (suspend, end time.Duration, err error)) string {
	switch {
	case st == nil:
		return ""
	case st.Carried > 0:
		text := "A job reaches this computer through this agent. Quit cuts the line."
		if times == nil {
			return text
		}
		suspend, end, err := times()
		if err != nil {
			return text
		}
		wait := "It waits until its caller is back."
		switch {
		case suspend < 0:
			return text + " The job goes on."
		case suspend == 0:
			if end >= 0 {
				wait = "If its caller is not back in " + long(end) + ", it ends."
			}
			return text + " The job is suspended at once. " + wait
		}
		if end >= 0 {
			wait = "If its caller is not back " + long(end) + " after that, it ends."
		}
		return text + " The job goes on for " + long(suspend) + ", then it is suspended. " + wait
	case len(st.Jobs) > 0:
		return "A job runs here. It goes on, but nobody measures it, and this computer takes no new job."
	}
	return ""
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
