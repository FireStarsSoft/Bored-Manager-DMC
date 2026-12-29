package board

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/store"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// stored makes the lines from which these Curves come. Where a step has several, they lie around its mean, only one has the lowest free space,
// and only the last line of all has the newest sizes.
func stored(curves []view.Curve) map[store.Kind][]any {
	kind, long, step := store.Minutes, int64(minute), curves[0].Step
	if step >= quarter {
		kind, long = store.Quarters, quarter
	}
	var lines []any
	steps := len(curves[0].CPU.Held)
	for i := range steps {
		for part := range step / long {
			l := store.Load{Time: curves[0].From.Add(time.Duration(int64(i)*step+part*long) * time.Second), Machines: map[string]view.LoadRow{}, Drives: map[string][]view.Drive{}}
			last := i == steps-1 && part == step/long-1
			size := func(n int64) int64 {
				if last {
					return n
				}
				return n + 5
			}
			off := part - step/long/2 // of an odd number the sum is 0
			for _, c := range curves {
				if c.CPU.Held[i] < 0 {
					continue
				}
				r := view.LoadRow{Total: view.Level{CPU: size(c.CPU.Total), Mem: 1}, Outside: view.Level{CPU: c.CPU.Outside[i] + off}, Held: view.Level{CPU: c.CPU.Held[i] - off}}
				if c.Mem != nil {
					r.Total.Mem, r.Outside.Mem, r.Held.Mem = size(c.Mem.Total), c.Mem.Outside[i]-off, c.Mem.Held[i]+off
				}
				l.Machines[c.Machine] = r
				for _, d := range c.Drives {
					free := d.Free[i] + off*off
					if free >= 0 {
						free += size(d.Size) - d.Size // as much is used as by the newest size
						l.Drives[c.Machine] = append(l.Drives[c.Machine], view.Drive{Name: d.Name, Size: size(d.Size), Free: &free})
					}
				}
			}
			lines = append(lines, l)
		}
	}
	return map[store.Kind][]any{kind: lines}
}

// The files of the drawings come back from lines as the controller writes them, and nothing of the lines beside that time is in them.
func TestCurvesAreAsDrawn(t *testing.T) {
	scene := drawn(t, "screen-main.json")
	for file, q := range map[string]wire.Read{
		"curves-main.json": {What: "curves", Span: 3600}, "curves-linux-1.json": {What: "curves", Machine: "linux-1", Span: 6 * 3600},
		"curves-win-1.json": {What: "curves", Machine: "m1", Span: 24 * 3600},
	} {
		want := drawn(t, file)
		d := open(t, office(), want.Made)
		d.Live.Drives = map[string][]view.Drive{}
		for _, m := range scene.Machines {
			d.Live.Drives[m.Name] = m.Drives
		}
		p := past{lines: stored(want.Curves)}
		for kind, lines := range p.lines {
			long := time.Minute
			if kind == store.Quarters {
				long = 15 * time.Minute
			}
			low := int64(1)
			for _, at := range []time.Time{want.Curves[0].From.Add(-long), want.Curves[0].From.Add(time.Duration(q.Span) * time.Second)} {
				wrong := store.Load{Time: at, Machines: map[string]view.LoadRow{}, Drives: map[string][]view.Drive{}}
				for _, m := range scene.Machines {
					wrong.Machines[m.Name] = view.LoadRow{Total: view.Level{CPU: 1, Mem: 1}, Outside: view.Level{CPU: 9e6, Mem: 9e12}}
					wrong.Drives[m.Name] = []view.Drive{{Name: "home", Size: 1, Free: &low}, {Name: "d", Size: 1, Free: &low}}
				}
				lines = append(lines, wrong)
			}
			p.lines[kind] = append(lines, "{", `{"time":7}`)
		}
		a := d.build(p, q)
		got, err := json.Marshal(a.Curves)
		if err != nil {
			t.Fatal(err)
		}
		if should, _ := json.Marshal(want.Curves); string(got) != string(should) {
			t.Errorf("%s:\n%s, want\n%s", file, got, should)
		}
	}
}

