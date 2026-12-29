package sched

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

var mutate = flag.Bool("mutations", false, "TestMutations builds the package once for every broken rule and runs the other tests on it (two to three minutes)")

// edit replaces a text that is in the file exactly once.
type edit struct{ file, old, new string }

// mutation is one rule broken on purpose.
type mutation struct {
	name  string
	edits []edit
	by    string // the test that must notice it by itself; empty: any
}

// noticedBy names the only test that is run on the fault, so that no other one hides that it is blind.
func (m mutation) noticedBy(test string) mutation {
	m.by = test
	return m
}

func broken(name string, texts ...string) mutation {
	m := mutation{name: name}
	if len(texts)%3 != 0 {
		panic(fmt.Sprintf("%q: the last edit is not complete", name))
	}
	for i := 0; i < len(texts); i += 3 {
		m.edits = append(m.edits, edit{texts[i], texts[i+1], texts[i+2]})
	}
	return m
}

func mutations() []mutation {
	const admit, choice, clock, config, door, lease, machine, request, snapshot, state, view = "admit.go", "choice.go", "clock.go", "config.go", "door.go", "lease.go", "machine.go", "request.go", "snapshot.go", "state.go", "view.go"
	return []mutation{
		// The properties.
		broken("the samples from before a drop count", machine, `t.machines[m].loads, t.machines[m].read = nil, 0`, `t.machines[m].read = 0`, machine, `		t.rest(m, t.lay.times.WarmDrop)
`, ``).noticedBy("TestTruth"),
		broken("a machine rests when its agent is back, not when it is read again", machine, `	if !t.heard(i) {`, `	if !t.heard(i) && t.lay.machines[i].root == i {`).noticedBy("TestTruth"),
		broken("only the newest outside load counts", machine, `peak, cpu = peak.most(s.v), cpu+s.v.CPU`, `peak, cpu = s.v, cpu+s.v.CPU`).noticedBy("TestTruth"),
		broken("what a silent machine said last counts for ever", machine, `return !at.IsZero() && s.now.Sub(at) <= s.lay.times.Stale
	}
	m := `, `return !at.IsZero()
	}
	m := `).noticedBy("TestNames"),
		broken("the stored identity of a machine counts as said", snapshot, `		s.machines[i] = m
`, `		if m.Boot != "" {
			m.says, m.said = m.Boot, v.Now.Add(1000*time.Hour)
		}
		s.machines[i] = m
`, snapshot, `	"slices"
`, `	"slices"
	"time"
`).noticedBy("TestNames"),
		broken("a restart forgets that a command is in the seat", snapshot, `			l.First = s.now
`, `			l.First = 0
`).noticedBy("TestRestart"),
		broken("a restart cuts the steps off", snapshot, `		for i := range l.Steps {
			l.Steps[i].sign = s.now
		}
`, `		l.Steps = nil
`).noticedBy("TestRestart"),
		broken("the time line follows the wall clock", clock, `c.from.Add(now.Sub(c.start))`, `c.from.Add(now.Round(0).Sub(c.start.Round(0)))`).noticedBy("TestClock"),

		// Room.
		broken("a job counts only on its own machine", admit, `		if on && pools[i].kind == "threads" {`, `		on = on && pools[i].machine == m
		if on && pools[i].kind == "threads" {`, view, `if s.lay.under(l.at, i) {`, `if l.at == i {`),
		broken("use above the request is not counted", lease, `return Amount{max(l.Given.CPU, l.Use.CPU), max(l.Given.Mem, l.Use.Mem)}`, `return l.Given`),
		broken("outside load is smoothed before the jobs are taken off", machine, `	load := in.Used
`, `	load, ours := in.Used, Level{}
`, machine, `load = load.minus(Level{j.Use.CPU, j.Use.Mem, j.Use.Mem})`, `ours = ours.plus(Level{j.Use.CPU, j.Use.Mem, j.Use.Mem})`,
			machine, `	peak.CPU = (cpu + n - 1) / n`, `	peak.CPU = (cpu + n - 1) / n
	peak = peak.minus(ours).most(Level{})
`),
		broken("a dropped job closes nothing", lease, `		t.measureAgain(l.at)
`, ``),
		broken("a dropped job does not close the machine around", machine, `	for _, m := range t.lay.machines[i].path {
		t.machines`, `	for _, m := range t.lay.machines[i].path[:1] {
		t.machines`),
		broken("after a drop the machine rests only as after a gap in its readings", machine, `t.rest(m, t.lay.times.WarmDrop)`, `t.rest(m, t.lay.times.WarmAgent)`),
		broken("a drop forgets the largest room of the last half hour", machine, `t.machines[m].loads, t.machines[m].read = nil, 0`, `t.machines[m].loads, t.machines[m].read, t.machines[m].rooms = nil, 0, nil`),
		broken("a dropped ticket closes the machines", lease, `		t.endTicket(k, CauseDropped)
`, `		t.endTicket(k, CauseDropped)
		for i := range t.machines {
			t.measureAgain(i)
		}
`),
		broken("a job on a machine that was not read is taken off on the one around", machine, `			delete(jobs, l.ID)
`, ``),

		// The door.
		broken("nobody keeps places free", admit, `		if p == k {`, `		if true {`),
		broken("tickets ahead are not counted in the door", admit, `		if q == p {`, `		if true {`),
		broken("the door looks only at the room of now", admit, `[]load{t.room, t.best}`, `[]load{t.room}`),
		broken("the door looks only at the largest room", admit, `[]load{t.room, t.best}`, `[]load{t.best}`),
		broken("no job counts as a long one", admit, `return !l.Started.IsZero() && s.past(l.Started, s.lay.times.LongRun)`, `return false`),
		broken("a long run counts from the seat", admit, `return !l.Started.IsZero() && s.past(l.Started, s.lay.times.LongRun)`, `return s.past(l.Granted, s.lay.times.LongRun)`),
		broken("a long wait does not bring the door back", admit, `patient := s.past(p.Arrived, s.lay.times.LongWait)`, `patient := false`),
		broken("the long wait of an important ticket counts from its place in the queue", admit, `patient := s.past(p.Arrived, s.lay.times.LongWait)`,
			`patient := s.past(p.Arrived, s.lay.times.LongWait) || p.Important && s.past(p.Arrived.Add(-s.lay.times.HeadStart), s.lay.times.LongWait)`),
		broken("taking the most ignores the door", admit, `				most[i] = min(most[i], d.most[i])
`, ``),
		broken("a closed machine keeps its door for ever", machine, `return !since.IsZero() && s.past(since, s.lay.times.ClosedDoor)`, `return false && since.IsZero()`),
		broken("a closed machine has no door from the first moment", machine, `return !since.IsZero() && s.past(since, s.lay.times.ClosedDoor)`, `return !since.IsZero()`),
		broken("an inner machine is silent by itself while the one around it is", machine, `		case closed != nil && closed.Kind == BlockSilent:`, `		case closed != nil && closed.Kind == BlockSilent && silent == nil:`),
		broken("a machine counts as closed only by what is wrong with itself", machine, `		if t.shut(i) == nil {`, `		if t.shutItself(i) == nil {`),
		broken("a ticket on a long closed machine counts at the doors of others", admit, `!q.Parked && !s.doorless(m)`, `!q.Parked`),
		broken("a parked ticket counts at the doors of others", admit, `m >= 0 && !q.Parked && `, `m >= 0 && `),
		broken("more than 16 jobs are waved through", admit, `slacks, tooMany = s.slacks(p, at, t); tooMany {`, `slacks, tooMany = s.slacks(p, at, t); tooMany && false {`),
		broken("only jobs count towards the 16", admit, `if len(others) > maxOthers {`, `if len(others) > maxOthers && len(s.leases) > maxOthers {`),
		broken("with more than 16 to look at a head behind a long job keeps its door", admit, `if need.plus(stay).within(room, marked) {`, `if need.within(room, marked) {`),
		broken("with more than 16 to look at only the room of now counts", admit, `			if need.plus(stay).within(room, marked) {`, `			if i == 0 && need.plus(stay).within(room, marked) {`),
		broken("with more than 10 to look at the door is a guess", door, `			try(j+1, sum, part)
`, `			if len(others) <= 10 {
				try(j+1, sum, part)
			}
`),
		broken("the door of a ticket looks at machines that it does not use", admit, `	marked, need := s.marks(t.pools, at), s.spread(t.pools, at, p.Asked)
`, `	marked, need := s.marks(t.pools, at), s.spread(t.pools, at, p.Asked)
	for i := range marked {
		marked[i] = true
	}
`),
		broken("the reason does not name a job that is expected to stay", admit, `		beside = " beside the long-running " + listed(long)
`, ``),
		broken("the reason does not say that the room is an older one", admit, `d.beside = beside; i > 0 {`, `d.beside = beside; i > 1 {`),

		// Which runner.
		broken("tickets get a seat although no command waits", admit, `		if k.Parked || len(k.waiters) == 0 {`, `		if false {`),
		broken("naming a runner still adds linux", request, `if ev.Runner == "" && !slices.Contains(ev.Need, "windows")`, `if !slices.Contains(ev.Need, "windows")`),
		broken("any machine can be reached from anywhere", request, `if run.SSH == "" && !s.lay.sameTree(r.From, run.Machine) {`, `if false {`),
		broken("a runner that suited once suits for ever", request, `		out = append(out, option{run, miss})`, `		if slices.Contains(r.Runners, run.Name) {
			miss = nil
		}
		out = append(out, option{run, miss})`),
		broken("a job that takes the most goes to the first runner", admit, `	if k.CPUMax || k.MemMax {
		return`, `	if false {
		return`),

		// Requests.
		broken("the soft amount is the size of the seat", request, `	return asked, ""
}`, `	if ev.MemSoft > 0 {
		asked.Mem = ev.MemSoft
	}
	return asked, ""
}`),
		broken("auto takes the peak without a margin", request, `ev.Peak.Mem + (ev.Peak.Mem+1)/2`, `ev.Peak.Mem`),
		broken("auto may be larger than size l", request, `if l := sizes[SizeL]; asked.CPU > l.CPU || asked.Mem > l.Mem {`, `if l := sizes[SizeL]; false && asked.CPU > l.CPU {`),
		broken("auto forgets the memory when the threads are not known", request, `		if ev.Peak.Mem > 0 {`, `		if ev.Peak.Mem > 0 && ev.Peak.CPU > 0 {`),
		broken("an absurd amount is accepted", request, `	case absurd(asked.CPU, asked.Mem):`, `	case false:`),
		broken("the queue has no end", request, `	case len(s.tickets)+len(s.leases) >= mostOpen:`, `	case false:`),
		broken("a key with a share of the queue may take all of it", request, `	case ev.Most > 0 && share >= ev.Most:`, `	case false:`),
		broken("jobs with a seat do not count towards the share", request, `		if own(&l.request) {`, `		if own(&l.request) && false {`),
		broken("jobs that came without a share count towards it", request, `return r.Shared && r.From == ev.From }`, `return r.From == ev.From }`),
		broken("jobs that came without a share count towards it (the stories)", request, `return r.Shared && r.From == ev.From }`, `return r.From == ev.From }`).noticedBy("TestRandomStories"),
		broken("jobs of other machines count towards the share", request, `return r.Shared && r.From == ev.From }`, `return r.Shared }`),
		broken("no job knows that it came with a share", request, `Shared: ev.Most > 0, `, ``),
		broken("a restart forgets which jobs came with a share", state, `Shared         bool //`, "Shared bool `json:\"-\"` //"),
		broken("parked tickets keep all later jobs of their key out", request, `	if out != nil {
		return out, ""`, `	if false {
		return out, ""`),
		broken("parked tickets keep all later jobs of their key out (the stories)", request, `	if out != nil {
		return out, ""`, `	if false {
		return out, ""`).noticedBy("TestRandomStories"),
		broken("nothing ends for a job that is taken above the share", request, `	if out != nil { // only now`, `	if false { // only now`),
		broken("a ticket that made room ends as dropped", request, `t.endTicket(out, CauseExpired)`, `t.endTicket(out, CauseDropped)`),
		broken("a refused request ends a ticket", request, `	if ev.Runner == "" && !slices.Contains(ev.Need, "windows")`, `	if out != nil {
		t.endTicket(out, CauseExpired)
	}
	if ev.Runner == "" && !slices.Contains(ev.Need, "windows")`, request, `	if out != nil { // only now`, `	if false { // only now`),
		broken("a ticket that somebody waits for makes room", request, `if k.Parked && k.Shared && (`, `if k.Shared && (`),
		broken("a ticket of a person makes room", request, `if k.Parked && k.Shared && (`, `if k.Parked && (`),
		broken("a ticket from another machine makes room for a share", request, `(ev.Most <= 0 || k.From == ev.From)`, `true`),
		broken("only tickets from the same machine make room for a person", request, `(ev.Most <= 0 || k.From == ev.From)`, `k.From == ev.From`),
		broken("the newest parked ticket makes room", request, `k.Num < out.Num`, `k.Num > out.Num`),
		broken("the first parked ticket of the queue makes room", request, `(out == nil || k.Num < out.Num)`, `out == nil`),
		broken("a request may name any number of containers", request, `len(ev.Containers) > mostNames:`, `false:`),
		broken("a request may name any number of labels", request, `len(ev.Need) > mostNames:`, `false:`),
		broken("a name may have any length", request, `func(s string) bool { return len(s) > LongestName }`, `func(s string) bool { return false }`),
		broken("a project may have many important tickets", request, `if k.Important && k.Project == ev.Project {`, `if k.Important && false {`),
		broken("a project may have 17 characters", request, `{0,14}`, `{0,15}`),
		broken("a project may have only 15 characters", request, `{0,14}`, `{0,13}`),
		broken("a project may start with a digit", request, `^[a-z]([`, `^[a-z0-9]([`),
		broken("a project may end with a dash", request, `{0,14}[a-z0-9])?$`, `{0,14}[a-z0-9-])?$`),
		broken("a name may have 25 characters", request, `{0,23}`, `{0,24}`),
		broken("a name may have only 23 characters", request, `{0,23}`, `{0,22}`),
		broken("a name may start with a sign", request, `^[a-z0-9][a-z0-9._-]`, `^[a-z0-9._-][a-z0-9._-]`),
		broken("a job needs no description", request, `	case strings.TrimSpace(ev.Description) == "":`, `	case false:`),
		broken("the description is not looked at", request, `	case badDescription != "":`, `	case false:`),
		broken("the reason is not looked at", request, `	case ev.Important && badReason != "":`, `	case false:`),
		broken("the reason of a job that is not important is looked at", request, `	case ev.Important && badReason != "":`, `	case badReason != "":`),
		broken("a text may have 201 characters", request, `n > longest {`, `n > longest+1 {`),
		broken("a text may have only 199 characters", request, `n > longest {`, `n >= longest {`),
		broken("the length of a text counts in bytes", request, `utf8.RuneCountInString(text)`, `len(text)`),
		broken("space around a text counts in its length", request, `	text = strings.TrimSpace(text)
`, ``),
		broken("a text need not be UTF-8", request, `if !utf8.ValidString(text) {`, `if false {`),
		broken("a text may have control characters", request, `unicode.Cc, `, ``),
		broken("a text may have format characters", request, `unicode.Cf, `, ``),
		broken("a text may have a line separator", request, `unicode.Zl, `, ``),
		broken("a text may have a paragraph separator", request, `, unicode.Zp`, ``),
		broken("the description is stored with the space around it", request, `kept(ev.Description), Important`, `ev.Description, Important`),
		broken("the ID has the project in it", request, `r.Num = jobID(t.count)`, `r.Num = ev.Project + "-" + jobID(t.count)`),
		broken("the ID is padded", request, `fmt.Sprintf("j%d", num)`, `fmt.Sprintf("j%04d", num)`),
		broken("the same request again does not wait", request, `				t.wait(id, ev.Who, ev.From, ev.Runs)
`, ``),

		// Commands.
		broken("a silent holder is never gone", lease, `lost := func(sign Point) bool { return t.past(sign, t.lay.times.HolderLost) }`, `lost := func(sign Point) bool { return false }`),
		broken("a ticket can be resumed anywhere", lease, `if from != "" && t.lay.sameTree(r.From, from) {`, `if true {`),
		broken("two commands with Runs wait for one ticket", lease, `			t.replace(k)
`, ``),
		broken("a replaced command takes its place back", lease, `	case runs && slices.Contains(replaced, who):`, `	case false && slices.Contains(replaced, who):`),
		broken("a replaced command works in the seat", lease, `	case ev.Step == "" && slices.Contains(l.Replaced, ev.Who):`, `	case false:`),
		broken("a holder that another one followed comes back", lease, `				l.Replaced = remember(l.Replaced, l.Holder)
`, ``),
		broken("a holder that another one followed comes back (the stories)", lease, `				l.Replaced = remember(l.Replaced, l.Holder)
`, ``).noticedBy("TestRandomStories"),
		broken("a holder that comes back by itself was followed", lease, `if l.Holder != "" && l.Holder != ev.Who { // it may`, `if l.Holder != "" { // it may`),
		broken("a seat remembers every command that was replaced", lease, `max(0, len(replaced)-maxReplaced)`, `0`),
		broken("a seat forgets which commands were replaced", admit, `Replaced: k.Replaced, `, ``),
		broken("two commands work in one seat", lease, `		if by != "" && by != ev.Who {
			t.refuse(CodeHeld, "another command works in "+id+" already")`, `		if false {
			t.refuse(CodeHeld, "another command works in "+id+" already")`),
		broken("a refused command hears who works there", lease, `"another command has the seat "+id+" already"`, `by+" has the seat "+id+" already"`),
		broken("a seat takes any number of steps", lease, `len(l.Steps)+len(l.Cut) >= mostSteps:`, `false:`),
		broken("another run gets a seat that is held", lease, `runs && by != "" && by != who {`, `false {`),
		broken("the end of another command closes the seat", lease, `		if by := l.there(); by != "" && by != ev.Who {`, `		if false {`, lease, `			t.refuse(CodeHeld, "another command works in "+id+", not this one")
`, ``, lease, `		if l.Holder != ev.Who {
			return id`, `		if false {
			return id`),
		broken("the end of any command closes a seat that nobody has held", lease, `		if l.Holder != ev.Who {
			return id`, `		if l.Holder != "" && l.Holder != ev.Who {
			return id`),
		broken("the end of another command ends a step that was cut off", lease, `c.Name == ev.Step && c.Who == ev.Who })`, `c.Name == ev.Step })`),
		broken("a Wait of the holder is no sign of life", lease, `		} else if by == who {
			l.First`, `		} else if false {
			l.First`),
		broken("a step may never go to another command", lease, `	case off < 0 && l.Closing:
`, `	case off >= 0 && l.Cut[off].Who != ev.Who:
		t.refuse(CodeHeld, "it was the step of another one")
		return id
	case off < 0 && l.Closing:
`),
		broken("a restart of the controller forgets whose step it is", snapshot, `			l.Steps[i].sign = s.now
`, `			l.Steps[i].sign, l.Steps[i].Who = s.now, ""
`),
		broken("a step that is cut off forgets whose it was", lease, `cut{Name: w.Name, Who: w.Who}`, `cut{Name: w.Name}`),
		broken("only the first command that waits decides who holds the seat", admit, `return w.runs }); i >= 0 {`, `return w.runs }); i == 0 {`),
		broken("a job counts as started when it gets the seat", admit, `Granted: t.now, `, `Granted: t.now, Started: t.now, `),

		// The end of a seat.
		broken("seats end when a machine is silent for ten minutes", lease, `		case !t.heard(l.at): // silence`, `		case !t.heard(l.at) && t.past(t.machines[l.at].read, 10*time.Minute):
			t.endLease(l, CauseReleased)
		case !t.heard(l.at): // silence`),
		broken("the end of a step closes the seat", lease, `		l.Cut, t.res.Save = slices.Delete(l.Cut, off, off+1), true
	}
`, `		l.Cut, t.res.Save = slices.Delete(l.Cut, off, off+1), true
	}
	t.close(l)
`),
		broken("a closing seat ends under a step", lease, `			if still && len(l.Cut) == 0 {`, `			if l.empty >= t.lay.times.EndReadings && len(l.Cut) == 0 {`),
		broken("a closing seat does not wait for a step that was cut off", lease, `			if still && len(l.Cut) == 0 {`, `			if still {`),
		broken("a step that was cut off is waited for from the end of the first command", lease, `		} else if still && l.quiet.IsZero() {
			l.quiet = t.now
`, `		} else if still && l.quiet.IsZero() {
			l.quiet = t.now
			for i := range l.Cut {
				l.Cut[i].since = 0
			}
`),
		broken("the time of a step that was cut off runs while the machine is closed", lease, `		if t.shut(l.at) != nil {
			l.quiet = 0
			for i := range l.Cut {
				l.Cut[i].since = 0
			}`, `		if t.shut(l.at) != nil {
			l.quiet = 0`, lease, `			if shut {
				l.Cut[i].since = 0
			} else if`, `			if`, lease, `over := !shut && !c.since`, `over := !c.since`),
		broken("a held seat can be released", lease, `	case l.held():`, `	case false:`),
		broken("a closing seat can be released under a step", lease, `	case l.held():`, `	case l.held() && !l.Closing:`),
		broken("one reading without work is enough", lease, `l.empty >= s.lay.times.EndReadings`, `l.empty >= 1`, lease, `still := !l.held() && l.empty >= t.lay.times.EndReadings`, `still := !l.held() && l.empty >= 1`),
		broken("readings from before the end of the command count", lease, `			l.forget() // it may have started work that no reading has shown yet
`, ``, lease, `cut{Name: w.Name, Who: w.Who})
			l.forget()
`, `cut{Name: w.Name, Who: w.Who})
`, lease, `			l.First = 0
			l.forget()
		}
		t.close(l)`, `			l.First = 0
		}
		t.close(l)`, lease, `slices.Delete(l.Steps, at, at+1), true
		l.forget()
`, `slices.Delete(l.Steps, at, at+1), true
`, lease, `		l.empty = 0
`, ``),

		// Machines.
		broken("one reading that a machine is off is enough", machine, `m.off >= offReadings {`, `m.off >= 1 {`),
		broken("readings before and after a gap count as two in a row", machine, `	for _, m := range t.lay.machines[root].tree {
		t.machines[m].off = 0
	}
`, ``),
		broken("no rest after a gap in the readings", machine, `	if !t.heard(i) {
		t.rest(i, t.lay.times.WarmAgent)
	}
`, ``),
		broken("a new connection alone brings a rest", machine, `	for _, m := range t.lay.machines[root].tree {
		t.machines[m].off = 0
`, `	for _, m := range t.lay.machines[root].tree {
		t.rest(m, t.lay.times.WarmAgent)
		t.machines[m].off = 0
`),
		broken("a machine that cannot be read counts as off", machine, `} else if slices.Contains(r.NotRunning, t.lay.machines[m].Name) {`, `} else if true {`),
		broken("disk is not looked at", machine, `	case m.disk < p.MinDisk:`, `	case false:`),
		broken("heat is not looked at", machine, `	case p.MaxTempC > 0 && !(m.temp > 0):`, `	case false:`, machine, `	case p.MaxTempC > 0 && m.temp > p.MaxTempC:`, `	case false:`),
		broken("a closed outer machine does not close the inner one", machine, `	for _, i := range s.lay.machines[m].path {`, `	for _, i := range s.lay.machines[m].path[:1] {`),
		broken("the report of a machine that has a twin is used", machine, `	skip := t.twins(r)`, `	t.twins(r)
	skip := []int(nil)`),
		broken("two machines may have one kernel", machine, `	case s.twin(i) >= 0:`, `	case false:`),
		broken("the same container service is no twin", machine, `m.docker != "" && other.docker == m.docker)`, `false)`),
		broken("no container service is the same as no other one", machine, `m.docker != "" && other`, `other`),
		broken("a new identity after a wrong one is no restart", machine, `		if m.Boot != "" {
			m.Restarts++`, `		if m.Boot != "" && m.Restarts == 0 {
			m.Restarts++`),
		broken("a Windows agent is taken for a Linux one while its virtual machine is not read", machine, `		case !s.lay.machines[m].CountCommit && in.Total.Commit > 0:`, `		case false:`),
		broken("an absurd size of a machine is accepted", machine, `		case absurd(in.Total.CPU, in.Total.Mem, in.Total.Commit):`, `		case false:`),
		broken("an absurd use of a machine is accepted", machine, `		case absurd(in.Used.CPU, in.Used.Mem, in.Used.Commit):`, `		case false:`),
		broken("an absurd use of a job is accepted", machine, `} else if absurd(j.Use.CPU, j.Use.Mem) {`, `} else if false {`),
		broken("a trouble that the agent reports closes nothing", machine, `	case m.trouble != "" &&`, `	case false &&`),
		broken("restarts are not counted", machine, `			m.Restarts++
`, ``),
		broken("a pause has no end", lease, `t.now >= m.PausedUntil {`, `false {`),

		// What is stored.
		broken("the old state shares the list of replaced commands", state, `slices.Clone(k.waiters), slices.Clone(k.Replaced)`, `slices.Clone(k.waiters), k.Replaced`),
		broken("the old state shares the list of holders that others followed", state, `slices.Clone(l.Cut), slices.Clone(l.Replaced)`, `slices.Clone(l.Cut), l.Replaced`),
		broken("another command in the seat is not stored", lease, `			l.Holder, t.res.Save = ev.Who, true
`, `			l.Holder = ev.Who
`),
		broken("a step that is given up is not stored", lease, `			t.res.Save = t.res.Save || over
`, ``),
		broken("an untested machine is open", machine, `	case p.Untested: `, `	case false: `),
		broken("a pause hides that a machine is not tested", machine, `	case p.Untested: `, `	case p.Untested && !m.Paused: `),
		broken("which machines are untested cannot change", snapshot, `		a.Untested = b.Untested
`, ``),
		broken("a pause is not stored", machine, `t.res.Save = ev.Paused, until, true`, `t.res.Save = ev.Paused, until, t.res.Save`),
		broken("a new step is not stored", lease, `		t.res.Save = true
	}
	t.starts(l)`, `	}
	t.starts(l)`),
		broken("a step that is cut off is not stored", lease, `			t.res.Save = true
			return true`, `			return true`),
		broken("a higher peak is not stored", lease, `if grown(l.Peak.Mem, l.kept.Mem, GiB/4) || grown(l.Peak.CPU, l.kept.CPU, Thread/2) {`, `if l.kept.Mem < 0 && grown(0, 0, 1) {`),
		broken("ended jobs are kept without a limit", lease, `extra := len(t.finished) - maxFinished; extra > 0 {`, `extra := len(t.finished) - maxFinished; false {`),
		broken("a damaged state is taken in", snapshot, `if err := v.check(); err != nil {`, `if err := v.check(); false {`),
		broken("a state of an older format is taken in", snapshot, `if form.Format != format {`, `if form.Format > format {`),
		broken("a state of a newer format is taken in", snapshot, `if form.Format != format {`, `if form.Format < format {`),
		broken("a state without a format is one of another version", snapshot, `if form.Format < 1 {`, `if false {`),
		broken("a seat without a machine is taken for one on a machine that is gone", snapshot, `} else if l.Machine == "" {`, `} else if false {`),
		broken("an ID that is not that of its number is taken in", snapshot, `case r.ID != jobID(r.Num):`, `case false:`),
		broken("a state without a moment is taken in", snapshot, `v.Now <= 0 {`, `false {`),
		broken("the time line does not go on after a restart", snapshot, `s.finished = v.Now, v.Now, `, `s.finished = 1, 1, `),
		broken("nothing is stored while nothing happens", lease, `t.past(t.saved, saveEvery) {`, `false {`),
		broken("without a ticket or a seat the time line is not stored", lease, `	if t.past(t.saved, saveEvery) {`, `	if len(t.tickets)+len(t.leases) > 0 && t.past(t.saved, saveEvery) {`),
		broken("a command that fell silent is not stored", lease, `			l.First, t.res.Save = 0, true
`, `			l.First = 0
`),
		broken("another head start leaves the queue as it is after a restart", snapshot, `	slices.SortStableFunc(s.tickets, s.order) // the head start may be another one
`, ``),
		broken("a commit limit that was not looked at before counts as none", snapshot, `if s.lay.machines[i].CountCommit && m.Total.Commit <= 0 {`, `if false {`),
		broken("another machine is taken in while everything goes on", snapshot, `	if !slices.EqualFunc(l.machines`, `	if false && !slices.EqualFunc(l.machines`),
		broken("another time is taken in while everything goes on", snapshot, `	if l.times != s.lay.times {`, `	if false {`),

		// What the views say.
		broken("the peak is the newest use", lease, `l.Peak = Amount{max(l.Peak.CPU, in.Use.CPU), max(l.Peak.Mem, in.Use.Mem)}`, `l.Peak = in.Use`),
		broken("the description is not shown", view, `Description: r.Description, `, ``),
		broken("the reason of an important job is lost", request, `		r.Reason = kept(ev.Reason)
`, `		r.Reason = ""
`),
		broken("a job is not told that it uses too many threads", view, `if l.Use.CPU > l.Given.CPU || l.Use.Mem`, `if l.Use.Mem`),
		broken("a request for everything is not remarked", view, `	return "it asks for " + strings.Join(parts, " and ") + ": it fits only while nothing else runs there"`, `	return ""`),
		broken("a request for all of the commit is not remarked", view, `if s.lay.machines[m].CountCommit && r.Asked.Mem >= size.Commit {`, `if false {`),
		broken("a request for all of the machine around is not remarked", view, `	for _, m := range s.lay.machines[at].path {`, `	for _, m := range s.lay.machines[at].path[:1] {`),
		broken("a request far above the use is not remarked", view, `	return "it asked for " + strings.Join(parts, ", and for ")`, `	return ""`),
		broken("that remark comes at once", view, `much != "" && !l.Started.IsZero() && s.past(l.Started, settled) {`, `much != "" {`),

		// What the choices say, and the data beside the sentences.
		broken("the exit code of a command that was refused is kept", lease, `		if by := l.there(); by != "" && by != ev.Who {
			t.refuse(CodeHeld, "another command works in "+id+", not this one")`, `		if by := l.there(); by != "" && by != ev.Who {
			l.Exit = ev.Exit
			t.refuse(CodeHeld, "another command works in "+id+", not this one")`),
		broken("the exit code of a step is kept", lease, `		l.Steps, t.res.Save = slices.Delete(l.Steps, at, at+1), true
`, `		l.Steps, t.res.Save, l.Exit = slices.Delete(l.Steps, at, at+1), true, ev.Exit
`),
		broken("the last end of the command counts, not the one that closed the seat", lease, `		if !l.Closing {
			l.Exit`, `		if true {
			l.Exit`),
		broken("the state shares the exit code with the caller", lease, `l.Exit = copied(ev.Exit)`, `l.Exit = ev.Exit`),
		broken("a job shares the exit code of its seat with the state", view, `copied(l.Exit)`, `l.Exit`),
		broken("an ended job shares its exit code with the state", view, `copied(f.Exit)`, `f.Exit`),
		broken("the exit code is lost with the seat", lease, `Exit: l.Exit, `, ``),
		broken("a job was lost with its own machine", machine, `.LostWith = t.lay.machines[i].Name`, `.LostWith = l.Machine`),
		broken("the answer for a lost job names its own machine", lease, `id, f.LostWith))`, `id, f.Machine))`),
		broken("a stored exit code of a seat that is not closing is taken in", snapshot, `} else if l.Exit != nil && !l.Closing {`, `} else if false {`),
		broken("a stored exit code of a ticket is taken in", snapshot, `f.Exit != nil && (f.Machine == "" || `, `f.Exit != nil && (`),
		broken("a stored exit code of a seat that nobody closed is taken in", snapshot, `f.Machine == "" || !slices.Contains([]Cause{CauseReleased, CauseLost, CauseDropped}, f.Cause)`, `f.Machine == ""`),
		broken("a lost job without its machine is taken in", snapshot, `(f.LostWith != "") != (f.Cause == CauseLost)`, `f.LostWith != "" && f.Cause != CauseLost`),
		broken("a machine for a job that was not lost is taken in", snapshot, `(f.LostWith != "") != (f.Cause == CauseLost)`, `f.LostWith == "" && f.Cause == CauseLost`),
		broken("the numbers go back to that of the history", state, `n.count = max(n.count, num)`, `n.count = num`),
		broken("SkipTo takes any number", state, `if num <= mostJobs {`, `if true {`),
		broken("SkipTo changes the old state", state, `		n.count = max(n.count, num)
`, `		n.count = max(n.count, num)
		s.count = n.count
`),
		broken("the sign of a command that only looks on does not count", view, `		j.Sign = max(j.Sign, w.sign)
`, `		if w.runs {
			j.Sign = max(j.Sign, w.sign)
		}
`),
		broken("a holder that is gone still has a sign", view, `	if !l.First.IsZero() {
		j.Holder, j.Sign = l.Holder, l.First
`, `	j.Sign = l.Granted
	if !l.First.IsZero() {
		j.Holder, j.Sign = l.Holder, l.First
`),
		broken("a step that was cut off is no step any more", view, `		j.Steps = append(j.Steps, c.Name)
`, `		_ = c
`),
		broken("a report that was used in part says that it was not", machine, `		if !slices.Contains(skip, m) {
			t.res.Used`, `		if skip == nil {
			t.res.Used`),
		broken("a rest that is nearly over lasts 0 s", config, `int64((d + unit - 1) / unit)`, `int64(d / unit)`),
		broken("a parked ticket ends a day after it came", view, `k.ParkedAt.Add(`, `k.Arrived.Add(`),
		broken("a job shares its labels with the state", view, `Need: slices.Clone(r.Need)`, `Need: r.Need`),
		broken("a machine that is too hot is not said as data", view, `		j.Overheated = true
`, ``),
		broken("before the first event a closed machine has no beginning", view, `cmp.Or(m.closed, s.now)`, `cmp.Or(m.closed, 0)`),
		broken("load outside counts as jobs", admit, `			b.Kind, b.Free = BlockOutside, t.room[i]
`, ``),
		broken("the end of a pause is not said as data", machine, `closed(BlockPaused, m.PausedUntil, `, `closed(BlockPaused, 0, `),
		broken("the end of a rest is not said as data", machine, `closed(BlockResting, m.Opens, `, `closed(BlockResting, 0, `),
		broken("a request that can never fit gets no choices", request, `			none = append(none, never(o.runner.Name, o.runner.Machine, *o.miss))
`, ``),
		broken("runners that are gone are left out", choice, `		out = append(out, never(name, "", goneBlock()))
`, `		_ = name
`),
		broken("a parked ticket has things in its way", choice, `		if !k.Parked {`, `		if true {`),
		broken("a ticket without a command waits for the end of jobs", choice, `if len(k.waiters) > 0 && s.shut(`, `if s.shut(`),
		broken("the end of jobs opens a closed machine", choice, `len(k.waiters) > 0 && s.shut(o.runner.machine) == nil {`, `len(k.waiters) > 0 {`),
		broken("the end of jobs takes the load outside away", choice, `	if !need.within(t.room, marked) {
		return nil`, `	if !need.within(t.size, marked) {
		return nil`, choice, `	sum.add(need)
	return sum.within(t.room, marked)`, `	sum.add(need)
	return sum.within(t.size, marked)`),
		broken("a parked ticket counts among those that must end", choice, `m >= 0 && !q.Parked && `, `m >= 0 && `),
		broken("a ticket on a long closed machine counts among those that must end", choice, `!q.Parked && !s.doorless(m)`, `!q.Parked`),
		broken("tickets ahead do not count among those that must end", choice, `		if q == k {`, `		if true {`),
		broken("a ticket ahead that cannot get in counts", choice, `			passed.add(r.a)
			continue
`, `			sum.add(r.a)
			continue
`),
		broken("a long wait does not count for After", choice, `		if s.past(r.ticket.Arrived, s.lay.times.LongWait) {`, `		if false {`),
		broken("the door of a ticket without a command lets all through", choice, `if len(r.ticket.waiters) == 0 || s.shut`, `if s.shut`),
		broken("the door of a ticket on a closed machine lets all through", choice, `s.shut(r.at) != nil || `, ``),
		broken("the door of a ticket that does not fit inside its own machine lets all through", choice, ` || !sum.within(t.room, r.marked) {`, ` {`),
		broken("a ticket ahead takes only the least it asked for", choice, ` || r.ticket.CPUMax || r.ticket.MemMax {`, ` {`),
		broken("After holds sets with a smaller one inside", choice, `				return // it holds a smaller set
`, ``),
		broken("After looks only at sets of up to four jobs", choice, `	if !enough() {
		return nil
	}
`, `	if len(rivals) > 0 {
		return nil
	}
`),
		broken("the jobs that are not needed stay in a large set", choice, `		gone[i] = !enough()
`, `		gone[i] = true
`),
		broken("with many jobs all sets are tried", choice, `if len(rivals) <= maxOthers {`, `if true {`),
	}
}

