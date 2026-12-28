package controller

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/board"
	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/sched"
	"github.com/FireStarsSoft/DevMachinesController/internal/store"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// yesterday is a state with a job of each sort: j1 waits, asked for on linux-1; j2 has a seat on linux-1, asked for on win-1; j3 has
// one on win-1/wsl, asked for on win-1/wsl, with a fixed name of a container.
func yesterday(t *testing.T) *store.Saved {
	t.Helper()
	s, err := sched.New(office().Sched)
	if err != nil {
		t.Fatal(err)
	}
	at := s.Now()
	do := func(ev sched.Event) sched.Result {
		next, res := s.Apply(at, ev)
		if s = next; res.Code != sched.CodeOK {
			t.Fatalf("%T: %s", ev, res.Reason)
		}
		return res
	}
	rounds := func() {
		for range 14 {
			at = at.Add(5 * time.Second)
			for root, machines := range map[string][]string{"win-1": {"win-1", "win-1/wsl"}, "linux-1": {"linux-1"}} {
				r := sched.Report{Machine: root}
				for _, in := range round(machines...).Readings {
					r.Readings = append(r.Readings, sched.Reading{Machine: in.Machine, Boot: in.Boot, Total: sched.Level(in.Total), Used: sched.Level(in.Used), FreeDisk: in.Disk})
				}
				do(r)
			}
		}
	}
	submit := func(from, runner string, mem int64, containers ...string) {
		do(sched.Submit{Key: from + runner, Who: "c-" + from, From: from, Runs: true, Project: "shop", Name: "test", Description: "A test",
			CPU: 1000, Mem: mem * sched.GiB, Runner: runner, Containers: containers})
	}
	rounds()
	submit("linux-1", "lab-1", 1) // nobody has read lab-1
	submit("win-1", "linux-1", 40)
	submit("win-1/wsl", "wsl", 1, "shop-db")
	for id, phase := range map[string]sched.Phase{"j1": sched.PhaseQueued, "j2": sched.PhaseGranted, "j3": sched.PhaseGranted} {
		if j, _ := s.Job(id); j.Phase != phase {
			t.Fatalf("%s is %s: %s", id, j.Phase, j.Why)
		}
	}
	return &store.Saved{Format: store.Format, Program: "0.2.0", Sched: s.Snapshot(), Side: json.RawMessage(`{"format":1,"jobs":{},"allow":null}`)}
}

func TestAReportIsSeenByAReader(t *testing.T) {
	work(t, nil, func(d *desk) {
		a := d.enter(wire.Gate{Role: wire.Agent, Machine: "win-1"}, hello("win-1"))
		w := decode[wire.Welcome](t, a.expect(wire.KindWelcome))
		if w.Proto != wire.Proto || w.Version != "0.2.0" || w.Beat != 30000 || w.Answer != 20000 || w.Round != 5000 || w.Refresh != 5000 {
			t.Errorf("the welcome is %+v", w)
		}
		if want := []wire.Watched{{Name: "win-1", Kind: "windows"}, {Name: "win-1/wsl", Kind: "wsl-vm", Docker: true}}; !slices.Equal(w.Watch, want) {
			t.Errorf("watch %+v, want %+v", w.Watch, want)
		}
		if s := a.expect(wire.KindSeats); string(s.Body) != `{"seats":[]}` { // the agent reports only after it
			t.Errorf("the seats are %s", s.Body)
		}
		r := round("win-1", "win-1/wsl")
		r.Strays = []view.Stray{{Machine: "win-1/wsl", Name: "shop-stack", Containers: 3}}
		if answer := a.ask(wire.KindReport, r); answer.Code != 0 {
			t.Fatal(answer.Reason)
		}

		q := d.owner().queue()
		m := q.Machines[1]
		if m.Name != "win-1/wsl" || m.Total.CPU != 16000 || m.Outside.Mem != 1<<30 || m.Agent != "0.1.0" || m.Refused != "" {
			t.Errorf("the machine is %+v", m)
		}
		if q.Machines[2].Agent != "" || q.Machines[2].Total.CPU != 0 {
			t.Errorf("nobody has read linux-1, but it is %+v", q.Machines[2])
		}
		if len(q.Strays) != 1 || q.Controller.Version != "0.2.0" || q.Controller.Trouble != "" {
			t.Errorf("strays %v, controller %+v", q.Strays, q.Controller)
		}

		a.Close()
		synctest.Wait()
		if m := d.owner().queue().Machines[1]; m.Agent != "" || m.Total.CPU != 16000 {
			t.Errorf("after the agent has gone: %+v", m)
		}
	})
	work(t, nil, func(d *desk) { // the temperature is asked for where it has a limit
		a := d.enter(wire.Gate{Role: wire.Agent, Machine: "lab-1"}, hello("lab-1"))
		if w := decode[wire.Welcome](t, a.expect(wire.KindWelcome)); !slices.Equal(w.Watch, []wire.Watched{{Name: "lab-1", Kind: "linux", Temp: true}}) {
			t.Errorf("watch %+v", w.Watch)
		}
	})
}