// The end is a line that has been written for sure, and the start is so far before it as was asked for, wherever that lies in an hour.
func TestTheTimeOfACurve(t *testing.T) {
	day := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct{ made, minute, quarter string }{
		{"10:02:15", "10:02", "10:00"}, {"10:02:10", "10:02", "10:00"}, {"10:02:09.9", "10:01", "10:00"}, {"10:15:09", "10:14", "10:00"}, {"10:15:10", "10:15", "10:15"},
		{"00:00:05", "23:59", "23:45"},
	} {
		of, err := time.Parse("15:04:05", c.made)
		if err != nil {
			t.Fatal(err)
		}
		d := open(t, office(), day.Add(of.Sub(time.Date(0, 1, 1, 0, 0, 0, 0, time.UTC))).In(time.FixedZone("", 5*3600+1800)))
		p := past{lines: map[store.Kind][]any{}}
		for i := range 9 * 24 * 60 {
			l := store.Load{Time: d.Made.UTC().Truncate(time.Minute).Add(-time.Duration(i) * time.Minute), Machines: map[string]view.LoadRow{"linux-1": {Total: view.Level{CPU: 9, Mem: 9}}}}
			p.lines[store.Minutes] = append(p.lines[store.Minutes], l)
			if l.Time.Minute()%15 == 0 {
				p.lines[store.Quarters] = append(p.lines[store.Quarters], l)
			}
		}
		for i, s := range view.Spans {
			curve := d.build(p, wire.Read{What: "curves", Machine: "linux-1", Span: s.Long}).Curves[0]
			want := c.minute
			if i > 1 {
				want = c.quarter
			}
			end := curve.From.Add(time.Duration(s.Long) * time.Second)
			if end.Format("15:04") != want || end.Second() != 0 || curve.From.Location() != time.UTC || curve.Step != s.Step || int64(len(curve.CPU.Held)) != s.Long/s.Step || slices.Contains(curve.CPU.Held, -1) {
				t.Errorf("%s, %d s: from %s to %s, want %s; steps of %d s: %v", c.made, s.Long, curve.From, end, want, curve.Step, curve.CPU.Held)
			}
		}
	}
}

