package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/store"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// ran lets a job run and end.
func (w *crew) ran(c *peer, r wire.Submit, use view.Amount, long time.Duration, code int64) string {
	w.Helper()
	id := c.good(wire.KindSubmit, r).Job.ID
	c.good(wire.KindHold, wire.Hold{ID: id})
	works := seen1(id, "shop-"+id)
	works[0].Use = use
	w.works["linux-1"], w.beats = works, []func(){func() { c.good(wire.KindHold, wire.Hold{ID: id}) }}
	w.pass(long)
	w.works["linux-1"], w.beats = nil, nil
	c.good(wire.KindDone, wire.Done{ID: id, Exit: exit(code)})
	w.pass(15 * time.Second)
	return id
}

func TestTheHistory(t *testing.T) {
	work(t, nil, func(d *desk) {
		w := d.staff()
		c := d.command("c1", "win-1")
		w.ran(c, request("a", 1), view.Amount{CPU: 500, Mem: 1 << 30}, time.Minute, 0)
		jobs := read[view.Job](t, d.files, store.Jobs)
		if len(jobs) != 1 {
			t.Fatalf("%d lines", len(jobs))
		}
		j := jobs[0]
		if j.ID != "j1" || j.Result != "finished" || j.Why != "linux-1 fits" || j.Peak == nil || j.Peak.CPU != 500 || len(j.Moments) != 5 || j.Moments[1].Text != "linux-1 fits" || j.Moments[4].Text != "finished" {
			t.Errorf("the line is %+v", j)
		}
		w.pass(5 * time.Minute) // until the state is stored again
		if s := d.side().Jobs; len(s) != 0 {
			t.Errorf("the part beside the state still has %v", s)
		}
		if got := d.steps("j1"); len(got) != 5 {
			t.Errorf("the steps are %q", got)
		}
		w.agents["lab-1"].Close()
		synctest.Wait()
		d.stop()
		<-d.ended
		var got []string
		for _, e := range read[store.Event](t, d.files, store.Events) {
			got = append(got, strings.TrimSpace(fmt.Sprint(e.What, " ", e.Machine, e.Job, " ", e.From, e.Role)))
		}
		want := []string{"start", "agent win-1", "agent linux-1", "agent lab-1", "queued linux-1j1 win-1owner", "granted linux-1j1 win-1owner", "running linux-1j1 win-1owner",
			"closing linux-1j1 win-1owner", "ended linux-1j1", "agent-gone lab-1", "stop"}
		if !slices.Equal(got, want) {
			t.Errorf("the events are\n%q, want\n%q", got, want)
		}
	})
}

// The files of the history take nothing for a while: everything is written later.
func TestLinesThatHaveToWait(t *testing.T) {
	for _, mute := range [][]store.Kind{{store.Events}, {store.Jobs}} {
		work(t, nil, func(d *desk) { waitForLines(d, mute) })
	}
}

func waitForLines(d *desk, mute []store.Kind) {
	t := d.T
	w := d.staff()
	d.files.let(func() { d.files.mute = mute })
	w.ran(d.command("c1", "win-1"), request("a", 1), view.Amount{CPU: 500, Mem: 1 << 30}, time.Minute, 0)
	d.files.let(func() { d.files.mute = nil })
	w.pass(5 * time.Second)
	if jobs := read[view.Job](t, d.files, store.Jobs); len(jobs) != 1 {
		t.Errorf("%d lines of jobs, want 1", len(jobs))
	}
	var got []string
	for _, e := range read[store.Event](t, d.files, store.Events) {
		if e.Job != "" {
			got = append(got, e.What)
		}
	}
	if want := []string{"queued", "granted", "running", "closing", "ended"}; !slices.Equal(got, want) {
		t.Errorf("the events are %q, want %q", got, want)
	}
}

// The line of an ended job was not written before the controller stopped: the next one does it, and only once.
func TestALineThatIsMissing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		files := &folder{}
		d := start(t, files, nil)
		w := d.staff()
		files.let(func() { files.mute = []store.Kind{store.Events, store.Jobs, store.Minutes} })
		w.ran(d.command("c1", "win-1"), request("a", 1), view.Amount{CPU: 500, Mem: 1 << 30}, time.Minute, 0)
		if q := d.owner().queue(); q.Controller.Trouble != "cannot write the history: no lines" {
			t.Errorf("trouble %q", q.Controller.Trouble)
		}
		d.close()
		if n := len(files.lines[store.Jobs]); n != 0 {
			t.Fatalf("%d lines", n)
		}
		files.let(func() { files.mute = nil })
		saved := *files.last
		for i := range 3 {
			d = start(t, files, nil)
			if jobs := read[view.Job](t, files, store.Jobs); len(jobs) != 1 || jobs[0].Result != "finished" || len(jobs[0].Moments) != 5 {
				t.Errorf("start %d: the lines are %+v", i, jobs)
			}
			if w, known := d.past.Work("shop", "test"); !known || w.Runs != 1 {
				t.Errorf("start %d: earlier runs %+v", i, w)
			}
			d.close()
			files.let(func() { files.last = &saved }) // as if it had died before the next state
		}
	})
}

