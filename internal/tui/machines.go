package tui

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// The widths of the chart in the table of the machines, each with the blanks behind it.
const (
	leastChart = 16
	mostChart  = 63 // a cell for each minute
	barWidth   = 12
	shortState = 15 // cells for the state where the window is narrow
)

func round(v float64) string { return strconv.FormatFloat(math.Round(v), 'f', 0, 64) }
func tenth(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }

// whole writes an amount without a digit after the point.
func whole(n, unit int64) string {
	if text := round(float64(n) / float64(unit)); text != "-0" {
		return text
	}
	return "0"
}

// figure writes what is free: with a digit after the point as long as it is below a thousand.
func figure(n, unit int64) string {
	switch {
	case math.Abs(float64(n)/float64(unit)) >= 999.95:
		return whole(n, unit)
	case unit == 1000:
		return view.Threads(n)
	}
	return view.GiB(n)
}

// ---- the drives ----

// roomiest is the drive with the most free space of those that are there.
func roomiest(v *view.Machine) *view.Drive {
	var most *view.Drive
	for i := range v.Drives {
		if d := &v.Drives[i]; !d.Gone && d.Free != nil && (most == nil || *d.Free > *most.Free) {
			most = d
		}
	}
	return most
}

// driveName is the name of a drive: an agent on Windows says d for what people there call D.
func driveName(v *view.Machine, name string) string {
	if v.Kind == view.KindWindows && len(name) == 1 {
		return strings.ToUpper(name)
	}
	return name
}

// placed is the drive on which a job works. One inside another machine works on a drive of that one.
func placed(a *view.Answer, j *view.Job) string {
	text := j.Drive.Name
	if v := machine(a, a.Outermost(j.Machine)); v != nil {
		text = driveName(v, text)
	}
	if j.Drive.Kind != "" {
		text += ", " + view.DriveKind(j.Drive.Kind)
	}
	return text
}

func driveKind(d *view.Drive) string {
	if d.Kind == "" {
		return ""
	}
	return " " + view.DriveKind(d.Kind)
}

// drives names the drives of the machines that have more than one, because the column has room for one figure. A narrow window leaves out the one
// that stands there. A machine is never torn apart: what does not fit into two rows is left out.
func (m Model) drives(width int) [][]Span {
	if m.Away != nil {
		return nil
	}
	head := "  Drives  "
	if width < full {
		head = "  Other Drives  "
	}
	var rows [][]Span
	for i := range m.Data.Machines {
		v := &m.Data.Machines[i]
		if !v.Open || len(v.Drives) < 2 {
			continue
		}
		one := row(strong(Text, v.Name))
		for k := range v.Drives {
			d := &v.Drives[k]
			if width < full && d == roomiest(v) {
				continue
			}
			if len(one) > 1 {
				one = append(one, say(Text, ","))
			}
			one = append(one, say(Text, " "+driveName(v, d.Name)), say(Dim, driveKind(d)+" "))
			switch {
			case d.Gone:
				one = append(one, strong(Bad, "not there"))
			case d.Free == nil:
				one = append(one, say(Dim, "?"))
			default:
				if one = append(one, say(Text, whole(*d.Free, 1<<30))); d.Size > 0 {
					one = append(one, say(Dim, " of "+whole(d.Size, 1<<30)))
				}
			}
		}
		one = cut(one, width-len(head)-2)
		last := len(rows) - 1
		switch {
		case last >= 0 && cells(rows[last])+3+cells(one) <= width-2: // room for the sign that there is more
			rows[last] = append(append(rows[last], space(3)), one...)
		case last < 0:
			rows = append(rows, append(row(say(Dim, head)), one...))
		default:
			rows = append(rows, append(row(space(len(head))), one...))
		}
	}
	return clip(rows, 2, width)
}

// ---- the table ----

// sizes are the widths of the columns that change with the window.
type sizes struct{ name, figure, chart, last int }

