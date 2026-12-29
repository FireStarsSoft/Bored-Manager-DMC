package agent

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/read"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

var noon = time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)

func after(d time.Duration) time.Time { return noon.Add(d) }

// a command of the job j1 of shop that works.
func command(change func(*Held)) Held {
	h := Held{Project: "shop", Job: "j1", Machine: "win-2", Unit: "dmc-shop-j1", Working: true, Since: noon}
	if change != nil {
		change(&h)
	}
	return h
}

func TestStand(t *testing.T) {
	const h, m = time.Hour, time.Minute
	seat := wire.Watch{ID: "j1", Project: "shop", Machine: "win-2", Started: after(-h)}
	cut := command(func(c *Held) { c.Cut, c.Suspends = after(-20*m), after(10*m) })
	still := command(func(c *Held) { c.Cut, c.Suspended, c.Ends = after(-40*m), after(-10*m), after(24*h-10*m) })
	over := command(func(c *Held) { c.Working, c.Over = false, true })
	with := func(c Held, change func(*Held)) Held { change(&c); return c }
	for name, c := range map[string]struct {
		held []Held
		want wire.Work
		work int
	}{
		"nothing":                      {},
		"somebody is connected":        {[]Held{command(nil)}, wire.Work{}, 1},
		"cut off":                      {[]Held{cut}, wire.Work{Heard: after(-20 * m), Suspends: after(10 * m)}, 1},
		"it is not going to stop":      {[]Held{with(cut, func(c *Held) { c.Suspends = time.Time{} })}, wire.Work{Heard: after(-20 * m)}, 1},
		"suspended":                    {[]Held{still}, wire.Work{Heard: after(-40 * m), Suspended: after(-10 * m), Ends: after(24*h - 10*m)}, 1},
		"suspended for good":           {[]Held{with(still, func(c *Held) { c.Ends = time.Time{} })}, wire.Work{Heard: after(-40 * m), Suspended: after(-10 * m)}, 1},
		"suspended by an older holder": {[]Held{command(func(c *Held) { c.Suspended = after(-m) })}, wire.Work{Suspended: after(-m)}, 1},
		"two, and one has its caller":  {[]Held{still, command(nil)}, wire.Work{}, 2},
		"two that are cut off": {[]Held{with(cut, func(c *Held) { c.Cut, c.Suspends = after(-5*m), after(25*m) }), cut},
			wire.Work{Heard: after(-5 * m), Suspends: after(25 * m)}, 2},
		"two, and one goes on": {[]Held{cut, with(cut, func(c *Held) { c.Suspends = time.Time{} })}, wire.Work{Heard: after(-20 * m)}, 2},
		"one of two suspended": {[]Held{still, cut}, wire.Work{Heard: after(-20 * m), Suspends: after(10 * m)}, 2},
		"both suspended": {[]Held{still, with(still, func(c *Held) { c.Cut, c.Suspended, c.Ends = after(-32*m), after(-2*m), after(24*h) })},
			wire.Work{Heard: after(-32 * m), Suspended: after(-2 * m), Ends: after(24 * h)}, 2},
		"both, and one for good":      {[]Held{still, with(still, func(c *Held) { c.Ends = time.Time{} })}, wire.Work{Heard: after(-40 * m), Suspended: after(-10 * m)}, 2},
		"parts of a second":           {[]Held{with(cut, func(c *Held) { c.Cut, c.Suspends = after(m+m/99), after(h+m/99).In(time.FixedZone("", 7200)) })}, wire.Work{Heard: after(m), Suspends: after(h)}, 1},
		"over":                        {[]Held{over}, wire.Work{Over: true}, 0},
		"over, and another one works": {[]Held{over, command(nil)}, wire.Work{}, 1},
		"over, and the next one is about to start": {[]Held{over, command(func(c *Held) { c.Working, c.Waits, c.Since = false, true, after(-h) })}, wire.Work{}, 0},
		"over, and one after it was taken":         {[]Held{over, command(func(c *Held) { c.Working, c.Since = false, after(m) })}, wire.Work{}, 0},
		"over, and one before it was taken":        {[]Held{command(func(c *Held) { c.Working, c.Since = false, after(-m) }), over}, wire.Work{Over: true}, 0},
		"over in the same second as another end":   {[]Held{over, command(func(c *Held) { c.Working = false })}, wire.Work{}, 0},
		"over, and nobody knows about another one": {[]Held{over, command(func(c *Held) { c.Working, c.Unsure, c.Since = false, true, after(-h) })}, wire.Work{}, 0},
		"nobody knows":                    {[]Held{command(func(c *Held) { c.Working, c.Unsure = false, true })}, wire.Work{}, 0},
		"of a machine that nobody knows":  {[]Held{over, command(func(c *Held) { c.Machine = "" })}, wire.Work{}, 1},
		"over, from before this seat":     {[]Held{with(over, func(c *Held) { c.Since = after(-h - 6*m) })}, wire.Work{}, 0},
		"over, by a clock that is behind": {[]Held{with(over, func(c *Held) { c.Since = after(-h - 4*m) })}, wire.Work{Over: true}, 0},
		"of others":                       {[]Held{command(func(c *Held) { c.Job = "j11" }), with(over, func(c *Held) { c.Project = "chat" }), command(func(c *Held) { c.Machine = "win-2/wsl" })}, wire.Work{}, 0},
	} {
		c.want.ID = "j1"
		for range 2 {
			got, working := Stand(seat, c.held)
			if !reflect.DeepEqual(got, c.want) || len(working) != c.work {
				t.Errorf("%s: %+v with %d, want\n%+v with %d", name, got, len(working), c.want, c.work)
			}
			slices.Reverse(c.held)
		}
	}
	// What becomes of it is said also while somebody is connected, and only of commands that work.
	half, day := int64(1800), int64(86400)
	usual, stays := &view.Held{Suspend: &half, End: &day}, &view.Held{}
	then := func(h *view.Held) func(*Held) { return func(c *Held) { c.Then = h } }
	for name, c := range map[string]struct {
		held []Held
		want *view.Held
	}{
		"connected":                   {[]Held{command(then(usual))}, usual},
		"cut off":                     {[]Held{with(cut, then(usual))}, usual},
		"two, and one is never still": {[]Held{command(then(usual)), command(then(stays))}, stays},
		"two, and one is not known":   {[]Held{command(then(usual)), command(nil)}, nil},
		"over":                        {[]Held{with(over, then(usual))}, nil},
	} {
		if got, _ := Stand(seat, c.held); !reflect.DeepEqual(got.Held, c.want) {
			t.Errorf("%s: %+v, want %+v", name, got.Held, c.want)
		}
	}
	// Where it works is said of all that work, when that is one place.
	at := func(name, kind string) func(*Held) { return func(c *Held) { c.Drive, c.Kind = name, kind } }
	home := &view.Drive{Name: "home", Kind: view.DriveSSD}
	for name, c := range map[string]struct {
		held []Held
		want *view.Drive
	}{
		"connected":                       {[]Held{command(at("home", "ssd"))}, home},
		"cut off":                         {[]Held{with(cut, at("home", "ssd"))}, home},
		"suspended":                       {[]Held{with(still, at("home", "ssd"))}, home},
		"its kind is not known":           {[]Held{command(at("d", ""))}, &view.Drive{Name: "d"}},
		"two in one place":                {[]Held{command(at("home", "ssd")), command(at("home", ""))}, home},
		"two in two places":               {[]Held{command(at("home", "ssd")), command(at("data", "hdd"))}, nil},
		"two, and one is not known":       {[]Held{command(at("home", "ssd")), command(nil)}, nil},
		"one that has ended is elsewhere": {[]Held{command(at("home", "ssd")), with(over, at("data", "hdd"))}, home},
		"over":                            {[]Held{with(over, at("home", "ssd"))}, nil},
	} {
		for range 2 {
			if got, _ := Stand(seat, c.held); !reflect.DeepEqual(got.Drive, c.want) {
				t.Errorf("%s: %+v, want %+v", name, got.Drive, c.want)
			}
			slices.Reverse(c.held)
		}
	}
	seat.Started = time.Time{}
	if s, _ := Stand(seat, []Held{over}); s.Over {
		t.Error("a seat in which nothing has begun is over")
	}
}

