package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// The names of what is counted.
const (
	unitCPU    = "CPU (Threads)"
	unitRAM    = "RAM (GiB)"
	unitCommit = "Commit (GiB)"
	unitDisk   = "Disk (GiB)"
)

// short writes a whole number without its .0: 8, 2.5.
func short(number string) string { return strings.TrimSuffix(number, ".0") }

func threads(milli int64) string {
	if milli == 1000 {
		return "1 thread"
	}
	return short(view.Threads(milli)) + " threads"
}

func gib(bytes int64) string { return short(view.GiB(bytes)) + " GiB" }

// amount writes how much of a resource, by the words of view.Block.
func amount(resource string, n int64) string {
	if resource == "threads" {
		return threads(n)
	}
	return gib(n)
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func jobs(n int) string {
	if n == 0 {
		return "No job"
	}
	return count(n, "job", "jobs")
}

// place is where a job stands in the queue.
func place(n, of int) string {
	if n >= 1 && n <= 3 {
		return fmt.Sprintf("%s of %d", [...]string{"first", "second", "third"}[n-1], of)
	}
	return fmt.Sprintf("number %d of %d", n, of)
}

func listed(names []string) string {
	if n := len(names); n > 1 {
		return strings.Join(names[:n-1], ", ") + " and " + names[n-1]
	}
	return strings.Join(names, "")
}

// upper makes a sentence of a piece of one.
func upper(text string) string {
	r, n := utf8.DecodeRuneInString(text)
	if n == 0 {
		return text
	}
	return string(unicode.ToUpper(r)) + text[n:]
}

// zone is where times of day are shown: that of the controller's configuration.
func zone(a *view.Answer) *time.Location { return time.FixedZone("", a.Controller.Offset) }

// day writes a time with its day when that is not the one of now.
func day(t, now time.Time, layout string) string {
	t = t.In(now.Location())
	if t.Format(time.DateOnly) != now.Format(time.DateOnly) {
		return t.Format("02/01 15:04")
	}
	return t.Format(layout)
}

// limit is a time from the configuration of the controller, or the usual one when it does not say.
func limit(a *view.Answer, name string, usual time.Duration) time.Duration {
	if a != nil && a.Controller.Times[name] > 0 {
		return time.Duration(a.Controller.Times[name]) * time.Second
	}
	return usual
}

// span writes a limit in the largest unit that fits: 15 min, 24 hours.
func span(d time.Duration) string {
	switch {
	case d >= 2*time.Hour && d%time.Hour == 0:
		return fmt.Sprintf("%d hours", d/time.Hour)
	case d >= time.Minute && d%time.Minute == 0:
		return fmt.Sprintf("%d min", d/time.Minute)
	}
	return view.Ago(d)
}

func machine(a *view.Answer, name string) *view.Machine {
	for i := range a.Machines {
		if a.Machines[i].Name == name {
			return &a.Machines[i]
		}
	}
	return nil
}

// called is what a machine is called where another one is meant only in passing: its ID, or its name when it has none.
func called(a *view.Answer, name string) string {
	if v := machine(a, name); v != nil && v.ID != "" {
		return v.ID
	}
	return name
}

// on is the machine of a job.
func on(j *view.Job) string { return cmp.Or(j.Machine, j.Runner) }

// old: the last numbers of the machine are from too long ago to say something about now.
func old(a *view.Answer, m *view.Machine) bool {
	return !m.Read.IsZero() && a.Made.Sub(m.Read) > limit(a, "stale", 15*time.Second)
}

// silent: nothing is known of the machine as it is now.
func silent(a *view.Answer, m *view.Machine) bool {
	return m != nil && (m.Read.IsZero() || old(a, m) || m.Closed != nil && (m.Closed.Kind == "silent" || m.Closed.Kind == "off"))
}

// unheard: nothing has come from the machine since the controller started. In a trouble its agent has reported, only without numbers.
func unheard(m *view.Machine) bool {
	return m.Read.IsZero() && m.Closed != nil && (m.Closed.Kind == "silent" || m.Closed.Kind == "resting") // resting: the one around it
}

// starts are the sentences of view.StartsAt, with times of day in the zone of the screen. For a silent machine they say for how long.
func starts(a *view.Answer, j view.Job, narrow bool) []string {
	at := zone(a)
	j.Arrived, j.Expires = j.Arrived.In(at), inZone(j.Expires, at)
	j.Choices = slices.Clone(j.Choices)
	for i := range j.Choices {
		blocks := slices.Clone(j.Choices[i].Blocks)
		for k := range blocks {
			b := &blocks[k]
			b.Ends = inZone(b.Ends, at)
			if m := machine(a, b.Machine); b.Kind == "silent" && m != nil && !m.Read.IsZero() {
				b.Why = b.Machine + " has not reported for " + view.Ago(a.Made.Sub(m.Read))
			}
		}
		j.Choices[i].Blocks = blocks
	}
	return view.StartsAt(j, a.Made, narrow)
}

// starts are the sentences about a waiting job in the lists. The controller sends choices only for the first jobs of a long queue; the
// details have them for each. Its reason would name runners.
func (m Model) starts(j view.Job, narrow bool) []string {
	switch {
	case len(j.Choices) > 0 || j.Phase != view.PhaseQueued:
		return onMachines(m.Data, j, narrow)
	case m.Away != nil: // then Enter opens nothing
		return []string{"Not known now"}
	}
	return []string{"Press Enter to see what it waits for"}
}

// onMachines are the sentences of starts with the names of machines in place of those of runners. Each machine has one sentence: of two
// runners on it the one that helps first counts, because the other sentence would contradict it.
func onMachines(a *view.Answer, j view.Job, narrow bool) []string {
	first := func(all ...view.Choice) string {
		one := j
		one.Choices = all
		return append(starts(a, one, narrow), "")[0]
	}
	var each []view.Choice
	for _, c := range j.Choices {
		c.Runner = cmp.Or(c.Machine, c.Runner)
		i := slices.IndexFunc(each, func(e view.Choice) bool { return e.Runner == c.Runner })
		if i < 0 {
			each = append(each, c)
		} else if first(each[i], c) != first(each[i]) {
			each[i] = c
		}
	}
	j.Choices = each
	return starts(a, j, narrow)
}

func inZone(t time.Time, at *time.Location) time.Time {
	if t.IsZero() {
		return t
	}
	return t.In(at)
}
