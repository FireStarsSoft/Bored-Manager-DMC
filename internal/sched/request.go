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
		Containers: slices.Clone(ev.Containers), ComposeProject: ev.ComposeProject, Shared: ev.Most > 0, Arrived: t.now,
	}
	out, problem := t.crowded(&ev)
	if problem != "" {
		t.refuse(CodeInvalid, problem)
		return ""
	}
	if ev.Runner == "" && !slices.Contains(ev.Need, "windows") && !slices.Contains(ev.Need, "linux") {
		r.Need = append(r.Need, "linux")
	}
	if r.Runners, problem, t.res.Choices = t.runnersFor(&r); problem != "" {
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
	if out != nil { // only now: a request that is refused ends nothing
		t.endTicket(out, CauseExpired)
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

// mostOpen is how many jobs can wait or have a seat at one time. More than all machines work off in days, and few enough that the
// whole queue is one answer and each event is quick.
const mostOpen = 500

// crowded looks whether there is room for one more job. When there is none, out is the ticket that has to end for it, or text says why
// it is refused.
//
// Only a parked ticket that came with a share makes room, the oldest one. A request with a share takes it from its own machine alone:
// jobs that people typed there, and those of other machines, are none of its business. Without that, commands that were cancelled
// would keep all later ones of the same key out for as long as their tickets are kept.
func (s *State) crowded(ev *Submit) (out *ticket, text string) {
	own := func(r *request) bool { return r.Shared && r.From == ev.From }
	share := 0
	for _, k := range s.tickets {
		if own(&k.request) {
			share++
		}
		if k.Parked && k.Shared && (ev.Most <= 0 || k.From == ev.From) && (out == nil || k.Num < out.Num) {
			out = k
		}
	}
	for _, l := range s.leases {
		if own(&l.request) {
			share++
		}
	}
	switch {
	case len(s.tickets)+len(s.leases) >= mostOpen:
		text = fmt.Sprintf("%d jobs wait or have a seat, more are not taken: ask again when some of them have ended", mostOpen)
	case ev.Most > 0 && share >= ev.Most:
		text = fmt.Sprintf("%d jobs that keys like this one asked for on %s wait or have a seat, none of them is parked, and no more are taken: ask again when some of them have ended", share, ev.From)
	default:
		return nil, ""
	}
	if out != nil {
		return out, ""
	}
	return nil, text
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

// GoodProject tells whether a project can have this name. It is asked wherever somebody names one: a name that is only refused later has already
// been written down by then.
func GoodProject(name string) bool { return projectName.MatchString(name) }

// longest is the most characters that a text for people may have.
const longest = 200

// LongestName is how many bytes a name that somebody else has made up can have, such as that of a container or of a command: twice
// what is usual. All of them stay in the state for days.
const LongestName = 128

// mostNames is how many containers or labels one request can name. Work with more containers has a compose project, which is one name.
const mostNames = 20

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
	case len(ev.Key) > LongestName || len(ev.Who) > LongestName || len(ev.From) > LongestName:
		return asked, fmt.Sprintf("the key, the command and the machine must have names of at most %d bytes", LongestName)
	case len(ev.Containers) > mostNames:
		return asked, fmt.Sprintf("it names %d containers, at most %d are allowed: give the compose project instead", len(ev.Containers), mostNames)
	case len(ev.Need) > mostNames:
		return asked, fmt.Sprintf("it names %d labels, at most %d are allowed", len(ev.Need), mostNames)
	case len(ev.ComposeProject) > LongestName || slices.ContainsFunc(slices.Concat(ev.Containers, ev.Need), func(s string) bool { return len(s) > LongestName }):
		return asked, fmt.Sprintf("a container, a compose project or a label has a name of more than %d bytes", LongestName)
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
	miss   *Block // why it can never take the request as things are; nil: it can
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
		if miss == nil && slices.Contains(taken, root) {
			continue
		}
		if miss == nil {
			taken = append(taken, root)
		}
		out = append(out, option{run, miss})
	}
	return out
}

// runnersFor returns the runners that could take the request if they were empty, or why there is none: in a sentence and by runner.
func (s *State) runnersFor(r *request) (names []string, problem string, none []Choice) {
	options := s.options(r)
	var misses []string
	for _, o := range options {
		if o.miss == nil {
			names = append(names, o.runner.Name)
		} else {
			misses = append(misses, o.runner.Name+": "+o.miss.Why)
			none = append(none, never(o.runner.Name, o.runner.Machine, *o.miss))
		}
	}
	switch {
	case len(names) > 0:
		return names, "", nil
	case len(misses) == 0 && r.Only != "":
		return nil, "there is no runner " + r.Only, nil
	case len(misses) == 0:
		return nil, "there is no runner", nil
	}
	return nil, "no runner could ever take it. " + strings.Join(misses, "; "), none
}

// miss says why a runner can never take the request, or nothing.
func (s *State) miss(run *runner, r *request) *Block {
	block := func(kind BlockKind, resource, why string) *Block {
		return &Block{Kind: kind, Machine: run.Machine, Resource: resource, Why: why}
	}
	for _, l := range r.Need {
		if !slices.Contains(run.Labels, l) {
			return block(BlockLabel, l, "it lacks the label "+l)
		}
	}
	if run.Exclusive != "" {
		if r.Only == "" && !slices.Contains(r.Need, run.Exclusive) {
			return block(BlockExclusive, run.Exclusive, "it is only for jobs that ask for the label "+run.Exclusive)
		}
		if !slices.Contains(run.Allow, r.Project) {
			return block(BlockApproval, "", r.Project+" is not approved for it")
		}
	}
	if run.SSH == "" && !s.lay.sameTree(r.From, run.Machine) {
		return block(BlockReach, "", "it cannot be reached from "+r.From)
	}
	for _, m := range s.lay.machines[run.machine].path {
		if !s.machines[m].known() { // never measured: it waits for the first reading
			continue
		}
		size, p := s.size(m), s.lay.machines[m]
		small := func(resource string, need, free int64, why string) *Block {
			return &Block{Kind: BlockSize, Machine: p.Name, Resource: resource, Need: need, Free: free, Why: why}
		}
		switch {
		case r.Asked.CPU > size.CPU:
			return small("threads", r.Asked.CPU, size.CPU, fmt.Sprintf("%s has %s threads for jobs, %s are asked for", p.Name, threads(size.CPU), threads(r.Asked.CPU)))
		case r.Asked.Mem > size.Mem:
			return small("memory", r.Asked.Mem, size.Mem, fmt.Sprintf("%s has %s of memory for jobs, %s are asked for", p.Name, gib(size.Mem), gib(r.Asked.Mem)))
		case p.CountCommit && r.Asked.Mem > size.Commit:
			return small("commit", r.Asked.Mem, size.Commit, fmt.Sprintf("%s has %s of commit for jobs, %s are asked for", p.Name, gib(size.Commit), gib(r.Asked.Mem)))
		}
	}
	return nil
}
