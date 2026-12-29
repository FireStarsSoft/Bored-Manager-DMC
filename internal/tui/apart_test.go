package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// What stands in the list, and below it for the selected one, as a job without its caller goes on.
func TestApart(t *testing.T) {
	at := func(text string) time.Time {
		v, err := time.ParseInLocation("02/01/2006 15:04", text, time.FixedZone("", 7*3600))
		if err != nil {
			t.Fatal(err)
		}
		return v.UTC()
	}
	const cutOff, stop = "27/12/2026 09:50", "  dmc attach j152 connects again. dmc stop j152 ends it now."
	for name, c := range map[string]struct {
		change       func(j *view.Job)
		list, narrow string
		below        []string
	}{
		"cut off": {func(j *view.Job) {}, "Cut off at 09:50, suspends 10:20 ", "Cut off",
			[]string{"  Cut off at 09:50: nobody is connected to it. It is suspended at 10:20 if nobody comes back.", stop}},
		"over midnight": {func(j *view.Job) { j.Suspends = at("28/12/2026 00:20") }, "Cut off, suspends 00:20 tomorrow ", "Cut off",
			[]string{"  Cut off at 09:50: nobody is connected to it. It is suspended at 00:20 tomorrow if nobody comes back.", stop}},
		"it goes on": {func(j *view.Job) { j.Cut, j.Suspends = at("26/12/2026 23:50"), time.Time{} }, "Cut off at 23:50 on 26/12, runs on ", "Cut off",
			[]string{"  Cut off at 23:50 on 26/12: nobody is connected to it. It runs on to its end.", stop}},
		"suspended for good": {func(j *view.Job) { j.Suspended = at("27/12/2026 10:00") }, "Suspended since 10:00 ", "Suspended",
			[]string{"  Suspended since 10:00: nobody has been connected to it since 09:50. It keeps its seat, its RAM and its work.",
				"  dmc attach j152 connects again and it goes on. dmc stop j152 ends it now. Otherwise it waits without an end."}},
		"since when is not known": {func(j *view.Job) {
			j.Cut, j.Suspended, j.Ends = time.Time{}, at("27/12/2026 10:00"), at("27/12/2026 11:00")
		}, "Suspended, ends 11:00 ", "Suspended",
			[]string{"  Suspended since 10:00: nobody is connected to it. It keeps its seat, its RAM and its work.",
				"  dmc attach j152 connects again and it goes on. dmc stop j152 ends it now. Otherwise it ends at 11:00."}},
		"too hot":           {func(j *view.Job) { j.Overheated = true }, "Its machine is hot: stop its work", "Too hot", []string{stop}},
		"somebody is there": {func(j *view.Job) { j.Cut, j.Suspends, j.Command = time.Time{}, time.Time{}, true }, "API tests against the recorded t…", "1 h 05", nil},
	} {
		a := answer(t, "screen-held")
		j := &a.Running[find(a.Running, "j152")]
		if j.Cut != at(cutOff).Add(4*time.Second) {
			t.Fatal(j.Cut)
		}
		c.change(j)
		m := Model{Data: a, Got: here, Now: here, Focus: Running, Selected: "j152"}
		rows := strings.Split(m.Draw(120, 40).Text(), "\n")
		i := slices.IndexFunc(rows, func(r string) bool { return strings.HasPrefix(r, "> j152 ") })
		if i < 0 || !strings.Contains(rows[i], c.list) {
			t.Errorf("%s: %q, want %q", name, rows[i], c.list)
		}
		for _, want := range c.below {
			if n := slices.IndexFunc(rows, func(r string) bool { return strings.TrimRight(r, " ") == want }); n < i {
				t.Errorf("%s: no %q below it in\n%s", name, want, strings.Join(rows, "\n"))
			}
		}
		if all := strings.Join(rows, "\n"); c.below == nil && strings.Contains(all, "dmc attach") {
			t.Errorf("%s:\n%s", name, all)
		}
		rows = strings.Split(m.Draw(80, 40).Text(), "\n")
		if i := slices.IndexFunc(rows, func(r string) bool { return strings.HasPrefix(r, "> j152 ") }); i < 0 || !strings.HasSuffix(strings.TrimRight(rows[i], " "), c.narrow) {
			t.Errorf("%s: %q, want %q", name, rows[i], c.narrow)
		}
		// So wide that the list has room for the times, but not for the description.
		rows = strings.Split(m.Draw(119, 40).Text(), "\n")
		wide := c.list
		switch {
		case c.below == nil || j.Overheated:
			wide = c.narrow
		case name == "over midnight":
			wide = "Cut off at 09:50, suspends 00:20 tomorrow"
		}
		if i := slices.IndexFunc(rows, func(r string) bool { return strings.HasPrefix(r, "> j152 ") }); i < 0 || !strings.HasSuffix(strings.TrimRight(rows[i], " "), strings.TrimRight(wide, " ")) {
			t.Errorf("%s: %q, want %q", name, rows[i], wide)
		}
		m.Focus = Waiting // then it is not the one that is marked
		m.Away = errors.New("no answer")
		m.Draw(120, 40)
	}
}

