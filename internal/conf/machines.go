package conf

import (
	"errors"
	"fmt"
	"io/fs"
	"iter"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
)

// The kinds of a machine, as in package view, which this one does not import.
const (
	kindLinux   = "linux"
	kindWindows = "windows"
	kindWSL     = "wsl-vm"
)

// folder is the one beside machines.toml with more machines.
const folder = "machines.d"

// set is machines.toml and the files of the folder while they are read.
type set struct {
	*Machines
	files   []table // machines.toml first
	nodes   []table // of each machine
	runners []table // of each runner
}

// LoadMachines reads machines.toml, then the files *.toml of the folder machines.d beside it, by their names. What it returns has been
// accepted by sched.New.
func LoadMachines(path string) (*Machines, error) { return loadMachines(path, nil) }

// loadMachines is LoadMachines with a file of the folder as it might become, see [TryMachines]. nil: all are as they are.
func loadMachines(path string, trial *trial) (*Machines, error) {
	t, err := open(path)
	if err != nil {
		return nil, err
	}
	more, err := others(path, trial)
	if err != nil {
		return nil, err
	}
	m := &set{Machines: &Machines{Timing: DefaultTiming()}, files: []table{t}}
	m.Sched.Times = sched.DefaultTimes()
	t.only("here", "utc_offset", "refresh_ms", "measure_speed", "node", "runner", "times")
	for _, o := range more {
		o.file.err = t.file.err
		o.onlyMachines(path)
		m.files = append(m.files, o)
	}
	m.readNodes()
	m.readRunners()
	m.refresh(t)
	m.times(t.table("times"))
	m.refreshFits(t)
	m.here(t)
	m.offset(t)
	m.SpeedOff = t.has("measure_speed") && !t.yes("measure_speed")
	if *t.file.err != nil {
		return nil, *t.file.err
	}
	if _, err := sched.New(m.Sched); err != nil {
		return nil, fmt.Errorf("%s: %w", m.refused(), err)
	}
	return m.Machines, nil
}

// others opens the files of the folder. Without a folder there are none. A name with a dot in front is not one of a machine: editors keep
// such files beside the one that is open, and macOS beside each that it copies.
func others(path string, trial *trial) (files []table, err error) {
	dir := filepath.Join(filepath.Dir(path), folder)
	list, err := os.ReadDir(dir) // by their names
	if _, none := os.Lstat(dir); err != nil && !errors.Is(none, fs.ErrNotExist) {
		return nil, err
	}
	var names []string
	for _, e := range list {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") || !strings.EqualFold(filepath.Ext(e.Name()), ".toml") {
			continue
		}
		names = append(names, e.Name())
	}
	for _, name := range trial.names(names) {
		t, err := trial.open(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		files = append(files, t)
	}
	return files, nil
}

// onlyMachines refuses in a file of the folder what is for all machines, and a file with nothing in it: one that was not written to its
// end would else take its machine away without a word.
func (t table) onlyMachines(main string) {
	for _, name := range []string{"here", "utc_offset", "refresh_ms", "measure_speed", "times"} {
		if t.has(name) {
			t.fail(name, "this belongs in %s: here are only node and runner", main)
		}
	}
	t.only("node", "runner")
	if *t.file.err == nil && len(t.table("node").names())+len(t.table("runner").names()) == 0 {
		*t.file.err = fmt.Errorf("%s: the file has no node and no runner", t.file.path)
	}
}

// refused returns the path of the file with what package sched does not accept. It says only what is wrong, and not where.
func (m *set) refused() string {
	some := m.Sched // of the machines everything has been looked at here
	for i, t := range m.runners {
		some.Runners = m.Sched.Runners[:i+1]
		if _, err := sched.New(some); err != nil {
			return t.file.path
		}
	}
	return m.files[0].file.path
}

// in names the file of the other table when it is not the one of t.
func (t table) in(other table) string {
	if other.file == t.file {
		return ""
	}
	return " in " + other.file.path
}

