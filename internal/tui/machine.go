package tui

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// tall is the number of rows from which on the charts are higher.
const tall = 40

// spans are the names of view.Spans.
var spans = [len(view.Spans)]string{"Hour", "6 Hours", "24 Hours", "7 Days"}

// machinePage is the page of one machine, without the header and the keys: what it is for, who has seats there, and how it was used.
func (m Model) machinePage(width, height int) [][]Span {
	var rows [][]Span
	add := func(more ...[]Span) { rows = append(rows, more...) }
	add(m.fromThen(width)...)
	if m.Data == nil || machine(m.Data, m.Machine) == nil {
		return append(rows, row(say(Text, "Nothing is known of "+m.Machine+".")))
	}
	v := machine(m.Data, m.Machine)
	name := v.Name
	if v.ID != "" {
		name = v.ID + " " + name
	}
	add(title(width, name, m.standing(v)...))
	for _, r := range m.reasons(v, 0) {
		add(flow(min(width, readable), say(Text, upper(r.text)))...)
	}
	add(m.facts(width, v)...)
	add(nil)

	in := strings.ToLower(spans[m.Span])
	c := curve(m.Course, v.Name)
	charts := m.charts(v, c)
	var notes [][]Span
	switch {
	case m.NoCurves:
		notes, charts = [][]Span{row(say(Text, "The controller is older and does not say how it was. Update it to see this."))}, nil
	case m.NoCourse != nil:
		notes = flow(width, strong(Bad, "The last hours cannot be read:"), say(Text, " "+m.NoCourse.Error()))
	case m.Course == nil && m.Away != nil:
		notes = [][]Span{row(say(Text, "Not known now."))}
	case m.Course == nil:
		notes = [][]Span{row(say(Text, "Asking for the last "+in+"."))}
	case charts == nil:
		notes = [][]Span{row(say(Text, "Nothing is known of this time yet."))}
	}
	if charts == nil {
		return append(append(rows, title(width, "Last "+spans[m.Span])), notes...)
	}
	other := Span{Text: strings.Repeat("█", 3), Tone: Chart}
	if m.coarse(true) {
		other.Text = strings.Repeat(parts[1].char, 3)
	}
	add(title(width, "Last "+spans[m.Span], other, say(Dim, " "+parts[1].name), space(2), Span{Text: strings.Repeat("█", 3), Tone: Held}, say(Dim, " "+parts[2].name)))
	add(notes...)
	if gap := m.gap(c); gap != "" {
		add(row(say(Text, gap)))
	}
	// As high as there is room for. When even the lowest do not fit, the page is longer than the window.
	high := 4
	across := max(2, min(len(charts), (width+4)/62))
	for _, h := range []int{10, 6} {
		lines := (len(charts) + across - 1) / across
		if (h < 10 || height >= tall) && len(rows)+lines*(h+2)+lines-1 <= height-2 {
			high = h
			break
		}
	}
	return append(rows, m.drawn(c, charts, width, across, high)...)
}

// fromThen is the top of a page: a blank row, or that its numbers are old.
func (m Model) fromThen(width int) [][]Span {
	if m.Away == nil || m.Data == nil {
		return [][]Span{nil}
	}
	return append(flow(width, strong(Bad, "The controller has not answered since "+day(m.Data.Made, m.now(), "15:04:05")+"."), say(Text, " This is from then."+m.next())), m.why(width))
}

// standing is what the title says about the machine: its state, and where it is.
func (m Model) standing(v *view.Machine) []Span {
	state, why := m.state(v, false)
	out := row(state[0])
	if v.Open { // the usual, so it does not stand out
		out = row(say(Dim, state[0].Text))
	}
	also := func(text string) { out = append(out, say(Dim, ", "+text)) }
	if !v.Open {
		for _, s := range state[1:] {
			if s.Text != why {
				also(strings.ToLower(s.Text[:1]) + s.Text[1:])
			}
		}
	}
	if v.Parent != "" {
		also("in " + called(m.Data, v.Parent))
		return out
	}
	if v.Address != "" {
		also(v.Address)
	}
	switch ping := m.ping(v).Text; {
	case ping == "?" || v.Gone():
	case v.Name == m.Data.Controller.Machine:
		also("here")
	default:
		also("ping " + ping)
	}
	return out
}

