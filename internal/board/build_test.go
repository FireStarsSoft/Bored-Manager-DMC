package board

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/store"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

var morning = time.Date(2026, 12, 27, 2, 0, 0, 0, time.UTC)

// opened is an office whose machines have been read for long enough to be open. linux-1 has 14 GiB for jobs.
func opened(t *testing.T) *desk {
	d := open(t, office(), morning.Add(-2*time.Minute))
	d.rounds(morning)
	return d
}

// rounds lets every agent report every 5 seconds until then. work is seen with one thread and 1 GiB.
func (d *desk) rounds(until time.Time, work ...string) {
	d.t.Helper()
	for at := d.Made; !at.After(until); at = at.Add(5 * time.Second) {
		for _, r := range d.reports(work...) {
			d.do(at, r)
		}
	}
}

func (d *desk) reports(work ...string) []sched.Report {
	reading := func(name string, commit int64) sched.Reading {
		return sched.Reading{Machine: name, Boot: name, Total: sched.Level{CPU: 16000, Mem: 16 << 30, Commit: commit}, FreeDisk: 20 << 30, TempC: 50}
	}
	linux := sched.Report{Machine: "linux-1", Readings: []sched.Reading{reading("linux-1", 0)}}
	for _, id := range work {
		linux.Jobs = append(linux.Jobs, sched.JobReading{ID: id, Use: sched.Amount{CPU: 1000, Mem: 1 << 30}, Work: []string{id}})
	}
	return []sched.Report{linux, {Machine: "win-1", Readings: []sched.Reading{reading("win-1", 20<<30), reading("win-1/wsl", 0)}},
		{Machine: "lab-1", Readings: []sched.Reading{reading("lab-1", 0)}}}
}

// submit asks for a seat on linux-1 and returns the ID.
func (d *desk) submit(at time.Time, project, name string, mem int64) string {
	d.t.Helper()
	return d.do(at, sched.Submit{Who: project + name + at.String(), From: "win-1", Runs: true, Project: project, Name: name, Description: "A test", CPU: 1000, Mem: mem, Runner: "linux-1"}).Job.ID
}

func (d *desk) hold(at time.Time, id string) {
	d.t.Helper()
	j, _ := d.State.Job(id)
	d.do(at, sched.Hold{ID: id, Who: j.Holder, From: j.From})
}

func (d *desk) done(at time.Time, id string, exit int64) {
	d.t.Helper()
	j, _ := d.State.Job(id)
	d.do(at, sched.Done{ID: id, Who: j.Holder, Exit: &exit})
}

func (d *desk) job(id string) view.Job {
	d.t.Helper()
	j, known := Job(&d.Now, id)
	if !known {
		d.t.Fatalf("%s is not known", id)
	}
	return j
}

func equal(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: got %v, want %v", what, got, want)
	}
}

