package tui

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// right checks what holds for every picture.
func right(t *testing.T, name string, s Screen, width, height int) {
	t.Helper()
	if len(s) != height {
		t.Fatalf("%s: %d rows, want %d", name, len(s), height)
	}
	for i, r := range s {
		if n := cells(r); n != width {
			t.Fatalf("%s: row %d has %d cells, want %d: %q", name, i+1, n, width, (Screen{r}).Text())
		}
		for _, p := range r {
			if view.Clean(p.Text, longest) != p.Text {
				t.Fatalf("%s: row %d has %q", name, i+1, p.Text)
			}
		}
	}
}

const evil = "\x1b[2J\x1b]0;own\a\r\n\u202egnp.exe\u0301\u0301 日本語の長い名前 \U0001f680\U0001f680 \xff\x00\u009b31m"

// hostile has text that would break a screen in every place where text comes from somewhere else, and numbers without sense.
func hostile(t testing.TB) *view.Answer {
	a := answer(t, "job")
	long := strings.Repeat(evil, 20)
	free := int64(-5 << 30)
	a.Controller.Trouble = long
	a.Speeds = []view.Speed{{From: "win-1", Bits: 1 << 62, Back: 1 << 62, At: a.Made}, {From: "linux-1", Bits: -1, Why: long}, {From: long, To: long, Why: long}}
	for i := range a.Machines {
		m := &a.Machines[i]
		m.Open, m.Refused = false, long
		m.Agent, m.Update, m.Outdated = long, long, i%2 == 0
		m.Closed = &view.Block{Kind: "trouble", Machine: m.Name, Why: long}
		m.Free, m.Held.CPU, m.Outside.Mem = view.Level{CPU: -1 << 50, Mem: -1}, 1<<50, -7
	}
	a.Machines[2].Open, a.Machines[2].Total = true, view.Level{}
	for i := range a.Runners {
		a.Runners[i].Name = long
	}
	for i := range a.Strays {
		a.Strays[i].Name = long
	}
	jobs := []*view.Job{a.Job}
	for i := range a.Running {
		jobs = append(jobs, &a.Running[i])
	}
	for i := range a.Waiting {
		jobs = append(jobs, &a.Waiting[i])
	}
	for _, j := range jobs {
		j.Name, j.Project, j.Description, j.Reason, j.From, j.Why, j.Runner = long, long, long, long, long, long, long
		j.Notices, j.Need, j.Only = []string{long}, []string{long, "linux"}, long
		j.Asked = view.Amount{CPU: 1 << 60, Mem: 1 << 62}
		j.Ran, j.Waited, j.Position, j.OOM = 1<<32, -4, 1000, 1
		j.Parts = []view.Part{{Kind: long, Name: long, Limit: &j.Asked, LimitBy: long}, {Name: "x", Limit: &view.Amount{}}}
		j.Moments = []view.Moment{{What: long, Text: long}, {What: "queued"}, {What: "granted"}}
		j.Cut, j.Suspends = time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC), time.Date(1, 1, 1, 0, 0, 1, 0, time.UTC)
		if j.ID == "j142" {
			j.Suspended, j.Ends = j.Suspends, j.Cut
		}
		j.HoldsUp = []view.HeldUp{{ID: long, Name: long, Runner: long}}
		for i := range j.Choices {
			j.Choices[i].Runner = long
			j.Choices[i].Blocks = []view.Block{{Kind: long, Machine: a.Machines[0].Name, Why: long}, {Kind: "full", Free: &free, Why: long}}
		}
	}
	return a
}

// crowded has more machines than rows.
func crowded(t testing.TB) *view.Answer {
	a := answer(t, "screen-busy")
	for i := range 20 {
		m := a.Machines[2]
		m.Name = fmt.Sprintf("linux-%d", i+2)
		a.Machines = append(a.Machines, m)
	}
	return a
}

var pairs = flag.Bool("pairs", false, "draw every width with every height, which takes minutes")

// Every width from 80 to 240 and every height from 20 to 60; with -pairs each of one with each of the other.
func TestEveryRowHasTheWidth(t *testing.T) {
	models := map[string]Model{"empty": {}, "nobody yet": {Away: errors.New(evil), Now: here, Next: here.Add(3 * time.Second)}}
	for _, d := range drawings {
		models[d.name] = d.model(t)
	}
	for i, a := range []*view.Answer{hostile(t), crowded(t), answer(t, "closed")} {
		for _, id := range []string{"j143", "j142"} {
			for _, p := range []Page{Overview, Detail, Help} {
				m := Model{Page: p, Focus: Waiting, Selected: id, Got: here, Now: here, Data: a, Detail: a}
				models[fmt.Sprintf("%d %s page %d", i, id, p)] = m
				if i == 0 {
					m.Away, m.Missing, m.Detail = errors.New(evil), errors.New(evil), nil
					models[fmt.Sprintf("away %s page %d", id, p)] = m
				}
			}
		}
	}
	for name, m := range models {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for w := 80; w <= 240; w++ {
				for h := 20; h <= 60; h++ {
					if (w+h)%9 != 0 && !*pairs {
						continue
					}
					s := m.Draw(w, h)
					right(t, fmt.Sprintf("%d x %d", w, h), s, w, h)
					if last := (Screen{s[h-1]}).Text(); !strings.Contains(last, "q Quit") || strings.Contains(last, "…") {
						t.Fatalf("%d x %d: the keys are cut: %q", w, h, last)
					}
				}
			}
		})
	}
}

// Smaller windows get a sentence. Nothing is so small that it breaks.
func TestSmallWindow(t *testing.T) {
	m := drawings[0].model(t)
	for w := range 80 {
		for h := range 25 {
			right(t, fmt.Sprintf("%d x %d", w, h), m.fit(w, h).Draw(w, h), w, h)
		}
	}
	for _, size := range [][2]int{{79, 30}, {120, 19}} {
		if text := m.Draw(size[0], size[1]).Text(); !strings.Contains(text, fmt.Sprintf("has %d x %d", size[0], size[1])) || !strings.Contains(text, "needs 80 x 20") {
			t.Errorf("%v: %s", size, text)
		}
	}
}

// The mark is on the job, and the job is in sight, wherever it stands in its list and however small the window is.
func TestTheSelectedJobIsInSight(t *testing.T) {
	for _, d := range []string{"screen-main", "screen-busy", "screen-held"} {
		a := answer(t, d)
		for l, list := range [][]view.Job{a.Running, a.Waiting} {
			for _, j := range list {
				for h := 20; h <= 60; h++ {
					m := Model{Data: a, Got: here, Now: here, Focus: List(l), Selected: j.ID}
					marked := 0
					for _, r := range m.Draw(80, h) {
						text := (Screen{r}).Text()
						if strings.HasPrefix(text, ">") {
							marked++
							if !strings.Contains(text, " "+j.ID+" ") || !r[0].Back && !r[1].Back {
								t.Errorf("%s, height %d: the mark of %s is on %q", d, h, j.ID, text)
							}
						}
					}
					if marked != 1 {
						t.Errorf("%s, height %d: %s has %d marks", d, h, j.ID, marked)
					}
				}
			}
		}
	}
}

