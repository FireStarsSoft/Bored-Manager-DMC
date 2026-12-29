package view

import (
	"cmp"
	"strings"
	"time"
)

// Speed says how fast bytes get from one computer to another and back, through what dmc itself uses for them: its ssh, or the door.
// It is not what the cable could carry, and it decides nothing.
type Speed struct {
	From string `json:"from"`
	To   string `json:"to,omitempty"` // absent: the controller
	// In bits per second, as they were counted. Absent: not known, and Why says why. One of the two can be there alone.
	Bits int64     `json:"bits_per_s,omitempty"`
	Back int64     `json:"back_bits_per_s,omitempty"`
	At   time.Time `json:"at,omitzero"`
	Job  string    `json:"job,omitempty"` // it was measured before this job began
	Why  string    `json:"why,omitempty"` // beside a speed: a later try has failed, and why
}

// SpeedKept is how long a speed is said. After that it says nothing about now.
const SpeedKept = 24 * time.Hour

// Known tells whether there is a speed at least one way.
func (s *Speed) Known() bool { return s != nil && (s.Bits > 0 || s.Back > 0) }

// Aged is the speed as it is said at a moment: without its numbers when they are too old.
func (s Speed) Aged(now time.Time) Speed {
	if !s.Known() || now.Sub(s.At) <= SpeedKept {
		return s
	}
	return Speed{From: s.From, To: s.To, Why: cmp.Or(s.Why, "not measured for 24 hours")}
}

// Speed finds the one between two computers; to is empty for the controller. nil: the answer has none.
func (a *Answer) Speed(from, to string) *Speed {
	for i := range a.Speeds {
		if s := &a.Speeds[i]; s.From == from && s.To == to {
			return s
		}
	}
	return nil
}

// Outermost is the computer that a machine is in, or the machine itself. A name that is not in the answer stands for itself.
func (a *Answer) Outermost(name string) string {
	for range a.Machines { // never more steps than machines, whatever they say of each other
		for i := range a.Machines {
			if m := &a.Machines[i]; m.Name == name && m.Parent != "" {
				name = m.Parent
				break
			}
		}
	}
	return name
}

// Rate writes both ways: 220 Mbit/s, back 930.
func (s *Speed) Rate() string {
	switch {
	case !s.Known():
		return "not known"
	case s.Bits <= 0:
		return "not known, back " + Mbits(s.Back) + " Mbit/s"
	case s.Back <= 0:
		return Mbits(s.Bits) + " Mbit/s, back not known"
	}
	return Mbits(s.Bits) + " Mbit/s, back " + Mbits(s.Back)
}

// Measured says how long ago a speed was measured: 12 min ago, or 5 h ago, last try failed. Without a speed it says why there is none.
func (s *Speed) Measured(now time.Time) string {
	switch {
	case !s.Known() && s.Why == "":
		return "not known"
	case !s.Known():
		return "not known: " + s.Why
	}
	ago := Ago(now.Sub(s.At))
	if hours, _, long := strings.Cut(ago, " h "); long {
		ago = hours + " h"
	}
	if s.Why != "" {
		return ago + " ago, last try failed"
	}
	return ago + " ago"
}
