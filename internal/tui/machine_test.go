package tui

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// odd are the Curves of the files, and some that no controller should send.
func odd(t testing.TB) []*view.Answer {
	all := []*view.Answer{{}, {Curves: []view.Curve{}}, {Curves: []view.Curve{
		{Machine: "win-1"}, {Machine: "linux-1", Step: -60, CPU: &view.Taken{Total: 1, Outside: []int64{1}}},
	}}}
	for _, name := range []string{"main", "busy", "trouble", "start", "real", "linux-1", "win-1"} {
		all = append(all, answer(t, "curves-"+name))
	}
	for _, name := range []string{"win-1", "win-1/wsl", "linux-1", "lab-1"} {
		c := view.Curve{Machine: name, From: here, Step: 1 << 40, CPU: &view.Taken{Total: 1 << 62, Outside: []int64{1 << 62, -7, 3}, Held: []int64{1 << 62}}, Mem: &view.Taken{Total: -1, Outside: []int64{1}}}
		c.Drives = []view.DriveCurve{{Name: evil, Size: 1 << 60, Free: []int64{1 << 62, 0, -1}}, {Name: "home", Size: 5, Free: []int64{-1}}, {}}
		all = append(all, &view.Answer{Curves: []view.Curve{c}})
	}
	return all
}

func with(d string) drawing {
	return drawings[slices.IndexFunc(drawings, func(o drawing) bool { return o.name == d })]
}

// scenes are all drawings and, for each machine of them, its page in every state that it can have.
func scenes(t testing.TB) map[string]Model {
	all := map[string]Model{}
	for _, d := range drawings {
		m := d.model(t)
		all[d.name] = m
		if d.page != Overview {
			continue
		}
		coarse, older, away, empty := m, m, m, m
		coarse.Mono, coarse.Whole = true, true
		older.NoCurves, older.Hour = true, nil
		away.Away = errors.New("cut")
		empty.Hour = nil
		all[d.name+" coarse"], all[d.name+" older"], all[d.name+" away"], all[d.name+" no history"] = coarse, older, away, empty
		last := m
		last.Focus, last.Machine = Machines, m.Data.Machines[len(m.Data.Machines)-1].Name
		all[d.name+" last machine"] = last
		for i := range m.Data.Machines {
			p := m
			p.Page, p.Focus, p.Machine, p.Span = Machine, Machines, m.Data.Machines[i].Name, i%len(view.Spans)
			name := fmt.Sprintf("%s page of %s", d.name, p.Machine)
			if d.name != "main" && d.name != "trouble" {
				p.Course = m.Hour
				all[name] = p
				continue
			}
			all[name+" asks"] = p
			p.NoCourse = errors.New(evil)
			all[name+" fails"] = p
			p.NoCourse, p.Course = nil, m.Hour
			all[name] = p
			p.Mono = true
			all[name+" coarse"] = p
			p.Away = errors.New("cut")
			all[name+" away"] = p
			p.NoCurves = true
			all[name+" older"] = p
			c := *answer(t, "curves-win-1")
			c.Curves = slices.Clone(c.Curves)
			c.Curves[0].Machine = p.Machine
			p.NoCurves, p.Course, p.Away = false, &c, nil
			all[name+" gap"] = p
		}
	}
	return all
}

// Every window from 60 x 10 to 220 x 110: no row has another width than the window, the keys are whole, and no part of a machine stands there
// without its name. Without -pairs it takes each width and each height, but not each with each.
func TestEveryWindow(t *testing.T) {
	for name, m := range scenes(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for w := 60; w <= 220; w++ {
				for h := 10; h <= 110; h++ {
					usual := h == 24 || h == 30 // with every width
					if (w*3+h)%31 != 0 && !usual && !*pairs {
						continue
					}
					at := fmt.Sprintf("%d x %d", w, h)
					m := m.fit(w, h)
					s := m.Draw(w, h)
					right(t, at, s, w, h)
					if w < leastWidth || h < leastRows {
						continue
					}
					text := s.Text()
					if last := (Screen{s[h-1]}).Text(); !strings.Contains(last, "q Quit") || strings.Contains(last, "…") {
						t.Fatalf("%s: the keys are cut: %q", at, last)
					}
					if m.Page == Overview {
						entire(t, at, m, text, w)
					}
				}
			}
		})
	}
}