// Its seat was given back, and it has not ended yet. The narrow list says that first, and the rest where there is room for it.
func TestApartAndClosing(t *testing.T) {
	for id, want := range map[string][3]string{
		"j151": {"Closing", "Closing, suspended", "Closing, suspended, ends 09:31 tomorrow"},
		"j152": {"Closing", "Closing, cut off", "Closing, cut off at 09:50, suspends 10:20"},
	} {
		a := answer(t, "screen-held")
		a.Running[find(a.Running, id)].Phase = view.PhaseClosing
		m := Model{Data: a, Got: here, Now: here, Focus: Running, Selected: id}
		for i, width := range []int{80, 90, 119} {
			rows := strings.Split(m.Draw(width, 40).Text(), "\n")
			i, want := slices.IndexFunc(rows, func(r string) bool { return strings.HasPrefix(r, "> "+id+" ") }), want[i]
			if i < 0 || !strings.HasSuffix(strings.TrimRight(rows[i], " "), "  "+want) {
				t.Errorf("%s, %d wide: %q, want %q", id, width, rows[max(i, 0)], want)
			}
		}
	}
}

// A small window has one row for the selected one. It says what becomes of the job, and not what the job is.
func TestApartInASmallWindow(t *testing.T) {
	for id, want := range map[string]string{
		"j151": "  Suspended, ends 09:31 tomorrow. dmc attach j151 connects again.",
		"j152": "  Cut off at 09:50, suspends 10:20. dmc attach j152 connects again.",
	} {
		last := 24
		if id == "j152" { // which has fewer rows, so there all of them have room
			last = 23
		}
		for height := 22; height <= last; height++ {
			m := Model{Data: answer(t, "screen-held"), Got: here, Now: here, Focus: Running, Selected: id}
			text := m.Draw(80, height).Text()
			if !slices.ContainsFunc(strings.Split(text, "\n"), func(r string) bool { return strings.TrimRight(r, " ") == want }) {
				t.Errorf("80 x %d: no %q in\n%s", height, want, text)
			}
		}
	}
}

// The page of a job whose caller is there says what would become of it without that, and how to end it.
func TestIfItIsCutOff(t *testing.T) {
	n := func(n int64) *int64 { return &n }
	box := []view.Part{{Kind: "unit", Name: "dmc-shop-j142"}, {Kind: "container", Name: "shop-j142-db"}}
	for name, c := range map[string]struct {
		held    *view.Held
		parts   []view.Part
		machine string
		want    string
	}{
		"usual":              {&view.Held{Suspend: n(1800), End: n(86400)}, box, "linux-1", "It runs on for 30 min, then it is suspended. It ends 24 hours after that if nobody comes back"},
		"other times":        {&view.Held{Suspend: n(5400), End: n(90)}, box, "linux-1", "It runs on for 90 min, then it is suspended. It ends 1 min after that if nobody comes back"},
		"at once":            {&view.Held{Suspend: n(0), End: n(86400)}, nil, "linux-1", "It is suspended at once. It ends 24 hours after that if nobody comes back"},
		"without an end":     {&view.Held{Suspend: n(1800)}, nil, "linux-1", "It runs on for 30 min, then it is suspended, and waits until somebody comes back"},
		"containers":         {&view.Held{Stays: true}, box, "linux-1", "It runs on to its end. It uses containers, so it is not suspended"},
		"in WSL":             {&view.Held{Stays: true}, box[:1], "win-1/wsl", "It runs on to its end. It works in WSL, so it is not suspended"},
		"nobody knows why":   {&view.Held{Stays: true}, box[:1], "linux-1", "It runs on to its end\n"},
		"never, containers":  {&view.Held{}, box, "linux-1", "It runs on to its end\n"}, // the settings are the reason, and not these
		"never, in WSL":      {&view.Held{}, box[:1], "win-1/wsl", "It runs on to its end\n"},
		"not of --there":     {nil, box, "linux-1", ""},
		"an agent before it": {nil, nil, "linux-1", ""},
	} {
		a := answer(t, "screen-runningjob")
		a.Job.Held, a.Job.Parts, a.Job.Machine = c.held, c.parts, c.machine
		m := Model{Page: Detail, Selected: "j142", Data: a, Detail: a, Got: here, Now: here}
		text := m.Draw(120, 40).Text()
		if c.want == "" {
			if strings.Contains(text, "If It Is Cut Off") || strings.Contains(text, "To End It") {
				t.Errorf("%s:\n%s", name, text)
			}
			continue
		}
		at := -1
		for _, row := range []string{"\nAsked From        win-1", "\nIf It Is Cut Off  " + c.want, "\nChosen Because    linux-1 fits", "\nTo End It         dmc stop j142\n"} {
			i := strings.Index(text, row)
			if i <= at {
				t.Errorf("%s: %q is missing, or at another place, in\n%s", name, row, text)
			}
			at = i
		}
		narrow := strings.Join(strings.Fields(m.Draw(80, 60).Text()), " ")
		if !strings.Contains(narrow, strings.TrimSpace(c.want)) {
			t.Errorf("%s, 80 wide:\n%s", name, narrow)
		}
		a.Job.Cut = a.Made // without its caller this is said above, with the times
		if text := m.Draw(120, 40).Text(); strings.Contains(text, "If It Is Cut Off") || strings.Contains(text, "To End It") {
			t.Errorf("%s, cut off:\n%s", name, text)
		}
	}
}
