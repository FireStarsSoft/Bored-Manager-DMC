package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// readable is the longest row of text that is not a table.
const readable = 116

// job is the one of the page, with the answer that it is from. Until the answer about it has come, it is the one of the lists.
func (m Model) job() (a *view.Answer, j *view.Job, whole bool) {
	if m.Detail != nil && m.Detail.Job != nil && m.Detail.Job.ID == m.Selected {
		return m.Detail, m.Detail.Job, true
	}
	for _, l := range []List{Running, Waiting} {
		if list := m.list(l); find(list, m.Selected) >= 0 {
			return m.Data, &list[find(list, m.Selected)], false
		}
	}
	return nil, nil, false
}

// detail is the page of one job, without the header and the keys.
func (m Model) detail(width int) [][]Span {
	text := min(width, readable)
	var rows [][]Span
	add := func(more ...[]Span) { rows = append(rows, more...) }
	add(m.fromThen(width)...)
	a, j, whole := m.job()
	if j == nil {
		if m.Missing != nil {
			add(flow(text, strong(Bad, "No details of "+m.Selected+":"), say(Text, " "+m.Missing.Error()))...)
			return rows
		}
		add(row(say(Text, "Asking for "+m.Selected+".")))
		return rows
	}
	if whole && m.Missing != nil { // the lists are newer than this page
		add(flow(text, strong(Bad, "No newer details since "+day(a.Made, m.now(), "15:04:05")+":"), say(Text, " "+m.Missing.Error()))...)
	}
	add(title(width, j.ID+" "+j.Name, say(Dim, m.phase(a, j))))
	add(flow(text, say(Dim, j.Description))...)
	add(nil)
	add(flow(text, m.headline(a, j)...)...)
	if isApart(j) {
		add(m.alone(a, j, text)...)
	}
	add(nil)

	about := func(what string, value ...Span) { add(fact(width, 18, what, value...)...) }
	about("Project", say(Text, j.Project))
	if j.Phase == view.PhaseQueued || j.Phase == view.PhaseParked {
		about("Asked For", say(Text, asked(j)))
	}
	if j.Important {
		about("Important", strong(Warn, "!"), say(Text, " "+j.Reason))
	}
	about("Asked From", m.command(a, j)...)
	held := j.Held != nil && !isApart(j) // of one without its caller all that is said above
	if held {
		about("If It Is Cut Off", say(Text, without(a, j)))
	}
	if j.Phase != view.PhaseQueued && j.Phase != view.PhaseParked && j.Why != "" {
		about("Chosen Because", say(Text, j.Why))
	}
	if fast := between(a, j); fast != "" {
		about("Speed", say(Text, fast))
	}
	if j.Drive != nil {
		about("Drive", say(Text, placed(a, j)))
	}
	if held {
		about("To End It", say(Text, "dmc stop "+j.ID))
	}
	if j.OOM > 0 {
		about("Out of Memory", strong(Bad, "Something in its containers was killed for memory, "+count(int(j.OOM), "time", "times")))
	}
	for _, n := range j.Notices {
		about("Notice", say(Warn, upper(n)))
	}
	switch j.Phase {
	case view.PhaseQueued:
		add(m.whyNot(width, a, j)...)
	case view.PhaseGranted, view.PhaseRunning, view.PhaseClosing:
		add(m.used(width, a, j)...)
		add(containers(width, j)...)
	}
	if len(j.HoldsUp) > 0 {
		add(nil, title(width, "Waits Because of It"))
		for _, h := range j.HoldsUp {
			about(h.ID+" "+h.Name, say(Text, "Fits on "+h.Runner+" now, but this job would then wait longer"))
		}
	}
	if j.Phase == view.PhaseQueued || j.Phase == view.PhaseParked {
		add(earlier(width, j)...)
	}
	add(happened(width, a, j)...)
	switch {
	case whole:
	case m.Missing != nil:
		add(nil)
		add(flow(text, strong(Bad, "No more details:"), say(Text, " "+m.Missing.Error()))...)
	case m.Away == nil:
		add(nil, row(say(Dim, "Asking for the rest.")))
	}
	return rows
}