func TestWhatACurveLeavesOut(t *testing.T) {
	d := open(t, office(), morning.Add(15*time.Second))
	free := func(n int64) *int64 { return &n }
	row := func(outside, held int64) view.LoadRow {
		return view.LoadRow{Total: view.Level{CPU: 100, Mem: 1000}, Outside: view.Level{CPU: outside, Mem: outside * 10}, Held: view.Level{CPU: held, Mem: held * 10}}
	}
	// ago counts the minutes before the end, 1 is the last.
	at := func(ago int, name string, r view.LoadRow, drives ...view.Drive) store.Load {
		l := store.Load{Time: morning.Add(-time.Duration(ago) * time.Minute), Machines: map[string]view.LoadRow{name: r}}
		if drives != nil {
			l.Drives = map[string][]view.Drive{name: drives}
		}
		return l
	}
	home := view.Drive{Name: "home", Size: 50, Free: free(20)}
	d.Live.Drives = map[string][]view.Drive{"linux-1": {{Name: "data", Gone: true}, {Name: "never", Gone: true}, {Name: "home", Size: 50, Free: free(1)}}}
	d.Live.Sizes = map[string]int64{"win-1/wsl": 70}
	p := past{lines: map[store.Kind][]any{store.Minutes: {
		at(60, "gone", row(1, 1)),
		at(5, "linux-1", row(10, 0)), // of 0.4.0: without drives
		at(4, "linux-1", row(20, 2), home, view.Drive{Name: "old", Size: 9, Free: free(0)}, view.Drive{Name: "data", Size: 8, Free: free(3)}),
		at(4, "linux-1", row(30, 4), view.Drive{Name: "home", Size: 50, Free: free(15)}), // the same minute, after a restart
		at(2, "linux-1", row(40, 6), view.Drive{Name: "home", Size: 60, Free: free(30)}),
		at(1, "linux-1", view.LoadRow{}, view.Drive{Name: "home"}), // without numbers
		at(3, "win-1/wsl", row(1, 0), view.Drive{Size: 70, Free: free(7)}),
	}}}
	last := func(l []int64) string {
		for _, n := range l[:len(l)-5] {
			if n != -1 {
				t.Errorf("%d where nothing is known: %v", n, l)
			}
		}
		return fmt.Sprint(l[len(l)-5:])
	}
	a := d.build(p, wire.Read{What: "curves", Span: 3600})
	if len(a.Curves) != 2 || a.Curves[0].Machine != "win-1/wsl" || a.Curves[1].Machine != "linux-1" {
		t.Fatalf("the curves are %+v", a.Curves)
	}
	c := a.Curves[1]
	equal(t, "outside", last(c.CPU.Outside), "[10 25 -1 40 -1]")
	equal(t, "held", last(c.CPU.Held), "[0 3 -1 6 -1]")
	if c.CPU.Total != 100 || c.Mem != nil || c.Drives != nil {
		t.Errorf("only the CPU was asked for: %+v", c)
	}

	c = d.build(p, wire.Read{What: "curves", Span: 3600, Machine: "linux-1"}).Curves[0]
	equal(t, "memory", last(c.Mem.Outside)+last(c.Mem.Held), "[100 250 -1 400 -1][0 30 -1 60 -1]")
	var got string
	for _, one := range c.Drives {
		got += fmt.Sprintf("%s %d %s; ", one.Name, one.Size, last(one.Free))
	}
	equal(t, "the drives: as those of the machine, then one that it no longer has", got, "data 8 [-1 3 -1 -1 -1]; home 60 [-1 25 -1 30 -1]; old 9 [-1 0 -1 -1 -1]; ")

	c = d.build(p, wire.Read{What: "curves", Span: 3600, Machine: "win-1/wsl"}).Curves[0]
	if len(c.Drives) != 1 || c.Drives[0].Name != "" || c.Drives[0].Size != 70 || last(c.Drives[0].Free) != "[-1 -1 7 -1 -1]" {
		t.Errorf("a disk without a list: %+v", c.Drives)
	}
	for _, q := range []wire.Read{{Machine: "lab-1", Span: 3600}, {Machine: "linux-1", Span: 24 * 3600}} {
		q.What = "curves"
		if a := d.build(p, q); a.Curves == nil || len(a.Curves) != 0 {
			t.Errorf("%+v: nothing is known, and the curves are %+v", q, a.Curves)
		}
	}
	p.lines[store.Minutes] = []any{at(5, "linux-1", row(10, 0))}
	if c := d.build(p, wire.Read{What: "curves", Span: 3600, Machine: "linux-1"}).Curves[0]; c.Mem == nil || c.Drives != nil {
		t.Errorf("lines of 0.4.0: %+v", c)
	}
}

// A drive that got larger, or another one under its name: the free space of each step is so much that the newest size less it is what was used.
func TestADriveThatChangedItsSize(t *testing.T) {
	d := open(t, office(), morning.Add(15*time.Second))
	for want, sizes := range map[string][2][2]int64{
		"2000 [1900 1900]": {{500, 400}, {2000, 1900}},
		"50 [0 30]":        {{500, 400}, {50, 30}}, // more was used than there is room now
	} {
		p := past{lines: map[store.Kind][]any{}}
		for i, s := range sizes {
			p.lines[store.Minutes] = append(p.lines[store.Minutes], store.Load{Time: morning.Add(time.Duration(i-2) * time.Minute),
				Machines: map[string]view.LoadRow{"linux-1": {Total: view.Level{CPU: 9, Mem: 9}}}, Drives: map[string][]view.Drive{"linux-1": {{Name: "home", Size: s[0], Free: &s[1]}}}})
		}
		c := d.build(p, wire.Read{What: "curves", Span: 3600, Machine: "linux-1"}).Curves[0].Drives[0]
		equal(t, "the drive", fmt.Sprint(c.Size, " ", c.Free[len(c.Free)-2:]), want)
	}
}