// apply returns the changed files by name.
func (m mutation) apply(t *testing.T) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, e := range m.edits {
		if _, read := files[e.file]; !read {
			b, err := os.ReadFile(e.file)
			if err != nil {
				t.Fatal(err)
			}
			files[e.file] = strings.ReplaceAll(string(b), "\r\n", "\n")
		}
		if n := strings.Count(files[e.file], e.old); n != 1 {
			t.Fatalf("%s: this text is there %d times, not once:\n%s", e.file, n, e.old)
		}
		files[e.file] = strings.Replace(files[e.file], e.old, e.new, 1)
	}
	return files
}

// TestMutationTexts: every fault can still be planted. A changed rule needs a changed fault.
func TestMutationTexts(t *testing.T) {
	names := map[string]bool{}
	for _, m := range mutations() {
		if len(m.edits) == 0 || names[m.name] {
			t.Errorf("%q changes nothing, or is there twice", m.name)
		}
		names[m.name] = true
		t.Run(m.name, func(t *testing.T) { m.apply(t) })
	}
}

// TestIncompleteMutation: an edit without its last text is not dropped without a word.
func TestIncompleteMutation(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("it was accepted")
		}
	}()
	broken("a forgotten text", "door.go", "const maxOthers = 16", "const maxOthers = 15", "door.go", "and nothing more")
}