// null: the command does not give it. []: there is none.
func TestWhichListsACommandGives(t *testing.T) {
	d := open(t, office(), morning)
	lists := []string{"machines", "runners", "strays", "running", "waiting", "ended", "works", "load", "curves"}
	for _, c := range []struct {
		q     wire.Read
		given string
	}{
		{wire.Read{What: "machines"}, "machines runners strays"},
		{wire.Read{What: "queue"}, "machines runners strays running waiting"},
		{wire.Read{What: "mine", Project: "shop"}, "running waiting ended"},
		{wire.Read{What: "history"}, "ended works"},
		{wire.Read{What: "history", Load: true}, "ended works load"},
		{wire.Read{What: "curves", Span: 3600}, "curves"},
		{wire.Read{What: "curves", Machine: "win-1", Span: 7 * 24 * 3600}, "curves"},
	} {
		a := plain(t, *d.build(past{}, c.q))
		for _, name := range lists {
			if l := a[name]; (l != nil) != slices.Contains(strings.Fields(c.given), name) {
				t.Errorf("%+v: %s is %v", c.q, name, l)
			} else if name != "machines" && name != "runners" && l != nil && len(l.([]any)) != 0 {
				t.Errorf("%+v: %s is not empty: %v", c.q, name, l)
			}
		}
	}
	d = opened(t)
	seat, waits := d.submit(morning, "shop", "unit", 10<<30), d.submit(morning, "shop", "unit", 10<<30)
	a := plain(t, *d.build(past{}, wire.Read{What: "job", ID: seat}))
	for _, name := range lists {
		if (a[name] != nil) != slices.Contains(strings.Fields("machines runners strays running waiting"), name) {
			t.Errorf("job: %s is %v", name, a[name])
		}
	}
	for _, c := range []struct{ id, given string }{{seat, "parts notices moments"}, {waits, "choices holds_up notices moments"}} {
		j := plain(t, *d.build(past{}, wire.Read{What: "job", ID: c.id}))["job"].(map[string]any)
		for _, name := range []string{"parts", "choices", "holds_up", "notices", "moments"} {
			if (j[name] != nil) != slices.Contains(strings.Fields(c.given), name) {
				t.Errorf("%s: %s is %v", c.id, name, j[name])
			}
		}
	}
	d.done(morning.Add(time.Second), seat, 0)
	d.rounds(morning.Add(20 * time.Second))
	b, _ := json.Marshal(d.job(seat))
	for _, name := range []string{"parts", "choices", "holds_up", "notices", "moments"} {
		if !strings.Contains(string(b), `"`+name+`":null`) {
			t.Errorf("an ended job has %s: %s", name, b)
		}
	}
}

func TestQuestionsThatAreWrong(t *testing.T) {
	d := opened(t)
	d.refused(past{}, wire.Read{What: "mine"}, sched.CodeInvalid)
	d.refused(past{}, wire.Read{What: "all"}, sched.CodeInvalid)
	d.refused(past{}, wire.Read{What: "job", ID: "j7"}, sched.CodeGone)
	d.refused(past{lines: map[store.Kind][]any{store.Jobs: {over("j5", "game", "unit", time.Hour)}}}, wire.Read{What: "job"}, sched.CodeInvalid)
	d.refused(past{}, wire.Read{What: "history", Before: "j7"}, sched.CodeInvalid)
	if _, known := Job(&d.Now, "j7"); known {
		t.Error("j7 is known")
	}
}

func TestEveryLimitOfTimeIsGiven(t *testing.T) {
	c := office()
	want := map[string]int64{}
	for _, v := range []reflect.Value{reflect.ValueOf(&c.Sched.Times).Elem(), reflect.ValueOf(&c.Timing).Elem()} {
		for i := range v.NumField() {
			if f := v.Type().Field(i); f.Type == reflect.TypeFor[time.Duration]() && f.Name != "Refresh" { // that one is in milliseconds, see view.Controller
				name := ""
				for at, r := range f.Name {
					if unicode.IsUpper(r) && at > 0 {
						name += "_"
					}
					name += string(unicode.ToLower(r))
				}
				want[name] = int64(len(want) + 1)
				v.Field(i).SetInt(int64(time.Second) * want[name])
			}
		}
	}
	d := &desk{Now: Now{Conf: c}}
	equal(t, "times", times(&d.Now), want)
}

