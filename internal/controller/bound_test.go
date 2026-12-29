package controller

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"unicode/utf8"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// kept is how much of an agent's words there is: in memory only, and in the state as it was stored last.
func (d *desk) kept() (memory, stored int) {
	d.Helper()
	synctest.Wait()
	n := d.now.Load()
	live, err := json.Marshal(n.Live)
	if err != nil {
		d.Fatal(err)
	}
	memory = len(live)
	for _, of := range d.oom {
		for name := range of {
			memory += len(name) + 8
		}
	}
	for k := range d.conns {
		for m := range k.off {
			memory += len(m)
		}
	}
	for _, m := range n.State.Machines() {
		memory += len(m.Why)
	}
	return memory, len(n.State.Snapshot()) + len(d.files.last.Side)
}

// seated is an agent with a job that works on its machine.
func (d *desk) seated() (agent *peer) {
	w := d.staff()
	c := d.command("c1", "win-1")
	c.good(wire.KindSubmit, request("a", 1))
	c.good(wire.KindHold, wire.Hold{ID: "j1"})
	return w.agents["linux-1"]
}

func withParts(parts ...view.Part) wire.Report {
	r := round("linux-1")
	r.Works = []wire.Work{{ID: "j1", Use: view.Amount{Mem: 1 << 30}, Parts: parts}}
	return r
}

// Whatever an agent puts where a text or a list is kept, little of it stays. Each line here is about as long as one can be.
func TestWhatIsKeptOfAnAgentIsSmall(t *testing.T) {
	long := strings.Repeat("x", 230_000)
	change := func(f func(r *wire.Report)) wire.Report {
		r := withParts(view.Part{Kind: "unit", Name: "one"})
		f(&r)
		return r
	}
	many := func(n int, f func(i int)) {
		for i := range n {
			f(i)
		}
	}
	for name, c := range map[string]struct {
		body any
		ok   bool
		says string // in the answer when it is refused
	}{
		"boot":            {change(func(r *wire.Report) { r.Readings[0].Boot = long }), false, "the identity of linux-1 has more than 128 bytes"},
		"docker":          {change(func(r *wire.Report) { r.Readings[0].Docker = long }), false, "the identity of linux-1 has more than 128 bytes"},
		"machine":         {change(func(r *wire.Report) { r.Readings[0].Machine = long }), false, "is not configured"},
		"one that is off": {change(func(r *wire.Report) { r.NotRunning = []string{long} }), false, "is not configured"},
		"many that are off": {change(func(r *wire.Report) {
			many(20_000, func(i int) { r.NotRunning = append(r.NotRunning, fmt.Sprint("m", i)) })
		}), false, "more machines than there are"},
		"many readings": {change(func(r *wire.Report) { many(1000, func(int) { r.Readings = append(r.Readings, r.Readings[0]) }) }), false, "more machines than there are"},
		"many troubles": {change(func(r *wire.Report) {
			many(2000, func(i int) { r.Troubles = append(r.Troubles, wire.Trouble{Machine: fmt.Sprint("m", i), Reason: "x"}) })
		}), false, "more machines than there are"},
		"many jobs": {change(func(r *wire.Report) {
			many(1000, func(i int) { r.Works = append(r.Works, wire.Work{ID: fmt.Sprint("j", i+2)}) })
		}), false, "more than 1000 jobs"},
		"one job twice":     {change(func(r *wire.Report) { r.Works = append(r.Works, r.Works[0]) }), false, "names the job j1 twice"},
		"trouble":           {change(func(r *wire.Report) { r.Troubles = []wire.Trouble{{Machine: "linux-1", Reason: long}} }), true, ""},
		"why it is refused": {change(func(r *wire.Report) { r.Works[0].ID, r.Works[0].Use.CPU = long, -1 }), false, "below zero"},
		"kind of a part":    {withParts(view.Part{Kind: long, Name: "a", OOM: 1}), true, ""},
		"name of a part":    {withParts(view.Part{Kind: "unit", Name: long, OOM: 1}), true, ""},
		"limit of a part":   {withParts(view.Part{Kind: "unit", Name: "a", LimitBy: long}), true, ""},
		"many parts": {change(func(r *wire.Report) {
			many(3500, func(i int) { r.Works[0].Parts = append(r.Works[0].Parts, view.Part{Name: fmt.Sprint(i)}) })
		}), true, ""},
		"name of a stray": {change(func(r *wire.Report) { r.Strays = []view.Stray{{Machine: "linux-1", Name: long}} }), true, ""},
		"job of a stray":  {change(func(r *wire.Report) { r.Strays = []view.Stray{{Machine: "linux-1", Name: "a", Job: long}} }), true, ""},
		"many strays": {change(func(r *wire.Report) {
			many(2800, func(i int) { r.Strays = append(r.Strays, view.Stray{Machine: "linux-1", Name: "a"}) })
		}), true, ""},
		"host": {change(func(r *wire.Report) {
			r.Computer = &wire.Computer{Host: long[:110_000], Addresses: []string{long[:110_000]}}
		}), true, ""},
		"container":        {wire.Limited{ID: "j1", Container: long}, true, ""},
		"its name":         {wire.Limited{ID: "j1", Container: "1f", Name: long}, true, ""},
		"why it has none":  {wire.Limited{ID: "j1", Container: "1f", Error: long}, true, ""},
		"an old container": {wire.Seen{ID: "j1", Containers: []string{long}}, false, "at most 1000 containers can be named, each with an ID of at most 128 bytes"},
		"many old ones": {func() wire.Seen {
			s := wire.Seen{ID: "j1"}
			many(20_000, func(i int) { s.Containers = append(s.Containers, fmt.Sprint(i)) })
			return s
		}(), false, "at most 1000 containers can be named"},
	} {
		t.Run(name, func(t *testing.T) {
			work(t, nil, func(d *desk) {
				agent := d.seated()
				agent.good(wire.KindReport, withParts(view.Part{Kind: "unit", Name: "one"}))
				memory, stored := d.kept()
				kind := wire.KindReport
				switch c.body.(type) {
				case wire.Seen:
					kind = wire.KindSeen
				case wire.Limited:
					kind = wire.KindLimited
				}
				a := agent.call(kind, c.body)
				if (a.Code == 0) != c.ok || !strings.Contains(a.Reason, c.says) {
					t.Errorf("the answer is %d %.200q", a.Code, a.Reason)
				}
				// The list with 1,000 parts has about 100 bytes for each, and in the state only its names.
				memoryNow, storedNow := d.kept()
				if memoryNow-memory > 110_000 || storedNow-stored > 11_000 {
					t.Errorf("%d bytes more in memory, %d in the state", memoryNow-memory, storedNow-stored)
				}
			})
		})
	}
}

