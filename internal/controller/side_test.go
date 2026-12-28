package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/board"
	"github.com/FireStarsSoft/DevMachinesController/internal/store"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// side is the part beside the state as it is stored.
func (d *desk) side() (s board.Side) {
	d.Helper()
	d.files.mu.Lock()
	defer d.files.mu.Unlock()
	if err := json.Unmarshal(d.files.last.Side, &s); err != nil {
		d.Fatal(err)
	}
	return s
}

func fixed(key string) wire.Submit {
	r := request(key, 1)
	r.Containers = []string{"shop-db"}
	return r
}

// The work may start only when it is stored which containers were there before.
func TestASeatWithAFixedName(t *testing.T) {
	work(t, nil, func(d *desk) {
		w := d.staff()
		c, agent := d.command("c1", "win-1"), w.agents["linux-1"]
		agent.hears(wire.KindSeats)
		if a := c.good(wire.KindSubmit, fixed("a")); a.Seat != nil || a.Job.Phase != "granted" {
			t.Fatalf("nobody has looked yet: %+v", a)
		}
		if s := agent.hears(wire.KindSeats); len(s) != 1 || !strings.Contains(s[0], `"look":true`) {
			t.Errorf("the agent hears %s", s)
		}
		w.pass(5 * time.Second)
		if a := c.good(wire.KindWait, wire.Wait{ID: "j1", Runs: true}); a.Seat != nil {
			t.Error("a seat before the look")
		}
		agent.good(wire.KindSeen, wire.Seen{ID: "j1", Containers: []string{"old-1"}})
		if old := d.side().Jobs["j1"].Old; !reflect.DeepEqual(old, []string{"old-1"}) {
			t.Errorf("stored as old: %q", old)
		}
		if s := agent.hears(wire.KindSeats); len(s) != 1 || strings.Contains(s[0], `"look"`) || !strings.Contains(s[0], `"old":["old-1"]`) {
			t.Errorf("the agent hears %s", s)
		}
		if s := c.hears(wire.KindSeat); len(s) != 1 || parse[wire.Granted](t, s[0]).Seat.ID != "j1" {
			t.Errorf("the command hears %s", s)
		}
		agent.good(wire.KindSeen, wire.Seen{ID: "j1", Containers: []string{"its-own"}}) // the first one counts
		if old := d.side().Jobs["j1"].Old; !reflect.DeepEqual(old, []string{"old-1"}) {
			t.Errorf("after a second look: %q", old)
		}

		// Nobody looks: after 10 seconds it starts all the same, and the question stays.
		c.good(wire.KindSubmit, fixed("b"))
		agent.hears(wire.KindSeats)
		w.pass(5 * time.Second)
		if s := c.hears(wire.KindSeat); len(s) != 0 {
			t.Errorf("after 5 seconds: %s", s)
		}
		w.pass(10 * time.Second)
		if s := c.hears(wire.KindSeat); len(s) != 1 {
			t.Errorf("after 15 seconds: %s", s)
		}
		if s := d.seats("linux-1"); len(s) != 2 || !s[1].Look {
			t.Errorf("the agent is still asked: %+v", s)
		}
		agent.good(wire.KindSeen, wire.Seen{ID: "j2", Containers: []string{}})
		if old := d.side().Jobs["j2"].Old; old == nil || len(old) != 0 {
			t.Errorf("there was none: %#v", old)
		}

		agent.refused(wire.KindSeen, wire.Seen{ID: "j2"}, 2, "[] when there is none")
		agent.refused(wire.KindSeen, wire.Seen{ID: "j9", Containers: []string{}}, 4, "there is no seat j9")
		w.agents["win-1"].refused(wire.KindSeen, wire.Seen{ID: "j2", Containers: []string{}}, 3, "speaks only for win-1")
	})
}