// Times of day are shown in the zone of the controller, so everybody hears of it.
func TestTheWelcomeHasTheOffset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := start(t, &folder{}, func(o *Options) { o.Conf.Offset = 7 * 3600 })
		defer d.close()
		for _, g := range []wire.Gate{{Role: wire.Owner}, {Role: wire.View}, {Role: wire.CI, Machine: "win-1"}, {Role: wire.Agent, Machine: "win-1"}} {
			if w := decode[wire.Welcome](t, d.enter(g, hello("win-1")).expect(wire.KindWelcome)); w.Offset != 7*3600 {
				t.Errorf("%s is told the offset %d", g.Role, w.Offset)
			}
		}
	})
}

// An agent of 0.1.0 takes round_ms for the longest time of a reader too, so it never gets less than 5 seconds. A command makes from it
// how long a look can take.
func TestTheWelcomeHasThePace(t *testing.T) {
	for _, c := range []struct{ refresh, agent, command int64 }{{100, 5000, 100}, {1000, 5000, 1000}, {5000, 5000, 5000}, {7000, 7000, 7000}} {
		synctest.Test(t, func(t *testing.T) {
			d := start(t, &folder{}, func(o *Options) { o.Conf.Timing.Refresh = time.Duration(c.refresh) * time.Millisecond })
			defer d.close()
			for _, g := range []wire.Gate{{Role: wire.Owner}, {Role: wire.View}, {Role: wire.CI, Machine: "win-1"}, {Role: wire.Agent, Machine: "win-1"}} {
				round, refresh := c.command, int64(0)
				if g.Role == wire.Agent {
					round, refresh = c.agent, c.refresh
				}
				if w := decode[wire.Welcome](t, d.enter(g, hello("win-1")).expect(wire.KindWelcome)); w.Round != round || w.Refresh != refresh {
					t.Errorf("every %d ms, %s is told round_ms %d and refresh_ms %d, want %d and %d", c.refresh, g.Role, w.Round, w.Refresh, round, refresh)
				}
			}
		})
	}
}

// While the disk works nobody sees what it has not taken yet, and those who only look do not wait for it.
func TestNothingFollowsBeforeItIsStored(t *testing.T) {
	work(t, nil, func(d *desk) {
		a, o := d.agent("linux-1"), d.owner()
		block := make(chan struct{})
		d.files.set(nil, block)
		a.say(wire.KindReport, 1, round("linux-1"))
		synctest.Wait()
		if len(a.lines) != 0 {
			t.Error("the report was answered before it was stored")
		}
		if q := o.queue(); q.Machines[2].Total.CPU != 0 {
			t.Error("the report can be seen before it was stored")
		}
		close(block)
		if answer := decode[wire.Answer](t, a.expect(wire.KindAnswer)); answer.Code != 0 {
			t.Error(answer.Reason)
		}
		if q := o.queue(); q.Machines[2].Total.CPU != 16000 {
			t.Error("the report cannot be seen after it was stored")
		}
	})
}