// entire checks the table of the machines row by row.
func entire(t *testing.T, at string, m Model, text string, width int) {
	t.Helper()
	rows := strings.Split(text, "\n")
	head := slices.IndexFunc(rows, func(r string) bool { return strings.HasPrefix(r, "  Machine ") })
	if head < 0 {
		t.Fatalf("%s: no table of machines:\n%s", at, text)
	}
	list := m.Data.Machines[m.Top[Machines]:][:m.Rows[Machines]]
	if len(list) < len(m.Data.Machines) && !strings.HasPrefix(rows[head-1], "Machines, ") {
		t.Fatalf("%s: machines are left out without a word:\n%s", at, text)
	}
	if at := m.at(); m.Focus == Machines && m.Away == nil && (at < m.Top[Machines] || at >= m.Top[Machines]+len(list)) {
		t.Fatalf("the marked machine is not in sight:\n%s", text)
	}
	for i := range list {
		v := &list[i]
		first, second := []rune(rows[head+1+2*i]), rows[head+2+2*i]
		name := v.Name
		if v.Parent != "" && !strings.Contains(string(first), name) {
			name = "…/" + strings.TrimPrefix(name, v.Parent+"/")
		}
		where := cmp.Or(v.Address, "in "+called(m.Data, v.Parent))
		n := slices.Index(first[2:], []rune(where)[0])
		if row := string(first); !strings.Contains(row, name+" ") || !strings.Contains(row, " "+where+" ") || n < 0 {
			t.Fatalf("%s: %q is not the row of %s", at, row, v.Name)
		}
		if v.ID != "" && !strings.Contains(string(first), v.ID+" ") && !strings.HasPrefix(strings.TrimLeft(second, " "), v.ID) {
			t.Fatalf("%s: %s has no ID:\n%s\n%s", at, v.Name, string(first), second)
		}
	}
	// Each column begins below its heading: before it is a blank in every row.
	for _, c := range []string{"IP Address", "CPU", "RAM", "Disk"} {
		x := len([]rune(rows[head][:strings.Index(rows[head], c)]))
		for _, r := range rows[head+1:][:2*len(list)] {
			if r := []rune(r); len(r) > x && r[x-1] != ' ' {
				t.Fatalf("%s: something runs into the column %s: %q", at, c, string(r))
			}
		}
	}
}

func TestThePageOfAMachine(t *testing.T) {
	m := with("main").model(t)
	m.Hour = nil
	page := func(name string, w, h int) string {
		m.Page, m.Machine, m.Focus = Machine, name, Machines
		return m.fit(w, h).Draw(w, h).Text()
	}
	m.Span = 3
	says(t, "it asks", page("linux-1", 120, 30), "Last 7 Days ─", "Asking for the last 7 days.", "Holding Seats     j142", "!!Other Load", "!!Unknown")
	m.Span = 0
	says(t, "an hour", page("linux-1", 120, 30), "Last Hour ─", "Asking for the last hour.")
	m.NoCourse = errors.New("no answer in 5 s")
	says(t, "it failed", page("linux-1", 120, 30), "The last hours cannot be read: no answer in 5 s\n", "Takes ", "!!Asking", "!!Other Load")
	m.Course = answer(t, "curves-linux-1")
	says(t, "it failed later", page("linux-1", 120, 40), "cannot be read", "Other Load", "Drive home (GiB)")
	m.NoCourse, m.Course = nil, &view.Answer{Curves: []view.Curve{}}
	says(t, "nothing", page("linux-1", 120, 30), "Nothing is known of this time yet.\n", "!!Other Load")
	m.Course, m.NoCurves = nil, true
	says(t, "an older controller", page("linux-1", 120, 30), "The controller is older and does not say how it was. Update it to see this.\n", "Drives for Jobs", "!!7 Days", "!!Asking")
	m.NoCurves = false

	says(t, "that of the controller", page("lab-1", 120, 30), "─ Open, 192.0.2.14, here\n", "Only jobs that ask for lab\n", "Disk              home, 47 of 110 GiB free\n", "Temperature       58 °C, limit 75\n", "Holding Seats     None\n", "!!gets the first")
	says(t, "one inside another", page("win-1/wsl", 120, 30), "\nm2 win-1/wsl ─", "─ Open, in m1\n", "Linux jobs, also with Docker and WSL\n", "Disk              275 of 480 GiB free\n", "Holding Seats     j141 api-test: 2 threads", "!!Commit")
	m.Data.Machines[1].DiskSize = 0
	says(t, "an older agent", page("win-1/wsl", 120, 30), "Disk              275 GiB free\n")
	m.Data.Machines[1].Disk = nil
	says(t, "no disk", page("win-1/wsl", 120, 30), "!!Disk")

	m = with("trouble").model(t)
	says(t, "a lost one", page("win-1", 120, 30), "─ Closed: lost 4 min, numbers of 09:58:11, 192.0.2.11\n", "\nNo contact: it is off, asleep,", "j140 win-build")
	says(t, "a hot one", page("lab-1", 120, 30), "─ Closed: 78 °C, limit 75, 192.0.2.14, here\n")
	says(t, "a drive that is not there", page("linux-1", 120, 30), "data HDD, not there. A job gets")
	m = with("start").model(t)
	says(t, "one without numbers", page("linux-1", 120, 30), "─ No report yet, 192.0.2.13\n", "!!Disk", "!!None of", "Holding Seats     None")
	m = with("machine").model(t)
	m.Away, m.Now = errors.New("cut"), here.Add(time.Minute)
	says(t, "nobody answers", page("linux-1", 120, 40), "has not answered since 10:02:15. This is from then.", "─ Unknown, 192.0.2.13\n")
	m.Course = nil
	says(t, "nobody answers and nothing is there", page("linux-1", 120, 40), "Not known now.", "!!Asking")
}

