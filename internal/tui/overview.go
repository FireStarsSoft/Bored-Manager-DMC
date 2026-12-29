package tui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// plan is how the rows of the Overview are given away.
type plan struct {
	notes    [][]Span // above the machines
	head     []Span   // of the table of machines
	machines [][]Span // two rows for each
	drives   [][]Span
	reasons  [][]Span // of closed machines, in full
	older    [][]Span // the agents that are older than the controller
	empty    [2][][]Span
	rows     [3]int   // of each List: the entries that are shown
	top      [3]int   // likewise: the first of them
	details  [][]Span // of the selected job, when there is more to say than its line has
	callers  [][]Span // the jobs whose callers are lost
	strays   [][]Span
	airy     bool // blank rows around the notes
	blanks   bool // blank rows between the sections
	foot     bool // a blank row above the keys
}

// extra counts the rows that can be left out.
func (p *plan) extra() int {
	n := len(p.drives) + len(p.reasons) + len(p.older) + len(p.details) + len(p.callers)
	if p.strays != nil {
		n += len(p.strays) + 1
	}
	if p.blanks {
		n += 2
		if p.strays != nil {
			n++
		}
	}
	if p.airy {
		n += 2
	}
	if p.foot {
		n++
	}
	return n
}

// plan gives the machines all the rows that they need, because they decide what can run, and the two lists the rest. When little is
// left for the lists, everything else goes, one after the other, and at last machines.
func (m Model) plan(width, height int) plan {
	var p plan
	if p.notes = m.notes(width); m.Data == nil {
		return p
	}
	p.head, p.machines = m.machines(width)
	p.drives, p.reasons = m.drives(width), m.allReasons(width)
	p.details, p.callers, p.strays = m.selected(width), m.callers(width), m.strays(width)
	p.airy, p.blanks, p.foot = m.restarted(), true, true
	need := m.lengths()
	fixed := 1 + len(p.notes) + 2 + len(p.machines) + 2 + 1 // header, notes, machines, two titles, keys
	for l := range p.empty {
		if need[l] > 0 {
			fixed++ // the heading of the table
		} else {
			p.empty[l] = m.empty(List(l), width)
			fixed += len(p.empty[l])
		}
	}
	// An agent may stay older for weeks, so that is said only where nothing else needs the room.
	if p.older = m.older(width); height-fixed-p.extra() < need[Running]+need[Waiting] {
		p.older = nil
	}
	some := func(n int) int { return min(need[Running], n) + min(need[Waiting], n) }
	for _, less := range []func(){
		func() { p.foot = false },
		func() { p.strays = clip(p.strays, 1, width) },
		func() { p.strays = nil },
		func() { p.airy = false },
		func() { p.blanks = false },
		func() { p.drives = nil },
		func() { p.reasons = nil },
		func() { p.callers = nil },
		func() {
			if p.details = p.details[:min(1, len(p.details))]; m.marked() != nil { // what becomes of it says more than what it is
				p.details = m.brief(m.marked(), width)
			}
		},
		func() { p.details = nil },
	} {
		if height-fixed-p.extra() >= some(3) {
			break
		}
		less()
	}
	room := height - fixed - p.extra()
	for len(p.notes) > 1 && room < some(1) {
		p.notes, room = p.notes[:len(p.notes)-1], room+1
	}
	p.rows[Machines] = need[Machines]
	for p.rows[Machines] > 1 && room < some(1) {
		p.rows[Machines], room = p.rows[Machines]-1, room+2
	}
	room = max(room, 0)
	p.rows[Running] = min(need[Running], (room+1)/2)
	p.rows[Waiting] = min(need[Waiting], room-p.rows[Running])
	p.rows[Running] = min(need[Running], room-p.rows[Waiting])
	for l, n := range p.rows {
		top := m.Top[l]
		if at := m.at(); at >= 0 && List(l) == m.Focus && m.Away == nil {
			top = min(max(top, at-n+1), at)
		}
		p.top[l] = min(max(top, 0), need[l]-n)
	}
	return p
}

