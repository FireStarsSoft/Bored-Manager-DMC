package cli

import (
	"cmp"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/tui"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// full is the width from which on a table has all its columns, as on the screen.
const full = 120

func narrow(width int) bool { return width > 0 && width < full }

// overview is the text of dmc queue.
func overview(a *view.Answer, width int) string {
	var b strings.Builder
	b.WriteString(trouble(a))
	b.WriteString(machineTable(a, false, narrow(width)).fit(width))
	if len(a.Runners) > 0 && a.Runners[0].Use != nil {
		t := table{{"Runner", "Machine", "Can Be Used"}}
		for _, r := range a.Runners {
			t = append(t, []string{r.Name, r.Machine, use(r)})
		}
		b.WriteString("\n" + t.fit(width))
	}
	b.WriteString(live(a, width))
	b.WriteString(strayTable(a.Strays, width))
	return b.String()
}

// machinesText is the text of dmc machines.
func machinesText(a *view.Answer, width int) string {
	t := table{{"Runner", "Machine", "Labels", "SSH Alias"}}
	project := len(a.Runners) > 0 && a.Runners[0].Use != nil
	if project {
		t[0] = append(t[0], "Can Be Used")
	}
	for _, r := range a.Runners {
		ssh := cmp.Or(r.SSH, "none")
		row := []string{r.Name, r.Machine, strings.Join(r.Labels, " ") + owners(a, r), ssh}
		if project {
			row = append(row, use(r))
		}
		t = append(t, row)
	}
	return trouble(a) + table{{controllerLine(a)}}.fit(width) + "\n" + computerTable(a).fit(width) + toUpdate(a, width) + "\n" + machineTable(a, true, narrow(width)).fit(width) + "\n" +
		driveTable(a.Machines, width) + speedTable(a, width) + t.fit(width) + strayTable(a.Strays, width)
}

// controllerLine says where the controller runs and how many agents have a connection to it.
func controllerLine(a *view.Answer) string {
	var facts []string
	c := a.Controller
	if c.Machine != "" {
		var known []string
		if i := slices.IndexFunc(a.Machines, func(m view.Machine) bool { return m.Name == c.Machine }); i >= 0 {
			known = slices.DeleteFunc([]string{a.Machines[i].ID, a.Machines[i].Address}, func(s string) bool { return s == "" })
		}
		where := c.Machine
		if len(known) > 0 {
			where += " (" + strings.Join(known, ", ") + ")"
		}
		facts = append(facts, where)
	}
	if c.Version != "" {
		facts = append(facts, "dmc "+c.Version)
	}
	if c.Refresh > 0 {
		facts = append(facts, fmt.Sprintf("refresh every %d ms", c.Refresh))
	}
	up, all := a.Agents()
	return "Controller: " + strings.Join(append(facts, fmt.Sprintf("%d of %d agents connected", up, all)), ", ")
}

// computerTable says what each machine is called, where it is, and whether its agent is connected.
func computerTable(a *view.Answer) table {
	t := table{{"ID", "Machine", "Host Name", "IP Address", "Ping", "Agent"}}
	ids := false
	for i := range a.Machines {
		m := &a.Machines[i]
		ids = ids || m.ID != ""
		row := []string{cmp.Or(m.ID, "-"), m.Name, cmp.Or(m.Host, "-"), cmp.Or(m.Address, "-"), cmp.Or(a.Reach(m), "-"), "not connected"}
		switch {
		case m.Parent != "":
			row[2], row[3], row[4], row[5] = "", "", "", "inside "+m.Parent
			if i := slices.IndexFunc(a.Machines, func(o view.Machine) bool { return o.Name == m.Parent }); i >= 0 {
				row[5] = "inside " + cmp.Or(a.Machines[i].ID, m.Parent)
			}
		case !m.Gone():
			row[5] = m.Agent + ", connected" + age(a, m)
		case m.Agent != "":
			row[5] = m.Agent + ", silent" + age(a, m)
		}
		t = append(t, row)
	}
	if !ids {
		for i := range t {
			t[i] = t[i][1:]
		}
	}
	return t
}

// age is what the table says behind the version of an agent that is not the one of the controller.
func age(a *view.Answer, m *view.Machine) string {
	switch {
	case m.Update != "" && m.Outdated:
		return ", needs " + m.Update
	case m.Update != "":
		return ", update to " + m.Update
	case view.Older(a.Controller.Version, m.Agent):
		return ", newer than the controller"
	}
	return ""
}

// toUpdate are the lines below the table that name the agents that are older than the controller, one for each way to update them. It is
// empty when none is older.
func toUpdate(a *view.Answer, width int) string {
	var ways []string
	names, old := map[string]string{}, map[string][]string{} // by the way; the first is empty where dmc agent update cannot do it
	for i := range a.Machines {
		m := &a.Machines[i]
		if m.Update == "" {
			continue
		}
		way := "Type: dmc agent update"
		if hand := byHandOnly(a, m); hand != "" {
			way = strings.ToUpper(hand[:1]) + hand[1:]
		} else {
			names[way] += " " + m.Name
		}
		if old[way] == nil {
			ways = append(ways, way)
		}
		old[way] = append(old[way], m.Name+" ("+m.Agent+")")
	}
	var t table
	for _, way := range ways {
		t = append(t, []string{"Agents to update: " + strings.Join(old[way], ", ") + ". " + way + names[way]})
	}
	return t.fit(width)
}

// jobText is the text of dmc job: the page of the screen, without its first row and its keys. So both say the same.
func jobText(a *view.Answer, width int) string {
	if a.Job == nil {
		return "The controller says nothing about this job.\n"
	}
	if width == 0 {
		width = full
	}
	m := tui.Model{Page: tui.Detail, Selected: a.Job.ID, Data: a, Detail: a, Got: a.Made, Now: a.Made}
	const rows = 1000 // more than any job needs
	page := strings.Split(strings.TrimSuffix(m.Draw(max(width, 80), rows).Text(), "\n"), "\n")
	text := strings.Trim(strings.Join(page[1:len(page)-1], "\n"), "\n") + "\n"
	if a.Job.Overheated {
		text = "warning=overheated\nIts machine is far too hot: stop its work.\n\n" + text
	}
	return trouble(a) + text
}

// mineText is the text of dmc mine.
func mineText(a *view.Answer, width int) string {
	text := trouble(a) + strings.TrimPrefix(live(a, width), "\n") + endedTable(a, width)
	if slices.ContainsFunc(a.Waiting, func(j view.Job) bool { return j.Phase == view.PhaseParked }) {
		text += "\nGo on with a parked job: dmc run --ticket <id> -- <command>, or dmc wait <id>\n"
	}
	if slices.ContainsFunc(a.Ended, func(j view.Job) bool { return j.Result == view.ResultLost }) {
		text += "\nLook at what a lost job left behind. Nothing is started again by itself.\n"
	}
	return text
}

// historyText is the text of dmc history.
func historyText(a *view.Answer, width int) string {
	text := trouble(a) + strings.TrimPrefix(endedTable(a, width), "\n")
	if len(a.Works) == 0 {
		return text
	}
	t := table{{"Work", "Project", "Runs", "Failed", "Lost", "Asked", "Highest Use", "Took"}}
	for _, w := range a.Works {
		peak, took := "not measured", ""
		if w.Peak != (view.Amount{}) {
			peak = view.Threads(w.Peak.CPU) + " / " + view.GiB(w.Peak.Mem)
		}
		if w.Longest > 0 {
			if took = ago(w.Shortest); w.Shortest != w.Longest {
				took += " to " + ago(w.Longest)
			}
		}
		t = append(t, []string{w.Name, w.Project, fmt.Sprint(w.Runs), fmt.Sprint(w.Failed), fmt.Sprint(w.Lost), size(w.Asked), peak, took})
	}
	return text + "\nEarlier runs, in threads / GiB. They decide nothing:\n" + t.fit(width)
}

// owners says who may use an exclusive runner.
func owners(a *view.Answer, r view.Runner) string {
	if r.Exclusive == "" {
		return ""
	}
	var who []string
	for _, w := range r.Allow {
		name := w.Project
		if !w.Until.IsZero() {
			name += " until " + w.Until.Add(-time.Second).In(zone(a)).Format("02/01/2006") // it is the midnight after that day
		}
		who = append(who, name)
	}
	return "; only for " + cmp.Or(strings.Join(who, ", "), "nobody now")
}

func trouble(a *view.Answer) string {
	if a.Controller.Trouble == "" {
		return ""
	}
	return "The controller has a problem: " + view.Clean(a.Controller.Trouble, 1000) + "\n\n"
}

func use(r view.Runner) string {
	switch {
	case r.Use == nil:
		return "not known"
	case r.Use.OK:
		return "yes"
	case r.Use.How != "":
		return "yes, with " + r.Use.How
	}
	return "no: " + r.Use.Why
}

// live lists the jobs with a seat and those that wait.
func live(a *view.Answer, width int) string {
	var b strings.Builder
	narrow := narrow(width)
	// less leaves out the columns with these numbers where there is little room.
	less := func(row []string, columns ...int) []string {
		if narrow {
			for i := len(columns) - 1; i >= 0; i-- {
				row = slices.Delete(row, columns[i], columns[i]+1)
			}
		}
		return row
	}
	b.WriteString("\nRunning: " + count(len(a.Running), "job") + "\n")
	if len(a.Running) > 0 {
		t := table{less([]string{"ID", "Job", "Project", "Machine", "CPU (Threads)", "RAM (GiB)", "Running"}, 2)}
		for _, j := range a.Running {
			t = append(t, less([]string{j.ID, j.Name, j.Project, j.Machine, held(j, view.Threads, func(a view.Amount) int64 { return a.CPU }),
				held(j, view.GiB, func(a view.Amount) int64 { return a.Mem }), stands(a, j)}, 2))
		}
		b.WriteString(t.fit(width))
	}

	b.WriteString("\nWaiting: " + count(len(a.Waiting), "job") + "\n")
	if len(a.Waiting) > 0 {
		cpu, ram := "CPU (Threads)", "RAM (GiB)"
		if narrow {
			cpu, ram = "CPU", "RAM"
		}
		t := table{less([]string{"ID", "Job", "Project", cpu, ram, "Waiting", "Starts"}, 2)}
		for _, j := range a.Waiting {
			name := j.Name
			if j.Important {
				name = "! " + name
			}
			row := less([]string{j.ID, name, j.Project, short(view.Threads(j.Asked.CPU)), short(view.GiB(j.Asked.Mem)), ago(j.Waited)}, 2)
			for _, why := range starts(a, j, narrow) {
				t = append(t, append(row, why))
				row = make([]string, len(row)) // the other sentences stand below the first one
			}
		}
		b.WriteString(t.fit(width))
		if slices.ContainsFunc(a.Waiting, func(j view.Job) bool { return j.Important }) {
			b.WriteString("! is important\n")
		}
	}
	return b.String()
}

func endedTable(a *view.Answer, width int) string {
	text := "\nEnded: " + count(a.EndedCount, "job") + "\n"
	if len(a.Ended) == 0 {
		return text
	}
	t := table{{"ID", "Job", "Project", "Machine", "Asked", "Ran", "Ended", "Result"}}
	for _, j := range a.Ended {
		ran := "not started"
		if !j.Started.IsZero() {
			ran = ago(j.Ran)
		}
		result := cmp.Or(j.Result, "not known")
		switch {
		case j.Lost != "":
			result += ", " + j.Lost + " restarted or stopped"
		case j.Exit != nil && *j.Exit != 0:
			result += fmt.Sprintf(", exit code %d", *j.Exit)
		}
		t = append(t, []string{j.ID, j.Name, j.Project, j.Machine, size(j.Asked), ran, clock(a, j.Ended), result})
	}
	if narrow(width) {
		for i := range t {
			t[i] = slices.Delete(t[i], 3, 5)
		}
	}
	text += t.fit(width)
	if a.Next != "" {
		text += "More of them: --before " + view.Clean(a.Next, 100) + "\n"
	}
	return text
}

func strayTable(strays []view.Stray, width int) string {
	return partTable(strays, "Without a seat, counted as other load", ", which has no seat here", width)
}

// partTable lists what runs in containers and units. of is said behind the job that a label names.
func partTable(strays []view.Stray, head, of string, width int) string {
	if len(strays) == 0 {
		return ""
	}
	t := table{{"Machine", "Containers", "CPU (Threads)", "RAM (GiB)", "Name"}}
	for _, w := range strays {
		name, containers := w.Name, fmt.Sprint(w.Containers)
		if w.Job != "" {
			name += " (label of " + w.Job + of + ")"
		}
		if w.Containers == 0 {
			containers = "service"
		}
		t = append(t, []string{w.Machine, containers, view.Threads(w.Use.CPU), view.GiB(w.Use.Mem), name})
	}
	return "\n" + head + ":\n" + t.fit(width)
}

// machineTable has a row for each resource of each machine. more: also what else is known of the machine, below its status.
func machineTable(a *view.Answer, more, narrow bool) table {
	t := table{{"Machine", "Resource", "Free", "Total", "Reserved", "Other Load", "Held", "Status"}}
	for _, m := range a.Machines {
		status := []string{"open"}
		if !m.Open {
			status[0] = "closed"
			if b := m.Closed; b != nil {
				status[0] += ": " + b.Why
				if b.Kind == "silent" {
					status[0] = "closed: " + silent(a, b)
				}
			}
		}
		if more {
			status = append(status, facts(m)...)
		}
		row := 0
		add := func(resource string, write func(int64) string, of func(view.Level) int64) {
			cells := []string{"", resource}
			if row == 0 {
				cells[0] = m.Name
			}
			for _, l := range []view.Level{m.Free, m.Total, m.Reserve, m.Outside, m.Held} {
				switch {
				case write == nil:
					cells = append(cells, "")
				case m.Total.CPU == 0: // it was never measured, so the numbers say nothing
					cells = append(cells, "-")
				default:
					cells = append(cells, write(of(l)))
				}
			}
			said := ""
			if row < len(status) {
				said = status[row]
			}
			t, row = append(t, append(cells, said)), row+1
		}
		add("CPU (Threads)", view.Threads, func(l view.Level) int64 { return l.CPU })
		add("RAM (GiB)", view.GiB, func(l view.Level) int64 { return l.Mem })
		if m.Kind == view.KindWindows {
			add("Commit (GiB)", view.GiB, func(l view.Level) int64 { return l.Commit })
		}
		for row < len(status) {
			add("", nil, nil)
		}
	}
	if narrow {
		for i := range t {
			t[i] = slices.Delete(t[i], 4, 7)
		}
	}
	return t
}

// driveTable lists the drives for jobs of the machines that say them, and is empty when none does.
func driveTable(machines []view.Machine, width int) string {
	t := table{{"Machine", "Drive", "Kind", "Free (GiB)", "Total (GiB)"}}
	for _, m := range machines {
		for i, d := range m.Drives {
			row := []string{"", d.Name, view.DriveKind(d.Kind), "not there", ""}
			if i == 0 {
				row[0] = m.Name
			}
			if !d.Gone && d.Free != nil {
				row[3], row[4] = fmt.Sprint(*d.Free>>30), fmt.Sprint(d.Size>>30)
			}
			t = append(t, row)
		}
	}
	if len(t) == 1 {
		return ""
	}
	return t.fit(width) + "\n"
}

// speedTable says how fast bytes get from one computer to another, and is empty when the controller names no way.
func speedTable(a *view.Answer, width int) string {
	if len(a.Speeds) == 0 {
		return ""
	}
	t := table{{"From", "To", "Mbit/s", "Back", "Measured"}}
	for _, s := range a.Speeds {
		row := []string{s.From, cmp.Or(s.To, "controller"), "-", "-", s.Measured(a.Made)}
		if s.Bits > 0 {
			row[2] = view.Mbits(s.Bits)
		}
		if s.Back > 0 {
			row[3] = view.Mbits(s.Back)
		}
		if s.Known() && s.To != "" && s.Job != "" && s.Why == "" { // there is no room for both, and to the controller no job matters
			row[4] += ", before " + s.Job
		}
		t = append(t, row)
	}
	return t.fit(width) + "\n"
}

// moved: the machine does not have the address of the configuration now. An agent says only its first IPv4 addresses, so for another
// one nobody knows, and an old agent says none.
func moved(m view.Machine) bool {
	ip, err := netip.ParseAddr(m.Address)
	return err == nil && ip.Unmap().Is4() && m.Agent != "" && m.Addresses != nil && len(m.Addresses) < wire.MostAddresses &&
		!slices.Contains(m.Addresses, ip.Unmap().String())
}

// facts are what closes a machine when it goes too far, and how often it restarted.
func facts(m view.Machine) (out []string) {
	if m.TempC > 0 || m.MaxTempC > 0 {
		text := "temperature not known"
		if m.TempC > 0 {
			text = fmt.Sprintf("%.0f °C", m.TempC)
		}
		if m.MaxTempC > 0 {
			text += fmt.Sprintf(", limit %.0f", m.MaxTempC)
		}
		out = append(out, text)
	}
	if m.Disk != nil {
		text := fmt.Sprintf("%d GiB of disk free", *m.Disk>>30)
		if m.MinDisk > 0 {
			text += fmt.Sprintf(", %d needed", m.MinDisk>>30)
		}
		out = append(out, text)
	}
	if moved(m) {
		has := cmp.Or(strings.Join(m.Addresses, ", "), "no address")
		out = append(out, "its address in machines.toml is "+m.Address+", but it has "+has+" now")
	}
	if m.Untested && (m.Closed == nil || m.Closed.Kind != "untested") {
		out = append(out, "not tested yet: dmc agent add "+m.Name)
	}
	if m.Paused && (m.Closed == nil || m.Closed.Kind != "paused") {
		out = append(out, "paused too")
	}
	if m.Refused != "" {
		out = append(out, "report refused: "+m.Refused)
	}
	if m.Restarts > 0 {
		out = append(out, "restarted "+count(m.Restarts, "time"))
	}
	return out
}

// held says what a job uses of its seat, or only its seat when nothing of it can be measured.
func held(j view.Job, write func(int64) string, of func(view.Amount) int64) string {
	switch {
	case j.Given == nil:
		return ""
	case j.Used == nil:
		return short(write(of(*j.Given))) + " held"
	}
	return write(of(*j.Used)) + " of " + short(write(of(*j.Given)))
}

// stands is lasted, or what becomes of a job to which nobody is connected.
func stands(a *view.Answer, j view.Job) string {
	if apart := j.Apart(a.Made, zone(a)); apart != "" && !j.Overheated {
		if j.Phase == view.PhaseClosing { // the seat is given back already, so what stands behind that does not last
			return lasted(j) + ", " + apart
		}
		return apart
	}
	return lasted(j)
}

func lasted(j view.Job) string {
	switch {
	case j.Overheated:
		return "too hot: stop it"
	case j.Phase == view.PhaseClosing:
		return "closing"
	case j.Started.IsZero():
		return "not started"
	}
	return ago(j.Ran)
}

// starts are the sentences of view.StartsAt as the details on the screen have them: times of day in the zone of the controller's
// configuration, and for a silent machine since when it is silent.
func starts(a *view.Answer, j view.Job, narrow bool) []string {
	at := zone(a)
	j.Expires = j.Expires.In(at)
	j.Choices = slices.Clone(j.Choices)
	for i, c := range j.Choices {
		blocks := slices.Clone(c.Blocks)
		for k := range blocks {
			b := &blocks[k]
			b.Ends = b.Ends.In(at)
			if b.Kind == "silent" {
				b.Why = silent(a, b)
			}
		}
		j.Choices[i].Blocks = blocks
	}
	return view.StartsAt(j, a.Made, narrow)
}

// silent says since when the machine that a block names is silent, which may be one around the machine that is closed.
func silent(a *view.Answer, b *view.Block) string {
	i := slices.IndexFunc(a.Machines, func(m view.Machine) bool { return m.Name == b.Machine })
	if i < 0 || a.Machines[i].Read.IsZero() {
		return b.Why
	}
	return b.Machine + " has not reported for " + view.Ago(a.Made.Sub(a.Machines[i].Read))
}

// zone is where times of day are shown.
func zone(a *view.Answer) *time.Location { return time.FixedZone("", a.Controller.Offset) }

// clock writes a time of day, with the day when it is not today.
func clock(a *view.Answer, t time.Time) string {
	if t.IsZero() {
		return "not known"
	}
	t = t.In(zone(a))
	if t.Format(time.DateOnly) != a.Made.In(zone(a)).Format(time.DateOnly) {
		return t.Format("02/01 15:04")
	}
	return t.Format("15:04")
}

func ago(seconds int64) string { return view.Ago(time.Duration(seconds) * time.Second) }

// size writes threads and GiB: 8 / 6.
func size(a view.Amount) string { return short(view.Threads(a.CPU)) + " / " + short(view.GiB(a.Mem)) }

func short(number string) string { return strings.TrimSuffix(number, ".0") }

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}
