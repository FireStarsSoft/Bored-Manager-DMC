package board

import (
	"cmp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// Way is a line between two computers.
type Way struct {
	From string // who has measured it: the outermost machine of an agent, or the machine where a job was typed, as it calls itself
	To   string // empty: the controller; else the outermost machine of the job
}

// Speed is what the controller keeps of a line: how fast it was when it was measured last, and why the last try gave nothing, at most
// MostWhy characters. The numbers, when there are some, are older than that. It decides nothing.
type Speed struct {
	view.Speed
	Busy bool // the last time that it could have been measured, a job had one of the two computers
}

// MostWhy is how many characters of a reason are shown: the place for it is narrow.
const MostWhy = 25

// measures is the first version of an agent that measures its way to the controller.
const measures = "0.4.0-pre"

// speeds gives what is known of the lines in the order of the configuration: first one to the controller for each computer with an agent,
// also when nothing is known, then those between two. Without a number each has a reason. The computer that the controller runs on has no
// line to it. A computer on which jobs are only typed does not have to be in the configuration, and comes behind the others.
func speeds(n *Now) []view.Speed {
	if n.Live.Speeds == nil {
		return nil
	}
	place := func(name string) int {
		return slices.IndexFunc(n.Conf.Sched.Machines, func(m sched.MachineConfig) bool { return m.Name == name })
	}
	last := func(name string) int { // whether it is not in the configuration
		if place(name) < 0 {
			return 1
		}
		return 0
	}
	known := func(w Way) (s view.Speed, own string, busy bool) {
		k := n.Live.Speeds[w]
		s, own = k.Speed, k.Why
		s.From, s.To = w.From, w.To
		if s = s.Aged(n.Made); !s.At.IsZero() {
			s.At = day(s.At)
		}
		return s, own, k.Busy
	}
	out := []view.Speed{}
	for _, m := range n.Conf.Sched.Machines {
		if m.Parent != "" || m.Name == n.Conf.Here {
			continue
		}
		s, own, busy := known(Way{From: m.Name})
		if !s.Known() && own == "" {
			s.Why = unmeasured(n, m.Name, busy, s.Why)
		}
		out = append(out, s)
	}
	for w := range n.Live.Speeds {
		if w.To == "" || w.From == "" || place(w.To) < 0 { // the last one is no machine that anybody can see
			continue
		}
		// One that is only too old is forgotten: nobody measures it again before the next job.
		if s, own, _ := known(w); s.Known() || own != "" {
			out = append(out, s)
		}
	}
	slices.SortStableFunc(out, func(a, b view.Speed) int {
		between := func(s view.Speed) int { return min(len(s.To), 1) }
		return cmp.Or(between(a)-between(b), last(a.From)-last(b.From), place(a.From)-place(b.From), cmp.Compare(a.From, b.From), place(a.To)-place(b.To))
	})
	return out
}

// unmeasured is the only place that says why there is no speed from a machine to the controller, when the last try has not said it itself.
// old is what its age says.
func unmeasured(n *Now, machine string, busy bool, old string) string {
	a, connected := n.Live.Agents[machine]
	number, _, _ := strings.Cut(a.Version, "-")
	switch {
	case n.Conf.SpeedOff:
		return "measure_speed is false"
	case !connected:
		return "its agent is not there"
	case !n.Live.Gauges[machine] && view.Older(number, measures): // else it may only be too early
		if why := "its agent is " + a.Version; utf8.RuneCountInString(why) <= MostWhy {
			return why
		}
		return "its agent is too old"
	case busy:
		return "always busy with jobs"
	}
	return cmp.Or(old, "not measured yet")
}