// What a small window leaves out, in this order. All machines stay as long as there is one job of each list beside them.
func TestSmallerWindows(t *testing.T) {
	m := drawings[0].model(t)
	has := func(h int, what string) bool { return strings.Contains(m.Draw(120, h).Text(), what) }
	for _, c := range []struct {
		what  string
		least int
	}{{"quiet_turing", 30}, {"  Drives  win-1", 25}, {"Not on win-1/wsl", 24}, {"All release gates", 23}, {"58 °C", 20}, {"asset-bake", 20}} {
		for h := 20; h <= 40; h++ {
			if got := has(h, c.what); got != (h >= c.least) {
				t.Errorf("%q at height %d: %v, want from %d on", c.what, h, got, c.least)
			}
		}
	}
	m.Data = crowded(t)
	if !has(30, "\nMachines, 1 to 10 of 24, PgDn for more ─") {
		t.Errorf("machines are left out without a word:\n%s", m.Draw(120, 30).Text())
	}
}

// says checks that a picture has some texts and does not have others, which begin with "!".
func says(t *testing.T, name, text string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		not := strings.HasPrefix(w, "!!")
		if strings.Contains(text, strings.TrimPrefix(w, "!!")) == not {
			t.Errorf("%s: %q\n%s", name, w, text)
		}
	}
}

func TestAway(t *testing.T) {
	m := Model{Now: here}
	says(t, "nothing yet", m.Draw(120, 30).Text(), "Asking the controller.", "q Quit", "!!Resource")
	m = m.hear(news{err: errors.New("lab-1: permission denied")}, here)
	m.Next = here.Add(900 * time.Millisecond)
	says(t, "no answer at all", m.Draw(120, 30).Text(), "The controller has not answered yet. The next try is in 1 second.", "No answer", "lab-1: permission denied")
	m = m.hear(news{data: answer(t, "job")}, here)
	says(t, "an answer", m.Draw(120, 30).Text(), "!!No answer", "j140", "9.3 of 16")
	m = m.hear(news{err: errors.New("cut")}, here)
	m.Now = here.Add(26 * time.Hour)
	says(t, "a day later", m.Draw(120, 30).Text(), "has not answered since 27/12 10:02", "The next try is now.", "28/12 12:02:15 +07", "3 jobs at 27/12 10:02", "!!9.3 of 16", "Unknown")
	m, _ = press(m, 80, 30, KeyTab)
	says(t, "narrow", m.Draw(80, 30).Text(), "No answer", "Next List", "!!Details", "!!Refresh")
	m.Page = Detail
	m.Selected = "j142"
	says(t, "a job", m.Draw(120, 30).Text(), "has not answered since", "Holds 16 threads", "Unknown: nothing new has come from linux-1.")
}

// ended is an error after which the source does not try again.
type ended struct{ error }

func (ended) Final() bool { return true }

func TestWhyThereIsNoAnswer(t *testing.T) {
	m := Model{Now: here}.hear(news{err: ended{errors.New("this dmc is too old: update it")}}, here)
	says(t, "refused at once", m.Draw(120, 30).Text(), "The controller refuses this screen. Start the screen again.", "\nthis dmc is too old: update it", "!!next try", "!!answered yet")

	m = start(t, "job").hear(news{err: errors.New("ssh: no route\nto lab-1 " + strings.Repeat("x", 200))}, here)
	for _, p := range []Page{Overview, Detail} {
		m.Page = p
		text := m.Draw(120, 40).Text()
		says(t, "cut", text, "has not answered since 10:02:15", "The next try is now.", "\nssh: no route")
		if n := strings.Count(text, "xxx\n") + strings.Count(text, "x…"); n != 1 {
			t.Errorf("page %d: the reason does not have one row:\n%s", p, text)
		}
	}
	m = m.hear(news{err: ended{errors.New("this dmc is too old: update it")}}, here)
	for _, p := range []Page{Overview, Detail} {
		m.Page = p
		says(t, "refused later", m.Draw(120, 40).Text(), "has not answered since 10:02:15", "Start the screen again.", "\nthis dmc is too old: update it", "!!next try", "!!connect again by themselves")
	}
}