// phase is where the job stands, for the title.
func (m Model) phase(a *view.Answer, j *view.Job) string {
	seat := " on " + on(j)
	ran := time.Duration(j.Ran) * time.Second
	switch j.Phase {
	case view.PhaseQueued, view.PhaseParked:
		text := "Waiting for " + view.Ago(time.Duration(j.Waited)*time.Second)
		if j.Phase == view.PhaseParked {
			text = "Parked, asked " + view.Ago(time.Duration(j.Waited)*time.Second) + " ago"
		}
		if j.Position > 0 {
			text += ", " + place(j.Position, max(len(a.Waiting), j.Position))
		}
		return text
	case view.PhaseGranted:
		return "Has its seat" + seat + ", not started"
	case view.PhaseRunning:
		if !j.Suspended.IsZero() {
			return "Suspended" + seat
		}
		return "Running" + seat + " for " + view.Ago(ran)
	case view.PhaseClosing:
		return "Closing" + seat
	case view.PhaseEnded:
		text := upper(strings.ReplaceAll(cmp.Or(j.Result, "ended"), "-", " "))
		if on(j) != "" && !j.Started.IsZero() {
			text += seat + " after " + view.Ago(ran)
		}
		return text
	}
	return upper(j.Phase)
}

// headline is what matters most about the job.
func (m Model) headline(a *view.Answer, j *view.Job) []Span {
	given := j.Asked
	if j.Given != nil {
		given = *j.Given
	}
	holds := "Holds " + threads(given.CPU) + " and " + gib(given.Mem) + " of RAM"
	switch j.Phase {
	case view.PhaseQueued, view.PhaseParked:
		all := starts(a, *j, false)
		if len(all) == 0 {
			return nil
		}
		first := all[0]
		if on, after, ok := strings.Cut(first, " after "); ok && strings.HasPrefix(first, "On ") {
			first = "Starts on " + strings.TrimPrefix(on, "On ") + " when " + after
		}
		return row(strong(Text, first+"."))
	case view.PhaseClosing:
		end := " Its command has reported the end."
		if j.Exit == nil { // dmc release, for one
			end = " Its seat was given back."
		}
		return row(strong(Text, holds+" until its last work has ended."), say(Text, end))
	case view.PhaseGranted:
		return row(strong(Text, holds+"."), say(Text, " It is given back when no command and no work is seen for "+span(limit(a, "idle", 15*time.Minute))+"."))
	case view.PhaseEnded:
		switch {
		case j.Result == view.ResultLost:
			return row(strong(Bad, cmp.Or(j.Lost, j.Machine, "Its machine")+" restarted or stopped."), say(Text, " Look at what the job left behind. Nothing is started again by itself."))
		case j.Exit != nil:
			return row(strong(Text, fmt.Sprintf("Its command ended with exit code %d.", *j.Exit)))
		}
		return row(strong(Text, "The job has ended."))
	}
	if !j.Ends.IsZero() { // which is said below
		return row(strong(Text, holds+" until its work has ended."))
	}
	return row(strong(Text, holds+" until its work has ended."), say(Text, " There is no time limit."))
}

// asked is what the job needs, in words.
func asked(j *view.Job) string {
	kind, rest := "", []string(nil)
	for _, l := range j.Need {
		switch l {
		case "linux":
			kind = "a Linux machine"
		case "windows":
			kind = "a Windows machine"
		default:
			rest = append(rest, l)
		}
	}
	text := threads(j.Asked.CPU) + ", " + gib(j.Asked.Mem) + " of RAM"
	if kind != "" || rest != nil {
		text += ", " + cmp.Or(kind, "a machine")
	}
	if rest != nil {
		text += " with " + listed(rest)
	}
	if j.Only != "" {
		text += ", only on " + j.Only
	}
	return text
}

// command says where the job was asked for, and whether a command is with it. A seat of dmc lease has one only while a step works in
// it, so a seat without one has not lost anything for sure.
func (m Model) command(a *view.Answer, j *view.Job) []Span {
	from := say(Text, j.From)
	switch {
	case j.Phase == view.PhaseEnded || j.Phase == view.PhaseClosing:
		return row(from)
	case !j.Command && j.Phase == view.PhaseParked:
		return row(from, say(Text, ". No command waits there now"))
	case !j.Command && j.Phase == view.PhaseQueued:
		return row(from, strong(Warn, ". Its command is gone"))
	case !j.Command:
		return row(from, say(Text, ". No command is with it"))
	case j.Phase == view.PhaseQueued:
		return row(from, say(Text, ". Its command is still waiting there"))
	case j.Sign.IsZero():
		return row(from, say(Text, ". A command works in it"))
	}
	return row(from, say(Text, ". Its command answered "+view.Ago(a.Made.Sub(j.Sign))+" ago"))
}