func TestTheNextNumber(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old := &folder{}
		d := start(t, old, nil)
		d.staff()
		d.command("c1", "win-1").good(wire.KindSubmit, request("a", 1))
		d.close()
		now := time.Now().UTC()
		for name, l := range map[string]struct {
			kind store.Kind
			line any
		}{
			"j7": {store.Jobs, view.Job{ID: "j6", Ended: now}}, "j8": {store.Events, store.Event{Time: now, What: "queued", Job: "j7"}},
			"j9": {store.Minutes, store.Load{Time: now, Jobs: map[string]view.LoadRow{"j8": {}}}}, "j10": {store.Quarters, store.Load{Time: now, Jobs: map[string]view.LoadRow{"j9": {}}}},
			"j2": {store.Events, store.Event{Time: now, What: "queued", Job: "j-5"}},
		} {
			files := &folder{last: old.last} // an older state was put back
			files.Add(l.kind, now, l.line)
			d := start(t, files, nil)
			if a := d.command("c2", "win-1").good(wire.KindSubmit, request("b", 1)); a.Job.ID != name {
				t.Errorf("after the line %+v the next job is %s", l.line, a.Job.ID)
			}
			d.close()
		}
	})
}

func TestANewState(t *testing.T) {
	now := time.Now()
	lost := fmt.Errorf("%w: it is empty", store.ErrDamaged)
	options := func(files Store, yes bool) Options {
		return Options{Conf: office(), Store: files, Version: "0.2.0", Now: time.Now, Log: func(string) {}, NewState: yes}
	}
	files := &gone{folder: folder{lines: map[store.Kind][]line{store.Events: {{now, []byte(`{"time":"` + now.UTC().Format(time.RFC3339Nano) + `","what":"queued","job":"j41"}`)}}}}, load: lost, keep: fs.ErrNotExist}
	if _, err := New(options(files, false)); !errors.Is(err, store.ErrDamaged) {
		t.Errorf("without --new-state: %v", err)
	}
	c, err := New(options(files, true))
	if err != nil {
		t.Fatal(err)
	}
	if n := c.now.Load(); len(n.State.Jobs()) != 0 || !reflect.DeepEqual(files.kept, []string{"damaged"}) {
		t.Errorf("%d jobs, copies %q", len(n.State.Jobs()), files.kept)
	}
	// A folder with lines and without a state is one that has lost it, so there is none before the first state.
	c.owe(store.Event{Time: now, What: "queued"})
	if c.settle(); len(c.owed) != 1 || c.silent != "" {
		t.Errorf("a line was written before there is a state: %q", c.silent)
	}
	files.keep = errors.New("no space")
	if _, err := New(options(files, true)); err != files.keep {
		t.Errorf("what is left could not be kept, and it says %v", err)
	}
	files.load = errors.New("format 9 was written by version 3")
	if _, err := New(options(files, true)); err != files.load {
		t.Errorf("a newer state was thrown away: %v", err)
	}
	// One without a format was written by no program.
	for _, part := range []string{"", `{"jobs":{}}`, `{"format":0}`} {
		spoiled := *yesterday(t)
		if spoiled.Side = json.RawMessage(part); part == "" {
			spoiled.Side, spoiled.Sched = json.RawMessage(`{"format":1}`), json.RawMessage(`{}`)
		}
		if _, err := New(options(&folder{last: &spoiled}, false)); !errors.Is(err, store.ErrDamaged) || !strings.Contains(err.Error(), "--new-state") {
			t.Errorf("%q: %v", part, err)
		}
		if c, err := New(options(&folder{last: &spoiled}, true)); err != nil || len(c.now.Load().State.Jobs()) != 0 {
			t.Errorf("%q with --new-state: %v", part, err)
		}
	}
	// One that is whole is used.
	c, err = New(options(&folder{last: yesterday(t)}, true))
	if err != nil || len(c.now.Load().State.Jobs()) != 3 {
		t.Errorf("a whole state: %v", err)
	}
}