func (m Model) overview(width, height int) [][]Span {
	p := m.plan(width, height)
	rows := [][]Span{m.header(width)}
	add := func(more ...[]Span) { rows = append(rows, more...) }
	gap := func(yes bool) {
		if yes {
			add(nil)
		}
	}
	keys := []hint{{key: "?", does: "Help"}, {key: "q", does: "Quit"}}
	gap(p.airy)
	add(p.notes...)
	gap(p.airy)
	if m.Data != nil {
		var right []Span
		if width >= full {
			right = legend()
		}
		name, n, from := "Machines, free of total", p.rows[Machines], p.top[Machines]
		if all := len(m.Data.Machines); n < all {
			name = "Machines, " + part(n, from, all, fmt.Sprint(all))
		}
		add(title(width, name, right...))
		add(p.head)
		add(p.machines[2*from:][:2*n]...)
		add(p.drives...)
		add(p.reasons...)
		add(p.older...)
		gap(p.blanks)
		add(title(width, "Running", say(Dim, m.about(Running, &p))))
		add(p.empty[Running]...)
		add(m.running(width, &p)...)
		if m.Focus == Running {
			add(p.details...)
		}
		add(p.callers...)
		gap(p.blanks)
		add(title(width, "Waiting", say(Dim, m.about(Waiting, &p))))
		add(p.empty[Waiting]...)
		add(m.waiting(width, &p)...)
		if m.Focus == Waiting {
			add(p.details...)
		}
		if p.strays != nil {
			gap(p.blanks)
			add(title(width, "Without a Seat", say(Dim, m.countStrays())))
			add(p.strays...)
		}
		keys = m.keys(&p)
	}
	for len(rows) < height-1 {
		add(nil)
	}
	return append(rows[:height-1], footer(width, keys...))
}

func (m Model) keys(p *plan) []hint {
	var h []hint
	need, lists := m.lengths(), 0
	for _, n := range need {
		lists += min(n, 1)
	}
	if lists > 0 {
		h = append(h, hint{key: "↑ ↓", does: "Select"})
		if p.rows != need {
			h = append(h, hint{key: "PgUp PgDn", does: "Scroll"})
		}
		if m.Away == nil {
			h = append(h, hint{key: "Enter", does: "Details"})
		}
		if lists > 1 {
			h = append(h, hint{key: "Tab", does: "Next List"})
		}
	}
	if m.Away == nil {
		h = append(h, hint{key: "+ −", does: "Refresh Rate", least: true})
	}
	return append(h, hint{key: "?", does: "Help"}, hint{key: "q", does: "Quit"})
}

// ---- above the machines ----

// restarted: the controller has not run for long, and a machine is still closed because of that.
func (m Model) restarted() bool {
	return m.Away == nil && m.Data != nil && m.uptime() < limit(m.Data, "warm_boot", 5*time.Minute) &&
		slices.ContainsFunc(m.Data.Machines, func(v view.Machine) bool {
			return !v.Open && (v.Read.IsZero() || v.Closed != nil && v.Closed.Kind == "resting")
		})
}

func (m Model) uptime() time.Duration { return m.Data.Made.Sub(m.Data.Controller.Started) }

// final: the source does not try again.
func (m Model) final() bool {
	var f interface{ Final() bool }
	return errors.As(m.Away, &f) && f.Final()
}

func (m Model) next() string {
	switch s := (m.Next.Sub(m.Now) + time.Second - 1) / time.Second; {
	case m.final():
		return " Start the screen again."
	case m.Next.IsZero() || s <= 0:
		return " The next try is now."
	case s == 1:
		return " The next try is in 1 second."
	default:
		return fmt.Sprintf(" The next try is in %d seconds.", s)
	}
}

// why is the reason that there is no answer, in one row.
func (m Model) why(width int) []Span { return cut(row(say(Dim, m.Away.Error())), width) }