// The charts are as high as the window allows, and nothing is lost in the smallest one.
func TestTheHeightOfTheCharts(t *testing.T) {
	m := with("machine").model(t)
	for h, high := range map[int]int{60: 10, 40: 10, 39: 6, 30: 6, 24: 4} {
		text := m.fit(120, h).Draw(120, h).Text()
		rows := strings.Split(text, "\n")
		top := slices.IndexFunc(rows, func(r string) bool { return strings.HasPrefix(r, "   64 ") })
		end := slices.IndexFunc(rows, func(r string) bool { return strings.HasPrefix(r, "      04:02 ") })
		if end-top != high || !strings.HasPrefix(rows[top+high/2], "   32 ") {
			t.Errorf("height %d: %d rows, want %d with the half in row %d:\n%s", h, end-top, high, high/2+1, text)
		}
	}
	seen, m := "", with("machinegap").model(t)
	for range 10 { // PgDn until the end
		m = m.fit(80, 20)
		seen += m.Draw(80, 20).Text()
		m, _ = m.Press(KeyPgDn)
	}
	says(t, "80 x 20", seen, "Holding Seats", "Nothing was reported from", "CPU (Threads)", "RAM (GiB)", "Drive D (GiB)", "Drive E (GiB)", "PgUp PgDn Scroll", "  10:00\n")
}

func TestTheKeysOfAMachine(t *testing.T) {
	m, do := press(start(t, "screen-main"), 120, 30, KeyTab, KeyDown, KeyDown, KeyEnter)
	if m.Page != Machine || m.Machine != "linux-1" || do == Quit {
		t.Fatalf("Enter: page %d, %s", m.Page, m.Machine)
	}
	m.Course, m.Span = &view.Answer{}, 1
	if n, _ := press(m, 120, 30, KeyRight); n.Span != 2 || n.Course != nil {
		t.Errorf("right: span %d, and the old numbers are there: %v", n.Span, n.Course != nil)
	}
	if n, _ := press(m, 120, 30, KeyLeft, KeyLeft, KeyLeft); n.Span != 0 {
		t.Errorf("left to the end: %d", n.Span)
	}
	n, _ := press(m, 120, 30, KeyRight, KeyRight, KeyRight, KeyRight)
	if n.Span != 3 {
		t.Errorf("right to the end: %d", n.Span)
	}
	if n, _ = press(n, 120, 30, KeyEsc, KeyEnter); n.Span != 3 || n.Page != Machine || n.Machine != "linux-1" {
		t.Errorf("Esc and Enter: page %d of %s, span %d", n.Page, n.Machine, n.Span)
	}
	if n, _ := press(m, 120, 30, KeyDown); n.Machine != "lab-1" || n.Course != nil {
		t.Errorf("down: %s", n.Machine)
	}
	if n, _ := press(m, 120, 30, KeyDown, KeyDown, KeyDown); n.Machine != "lab-1" {
		t.Errorf("down at the end: %s", n.Machine)
	}
	if n, _ := press(m, 120, 30, KeyUp, KeyUp, KeyUp, KeyEsc); n.Page != Overview || n.Machine != "win-1" || n.Focus != Machines {
		t.Errorf("up and Esc: page %d, %s", n.Page, n.Machine)
	}
	a := answer(t, "screen-main")
	a.Machines = slices.Delete(a.Machines, 2, 3)
	if n := m.take(a, here); n.Page != Overview || n.Machine != "lab-1" {
		t.Errorf("the machine is gone: page %d, %s", n.Page, n.Machine)
	}
	m, _ = m.Press(KeyEsc)
	m = m.hear(news{err: errors.New("cut")}, here)
	if m, _ = press(m, 120, 30, KeyEnter); m.Page != Overview {
		t.Error("Enter opens a page while nobody answers")
	}
	for _, r := range m.Draw(120, 30) {
		if r[0].Text == ">" || r[0].Back {
			t.Error("a row has the mark while nobody answers")
		}
	}
	for _, k := range []Key{KeyLeft, KeyRight} {
		if n, do := press(start(t, "screen-main"), 120, 30, k); do != Nothing || n.Page != Overview || n.Selected != "j143" {
			t.Errorf("%s on the Overview does something", k)
		}
	}
}