// The same with real files: a job ends, the state is spoiled, and only --new-state goes on from there.
func TestARealFolder(t *testing.T) {
	path := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		dir, err := store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer dir.Close()
		with := func(o *Options) { o.Store, o.NewState = dir, true }
		d := start(t, &folder{}, with)
		w := d.staff()
		w.ran(d.command("c1", "win-1"), request("a", 1), view.Amount{CPU: 500, Mem: 1 << 30}, time.Minute, 0)
		d.command("c2", "win-1").good(wire.KindSubmit, request("b", 1))
		d.close()

		state := filepath.Join(path, "state.json")
		put := func(text string) func() error {
			return func() error { return os.WriteFile(state, []byte(text), 0o600) }
		}
		const queue, side = `{"format":1,"program":"0.2.0","sched":{"Format":5},"side":{"format":1}}`, `{"format":1,"program":"0.2.0","sched":{"Format":5},"side":7}`
		kept := ""
		for i, spoil := range []func() error{put("{"), func() error { return os.Remove(state) }, put(queue), put(side)} {
			if err := spoil(); err != nil {
				t.Fatal(err)
			}
			if b, err := os.ReadFile(state); err == nil {
				kept = string(b)
			}
			if _, err := New(Options{Conf: office(), Store: dir, Version: "0.2.0", Now: time.Now, Log: func(string) {}}); !errors.Is(err, store.ErrDamaged) || !strings.Contains(err.Error(), "--new-state") {
				t.Errorf("spoiled state %d: %v", i, err)
			}
			d = start(t, &folder{}, with)
			if w, known := d.past.Work("shop", "test"); !known || w.Runs != 1 {
				t.Errorf("earlier runs: %+v", w)
			}
			if a := d.command("c3", "win-1").good(wire.KindSubmit, request("c", 1)); a.Job.ID != fmt.Sprint("j", 3+i) {
				t.Errorf("the next job is %s", a.Job.ID)
			}
			d.close()
			if b, err := os.ReadFile(filepath.Join(path, "state-damaged.json")); err != nil || string(b) != kept {
				t.Errorf("what was left of it: %q, %v, want %q", b, err, kept)
			}
		}
	})
}

// gone is a folder whose state cannot be used.
type gone struct {
	folder
	load, keep error
}

func (g *gone) Load() (*store.Saved, error) { return nil, g.load }
func (g *gone) Keep(name string) error      { g.kept = []string{name}; return g.keep }

func TestEarlierRuns(t *testing.T) {
	p := past{runs: map[[2]string][]run{}}
	at := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	add := func(id, result string, ran, cpu int64) {
		j := view.Job{ID: id, Project: "shop", Name: "test", Result: result, Ran: ran, Asked: view.Amount{CPU: cpu + 1}, Started: at, Ended: at}
		if cpu > 0 {
			j.Peak = &view.Amount{CPU: cpu, Mem: 10 - cpu}
		}
		p.add(j)
		at = at.Add(time.Hour)
	}
	if _, known := p.Work("shop", "test"); known {
		t.Error("nothing has run")
	}
	p.add(view.Job{ID: "j0", Project: "shop", Name: "test", Result: view.ResultCancelled, Ended: at}) // never started
	add("j1", view.ResultFinished, 1000, 9)                                                           // the sixth of the measured ones
	for i, r := range []struct {
		result   string
		ran, cpu int64
	}{
		{view.ResultFinished, 10, 1}, {view.ResultFailed, 40, 2}, {view.ResultLost, 7000, 3}, {view.ResultIdle, 8000, 0},
		{view.ResultReleased, 20, 4}, {view.ResultFinished, 30, 5},
	} {
		add(fmt.Sprint("j", i+2), r.result, r.ran, r.cpu)
	}
	add("j7", view.ResultFinished, 60, 5) // the same ID again: the last line counts
	w, known := p.Work("shop", "test")
	want := view.Work{Project: "shop", Name: "test", Runs: 7, Failed: 1, Lost: 1, Asked: view.Amount{CPU: 6}, Peak: view.Amount{CPU: 5, Mem: 9}, Shortest: 10, Median: 40, Longest: 1000}
	if !known || w != want {
		t.Errorf("%+v, want\n%+v", w, want)
	}
	p.prune(at.Add(kept - 90*time.Minute))
	if w, _ := p.Work("shop", "test"); w.Runs != 1 {
		t.Errorf("%d runs after 90 days", w.Runs)
	}
	p.prune(at.Add(kept + time.Hour))
	if len(p.runs) != 0 {
		t.Error("the work is still known")
	}
}

