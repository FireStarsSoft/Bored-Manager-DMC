package sched

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

var sizes = map[Size]Amount{
	SizeS: {2 * Thread, 2 * GiB},
	SizeM: {8 * Thread, 6 * GiB},
	SizeL: {12 * Thread, 12 * GiB},
}

// The largest request, and the largest amount in a report. More than any machine has, and small enough that sums of many
// never overflow.
const (
	mostCPU int64 = 1 << 30 // thousandths of a thread
	mostMem int64 = 1 << 50 // bytes
)

// absurd tells whether one of the amounts is more than any machine has.
func absurd(cpu int64, bytes ...int64) bool {
	return cpu > mostCPU || slices.ContainsFunc(bytes, func(v int64) bool { return v > mostMem })
}

func (ev Submit) apply(t *turn) string {
	if ev.Key != "" {
		if id := t.byKey(ev.Key); id != "" {
			t.res.Repeated = true
			if t.ticket(id) != nil || t.lease(id) != nil {
				t.wait(id, ev.Who, ev.From, ev.Runs)
			}
			return id
		}
	}
	asked, problem := ev.check()
	if problem != "" {
		t.refuse(CodeInvalid, problem)
		return ""
	}
	r := request{
		Key: ev.Key, From: ev.From, Project: ev.Project, Name: ev.Name, Description: kept(ev.Description), Important: ev.Important,
		Asked: asked, CPUMax: ev.CPUMax, MemMax: ev.MemMax, MemSoft: ev.MemSoft, Only: ev.Runner, Need: slices.Clone(ev.Need),
		Containers: slices.Clone(ev.Containers), ComposeProject: ev.ComposeProject, Arrived: t.now,
	}
	if ev.Runner == "" && !slices.Contains(ev.Need, "windows") && !slices.Contains(ev.Need, "linux") {
		r.Need = append(r.Need, "linux")
	}
	if r.Runners, problem = t.runnersFor(&r); problem != "" {
		t.refuse(CodeImpossible, problem)
		return ""
	}
	if ev.Important {
		for _, k := range t.tickets {
			if k.Important && k.Project == ev.Project {
				t.refuse(CodeInvalid, fmt.Sprintf("%s has an important ticket in the queue already: %s", ev.Project, k.ID))
				return ""
			}
		}
	}
	t.count++
	r.ID, r.Num = jobID(t.count), t.count
	if ev.Important {
		r.Reason = kept(ev.Reason)
	}
	k := &ticket{request: r, waiters: []waiter{{ev.Who, t.now, ev.Runs}}}
	if ev.Runs {
		k.Worker = ev.Who
	}
	t.tickets = append(t.tickets, k)
	slices.SortStableFunc(t.tickets, t.order)
	t.changed(k.ID, PhaseQueued, "")
	return k.ID
}

// jobID is the ID of the job with this number.
func jobID(num int64) string { return fmt.Sprintf("j%d", num) }

// kept returns a text without the space around it, as a copy: the state must not hold on to all that was sent.
func kept(text string) string { return strings.Clone(strings.TrimSpace(text)) }

// order: by time of arrival, an important ticket as if it had come earlier.
func (s *State) order(a, b *ticket) int {
	at := func(k *ticket) Point {
		if k.Important {
			return k.Arrived.Add(-s.lay.times.HeadStart)
		}
		return k.Arrived
	}
	return cmp.Or(cmp.Compare(at(a), at(b)), cmp.Compare(a.Num, b.Num))
}

func (s *State) byKey(key string) string {
	for _, k := range s.tickets {
		if k.Key == key {
			return k.ID
		}
	}
	for _, l := range s.leases {
		if l.Key == key {
			return l.ID
		}
	}
	for _, f := range s.finished {
		if f.Key == key {
			return f.ID
		}
	}
	return ""
}

// The names that a request gives. Neither needs quotes in a command, and the project can be the first part of the name of a
// container, a compose project or a unit.
var (
	projectName = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,14}[a-z0-9])?$`)
	jobName     = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,23}$`)
)

// longest is the most characters that a text for people may have.
const longest = 200

// wrongLine says what is wrong with a text for people that is not empty, or nothing.
func wrongLine(what, text string) string {
	text = strings.TrimSpace(text)
	if !utf8.ValidString(text) {
		return "the " + what + " must be text in valid UTF-8"
	}
	if n := utf8.RuneCountInString(text); n > longest {
		return fmt.Sprintf("the %s has %d characters, at most %d are allowed", what, n, longest)
	}
	for _, r := range text {
		if unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) {
			return fmt.Sprintf("the %s must be one line without control or format characters, and it has %U", what, r)
		}
	}
	return ""
}