func TestWhatAMachineSays(t *testing.T) {
	d := open(t, office(), morning)
	d.Trouble, d.Conf.Here = "the disk is full", ""
	a := d.build(past{}, wire.Read{What: "machines"})
	equal(t, "trouble", a.Controller.Trouble, "the disk is full")
	if m := a.Machines[2]; m.Open || m.Closed.Kind != "silent" || m.Disk != nil || !m.Read.IsZero() || m.Agent != "" || m.Since.IsZero() {
		t.Errorf("before the first reading: %+v", m)
	}
	d = opened(t)
	d.Live.Agents["win-1"] = Heard{Version: "0.0.9", Refused: "it says nonsense"}
	d.do(morning, sched.Pause{Machine: "win-1", Paused: true, Until: d.Clock.At(morning.Add(2 * time.Hour))})
	d.do(morning.Add(time.Second), sched.Report{Machine: "linux-1", Readings: []sched.Reading{{Machine: "linux-1", Boot: "linux-1", Total: sched.Level{CPU: 16000, Mem: 16 << 30}}}})
	m := d.build(past{}, wire.Read{What: "machines"}).Machines
	for _, w := range m[:2] { // the inner one too: one agent reads both
		if w.Open || w.Closed.Kind != "paused" || w.Closed.Machine != "win-1" || !w.Closed.Ends.Equal(morning.Add(2*time.Hour)) || !w.Since.Equal(morning) ||
			w.Agent != "0.0.9" || w.Refused != "it says nonsense" {
			t.Errorf("%+v %+v", w, w.Closed)
		}
	}
	if !m[0].Paused || !m[0].PausedUntil.Equal(morning.Add(2*time.Hour)) || m[1].Paused {
		t.Errorf("only win-1 is paused itself: %+v", m[:2])
	}
	next, _, err := d.State.Reconfigure(d.Clock.At(d.Made), untested(d.Conf.Sched, "win-1"))
	if err != nil {
		t.Fatal(err)
	}
	d.State = next
	if u := d.build(past{}, wire.Read{What: "machines"}).Machines; !u[0].Untested || !u[0].Paused || u[1].Untested || u[0].Closed.Kind != "untested" || u[0].Closed.Machine != "win-1" {
		t.Errorf("untested, and paused too: %+v %+v", u[:2], u[0].Closed)
	}
	if m[2].Disk == nil || *m[2].Disk != 0 || m[2].Closed.Kind != "disk" || m[2].Closed.Free != nil {
		t.Errorf("a disk without a free byte is there: %+v", m[2])
	}
}

// The version of the controller is the one that an agent should have.
func TestWhichAgentsAreOlder(t *testing.T) {
	d := opened(t)
	for _, c := range []struct {
		agent, controller string
		outdated          bool
		update            string
	}{
		{"0.4.0", "0.4.0", false, ""},
		{"0.3.1", "0.4.0", false, "0.4.0"},
		{"0.2.0", "0.4.0", true, "0.4.0"},
		{"0.4.1", "0.4.0", false, ""},
		{"0.4.0-pre", "0.4.0", false, "0.4.0"},
		{"0.3.1", "0.4.0-pre", false, "0.4.0-pre"},
		{"0.4.0", "0.4.0-pre", false, ""},
		{"dev", "0.4.0", false, ""},
		{"0.3.1", "dev", false, ""},
		{"dev", "0.4.0", true, ""},
	} {
		d.Version = c.controller
		d.Live.Agents["win-1"] = Heard{Version: c.agent, Outdated: c.outdated, At: d.Made}
		m := d.build(past{}, wire.Read{What: "machines"}).Machines
		if m[0].Agent != c.agent || m[0].Update != c.update || m[0].Outdated != (c.outdated && c.update != "") {
			t.Errorf("%+v: %q, %q, %v", c, m[0].Agent, m[0].Update, m[0].Outdated)
		}
		if m[1].Parent != "win-1" || m[1].Agent != c.agent || m[1].Update != "" || m[1].Outdated {
			t.Errorf("%+v: the one inside has no agent of its own: %+v", c, m[1])
		}
		if m[0].Open != true || m[0].Closed != nil {
			t.Errorf("%+v: a version alone closes nothing: %+v", c, m[0].Closed)
		}
	}
	delete(d.Live.Agents, "win-1")
	if m := d.build(past{}, wire.Read{What: "machines"}).Machines[0]; m.Agent != "" || m.Update != "" {
		t.Errorf("nobody is connected: %+v", m)
	}
}

