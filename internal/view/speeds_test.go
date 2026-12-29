package view

import (
	"testing"
	"time"
)

func TestWhatASpeedSays(t *testing.T) {
	now := time.Date(2026, 12, 27, 3, 0, 0, 0, time.UTC)
	of := func(ago time.Duration, why string) *Speed {
		return &Speed{From: "win-1", Bits: 217e6, Back: 934e6, At: now.Add(-ago), Why: why}
	}
	for _, c := range []struct {
		s              *Speed
		rate, measured string
	}{
		{of(8*time.Second, ""), "220 Mbit/s, back 930", "8 s ago"},
		{of(-time.Minute, ""), "220 Mbit/s, back 930", "0 s ago"},
		{of(12*time.Minute, ""), "220 Mbit/s, back 930", "12 min ago"},
		{of(3*time.Hour+59*time.Minute, ""), "220 Mbit/s, back 930", "3 h ago"},
		{of(5*time.Hour, "the line stood still"), "220 Mbit/s, back 930", "5 h ago, last try failed"},
		{of(6*time.Hour, ""), "220 Mbit/s, back 930", "6 h ago"}, // it had jobs since then, which is no failed try
		{of(24*time.Hour, ""), "220 Mbit/s, back 930", "24 h ago"},
		{of(24*time.Hour+time.Second, ""), "not known", "not known: not measured for 24 hours"},
		{of(25*time.Hour, "always busy with jobs"), "not known", "not known: always busy with jobs"},
		{&Speed{Why: "its agent is 0.3.1"}, "not known", "not known: its agent is 0.3.1"},
		{&Speed{}, "not known", "not known"},
		{&Speed{Bits: 217e6, At: now}, "220 Mbit/s, back not known", "0 s ago"},
		{&Speed{Back: 934e6, At: now}, "not known, back 930 Mbit/s", "0 s ago"},
	} {
		s := c.s.Aged(now)
		if rate, measured := s.Rate(), s.Measured(now); rate != c.rate || measured != c.measured {
			t.Errorf("%+v: %q, %q; want %q, %q", *c.s, rate, measured, c.rate, c.measured)
		}
		if n := Cells(s.Measured(now)); n > 36 {
			t.Errorf("%+v: %d cells", *c.s, n)
		}
	}
	if s := of(25*time.Hour, "").Aged(now); s.From != "win-1" || s.Bits != 0 || s.Back != 0 || !s.At.IsZero() {
		t.Errorf("too old: %+v", s)
	}
}

func TestFindingASpeed(t *testing.T) {
	a := Answer{Speeds: []Speed{{From: "win-1", Bits: 1}, {From: "win-1", To: "linux-1", Bits: 2}},
		Machines: []Machine{{Name: "win-1/wsl", Parent: "win-1"}, {Name: "win-1"}, {Name: "x", Parent: "y"}, {Name: "y", Parent: "x"}}}
	if s := a.Speed("win-1", ""); s == nil || s.Bits != 1 {
		t.Errorf("to the controller: %+v", s)
	}
	if s := a.Speed("win-1", "linux-1"); s == nil || s.Bits != 2 {
		t.Errorf("between two: %+v", s)
	}
	if s := a.Speed("linux-1", "win-1"); s != nil {
		t.Errorf("nobody knows that one: %+v", s)
	}
	for name, want := range map[string]string{"win-1/wsl": "win-1", "win-1": "win-1", "gone": "gone"} {
		if got := a.Outermost(name); got != want {
			t.Errorf("%s is in %s, want %s", name, got, want)
		}
	}
	a.Outermost("x") // it ends
}