// Machines that do not fit are scrolled, whole, and the title says where the window is.
func TestMachinesThatDoNotFit(t *testing.T) {
	m := Model{Focus: Waiting}.take(crowded(t), here)
	m, _ = press(m, 80, 24, KeyTab)
	says(t, "first", m.Draw(80, 24).Text(), "\nMachines, 1 to 7 of 24, PgDn for more ─", "\n> m1 win-1 ")
	m, _ = press(m, 80, 24, KeyPgDn)
	says(t, "a page on", m.Draw(80, 24).Text(), "\nMachines, 8 to 14 of 24, PgUp PgDn for more ─", "\n> m3 linux-5 ")
	m, _ = press(m, 80, 24, KeyPgDn, KeyPgDn, KeyPgDn, KeyPgDn)
	says(t, "the end", m.Draw(80, 24).Text(), "\nMachines, 18 to 24 of 24, PgUp for more ─", "\n> m3 linux-21 ")
	m = m.hear(news{err: errors.New("cut")}, here)
	m, _ = press(m, 80, 24, KeyPgUp)
	says(t, "nobody answers", m.Draw(80, 24).Text(), " of 24, PgUp PgDn for more ─", "\n  m3 linux-", "!!\n>")
}

// What an older controller or agent does not say is left out, and nothing stands in for it.
func TestAnOlderAnswer(t *testing.T) {
	m := with("main").model(t)
	m.Hour, m.NoCurves = nil, true
	for i := range m.Data.Machines {
		v := &m.Data.Machines[i]
		v.Drives, v.DiskSize = nil, 0
	}
	for _, w := range []int{80, 100, 120, 200} {
		text := m.Draw(w, 40).Text()
		says(t, fmt.Sprint(w), text, "!!CPU, Last Hour", "!!Drives  ", " 295", "!!295 of", "6.8 of 24")
		if rows := strings.Split(text, "\n"); strings.Count(rows[4], "▒")+strings.Count(rows[4], "·") > 24 {
			t.Errorf("%d: a disk without a size has a bar: %q", w, rows[4])
		}
	}
	m.Data.Machines[0].Disk = nil
	says(t, "no disk at all", m.Draw(120, 40).Text(), "21.0 of 96                  Open", "!!295")
	m = with("main").model(t)
	m.Data.Machines[0].Drives = []view.Drive{{Name: "d", Gone: true}}
	m.Data.Machines[0].Disk = nil
	says(t, "its only drive is gone", m.Draw(120, 40).Text(), "21.0 of 96    not there ")
}

func TestFigures(t *testing.T) {
	m := with("main").model(t)
	v := &m.Data.Machines[2]
	v.Total.CPU, v.Free.CPU = 1536e3, 1200e3
	v.Total.Mem, v.Free.Mem = 6<<40, 5<<40
	v.Drives = []view.Drive{{Name: "a", Size: 40 << 40, Free: new(int64)}}
	*v.Drives[0].Free = 30 << 40
	says(t, "wide", m.Draw(120, 40).Text(), "1200 of 1536  5120 of 6144  30720 ", "!!30720 of")
	v.Free.CPU, v.Free.Mem = 999940, -3<<29
	says(t, "narrow", m.Draw(80, 40).Text(), "999.9        -1.5 of 6144 30720\n")
	m = with("main").model(t)
	m.Data.Machines[0].Free.Commit, m.Data.Machines[0].Total.Commit = 2000<<30, 200000<<30
	says(t, "commit", m.Draw(120, 40).Text(), "  Commit 2000\n")
	m.Data.Machines[0].Free.Commit = -1 << 30
	if got := tone(t, m.Draw(120, 40), "Commit -1.0"); got != Bad {
		t.Errorf("tone %d", got)
	}
}