func TestStatesOfMachines(t *testing.T) {
	a := answer(t, "job")
	made := a.Made
	disk := int64(9 << 30)
	base := view.Machine{Name: "linux-1", Agent: "0.1.0", Read: made.Add(-2 * time.Second), TempC: 91.4, MaxTempC: 80, Disk: &disk, MinDisk: 15 << 30}
	for _, c := range []struct {
		name   string
		b      view.Block
		change func(*view.Machine)
		want   []string
		reason string
	}{
		{"never read", view.Block{Kind: "silent"}, func(v *view.Machine) { v.Read = time.Time{} }, []string{"No report yet"}, ""},
		{"never read, in trouble", view.Block{Kind: "trouble", Why: "linux-1: no Docker"}, func(v *view.Machine) { v.Read = time.Time{} }, []string{"Closed", "no Docker"}, "no Docker"},
		{"never read, and the one around it rests", view.Block{Kind: "resting", Machine: "win-1", Ends: made.Add(time.Minute)}, func(v *view.Machine) { v.Read = time.Time{} }, []string{"No report yet"}, ""},
		{"in trouble for long", view.Block{Kind: "trouble", Why: "linux-1: no Docker"}, func(v *view.Machine) { v.Read = made.Add(-3 * time.Hour) }, []string{"Closed: no Docker", "Numbers of 07:02:15"}, "no Docker"},
		{"old, and the one around it is not", view.Block{Kind: "hot", Machine: "win-1"}, func(v *view.Machine) { v.Read = made.Add(-16 * time.Second) }, []string{"Closed with win-1", "Numbers of 10:01:59"}, ""},
		{"silent", view.Block{Kind: "silent"}, func(v *view.Machine) { v.Read = made.Add(-70 * time.Second) }, []string{"Closed: silent 1 min", "Numbers of 10:01:05"}, ""},
		{"lost", view.Block{Kind: "silent"}, func(v *view.Machine) { v.Read, v.Lost = made.Add(-70*time.Second), true }, []string{"Closed: lost 1 min", "Numbers of 10:01:05"}, ""},
		{"lost with an old controller", view.Block{Kind: "silent"}, func(v *view.Machine) { v.Read, v.Agent = made.Add(-70*time.Second), "" }, []string{"Closed: lost 1 min", "Numbers of 10:01:05"}, ""},
		{"silent since yesterday", view.Block{Kind: "silent"}, func(v *view.Machine) { v.Read = made.Add(-26 * time.Hour) }, []string{"Silent 26 h 00", "As of 26/12 08:02"}, ""},
		{"refused", view.Block{Kind: "silent"}, func(v *view.Machine) { v.Read, v.Refused = made.Add(-70*time.Second), "below zero" },
			[]string{"Closed: silent 1 min", "Report refused", "Numbers of 10:01:05"}, "report refused: below zero"},
		{"paused", view.Block{Kind: "paused"}, nil, []string{"Paused", "Until dmc resume"}, ""},
		{"paused for a time", view.Block{Kind: "paused", Ends: made.Add(time.Hour)}, nil, []string{"Paused", "Until 11:02"}, ""},
		{"untested", view.Block{Kind: "untested", Why: "linux-1 is not tested yet: dmc agent add linux-1"}, nil, []string{"Not tested yet"}, ""},
		{"resting", view.Block{Kind: "resting", Ends: made.Add(40 * time.Second)}, nil, []string{"Opens in 40 s"}, ""},
		{"disk", view.Block{Kind: "disk", Why: "full"}, nil, []string{"Closed: disk is full", "9 of 15 GiB free"}, "full"},
		{"disk, by its name", view.Block{Kind: "disk", Why: "linux-1 has 9.0 GiB of free disk, less than 15.0 GiB"}, nil, []string{"Closed: disk is full", "9 of 15 GiB free"}, "has 9.0 GiB of free disk, less than 15.0 GiB"},
		{"hot", view.Block{Kind: "hot"}, nil, []string{"Closed: 91 °C", "Limit 80"}, ""},
		{"no temperature", view.Block{Kind: "no-temperature"}, nil, []string{"Closed", "Temperature unknown"}, ""},
		{"off", view.Block{Kind: "off"}, nil, []string{"Closed: not running"}, ""},
		{"trouble", view.Block{Kind: "trouble", Why: "its agent needs an update"}, nil, []string{"Closed", "its agent needs an update"}, "its agent needs an update"},
		{"a new word", view.Block{Kind: "flooded", Why: "water"}, nil, []string{"Closed", "water"}, "water"},
		{"by the one around it", view.Block{Kind: "hot", Machine: "win-1"}, nil, []string{"Closed with win-1"}, ""},
	} {
		v := base
		if c.b.Machine == "" {
			c.b.Machine = v.Name
		}
		v.Closed = &c.b
		if c.change != nil {
			c.change(&v)
		}
		for narrow, most := range map[bool]int{true: 15, false: 20} {
			lines, _ := Model{Data: a}.state(&v, narrow)
			for _, l := range lines {
				if view.Cells(l.Text) > most && (c.reason == "" || !strings.HasSuffix(l.Text, c.reason)) {
					t.Errorf("%s, narrow %v: %q does not fit", c.name, narrow, l.Text)
				}
			}
		}
		lines, reason := Model{Data: a}.state(&v, false)
		var got []string
		for _, l := range lines {
			got = append(got, l.Text)
		}
		if !slices.Equal(got, c.want) || reason != c.reason {
			t.Errorf("%s: %q, %q; want %q, %q", c.name, got, reason, c.want, c.reason)
		}
	}
	// A reason that is too long for the column has a row of its own.
	a.Machines[2].Open, a.Machines[2].Closed = false, &view.Block{Kind: "trouble", Machine: "linux-1", Why: "its agent needs an update"}
	says(t, "a long reason", Model{Data: a, Got: here, Now: here}.Draw(120, 40).Text(), "linux-1: its agent needs an update")
	a.Machines[2].Read = time.Time{}
	says(t, "trouble before the first reading", Model{Data: a, Got: here, Now: here}.Draw(200, 40).Text(), "its agent needs an update", "!!linux-1 has not reported", "!!No report yet")
	a.Machines[2].Closed.Kind, a.Machines[2].Paused = "silent", true
	says(t, "silent and paused", Model{Data: a, Got: here, Now: here}.Draw(200, 40).Text(), "No report yet", "linux-1: paused too, until dmc resume")
	a.Machines[2].PausedUntil = made.Add(time.Hour)
	says(t, "paused for a time", Model{Data: a, Got: here, Now: here}.Draw(120, 40).Text(), "linux-1: paused too, until 11:02")
	a.Machines[2].Closed.Kind, a.Machines[2].Untested = "untested", true
	says(t, "untested and paused", Model{Data: a, Got: here, Now: here}.Draw(120, 40).Text(), "linux-1: not tested yet: dmc agent add linux-1", "linux-1: paused too, until 11:02")
	a.Machines[2].Closed.Kind, a.Machines[2].Untested = "paused", false
	says(t, "only paused", Model{Data: a, Got: here, Now: here}.Draw(120, 40).Text(), "!!paused too", "!!not tested")
	a.Machines[2].Closed, a.Machines[2].Paused = &view.Block{Kind: "disk", Machine: "linux-1", Why: "linux-1 has 3.0 GiB of free disk, less than 20.0 GiB"}, false
	a.Machines[2].Read = made
	says(t, "a full disk", Model{Data: a, Got: here, Now: here}.Draw(120, 40).Text(), "  linux-1: has 3.0 GiB of free disk, less than 20.0 GiB\n")
	says(t, "a full disk on its page", Model{Data: a, Got: here, Now: here, Page: Machine, Machine: "linux-1"}.Draw(120, 40).Text(), "\nHas 3.0 GiB of free disk, less than 20.0 GiB\n", "!!Linux-1")
	a.Controller.Trouble = "less than 200 MB are free"
	says(t, "trouble of the controller", Model{Data: a, Got: here, Now: here}.Draw(80, 24).Text(), "The controller has a problem: less than 200 MB are free")
}

// The agents that are older have one row below the machines, in the tones of the other rows there, and their machines look as before.
func TestAnAgentToUpdate(t *testing.T) {
	a := answer(t, "job")
	m := Model{Data: a, Got: here, Now: here}
	before := m.Draw(120, 40).Text()
	says(t, "none", before, "!!to update")
	a.Machines[2].Update = "0.4.0"
	for _, width := range []int{80, 120} {
		says(t, fmt.Sprint(width), m.Draw(width, 40).Text(), "\n  Agents to update to 0.4.0: linux-1 (0.1.0)\n")
	}
	s := m.Draw(120, 40)
	if got := tone(t, s, "linux-1 (0.1.0)"); got != Dim {
		t.Errorf("tone %d", got)
	}
	for _, row := range strings.Split(strings.TrimSpace(before), "\n")[1:8] {
		says(t, "the table", s.Text(), row)
	}
	a.Machines[3].Update = "0.4.0"
	says(t, "two", m.Draw(80, 40).Text(), "\n  Agents to update to 0.4.0: linux-1 (0.1.0), lab-1 (0.1.0)\n")
	m.Away = errors.New("cut")
	says(t, "nobody knows", m.Draw(120, 40).Text(), "!!to update")
}