// each goes through the tables under this name in all files: all of [node], or all of [runner].
func (m *set) each(name string) iter.Seq[table] {
	return func(yield func(table) bool) {
		for _, f := range m.files {
			up := f.table(name)
			for _, n := range up.names() {
				if !yield(up.table(n)) {
					return
				}
			}
		}
	}
}

// name is the last part of the key: win-1 of [node.win-1].
func (t table) name() string { return t.key[len(t.key)-1] }

// twice refuses a table that another file has too. In one file the reader of TOML does that.
func (t table) twice(what string, before []table) {
	if i := slices.IndexFunc(before, func(b table) bool { return b.name() == t.name() }); i >= 0 && *t.file.err == nil {
		*t.file.err = fmt.Errorf("%s: %s: a %s of this name is%s already", t.file.path, t.key, what, t.in(before[i]))
	}
}

func (m *set) readNodes() {
	for t := range m.each("node") {
		t.twice("node", m.nodes)
		m.nodes = append(m.nodes, t)
		if t.file != m.files[0].file {
			if m.Homes == nil {
				m.Homes = map[string]string{}
			}
			m.Homes[t.name()] = folder + "/" + filepath.Base(t.file.path)
		}
		t.only("id", "address", "kind", "parent", "reserve", "min_disk_gib", "max_temp_c")
		kind := t.text("kind")
		switch kind {
		case kindLinux, kindWindows, kindWSL:
		case "":
			t.fail("kind", `missing: "linux", "windows" or "wsl-vm"`)
		default:
			t.fail("kind", `%q is not a kind of machine: "linux", "windows" or "wsl-vm"`, kind)
		}
		windows := kind == kindWindows
		m.Kinds = append(m.Kinds, kind)
		m.Labels = append(m.Labels, label(t, kind))
		m.Sched.Machines = append(m.Sched.Machines, sched.MachineConfig{
			Name:        t.name(),
			Parent:      t.text("parent"),
			Reserve:     reserve(t.table("reserve"), windows),
			CountCommit: windows,
			MinDisk:     t.amount("min_disk_gib", sched.GiB),
			MaxTempC:    t.number("max_temp_c"),
		})
	}
	for i, c := range m.Sched.Machines {
		t := m.nodes[i]
		up := m.node(c.Parent)
		switch {
		case c.Parent != "" && up < 0:
			t.fail("parent", "there is no node %q: %s", c.Parent, m.known())
		case m.Kinds[i] == kindWSL && (up < 0 || m.Kinds[up] != kindWindows):
			// On its own it would be given memory that Windows has given away already, and nobody would read it.
			t.fail("parent", `a machine of kind "wsl-vm" needs the node of its Windows here`)
		}
		if id := m.Labels[i].ID; id == "" {
			continue
		} else if n := m.node(id); n >= 0 {
			t.fail("id", "%q is the name of a node%s: a command could mean either", id, t.in(m.nodes[n]))
		} else if first := slices.IndexFunc(m.Labels, func(l Label) bool { return l.ID == id }); first < i {
			t.fail("id", "%q is the ID of %s%s already", id, m.Sched.Machines[first].Name, t.in(m.nodes[first]))
		}
	}
	for i, c := range m.Sched.Machines {
		up := m.node(c.Parent)
		for range m.Sched.Machines { // as many steps as there are machines: enough to come back to this one
			if up < 0 {
				break
			}
			if m.Sched.Machines[up].Name == c.Name {
				m.nodes[i].fail("parent", "the node lies inside itself")
			}
			up = m.node(m.Sched.Machines[up].Parent)
		}
	}
}