func TestTheDrivesBelowTheTable(t *testing.T) {
	a := crowded(t)
	m := Model{Data: a, Got: here, Now: here}
	for _, w := range []int{80, 120, 200} {
		rows := m.drives(w)
		if len(rows) != 2 || !strings.HasSuffix((Screen{rows[1]}).Text(), "…\n") {
			t.Errorf("%d: %s", w, Screen(rows).Text())
		}
		for _, r := range rows {
			if cells(r) > w {
				t.Errorf("%d: %d cells", w, cells(r))
			}
			for _, one := range strings.Split(strings.Trim((Screen{r}).Text(), " \n…"), "   ") {
				one = strings.TrimPrefix(strings.TrimPrefix(one, "Other "), "Drives  ")
				if !strings.HasPrefix(one, "win-1 ") && !strings.HasPrefix(one, "linux-") {
					t.Errorf("%d: drives without their machine: %q", w, one)
				}
			}
		}
	}
	a = answer(t, "drives")
	says(t, "one is gone, one is full", Model{Data: a, Got: here, Now: here}.Draw(120, 40).Text(), "Drives  win-2 D NVMe 590 of 930, E HDD not there, F 0 of 1863\n")
}

func TestJobsWhoseCallerIsLost(t *testing.T) {
	m := with("trouble").model(t)
	const uses = "\n  j142 its command was on win-1. It runs on to its end, because it uses containers. dmc attach j142 connects again\n"
	says(t, "containers", m.Draw(120, 40).Text(), uses)
	j := &m.Data.Running[2]
	j.Parts = nil
	says(t, "nobody knows why", m.Draw(120, 40).Text(), "It runs on to its end. dmc attach")
	j.Suspends = m.Data.Made.Add(20 * time.Minute)
	says(t, "it will stand still", m.Draw(120, 40).Text(), "It is suspended at 10:22 if nobody comes back. dmc attach j142 connects again")
	j.Suspended = m.Data.Made
	says(t, "it stands still", m.Draw(120, 40).Text(), "!!its command was on")
	m = with("trouble").model(t)
	m.Focus, m.Selected = Running, "j142"
	says(t, "it has the mark", m.Draw(120, 40).Text(), "!!its command was on", "dmc attach j142")
	m = with("trouble").model(t)
	m.Data.Machines[0].Lost, m.Data.Machines[0].Agent = false, "0.4.1"
	says(t, "its computer is there", m.Draw(120, 40).Text(), "!!its command was on")
}

func TestPoints(t *testing.T) {
	text := func(n int, outside, held []int64) string {
		var all []string
		for _, p := range points(n, &view.Taken{Total: 8, Outside: outside, Held: held}) {
			if all = append(all, "-"); p.known {
				all[len(all)-1] = fmt.Sprintf("%g+%g", p.outside, p.held)
			}
		}
		return strings.Join(all, " ")
	}
	for _, c := range []struct {
		n             int
		outside, held []int64
		want          string
	}{
		{2, []int64{1, 3, 5, 5}, []int64{0, 2, 1, 1}, "2+1 5+1"},
		{2, []int64{1, -1, -1, -1}, []int64{4, -1, -1, -1}, "1+4 -"}, // the mean of what is known
		{4, []int64{1, 2}, []int64{0, 0}, "1+0 1+0 2+0 2+0"},         // more cells than steps
		{3, []int64{1, 2, 3, 4}, nil, "1.5+0 3+0 4+0"},
		{2, nil, nil, "- -"},
		{0, []int64{1}, nil, ""},
	} {
		if got := text(c.n, c.outside, c.held); got != c.want {
			t.Errorf("%+v: %s", c, got)
		}
	}
}