// sizes gives what is left to the longest name first, then to the chart, then to the status.
func (m Model) sizes(width int) sizes {
	s, left := sizes{name: 16, figure: 14, chart: leastChart, last: 20}, width-full
	switch {
	case width < full:
		s, left = sizes{name: 15, figure: 13}, width-leastWidth
		if left >= leastChart && !m.NoCurves {
			s.chart, left = leastChart, left-leastChart
		}
	case m.NoCurves:
		s.chart, left = 0, left+leastChart
	}
	need := 0
	for i := range m.Data.Machines {
		need = max(need, cells(label(&m.Data.Machines[i]))+1)
	}
	more := min(left, max(0, need-s.name))
	s.name, left = s.name+more, left-more
	if s.chart > 0 {
		more = min(left, mostChart-s.chart)
		s.chart, left = s.chart+more, left-more
	}
	s.last += left
	return s
}

// label is the ID and the name of a machine, further in when it is inside another.
func label(v *view.Machine) []Span {
	r := row(space(2 * min(1, len(v.Parent))))
	if v.ID != "" {
		r = append(r, say(Dim, v.ID+" "))
	}
	return append(r, strong(Text, v.Name))
}

// named fits the label into the column. A long name stands alone, with the ID in the row below it; that of a machine inside another leaves out
// what is the name of the one around it.
func named(v *view.Machine, width int) (first []Span, below string) {
	if first = label(v); cells(first) < width {
		return first, ""
	}
	if rest, ok := strings.CutPrefix(v.Name, v.Parent+"/"); ok && v.Parent != "" {
		short := *v
		short.Name = "…/" + rest
		if first = label(&short); cells(first) < width {
			return first, ""
		}
	}
	alone := *v
	alone.ID = ""
	return cut(label(&alone), width-1), v.ID
}

func (m Model) columns(width int) []column {
	s := m.sizes(width)
	cpu, ram, disk := unitCPU, unitRAM, unitDisk
	if width < full {
		cpu, ram, disk = "CPU", "RAM", "Disk"
	}
	cols := []column{{width: 2}, {head: "Machine", width: s.name}, {head: "IP Address", width: 16}, {head: "Ping", width: 7, right: true}, {width: 1},
		{head: cpu, width: s.figure}, {head: ram, width: s.figure}, {head: disk, width: s.figure}}
	if s.chart > 0 {
		cols = append(cols, column{head: "CPU, Last Hour", width: s.chart})
	}
	if width >= full {
		return append(cols, column{head: "Status", width: s.last})
	}
	return append(cols, column{width: s.last})
}

// machines draws the table: the heading, and two rows for each machine. In the first is what is free, in the second how the whole is shared.
func (m Model) machines(width int) (head []Span, rows [][]Span) {
	s, cols, wide := m.sizes(width), m.columns(width), width >= full
	var lines []line
	for i := range m.Data.Machines {
		v := &m.Data.Machines[i]
		state, _ := m.state(v, !wide)
		if wide && len(state) < 2 {
			state = append(state, m.commit(v, s.last))
		}
		name, id := named(v, s.name)
		where, ping := row(say(Text, v.Address)), row(m.ping(v))
		if v.Parent != "" {
			where = row(say(Dim, "in "+called(m.Data, v.Parent)))
		}
		speed, unit := m.speed(v)
		first := [][]Span{nil, name, where, ping, nil}
		second := [][]Span{nil, nil, speed, unit, nil}
		in := space(2 * min(1, len(v.Parent)))
		switch {
		case wide && id != "":
			second[1] = row(in, say(Dim, id))
		case !wide:
			second[1], second[2] = nil, row(state[0])
			switch n := cells(speed); {
			case id != "" && n > 0 && cells(row(in, say(Dim, id+" ")))+n < s.name:
				second[1] = append(row(in, say(Dim, id+" ")), speed...)
			case id != "":
				second[1] = row(in, say(Dim, id))
			case n > 0:
				second[1] = append(row(space(min(3, s.name-1-n))), speed...)
			}
		}
		for _, f := range m.figures(v, s.figure) {
			first, second = append(first, f[0]), append(second, f[1])
		}
		if s.chart > 0 {
			drawn := [][]Span{row(say(Dim, "No numbers")), nil}
			if !v.Read.IsZero() {
				drawn = m.hour(v.Name, s.chart-3)
			}
			first, second = append(first, drawn[0]), append(second, drawn[1])
		}
		if wide {
			first, second = append(first, row(state[0])), append(second, row(state[1]))
		} else {
			first, second = append(first, nil), append(second, nil)
		}
		faint := !v.Open || m.Away != nil
		here := m.Focus == Machines && m.Away == nil && v.Name == m.Machine
		first[0] = mark(here)
		lines = append(lines, line{cells: first, selected: here, faint: faint}, line{cells: second, faint: faint})
	}
	rows = table(cols, lines)
	return rows[0], rows[1:]
}