// The time for the look is two rounds: agents that seldom report have to have the chance.
func TestTheLookTakesTwoRounds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := start(t, &folder{}, func(o *Options) { o.Conf.Timing.Refresh = 20 * time.Second })
		defer d.close()
		w := d.staff()
		c := d.command("c1", "win-1")
		if a := c.good(wire.KindSubmit, fixed("a")); a.Seat != nil || a.Job.Phase != "granted" {
			t.Fatalf("nobody has looked yet: %+v", a)
		}
		w.pass(35 * time.Second)
		if s := c.hears(wire.KindSeat); len(s) != 0 {
			t.Errorf("after 35 seconds: %s", s)
		}
		w.pass(10 * time.Second)
		if s := c.hears(wire.KindSeat); len(s) != 1 {
			t.Errorf("after 45 seconds: %s", s)
		}
	})
}

// What the answer says is not said a second time, and a seat that was given back while nobody had looked is none.
func TestASeatIsToldOnce(t *testing.T) {
	work(t, nil, func(d *desk) {
		w := d.staff()
		c := d.command("c1", "win-1")
		time.Sleep(time.Second) // away from the Ticks
		c.good(wire.KindSubmit, fixed("a"))
		time.Sleep(10*time.Second + time.Millisecond)
		if a := c.good(wire.KindWait, wire.Wait{ID: "j1", Runs: true}); a.Seat == nil {
			t.Errorf("after 10 seconds: %+v", a)
		}
		if s := c.hears(wire.KindSeat); len(s) != 0 {
			t.Errorf("beside the answer it hears %s", s)
		}

		lease := fixed("b")
		lease.Runs = false
		c.good(wire.KindSubmit, lease)
		d.owner().good(wire.KindRelease, wire.One{ID: "j2"})
		w.silent["linux-1"] = true // so it does not end
		w.pass(20 * time.Second)
		if s := c.hears(wire.KindSeat); len(s) != 0 {
			t.Errorf("of a seat that was given back it hears %s", s)
		}
	})
}

// The controller dies after it gave the seat and before it knows what was there. The next one asks again and tells nobody before.
func TestARestartBeforeTheLook(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		files := &folder{}
		d := start(t, files, nil)
		w := d.staff()
		if a := d.command("c1", "win-1").good(wire.KindSubmit, fixed("a")); a.Seat != nil {
			t.Fatal("a seat before the look")
		}
		_ = w
		files.set(errors.New("gone"), nil) // it writes nothing more
		d.close()
		files.set(nil, nil)

		d = start(t, files, nil)
		defer d.close()
		c, agent := d.command("c1", "win-1"), d.enter(wire.Gate{Role: wire.Agent, Machine: "linux-1"}, hello("linux-1"))
		agent.expect(wire.KindWelcome)
		if s := string(agent.expect(wire.KindSeats).Body); !strings.Contains(s, `"id":"j1"`) || !strings.Contains(s, `"look":true`) {
			t.Errorf("the seats after the restart: %s", s)
		}
		if a := c.good(wire.KindSubmit, fixed("a")); a.Job.ID != "j1" || a.Job.Phase != "granted" || a.Seat != nil {
			t.Errorf("the same request: %+v", a)
		}
		agent.good(wire.KindSeen, wire.Seen{ID: "j1", Containers: []string{}})
		if len(c.hears(wire.KindSeat)) != 1 {
			t.Error("it was not told after the look")
		}
	})
}