func (m Model) notes(width int) [][]Span {
	switch {
	case m.Data == nil && m.Away == nil:
		return [][]Span{row(say(Text, "Asking the controller."))}
	case m.Data == nil:
		what := "The controller has not answered yet."
		if m.final() {
			what = "The controller refuses this screen."
		}
		return append(flow(width, strong(Bad, what), say(Text, m.next())), flow(width, say(Dim, m.Away.Error()))...)
	case m.Away != nil:
		since := day(m.Data.Made, m.now(), "15:04:05")
		rows := append(flow(width, strong(Bad, "The controller has not answered since "+since+"."), say(Text, " These are the numbers from then."+m.next())), m.why(width))
		if m.final() {
			return rows // for others it may well answer
		}
		return append(rows, flow(width, say(Text, "Running jobs go on and connect again by themselves. A new job cannot start until then."))...)
	}
	var rows [][]Span
	if m.restarted() {
		up, ago := m.uptime(), ""
		if ago = view.Ago(up); up < time.Minute {
			ago = count(int(max(up, 0)/time.Second), "second", "seconds")
		}
		warm := span(limit(m.Data, "warm_agent", time.Minute))
		if warm == "1 min" {
			warm = "a minute"
		}
		rows = flow(width, strong(Warn, "The controller restarted "+ago+" ago."), say(Text, " A machine opens when it has reported for "+warm+"."))
	}
	if t := m.Data.Controller.Trouble; t != "" {
		rows = append(rows, flow(width, strong(Warn, "The controller has a problem:"), say(Text, " "+t))...)
	}
	return rows
}

// ---- the machines ----

// ping is what the Overview says about the way to the agent of a machine.
func (m Model) ping(v *view.Machine) Span {
	switch text := m.Data.Reach(v); {
	case v.Parent != "":
		return say(Dim, "")
	case m.Away != nil || text == "":
		return say(Dim, "?")
	case v.Gone():
		return strong(Bad, text)
	case v.Name == m.Data.Controller.Machine:
		return say(Dim, text)
	default:
		return say(Text, text)
	}
}