func untested(c sched.Config, name string) sched.Config {
	c.Machines = slices.Clone(c.Machines)
	for i := range c.Machines {
		c.Machines[i].Untested = c.Machines[i].Name == name
	}
	return c
}

// After a restart the size of a machine is known before anything was read.
func TestNoDiskBeforeAReading(t *testing.T) {
	d := opened(t)
	d.restart(morning.Add(time.Minute))
	d.Live.Drives, d.Live.Sizes = map[string][]view.Drive{"linux-1": {{Name: "home", Gone: true}}}, map[string]int64{"linux-1": 9}
	m := d.build(past{}, wire.Read{What: "machines"}).Machines[2]
	if m.Total.CPU == 0 || !m.Read.IsZero() || m.Disk != nil || m.Drives != nil || m.DiskSize != 0 {
		t.Errorf("nothing was read: %+v", m)
	}
	d.rounds(d.Made)
	if m = d.build(past{}, wire.Read{What: "machines"}).Machines[2]; m.Disk == nil || *m.Disk != 20<<30 {
		t.Errorf("now it was: %+v", m)
	}
}

// 0 is a number in a reason where something is counted, and there only.
func TestZeroInAReason(t *testing.T) {
	d := &desk{Now: Now{Made: morning, Clock: sched.StartClock(1, morning)}}
	for kind, has := range map[sched.BlockKind]bool{sched.BlockFull: true, sched.BlockOutside: true, sched.BlockSize: true,
		sched.BlockDelays: false, sched.BlockLabel: false, sched.BlockPaused: false} {
		if b := d.block(sched.Block{Kind: kind}); (b.Free != nil) != has || !b.Ends.IsZero() {
			t.Errorf("%s: %+v", kind, b)
		}
	}
}

func TestUseOfRunners(t *testing.T) {
	d := opened(t)
	d.Side.Allow = []Allow{{Machine: "lab-1", Project: "shop", Until: morning.Add(time.Hour)}, {Machine: "lab-1", Project: "chat", Until: morning},
		{Machine: "lab-1", Project: "demo", Until: morning.Add(time.Hour)}, {Machine: "linux-1", Project: "maps"}, {Machine: "lab-1", Project: "game"}}
	use := func(project, from string) string {
		a, err := Build(&d.Now, past{}, wire.Read{What: "machines", Project: project}, from)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range a.Runners {
			switch u := r.Use; {
			case u.OK && u.How == "":
				out = append(out, "yes")
			case !u.OK && u.How != "" && u.Why == project+" asks for it with "+u.How: // Why is for a dmc that does not know How
				out = append(out, "with "+u.How)
			default:
				out = append(out, u.Why)
			}
		}
		return strings.Join(out, ", ")
	}
	equal(t, "shop on win-1", use("shop", "win-1"), "with --runner win-1, yes, yes, with --need lab")
	equal(t, "chat in wsl", use("chat", "win-1/wsl"), "with --runner win-1, yes, yes, chat is not approved for it") // its time is over
	equal(t, "demo elsewhere", use("demo", "linux-1"), "it cannot be reached from linux-1, it cannot be reached from linux-1, yes, with --need lab")
	equal(t, "maps", use("maps", ""), "it cannot be reached from there, it cannot be reached from there, yes, maps is not approved for it")

	a := d.build(past{}, wire.Read{What: "machines"})
	equal(t, "allowed", a.Runners[3].Allow, []view.Allow{{Project: "demo"}, {Project: "shop", Until: morning.Add(time.Hour)}, {Project: "game"}})
	if a.Runners[2].Allow != nil || a.Runners[0].Use != nil {
		t.Errorf("not exclusive, and no project given: %+v", a.Runners)
	}
}