func (m Model) facts(width int, v *view.Machine) (rows [][]Span) {
	about := func(what string, value ...Span) { rows = append(rows, fact(width, 18, what, value...)...) }
	if text := takes(m.Data, v); text != "" {
		about("Takes", say(Text, text))
	}
	past, gone := silent(m.Data, v), unseen(m.Data, v)
	room := func(free *int64, size int64) []Span {
		text := "not known"
		switch {
		case free == nil:
		case size <= 0:
			text = whole(*free, 1<<30) + " GiB free"
		default:
			text = whole(*free, 1<<30) + " of " + whole(size, 1<<30) + " GiB free"
		}
		return row(then(gone, say(Text, text)))
	}
	if len(v.Drives) > 0 {
		var all []Span
		for i := range v.Drives {
			d := &v.Drives[i]
			if i > 0 {
				all = append(all, say(Text, "; "))
			}
			all = append(all, strong(Text, driveName(v, d.Name)), say(Text, driveKind(d)+", "))
			if d.Gone {
				all = append(all, then(gone, strong(Bad, "not there")))
			} else {
				all = append(all, room(d.Free, d.Size)...)
			}
		}
		if len(v.Drives) == 1 {
			about("Disk", all...)
		} else {
			about("Drives for Jobs", append(all, say(Text, ". A job gets the first one that fits"))...)
		}
	} else if unlisted(v) {
		about("Disk", say(Text, "not known now"))
	} else if v.Disk != nil {
		about("Disk", room(v.Disk, v.DiskSize)...)
	}
	known := !v.Read.IsZero()
	if v.Kind == view.KindWindows && known && v.Total.Commit > 0 {
		free := strong(Text, figure(v.Free.Commit, 1<<30))
		if v.Free.Commit < 0 {
			free.Tone = Bad
		}
		about("Commit", then(past, free), then(past, say(Text, " of "+whole(v.Total.Commit, 1<<30)+" GiB free")), say(Text, ". It can run out while RAM is still free"))
	}
	if v.MaxTempC > 0 && known && v.TempC > 0 {
		about("Temperature", then(past, say(Text, fmt.Sprintf("%.0f °C, limit %.0f", v.TempC, v.MaxTempC))))
	}
	what := "Holding Seats"
	for i := range m.Data.Running {
		j := &m.Data.Running[i]
		if !within(m.Data, on(j), v.Name) {
			continue
		}
		given := j.Asked
		if j.Given != nil {
			given = *j.Given
		}
		in := ""
		if on(j) != v.Name {
			in = " in " + on(j)
		}
		about(what, say(Text, j.ID+" "+j.Name+in+": "+threads(given.CPU)+", "+gib(given.Mem)+" of RAM"))
		what = ""
	}
	if what != "" {
		about(what, say(Text, "None"))
	}
	return rows
}

// unseen: also what is known of the drives of the machine is old. In a trouble its agent has listed them all the same.
func unseen(a *view.Answer, v *view.Machine) bool {
	return silent(a, v) && !(v.Closed != nil && v.Closed.Kind == "trouble")
}

// then is a number, dim when it is old: only new ones stand out.
func then(old bool, s Span) Span {
	if old {
		s.Tone, s.Bold = Dim, false
	}
	return s
}

// unlisted: the machine is in trouble, and there is no list of its drives. Then Disk is from the last reading before that.
func unlisted(v *view.Machine) bool {
	return len(v.Drives) == 0 && v.Closed != nil && v.Closed.Kind == "trouble"
}

// within tells whether a machine is the other one or inside it.
func within(a *view.Answer, name, around string) bool {
	for range len(a.Machines) + 1 { // no longer way, whatever the answer says
		if name == around {
			return true
		}
		v := machine(a, name)
		if v == nil || v.Parent == "" {
			return false
		}
		name = v.Parent
	}
	return false
}

// takes says for which jobs the runners of a machine are.
func takes(a *view.Answer, v *view.Machine) string {
	var all []string
	for _, r := range a.Runners {
		if r.Machine != v.Name {
			continue
		}
		text, also := "Jobs", []string(nil)
		for _, l := range r.Labels {
			switch l {
			case "linux":
				text = "Linux jobs"
			case "windows":
				text = "Windows jobs"
			case "x64": // which all are
			case "docker":
				also = append(also, "Docker")
			case "kvm", "wsl":
				also = append(also, strings.ToUpper(l))
			default:
				also = append(also, l)
			}
		}
		if also != nil {
			text += ", also with " + listed(also)
		}
		if r.Exclusive != "" {
			text = "Only jobs that ask for " + r.Exclusive
		}
		if !slices.Contains(all, text) {
			all = append(all, text)
		}
	}
	return strings.Join(all, "; ")
}

// graph is one chart of the page.
type graph struct {
	name  string
	now   []Span
	taken *view.Taken
	unit  int64
}