// The goroutine for the read commands may still work with a state that the loop has replaced.
func TestWhatWasHandedOverStays(t *testing.T) {
	work(t, yesterday(t), func(d *desk) {
		text := func(l *board.Live) string {
			b, _ := json.Marshal(l)
			return string(b)
		}
		same := func(what string, f func()) {
			t.Helper()
			before := d.now.Load().Live
			want := text(before)
			f()
			if got := text(before); got != want {
				t.Errorf("%s changes what was handed over:\n%s\n%s", what, want, got)
			}
			if text(d.now.Load().Live) == want {
				t.Errorf("%s changes nothing", what)
			}
		}
		var a *peer
		same("a new agent", func() { a = d.agent("linux-1") })
		r := round("linux-1")
		r.Works = []wire.Work{{ID: "j2", Parts: []view.Part{{Name: "shop-j2"}}}}
		r.Strays = []view.Stray{{Machine: "linux-1", Name: "maps-db"}, {Machine: "linux-1", Name: "chat"}}
		same("a report", func() { a.call(wire.KindReport, r) })
		same("the next report", func() { a.ask(wire.KindReport, round("linux-1")) })
	})
}

func TestWhatCannotBeStoredHasNotHappened(t *testing.T) {
	work(t, nil, func(d *desk) {
		a, o := d.agent("linux-1"), d.owner()
		d.files.set(errors.New("the disk is full"), nil)
		before := d.now.Load().State
		a.refused(wire.KindReport, round("linux-1"), 69, "cannot store: the disk is full")
		if d.now.Load().State != before {
			t.Error("the state has changed")
		}
		if q := o.queue(); q.Machines[2].Total.CPU != 0 || q.Controller.Trouble != "cannot store: the disk is full" {
			t.Errorf("total %v, trouble %q", q.Machines[2].Total, q.Controller.Trouble)
		}
		time.Sleep(time.Minute)
		if len(d.logs) != 2 || d.logs[1] != "cannot store: the disk is full" { // the first is about the agent
			t.Errorf("the log is %q", d.logs)
		}

		d.files.set(nil, nil)
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if q := o.queue(); q.Controller.Trouble != "" {
			t.Errorf("a round after the disk works again: %q", q.Controller.Trouble)
		}
		if answer := a.ask(wire.KindReport, round("linux-1")); answer.Code != 0 || o.queue().Machines[2].Total.CPU != 16000 {
			t.Errorf("the same report again: %+v", answer)
		}
	})
}

// The part beside the state is stored with it, also when package sched asks for nothing.
func TestAnotherSideIsStored(t *testing.T) {
	work(t, nil, func(d *desk) {
		saves := d.files.count()
		d.on(d.deciding, func() { d.agents(func(map[string]board.Heard) {}) })
		if d.files.count() != saves {
			t.Error("what is not stored was written")
		}
		d.on(d.deciding, func() {
			d.change(func(n *board.Now) sched.Result {
				side := *n.Side
				side.Allow = []board.Allow{{Machine: "lab-1", Project: "shop"}}
				n.Side = &side
				return sched.Result{}
			})
		})
		if d.files.count() != saves+1 || !strings.Contains(string(d.files.last.Side), `"project":"shop"`) {
			t.Errorf("%d more writes, the side is %s", d.files.count()-saves, d.files.last.Side)
		}
	})
}

func TestTheFirstTickAndTheLastSave(t *testing.T) {
	work(t, nil, func(d *desk) {
		if d.files.count() != 1 {
			t.Errorf("%d writes at the start, want 1", d.files.count())
		}
		o := d.owner()
		time.Sleep(time.Minute)
		if made := o.queue().Made; time.Since(made) > 6*time.Second {
			t.Errorf("the overview is %s old: time does not pass", time.Since(made))
		}
		quiet := d.dial() // it has not even said its role
		synctest.Wait()
		saves, at := d.files.count(), time.Now()
		d.stop()
		o.bye(true, "the controller stops")
		quiet.bye(true, "the controller stops")
		if err := <-d.ended; err != nil || time.Since(at) > 5*time.Second {
			t.Errorf("it ended after %s: %v", time.Since(at), err)
		}
		if d.files.count() != saves+1 {
			t.Error("the last state was not stored")
		}
	})
	work(t, nil, func(d *desk) {
		full := errors.New("the disk is full")
		d.files.set(full, nil)
		d.stop()
		if err := <-d.ended; err != full {
			t.Errorf("the last state could not be stored, and Serve says %v", err)
		}
	})
}