func TestLimitsAndKills(t *testing.T) {
	work(t, nil, func(d *desk) {
		w := d.staff()
		c, agent := d.command("c1", "win-1"), w.agents["linux-1"]
		c.good(wire.KindSubmit, request("a", 1))
		c.good(wire.KindHold, wire.Hold{ID: "j1"})
		none, set := wire.Limited{ID: "j1", Container: "1f", Name: "shop-j1", Error: "it uses more already"}, wire.Limited{ID: "j1", Container: "1f", Name: "shop-j1", Limit: view.Amount{Mem: 1 << 30}}
		for _, l := range []wire.Limited{none, none, set, set} { // each is said twice, as after a connection was cut
			agent.good(wire.KindLimited, l)
		}
		if l := d.side().Jobs["j1"].Limits; len(l) != 2 || l[0].Error == "" || l[1].Limit.Mem != 1<<30 {
			t.Errorf("stored: %+v", l)
		}
		agent.refused(wire.KindLimited, wire.Limited{ID: "j1"}, 2, "the container is missing")
		agent.refused(wire.KindLimited, wire.Limited{ID: "j9", Container: "1f"}, 4, "no seat")

		see := func(want int64, parts ...view.Part) {
			t.Helper()
			r := round("linux-1")
			r.Works = []wire.Work{{ID: "j1", Use: view.Amount{Mem: 1 << 30}, Parts: parts}}
			agent.good(wire.KindReport, r)
			if got := d.side().Jobs["j1"].OOM; got != want {
				t.Errorf("killed %d times, want %d", got, want)
			}
		}
		part := func(name string, kills int64) view.Part { return view.Part{Kind: "container", Name: name, OOM: kills} }
		see(0, part("a", 0))
		see(2, part("a", 2))
		see(2, part("a", 2))
		see(3, part("a", 2), part("b", 1))
		see(3, part("b", 1))
		see(3, part("a", 2), part("b", 1)) // one round could not see it
		see(4, part("a", 1), part("b", 1)) // it was made again
		if j := d.job("j1"); j.OOM != 4 {
			t.Errorf("the job says %d", j.OOM)
		}

		// After a restart the numbers of the containers are not new.
		files := d.files
		d.stop()
		<-d.ended
		again := start(t, files, nil)
		defer again.close()
		agent = again.agent("linux-1")
		d = again
		see(4, part("a", 1), part("b", 1))
		see(5, part("a", 2), part("b", 1))
	})
}

// A report whose kills could not be stored has not happened, so they are counted by the next one.
func TestKillsThatCouldNotBeStored(t *testing.T) {
	work(t, nil, func(d *desk) {
		w := d.staff()
		c := d.command("c1", "win-1")
		c.good(wire.KindSubmit, request("a", 1))
		c.good(wire.KindHold, wire.Hold{ID: "j1"})
		r := round("linux-1")
		r.Works = []wire.Work{{ID: "j1", Parts: []view.Part{{Name: "a", OOM: 0}}}}
		w.agents["linux-1"].good(wire.KindReport, r)
		r.Works = []wire.Work{{ID: "j1", Parts: []view.Part{{Name: "a", OOM: 1}}}}
		d.files.set(errors.New("no"), nil)
		w.agents["linux-1"].refused(wire.KindReport, r, 69, "cannot store")
		d.files.set(nil, nil)
		w.agents["linux-1"].good(wire.KindReport, r)
		if got := d.side().Jobs["j1"].OOM; got != 1 {
			t.Errorf("killed %d times, want 1", got)
		}
	})
}

// exclusive makes lab-1 a machine that only some may use.
func exclusive(o *Options) {
	r := &o.Conf.Sched.Runners[3]
	r.Labels, r.Exclusive, r.Allow = []string{"linux", "gpu"}, "gpu", []string{"maps"}
}