// What the controller hears of them in a report: on Windows a job object with its numbers, in WSL only that it works.
func TestReportsWhatIsHeld(t *testing.T) {
	inBubble(t, func(t *testing.T, d *desk) {
		began := time.Now().Add(-time.Hour)
		seat := func(id, machine string) wire.Watch {
			return wire.Watch{ID: id, Project: "shop", Machine: machine, Started: began}
		}
		of := func(id, machine string) Held {
			return Held{Project: "shop", Job: id, Machine: machine, Unit: "dmc-shop-" + id, Working: true, Since: began}
		}
		win := of("j1", "win-1")
		win.Cut, win.Suspended, win.Ends = began, began.Add(time.Minute), began.Add(time.Hour)
		over := of("j3", "win-1")
		over.Working, over.Over = false, true
		busy := of("j4", "win-1")
		busy.Working, busy.Over = false, true
		half := int64(1800)
		win.Then, win.Drive, win.Kind = &view.Held{Suspend: &half}, "d", view.DriveNVMe
		d.held = []Held{win, of("j2", "win-1/wsl"), over, busy, of("j9", "win-1")}
		d.readers["win-1"].round.Units = []read.Unit{{Name: "dmc-shop-j1", Use: view.Amount{CPU: 1500, Mem: 3 << 30}}, {Name: "dmc-shop-j4-s1", Use: view.Amount{CPU: 1}}}
		d.link.connect(wire.Watched{Name: "win-1", Kind: view.KindWindows}, wire.Watched{Name: "win-1/wsl", Kind: view.KindWSL})
		d.link.seats(seat("j1", "win-1"), seat("j2", "win-1/wsl"), seat("j3", "win-1"), seat("j4", "win-1"))
		synctest.Wait()
		pass(1)
		unit := func(name string, use view.Amount) []view.Part {
			return []view.Part{{Kind: "unit", Name: name, Use: use}}
		}
		want := []wire.Work{
			{ID: "j1", Use: view.Amount{CPU: 1500, Mem: 3 << 30}, Parts: unit("dmc-shop-j1", view.Amount{CPU: 1500, Mem: 3 << 30}),
				Held: win.Then, Drive: &view.Drive{Name: "d", Kind: view.DriveNVMe}, Heard: win.Cut.UTC(), Suspended: win.Suspended.UTC(), Ends: win.Ends.UTC()},
			{ID: "j4", Use: view.Amount{CPU: 1}, Parts: unit("dmc-shop-j4-s1", view.Amount{CPU: 1})},
			{ID: "j3", Parts: []view.Part{}, Over: true},
			{ID: "j2", Parts: []view.Part{{Kind: view.PartHeld, Name: "dmc-shop-j2"}}},
		}
		r := d.reports(1)[0]
		if !reflect.DeepEqual(r.Works, want) || len(r.Strays) != 0 {
			t.Errorf("works %+v\nwant  %+v\nstrays %+v", r.Works, want, r.Strays)
		}

		// It is said again until the seat is gone.
		pass(2)
		for _, r := range d.reports(2) {
			if !slices.ContainsFunc(r.Works, func(w wire.Work) bool { return w.ID == "j3" && w.Over }) {
				t.Errorf("%+v", r.Works)
			}
		}
		d.link.seats(seat("j1", "win-1"))
		pass(1)
		if w := d.reports(1)[0].Works; len(w) != 1 || w[0].ID != "j1" {
			t.Errorf("%+v", w)
		}

		// Of a machine that cannot be read nothing is said, as ever.
		d.readers["win-1"].err = errors.New("no")
		pass(1)
		if w := d.reports(1)[0].Works; len(w) != 0 {
			t.Errorf("%+v", w)
		}
	})
}