var shortID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,7}$`)

// label reads what people know a machine by.
func label(t table, kind string) Label {
	l := Label{ID: t.text("id"), Address: t.text("address")}
	if t.has("id") && !shortID.MatchString(l.ID) {
		t.fail("id", "%q is no ID: a small letter, then at most 7 of a-z, 0-9 and -", l.ID)
	}
	if !t.has("address") {
		return l
	}
	if kind == kindWSL {
		t.fail("address", `a machine of kind "wsl-vm" has none of its own: it is reached through its parent`)
	}
	if _, err := netip.ParseAddr(l.Address); err != nil {
		t.fail("address", "expected an IP address such as \"192.0.2.10\", found %q", l.Address)
	}
	return l
}

// reserve wants every amount in writing: one that is left out would give jobs all that the machine has.
func reserve(t table, windows bool) sched.Level {
	t.only("cpu", "ram", "commit")
	switch {
	case !t.has("cpu"):
		t.fail("cpu", "missing: the threads that are never given to jobs")
	case !t.has("ram"):
		t.fail("ram", "missing: the GiB of memory that are never given to jobs")
	case windows && !t.has("commit"):
		t.fail("commit", "missing: the GiB of the commit limit that are never given to jobs")
	case !windows && t.has("commit"):
		t.fail("commit", `only a machine of kind "windows" has a commit limit`)
	}
	return sched.Level{CPU: t.amount("cpu", sched.Thread), Mem: t.amount("ram", sched.GiB), Commit: t.amount("commit", sched.GiB)}
}

func (m *set) readRunners() {
	for t := range m.each("runner") {
		t.twice("runner", m.runners)
		m.runners = append(m.runners, t)
		t.only("node", "labels", "ssh", "exclusive", "allow")
		r := sched.RunnerConfig{
			Name:      t.name(),
			Machine:   t.text("node"),
			Labels:    t.texts("labels"),
			SSH:       t.text("ssh"),
			Exclusive: t.text("exclusive"),
			Allow:     t.texts("allow"),
		}
		switch {
		case r.Machine == "":
			t.fail("node", "missing: the node on which jobs of this runner start")
		case m.node(r.Machine) < 0:
			t.fail("node", "there is no node %q: %s", r.Machine, m.known())
		case r.Exclusive == "" && len(r.Allow) > 0:
			t.fail("allow", "without exclusive the runner is open to every project")
		}
		m.Sched.Runners = append(m.Sched.Runners, r)
		if t.file != m.files[0].file {
			if m.Files == nil {
				m.Files = map[string]string{}
			}
			m.Files[r.Name] = folder + "/" + filepath.Base(t.file.path)
		}
	}
}

// shortest is the least that a time can be: below it a computer does nothing but look at the clock.
const shortest = 100 * time.Millisecond

// refresh reads how often everything is looked at.
func (m *Machines) refresh(t table) {
	if !t.has("refresh_ms") {
		return
	}
	n := t.number("refresh_ms")
	m.Timing.Refresh = time.Duration(n) * time.Millisecond
	if n != float64(int64(n)) || m.Timing.Refresh < shortest {
		t.fail("refresh_ms", "expected a whole number of milliseconds from %d on, found %v", shortest.Milliseconds(), n)
	}
}

// refreshFits looks at what depends on that time.
func (m *Machines) refreshFits(t table) {
	s, every := m.Sched.Times, m.Timing.Refresh
	// Two times, so that one that comes late does no harm. Halved, because the double of a very long time would run over.
	if every >= s.Stale-s.Stale/2 {
		t.fail("refresh_ms", "stale %v must be more than two times %d ms, or a machine closes when one report is late", s.Stale, every.Milliseconds())
	}
	if every >= s.HolderLost-s.HolderLost/2 {
		t.fail("refresh_ms", "holder_lost %v must be more than two times %d ms, or the controller ends the connection of an agent between two reports", s.HolderLost, every.Milliseconds())
	}
}

// endAfter is how long no work must be seen before it counts as ended, when the file does not say in how many readings.
const endAfter = 10 * time.Second

// endReadings is how many readings that takes. One alone is never enough.
func endReadings(every time.Duration) int { return max(2, int((endAfter+every-1)/every)) }

func (m *Machines) times(t table) {
	for _, name := range []string{"round", "refresh_ms"} {
		if t.has(name) {
			t.fail(name, "write refresh_ms = 1000, in milliseconds, above the first [table] of the file")
		}
	}
	s, own := &m.Sched.Times, &m.Timing
	limits := []struct {
		name string
		d    *time.Duration
	}{
		{"stale", &s.Stale},
		{"warm_agent", &s.WarmAgent},
		{"warm_boot", &s.WarmBoot},
		{"warm_drop", &s.WarmDrop},
		{"load_window", &s.LoadWindow},
		{"holder_lost", &s.HolderLost},
		{"idle", &s.Idle},
		{"grace", &s.Grace},
		{"keep_parked", &s.KeepParked},
		{"door_window", &s.DoorWindow},
		{"head_start", &s.HeadStart},
		{"long_run", &s.LongRun},
		{"long_wait", &s.LongWait},
		{"closed_door", &s.ClosedDoor},
		{"keep_finished", &s.KeepFinished},
		{"beat", &own.Beat},
		{"answer", &own.Answer},
		{"tick", &own.Tick},
		{"late", &own.Late},
	}
	known := []string{"end_readings"}
	for _, l := range limits {
		known = append(known, l.name)
	}
	t.only(known...)
	for _, l := range limits {
		t.duration(l.name, l.d)
		if *l.d > 0 && *l.d < shortest { // one that is not above zero has been refused already
			t.fail(l.name, "%v is below %v", *l.d, shortest)
		}
	}
	s.EndReadings = endReadings(max(own.Refresh, shortest)) // one that is shorter has been refused already
	if t.has("end_readings") {
		n := t.number("end_readings")
		s.EndReadings = int(n)
		if n < 1 || n != float64(s.EndReadings) {
			t.fail("end_readings", "expected a whole number from 1 on, found %v", n)
		}
	}
	// See Timing.Late. Subtracted one by one, because the sum of very long times would run over.
	if left := s.HolderLost - own.Beat; left <= 0 || left-own.Answer <= 0 || left-own.Answer-own.Late <= 0 {
		t.fail("late", "beat %v, answer %v and late %v together must stay below holder_lost %v, or commands that are still there count as gone",
			own.Beat, own.Answer, own.Late, s.HolderLost)
	}
	if own.Tick >= own.Late-own.Late/2 {
		t.fail("tick", "late %v must be more than two times tick %v, or the controller goes on as after a restart again and again", own.Late, own.Tick)
	}
}

func (m *set) here(t table) {
	m.Here = t.text("here")
	if m.Here == "" {
		return
	}
	i := m.node(m.Here)
	switch {
	case i < 0:
		t.fail("here", "there is no node %q: %s", m.Here, m.known())
	case m.Sched.Machines[i].Parent != "":
		t.fail("here", "%s lies in %s, but only the outermost machine reports for all of them", m.Here, m.Sched.Machines[i].Parent)
	}
}

func (m *Machines) offset(t table) {
	s := t.text("utc_offset")
	if s == "" {
		return
	}
	at, err := time.Parse("-07:00", s)
	_, m.Offset = at.Zone()
	if err != nil || max(m.Offset, -m.Offset) > 14*3600 { // no place on earth is further away
		t.fail("utc_offset", `expected an offset such as "+07:00", found %q`, s)
	}
}

// node returns the index of the machine, or -1.
func (m *Machines) node(name string) int {
	return slices.IndexFunc(m.Sched.Machines, func(c sched.MachineConfig) bool { return c.Name == name })
}

func (m *set) known() string {
	files := "the file has "
	if len(m.files) > 1 {
		files = "the files have "
	}
	var names []string
	for _, c := range m.Sched.Machines {
		names = append(names, c.Name)
	}
	if len(names) == 0 {
		return files + "no nodes"
	}
	return files + strings.Join(names, ", ")
}