func TestAllow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		files := &folder{}
		d := start(t, files, exclusive)
		w, o, c := d.staff(), d.owner(), d.command("c1", "win-1")
		ask := func(key string) wire.Submit {
			r := request(key, 60)
			r.Runner, r.Need = "", []string{"gpu"}
			return r
		}
		c.refused(wire.KindSubmit, ask("a"), 3, "shop is not approved for it")
		until := time.Now().Add(time.Hour + time.Second) // not at a Tick
		o.good(wire.KindAllow, wire.Allow{Machine: "lab-1", Project: "shop", Until: until})
		if a := c.good(wire.KindSubmit, ask("a")); a.Seat == nil {
			t.Fatalf("it is allowed now: %+v", a)
		}
		c.good(wire.KindHold, wire.Hold{ID: "j1"})
		c.good(wire.KindSubmit, ask("b"))
		// It outlives a restart.
		d.stop()
		<-d.ended
		d = start(t, files, exclusive)
		defer d.close()
		w = d.staff()
		c = d.command("c1", "win-1")
		c.good(wire.KindHold, wire.Hold{ID: "j1"})
		if a := c.good(wire.KindSubmit, ask("b")); a.Job.ID != "j2" || a.Job.Phase != "queued" || a.Job.Choices[3].Never {
			t.Errorf("after the restart: %s, %+v", a.Job.Phase, a.Job.Choices)
		}
		w.beats = []func(){
			func() { c.good(wire.KindHold, wire.Hold{ID: "j1"}) },
			func() { c.good(wire.KindWait, wire.Wait{ID: "j2", Runs: true}) },
		}

		// The time is over while the seat is about to be free: nobody gets it by an approval of yesterday.
		w.pass(time.Until(until) - 10*time.Second)
		c.good(wire.KindDone, wire.Done{ID: "j1"})
		w.round() // the seat is free after the second report without work
		time.Sleep(time.Until(until) + time.Second)
		c.good(wire.KindWait, wire.Wait{ID: "j2", Runs: true})
		w.agents["lab-1"].good(wire.KindReport, round("lab-1"))
		if j := d.job("j1"); j.Phase != "ended" {
			t.Errorf("the seat is not free: %s", j.Phase)
		}
		if j := d.job("j2"); j.Phase != "queued" || !j.Choices[3].Never || !strings.Contains(j.Choices[3].Blocks[0].Why, "not approved") {
			t.Errorf("after its end: %s, %+v", j.Phase, j.Choices)
		}
		o = d.owner()
		if a := d.side().Allow; len(a) != 0 {
			t.Errorf("still stored: %+v", a)
		}

		o.good(wire.KindAllow, wire.Allow{Machine: "lab-1", Project: "shop"})
		d.phase("j2", "granted")
		o.good(wire.KindAllow, wire.Allow{Machine: "lab-1", Project: "shop", Until: time.Now().Add(-time.Second)}) // no longer
		d.phase("j2", "granted")                                                                                   // nothing is cut off
		if len(c.hears(wire.KindSeat)) != 1 {
			t.Error("the command was not told that it is allowed again")
		}
		c.refused(wire.KindSubmit, ask("c"), 3, "not approved")
		o.good(wire.KindAllow, wire.Allow{Machine: "lab-1", Project: "maps"}) // it is so already

		o.refused(wire.KindAllow, wire.Allow{Machine: "lab-1", Project: "maps", Until: until}, 2, "machines.toml")
		o.refused(wire.KindAllow, wire.Allow{Machine: "win-9", Project: "shop"}, 2, "not configured")
		o.refused(wire.KindAllow, wire.Allow{Machine: "linux-1", Project: "shop"}, 2, "no exclusive runner")
		o.refused(wire.KindAllow, wire.Allow{Machine: "lab-1"}, 2, "which project")

		var texts []string
		for _, e := range read[store.Event](t, files, store.Events) {
			if e.What == "allow" {
				texts = append(texts, e.Project+" "+e.Text+" "+e.Role)
			}
		}
		if len(texts) != 5 || !strings.Contains(texts[0], "shop until 2000-") || texts[1] != "shop its time is over " || texts[3] != "shop no longer owner" {
			t.Errorf("the events are %q", texts)
		}
	})
}

// The answer names the files that have the runners of the machine.
func TestAllowNamesTheFile(t *testing.T) {
	for want, files := range map[string]map[string]string{
		"maps is allowed in machines.toml: ":                         nil,
		"maps is allowed in machines.d/lab-1.toml: ":                 {"lab-1": "machines.d/lab-1.toml", "second": "machines.d/lab-1.toml", "wsl": "machines.d/a.toml"},
		"maps is allowed in machines.toml and machines.d/gpu.toml: ": {"second": "machines.d/gpu.toml"},
	} {
		synctest.Test(t, func(t *testing.T) {
			d := start(t, &folder{}, func(o *Options) {
				exclusive(o)
				second := o.Conf.Sched.Runners[3]
				second.Name = "second"
				o.Conf.Sched.Runners = append(o.Conf.Sched.Runners, second)
				o.Conf.Files = files
			})
			defer d.close()
			d.owner().refused(wire.KindAllow, wire.Allow{Machine: "lab-1", Project: "maps", Until: time.Now().Add(time.Hour)}, 2, want)
		})
	}
}