// TestMutations breaks one rule after the other in a copy of its source file and runs the other tests on that. A break that
// no test notices means that the rule is not tested. One that does not compile is a mistake in this file.
func TestMutations(t *testing.T) {
	if !*mutate {
		t.Skip("run it with -mutations")
	}
	tool, err := exec.LookPath("go") // go test puts its own one first
	if err != nil {
		t.Fatal(err)
	}
	free := make(chan bool, 4) // so many at a time, each on one processor
	run := func(name string, a ...string) (string, error) {
		ctx, stop := context.WithTimeout(context.Background(), 10*time.Minute)
		defer stop()
		c := exec.CommandContext(ctx, name, a...)
		c.Env = append(os.Environ(), "GOMAXPROCS=1")
		out, err := c.CombinedOutput()
		return string(out), err
	}
	failed := regexp.MustCompile(`(?m)^ *--- FAIL: (.*) \(`)
	// test returns the names of the tests that fail. The slow ones run only when the others have seen nothing.
	test := func(t *testing.T, by string, files map[string]string) []string {
		dir := t.TempDir()
		replace := map[string]string{}
		for name, text := range files {
			from, err := filepath.Abs(name)
			if err != nil {
				t.Fatal(err)
			}
			replace[from] = filepath.Join(dir, name)
			if err := os.WriteFile(replace[from], []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		b, err := json.Marshal(map[string]any{"Replace": replace})
		if err != nil {
			t.Fatal(err)
		}
		overlay, program := filepath.Join(dir, "overlay.json"), filepath.Join(dir, "sched.test.exe")
		if err := os.WriteFile(overlay, b, 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := run(tool, "test", "-c", "-p", "1", "-overlay", overlay, "-o", program, "."); err != nil {
			t.Fatalf("it does not compile, so it says nothing: %v\n%s", err, out)
		}
		const slow = "^(TestRandomStories|TestDoorAgainstEveryOrder|TestTruth|TestNames|TestRestart|TestClock)$"
		// With this seed the 400 stories reach every situation that TestRandomStories asks for, the rare ones many times.
		runs := [][]string{{"-test.skip", "^TestMutation|" + slow}, {"-test.run", slow, "-stories", "400", "-doors", "400", "-seed", "60001"}}
		if by != "" {
			runs = [][]string{{"-test.run", "^" + by + "$"}}
		}
		for _, a := range runs {
			out, err := run(program, append(a, "-test.timeout", "8m")...)
			if err == nil {
				continue
			}
			var names []string
			for _, m := range failed.FindAllStringSubmatch(out, -1) {
				names = append(names, m[1])
			}
			if names == nil {
				t.Fatalf("the run stopped without a failed test: %v\n%s", err, out[max(0, len(out)-3000):])
			}
			return names
		}
		return nil
	}
	if names := test(t, "", nil); names != nil {
		t.Fatalf("without any fault these fail: %q", names)
	}
	for _, m := range mutations() {
		t.Run(m.name, func(t *testing.T) {
			t.Parallel()
			free <- true
			defer func() { <-free }()
			names := test(t, m.by, m.apply(t))
			if names == nil {
				t.Error("nothing noticed it")
			}
			t.Logf("noticed by:\n%s", strings.Join(names, "\n"))
		})
	}
}