// ---- a job that waits ----

// useful puts the runners where the end of other jobs helps first, then the others that could take the job, then the rest.
func useful(all []view.Choice) []view.Choice {
	rank := func(c view.Choice) int {
		switch {
		case c.Never:
			return 2
		case len(c.After) > 0 && !(len(c.Blocks) > 0 && c.Blocks[0].Kind == "delays"):
			return 0
		}
		return 1
	}
	all = slices.Clone(all)
	slices.SortStableFunc(all, func(a, b view.Choice) int { return cmp.Compare(rank(a), rank(b)) })
	return all
}

func (m Model) whyNot(width int, a *view.Answer, j *view.Job) [][]Span {
	if len(j.Choices) == 0 {
		return nil
	}
	no := "No such limit"
	cols := []column{{head: "Machine", width: 12}, {head: unitCPU, width: 15, right: true}, {head: unitRAM, width: 15, right: true}, {head: unitCommit, width: 15, right: true}, {width: 2}, {head: "Answer", width: width - 59, wrap: true}}
	if width < full {
		no = "No limit"
		cols = []column{{head: "Machine", width: 11}, {head: "CPU", width: 12, right: true}, {head: "RAM", width: 12, right: true}, {head: "Commit", width: 12, right: true}, {width: 2}, {head: "Answer", width: width - 49, wrap: true}}
	}
	need := func(write func(int64) string, need, free int64) []Span {
		text := short(write(need)) + " of " + write(free)
		if need > free {
			return row(strong(Bad, text))
		}
		return row(say(Text, text))
	}
	numbers := func(name Span, in int, v *view.Machine, answer string) line {
		commit := row(say(Dim, no))
		if v.Kind == view.KindWindows {
			commit = need(view.GiB, j.Asked.Mem, v.Free.Commit)
		}
		return line{cells: [][]Span{row(space(in), name), need(view.Threads, j.Asked.CPU, v.Free.CPU), need(view.GiB, j.Asked.Mem, v.Free.Mem), commit, nil, row(say(Text, answer))}}
	}
	var lines []line
	windows := false
	for _, c := range useful(j.Choices) {
		v := machine(a, c.Machine)
		if v == nil || c.Never || !v.Open {
			not := row(say(Dim, "Not checked"))
			lines = append(lines, line{faint: true, cells: [][]Span{row(say(Text, c.Runner)), not, not, not, nil, row(say(Text, m.answer(a, j, c, view.Block{}, c.Runner)))}})
			continue
		}
		windows = windows || v.Kind == view.KindWindows
		// A block about the machine around it gets a row for that machine.
		var own, outer *view.Block
		for i := range c.Blocks {
			b := &c.Blocks[i]
			switch {
			case b.Machine != "" && b.Machine != c.Machine && machine(a, b.Machine) != nil:
				outer = cmp.Or(outer, b) // the first one says most
			default:
				own = cmp.Or(own, b)
			}
		}
		if outer == nil {
			var b view.Block
			if own != nil {
				b = *own
			}
			lines = append(lines, numbers(strong(Text, c.Runner), 0, v, m.answer(a, j, c, b, c.Runner)))
			continue
		}
		around := outer.Machine
		text := "Fits in " + c.Runner + " itself, but " + c.Runner + " is a part of " + around + ":"
		if own != nil {
			text = "Too little is free in " + c.Runner + ", and in " + around + ", which it is a part of:"
		}
		windows = windows || machine(a, outer.Machine).Kind == view.KindWindows
		lines = append(lines, numbers(strong(Text, c.Runner), 0, v, text), numbers(say(Text, "in "+around), 2, machine(a, outer.Machine), m.answer(a, j, c, *outer, around)))
	}
	rows := append([][]Span{nil, title(width, "Why Not Now", say(Dim, "needed of free"))}, table(cols, lines)...)
	if windows {
		rows = append(rows, flow(min(width, readable), say(Dim, "Commit is the memory that Windows has promised to programs. It can run out while RAM is still free."))...)
	}
	return rows
}