// figures are the three columns of a machine: for each what is free of all, and the bar.
func (m Model) figures(v *view.Machine, width int) (out [3][2][]Span) {
	known := !v.Read.IsZero()
	text := func(free, total, unit int64, write func(n, unit int64) string) []Span {
		of := ""
		if total > 0 {
			of = " of " + whole(total, unit)
		}
		switch {
		case m.Away != nil:
			return row(say(Dim, "Unknown"))
		case !v.Open && !known:
			return row(say(Dim, "None of ?"))
		case !v.Open:
			return row(say(Dim, "None"+of))
		}
		n := strong(Text, write(free, unit))
		if free < 0 { // more is given away than there is
			n.Tone = Bad
		}
		if view.Cells(n.Text+of) >= width {
			return row(n)
		}
		return row(n, say(Dim, of))
	}
	out[0][0] = text(v.Free.CPU, v.Total.CPU, 1000, figure)
	out[1][0] = text(v.Free.Mem, v.Total.Mem, 1<<30, figure)
	if known {
		out[0][1] = bar(barWidth, v.Reserve.CPU, v.Outside.CPU, v.Held.CPU, v.Total.CPU)
		out[1][1] = bar(barWidth, v.Reserve.Mem, v.Outside.Mem, v.Held.Mem, v.Total.Mem)
	}
	// Of a disk is known what is used and what is free, and nothing about who uses it.
	switch free, size := disk(v); {
	case free == nil && known && len(v.Drives) > 0 && v.Open && m.Away == nil:
		out[2][0] = row(strong(Bad, "not there"))
	case free == nil && known:
	case free == nil:
		out[2][0] = text(0, 0, 1<<30, whole)
	default:
		if out[2][0] = text(*free, size, 1<<30, whole); size > 0 && known {
			out[2][1] = bar(barWidth, 0, size-*free, 0, size)
		}
	}
	return out
}

// disk is the drive of a machine with the most free space, or the only disk that an agent without a list tells of. size 0: not known.
func disk(v *view.Machine) (free *int64, size int64) {
	if d := roomiest(v); d != nil {
		return d.Free, d.Size
	}
	if len(v.Drives) > 0 {
		return nil, 0
	}
	return v.Disk, v.DiskSize
}

// commit is what Windows can still promise, in at most width cells.
func (m Model) commit(v *view.Machine, width int) Span {
	if v.Kind != view.KindWindows || !v.Open || v.Read.IsZero() || m.Away != nil || v.Total.Commit <= 0 {
		return Span{}
	}
	s := say(Dim, "Commit "+figure(v.Free.Commit, 1<<30))
	if v.Free.Commit < 0 {
		s.Tone = Bad
	}
	if of := " of " + whole(v.Total.Commit, 1<<30); view.Cells(s.Text+of) <= width {
		s.Text += of
	}
	return s
}

// ---- below the table ----

// reason is why a machine is closed, in more words than its state has.
type reason struct {
	text string
	lost bool // nothing comes from its agent
}

func (r reason) row(name string) []Span {
	if r.lost {
		return row(strong(Text, name), say(Text, " "+r.text))
	}
	return row(say(Text, name+": "), say(Dim, r.text))
}