// Whatever names the lines have, an answer has no more drives than a computer can offer, and those that the machine has now are among them.
func TestTheMostDrivesOfACurve(t *testing.T) {
	d := open(t, office(), morning.Add(15*time.Second))
	free := int64(3)
	d.Live.Drives = map[string][]view.Drive{"linux-1": {{Name: "home", Size: 9, Free: &free}, {Name: "data", Gone: true}}}
	p := past{lines: map[store.Kind][]any{}}
	for i := range 60 {
		l := store.Load{Time: morning.Add(time.Duration(i-60) * time.Minute), Machines: map[string]view.LoadRow{"linux-1": {Total: view.Level{CPU: 9, Mem: 9}}}, Drives: map[string][]view.Drive{}}
		for k := range 50 {
			l.Drives["linux-1"] = append(l.Drives["linux-1"], view.Drive{Name: fmt.Sprintf("x%d-%d", i, k), Size: 9, Free: &free})
		}
		if i == 30 {
			l.Drives["linux-1"] = append(l.Drives["linux-1"], view.Drive{Name: "data", Size: 9, Free: &free})
		}
		if i == 59 {
			l.Drives["linux-1"] = append(l.Drives["linux-1"], view.Drive{Name: "home", Size: 9, Free: &free})
		}
		p.lines[store.Minutes] = append(p.lines[store.Minutes], l)
	}
	c := d.build(p, wire.Read{What: "curves", Span: 3600, Machine: "linux-1"}).Curves[0]
	if len(c.Drives) != conf.MostDrives || c.Drives[0].Name != "home" || c.Drives[1].Name != "data" || c.Drives[1].Free[30] != 3 {
		t.Errorf("%d drives, the first are %+v", len(c.Drives), c.Drives[:2])
	}
	// A disk without a list is the one that the machine has now.
	d.Live.Drives, d.Live.Sizes = nil, map[string]int64{"linux-1": 9}
	l := p.lines[store.Minutes][59].(store.Load)
	l.Drives["linux-1"] = append(l.Drives["linux-1"], view.Drive{Size: 9, Free: &free})
	c = d.build(p, wire.Read{What: "curves", Span: 3600, Machine: "linux-1"}).Curves[0]
	if !slices.ContainsFunc(c.Drives, func(o view.DriveCurve) bool { return o.Name == "" }) || len(c.Drives) != conf.MostDrives {
		t.Errorf("%d drives, and the one disk is not there", len(c.Drives))
	}
}

func TestQuestionsForCurvesThatAreWrong(t *testing.T) {
	d := opened(t)
	for _, q := range []wire.Read{{}, {Span: 6 * 3600}, {Span: 60}, {Machine: "linux-1"}, {Machine: "linux-1", Span: 3601}, {Machine: "linux-1", Span: -3600}} {
		q.What = "curves"
		d.refused(past{}, q, sched.CodeInvalid)
	}
	d.refused(past{}, wire.Read{What: "curves", Machine: "m9", Span: 3600}, sched.CodeGone)
	if _, err := Build(&d.Now, past{fail: fmt.Errorf("no disk")}, wire.Read{What: "curves", Span: 3600}, ""); err == nil {
		t.Error("the files cannot be read, and there is an answer")
	} else if _, refused := err.(*Refused); refused {
		t.Errorf("that is not the fault of the question: %v", err)
	}
}