// answer says what a runner means for the job. b is what stands in the way, and named is what the row names.
func (m Model) answer(a *view.Answer, j *view.Job, c view.Choice, b view.Block, named string) string {
	if b.Kind == "" && len(c.Blocks) > 0 {
		b = c.Blocks[0]
	}
	switch {
	case b.Kind == "outside":
		left := "no " + b.Resource
		if b.Free != nil && *b.Free > 0 {
			if left = amount(b.Resource, *b.Free); b.Resource != "threads" {
				left += " of " + b.Resource
			}
		}
		return "Other load leaves " + left + ", even without any job"
	case b.Kind == "label" && b.Resource == "linux":
		return "Runs Windows jobs only"
	case b.Kind == "label" && b.Resource == "windows":
		return "Runs Linux jobs only"
	case b.Kind == "exclusive":
		return "Takes only jobs that ask for it"
	}
	one := *j
	one.Choices = []view.Choice{c}
	text := strings.Join(starts(a, one, false), "")
	if rest, ok := strings.CutPrefix(text, "On "+c.Runner+" after "); ok {
		text = "After " + rest
		if len(c.After) == 1 && len(c.After[0]) == 1 {
			if at := find(a.Running, c.After[0][0]); at >= 0 && a.Running[at].Given != nil {
				switch given := a.Running[at].Given; b.Resource {
				case "threads":
					text += ": it holds " + threads(given.CPU)
				case "memory", "commit":
					text += ": it holds " + gib(given.Mem)
				}
			}
		}
		return text
	}
	for _, p := range []string{"Not on ", "Never on "} {
		text = strings.TrimPrefix(text, p+c.Runner+": ")
	}
	text = view.Without(named, strings.Replace(text, "Fits on "+c.Runner+" now", "Fits now", 1))
	if len(c.Blocks) > 0 && c.Blocks[0].Machine != "" && strings.HasPrefix(text, c.Blocks[0].Machine) {
		return text // it begins with the name of another machine
	}
	return upper(text)
}

func earlier(width int, j *view.Job) [][]Span {
	e := j.Earlier
	if e == nil || e.Runs == 0 {
		return nil
	}
	text := "The use was not measured"
	if e.Peak != (view.Amount{}) {
		text = "Highest use " + view.Threads(e.Peak.CPU) + " threads and " + view.GiB(e.Peak.Mem) + " GiB"
	}
	if e.Longest > 0 {
		from, to := view.Ago(time.Duration(e.Shortest)*time.Second), view.Ago(time.Duration(e.Longest)*time.Second)
		if n, ok := strings.CutSuffix(from, " min"); ok && strings.HasSuffix(to, " min") && from != to {
			from = n
		}
		if from != to {
			to = from + " to " + to
		}
		text += ", " + to + " each"
	}
	last := "Last " + fmt.Sprint(min(e.Runs, 5))
	if e.Runs == 1 {
		last = "Last One"
		text = strings.TrimSuffix(text, " each")
	}
	return append([][]Span{nil, title(width, "Earlier Runs of "+j.Name, say(Dim, "For information, they decide nothing"))}, fact(width, 18, last, say(Text, text))...)
}

// ---- a job with a seat ----

func (m Model) used(width int, a *view.Answer, j *view.Job) [][]Span {
	rows := [][]Span{nil, title(width, "Used", say(Dim, "| is the highest so far"))}
	given := j.Asked
	if j.Given != nil {
		given = *j.Given
	}
	switch {
	case m.Away != nil || silent(a, machine(a, j.Machine)):
		return append(rows, row(say(Dim, "Unknown: nothing new has come from "+on(j)+".")))
	case j.Used == nil:
		rows[1] = title(width, "Used")
		return append(rows, row(say(Dim, "Not measured. It counts as what it holds.")))
	}
	peak := *j.Used
	if j.Peak != nil {
		peak = *j.Peak
	}
	cols := []column{{head: "Resource", width: 15}, {head: "Now", width: 7, right: true}, {head: "Highest", width: 9, right: true}, {head: "Held", width: 7, right: true}, {width: 2}, {width: width - 40}}
	drawn := width - 42
	if width >= full {
		drawn = min(width-62, 100)
	}
	one := func(unit string, write func(int64) string, held, now, peak int64) line {
		return line{cells: [][]Span{row(say(Text, unit)), row(strong(Text, write(now))), row(say(Text, write(peak))), row(say(Text, write(held))), nil,
			gauge(drawn, held, now, peak)}}
	}
	return append(rows, table(cols, []line{one(unitCPU, view.Threads, given.CPU, j.Used.CPU, peak.CPU), one(unitRAM, view.GiB, given.Mem, j.Used.Mem, peak.Mem)})...)
}

