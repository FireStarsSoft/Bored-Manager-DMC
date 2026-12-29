package view

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// longestSentence is enough for every sentence of the controller. A reason from an agent may be longer.
const longestSentence = 300

// Starts is [StartsAt] for a job without the moment of its answer. It guesses that moment from how long the job has waited, which
// stands still while the controller is off: after that a day can be named that is wrong.
func Starts(j Job, narrow bool) []string {
	return StartsAt(j, j.Arrived.Add(time.Duration(j.Waited)*time.Second), narrow)
}

// StartsAt says when a waiting job starts: one sentence for each runner that could take it, the most useful one first; for a parked
// job one sentence in all. A runner that can never take the job is only named when there is no other. A job that waits always has a
// sentence, any other job has none. now is [Answer.Made]: a time on another day is written with its day. narrow leaves out amounts.
// The screen and the commands take their sentences from here.
//
// Times of day are written in the zone of the times in the job. They come in UTC, which is then named; the reader moves them with
// In to the zone of [Controller.Offset]. The sentences are clean, see [Clean].
func StartsAt(j Job, now time.Time, narrow bool) []string {
	var all []string
	switch j.Phase {
	case PhaseParked:
		text := "Parked: nobody waits for it"
		if !j.Expires.IsZero() {
			text += ", kept until " + clock(j.Expires, now)
		}
		all = []string{text}
	case PhaseQueued:
		choices := slices.DeleteFunc(slices.Clone(j.Choices), func(c Choice) bool { return c.Never })
		if len(choices) == 0 {
			choices = slices.Clone(j.Choices)
		}
		slices.SortStableFunc(choices, moreUseful)
		for _, c := range choices {
			all = append(all, c.say(now, narrow))
		}
		if all == nil {
			all = []string{"Not now: " + cmp.Or(j.Why, "the controller gives no reason")}
		}
	}
	for i := range all {
		all[i] = Clean(all[i], longestSentence)
	}
	return all
}

// moreUseful puts first the runner where the end of other jobs is enough: the one that needs the fewest of them, then the one that
// waits for the older job. Next come closed machines, because that may need a person, and then the rest.
func moreUseful(a, b Choice) int {
	if by := cmp.Compare(a.rank(), b.rank()); by != 0 || a.rank() > 0 {
		return by
	}
	x, y := a.ends()[0], b.ends()[0]
	return cmp.Or(cmp.Compare(len(x), len(y)), cmp.Compare(len(x[0]), len(y[0])), cmp.Compare(x[0], y[0])) // j99 is older than j100
}

func (c Choice) rank() int {
	if c.ends() != nil {
		return 0
	}
	switch c.block().Kind {
	case "duplicate", "off", "trouble", "silent", "untested", "paused", "resting", "disk", "no-temperature", "hot":
		return 1
	case "delays", "crowd", "": // it would fit
		return 2
	}
	return 3
}

// block is the first one: they are all of one kind, or the first one hides the others.
func (c Choice) block() Block {
	if len(c.Blocks) == 0 {
		return Block{}
	}
	return c.Blocks[0]
}

// ends returns After as far as it says something. That the job may start after the one that it would delay is known already.
func (c Choice) ends() [][]string {
	b := c.block()
	news := func(set []string) bool {
		return len(set) > 0 && !(b.Kind == "delays" && len(set) == 1 && set[0] == b.Job)
	}
	if !slices.ContainsFunc(c.After, news) {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(c.After), func(set []string) bool { return len(set) == 0 })
}

func (c Choice) say(now time.Time, narrow bool) string {
	if sets := c.ends(); sets != nil {
		return "On " + c.Runner + " after " + after(sets)
	}
	b := c.block()
	switch {
	case c.Never:
		return "Never on " + c.Runner + ": " + Without(c.Runner, b.say(now, narrow))
	case b.Kind == "":
		return "Fits on " + c.Runner + " now"
	case b.Kind == "delays":
		return "Fits on " + c.Runner + " now, but would delay " + b.Job
	case b.Kind == "crowd":
		return "Fits on " + c.Runner + " now, but might delay " + b.Job
	}
	return "Not on " + c.Runner + ": " + Without(c.Runner, b.say(now, narrow))
}

// Without takes the name of a machine off the front of a reason, for a place where it stands already.
func Without(machine, why string) string {
	if rest, ok := strings.CutPrefix(why, machine+": "); ok {
		return rest
	}
	return strings.TrimPrefix(why, machine+" ")
}

// after says which jobs have to end. Sets of one job are alternatives that are easy to read; of larger ones only the first is said,
// which is the smallest.
func after(sets [][]string) string {
	var single []string
	for _, set := range sets {
		if len(set) == 1 {
			single = append(single, set[0])
		}
	}
	first := sets[0]
	switch {
	case single != nil:
		return listed(single, "or") + " ends"
	case len(first) > 3:
		return fmt.Sprintf("%d jobs end, %s among them", len(first), first[0])
	}
	return listed(first, "and") + " end"
}

func listed(ids []string, word string) string {
	last := len(ids) - 1
	if last == 0 {
		return ids[0]
	}
	return strings.Join(ids[:last], ", ") + " " + word + " " + ids[last]
}

// say writes the block. For a kind that is not known here, and where Why has no more in it than is needed, it is Why.
func (b Block) say(now time.Time, narrow bool) string {
	free := int64(0)
	if b.Free != nil {
		free = *b.Free
	}
	switch b.Kind {
	case "outside":
		switch {
		case narrow || b.Free == nil:
			return "other load on " + b.Machine + " is too high"
		case free <= 0:
			return "other load on " + b.Machine + " leaves no " + b.Resource
		}
		return "other load on " + b.Machine + " leaves only " + amount(b.Resource, free)
	case "full":
		if narrow || b.Free == nil {
			return "jobs on " + b.Machine + " leave too little"
		}
		return b.Machine + " has " + amount(b.Resource, max(free, 0)) + " free, " + bare(b.Resource, b.Need) + " needed"
	case "paused":
		if b.Ends.IsZero() {
			return b.Machine + " is paused"
		}
		return b.Machine + " is paused until " + clock(b.Ends, now)
	case "resting":
		if !b.Ends.IsZero() {
			return b.Machine + " rests until " + clock(b.Ends, now)
		}
	case "disk":
		if narrow {
			return b.Machine + " has too little free disk"
		}
	case "hot":
		if narrow {
			return b.Machine + " is too hot"
		}
	case "size":
		if narrow {
			return b.Machine + " has too little " + b.Resource + " for it"
		}
	}
	return cmp.Or(b.Why, "the controller gives no reason")
}

func amount(resource string, n int64) string {
	if resource == "threads" {
		return Threads(n) + " threads"
	}
	return GiB(n) + " GiB of " + resource
}

func bare(resource string, n int64) string {
	if resource == "threads" {
		return Threads(n)
	}
	return GiB(n)
}

// clock writes a time of day, with the day when that is not the one of now.
func clock(t, now time.Time) string {
	text := t.Format("15:04")
	if t.Location() == time.UTC {
		text += " UTC"
	}
	day := func(t time.Time) string { return t.Format("2006-01-02") }
	switch now = now.In(t.Location()); day(t) {
	case day(now):
		return text
	case day(now.AddDate(0, 0, 1)):
		return text + " tomorrow"
	}
	return text + " on " + t.Format("02/01")
}