func TestLifeOfAJob(t *testing.T) {
	d := opened(t)
	at := func(s int) time.Time { return morning.Add(time.Duration(s) * time.Second) }
	first, second := d.submit(at(0), "shop", "unit", 10<<30), d.submit(at(10), "game", "unit", 10<<30)

	j := d.job(first)
	if j.Phase != "granted" || !j.Command || j.Used != nil || j.Peak != nil || *j.Given != (view.Amount{CPU: 1000, Mem: 10 << 30}) || j.Ran != 0 || !j.Started.IsZero() || j.Position != 0 {
		t.Errorf("a seat without work: %+v", j)
	}
	d.hold(at(10), first)
	d.rounds(at(40), first)
	j = d.job(first)
	if j.Phase != "running" || *j.Used != (view.Amount{CPU: 1000, Mem: 1 << 30}) || *j.Peak != *j.Used || j.Waited != 0 || j.Ran != int64(d.Made.Sub(at(10)).Seconds()) || !j.Sign.Equal(at(10)) || j.Exit != nil {
		t.Errorf("a seat with work: %+v", j)
	}
	j = d.job(second)
	if j.Phase != "queued" || !j.Command || j.Given != nil || j.Position != 1 || j.Waited != int64(d.Made.Sub(at(10)).Seconds()) || j.Only != "linux-1" {
		t.Errorf("a ticket: %+v", j)
	}
	d.Side.Jobs[first] = Extra{Moments: []view.Moment{{Time: at(0), What: "queued"}, {Time: at(0), What: "granted", Text: "linux-1 fits"}}}
	d.done(at(45), first, 3)
	if j = d.job(first); j.Phase != "closing" || *j.Exit != 3 || j.Result != "" {
		t.Errorf("a closing seat: %+v", j)
	}
	d.rounds(at(60))
	j = d.job(first)
	if j.Phase != "ended" || j.Result != "failed" || *j.Exit != 3 || j.Why != "linux-1 fits" || j.Command || j.Used != nil || *j.Peak != (view.Amount{CPU: 1000, Mem: 1 << 30}) ||
		j.Ran != int64(j.Ended.Sub(at(10)).Seconds()) || j.Ended.IsZero() || j.Given == nil {
		t.Errorf("an ended job: %+v", j)
	}
	if j = d.job(second); j.Phase != "granted" || j.Waited != int64(j.Granted.Sub(at(10)).Seconds()) {
		t.Errorf("the next one: %+v", j)
	}
	third := d.submit(d.Made, "chat", "unit", 10<<30)
	asked := d.Made
	d.do(asked.Add(9*time.Second), sched.Cancel{ID: third})
	d.Made = asked.Add(time.Minute)
	if j = d.job(third); j.Result != "cancelled" || j.Waited != 9 || j.Given != nil || j.Peak != nil || j.Ran != 0 || j.Why != "" || !j.Granted.IsZero() {
		t.Errorf("a cancelled ticket: %+v", j)
	}
	boot := d.reports()[0]
	boot.Readings[0].Boot = "another"
	d.hold(d.Made, second)
	d.do(d.Made, boot)
	if j = d.job(second); j.Result != "lost" || j.Lost != "linux-1" {
		t.Errorf("a lost job: %+v", j)
	}
}

// The time line of sched stands still while the controller is off, so its points give times that are too late after a restart.
func TestTimesOfDayComeFromTheSide(t *testing.T) {
	d := opened(t)
	seat, waits := d.submit(morning, "shop", "unit", 10<<30), d.submit(morning.Add(time.Second), "shop", "unit", 10<<30)
	d.hold(morning.Add(2*time.Second), seat)
	note := func(s int, what string) view.Moment {
		return view.Moment{Time: morning.Add(time.Duration(s)*time.Second + time.Millisecond), What: what}
	}
	d.Side.Jobs[seat] = Extra{Moments: []view.Moment{note(0, "queued"), note(1, "granted"), note(2, "running")}}

	d.restart(morning.Add(time.Hour))
	j := d.job(seat)
	for i, got := range []time.Time{j.Arrived, j.Granted, j.Started} {
		if want := morning.Add(time.Duration(i) * time.Second); got != want {
			t.Errorf("step %d at %v, want %v", i, got, want)
		}
	}
	equal(t, "waited, by the count of the controller", d.job(waits).Waited, int64(1))
	if got := d.job(waits).Arrived; !got.After(morning.Add(50 * time.Minute)) {
		t.Errorf("without a note there is only the point: %v", got)
	}

	d.Side.Jobs[waits] = Extra{Moments: []view.Moment{note(1, "queued"), note(200, "parked"), note(7200, "queued")}}
	equal(t, "the first time that it was queued", d.job(waits).Arrived, morning.Add(time.Second))
}