// An agent may stay older for weeks. So its row takes only room that is free: nothing else leaves the screen or moves up for it.
func TestAnAgentToUpdateTakesNoRoom(t *testing.T) {
	for _, d := range drawings {
		if d.page != Overview {
			continue
		}
		for _, width := range []int{80, 120} {
			shown := 0
			for h := 20; h <= 60; h++ {
				m := d.model(t)
				for i := range m.Data.Machines { // one of the scenes has such an agent already
					m.Data.Machines[i].Update = ""
				}
				before := strings.Split(m.Draw(width, h).Text(), "\n")
				for i := range m.Data.Machines {
					if v := &m.Data.Machines[i]; v.Parent == "" {
						v.Agent, v.Update = "0.3.1", "0.4.0"
					}
				}
				after := strings.Split(m.Draw(width, h).Text(), "\n")
				if at := slices.IndexFunc(after, func(r string) bool { return strings.HasPrefix(r, "  Agents to update") }); at >= 0 {
					shown++
					after = slices.Delete(after, at, at+1)
					keys := slices.IndexFunc(after, func(r string) bool { return strings.Contains(r, "q Quit") })
					after = slices.Insert(after, keys, "")
				}
				if !slices.Equal(after, before) {
					t.Errorf("%s, %d x %d: more than its own row has changed:\n%s\nwithout it:\n%s", d.name, width, h, strings.Join(after, "\n"), strings.Join(before, "\n"))
					break
				}
			}
			if (shown > 0) != (d.name != "down") {
				t.Errorf("%s, width %d: shown at %d heights", d.name, width, shown)
			}
		}
	}

	m := drawings[1].model(t)
	m.Data.Machines[2].Update = "0.4.0"
	says(t, "other load", m.Draw(80, 30).Text(), "Without a Seat", "shop-stack 14")
	m.Data.Machines[0].Open, m.Data.Machines[0].Closed = false, &view.Block{Kind: "trouble", Machine: "win-1", Why: "win-1: Docker does not answer since the last start"}
	says(t, "a closed machine", m.Draw(80, 26).Text(), "\n  win-1: Docker does not answer since the last start\n")
}

// A machine that is closed because its agent is too old says so once, and with the version that it needs.
func TestAnAgentThatIsTooOld(t *testing.T) {
	a := answer(t, "job")
	v := &a.Machines[2]
	v.Update, v.Outdated, v.Open = "0.4.0", true, false
	v.Closed = &view.Block{Kind: "trouble", Machine: "linux-1", Why: "linux-1: its agent needs an update"}
	m := Model{Data: a, Got: here, Now: here}
	for _, width := range []int{80, 120} {
		says(t, fmt.Sprint(width), m.Draw(width, 40).Text(), "\n  linux-1: its agent is 0.1.0, needs 0.4.0\n", "!!linux-1: its agent needs an update", "!!Agents to update")
	}
	v.Closed.Why = "linux-1: Docker does not answer"
	says(t, "another reason", m.Draw(120, 40).Text(), "\n  linux-1: Docker does not answer\n", "\n  linux-1: its agent is 0.1.0, needs 0.4.0\n")
	m.Away = errors.New("cut")
	says(t, "nobody knows", m.Draw(120, 40).Text(), "!!its agent is")
}

