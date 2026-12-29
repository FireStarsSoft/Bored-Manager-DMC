package board

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/store"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// The drawings show two scenes, and view/testdata has the answer that each is drawn from. A replay takes from such an answer only what
// people asked for and what agents measured, lets package sched decide everything again, and must come back to the whole answer.

// desk plays events at times of day. It owns the state; nothing here runs beside anything else.
type desk struct {
	t *testing.T
	Now
}

func open(t *testing.T, c *conf.Machines, start time.Time) *desk {
	t.Helper()
	s, err := sched.New(c.Sched)
	if err != nil {
		t.Fatal(err)
	}
	return &desk{t, Now{Made: start, State: s, Clock: sched.StartClock(s.Now(), start), Conf: c, Version: "0.1.0", Started: start,
		Side: &Side{Format: SideFormat, Jobs: map[string]Extra{}}, Live: &Live{Agents: map[string]Heard{}, Parts: map[string][]view.Part{}}}}
}

// do lets an event happen. Every one of these must be accepted.
func (d *desk) do(at time.Time, ev sched.Event) sched.Result {
	d.t.Helper()
	d.Made = at
	s, r := d.State.Apply(d.Clock.At(at), ev)
	if r.Code != sched.CodeOK {
		d.t.Fatalf("%s: %T gets code %d: %s", at.Format("15:04:05"), ev, r.Code, r.Reason)
	}
	d.State = s
	return r
}

// restart is one of the controller: it was off until at.
func (d *desk) restart(at time.Time) {
	d.t.Helper()
	s, err := sched.Restore(d.Conf.Sched, d.State.Snapshot())
	if err != nil {
		d.t.Fatal(err)
	}
	d.State, d.Clock, d.Made = s, sched.StartClock(s.Now(), at), at
}

func (d *desk) build(p Past, q wire.Read) *view.Answer {
	d.t.Helper()
	a, err := Build(&d.Now, p, q, "win-1")
	if err != nil {
		d.t.Fatalf("%+v: %v", q, err)
	}
	return a
}

func (d *desk) refused(p Past, q wire.Read, code sched.Code) {
	d.t.Helper()
	a, err := Build(&d.Now, p, q, "win-1")
	if r, ok := err.(*Refused); !ok || r.Code != code || r.Reason == "" || a != nil {
		d.t.Errorf("%+v gives %v, want code %d", q, err, code)
	}
}

// past is a history in memory. It gives every line of a kind, also those outside the time that was asked for.
type past struct {
	works map[string]view.Work
	lines map[store.Kind][]any
	fail  error
}

func (p past) Work(project, name string) (view.Work, bool) {
	w, known := p.works[project+"/"+name]
	return w, known
}

func (p past) Each(k store.Kind, _, _ time.Time, f func([]byte) error) error {
	for _, l := range p.lines[k] {
		b, isText := l.(string)
		if !isText {
			j, err := json.Marshal(l)
			if err != nil {
				return err
			}
			b = string(j)
		}
		if err := f([]byte(b)); err != nil {
			return err
		}
	}
	return p.fail
}

// office is the configuration that the drawings are made for.
func office() *conf.Machines {
	return &conf.Machines{
		Sched: sched.Config{Times: sched.DefaultTimes(),
			Machines: []sched.MachineConfig{
				{Name: "win-1", Reserve: sched.Level{CPU: 2000, Mem: 10 << 30, Commit: 10 << 30}, CountCommit: true},
				{Name: "win-1/wsl", Parent: "win-1", Reserve: sched.Level{CPU: 2000, Mem: 2 << 30}},
				{Name: "linux-1", Reserve: sched.Level{CPU: 2000, Mem: 2 << 30}, MinDisk: 15 << 30},
				{Name: "lab-1", Reserve: sched.Level{CPU: 2000, Mem: 2 << 30}, MaxTempC: 75},
			},
			Runners: []sched.RunnerConfig{
				{Name: "win-1", Machine: "win-1", Labels: []string{"windows", "x64"}},
				{Name: "wsl", Machine: "win-1/wsl", Labels: []string{"linux", "x64", "docker", "wsl"}},
				{Name: "linux-1", Machine: "linux-1", Labels: []string{"linux", "x64", "docker", "kvm"}, SSH: "linux-1"},
				{Name: "lab-1", Machine: "lab-1", Labels: []string{"linux", "x64", "docker", "lab"}, SSH: "lab-1", Exclusive: "lab", Allow: []string{"demo"}},
			}},
		Kinds:  []string{view.KindWindows, view.KindWSL, view.KindLinux, view.KindLinux},
		Labels: []conf.Label{{ID: "m1", Address: "192.0.2.11"}, {ID: "m2"}, {ID: "m3", Address: "192.0.2.13"}, {ID: "m4"}},
		Here:   "lab-1", Offset: 7 * 3600, Timing: conf.DefaultTiming(),
	}
}