// However many steps follow, the times and the reason of the seat stay.
func TestTheStepsThatStay(t *testing.T) {
	d := opened(t)
	id := d.submit(morning, "shop", "unit", 1<<30)
	var steps []view.Moment
	for i, what := range append([]string{"queued", "parked", "queued", "granted", "running"}, slices.Repeat([]string{"step", "running"}, mostMoments)...) {
		steps = append(steps, view.Moment{Time: morning.Add(time.Duration(i) * time.Second), What: what, Text: fmt.Sprint(i)})
	}
	before := slices.Clone(steps)
	want := append([]view.Moment{steps[0], steps[3], steps[4]}, steps[len(steps)-mostMoments+3:]...)
	equal(t, "what stays", Shorten(steps), want)
	equal(t, "a second time", Shorten(Shorten(steps)), want)
	equal(t, "a short list", Shorten(steps[:mostMoments]), steps[:mostMoments])
	equal(t, "the list itself", steps, before)
	d.Side.Jobs[id] = Extra{Moments: steps}
	equal(t, "in an answer", d.build(past{}, wire.Read{What: "job", ID: id}).Job.Moments, want)
}

func TestMomentsAndEarlierRuns(t *testing.T) {
	d := opened(t)
	id := d.submit(morning, "shop", "unit", 1<<30)
	var steps []view.Moment
	for i := range mostMoments + 3 {
		steps = append(steps, view.Moment{Time: morning.Add(time.Duration(i) * time.Second), What: "step", Text: fmt.Sprint(i)})
	}
	d.Side.Jobs[id] = Extra{Moments: steps}
	work := view.Work{Project: "shop", Name: "unit", Runs: 2}
	a := d.build(past{works: map[string]view.Work{"shop/unit": work}}, wire.Read{What: "job", ID: id})
	equal(t, "moments", a.Job.Moments, steps[3:])
	equal(t, "earlier", *a.Job.Earlier, work)
	if a.Running[0].Moments != nil || a.Running[0].Earlier != nil {
		t.Error("only the job that was asked for has them")
	}
	if a = d.build(past{}, wire.Read{What: "job", ID: id}); a.Job.Earlier != nil {
		t.Error("it never ran before")
	}
}

func TestWhatSchedSaysOfHeatAndOfAnExitWithoutAStart(t *testing.T) {
	d := opened(t)
	id := d.do(morning, sched.Submit{Who: "a", From: "win-1", Runs: true, Project: "demo", Name: "unit", Description: "A test", CPU: 1000, Mem: 1 << 30, Runner: "lab-1"}).Job.ID
	d.Side.Jobs[id] = Extra{Moments: []view.Moment{{Time: morning, What: "running"}}}
	if j := d.job(id); j.Overheated || !j.Started.IsZero() { // the Side can be of a later moment than a state that was put back
		t.Errorf("not started and not hot: %+v", j)
	}
	hot := d.reports()[2]
	hot.Readings[0].TempC = 95
	d.do(morning.Add(time.Second), hot)
	if j := d.job(id); !j.Overheated || len(j.Notices) != 1 {
		t.Errorf("hot: %+v", j)
	}
	d.done(morning.Add(2*time.Second), id, 0)
	d.rounds(morning.Add(20 * time.Second))
	equal(t, "nothing ran, so nothing has finished", d.job(id).Result, "released")
}