// state says whether a machine takes jobs: when narrow in one line of at most 15 characters, else in one or more of at most 20, of which the table
// has room for two; a name or a reason may be longer. reason is what it says in more words than fit there.
func (m Model) state(v *view.Machine, narrow bool) (lines []Span, reason string) {
	bad := func(text, more string) []Span {
		lines := []Span{strong(Bad, text)}
		if more != "" {
			lines = append(lines, say(Dim, more))
		}
		return lines
	}
	a := m.Data
	within := func(name string) string {
		if narrow || view.Cells("Closed with "+name) > 20 {
			return called(a, name)
		}
		return name
	}
	word := func(long, short, rest string) string {
		if narrow || view.Cells(long+rest) > 20 {
			return short + rest
		}
		return long + rest
	}
	if narrow {
		defer func() { lines = lines[:1:1] }()
	}
	switch {
	case m.Away != nil:
		return []Span{say(Dim, "Unknown")}, ""
	case v.Open:
		lines = []Span{strong(Text, "Open")}
		if narrow {
			return lines, ""
		}
		if v.MaxTempC > 0 {
			lines = append(lines, say(Dim, fmt.Sprintf("%.0f °C, limit %.0f", v.TempC, v.MaxTempC)))
		}
		return lines, ""
	case v.Closed == nil:
		return bad("Closed", ""), ""
	}
	b := v.Closed
	switch {
	case unheard(v):
		lines = []Span{strong(Warn, "No report yet")}
	case b.Kind == "resting" && !b.Ends.IsZero():
		lines = []Span{strong(Warn, "Opens in "+view.Ago(b.Ends.Sub(a.Made)))}
	case b.Machine != v.Name && b.Machine != "":
		lines = bad("Closed with "+within(b.Machine), "")
	case b.Kind == "silent":
		since := view.Ago(a.Made.Sub(v.Read))
		what := word("Closed: silent ", "Silent ", since) // its agent is there, but says no numbers
		if v.Gone() {
			what = word("Closed: lost ", "Lost ", since)
		}
		lines = bad(what, "")
	case b.Kind == "untested": // what to do stands below the table, see the caller
		lines = []Span{strong(Warn, "Not tested yet")}
	case b.Kind == "paused" && !b.Ends.IsZero() && narrow:
		lines = []Span{strong(Warn, "Paused")}
		if to := "Paused to " + day(b.Ends, a.Made.In(zone(a)), "15:04"); view.Cells(to) <= shortState {
			lines[0].Text = to
		}
	case b.Kind == "paused" && !b.Ends.IsZero():
		lines = []Span{strong(Warn, "Paused"), say(Dim, "Until "+day(b.Ends, a.Made.In(zone(a)), "15:04"))}
	case b.Kind == "paused":
		lines = []Span{strong(Warn, "Paused"), say(Dim, "Until dmc resume")}
	case b.Kind == "hot":
		lines = bad(fmt.Sprintf("Closed: %.0f °C", v.TempC), fmt.Sprintf("Limit %.0f", v.MaxTempC))
	case b.Kind == "no-temperature" && narrow:
		lines = bad("No temperature", "")
	case b.Kind == "no-temperature":
		lines = bad("Closed", "Temperature unknown")
	case b.Kind == "disk" && v.Disk != nil:
		lines = bad(word("Closed: disk is full", "Disk is full", ""), fmt.Sprintf("%d of %d GiB free", *v.Disk>>30, v.MinDisk>>30))
		reason = strings.TrimPrefix(b.Why, v.Name+" ")
	case b.Kind == "off":
		lines = bad(word("Closed: not running", "Not running", ""), "")
	default: // a trouble, or a word that is not known here
		reason = strings.TrimPrefix(b.Why, v.Name+": ")
		if lines = bad("Closed", reason); old(a, v) && reason != "" && !narrow { // the second line is for the time of the numbers
			lines = bad("Closed: "+reason, "")
		}
	}
	// When the machine around it is as old, its rows say so.
	if around := machine(a, b.Machine); old(a, v) && (around == nil || around.Name == v.Name || !old(a, around)) {
		lines = append(lines, say(Dim, word("Numbers of ", "As of ", day(v.Read, a.Made.In(zone(a)), "15:04:05"))))
	}
	if v.Refused != "" {
		lines, reason = append(lines[:1:1], append([]Span{strong(Bad, "Report refused")}, lines[1:]...)...), "report refused: "+v.Refused
	}
	return lines, reason
}

// ---- the lists ----

// about is what the title of a list says.
func (m Model) about(l List, p *plan) string {
	list := m.list(l)
	n, text := p.rows[l], jobs(len(list))
	if len(list) > 0 && m.Away != nil {
		text += " at " + day(m.Data.Made, m.now(), "15:04:05")
	}
	switch {
	case n < len(list):
		text = part(n, p.top[l], len(list), text)
	case l == Running && n > 0 && m.Away == nil:
		if slices.ContainsFunc(list, func(j view.Job) bool { v := machine(m.Data, j.Machine); return v != nil && !v.Open }) {
			return "A closed machine takes no new job. Its jobs keep their seats"
		}
		text += ", used of held"
	}
	if l == Waiting && m.Away == nil && slices.ContainsFunc(list, func(j view.Job) bool { return j.Important }) {
		text += ", ! is important"
	}
	return text
}