func TestChart(t *testing.T) {
	draw := func(two, whole, mono bool, p ...point) string {
		return strings.TrimSuffix((Screen(Model{Whole: whole, Mono: mono}.chart(p, 16, 2, two))).Text(), "\n")
	}
	at := func(outside, held float64) point { return point{outside, held, true} }
	for name, c := range map[string]struct {
		two, whole, mono bool
		p                []point
		want             string
	}{
		"one colour":          {false, false, false, []point{at(1, 0), at(4, 4), at(8, 1), at(16, 0), at(99, 0)}, "  ▁██\n▁████"},
		"any load is seen":    {false, false, false, []point{at(0.001, 0), at(0, 0), {}}, "\n▁"},
		"held above":          {true, false, false, []point{at(4, 8)}, "▄\n▄"},
		"both in one cell":    {true, false, false, []point{at(2, 1), at(1, 2)}, "\n▃▃"},
		"whole cells":         {false, true, false, []point{at(1, 0), at(8, 3), at(8, 4), at(0, 0)}, "  ▒\n▒▒▒"},
		"no colour, only one": {false, false, true, []point{at(1, 0), at(8, 1)}, " ▁\n▁█"},
		"no colour for two":   {true, false, true, []point{at(1, 0), at(8, 8), at(2, 6), at(0, 16)}, " █ █\n▒▒██"},
		"whole cells of two":  {true, true, false, []point{at(1, 0), at(8, 8), at(2, 6), at(0, 16)}, " █ █\n▒▒██"},
	} {
		if got := draw(c.two, c.whole, c.mono, c.p...); got != c.want {
			t.Errorf("%s:\n%s\nwant\n%s", name, got, c.want)
		}
	}
}

// Numbers that are not new any more stand where they belong, and the time since then is empty.
func TestAnHourThatIsOver(t *testing.T) {
	m := with("main").model(t)
	low := func() string { return (Screen{m.hour("linux-1", 60)[1]}).Text() }
	before := low()
	m.Data.Made = m.Data.Made.Add(time.Minute) // the next answer is on its way
	if got := low(); got != before {
		t.Errorf("after a minute:\n%s%s", before, got)
	}
	m.Data.Made = m.Data.Made.Add(19 * time.Minute)
	if got := []rune(strings.TrimSuffix(low(), "\n")); len(got) != 40 || string(got) != string([]rune(before)[20:60]) {
		t.Errorf("after 20 minutes:\n%s%s", before, string(got))
	}
	m.Data.Made = m.Data.Made.Add(3 * time.Hour)
	if got := low(); got != "\n" {
		t.Errorf("after hours: %q", got)
	}
}