// check looks at the request alone. It returns the amounts asked for, or what is wrong.
func (ev Submit) check() (asked Amount, problem string) {
	most := ev.CPUMax || ev.MemMax
	badDescription, badReason := wrongLine("description", ev.Description), wrongLine("reason", ev.Reason)
	switch {
	case !projectName.MatchString(ev.Project):
		return asked, "the project must be 1 to 16 small letters, digits and -, start with a letter and not end with -"
	case !jobName.MatchString(ev.Name):
		return asked, "the name must be 1 to 24 small letters, digits, ., _ and -, and start with a letter or a digit"
	case strings.TrimSpace(ev.Description) == "":
		return asked, fmt.Sprintf("the job needs a description: one line of at most %d characters", longest)
	case badDescription != "":
		return asked, badDescription
	case ev.Who == "":
		return asked, "the waiting command has no name"
	case ev.From == "":
		return asked, "the machine it was typed on is not given"
	case ev.Important && strings.TrimSpace(ev.Reason) == "":
		return asked, "an important job needs a reason"
	case ev.Important && badReason != "":
		return asked, badReason
	case ev.Important && (most || ev.Size == SizeAuto):
		return asked, "an important job must state its size: a number, or size s, m or l, not auto or max"
	case slices.Contains(ev.Need, "windows") && slices.Contains(ev.Need, "linux"):
		return asked, "no runner is windows and linux together; for both, ask for the Linux runner inside the Windows machine"
	case ev.Size != "" && (ev.CPU != 0 || ev.Mem != 0 || most):
		return asked, "give a size or CPU and memory, not both"
	case slices.ContainsFunc(ev.Containers, func(s string) bool { return !plain(s) }):
		return asked, "a container must have a name without spaces"
	case ev.ComposeProject != "" && !plain(ev.ComposeProject):
		return asked, "the compose project must be a name without spaces"
	}
	asked = Amount{ev.CPU, ev.Mem}
	if ev.Size != "" {
		var known bool
		if asked, known = sizes[ev.Size]; !known && ev.Size != SizeAuto {
			return asked, fmt.Sprintf("there is no size %q: use s, m, l or auto", ev.Size)
		}
	}
	if ev.Size == SizeAuto {
		if ev.Peak.CPU < 0 || ev.Peak.Mem < 0 || absurd(ev.Peak.CPU, ev.Peak.Mem) {
			return asked, "the earlier use is below zero, or more than any machine has"
		}
		asked = sizes[SizeM] // for what is not known
		if ev.Peak.CPU > 0 {
			asked.CPU = ev.Peak.CPU
		}
		if ev.Peak.Mem > 0 {
			asked.Mem = ev.Peak.Mem + (ev.Peak.Mem+1)/2
		}
		if l := sizes[SizeL]; asked.CPU > l.CPU || asked.Mem > l.Mem {
			return asked, fmt.Sprintf("earlier runs need more than size l; if that is right, say it: --cpus %s --mem %sg", threads(asked.CPU), roundedUp(asked.Mem))
		}
	}
	switch {
	case asked.CPU <= 0 || asked.Mem <= 0:
		return asked, "CPU and memory must both be given, above zero"
	case absurd(asked.CPU, asked.Mem):
		return asked, "that is more than any machine has"
	case ev.MemSoft < 0 || ev.MemSoft > asked.Mem:
		return asked, "the soft memory must be between zero and the memory asked for"
	}
	return asked, ""
}

func plain(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
}

// roundedUp writes memory in GiB with one digit, never less than v.
func roundedUp(v int64) string {
	tenth := (v*10 + GiB - 1) / GiB
	return strings.TrimSuffix(fmt.Sprintf("%d.%d", tenth/10, tenth%10), ".0")
}

// option is a runner that a request names or could name.
type option struct {
	runner *runner
	miss   string // why it can never take the request as things are; empty: it can
}

// options goes through the runners with the configuration and the sizes of now, not those from when the request came. When
// several in one tree of machines suit, only the first of them is an option.
func (s *State) options(r *request) (out []option) {
	var taken []int
	for i := range s.lay.runners {
		run := &s.lay.runners[i]
		if r.Only != "" && r.Only != run.Name {
			continue
		}
		root, miss := s.lay.machines[run.machine].root, s.miss(run, r)
		if miss == "" && slices.Contains(taken, root) {
			continue
		}
		if miss == "" {
			taken = append(taken, root)
		}
		out = append(out, option{run, miss})
	}
	return out
}

// runnersFor returns the runners that could take the request if they were empty, or why there is none.
func (s *State) runnersFor(r *request) (names []string, problem string) {
	options := s.options(r)
	var misses []string
	for _, o := range options {
		if o.miss == "" {
			names = append(names, o.runner.Name)
		} else {
			misses = append(misses, o.runner.Name+": "+o.miss)
		}
	}
	switch {
	case len(names) > 0:
		return names, ""
	case len(misses) == 0 && r.Only != "":
		return nil, "there is no runner " + r.Only
	case len(misses) == 0:
		return nil, "there is no runner"
	}
	return nil, "no runner could ever take it. " + strings.Join(misses, "; ")
}

// miss says why a runner can never take the request, or nothing.
func (s *State) miss(run *runner, r *request) string {
	for _, l := range r.Need {
		if !slices.Contains(run.Labels, l) {
			return "it lacks the label " + l
		}
	}
	if run.Exclusive != "" {
		if r.Only == "" && !slices.Contains(r.Need, run.Exclusive) {
			return "it is only for jobs that ask for the label " + run.Exclusive
		}
		if !slices.Contains(run.Allow, r.Project) {
			return r.Project + " is not approved for it"
		}
	}
	if run.SSH == "" && !s.lay.sameTree(r.From, run.Machine) {
		return "it cannot be reached from " + r.From
	}
	for _, m := range s.lay.machines[run.machine].path {
		if !s.machines[m].known() { // never measured: it waits for the first reading
			continue
		}
		size, p := s.size(m), s.lay.machines[m]
		switch {
		case r.Asked.CPU > size.CPU:
			return fmt.Sprintf("%s has %s threads for jobs, %s are asked for", p.Name, threads(size.CPU), threads(r.Asked.CPU))
		case r.Asked.Mem > size.Mem:
			return fmt.Sprintf("%s has %s of memory for jobs, %s are asked for", p.Name, gib(size.Mem), gib(r.Asked.Mem))
		case p.CountCommit && r.Asked.Mem > size.Commit:
			return fmt.Sprintf("%s has %s of commit for jobs, %s are asked for", p.Name, gib(size.Commit), gib(r.Asked.Mem))
		}
	}
	return ""
}