func drawn(t *testing.T, file string) view.Answer {
	t.Helper()
	b, err := os.ReadFile("../view/testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	var a view.Answer
	if err := json.Unmarshal(b, &a); err != nil {
		t.Fatal(err)
	}
	return a
}

// happening is an event of a scene, and what must be true when it has happened.
type happening struct {
	at time.Time
	do func(at time.Time)
}

func replay(t *testing.T, want view.Answer, before ...view.Job) *desk {
	start := want.Made.Add(-100 * time.Minute)
	d := open(t, office(), start)
	d.Started = want.Controller.Started
	d.Side.Allow = []Allow{{Machine: "lab-1", Project: "shop", Until: time.Date(2026, 12, 31, 17, 0, 0, 0, time.UTC)}}
	d.Live.Strays, d.Live.Speeds = want.Strays, tried(want.Speeds)
	d.Live.Drives, d.Live.Sizes = map[string][]view.Drive{}, map[string]int64{}
	for _, m := range want.Machines {
		if m.Drives != nil {
			d.Live.Drives[m.Name] = m.Drives
		}
		if m.DiskSize > 0 {
			d.Live.Sizes[m.Name] = m.DiskSize
		}
	}
	var all []happening
	add := func(at time.Time, do func(time.Time)) { all = append(all, happening{at, do}) }

	jobs := slices.Concat(before, want.Running, want.Waiting)
	for _, j := range jobs {
		who := "command of " + j.ID
		arrived := j.Arrived
		submit := sched.Submit{Key: j.ID, Who: who, From: j.From, Runs: true, Project: j.Project, Name: j.Name, Description: j.Description,
			Important: j.Important, Reason: j.Reason, CPU: j.Asked.CPU, Mem: j.Asked.Mem, Need: slices.DeleteFunc(slices.Clone(j.Need), func(l string) bool { return l == "linux" })}
		add(arrived, func(at time.Time) {
			num, _ := strconv.ParseInt(j.ID[1:], 10, 64)
			d.State = d.State.SkipTo(num - 1)
			if r := d.do(at, submit); r.Job.ID != j.ID {
				t.Fatalf("%s got the ID %s", j.ID, r.Job.ID)
			}
		})
		switch {
		case !j.Started.IsZero():
			last := want.Made.Add(-8 * time.Second)
			if !j.Command {
				last = j.Sign
			}
			if !j.Ended.IsZero() {
				last = j.Ended
				add(last, func(at time.Time) { zero := int64(0); d.do(at, sched.Done{ID: j.ID, Who: who, Exit: &zero}) })
			}
			for at := j.Started; at.Before(last); at = at.Add(30 * time.Second) {
				add(at, func(at time.Time) { d.do(at, sched.Hold{ID: j.ID, Who: who, From: j.From}) })
			}
			if j.Ended.IsZero() {
				add(last, func(at time.Time) { d.do(at, sched.Hold{ID: j.ID, Who: who, From: j.From}) })
				d.Live.Parts[j.ID] = slices.Clone(j.Parts)
				extra := Extra{}
				for i, p := range d.Live.Parts[j.ID] {
					if d.Live.Parts[j.ID][i].LimitBy = ""; p.LimitBy == "dmc" { // the agent does not know it
						extra.Limits = append(extra.Limits, Limit{Container: "c", Name: p.Name, Limit: *p.Limit})
					}
				}
				d.Side.Jobs[j.ID] = extra
			}
		case j.Phase == view.PhaseParked:
			add(arrived.Add(time.Minute), func(at time.Time) { d.do(at, sched.Leave{ID: j.ID, Who: who}) })
		default:
			last := want.Made.Add(-4 * time.Second)
			for at := arrived.Add(30 * time.Second); at.Before(last); at = at.Add(30 * time.Second) {
				add(at, func(at time.Time) { d.do(at, sched.Wait{ID: j.ID, Who: who, From: j.From, Runs: true}) })
			}
			add(last, func(at time.Time) { d.do(at, sched.Wait{ID: j.ID, Who: who, From: j.From, Runs: true}) })
		}
	}
	for _, root := range []string{"win-1", "linux-1", "lab-1"} {
		round := 0
		at := slices.IndexFunc(want.Machines, func(m view.Machine) bool { return m.Name == root })
		d.Live.Agents[root] = Heard{Version: "0.1.0", Computer: &wire.Computer{Host: want.Machines[at].Host, Addresses: want.Machines[at].Addresses},
			Ping: time.Duration(*want.Machines[at].Ping * float64(time.Millisecond)), At: want.Made}
		for at := start.Add(3 * time.Second); !at.After(want.Made); at = at.Add(5 * time.Second) {
			add(at, func(at time.Time) { d.do(at, report(want, jobs, root, at, round)); round++ })
		}
	}
	slices.SortStableFunc(all, func(a, b happening) int { return a.at.Compare(b.at) })
	for _, h := range all {
		h.do(h.at)
	}
	d.do(want.Made, sched.Tick{})
	return d
}

// report is what an agent says in one round. At its first a job is at its peak. A machine restarts in the first rounds as often as the answer says.
func report(want view.Answer, jobs []view.Job, root string, at time.Time, round int) sched.Report {
	r := sched.Report{Machine: root, NewConnection: round == 0}
	for _, m := range want.Machines {
		if m.Name != root && m.Parent != root {
			continue
		}
		used := m.Outside
		for _, j := range jobs {
			if j.Used == nil || at.Before(j.Started) || j.Machine != m.Name && !strings.HasPrefix(j.Machine, m.Name+"/") {
				continue
			}
			use := *j.Used
			if at.Sub(j.Started) < 5*time.Second {
				use = *j.Peak
			}
			used = plus(used, view.Level{CPU: use.CPU, Mem: use.Mem})
			if m.Kind == view.KindWindows {
				used.Commit += use.Mem
			}
			if j.Machine == m.Name {
				r.Jobs = append(r.Jobs, sched.JobReading{ID: j.ID, Use: sched.Amount(use), Work: []string{j.ID}})
			}
		}
		r.Readings = append(r.Readings, sched.Reading{Machine: m.Name, Boot: fmt.Sprintf("%s %d", m.Name, min(round, m.Restarts)),
			Total: sched.Level(m.Total), Used: sched.Level(used), FreeDisk: *m.Disk, TempC: m.TempC})
	}
	return r
}

// past139 ran before the first scene. The drawing says 35 and 21 minutes ago.
func past139(made time.Time) view.Job {
	return view.Job{ID: "j139", Project: "shop", Name: "e2e-smoke", Description: "Checkout smoke test before the merge", From: "win-1",
		Asked: view.Amount{CPU: 16000, Mem: 12 << 30}, Arrived: made.Add(-35 * time.Minute), Started: made.Add(-35*time.Minute + 2*time.Second),
		Ended: made.Add(-21 * time.Minute), Command: true}
}

// mended is the answer of a drawing without what sched never says.
func mended(a view.Answer) view.Answer {
	fix := func(j *view.Job) {
		if j.Phase == view.PhaseParked { // the file counts from the moment when the command left, sched from the first round two minutes later
			j.Expires = j.Arrived.Add(time.Minute + 2*time.Minute + 3*time.Second + 24*time.Hour)
		}
		if !j.Command { // a command that is gone has no sign
			j.Sign = time.Time{}
		}
		// In the file of one drawing the runners have an order of their own.
		runners := []string{"win-1", "wsl", "linux-1", "lab-1"}
		slices.SortFunc(j.Choices, func(a, b view.Choice) int {
			return slices.Index(runners, a.Runner) - slices.Index(runners, b.Runner)
		})
		if one, other, two := strings.Cut(j.Why, "; "); two && strings.HasPrefix(other, "wsl: ") {
			j.Why = other + "; " + one
		}
		// Written by hand: j150 and j151 could have gone to wsl too, and j155 uses less than a third of what it asked for.
		switch j.ID {
		case "j150", "j151":
			j.Why = "wsl and linux-1 fit; linux-1 keeps the larger share free"
		case "j155":
			j.Notices = []string{"it asked for 2 GiB, more than 3 times its highest use of 0.7 GiB"}
		}
	}
	for _, l := range [][]view.Job{a.Running, a.Waiting} {
		for i := range l {
			fix(&l[i])
		}
	}
	if a.Job != nil {
		fix(a.Job)
	}
	return a
}

// plain is an answer as a reader of the JSON sees it.
func plain(t *testing.T, a view.Answer) (m map[string]any) {
	t.Helper()
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// differ names every place where two values are not the same. Amounts of memory in the drawings may be rounded by some bytes.
func differ(at string, got, want any) (out []string) {
	g, isMap := got.(map[string]any)
	w, both := want.(map[string]any)
	if isMap && both {
		keys := map[string]bool{}
		for k := range g {
			keys[k] = true
		}
		for k := range w {
			keys[k] = true
		}
		for k := range keys {
			gv, a := g[k]
			wv, b := w[k]
			if a != b {
				out = append(out, fmt.Sprintf("%s.%s: got %v, want %v", at, k, gv, wv))
			} else {
				out = append(out, differ(at+"."+k, gv, wv)...)
			}
		}
		return out
	}
	gl, isList := got.([]any)
	wl, both := want.([]any)
	if isList && both && len(gl) == len(wl) {
		for i := range gl {
			out = append(out, differ(fmt.Sprintf("%s[%d]", at, i), gl[i], wl[i])...)
		}
		return out
	}
	gn, isNumber := got.(float64)
	wn, both := want.(float64)
	if isNumber && both && wn > 1<<30 && gn-wn < 200 && wn-gn < 200 || reflect.DeepEqual(got, want) {
		return nil
	}
	return []string{fmt.Sprintf("%s: got %v, want %v", at, got, want)}
}

func same(t *testing.T, got *view.Answer, want view.Answer) {
	t.Helper()
	for _, line := range differ("answer", plain(t, *got), plain(t, mended(want))) {
		t.Error(line)
	}
}

func TestMainIsAsDrawn(t *testing.T) {
	want := drawn(t, "screen-main.json")
	d := replay(t, want, past139(want.Made))
	same(t, d.build(past{}, wire.Read{What: "queue"}), want)

	want = drawn(t, "job.json")
	d.Live.Speeds = tried(want.Speeds) // none
	extra := d.Side.Jobs["j143"]
	extra.Moments = want.Job.Moments
	d.Side.Jobs["j143"] = extra
	got := d.build(past{works: map[string]view.Work{"game/preflight": *want.Job.Earlier}}, wire.Read{What: "job", ID: "j143"})
	same(t, got, want)

	says(t, d, map[string][]string{
		"j143": {"On linux-1 after j142 ends", "Not on wsl: other load on win-1 leaves only 20.0 GiB of commit"},
		"j138": {"Parked: nobody waits for it, kept until 09:24 tomorrow"},
		"j144": {"On wsl after j140 or j141 ends", "Fits on linux-1 now, but would delay j143"},
	})
}

func TestBusyIsAsDrawn(t *testing.T) {
	want := drawn(t, "screen-busy.json")
	d := replay(t, want)
	same(t, d.build(past{}, wire.Read{What: "queue"}), want)
	says(t, d, map[string][]string{
		"j161": {"On linux-1 after j150 ends", "On wsl after j156 ends"},
		"j154": {"On linux-1 after 4 jobs end, j150 among them", "Not on wsl: other load on win-1 leaves only 20.0 GiB of commit"},
		"j160": {"On wsl after j156 and j161 end"},
	})
}

// says compares the first sentences of jobs that wait with those of the drawing, in its zone.
func says(t *testing.T, d *desk, want map[string][]string) {
	t.Helper()
	for id, lines := range want {
		j, _ := Job(&d.Now, id)
		j.Expires = j.Expires.In(time.FixedZone("", d.Conf.Offset))
		got := view.Starts(j, false)
		if len(got) < len(lines) || !slices.Equal(got[:len(lines)], lines) {
			t.Errorf("%s says %q, want %q", id, got, lines)
		}
	}
}

// Everything that Build reads belongs to others, who read it at the same time.
func TestNothingIsChanged(t *testing.T) {
	want := drawn(t, "screen-main.json")
	d := replay(t, want, past139(want.Made))
	d.Side.Jobs["j143"] = Extra{Moments: []view.Moment{{Time: want.Made.Add(-9*time.Minute + time.Millisecond), What: "queued"}}}
	d.Live.Speeds = tried([]view.Speed{{From: "win-1", Bits: 3e8, Back: 4e8, At: want.Made.Add(-25 * time.Hour)}})
	p := past{works: map[string]view.Work{"shop/e2e-smoke": {Project: "shop", Name: "e2e-smoke", Runs: 5, Peak: view.Amount{CPU: 1000, Mem: 1 << 30}}},
		lines: map[store.Kind][]any{store.Jobs: {view.Job{ID: "j100", Project: "shop", Name: "e2e-smoke", Phase: "ended", Ended: want.Made.Add(-time.Hour)}}}}
	all := func() string {
		choices := d.State.Choices("j143")
		live, lines := *d.Live, d.Live.Speeds // JSON has no such keys, and there is one line
		live.Speeds = nil
		b, err := json.Marshal([]any{d.Side, live, slices.Collect(maps.Values(lines)), d.Conf, d.State.Jobs(), d.State.Machines(), choices, p.works, p.lines, d.Made, d.Started})
		if err != nil {
			t.Fatal(err)
		}
		return string(d.State.Snapshot()) + string(b)
	}
	before := all()
	var first []string
	for round := range 2 {
		for i, q := range []wire.Read{{What: "machines", Project: "shop"}, {What: "queue"}, {What: "job", ID: "j142"}, {What: "job", ID: "j143"}, {What: "job", ID: "j139"},
			{What: "mine", Project: "shop"}, {What: "history", Limit: 1, Load: true}} {
			b, err := json.Marshal(d.build(p, q))
			if err != nil {
				t.Fatal(err)
			}
			if round == 0 {
				first = append(first, string(b))
			} else if first[i] != string(b) {
				t.Errorf("%+v gives another answer the second time", q)
			}
		}
	}
	if all() != before {
		t.Error("the input has changed")
	}
}