// charts are those of which something is known in that time.
func (m Model) charts(v *view.Machine, c *view.Curve) (all []graph) {
	if c == nil || c.Step <= 0 {
		return nil
	}
	free := func(n, total, unit int64) []Span {
		switch f := strong(Text, figure(n, unit)); {
		case v.Read.IsZero():
			return row(say(Dim, "No numbers"))
		case !v.Open:
			return row(say(Dim, "None of "+whole(total, unit)+" free"))
		default:
			if n < 0 {
				f.Tone = Bad
			}
			return row(f, say(Dim, " of "+whole(total, unit)+" free"))
		}
	}
	if !flat(c.CPU) {
		all = append(all, graph{unitCPU, free(v.Free.CPU, v.Total.CPU, 1000), c.CPU, 1000})
	}
	if !flat(c.Mem) {
		all = append(all, graph{unitRAM, free(v.Free.Mem, v.Total.Mem, 1<<30), c.Mem, 1 << 30})
	}
	for _, d := range c.Drives {
		t := &view.Taken{Total: d.Size, Outside: make([]int64, len(d.Free))}
		for i, n := range d.Free {
			if t.Outside[i] = -1; n >= 0 {
				t.Outside[i] = max(d.Size-n, 0)
			}
		}
		if flat(t) {
			continue
		}
		g := graph{name: "Drive " + driveName(v, d.Name) + " (GiB)", taken: t, unit: 1 << 30}
		left, size := (*int64)(nil), int64(0)
		if at := slices.IndexFunc(v.Drives, func(o view.Drive) bool { return o.Name == d.Name && !o.Gone }); at >= 0 {
			left, size = v.Drives[at].Free, v.Drives[at].Size
		}
		if d.Name == "" {
			if g.name = unitDisk; len(v.Drives) == 0 && !unlisted(v) {
				left, size = v.Disk, v.DiskSize
			}
		}
		switch {
		case left == nil && d.Name == "" && !unlisted(v): // the agent lists its drives now
		case left == nil && len(v.Drives) == 0: // the machine cannot be read, or its agent no longer lists them
			g.now = row(say(Dim, "Not known now"))
		case left == nil:
			g.now = row(then(unseen(m.Data, v), strong(Bad, "not there")))
		case size > 0:
			g.now = row(then(unseen(m.Data, v), strong(Text, whole(*left, 1<<30))), say(Dim, " of "+whole(size, 1<<30)+" free"))
		default:
			g.now = row(then(unseen(m.Data, v), strong(Text, whole(*left, 1<<30))), say(Dim, " free"))
		}
		all = append(all, g)
	}
	return all
}

// drawn puts the charts beside each other, so many across: over each its name and what is free now, on its left what its height stands for, and
// below it the time.
func (m Model) drawn(c *view.Curve, all []graph, width, across, high int) (rows [][]Span) {
	plot := min(96, (width+4)/across-14)
	for ; len(all) > 0; all = all[min(across, len(all)):] {
		if rows != nil {
			rows = append(rows, nil)
		}
		block := make([][]Span, high+2)
		for i, g := range all[:min(across, len(all))] {
			put := func(r int, s ...Span) {
				if i > 0 {
					block[r] = append(block[r], space(i*(plot+14)-cells(block[r])))
				}
				block[r] = append(block[r], s...)
			}
			now := cells(g.now)
			put(0, append(fill(cut(row(strong(Text, g.name)), plot+5-now), plot+6-now), g.now...)...)
			for r, line := range m.chart(points(plot, g.taken), g.taken.Total, high, true) {
				text := ""
				switch r {
				case 0:
					text = scale(float64(g.taken.Total), float64(g.unit))
				case high / 2:
					text = scale(float64(g.taken.Total)/2, float64(g.unit))
				}
				put(r+1, append(row(say(Dim, fmt.Sprintf("%5s ", text))), line...)...)
			}
			put(high+1, say(Dim, "      "+m.times(c, len(g.taken.Outside), plot)))
		}
		rows = append(rows, block...)
	}
	return rows
}

// times are four times below a chart: its start, its end and two between them, each beginning where it was.
func (m Model) times(c *view.Curve, steps, plot int) string {
	layout := "15:04"
	if view.Spans[m.Span].Long > 24*3600 {
		layout = "02/01"
	}
	text := ""
	for k := range 4 {
		at := int(math.Round(float64(k*(plot-5)) / 3))
		text += strings.Repeat(" ", max(0, at-len(text))) + c.From.Add(time.Duration(int64(steps)*int64(k)/3*c.Step+int64(steps)*int64(k)%3*c.Step/3)*time.Second).In(zone(m.Data)).Format(layout)
	}
	return text
}

// gap says when nothing was reported for two steps or more: the longest time with something known before it.
func (m Model) gap(c *view.Curve) string {
	t := c.CPU
	if flat(t) {
		t = c.Mem
	}
	if flat(t) {
		return ""
	}
	from, long, start, before := 0, 1, -1, false
	for i, v := range append(slices.Clone(t.Outside), 0) {
		switch {
		case v < 0 && start < 0 && before:
			start = i
		case v >= 0:
			if start >= 0 && i-start > long {
				from, long = start, i-start
			}
			start, before = -1, true
		}
	}
	if long < 2 {
		return ""
	}
	clock := func(step int) string {
		return day(c.From.Add(time.Duration(int64(step)*c.Step)*time.Second), m.Data.Made.In(zone(m.Data)), "15:04")
	}
	if from+long == len(t.Outside) {
		return "Nothing was reported since " + clock(from) + "."
	}
	return "Nothing was reported from " + clock(from) + " to " + clock(from+long) + "."
}
