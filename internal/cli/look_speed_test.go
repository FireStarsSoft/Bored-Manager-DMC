package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

func TestTheSpeedsOfDmcMachines(t *testing.T) {
	_, a := example(t, "job.json")
	before := machinesText(a, 0)
	if strings.Contains(before, "Mbit/s") {
		t.Errorf("the controller says no speeds:\n%s", before)
	}
	at := func(ago time.Duration) time.Time { return a.Made.Add(-ago) }
	a.Speeds = []view.Speed{
		{From: "pc", Bits: 236e6, Back: 948e6, At: at(12 * time.Minute)},
		{From: "linux-builder", Bits: 938e6, Back: 941e6, At: at(3*time.Hour + 20*time.Minute), Job: "j9"},
		{From: "win-2", Why: "its agent is 0.3.1"},
		{From: "pc", To: "linux-builder", Bits: 217e6, Back: 2350e6, At: at(12 * time.Minute), Job: "j231"},
		{From: "pc", To: "win-2", Bits: 173e6, At: at(5 * time.Hour), Job: "j228", Why: "the line stood still"},
		{From: "win-2", To: "linux-builder", Why: "not measured for 24 hours"},
	}
	const want = `From           To             Mbit/s  Back  Measured
pc             controller     240     950   12 min ago
linux-builder  controller     940     940   3 h ago
win-2          controller     -       -     not known: its agent is 0.3.1
pc             linux-builder  220     2400  12 min ago, before j231
pc             win-2          170     -     5 h ago, last try failed
win-2          linux-builder  -       -     not known: not measured for 24 hours

`
	for _, width := range []int{0, 80, 120} {
		if got := machinesText(a, width); !strings.Contains(got, "\n\n"+want+"Runner ") {
			t.Errorf("width %d: got\n%s\nwant\n%s", width, got, want)
		}
	}
	if got := strings.Replace(machinesText(a, 0), want, "", 1); got != before {
		t.Errorf("the rest has changed:\n%s", got)
	}
	if got := overview(a, 0); strings.Contains(got, "Mbit/s") {
		t.Errorf("dmc queue has them too:\n%s", got)
	}
	a.Speeds[0].From, a.Speeds[2].Why, a.Speeds[3].Job = "d\x1b[2J\u202e", "\x1b[31mx", "j\x1b[2J" // from a controller that was taken over
	for _, width := range []int{0, 80} {
		if got := machinesText(a, width); strings.ContainsAny(got, "\x1b\u202e") {
			t.Errorf("%q", got)
		}
	}
	a.Speeds = []view.Speed{}
	if got := machinesText(a, 0); got != before {
		t.Errorf("a table without a row:\n%s", got)
	}
}

func TestTheSpeedOfDmcJob(t *testing.T) {
	_, a := example(t, "screen-runningjob.json")
	const want = "\nSpeed             win-1 to linux-1 220 Mbit/s, back 930, measured 14 min ago\n"
	for _, width := range []int{0, 80, 120} {
		if got := jobText(a, width); !strings.Contains(got, want) {
			t.Errorf("width %d:\n%s", width, got)
		}
	}
}