func TestJobsInTheLists(t *testing.T) {
	a := answer(t, "job")
	draw := func(width int) string { return Model{Data: a, Got: here, Now: here}.Draw(width, 40).Text() }
	a.Running[0].Phase, a.Running[1].Phase, a.Running[2].Command = view.PhaseGranted, view.PhaseClosing, false
	says(t, "phases", draw(120), "Not started", "Closing", "No command is with it: Checkout…", "!!Its command is gone")
	a.Running[2].Overheated = true
	says(t, "hot", draw(120), "Its machine is hot: stop its work ", "!!No command is with it")
	says(t, "hot and narrow", draw(80), "Too hot")
	a.Machines[2].Free.Mem = -3 << 29
	says(t, "overdrawn", draw(120), "-1.5")
	a.Machines[2].Read = a.Made.Add(-16 * time.Second)
	says(t, "old numbers", draw(120), "!!9.3 of 16")
	a.Machines[2].Read = a.Made.Add(-15 * time.Second)
	says(t, "numbers that are not old yet", draw(120), "9.3 of 16")
	a.Strays = append(a.Strays, view.Stray{Machine: "win-1/wsl", Name: "backup"})
	says(t, "strays", draw(120), "quiet_turing 1; win-1/wsl: backup\n", "18 containers and 1 service, counted as other load")
	a.Strays = nil
	says(t, "no strays", draw(120), "─ Nothing\n", "are listed here.\n")
	a.Waiting = nil
	says(t, "nobody waits", draw(120), "No job waits.", "!!To run a job")
	a.Running = nil
	says(t, "no job", draw(80), "No job holds a seat.", "To run a job", `main branch" \`, "Select", "!!Next List")
}

func TestTheRestOfTheDetails(t *testing.T) {
	a := answer(t, "job")
	draw := func(j *view.Job, width, height int) string {
		b := *a
		b.Job = j
		return Model{Page: Detail, Selected: j.ID, Data: a, Detail: &b, Got: here, Now: here}.Draw(width, height).Text()
	}
	says(t, "while the rest is on its way", Model{Page: Detail, Selected: "j143", Data: a, Got: here, Now: here}.Draw(120, 40).Text(), "j143 preflight", "Asking for the rest.", "!!Earlier Runs")
	says(t, "unknown", Model{Page: Detail, Selected: "j9", Data: a, Got: here, Now: here}.Draw(120, 40).Text(), "Asking for j9.")
	says(t, "no details", Model{Page: Detail, Selected: "j9", Data: a, Got: here, Now: here, Missing: errors.New("no job j9")}.Draw(120, 40).Text(), "No details of j9: no job j9")

	parked := a.Waiting[1]
	says(t, "parked", draw(&parked, 120, 40), "Parked, asked 41 min ago, second of 3", "Parked: nobody waits for it, kept until 09:22 tomorrow.", "No command waits there now", "!!Why Not Now")
	soak := a.Waiting[2]
	says(t, "a job behind another", draw(&soak, 120, 40), "Starts on wsl when j140 or j141 ends.", "Fits now, but would delay j143", "in win-1", "After j140 or j141 ends", "third of 3")
	soak.Need, soak.Only, soak.Position = []string{"kvm", "docker", "linux"}, "linux-1", 4
	says(t, "needs", draw(&soak, 120, 40), "4 threads, 8 GiB of RAM, a Linux machine with kvm and docker, only on linux-1", "number 4 of 4")

	lent := *answer(t, "screen-runningjob").Job
	lent.Command, lent.Sign = false, time.Time{}
	says(t, "work without a command", draw(&lent, 120, 40), "Asked From        win-1. No command is with it\n", "Checkout smoke test", "There is no time limit.")
	lent.Command = true
	says(t, "a step", draw(&lent, 120, 40), "win-1. A command works in it\n")
	lent.Phase = view.PhaseGranted
	says(t, "not started", draw(&lent, 120, 40), "Holds 16 threads and 12 GiB of RAM.", "It is given back when no command and no work is seen for 15 min.", "!!no time limit")
	lent.Phase, lent.Moments = view.PhaseClosing, append(lent.Moments, view.Moment{Time: a.Made, What: view.PhaseClosing})
	says(t, "given back", draw(&lent, 120, 40), "Its seat was given back.", "Its seat was given back, some of its work goes on", "!!Its command")
	zero := int64(0)
	lent.Exit = &zero
	says(t, "the command has ended", draw(&lent, 120, 40), "Its command has reported the end.", "Its command ended, some of its work goes on", "!!given back")

	old := Model{Page: Detail, Selected: "j142", Data: answer(t, "job"), Detail: answer(t, "screen-runningjob"), Got: here, Now: here}
	old.Data.Made, old.Missing = a.Made.Add(2*time.Hour), errors.New("cannot read the history: disk error")
	says(t, "details that are not new any more", old.Draw(120, 40).Text(), "12:02:15 +07", "No newer details since 10:02:15: cannot read the history: disk error", "Running on linux-1 for 14 min")

	placed := *answer(t, "job")
	at := func(machine, name, kind string) string {
		j := *answer(t, "screen-runningjob").Job
		j.Machine, j.Drive = machine, &view.Drive{Name: name, Kind: kind}
		placed.Job = &j
		return Model{Page: Detail, Selected: j.ID, Data: a, Detail: &placed, Got: here, Now: here}.Draw(120, 40).Text()
	}
	says(t, "a drive of Windows", at("win-1", "d", view.DriveNVMe), "\nDrive             D, NVMe\n")
	says(t, "a drive of Windows for a job in WSL", at("win-1/wsl", "d", view.DriveNVMe), "\nDrive             D, NVMe\n")
	says(t, "a drive of Linux", at("linux-1", "d", view.DriveHDD), "\nDrive             d, HDD\n")
	says(t, "a drive of a kind that is not known", at("linux-1", "home", ""), "\nDrive             home\n")
	placed.Job.Drive = nil
	says(t, "no drive is said", Model{Page: Detail, Selected: "j142", Data: a, Detail: &placed, Got: here, Now: here}.Draw(120, 40).Text(), "To End It", "!!Drive")

	ran := *answer(t, "screen-runningjob").Job
	ran.Notices, ran.OOM = []string{"it uses 17 threads"}, 2
	ran.Parts[0].Limit, ran.Parts[1].Limit = nil, &view.Amount{}
	ran.Parts[2].OOM = 1
	says(t, "warnings", draw(&ran, 120, 40), "It uses 17 threads", "killed for memory, 2 times", "Not known", "None", "because the job had set none.", "Killed for memory 1 time")
	ran.Used = nil
	says(t, "not measured", draw(&ran, 120, 40), "Not measured. It counts as what it holds.")
	code := int64(3)
	ran.Phase, ran.Result, ran.Exit = view.PhaseEnded, view.ResultFailed, &code
	says(t, "failed", draw(&ran, 120, 40), "Failed on linux-1 after 14 min", "Its command ended with exit code 3.", "!!Containers")
	ran.Result, ran.Lost, ran.Exit = view.ResultLost, "win-1", nil
	says(t, "lost", draw(&ran, 120, 40), "Lost on linux-1", "win-1 restarted or stopped.")
	ran.Result, ran.Started = view.ResultNeverStarted, time.Time{}
	says(t, "never started", draw(&ran, 120, 40), "Never started\n", "The job has ended.")
}

// The count of a job stands still while the controller is off. Days are those of the answer all the same.
func TestDaysAfterAPauseOfTheController(t *testing.T) {
	a := answer(t, "job")
	for i := range a.Waiting {
		a.Waiting[i].Arrived, a.Waiting[i].Waited = a.Made.Add(-26*time.Hour), 120
	}
	a.Waiting[0].Choices = []view.Choice{{Runner: "linux-1", Machine: "linux-1", Blocks: []view.Block{{Kind: "paused", Machine: "linux-1", Ends: a.Made.Add(time.Hour)}}}}
	says(t, "days", Model{Data: a, Got: here, Now: here}.Draw(120, 40).Text(), "paused until 11:02\n", "kept until 09:22 tomorrow", "!!11:02 tomorrow", "!!28/12")
}

func TestBar(t *testing.T) {
	for _, c := range []struct {
		width                         int
		reserve, outside, held, total int64
		want                          string
	}{
		{10, 1, 2, 3, 10, "/▒▒███····"},
		{10, 1, 1, 1, 1000, "/▒█·······"}, // each part has a cell
		{10, 0, 0, 0, 10, "··········"},
		{10, 0, 0, 0, 0, "··········"},
		{10, 5, 5, 0, 10, "/////▒▒▒▒▒"},
		{10, 1, 5, 14, 10, "/▒▒▒██████"}, // more than there is
		{10, -4, -5, 5, 10, "█████·····"},
	} {
		if got := strings.TrimSuffix((Screen{bar(c.width, c.reserve, c.outside, c.held, c.total)}).Text(), "\n"); got != c.want {
			t.Errorf("%+v: %s", c, got)
		}
	}
	for _, c := range []struct {
		held, now, peak int64
		want            string
	}{{10, 3, 6, "███···|···"}, {10, 0, 0, "|·········"}, {10, 30, 40, "█████████|"}, {0, 1, 1, "|·········"}, {10, 5, 2, "█████|····"}} {
		if got := strings.TrimSuffix((Screen{gauge(10, c.held, c.now, c.peak)}).Text(), "\n"); got != c.want {
			t.Errorf("%+v: %s", c, got)
		}
	}
}

func TestFlow(t *testing.T) {
	for _, c := range []struct {
		n    int
		in   string
		want []string
	}{
		{5, "ab cd ef", []string{"ab cd", "ef"}},
		{5, "abcdefg h", []string{"abcde", "fg h"}},
		{4, "日本語", []string{"日本", "語"}},
		{1, "日本", []string{"日", "本"}},
		{9, "a", []string{"a"}},
		{5, "", nil},
	} {
		var got []string
		for _, r := range flow(c.n, say(Text, c.in)) {
			got = append(got, strings.TrimSuffix((Screen{r}).Text(), "\n"))
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%d %q: %q", c.n, c.in, got)
		}
	}
}

// tone is the one of the piece of a picture that has the text.
func tone(t *testing.T, s Screen, text string) Tone {
	t.Helper()
	for _, r := range s {
		for _, p := range r {
			if strings.Contains(p.Text, text) {
				return p.Tone
			}
		}
	}
	t.Fatalf("no %q in\n%s", text, s.Text())
	return 0
}

// What was left out is said also when the last row that stays is full. It never makes a row wider than it may be.
func TestClip(t *testing.T) {
	text := func(rows [][]Span) []string {
		return strings.Split(strings.TrimSuffix(Screen(rows).Text(), "\n"), "\n")
	}
	for _, c := range []struct {
		text string
		n    int
		want []string
	}{
		{"shop-db 1, shop-web 2", 2, []string{"shop-db 1,", "shop-web 2"}}, // all of it
		{"shop-1 db1 web", 1, []string{"shop-1 …"}},                        // 10 of 10 cells
		{"db 12345, web, more", 1, []string{"db …"}},                       // 9 of 10
		{"db, web, and more", 1, []string{"db, web, …"}},                   // 8 of 10
		{"0123456789abcdef", 1, []string{"01234567 …"}},
		{"one, two, 0123456789abcdef", 2, []string{"one, two,", "01234567 …"}},
	} {
		rows := clip(flow(10, strong(Bad, c.text[:2]), say(Text, c.text[2:])), c.n, 10)
		if got := text(rows); !slices.Equal(got, c.want) {
			t.Errorf("%q: %q, want %q", c.text, got, c.want)
		}
		if rows[0][0].Tone != Bad || !rows[0][0].Bold {
			t.Errorf("%q: %+v", c.text, rows[0])
		}
	}

	m := Model{Data: answer(t, "screen-main"), Got: here, Now: here}
	m.Data.Strays = nil
	for i := range 60 {
		m.Data.Strays = append(m.Data.Strays, view.Stray{Machine: "linux-1", Name: fmt.Sprintf("shop-%02d", i), Containers: 1})
	}
	m.Data.Running[0].From, m.Data.Running[0].Cut = "win-1", m.Data.Made // three of them, each with more than a row
	m.Data.Machines[0].Lost = true
	for len(m.Data.Running) < 9 {
		m.Data.Running = append(m.Data.Running, m.Data.Running[0])
	}
	for w := 80; w <= 200; w++ {
		for what, rows := range map[string][][]Span{"without a seat": m.strays(w), "one row of them": clip(m.strays(w), 1, w), "callers": m.callers(w)} {
			for _, r := range rows {
				if cells(r) > w {
					t.Errorf("%s, %d: %d cells", what, w, cells(r))
				}
			}
			if last := (Screen{rows[len(rows)-1]}).Text(); !strings.HasSuffix(last, " …\n") {
				t.Errorf("%s, %d: %q", what, w, last)
			}
		}
	}
}

func TestTones(t *testing.T) {
	m := drawings[0].model(t)
	s := m.Draw(120, 30)
	for text, want := range map[string]Tone{"preflight": Text, "asset-bake": Dim, "j138": Dim, "6.8": Text} { // j138 is parked
		if got := tone(t, s, text); got != want {
			t.Errorf("%q has tone %d, want %d", text, got, want)
		}
	}
	m.Data.Machines[2].Free.Mem = -1 << 30
	if got := tone(t, m.Draw(120, 30), "-1.0"); got != Bad {
		t.Errorf("an overdrawn machine has tone %d", got)
	}
	s = drawings[2].model(t).Draw(120, 31)
	for text, want := range map[string]Tone{"24 of 16.5": Bad, "24 of 32.5": Text, "24 of 6.0": Bad} {
		if got := tone(t, s, text); got != want {
			t.Errorf("%q has tone %d, want %d", text, got, want)
		}
	}
}

func TestRoom(t *testing.T) {
	// One list needs little: the other gets the rest.
	a := answer(t, "screen-busy")
	a.Waiting = a.Waiting[:1]
	m := Model{Data: a, Got: here, Now: here}
	says(t, "one that waits", m.Draw(120, 31).Text(), "1 to 7 of 9 jobs", "j161")
	a = answer(t, "screen-busy")
	a.Running = a.Running[:1]
	m.Data = a
	says(t, "one that runs", m.Draw(120, 31).Text(), "1 to 7 of 11 jobs", "j150")

	// Without an answer there are more rows above the machines: they go before the last job does.
	says(t, "no answer in the smallest window", drawings[7].model(t).Draw(80, 20).Text(), "has not answered since", "j140", "j143", "lab-1")

	// A page loses its blank rows before it has to scroll.
	says(t, "a page that is a little too long", drawings[2].model(t).Draw(120, 26).Text(), "j143 preflight", "Last 5", "!!PgDn")

	a = answer(t, "job")
	for i := range 60 {
		a.Strays = append(a.Strays, view.Stray{Machine: "linux-1", Name: fmt.Sprintf("service-%d", i)})
	}
	m.Data = a
	says(t, "more strays than there is room for", m.Draw(120, 40).Text(), "service-1,", "…\n", "!!service-59")
}

// A page that is a little too long gives away as many blank rows as it needs, those between the sections last. All its other rows stay.
func TestBlankRowsGoOneByOne(t *testing.T) {
	m := with("runningjob").model(t)
	rows := func(h int) []string {
		return strings.Split(strings.TrimSuffix(m.fit(120, h).Draw(120, h).Text(), "\n"), "\n")
	}
	whole := slices.DeleteFunc(rows(60), func(r string) bool { return r == "" })
	before := func(rows []string, text string) bool {
		i := slices.IndexFunc(rows, func(r string) bool { return strings.HasPrefix(r, text) })
		return i > 0 && rows[i-1] == ""
	}
	order := []string{"Project ", "Holds 16 threads", "j142 e2e-smoke ─", "What Happened ─", "Containers ─", "Used ─"}
	for gone := range len(order) + 1 { // with 31 rows everything is there, up to the row above the keys
		got := rows(31 - gone)
		for i, text := range order {
			if before(got, text) != (i >= gone) {
				t.Errorf("%d rows are missing: the one before %q is there: %v\n%s", gone, text, before(got, text), strings.Join(got, "\n"))
			}
		}
		if left := slices.DeleteFunc(got, func(r string) bool { return r == "" }); !slices.Equal(left, whole) {
			t.Errorf("%d rows are missing, and the text is not the same:\n%s", gone, strings.Join(left, "\n"))
		}
	}
	// What has to be scrolled moves by whole steps: the row below comes up, and nothing else changes.
	for skip := range 3 {
		m.Skip = skip
		one := rows(22)
		m.Skip++
		if two := rows(22); !slices.Equal(one[2:21], two[1:20]) {
			t.Errorf("it jumps from %d to %d:\n%s\n\n%s", skip, skip+1, strings.Join(one, "\n"), strings.Join(two, "\n"))
		}
	}
}

// The runners that could take the job come first, whatever their order in the answer.
func TestOrderOfTheAnswers(t *testing.T) {
	a := answer(t, "screen-busy")
	a.Job = &a.Waiting[1]
	text := Model{Page: Detail, Selected: "j154", Data: a, Detail: a, Got: here, Now: here}.Draw(120, 40).Text()
	last := -1
	for _, row := range []string{"\nlinux-1 ", "\nwsl ", "\nwin-1 ", "\nlab-1 "} {
		at := strings.Index(text, row)
		if at <= last {
			t.Fatalf("%q is not in its place:\n%s", row, text)
		}
		last = at
	}
}

func TestWhatNamesAMachine(t *testing.T) {
	a := answer(t, "job")
	draw := func(width int) Screen { return Model{Data: a, Got: here, Now: here}.Draw(width, 40) }
	says(t, "all is known", draw(120).Text(), "\n  m1 win-1        192.0.2.11      0.6 ms  6.8 of 24 ", "\n    m2 win-1/wsl  in m1     ", "\n  m3 linux-1      192.0.2.13 ", " Here  5.3 of 8")
	says(t, "narrow", draw(80).Text(), "\n  m1 win-1       192.0.2.11      0.6 ms  6.8 of 24 ", "\n    m2 win-1/wsl in m1     ", "\n  m3 linux-1     192.0.2.13 ", " Here  5.3 of 8")
	for text, want := range map[string]Tone{"m3 ": Dim, "linux-1": Text, "192.0.2.13": Text, "in m1": Dim, "0.4 ms": Text, "Here": Dim} {
		if got := tone(t, draw(120), text); got != want {
			t.Errorf("%q has tone %d, want %d", text, got, want)
		}
	}
	// Runners have names of their own. They are for the choices of a job.
	for i := range a.Runners {
		a.Runners[i].Name = "runner-" + a.Runners[i].Name
	}
	for i := range a.Running {
		a.Running[i].Runner = "runner-" + a.Running[i].Runner
	}
	for i := range a.Waiting {
		for k := range a.Waiting[i].Choices {
			c := &a.Waiting[i].Choices[k]
			c.Runner = "runner-" + c.Runner
		}
	}
	for _, width := range []int{80, 120} {
		s := Model{Data: a, Got: here, Now: here, Focus: Waiting, Selected: "j143"}.Draw(width, 40).Text()
		says(t, "machines, not runners", s, "!!runner-", "  On linux-1 after j142 ends\n", "  On win-1/wsl after j140 or j141 ends\n", "\n  Not on win-1/wsl: other load on win-1 ")
	}
	says(t, "the details name runners", Model{Page: Detail, Data: a, Got: here, Now: here, Focus: Waiting, Selected: "j143"}.Draw(120, 40).Text(),
		"\nrunner-wsl ", "After j142 ends: it holds 12 GiB")
	for i := range a.Machines {
		m := &a.Machines[i]
		m.ID, m.Host, m.Address, m.Addresses = "", "", "", nil
	}
	says(t, "an old controller", draw(120).Text(), "\n  win-1        ", "\n    win-1/wsl     in win-1 ", "\n  linux-1 ")
	for i := range a.Machines {
		a.Machines[i].Ping = nil
	}
	a.Controller.Machine = ""
	for _, width := range []int{80, 120} {
		says(t, "an old agent", draw(width).Text(), " ?  6.8 of 24", "!!.6 ms", "!!Lost", "!!Here")
	}
	a.Machines[2].Lost = true
	if got := tone(t, draw(120), "Lost"); got != Bad {
		t.Errorf("a lost one has tone %d", got)
	}
	says(t, "nobody knows", Model{Data: a, Got: here, Now: here, Away: errors.New("cut")}.Draw(120, 40).Text(), " ?  Unknown", "!!Lost")
}

// Of two runners on one machine the list says what helps first, and nothing that would contradict it.
func TestTwoRunnersOnOneMachine(t *testing.T) {
	full := view.Block{Kind: "full", Machine: "linux-1", Resource: "memory", Why: "full"}
	label := view.Block{Kind: "label", Machine: "linux-1", Resource: "gpu", Why: "it lacks the label gpu"}
	for _, c := range []struct {
		name string
		all  []view.Choice
		want []string
	}{
		{"the same", []view.Choice{{Runner: "a", Blocks: []view.Block{full}, After: [][]string{{"j1"}}}, {Runner: "b", Blocks: []view.Block{full}, After: [][]string{{"j1"}}}},
			[]string{"On linux-1 after j1 ends"}},
		{"the second is better", []view.Choice{{Runner: "a", Blocks: []view.Block{full}}, {Runner: "b", Blocks: []view.Block{full}, After: [][]string{{"j1"}}}},
			[]string{"On linux-1 after j1 ends"}},
		{"the first is better", []view.Choice{{Runner: "a"}, {Runner: "b", Blocks: []view.Block{full}}}, []string{"Fits on linux-1 now"}},
		{"one can never take it", []view.Choice{{Runner: "a", Never: true, Blocks: []view.Block{label}}, {Runner: "b", Blocks: []view.Block{full}, After: [][]string{{"j1"}}}},
			[]string{"On linux-1 after j1 ends"}},
		{"another machine", []view.Choice{{Runner: "a", Blocks: []view.Block{full}, After: [][]string{{"j1"}}}, {Runner: "b", Blocks: []view.Block{full}, After: [][]string{{"j1"}}}, {Runner: "c", Machine: "linux-2"}},
			[]string{"On linux-1 after j1 ends", "Fits on linux-2 now"}},
	} {
		for i := range c.all {
			c.all[i].Machine = cmp.Or(c.all[i].Machine, "linux-1")
		}
		if got := onMachines(&view.Answer{Made: here}, view.Job{Phase: view.PhaseQueued, Choices: c.all}, false); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		if c.all[0].Runner != "a" {
			t.Errorf("%s: the answer itself was changed", c.name)
		}
	}
}

// A row of the details names its machine, so its answer does not do it again. The name of another machine stays, as it is written.
func TestTheAnswerDoesNotNameItsRow(t *testing.T) {
	a := &view.Answer{Made: here}
	for _, c := range []struct {
		runner, machine string
		block           view.Block
		own             bool // the row is for the machine of the block, around that of the runner
		want            string
	}{
		{"linux-2", "linux-2", view.Block{Kind: "disk", Machine: "linux-2", Why: "linux-2 has 9.0 GiB of free disk, less than 20.0 GiB"}, false, "Has 9.0 GiB of free disk, less than 20.0 GiB"},
		{"linux-3", "linux-3", view.Block{Kind: "trouble", Machine: "linux-3", Why: "linux-3: its drive data is not there: /mnt/data"}, false, "Its drive data is not there: /mnt/data"},
		{"wsl", "win-1/wsl", view.Block{Kind: "silent", Machine: "win-1", Why: "win-1 has not reported for 4 min"}, false, "win-1 has not reported for 4 min"},
		{"wsl", "win-1/wsl", view.Block{Kind: "full", Machine: "win-1", Resource: "threads", Need: 8000, Free: new(int64)}, true, "Has 0.0 threads free, 8.0 needed"},
	} {
		choice := view.Choice{Runner: c.runner, Machine: c.machine, Blocks: []view.Block{c.block}}
		j := &view.Job{Phase: view.PhaseQueued, Choices: []view.Choice{choice}}
		b, row := view.Block{}, c.runner
		if c.own {
			b, row = c.block, c.block.Machine
		}
		if got := (Model{}).answer(a, j, choice, b, row); got != c.want {
			t.Errorf("%s: %q, want %q", c.runner, got, c.want)
		}
	}
}

// The controller sends no choices for the jobs far behind. Its reason names runners, so the list does not show it.
func TestAJobWithoutChoices(t *testing.T) {
	a := answer(t, "screen-main")
	a.Waiting[0].Choices, a.Waiting[0].Why = nil, "wsl: win-1 memory: 4 GiB free, 8 GiB needed"
	m := Model{Data: a, Got: here, Now: here}
	for _, width := range []int{80, 120} {
		m.Away = nil
		if s := m.Draw(width, 40).Text(); !strings.Contains(s, " Press Enter to see what it waits for") || strings.Contains(s, "8 GiB needed") {
			t.Errorf("%d columns:\n%s", width, s)
		}
		m.Away = errors.New("gone") // then Enter opens nothing
		if s := m.Draw(width, 40).Text(); !strings.Contains(s, " Not known now") || strings.Contains(s, "Press Enter") {
			t.Errorf("away, %d columns:\n%s", width, s)
		}
	}
	m.Away = nil
	if got := m.starts(view.Job{Phase: view.PhaseParked}, false); len(got) != 1 || !strings.HasPrefix(got[0], "Parked: ") {
		t.Errorf("%q", got)
	}
}

// The longest usual names are whole at every width.
func TestNamesOf13Cells(t *testing.T) {
	a := answer(t, "job")
	for i := range a.Running {
		a.Running[i].Machine = fmt.Sprintf("build-linux-%d", i+1)
	}
	a.Running[0].Phase = view.PhaseGranted
	for _, width := range []int{80, 119, 120, 200} {
		s := Model{Data: a, Got: here, Now: here}.Draw(width, 40)
		right(t, "names", s, width, 40)
		says(t, fmt.Sprint(width), s.Text(), " build-linux-1 ", " build-linux-2 ", " build-linux-3 ", " Not started\n")
	}
}

// In a narrow window the status has 15 cells: what does not fit there would be cut, and with it the unit of a time.
func TestTheStatusIsNotCut(t *testing.T) {
	for text, change := range map[string]func(a *view.Answer, v *view.Machine){
		"Lost 12 min ": func(a *view.Answer, v *view.Machine) {
			v.Read, v.Lost, v.Closed.Kind = a.Made.Add(-12*time.Minute), true, "silent"
		},
		"Silent 26 h 00 ": func(a *view.Answer, v *view.Machine) { v.Read, v.Closed.Kind = a.Made.Add(-26*time.Hour), "silent" },
		"Closed with m1 ": func(a *view.Answer, v *view.Machine) { v.Closed.Kind, v.Closed.Machine = "hot", "win-1" },
		"Paused to 12:02 ": func(a *view.Answer, v *view.Machine) {
			v.Closed.Kind, v.Closed.Ends = "paused", a.Made.Add(2*time.Hour)
		},
		"Paused ": func(a *view.Answer, v *view.Machine) {
			v.Closed.Kind, v.Closed.Ends = "paused", a.Made.Add(26*time.Hour)
		},
		"Not tested yet ": func(a *view.Answer, v *view.Machine) { v.Closed.Kind = "untested" },
		"Disk is full ":   func(a *view.Answer, v *view.Machine) { v.Closed.Kind = "disk" },
		"Not running ":    func(a *view.Answer, v *view.Machine) { v.Closed.Kind = "off" },
		"No temperature ": func(a *view.Answer, v *view.Machine) { v.Closed.Kind = "no-temperature" },
	} {
		a := answer(t, "screen-main")
		v := &a.Machines[2]
		v.Open, v.Closed = false, &view.Block{Machine: v.Name}
		change(a, v)
		says(t, text, Model{Data: a, Got: here, Now: here}.Draw(80, 40).Text(), " "+text)
	}
}

func TestAMachineWithoutNumbers(t *testing.T) {
	a := answer(t, "screen-start")
	for _, width := range []int{120, 200} {
		says(t, fmt.Sprint(width), Model{Data: a, Got: here, Now: here}.Draw(width, 40).Text(), " No numbers ", "!!No num…", "!!numbers…")
	}
}

func TestHowManyAreConnected(t *testing.T) {
	a := answer(t, "job")
	m := Model{Data: a, Got: here, Now: here, Every: time.Second}
	says(t, "all", m.Draw(120, 30).Text(), "  3 of 3 agents connected  Every 1000 ms  27/12 10:02:15 +07\n")
	says(t, "narrow", m.Draw(119, 30).Text(), "  3 of 3 connected  27/12 10:02:15 +07\n", "!!Every")
	if got := tone(t, m.Draw(120, 30), "agents connected"); got != Dim {
		t.Errorf("tone %d", got)
	}
	a.Machines[2].Agent = ""
	a.Machines[1].Agent = "" // the one inside is not counted
	says(t, "one is missing", m.Draw(120, 30).Text(), "  2 of 3 agents connected  ")
	if got := tone(t, m.Draw(120, 30), "agents connected"); got != Warn {
		t.Errorf("tone %d", got)
	}
	m.Away = errors.New("cut")
	says(t, "nobody knows", m.Draw(120, 30).Text(), "  No answer  27/12", "!!connected  ")
}