// With too many jobs sched cannot see whether one would delay another. That is not the same as delaying it.
func TestWhoIsNotHeldUp(t *testing.T) {
	d := opened(t)
	for range 18 {
		d.do(morning, sched.Submit{Who: "a", From: "win-1", Project: "demo", Name: "unit", Description: "A test", CPU: 100, Mem: 1 << 26, Runner: "linux-1"})
	}
	large, small := d.submit(morning, "shop", "unit", 14<<30), d.submit(morning, "game", "unit", 1<<26)
	equal(t, "in the way", d.job(small).Choices[0].Blocks[0].Kind, "crowd")
	equal(t, "held up", d.build(past{}, wire.Read{What: "job", ID: large}).Job.HoldsUp, []view.HeldUp{})
}

func TestPartsLimitsAndMemoryKills(t *testing.T) {
	d := opened(t)
	id := d.submit(morning, "shop", "unit", 1<<30)
	limit := &view.Amount{CPU: 1000, Mem: 1 << 30}
	d.Live.Parts[id] = []view.Part{{Kind: "container", Name: "set", Limit: limit, OOM: 1}, {Name: "own", Limit: limit}, {Name: "failed", Limit: limit},
		{Name: "none", Limit: &view.Amount{}}, {Name: "unknown"}, {Name: "again", Limit: limit}}
	d.Side.Jobs[id] = Extra{OOM: 3, Limits: []Limit{{Name: "set"}, {Name: "failed", Error: "no"}, {Name: "none", Error: "no"}, {Name: "again"}, {Name: "again", Error: "no"}}}
	j := d.job(id)
	var by []string
	for _, p := range j.Parts {
		by = append(by, p.Name+"="+p.LimitBy)
	}
	equal(t, "set by", strings.Join(by, " "), "set=dmc own=job failed=job none= unknown= again=job")
	equal(t, "kills, also in containers that are gone", j.OOM, int64(3))
	equal(t, "what the agent said stays", d.Live.Parts[id][0].LimitBy, "")
}

func TestNoticeOfALargeRequest(t *testing.T) {
	const gib = 1 << 30
	for _, c := range []struct {
		asked view.Amount
		w     view.Work
		want  string
	}{
		{view.Amount{CPU: 8000, Mem: 16 * gib}, view.Work{Runs: 9, Peak: view.Amount{CPU: 5000, Mem: 59 * gib / 10}}, "it asks for 16 GiB; the last 5 runs used at most 5.9 GiB"},
		{view.Amount{CPU: 8000, Mem: 16 * gib}, view.Work{Runs: 3, Peak: view.Amount{CPU: 1500, Mem: 2 * gib}}, "it asks for 8 threads and 16 GiB; the last 3 runs used at most 1.5 threads and 2 GiB"},
		{view.Amount{CPU: 8001, Mem: 16 * gib}, view.Work{Runs: 1, Peak: view.Amount{CPU: 4000, Mem: 8 * gib}}, "it asks for 8 threads; the last run used at most 4 threads"},
		{view.Amount{CPU: 8000, Mem: 16 * gib}, view.Work{Runs: 1, Peak: view.Amount{CPU: 4000, Mem: 8 * gib}}, ""}, // twice is not more than twice
		{view.Amount{CPU: 8000, Mem: 16 * gib}, view.Work{Runs: 1}, ""},                                             // never measured
	} {
		equal(t, "notice", Notice(c.asked, c.w), c.want)
	}
	d := opened(t)
	seat, waits := d.submit(morning, "shop", "unit", 10*gib), d.submit(morning, "shop", "unit", 10*gib)
	p := past{works: map[string]view.Work{"shop/unit": {Runs: 2, Peak: view.Amount{CPU: 1000, Mem: gib}}}}
	want := []string{"it asks for 10 GiB; the last 2 runs used at most 1 GiB"}
	a := d.build(p, wire.Read{What: "queue"})
	equal(t, seat, a.Running[0].Notices, want)
	equal(t, waits, a.Waiting[0].Notices, want)
	equal(t, "job", d.build(p, wire.Read{What: "job", ID: waits}).Job.Notices, want)
	equal(t, "without history", d.job(waits).Notices, []string{})
}