// reasons are those of a machine. room is the width of the column that has its state: what fits there is not said again.
func (m Model) reasons(v *view.Machine, room int) (all []reason) {
	if m.Away != nil {
		return nil
	}
	more := func(text string) { all = append(all, reason{text: text}) }
	_, why := m.state(v, room == 0)
	needs := v.Outdated && v.Update != ""
	if needs {
		more("its agent is " + v.Agent + ", needs " + v.Update)
	}
	if why != "" && view.Cells("Closed: "+why) >= room && !(needs && why == "its agent needs an update") {
		more(why)
	}
	if v.Closed == nil {
		return all
	}
	if v.Closed.Kind == "silent" && v.Gone() && v.Parent == "" && !(unheard(v) && m.restarted()) {
		all = append(all, reason{"no contact: it is off, asleep, nobody is signed in there, or its network or agent is down", true})
	}
	if v.Untested {
		more("not tested yet: dmc agent add " + v.Name)
	}
	if v.Paused && v.Closed.Kind != "paused" {
		until := "dmc resume"
		if !v.PausedUntil.IsZero() {
			until = day(v.PausedUntil, m.Data.Made.In(zone(m.Data)), "15:04")
		}
		more("paused too, until " + until)
	}
	return all
}

// allReasons are those of all machines, below the table.
func (m Model) allReasons(width int) (rows [][]Span) {
	room := 0
	if width >= full {
		room = m.sizes(width).last
	}
	for i := range m.Data.Machines {
		v := &m.Data.Machines[i]
		for _, r := range m.reasons(v, room) {
			rows = append(rows, indent(2, flow(width-2, r.row(v.Name)...))...)
		}
	}
	return rows
}

// callers names the jobs that go on although the computer of their command is lost: nobody there will say so.
func (m Model) callers(width int) (rows [][]Span) {
	if m.Away != nil {
		return nil
	}
	marked := m.marked()
	for i := range m.Data.Running {
		j := &m.Data.Running[i]
		from := machine(m.Data, m.Data.Outermost(j.From))
		if j.Cut.IsZero() || !j.Suspended.IsZero() || j == marked || from == nil || !from.Gone() {
			continue
		}
		then := "It runs on to its end" + stays(m.Data, j) + "."
		if !j.Suspends.IsZero() {
			then = "It is suspended at " + view.Clock(j.Suspends, m.now(), zone(m.Data)) + " if nobody comes back."
		}
		rows = append(rows, flow(width-2, strong(Text, j.ID), say(Text, " its command was on "+j.From+". "+then+" dmc attach "+j.ID+" connects again"))...)
	}
	return indent(2, clip(rows, 3, width-2))
}

// older names the agents to update in one row. One that is too old for jobs is not among them: it stands with the reasons.
func (m Model) older(width int) [][]Span {
	var names []string
	version := ""
	for _, v := range m.Data.Machines {
		if v.Update != "" && !v.Outdated {
			names, version = append(names, v.Name+" ("+v.Agent+")"), v.Update
		}
	}
	if names == nil || m.Away != nil {
		return nil
	}
	return indent(2, [][]Span{cut(row(say(Text, "Agents to update to "+version+": "), say(Dim, strings.Join(names, ", "))), width-2)})
}

// newest is where the time of the Curves ends that the controller has now: the last minute, or the last quarter of an hour, that is surely stored.
func (m Model) newest(span int) time.Time {
	every := time.Minute
	if view.Spans[span].Step >= 900 {
		every = 15 * time.Minute
	}
	return m.Data.Made.Add(-2 * limit(m.Data, "tick", 5*time.Second)).Truncate(every)
}

// part is what the title of a list says when not all of it is shown: n entries behind the first from ones.
func part(n, from, all int, what string) string {
	text := fmt.Sprintf("%d to %d of %s", from+1, from+n, what)
	if n == 1 {
		text = fmt.Sprintf("%d of %s", from+1, what)
	}
	switch down := from+n < all; {
	case from > 0 && down:
		return text + ", PgUp PgDn for more"
	case down:
		return text + ", PgDn for more"
	}
	return text + ", PgUp for more"
}
