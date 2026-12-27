package board

import (
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/store"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

func TestStepsOfALine(t *testing.T) {
	for _, c := range []struct {
		from time.Duration // before morning
		long time.Duration
		kind store.Kind
		step int64
	}{
		{time.Hour, time.Hour, store.Minutes, 60},
		{1500 * time.Minute, 1500 * time.Minute, store.Minutes, 60},
		{1501 * time.Minute, 1501 * time.Minute, store.Quarters, 900},
		{minutesKept, time.Hour, store.Minutes, 60},
		{minutesKept + time.Minute, time.Hour, store.Quarters, 900},
		{1500 * 15 * time.Minute, 1500 * 15 * time.Minute, store.Quarters, 900},
		{1500*15*time.Minute + time.Minute, 1500*15*time.Minute + time.Minute, store.Quarters, 1800},
		{kept, kept, store.Quarters, 5400},
	} {
		from := morning.Add(-c.from)
		kind, step := stride(morning, from, from.Add(c.long))
		if kind != c.kind || step != c.step {
			t.Errorf("%v from %v ago: %s in steps of %d, want %s and %d", c.long, c.from, kind, step, c.kind, c.step)
		}
	}
}

func TestLoadOfMachines(t *testing.T) {
	d := open(t, office(), morning)
	l := func(n int64) view.Level { return view.Level{CPU: n, Mem: n * 10, Commit: n * 100} }
	at := func(ago time.Duration, n int64, open, temp float64) store.Load {
		return store.Load{Time: morning.Add(-ago), Machines: map[string]view.LoadRow{"win-1": {Open: open, Total: l(n), Outside: l(n), Held: l(2 * n), Used: l(3 * n), Most: l(n), TempC: temp}, "gone": {}},
			Jobs: map[string]view.LoadRow{"j1": {Used: l(1)}}}
	}
	p := past{lines: map[store.Kind][]any{
		store.Minutes:  {at(25*time.Hour, 9, 1, 0), at(24*time.Hour, 1, 1, 50), at(2*time.Minute, 2, 1, 0), "{", at(time.Minute, 3, 1, 0), at(0, 4, 1, 0)},
		store.Quarters: {at(80*24*time.Hour, 1, 1, 50), at(80*24*time.Hour-15*time.Minute, 6, 0, 60), at(80*24*time.Hour-30*time.Minute, 5, 0, 40), at(time.Hour, 7, 1, 0)},
	}}
	a := d.build(p, wire.Read{What: "history", Load: true})
	if len(a.Load) != 1 || a.Load[0].Machine != "win-1" || a.Load[0].Step != 60 {
		t.Fatalf("the last day: %+v", a.Load)
	}
	var got []int64
	for _, r := range a.Load[0].Rows {
		got = append(got, r.Used.CPU)
	}
	equal(t, "from its start to before its end", got, []int64{3, 6, 9})
	equal(t, "start of the first step", a.Load[0].Rows[0].Time, morning.Add(-24*time.Hour))

	a = d.build(p, wire.Read{What: "history", Load: true, From: morning.Add(-kept)})
	rows := a.Load[0].Rows
	if a.Load[0].Step != 5400 || len(rows) != 2 {
		t.Fatalf("90 days: steps of %d, %+v", a.Load[0].Step, rows)
	}
	equal(t, "three quarters together", rows[0], view.LoadRow{Time: time.Unix(start(morning.Add(-80*24*time.Hour), 5400), 0).UTC(), Open: 0.333, Total: l(5), Outside: l(4), Held: l(8), Used: l(12), Most: l(6), TempC: 60})

	a = d.build(p, wire.Read{What: "history", Load: true, From: morning.Add(-2 * time.Minute), To: morning.Add(-time.Minute)})
	equal(t, "between two times", len(a.Load[0].Rows), 1)
	equal(t, "not asked for", d.build(p, wire.Read{What: "history"}).Load == nil, true)
}

func TestLoadOfAJob(t *testing.T) {
	d := opened(t)
	id := d.submit(morning, "shop", "unit", 10<<30)
	waits := d.submit(morning, "shop", "unit", 10<<30)
	d.hold(morning, id)
	d.rounds(morning.Add(30*time.Second), id)
	d.Made = morning.Add(5 * time.Minute)
	at := func(m int, job string) store.Load {
		return store.Load{Time: morning.Add(time.Duration(m) * time.Minute), Jobs: map[string]view.LoadRow{job: {Used: view.Level{CPU: int64(m)}}}}
	}
	old := over("j50", "shop", "unit", 20*24*time.Hour)
	p := past{lines: map[store.Kind][]any{store.Jobs: {old}, store.Minutes: {at(-1, id), at(0, id), at(1, waits), at(2, id), at(5, id)},
		store.Quarters: {at(0, waits), store.Load{Time: old.Granted.Truncate(15 * time.Minute), Jobs: map[string]view.LoadRow{"j50": {Used: view.Level{CPU: 7}}}}}}}
	a := d.build(p, wire.Read{What: "job", ID: id, Load: true})
	if len(a.Load) != 1 || a.Load[0].Job != id || a.Load[0].Step != 60 || len(a.Load[0].Rows) != 2 || a.Load[0].Rows[1].Used.CPU != 2 {
		t.Errorf("%+v", a.Load)
	}
	a = d.build(p, wire.Read{What: "job", ID: "j50", Load: true})
	if len(a.Load) != 1 || a.Load[0].Step != 900 || len(a.Load[0].Rows) != 1 || a.Load[0].Rows[0].Used.CPU != 7 {
		t.Errorf("an old one: %+v", a.Load)
	}
	a = d.build(p, wire.Read{What: "job", ID: waits, Load: true})
	if a.Load == nil || len(a.Load) != 0 {
		t.Errorf("one without a seat has no line: %+v", a.Load)
	}
	equal(t, "not asked for", d.build(p, wire.Read{What: "job", ID: id}).Load == nil, true)
}