// As many lines about limits as an agent likes, each as long as it likes, stay a small part of the state. What is said again is still the
// same, and two containers whose names differ only at the end are two.
func TestLimitsWithLongTexts(t *testing.T) {
	work(t, nil, func(d *desk) {
		agent := d.seated()
		_, before := d.kept()
		for n := range 150 {
			agent.good(wire.KindLimited, wire.Limited{ID: "j1", Container: fmt.Sprint(strings.Repeat("c", 3000), n), Name: strings.Repeat("n", 3000), Error: strings.Repeat("é", 30_000)})
		}
		_, after := d.kept()
		if l := d.side().Jobs["j1"].Limits; len(l) != mostLimits || after-before > mostLimits*(2*mostName+mostText+200) {
			t.Errorf("%d limits, %d bytes", len(l), after-before)
		} else if !utf8.ValidString(l[0].Error) || strings.ContainsRune(l[0].Error, utf8.RuneError) || !strings.HasSuffix(l[0].Error, "é...") {
			t.Errorf("the reason ends with %q", l[0].Error[len(l[0].Error)-10:])
		}

		name := strings.Repeat("n", 200)
		one := wire.Limited{ID: "j1", Container: name + "1", Name: name + "1", Limit: view.Amount{Mem: 1 << 30}}
		other := wire.Limited{ID: "j1", Container: name + "2", Name: name + "2", Error: "it uses more already"}
		for _, l := range []wire.Limited{one, other} {
			agent.good(wire.KindLimited, l)
			saves := d.files.count()
			agent.good(wire.KindLimited, l)
			if d.files.count() != saves {
				t.Error("what was said again was stored again")
			}
		}
		l := d.side().Jobs["j1"].Limits
		if a, b := l[len(l)-2], l[len(l)-1]; a.Container == b.Container || a.Name == b.Name || !strings.HasPrefix(a.Name, name[:100]) {
			t.Errorf("two containers became %q and %q", a.Name, b.Name)
		}
		limit := &view.Amount{Mem: 1 << 30}
		agent.good(wire.KindReport, withParts(view.Part{Name: name + "1", Limit: limit}, view.Part{Name: name + "2", Limit: limit}))
		if p := d.job("j1").Parts; len(p) != 2 || p[0].LimitBy != "dmc" || p[1].LimitBy != "job" {
			t.Errorf("who has set the limits: %+v", p)
		}
	})
}

// The names of containers that come and go are remembered only when one was killed, and then not for ever. Up to the bound the sum is right.
func TestKillsOfManyNames(t *testing.T) {
	work(t, nil, func(d *desk) {
		agent := d.seated()
		see := func(want int64, from, to int, kills int64, name string) {
			t.Helper()
			var parts []view.Part
			for i := range to - from {
				parts = append(parts, view.Part{Name: fmt.Sprint(name, from+i), OOM: kills})
			}
			agent.good(wire.KindReport, withParts(parts...))
			if got := d.job("j1").OOM; got != want {
				t.Errorf("%s%d to %d: killed %d times, want %d", name, from, to, got, want)
			}
		}
		for n := range 30 {
			see(0, n*900, (n+1)*900, 0, "p")
		}
		if n := len(d.oom["j1"]); n != 0 {
			t.Errorf("%d names of containers that were never killed", n)
		}

		long := strings.Repeat("n", 200) // the names differ behind what is kept of them
		see(500, 0, 500, 1, long)
		see(1000, 500, 1000, 1, long)
		see(1000, 0, 500, 1, long) // seen before, and not in the last report
		see(1500, 0, 500, 2, long)
		see(1500, 0, 1, 2, long)
		see(1500, 0, 1, 0, long) // made again
		see(1501, 0, 1, 1, long)
		if n := len(d.oom["j1"]); n != mostParts {
			t.Errorf("%d names, want %d", n, mostParts)
		}

		// One more, and those that are not there now are forgotten. They count again when they come back: too many, never too few.
		see(1502, 1000, 1001, 1, long)
		if n := len(d.oom["j1"]); n != 1 {
			t.Errorf("%d names, want 1", n)
		}
		see(1503, 999, 1001, 1, long)

		for n := range 30 {
			at := d.job("j1").OOM
			see(at+900, n*900, (n+1)*900, 1, "k")
			if n := len(d.oom["j1"]); n > mostParts {
				t.Fatalf("%d names", n)
			}
		}
	})
}