func TestGoingOnFromAStoredState(t *testing.T) {
	saved := yesterday(t)
	work(t, saved, func(d *desk) {
		q := d.owner().queue()
		if len(q.Running) != 2 || len(q.Waiting) != 1 || q.Machines[2].Total.CPU != 16000 {
			t.Errorf("%d run, %d wait, total %v", len(q.Running), len(q.Waiting), q.Machines[2].Total)
		}
		if d.files.kept != nil {
			t.Errorf("a copy was made of a state of the same version: %v", d.files.kept)
		}
		a := d.enter(wire.Gate{Role: wire.Agent, Machine: "win-1"}, hello("win-1"))
		a.expect(wire.KindWelcome)
		want := `{"seats":[{"id":"j3","project":"shop","machine":"win-1/wsl","given":{"cpu_milli":1000,"mem_bytes":1073741824},"containers":["shop-db"],"look":true,"name":"test"}]}`
		if s := a.expect(wire.KindSeats); string(s.Body) != want {
			t.Errorf("the seats are %s\nwant %s", s.Body, want)
		}
		a = d.enter(wire.Gate{Role: wire.Agent, Machine: "linux-1"}, hello("linux-1"))
		a.expect(wire.KindWelcome)
		// Without a fixed name there is nothing to look for.
		if s := decode[wire.Seats](t, a.expect(wire.KindSeats)).Seats; len(s) != 1 || s[0].ID != "j2" || s[0].Look {
			t.Errorf("the seats on linux-1 are %+v", s)
		}
	})

	saved.Program = "0.1.0"
	saved.Side = json.RawMessage(`{"format":1,"jobs":{"j3":{"moments":null,"old":["c1"]}},"allow":null}`)
	work(t, saved, func(d *desk) {
		if !slices.Equal(d.files.kept, []string{"0.1.0"}) {
			t.Errorf("copies of the state: %v", d.files.kept)
		}
		a := d.enter(wire.Gate{Role: wire.Agent, Machine: "win-1"}, hello("win-1"))
		a.expect(wire.KindWelcome)
		if s := decode[wire.Seats](t, a.expect(wire.KindSeats)).Seats; len(s) != 1 || s[0].Look || !slices.Equal(s[0].Old, []string{"c1"}) {
			t.Errorf("somebody has looked already, but the seats are %+v", s)
		}
	})

	for part, change := range map[string]func(s *store.Saved){
		"format 3, this program knows 1: start the version that wrote it": func(s *store.Saved) { s.Side = json.RawMessage(`{"format":3,"jobs":[]}`) },
		"format 2":              func(s *store.Saved) { s.Side = json.RawMessage(`{"format":2}`) },
		"damaged or gone: json": func(s *store.Saved) { s.Side = json.RawMessage(`[]`) },
		"stored state":          func(s *store.Saved) { s.Sched = json.RawMessage(`{}`) },
	} {
		bad := *saved
		change(&bad)
		if _, err := New(Options{Conf: office(), Store: &folder{last: &bad}, Now: time.Now}); err == nil || !strings.Contains(err.Error(), part) {
			t.Errorf("%s: %v", part, err)
		}
	}
	if _, err := New(Options{Conf: office(), Store: &folder{fail: store.ErrDamaged}, Now: time.Now}); !errors.Is(err, store.ErrDamaged) {
		t.Errorf("a damaged state: %v", err)
	}
}