func TestMineShowsOneProject(t *testing.T) {
	d := opened(t)
	d.submit(morning, "game", "unit", 10<<30)
	d.submit(morning, "game", "unit", 12<<30)
	seat, waits := d.submit(morning, "shop", "small", 3<<30), d.submit(morning, "shop", "unit", 10<<30)
	a := d.build(past{}, wire.Read{What: "mine", Project: "shop"})
	ids := func(l []view.Job) (out string) {
		for _, j := range l {
			out += j.ID + " "
		}
		return out
	}
	equal(t, "waiting", ids(a.Waiting), seat+" "+waits+" ") // the small one would delay the second of game
	equal(t, "running", ids(a.Running), "")
	equal(t, "the place in the whole queue", a.Waiting[0].Position, 2)
	a = d.build(past{}, wire.Read{What: "mine", Project: "game"})
	equal(t, "running", len(a.Running), 1)
	equal(t, "whom it holds up", a.Waiting[0].HoldsUp, []view.HeldUp{{ID: seat, Name: "small", Runner: "linux-1"}})
	// That needs a look at all others, and an answer to a command or a push is made for each job.
	j := d.job(a.Waiting[0].ID)
	if j.HoldsUp != nil {
		t.Errorf("not in an answer about one job: %v", j.HoldsUp)
	}
	j.HoldsUp = a.Waiting[0].HoldsUp
	equal(t, "all else is the same", j, a.Waiting[0])
}

// Behind the first ones of a very long queue only the reason in words is given, except for the job that is asked for.
func TestTheEndOfALongQueue(t *testing.T) {
	d := opened(t)
	d.submit(morning, "shop", "unit", 14<<30)
	last := ""
	for range mostChoices + 1 {
		last = d.submit(morning, "shop", "unit", 14<<30)
	}
	w := d.build(past{}, wire.Read{What: "queue"}).Waiting
	if near, far := w[mostChoices-1], w[mostChoices]; len(w) != mostChoices+1 || near.Choices == nil || near.HoldsUp == nil || far.Choices != nil || far.HoldsUp != nil || far.Why == "" {
		t.Errorf("%d wait: %+v, %+v", len(w), near, far)
	}
	if j := d.build(past{}, wire.Read{What: "job", ID: last}).Job; len(j.Choices) == 0 || j.HoldsUp != nil {
		t.Errorf("the one that was asked for: %+v", j)
	}
}

// A request that no runner could ever take has become no job, so its choices stand only in the result.
func TestChoicesOfARefusedRequest(t *testing.T) {
	d := opened(t)
	_, res := d.State.Apply(d.State.Now(), sched.Submit{Key: "k", Who: "c1", From: "win-1", Project: "shop", Name: "build", Description: "A build", CPU: 1000, Mem: sched.GiB, Need: []string{"nothing-has-this"}})
	if res.Code != sched.CodeImpossible || len(res.Choices) == 0 {
		t.Fatalf("code %d, %d choices", res.Code, len(res.Choices))
	}
	for i, c := range d.Now.Choices(res.Choices) {
		if want := res.Choices[i]; c.Runner != want.Runner || !c.Never || len(c.Blocks) != 1 || c.Blocks[0].Kind != "label" || c.Blocks[0].Why != want.Blocks[0].Why {
			t.Errorf("%+v, want %+v", c, want)
		}
	}
}
