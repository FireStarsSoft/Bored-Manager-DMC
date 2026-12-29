package tui

import (
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// speedShown is how old a speed may be in the table of machines, which has no room to say how old it is.
const speedShown = 5 * time.Hour

// speed is what the Overview says about how fast bytes get from a machine to the controller and back, and in what. It says nothing for a
// machine inside another, for the one that the controller runs on, and when the controller does not know speeds.
func (m Model) speed(v *view.Machine) (figures, unit []Span) {
	if m.Data.Speeds == nil || v.Parent != "" || v.Name == m.Data.Controller.Machine {
		return nil, nil
	}
	unit = row(say(Dim, "Mbit/s"))
	s := m.Data.Speed(v.Name, "")
	if m.Away != nil || !s.Known() || m.Data.Made.Sub(s.At) > speedShown {
		return row(say(Dim, "↑? ↓?")), unit
	}
	one := func(bits int64) string {
		if bits <= 0 {
			return "?"
		}
		return view.Mbits(bits)
	}
	return row(say(Text, "↑"+one(s.Bits)+" ↓"+one(s.Back))), unit
}

// between says how fast bytes get from the machine on which a job was typed to the computer on which it runs. It is empty when the job has
// no seat, and when the controller does not know speeds.
func between(a *view.Answer, j *view.Job) string {
	if a.Speeds == nil || j.Machine == "" {
		return ""
	}
	switch j.Phase {
	case view.PhaseGranted, view.PhaseRunning, view.PhaseClosing:
	default:
		return ""
	}
	to := a.Outermost(j.Machine)
	if a.Outermost(j.From) == to {
		return "the same computer"
	}
	way := j.From + " to " + to + " "
	switch s := a.Speed(j.From, to); {
	case s == nil:
		return way + "not measured"
	case !s.Known():
		return way + s.Measured(a.Made)
	default:
		return way + s.Rate() + ", measured " + s.Measured(a.Made)
	}
}