func containers(width int, j *view.Job) [][]Span {
	if len(j.Parts) == 0 {
		return nil
	}
	name := "Containers"
	if slices.ContainsFunc(j.Parts, func(p view.Part) bool { return p.Kind != "container" }) {
		name = "Containers and Services"
	}
	cols := []column{{head: "Name", width: 24}, {head: unitCPU, width: 14, right: true}, {head: unitRAM, width: 12, right: true}, {width: 3}, {head: "Limit", width: width - 53, wrap: true}}
	var lines []line
	for _, p := range j.Parts {
		limit := row(say(Dim, "Not known"))
		if l := p.Limit; l != nil {
			var what []string
			if l.CPU > 0 {
				what = append(what, threads(l.CPU))
			}
			if l.Mem > 0 {
				what = append(what, gib(l.Mem))
			}
			switch {
			case what == nil:
				limit = row(say(Text, "None"))
			case p.LimitBy == "job":
				limit = row(say(Text, "Set by the job"))
			case p.LimitBy == "dmc":
				limit = row(say(Text, listed(what)+", set here because the job had set none"))
			default:
				limit = row(say(Text, listed(what)))
			}
		}
		if p.OOM > 0 {
			limit = append(limit, strong(Bad, ". Killed for memory "+count(int(p.OOM), "time", "times")))
		}
		cpu, mem := say(Text, view.Threads(p.Use.CPU)), say(Text, view.GiB(p.Use.Mem))
		if p.Kind == view.PartHeld {
			cpu, mem = say(Dim, "?"), say(Dim, "?")
		}
		lines = append(lines, line{cells: [][]Span{row(say(Text, p.Name)), row(cpu), row(mem), nil, limit}})
	}
	return append([][]Span{nil, title(width, name, say(Dim, fmt.Sprint(len(j.Parts))))}, table(cols, lines)...)
}

// ---- what happened ----

func happened(width int, a *view.Answer, j *view.Job) [][]Span {
	list := j.Moments
	if len(list) == 0 || len(list) == 1 && list[0].What == view.PhaseQueued { // the title says that already
		return nil
	}
	now := a.Made.In(zone(a))
	seat := "ot its seat"
	if at := on(j); at != "" {
		seat += " on " + at
	}
	rows := [][]Span{nil, title(width, "What Happened")}
	for i := 0; i < len(list); i++ {
		n := list[i]
		text := map[string]string{
			view.PhaseQueued: "Asked", view.PhaseGranted: "G" + seat, view.PhaseRunning: "Started", view.PhaseParked: "Parked: no command waited for it",
			view.PhaseClosing: "Its command ended, some of its work goes on", view.PhaseEnded: "Ended",
			"command-gone": "Its command was gone", "command-back": "Its command was back", "replaced": "Another command took its place", "step": "A step began", "step-ended": "A step ended",
		}[n.What]
		if text == "" {
			text = upper(n.What)
		}
		if n.What == view.PhaseClosing && j.Exit == nil {
			text = "Its seat was given back, some of its work goes on"
		}
		if n.What == view.PhaseQueued && i+1 < len(list) && list[i+1].What == view.PhaseGranted && list[i+1].Time.Sub(n.Time) < time.Second {
			i++
			text, n.Text = "Asked, and g"+seat+" at once", ""
		}
		if n.Text != "" {
			text += ": " + n.Text
		}
		rows = append(rows, fact(width, 12, day(n.Time, now, "15:04:05"), say(Text, text))...)
	}
	return rows
}