func TestPause(t *testing.T) {
	work(t, nil, func(d *desk) {
		w, o, c := d.staff(), d.owner(), d.command("c1", "win-1")
		r := request("a", 1)
		r.Runner = "wsl"
		c.good(wire.KindSubmit, r)
		c.good(wire.KindHold, wire.Hold{ID: "j1"})
		if a := o.good(wire.KindPause, wire.Pause{Machine: "win-1", Paused: true, For: 600}); len(a.Left) != 1 || a.Left[0].ID != "j1" {
			t.Errorf("left there: %+v", a.Left)
		}
		r.Key = "b"
		if a := c.good(wire.KindSubmit, r); a.Seat != nil {
			t.Error("a paused machine takes a job")
		}
		if m := o.queue().Machines[0]; !m.Paused || time.Until(m.PausedUntil).Round(time.Minute) != 10*time.Minute {
			t.Errorf("the machine is %+v", m)
		}
		w.pass(11 * time.Minute)
		o = d.owner()
		if o.queue().Machines[0].Paused {
			t.Error("the pause does not end")
		}
		o.good(wire.KindPause, wire.Pause{Machine: "win-1", Paused: true})
		o.good(wire.KindPause, wire.Pause{Machine: "win-1"})
		if o.queue().Machines[0].Paused {
			t.Error("it is not open again")
		}
		o.refused(wire.KindPause, wire.Pause{Machine: "win-9", Paused: true}, 2, "win-9")
		o.refused(wire.KindPause, wire.Pause{Machine: "win-1", Paused: true, For: -1}, 2, "makes no sense")
		o.refused(wire.KindPause, wire.Pause{Machine: "win-1", Paused: true, For: 1 << 62}, 2, "makes no sense")
		o.refused(wire.KindPause, wire.Pause{Machine: "win-1", For: 5}, 2, "takes no time")

		var got []string
		for _, e := range read[store.Event](t, d.files, store.Events) {
			if e.Role == "owner" && e.Job == "" {
				got = append(got, e.What+" "+e.Machine+" "+e.From+" "+e.Text)
			}
		}
		if want := []string{"pause win-1 win-1 for 10 min", "pause win-1 win-1 ", "resume win-1 win-1 "}; !reflect.DeepEqual(got, want) {
			t.Errorf("the events are %q, want %q", got, want)
		}
	})
}

// What the owner did is written before the answer.
func TestTheEventComesBeforeTheAnswer(t *testing.T) {
	work(t, nil, func(d *desk) {
		d.staff()
		d.command("c1", "win-1").good(wire.KindSubmit, request("a", 1))
		o := d.owner()
		d.files.mu.Lock()
		d.files.dies, d.files.after, d.files.dead = d.files.calls+2, false, make(chan struct{}) // the state is stored, then comes the event
		d.files.mu.Unlock()
		o.say(wire.KindDrop, 1, wire.One{ID: "j1"})
		synctest.Wait()
		if len(o.lines) != 0 {
			t.Error("the drop was answered before its event was written")
		}
		if len(seatsIn(t, d.files)) != 0 {
			t.Error("the drop is not stored")
		}
		close(d.files.dead)
	})
}

// An agent says nothing of a job on another machine, also not that something of it was killed.
func TestKillsOfAnotherMachine(t *testing.T) {
	work(t, nil, func(d *desk) {
		w := d.staff()
		c := d.command("c1", "win-1")
		c.good(wire.KindSubmit, request("a", 1))
		c.good(wire.KindHold, wire.Hold{ID: "j1"})
		killed := func(machine string) int64 {
			r := round(machine)
			r.Works = []wire.Work{{ID: "j1", Parts: []view.Part{{Name: "x", OOM: 7}}}}
			w.agents[machine].good(wire.KindReport, r)
			return d.job("j1").OOM
		}
		if n := killed("lab-1"); n != 0 {
			t.Errorf("%d by the word of lab-1", n)
		}
		if n := killed("linux-1"); n != 7 {
			t.Errorf("%d by the word of its own agent", n)
		}
	})
}

