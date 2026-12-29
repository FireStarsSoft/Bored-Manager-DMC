package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

func TestTheSpeedOfAMachine(t *testing.T) {
	const unknown = "                  ↑? ↓?           Mbit/s  /▒"
	for _, c := range []struct {
		name   string
		change func(*Model)
		want   []string
	}{
		{"as it is", nil, []string{"                  ↑240 ↓950       Mbit/s  /▒", "                  ↑940 ↓940       Mbit/s  /▒"}},
		{"four digits", func(m *Model) { m.Data.Speeds[0].Bits, m.Data.Speeds[0].Back = 2350e6, 9400e6 }, []string{"                  ↑2400 ↓9400     Mbit/s  /▒"}},
		{"five digits", func(m *Model) { m.Data.Speeds[0].Bits, m.Data.Speeds[0].Back = 99e9, 99e9 }, []string{"                  ↑99000 ↓99000   Mbit/s  /▒"}},
		{"slow", func(m *Model) { m.Data.Speeds[0].Bits = 2340000 }, []string{"                  ↑2.3 ↓950       Mbit/s  /▒"}},
		{"one way", func(m *Model) { m.Data.Speeds[0].Back = 0 }, []string{"                  ↑240 ↓?         Mbit/s  /▒"}},
		{"five hours", func(m *Model) { m.Data.Speeds[0].At = m.Data.Made.Add(-5 * time.Hour) }, []string{"↑240 ↓950", "!!↑?"}},
		{"more", func(m *Model) { m.Data.Speeds[0].At = m.Data.Made.Add(-5*time.Hour - time.Second) }, []string{unknown, "!!↑240", "↑940"}},
		{"not known", func(m *Model) { m.Data.Speeds[0] = view.Speed{From: "win-1", Why: "its agent is 0.3.1"} }, []string{unknown, "↑940"}},
		{"not named", func(m *Model) { m.Data.Speeds = m.Data.Speeds[1:] }, []string{unknown, "↑940"}},
		{"none at all", func(m *Model) { m.Data.Speeds = []view.Speed{} }, []string{unknown, "!!↑940"}},
		{"an older controller", func(m *Model) { m.Data.Speeds = nil }, []string{"!!↓", "!!Mbit/s"}},
		{"away", func(m *Model) { m.Away = errors.New("cut") }, []string{unknown, "!!↑240", "!!↑940"}},
	} {
		m := drawings[0].model(t)
		if c.change != nil {
			c.change(&m)
		}
		// Without the keys, which have such arrows too.
		text := m.Draw(120, 30).Text()
		says(t, c.name, text[:strings.Index(text, "Running ─")], c.want...)
	}
	// The one inside another and the one of the controller have none, and nothing stands in for it.
	text := drawings[0].model(t).Draw(120, 30).Text()
	if n := strings.Count(text, "Mbit/s"); n != 2 {
		t.Errorf("%d machines have a speed:\n%s", n, text)
	}
}

func TestTheSpeedOfAJob(t *testing.T) {
	const name = "Speed             "
	for _, c := range []struct {
		name   string
		change func(*view.Answer)
		want   []string
	}{
		{"as it is", nil, []string{name + "win-1 to linux-1 220 Mbit/s, back 930, measured 14 min ago\n"}},
		{"a later try failed", func(a *view.Answer) { a.Speeds[2].Why = "x" }, []string{", measured 14 min ago, last try failed\n"}},
		{"not known", func(a *view.Answer) {
			a.Speeds[2] = view.Speed{From: "win-1", To: "linux-1", Why: "its dmc is too old"}
		}, []string{name + "win-1 to linux-1 not known: its dmc is too old\n"}},
		{"never measured", func(a *view.Answer) { a.Speeds = a.Speeds[:2] }, []string{name + "win-1 to linux-1 not measured\n"}},
		{"the same computer", func(a *view.Answer) { a.Job.From, a.Job.Machine = "win-1", "win-1/wsl" }, []string{name + "the same computer\n"}},
		{"to the inside of another", func(a *view.Answer) {
			a.Job.From, a.Job.Machine = "linux-1", "win-1/wsl"
			a.Speeds[2].From, a.Speeds[2].To = "linux-1", "win-1"
		}, []string{name + "linux-1 to win-1 220 Mbit/s"}},
		{"from the inside of another", func(a *view.Answer) { a.Job.From, a.Speeds[2].From = "win-1/wsl", "win-1/wsl" }, []string{name + "win-1/wsl to linux-1 220 Mbit/s"}},
		{"typed on a computer that is not configured", func(a *view.Answer) { a.Job.From, a.Speeds[2].From = "book", "book" }, []string{name + "book to linux-1 220 Mbit/s"}},
		{"over", func(a *view.Answer) { a.Job.Phase = view.PhaseEnded }, []string{"!!Speed"}},
		{"it waits", func(a *view.Answer) { a.Job.Phase, a.Job.Machine = view.PhaseQueued, "" }, []string{"!!Speed"}},
		{"an older controller", func(a *view.Answer) { a.Speeds = nil }, []string{"!!Speed"}},
	} {
		m := drawings[3].model(t)
		if c.change != nil {
			c.change(m.Detail)
		}
		says(t, c.name, m.Draw(120, 40).Text(), c.want...)
	}
}