// What a job used decides the size of the next one, also after a restart.
func TestSizeByEarlierRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		files := &folder{}
		d := start(t, files, nil)
		c := d.command("c1", "win-1")
		w := d.staff()
		c = d.command("c1", "win-1")
		w.ran(c, request("a", 6), view.Amount{CPU: 3000, Mem: 2 << 30}, 40*time.Second, 0)
		auto := request("b", 0)
		auto.Asked, auto.Size = view.Amount{}, "auto"
		check := func(c *peer) {
			t.Helper()
			if a := c.good(wire.KindSubmit, auto); a.Job.Asked != (view.Amount{CPU: 3000, Mem: 3 << 30}) {
				t.Errorf("auto asks for %+v", a.Job.Asked)
			}
			big := request("c", 6)
			if a := c.good(wire.KindSubmit, big); len(a.Job.Notices) == 0 || a.Job.Notices[len(a.Job.Notices)-1] != "it asks for 6 GiB; the last run used at most 2 GiB" {
				t.Errorf("the notices are %q", a.Job.Notices)
			}
		}
		check(c)
		d.owner().good(wire.KindDrop, wire.One{ID: "j2"})
		d.owner().good(wire.KindDrop, wire.One{ID: "j3"})
		d.close()
		d = start(t, files, nil)
		defer d.close()
		auto.Key = "d"
		check(d.command("c1", "win-1"))
	})
}

func TestTheLinesOverTime(t *testing.T) {
	work(t, nil, func(d *desk) {
		w := d.staff()
		c := d.command("c1", "win-1")
		r := request("a", 4)
		r.Runner = "wsl"
		c.good(wire.KindSubmit, r)
		c.good(wire.KindHold, wire.Hold{ID: "j1"})
		w.beats = []func(){func() { c.good(wire.KindHold, wire.Hold{ID: "j1"}) }}
		w.works["win-1"] = []wire.Work{{ID: "j1", Use: view.Amount{CPU: 800, Mem: 1 << 29}, Parts: []view.Part{{Name: "a"}}}}
		w.silent["linux-1"] = true
		w.pass(3 * time.Minute)
		lines := read[store.Load](t, d.files, store.Minutes)
		if len(lines) < 3 {
			t.Fatalf("%d lines", len(lines))
		}
		for _, l := range lines {
			if l.Time.Second() != 0 {
				t.Errorf("a line begins at %s", l.Time)
			}
		}
		l := lines[len(lines)-1]
		win := l.Machines["win-1"]
		if win.Open != 1 || win.Total.CPU != 16000 || win.Used != (view.Level{CPU: 800, Mem: 1 << 29, Commit: 1 << 29}) || win.Held.CPU != 1000 || win.Most.CPU != 1000 || win.TempC != 50 {
			t.Errorf("win-1 is %+v", win)
		}
		if j := l.Jobs["j1"]; j.Used.CPU != 800 || j.Most.CPU != 800 || len(l.Jobs) != 1 {
			t.Errorf("the job is %+v", j)
		}
		if _, there := l.Machines["linux-1"]; there {
			t.Error("nobody has read linux-1, and it has a row")
		}
		if first := lines[0].Machines["win-1"]; first.Open >= 1 {
			t.Errorf("it was closed at the start: %+v", first)
		}
		if q := read[store.Load](t, d.files, store.Quarters); len(q) != 0 {
			t.Errorf("a quarter of an hour is not over: %v", q)
		}
		d.stop()
		<-d.ended
		if q := read[store.Load](t, d.files, store.Quarters); len(q) != 1 || q[0].Jobs["j1"].Used.CPU != 800 {
			t.Errorf("at the end: %+v", q)
		}
	})
}

func TestOldFilesGoOnceADay(t *testing.T) {
	work(t, nil, func(d *desk) {
		count := func() (n int) { d.files.let(func() { n = d.files.pruned }); return n }
		if count() != 1 {
			t.Errorf("%d times at the start", count())
		}
		time.Sleep(23 * time.Hour)
		if count() != 1 {
			t.Errorf("%d times on the first day", count())
		}
		time.Sleep(2 * time.Hour)
		if count() != 2 {
			t.Errorf("%d times on the second day", count())
		}
	})
}