func TestGap(t *testing.T) {
	m := with("machinegap").model(t)
	text := func(change func(c []int64)) string {
		a := answer(t, "curves-win-1")
		for i := range a.Curves[0].CPU.Outside {
			a.Curves[0].CPU.Outside[i] = max(a.Curves[0].CPU.Outside[i], 1)
		}
		change(a.Curves[0].CPU.Outside)
		return m.gap(&a.Curves[0])
	}
	none := func(from, to int) func([]int64) {
		return func(c []int64) {
			for i := from; i < to; i++ {
				c[i] = -1
			}
		}
	}
	for name, c := range map[string]struct {
		change func([]int64)
		want   string
	}{
		"none":             {none(0, 0), ""},
		"one step":         {none(4, 5), ""},
		"the longest":      {func(c []int64) { none(4, 6)(c); none(80, 84)(c) }, "Nothing was reported from 06:00 to 07:00."},
		"yesterday":        {none(4, 8), "Nothing was reported from 26/12 11:00 to 26/12 12:00."},
		"until now":        {none(90, 96), "Nothing was reported since 08:30."},
		"before the first": {none(0, 50), ""},
	} {
		if got := text(c.change); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// A smaller drive under the name of another one: what was free on the old one is more than the size, and that is not drawn as used.
func TestADriveThatWasLarger(t *testing.T) {
	m := with("machine").model(t)
	m.Course = &view.Answer{Curves: []view.Curve{{Machine: "linux-1", From: here.Add(-6 * time.Hour), Step: 180, Drives: []view.DriveCurve{{Name: "home", Size: 100, Free: []int64{300, 300, 50, 50}}}}}}
	rows := strings.Split(m.Draw(120, 30).Text(), "\n")
	i := slices.IndexFunc(rows, func(r string) bool { return strings.Contains(r, "Drive home (GiB)") })
	if last := rows[i+6]; strings.Count(last, "█") != 24 || !strings.HasPrefix(last, "      "+strings.Repeat(" ", 24)) {
		t.Errorf("%q", last)
	}
}

// While a machine cannot be read, its drives are not known; only a list that says so makes one of them gone.
func TestTheDrivesOfAMachineInTrouble(t *testing.T) {
	m := with("machine").model(t)
	v := machine(m.Data, "linux-1")
	list := v.Drives
	v.Open, v.Drives, v.Closed = false, nil, &view.Block{Kind: "trouble", Machine: "linux-1", Why: "linux-1: its counters cannot be read"}
	says(t, "no list", m.Draw(120, 40).Text(), "\nDisk              not known now\n", "Drive home (GiB)", "Drive data (GiB)", "Not known now", "!!not there")
	v.Drives = list[:1]
	says(t, "a list without it", m.Draw(120, 40).Text(), "Drive data (GiB)", " not there", "!!Not known now")
}

// piece finds the piece of a picture with exactly this text.
func piece(t *testing.T, s Screen, text string) Span {
	t.Helper()
	for _, r := range s {
		for _, p := range r {
			if p.Text == text {
				return p
			}
		}
	}
	t.Fatalf("no piece %q in\n%s", text, s.Text())
	return Span{}
}

// The numbers of a machine that is lost are old: none of them stands there as if it were of now.
func TestOldNumbersAreDim(t *testing.T) {
	page := func(change func(*view.Machine)) Screen {
		m := with("machinegap").model(t)
		change(&m.Data.Machines[0])
		return m.Draw(140, 60)
	}
	numbers := []string{"295 of 930 GiB free", "214 of 1863 GiB free", "6.0", "81 °C, limit 90", "295", "214"} // two of drives, commit, and over the charts
	hot := func(v *view.Machine) { v.TempC, v.MaxTempC = 81, 90 }
	now := page(hot)
	lost := page(func(v *view.Machine) {
		hot(v)
		v.Open, v.Lost, v.Read, v.Closed = false, true, v.Read.Add(-time.Minute), &view.Block{Kind: "silent", Machine: v.Name, Why: "no contact with " + v.Name}
	})
	for _, n := range numbers {
		if p := piece(t, now, n); p.Tone != Text {
			t.Errorf("%q of now has tone %d", n, p.Tone)
		}
		if p := piece(t, lost, n); p.Tone != Dim || p.Bold {
			t.Errorf("%q of a lost machine has tone %d, bold %v", n, p.Tone, p.Bold)
		}
	}
	for _, name := range []string{"D", "E"} {
		if p := piece(t, lost, name); p.Tone != Text || !p.Bold {
			t.Errorf("the name of drive %s: %+v", name, p)
		}
	}
	// Its agent is there and lists the drives, and only the numbers of the last reading are old.
	trouble := page(func(v *view.Machine) {
		v.Open, v.Read, v.Closed = false, v.Read.Add(-time.Minute), &view.Block{Kind: "trouble", Machine: v.Name, Why: v.Name + ": its counters cannot be read"}
	})
	for text, want := range map[string]Tone{"295 of 930 GiB free": Text, "295": Text, "6.0": Dim} {
		if p := piece(t, trouble, text); p.Tone != want {
			t.Errorf("%q in a trouble has tone %d, want %d", text, p.Tone, want)
		}
	}
	gone := page(func(v *view.Machine) {
		v.Open, v.Lost, v.Closed = false, true, &view.Block{Kind: "silent", Machine: v.Name}
		v.Drives[0].Gone = true
	})
	for _, r := range gone { // beside its name, and over its chart
		for _, p := range r {
			if p.Text == "not there" && (p.Tone != Dim || p.Bold) {
				t.Errorf("what was not there then: %+v", p)
			}
		}
	}
}

// As drawn: a machine that is open is nothing to look at, and a job on its page has a plain ID. A closed one stands out.
func TestWhatStandsOutOnThePageOfAMachine(t *testing.T) {
	s := with("machine").model(t).Draw(120, 30)
	if p := piece(t, s, "Open"); p.Tone != Dim || p.Bold {
		t.Errorf("open: %+v", p)
	}
	if p := piece(t, s, "j142 e2e-smoke: 16 threads, 12 GiB of RAM"); p.Tone != Text || p.Bold {
		t.Errorf("the job: %+v", p)
	}
	m := with("trouble").model(t)
	m.Page, m.Machine = Machine, "lab-1"
	if p := piece(t, m.Draw(120, 30), "Closed: 78 °C"); p.Tone != Bad || !p.Bold {
		t.Errorf("closed: %+v", p)
	}
}

func TestScale(t *testing.T) {
	for v, want := range map[float64]string{64: "64", 15.5: "16", 7.75: "7.8", 3.5: "3.5", 4: "4", 0.96: "1", 99999: "99999", 122880: "120T"} {
		if got := scale(v*8, 8); got != want {
			t.Errorf("%g: %s, want %s", v, got, want)
		}
	}
}

// curveless is the answer of a controller that does not know the question.
type curveless struct{ error }

func (curveless) Unknown() bool { return true }

func TestWhenItAsksForCurves(t *testing.T) {
	m := start(t, "screen-main")
	m.Span = 1
	var last [2]question
	now := here
	ask := func(name string, m Model, want bool) question {
		t.Helper()
		q, due := m.due(last, now)
		if due != want {
			t.Errorf("%s: asks %v", name, due)
		}
		if due {
			i := 0
			if m.Page == Machine {
				i = 1
			}
			last[i] = q
		}
		return q
	}
	ask("no answer yet", Model{}, false)
	ask("the first answer", m, true)
	ask("at once again", m, false)
	at := func(m Model, d time.Duration) Model { // the controller goes on
		a := *m.Data
		a.Made = a.Made.Add(d)
		m.Data = &a
		return m
	}
	now = now.Add(5 * time.Second)
	ask("a new minute, but too soon", at(m, 60*time.Second), false)
	now = now.Add(5 * time.Second)
	ask("the minute is not stored yet", at(m, 54*time.Second), false)
	ask("a new minute", at(m, 55*time.Second), true)
	m = at(m, 55*time.Second)

	page, _ := press(m, 120, 30, KeyTab, KeyEnter)
	if q := ask("a page", page, true); q.machine != "win-1" || q.span != 1 {
		t.Errorf("%+v", q)
	}
	page = page.recall(past{question: question{machine: "linux-1", span: 1}, data: &view.Answer{}})
	page = page.recall(past{question: question{machine: "win-1", span: 2}, data: &view.Answer{}})
	if page.Course != nil {
		t.Error("the numbers of another page are shown")
	}
	page = page.recall(past{question: question{machine: "win-1", span: 1}, err: errors.New("late")})
	ask("it failed", page, false)
	now = now.Add(time.Minute)
	ask("it failed a minute ago", at(page, time.Minute), true)
	page = page.recall(past{question: question{machine: "win-1", span: 1}, data: &view.Answer{}})
	if page.Course == nil || page.NoCourse != nil {
		t.Error("the numbers of the page are not shown")
	}
	next, _ := page.Press(KeyRight)
	for span := range view.Spans { // a question that failed comes again soon, also where new numbers come only each quarter of an hour
		m, was := page, last
		m.Span, m.Course = span, nil
		last[1] = question{machine: "win-1", span: span, end: m.newest(span), at: now}
		failed := m.recall(past{question: last[1], err: errors.New("cut")})
		now = now.Add(9 * time.Second)
		ask(fmt.Sprint("9 s after it failed, ", span), failed, false)
		// The connection was lost for a moment: nothing is on the page, so it asks at once.
		again := failed.hear(news{err: errors.New("cut")}, here).hear(news{data: failed.Data}, here)
		says(t, "an answer again", again.fit(120, 40).Draw(120, 40).Text(), "Asking for the last", "!!cannot be read")
		saved := last
		ask(fmt.Sprint("connected again, ", span), again, true)
		last, now = saved, now.Add(time.Second)
		ask(fmt.Sprint("10 s after it failed, ", span), failed, true)
		// Old numbers with the reason why there are no newer ones stay until the next answer.
		failed.Course = &view.Answer{}
		again = failed.hear(news{err: errors.New("cut")}, here).hear(news{data: failed.Data}, here)
		last = saved
		if ask("old numbers", again, true); again.NoCourse == nil {
			t.Error("old numbers stand there as if they were new")
		}
		last, now = was, now.Add(-10*time.Second)
	}
	if q := ask("another time", next, true); q.span != 2 {
		t.Errorf("%+v", q)
	}
	next = next.recall(past{question: question{machine: "win-1", span: 2}, data: &view.Answer{}})
	now = now.Add(time.Minute)
	ask("a minute later of a day", at(next, time.Minute), false)
	now = now.Add(12 * time.Minute)
	ask("a quarter later of a day", at(next, 15*time.Minute), true)

	help, _ := m.Press(KeyHelp)
	ask("on another page", at(help, time.Hour), false)
	away := m.hear(news{err: errors.New("cut")}, here)
	ask("nobody answers", away, false)

	older := m.recall(past{err: fmt.Errorf("asked: %w", curveless{errors.New("there is nothing to read with the name curves")})})
	ask("an older controller", at(older, time.Hour), false)
	a := answer(t, "screen-main")
	if older = older.take(a, here); !older.NoCurves {
		t.Error("the same controller is asked again")
	}
	a = answer(t, "screen-main")
	a.Controller.Version = "0.5.0"
	if older = older.take(a, here); older.NoCurves {
		t.Error("another controller is not asked")
	}
	if n := m.recall(past{err: errors.New("lost")}); n.NoCurves || n.Hour != nil {
		t.Error("an answer that did not come counts as an older controller")
	}
}
