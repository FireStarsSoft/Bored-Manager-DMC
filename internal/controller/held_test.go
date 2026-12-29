package controller

import (
	"errors"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// aHeld gives the seat j1 on linux-1 to a command, which works there until beats is taken away.
func aHeld(w *crew) *peer {
	w.Helper()
	c := w.command("c1", "win-1")
	if a := c.good(wire.KindSubmit, request("a", 1)); a.Seat == nil || a.Job.Machine != "linux-1" {
		w.Fatalf("no seat: %+v", a)
	}
	c.good(wire.KindHold, wire.Hold{ID: "j1"})
	w.beats = []func(){func() { c.good(wire.KindHold, wire.Hold{ID: "j1"}) }}
	return c
}

func working(change func(*wire.Work)) []wire.Work {
	w := wire.Work{ID: "j1", Use: view.Amount{CPU: 500, Mem: 1 << 30}, Parts: []view.Part{{Kind: "unit", Name: "dmc-shop-j1.service", Use: view.Amount{CPU: 500, Mem: 1 << 30}}}}
	if change != nil {
		change(&w)
	}
	return []wire.Work{w}
}

// Everybody who looks sees how a job stands to which nobody is connected, and what makes no sense is left out.
func TestHowAJobStandsWithoutItsCaller(t *testing.T) {
	work(t, nil, func(d *desk) {
		w := d.staff()
		aHeld(w)
		o := d.owner()
		type times struct{ Cut, Suspends, Suspended, Ends time.Time }
		noon := time.Now().UTC().Truncate(time.Second)
		at := func(m int) time.Time { return noon.Add(time.Duration(m) * time.Minute) }
		shows := func(what string, want times, used bool) {
			t.Helper()
			w.pass(5 * time.Second)
			j := o.queue().Running[0]
			if got := (times{j.Cut, j.Suspends, j.Suspended, j.Ends}); got != want || (j.Used != nil) != used {
				t.Errorf("%s: %+v, used %v; want %+v", what, got, j.Used, want)
			}
		}
		says := func(change func(*wire.Work)) { w.works["linux-1"] = working(change) }
		says(nil)
		shows("somebody is there", times{}, true)
		says(func(w *wire.Work) {
			w.Heard, w.Suspends = at(-10), at(20).Add(time.Second/3).In(time.FixedZone("", 3600))
		})
		shows("cut off", times{Cut: at(-10), Suspends: at(20)}, true)
		w.silent["linux-1"] = true // it was not read: what was seen last stays, as the work does
		shows("not read", times{Cut: at(-10), Suspends: at(20)}, true)
		delete(w.silent, "linux-1")
		says(func(w *wire.Work) { w.Heard, w.Suspended, w.Ends = at(-40), at(-10), at(1430) })
		shows("suspended", times{Cut: at(-40), Suspended: at(-10), Ends: at(1430)}, true)
		says(func(w *wire.Work) { w.Heard, w.Suspends, w.Suspended, w.Ends = at(-40), at(20), at(-10), at(1430) })
		shows("both", times{Cut: at(-40), Suspended: at(-10), Ends: at(1430)}, true)
		says(func(w *wire.Work) { w.Suspends, w.Ends = at(20), at(1430) })
		shows("nobody has cut it", times{}, true)
		says(func(w *wire.Work) {
			w.Heard, w.Suspends = at(-10), time.Date(9999, 12, 31, 23, 59, 59, 0, time.FixedZone("", -3600)) // the year 10000 in UTC
		})
		shows("a year that JSON does not have", times{Cut: at(-10)}, true)
		says(func(w *wire.Work) {
			w.Use, w.Parts = view.Amount{}, []view.Part{{Kind: view.PartHeld, Name: "dmc-shop-j1"}}
		})
		shows("it was not measured", times{}, false)
		says(nil)
		shows("somebody is back", times{}, true)

		// What becomes of it without its caller is there all the time.
		then := func(what string, held, want *view.Held) {
			t.Helper()
			says(func(w *wire.Work) { w.Held = held })
			w.pass(5 * time.Second)
			for from, j := range map[string]view.Job{"queue": o.queue().Running[0], "job": d.job("j1")} {
				if !reflect.DeepEqual(j.Held, want) || !j.Cut.IsZero() {
					t.Errorf("%s, dmc %s: %+v, want %+v", what, from, j.Held, want)
				}
			}
		}
		n := func(n int64) *int64 { return &n }
		usual := &view.Held{Suspend: n(1800), End: n(86400)}
		then("the usual times", usual, usual)
		then("never", &view.Held{}, &view.Held{})
		then("an older agent", nil, nil)
		then("below zero", &view.Held{Suspend: n(-1)}, nil)
		then("longer than any time", &view.Held{Suspend: n(1800), End: n(math.MaxInt64)}, nil)

		// So is where it works, as long as it does. Only a name and a kind that a drive can have are taken, and nothing else of it.
		shown := func(what string, said, want *view.Drive) {
			t.Helper()
			says(func(w *wire.Work) { w.Drive = said })
			w.pass(5 * time.Second)
			for from, j := range map[string]view.Job{"queue": o.queue().Running[0], "job": d.job("j1")} {
				if !reflect.DeepEqual(j.Drive, want) {
					t.Errorf("%s, dmc %s: %+v, want %+v", what, from, j.Drive, want)
				}
			}
		}
		home := &view.Drive{Name: "home", Kind: view.DriveSSD}
		shown("its drive", home, home)
		shown("without a kind", &view.Drive{Name: "d"}, &view.Drive{Name: "d"})
		shown("more than that", &view.Drive{Name: "home", Kind: view.DriveSSD, Size: 5, Free: n(3), Gone: true}, home)
		shown("no name", &view.Drive{Kind: view.DriveSSD}, nil)
		shown("no name of a drive", &view.Drive{Name: strings.Repeat("x", 200_000)}, nil)
		shown("no such kind", &view.Drive{Name: "home", Kind: strings.Repeat("x", 200_000)}, nil)
		shown("its drive again", home, home)
		w.works["linux-1"] = nil // the seat is there, and nothing works in it
		w.pass(5 * time.Second)
		if j := d.job("j1"); j.Drive != nil || j.Phase != view.PhaseRunning {
			t.Errorf("without its work: %+v, %s", j.Drive, j.Phase)
		}
		shown("an older agent", nil, nil)
		if got := d.steps("j1"); !slices.Equal(got, []string{"queued", "granted", "running"}) {
			t.Errorf("the steps are %q", got)
		}
	})
}

// The computer has ended the last command of a seat because nobody came back. Only its own agent can give the seat back with that, only when
// no dmc run lives, and it works with a report after one that could not be stored.
func TestTheSeatOfAJobThatWasEnded(t *testing.T) {
	over := []wire.Work{{ID: "j1", Parts: []view.Part{}, Over: true}}
	for name, f := range map[string]func(w *crew, c *peer){
		"the caller is gone": func(w *crew, _ *peer) {
			w.beats = nil
			w.pass(2 * time.Minute)
			w.phase("j1", "running") // its work keeps it
			w.works["linux-1"] = over
			w.pass(20 * time.Second)
			w.phase("j1", view.ResultReleased)
			if got, want := w.steps("j1"), []string{"queued", "granted", "running", "command-gone", "closing", "ended"}; !slices.Equal(got, want) {
				w.Errorf("the steps are %q, want %q", got, want)
			}
		},
		"the caller lives, and dies then": func(w *crew, c *peer) {
			w.works["linux-1"] = over
			w.pass(5 * time.Minute)
			w.phase("j1", "running")
			c.good(wire.KindHold, wire.Hold{ID: "j1"})
			w.beats = nil
			w.pass(80 * time.Second)
			w.phase("j1", "running")
			w.pass(30 * time.Second)
			w.phase("j1", view.ResultReleased)
		},
		"a step works in it": func(w *crew, c *peer) {
			c.good(wire.KindHold, wire.Hold{ID: "j1", Step: "s1"})
			w.beats = []func(){func() { c.good(wire.KindHold, wire.Hold{ID: "j1", Step: "s1"}) }}
			w.works["linux-1"] = over
			w.pass(5 * time.Minute)
			w.phase("j1", "running")
			w.beats = nil
			w.pass(2 * time.Minute)
			w.phase("j1", view.ResultReleased)
		},
		"a container of it works": func(w *crew, _ *peer) {
			w.beats = nil
			w.works["linux-1"] = working(func(w *wire.Work) { w.Over = true })
			w.pass(5 * time.Minute)
			w.phase("j1", "running")
		},
		// Nothing is seen of it any more, and nobody knows an end: that ends the seat too, only later.
		"its work is not there": func(w *crew, _ *peer) {
			w.beats = nil
			w.works["linux-1"] = working(nil)
			w.pass(5 * time.Minute)
			w.works["linux-1"] = nil
			w.pass(13 * time.Minute)
			w.phase("j1", "running")
			w.pass(4 * time.Minute)
			w.phase("j1", view.ResultIdle)
		},
		"another agent says it": func(w *crew, _ *peer) {
			w.beats = nil
			w.works["linux-1"] = working(nil)
			w.works["win-1"], w.works["lab-1"] = over, over
			w.pass(5 * time.Minute)
			w.phase("j1", "running")
		},
		"a job that is not known": func(w *crew, _ *peer) {
			w.works["linux-1"] = []wire.Work{{ID: "j99", Parts: []view.Part{}, Over: true}, {ID: "", Over: true}}
			w.pass(20 * time.Second)
			w.phase("j1", "running")
		},
		"it cannot be stored": func(w *crew, _ *peer) {
			w.beats = nil
			w.works["linux-1"] = working(nil)
			w.pass(2 * time.Minute)
			w.works["linux-1"] = over
			w.files.set(errors.New("no room"), nil)
			w.pass(10 * time.Second)
			w.files.set(nil, nil)
			w.phase("j1", "running")
			w.pass(30 * time.Second)
			w.phase("j1", view.ResultReleased)
		},
	} {
		t.Run(name, func(t *testing.T) {
			work(t, nil, func(d *desk) {
				w := d.staff()
				c := aHeld(w)
				w.works["linux-1"] = working(nil)
				w.pass(10 * time.Second)
				f(w, c)
				for _, m := range d.owner().queue().Machines {
					if m.Refused != "" || m.Closed != nil && !strings.Contains(m.Closed.Why, "stor") {
						t.Errorf("%s: %q, %+v", m.Name, m.Refused, m.Closed)
					}
				}
			})
		})
	}
}