// empty is what stands in the place of a list without jobs.
func (m Model) empty(l List, width int) [][]Span {
	switch {
	case l == Running:
		return [][]Span{row(say(Text, "No job holds a seat."))}
	case len(m.Data.Running) > 0:
		return [][]Span{row(say(Text, "No job waits."))}
	}
	start, end := `dmc run --project demo --name build --desc "Build of the main branch"`, "--cpus 4 --mem 6g -- make"
	rows := [][]Span{row(say(Text, "To run a job, type on any of the machines:"))}
	if width < full {
		return append(rows, row(say(Held, start+` \`)), row(say(Held, "  "+end)))
	}
	return append(rows, row(say(Held, start+" "+end)))
}

func mark(selected bool) []Span {
	if selected {
		return row(strong(Held, ">"))
	}
	return nil
}

func (m Model) running(width int, p *plan) [][]Span {
	list := m.list(Running)
	if len(list) == 0 {
		return nil
	}
	narrow := width < full
	cols := []column{{width: 2}, {head: "ID", width: 6}, {head: "Job", width: 12}, {head: "Description", width: width - 85}, {head: "Project", width: 9}, {head: "Machine", width: 14},
		{head: unitCPU, width: 15}, {head: unitRAM, width: 14}, {head: "Running", width: 13}}
	if narrow {
		cols = []column{{width: 2}, {head: "ID", width: 6}, {head: "Job", width: 13}, {head: "Machine", width: 14}, {head: unitCPU, width: 17}, {head: unitRAM, width: 17}, {head: "Running", width: width - 69}}
	}
	var lines []line
	for _, j := range list[p.top[Running]:][:p.rows[Running]] {
		about := say(Dim, j.Description)
		switch {
		case j.Overheated:
			about = strong(Bad, "Its machine is hot: stop its work")
		case isApart(&j):
			about = m.apart(&j, width-87)
		case !j.Command && j.Phase == view.PhaseRunning: // usual for a seat of dmc lease, so no warning
			about = say(Dim, "No command is with it: "+j.Description)
		}
		cpu, mem := m.use(&j)
		since := say(Text, view.Ago(time.Duration(j.Ran)*time.Second))
		switch {
		case narrow && j.Overheated: // there is no room for the sentence
			since = strong(Bad, "Too hot")
		case narrow && isApart(&j) && j.Phase == view.PhaseClosing:
			since = m.closing(&j, width-69)
		case narrow && isApart(&j) && view.Cells(m.apart(&j, width-69).Text) <= width-69:
			since = m.apart(&j, width-69)
		case narrow && !j.Suspended.IsZero():
			since = say(Warn, "Suspended")
		case narrow && isApart(&j):
			since = say(Text, "Cut off")
		case j.Phase == view.PhaseGranted:
			since.Text = "Not started"
		case j.Phase == view.PhaseClosing:
			since.Text = "Closing"
		}
		here := m.Focus == Running && m.Away == nil && j.ID == m.Selected
		c := [][]Span{mark(here), row(strong(Text, j.ID)), row(say(Text, j.Name)), row(about), row(say(Text, j.Project)), row(say(Text, on(&j))), row(cpu), row(mem), row(since)}
		if narrow {
			c = slices.Delete(c, 3, 5)
		}
		lines = append(lines, line{cells: c, selected: here})
	}
	return table(cols, lines)
}

// use is what a job uses of what it holds. Old numbers say nothing about now.
func (m Model) use(j *view.Job) (cpu, mem Span) {
	given := j.Asked
	if j.Given != nil {
		given = *j.Given
	}
	heldCPU, heldMem := short(view.Threads(given.CPU)), short(view.GiB(given.Mem))
	switch {
	case m.Away != nil || silent(m.Data, machine(m.Data, j.Machine)):
		return say(Dim, "Unknown"), say(Dim, "Unknown")
	case j.Used == nil:
		return say(Dim, heldCPU+" held"), say(Dim, heldMem+" held")
	}
	return say(Text, view.Threads(j.Used.CPU)+" of "+heldCPU), say(Text, view.GiB(j.Used.Mem)+" of "+heldMem)
}

func (m Model) waiting(width int, p *plan) [][]Span {
	list := m.list(Waiting)
	if len(list) == 0 {
		return nil
	}
	narrow := width < full
	cols := []column{{width: 2}, {width: 2}, {head: "ID", width: 6}, {head: "Job", width: 12}, {head: "Project", width: 9}, {head: unitCPU, width: 14, right: true}, {head: unitRAM, width: 11, right: true},
		{head: "Waiting", width: 9, right: true}, {width: 1}, {head: "Starts", width: width - 66}}
	if narrow {
		cols = []column{{width: 2}, {width: 2}, {head: "ID", width: 6}, {head: "Job", width: 12}, {head: "CPU", width: 5, right: true}, {head: "RAM", width: 5, right: true},
			{head: "Waiting", width: 9, right: true}, {width: 1}, {head: "Starts", width: width - 42}}
	}
	var lines []line
	for _, j := range list[p.top[Waiting]:][:p.rows[Waiting]] {
		var important []Span
		if j.Important {
			important = row(strong(Warn, "!"))
		}
		first := ""
		if all := m.starts(j, narrow); len(all) > 0 {
			first = all[0]
		}
		parked := j.Phase == view.PhaseParked
		id := strong(Text, j.ID)
		id.Bold = !parked
		here := m.Focus == Waiting && m.Away == nil && j.ID == m.Selected
		c := [][]Span{mark(here), important, row(id), row(say(Text, j.Name)), row(say(Text, j.Project)), row(say(Text, short(view.Threads(j.Asked.CPU)))), row(say(Text, short(view.GiB(j.Asked.Mem)))),
			row(say(Text, view.Ago(time.Duration(j.Waited)*time.Second))), nil, row(say(Text, first))}
		if narrow {
			c = slices.Delete(c, 4, 5)
		}
		lines = append(lines, line{cells: c, selected: here, faint: parked})
	}
	return table(cols, lines)
}

// selected says the rest about the selected job that waits, or to which nobody is connected: each job has only one line in the list.
func (m Model) selected(width int) [][]Span {
	if m.Away != nil { // then nothing has the mark
		return nil
	}
	if j := m.marked(); j != nil {
		return indent(2, append([][]Span{cut(row(say(Dim, j.Description)), width-4)}, m.alone(m.Data, j, width-4)...))
	}
	at := find(m.list(Waiting), m.Selected)
	if m.Focus != Waiting || at < 0 {
		return nil
	}
	j := m.list(Waiting)[at]
	rows := [][]Span{cut(row(say(Dim, j.Description)), width-4)}
	if all := m.starts(j, width < full); len(all) > 1 {
		for _, s := range all[1:] {
			rows = append(rows, cut(row(say(Text, s)), width-4))
		}
	}
	return indent(2, rows)
}

// marked is the selected job when nobody is connected to it.
func (m Model) marked() *view.Job {
	if at := find(m.list(Running), m.Selected); m.Focus == Running && m.Away == nil && at >= 0 && isApart(&m.list(Running)[at]) {
		return &m.list(Running)[at]
	}
	return nil
}

// ---- work without a seat ----

func (m Model) strays(width int) [][]Span {
	if m.Away != nil {
		return nil // what else runs is only of interest now
	}
	if len(m.Data.Strays) == 0 {
		text := "Programs that run without asking for a seat are listed here."
		var quiet []string
		for i := range m.Data.Machines {
			if v := &m.Data.Machines[i]; unheard(v) {
				quiet = append(quiet, v.Name)
			}
		}
		if len(quiet) == 1 {
			text += " " + quiet[0] + " has not reported."
		} else if quiet != nil {
			text += " " + listed(quiet) + " have not reported."
		}
		return flow(width, say(Dim, text))
	}
	text, last := "", ""
	for _, s := range m.Data.Strays {
		switch {
		case text == "":
			text = s.Machine + ": "
		case s.Machine != last:
			text += "; " + s.Machine + ": "
		default:
			text += ", "
		}
		text, last = text+s.Name, s.Machine
		if s.Containers > 0 {
			text += fmt.Sprintf(" %d", s.Containers)
		}
	}
	return clip(flow(width, say(Text, text)), 3, width)
}

func (m Model) countStrays() string {
	if len(m.Data.Strays) == 0 {
		if slices.ContainsFunc(m.Data.Machines, func(v view.Machine) bool { return v.Read.IsZero() }) {
			return "Nothing seen yet"
		}
		return "Nothing"
	}
	containers, units := 0, 0
	for _, s := range m.Data.Strays {
		if containers += s.Containers; s.Containers == 0 {
			units++
		}
	}
	text := count(containers, "container", "containers")
	if containers == 0 {
		text = count(units, "service", "services")
	} else if units > 0 {
		text += " and " + count(units, "service", "services")
	}
	return text + ", counted as other load"
}