// While a machine inside is a twin of another one, the rest of the report is used: a job on the machine around it ends, also when
// the agent has connected again meanwhile, and what is seen there is new.
func TestAReportThatIsUsedInPart(t *testing.T) {
	work(t, nil, func(d *desk) {
		w := d.staff()
		c := d.command("c1", "win-1")
		r := request("a", 1)
		r.Runner = "win-1"
		c.good(wire.KindSubmit, r)
		c.good(wire.KindHold, wire.Hold{ID: "j1"})
		w.agents["win-1"] = d.agent("win-1")
		both := func(works []wire.Work, strays ...view.Stray) wire.Answer {
			l, x := round("linux-1"), round("win-1", "win-1/wsl")
			l.Readings[0].Docker, x.Readings[1].Docker = "same", "same"
			x.Works, x.Strays = works, append(x.Strays, strays...)
			w.agents["linux-1"].call(wire.KindReport, l)
			return w.agents["win-1"].call(wire.KindReport, x)
		}
		works := []wire.Work{{ID: "j1", Use: view.Amount{CPU: 500}, Parts: []view.Part{{Kind: "unit", Name: "u1", OOM: 1}}}}
		both(works)
		a := both(works, view.Stray{Machine: "win-1", Name: "s1"}, view.Stray{Machine: "win-1/wsl", Name: "s2"})
		if a.Code != 2 {
			t.Fatalf("nobody noticed the twin: %+v", a)
		}
		if j := d.job("j1"); len(j.Parts) != 1 || j.OOM != 1 {
			t.Errorf("what is seen of the job: %+v, %d killed", j.Parts, j.OOM)
		}
		q := d.owner().queue()
		if len(q.Strays) != 1 || q.Strays[0].Name != "s1" {
			t.Errorf("what belongs to no job: %+v", q.Strays)
		}
		contains(t, q.Machines[0].Agent+fmt.Sprintf("%+v", q.Machines[1].Closed), "duplicate")
		c.good(wire.KindDone, wire.Done{ID: "j1", Exit: exit(0)})
		for range 6 {
			time.Sleep(5 * time.Second)
			both([]wire.Work{})
		}
		d.phase("j1", "finished")
	})
}

// Each step is noted once, however long it lasts and however many there are.
func TestStepsAreNotedOnce(t *testing.T) {
	work(t, nil, func(d *desk) {
		w := d.staff()
		c := d.command("c1", "win-1")
		c.good(wire.KindSubmit, request("a", 1))
		beat := func() {
			c.good(wire.KindHold, wire.Hold{ID: "j1"})
			for i := range 25 {
				c.good(wire.KindHold, wire.Hold{ID: "j1", Step: fmt.Sprint("s", i)})
			}
		}
		beat()
		w.beats = []func(){beat}
		w.pass(5 * time.Minute)
		count := func() map[string]int {
			n := map[string]int{}
			for _, e := range read[store.Event](t, d.files, store.Events) {
				n[e.What]++
			}
			return n
		}
		if n := count(); n["step"] != 25 || n["step-ended"] != 0 {
			t.Errorf("25 began, and the history has %v", n)
		}
		for i := range 24 {
			c.good(wire.KindDone, wire.Done{ID: "j1", Step: fmt.Sprint("s", i)})
			c.good(wire.KindDone, wire.Done{ID: "j1", Step: fmt.Sprint("s", i)}) // sent again
		}
		w.beats = nil
		w.pass(time.Minute)
		if n := count(); n["step"] != 25 || n["step-ended"] != 24 {
			t.Errorf("24 ended, and the history has %v", n)
		}
	})
}