// without is the office after the file of one machine was removed.
func without(name string) *conf.Machines {
	m := office()
	i := slices.IndexFunc(m.Sched.Machines, func(c sched.MachineConfig) bool { return c.Name == name })
	m.Sched.Machines, m.Kinds, m.Labels = slices.Delete(m.Sched.Machines, i, i+1), slices.Delete(m.Kinds, i, i+1), slices.Delete(m.Labels, i, i+1)
	m.Sched.Runners = slices.DeleteFunc(m.Sched.Runners, func(r sched.RunnerConfig) bool { return r.Machine == name })
	return m
}

// The files of the machines can be others after a restart. A new machine changes nothing for the rest, wherever it stands among them,
// and one without a seat can go. One with a seat cannot: its job would be running where nobody looks.
func TestOtherMachinesAfterARestart(t *testing.T) {
	more := office()
	more.Sched.Machines = slices.Insert(more.Sched.Machines, 2, sched.MachineConfig{Name: "linux-2", Reserve: sched.Level{CPU: 2000, Mem: 2 * sched.GiB}})
	more.Kinds, more.Labels = slices.Insert(more.Kinds, 2, view.KindLinux), slices.Insert(more.Labels, 2, conf.Label{ID: "m5"})
	more.Sched.Runners = slices.Insert(more.Sched.Runners, 0, sched.RunnerConfig{Name: "linux-2", Machine: "linux-2", Labels: []string{"linux"}, SSH: "linux-2"})
	for name, c := range map[string]*conf.Machines{"one more": more, "without lab-1": without("lab-1")} {
		synctest.Test(t, func(t *testing.T) {
			d := start(t, &folder{last: yesterday(t)}, func(o *Options) { o.Conf = c })
			defer d.close()
			for id, machine := range map[string]string{"j2": "linux-1", "j3": "win-1/wsl"} {
				if j := d.job(id); j.Phase != "granted" || j.Machine != machine {
					t.Errorf("%s: %s is %s on %q", name, id, j.Phase, j.Machine)
				}
			}
			d.phase("j1", "queued") // for lab-1 only: it waits until somebody cancels it, or the machine is back
			for _, m := range d.owner().queue().Machines {
				if known := m.Total.CPU > 0; known != (m.Name != "lab-1" && m.Name != "linux-2") {
					t.Errorf("%s: %s has the size %+v", name, m.Name, m.Total)
				}
			}
		})
	}
	for _, fresh := range []bool{false, true} { // --new-state is for a damaged state, and this one is whole
		_, err := New(Options{Conf: without("linux-1"), Store: &folder{last: yesterday(t)}, Now: time.Now, NewState: fresh})
		if err == nil || err.Error() != "j2 has a seat on linux-1, which is not configured any more" {
			t.Errorf("a machine with a seat is gone: %v", err)
		}
	}
}

// The README tells people what is left of a machine that was away, so that they take back first what must not count again.
func TestAMachineThatComesBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		files := &folder{}
		with := func(change func(o *Options), do func(d *desk)) {
			d := start(t, files, change)
			defer d.close()
			do(d)
		}
		lab := func(d *desk) (paused bool, allowed int) {
			return d.owner().queue().Machines[3].Paused, len(d.side().Allow)
		}
		with(exclusive, func(d *desk) {
			o := d.owner()
			o.good(wire.KindPause, wire.Pause{Machine: "lab-1", Paused: true})
			o.good(wire.KindAllow, wire.Allow{Machine: "lab-1", Project: "shop"})
			if paused, allowed := lab(d); !paused || allowed != 1 {
				t.Fatalf("paused %v, %d allowed", paused, allowed)
			}
		})
		with(func(o *Options) { o.Conf = without("lab-1") }, func(d *desk) {
			d.owner().good(wire.KindPause, wire.Pause{Machine: "win-1", Paused: true}) // something is stored without it
		})
		with(exclusive, func(d *desk) {
			if paused, allowed := lab(d); paused || allowed != 1 {
				t.Errorf("it is back: paused %v, %d allowed", paused, allowed)
			}
		})
	})
}
