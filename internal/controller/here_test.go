package controller

import (
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"

	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// An agent hears why its machines take no new job: with the first report of a connection, and once each time it changes.
func TestWhatAnAgentHearsOfItsMachines(t *testing.T) {
	work(t, nil, func(d *desk) {
		w := d.staff()
		o := d.owner()
		a := w.agents["win-1"]
		hears := func(what string, want ...wire.Here) {
			t.Helper()
			time.Sleep(5 * time.Second)
			got := a.good(wire.KindReport, round("win-1", "win-1/wsl")).Here
			for i := range got {
				if at := got[i].Until; !at.IsZero() {
					got[i].Until = at.Truncate(time.Minute) // enough to know which one it is
				}
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s: %+v, want %+v", what, got, want)
			}
		}
		hears("nothing is new")
		o.good(wire.KindPause, wire.Pause{Machine: "win-1", Paused: true, For: 7200})
		until := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Minute)
		hears("paused for a time", wire.Here{Machine: "win-1", ID: "m1", Closed: "paused", Until: until}, wire.Here{Machine: "win-1/wsl", ID: "m2", Closed: "paused", Until: until})
		hears("the same")
		hears("the same again")

		// A new connection knows nothing, and what is said of others is not for it.
		a.Close()
		synctest.Wait()
		a = d.agent("win-1")
		w.agents["win-1"] = a
		hears("a new connection", wire.Here{Machine: "win-1", ID: "m1", Closed: "paused", Until: until}, wire.Here{Machine: "win-1/wsl", ID: "m2", Closed: "paused", Until: until})
		hears("the same")
		o.good(wire.KindPause, wire.Pause{Machine: "linux-1", Paused: true})
		hears("another computer")

		o.good(wire.KindPause, wire.Pause{Machine: "win-1", Paused: true})
		hears("paused without an end", wire.Here{Machine: "win-1", ID: "m1", Closed: "paused"}, wire.Here{Machine: "win-1/wsl", ID: "m2", Closed: "paused"})
		o.good(wire.KindPause, wire.Pause{Machine: "win-1"})
		hears("open", wire.Here{Machine: "win-1", ID: "m1"}, wire.Here{Machine: "win-1/wsl", ID: "m2"})

		// It is said to an agent whose report was not used too: that is when somebody looks.
		o.good(wire.KindPause, wire.Pause{Machine: "win-1/wsl", Paused: true})
		bad := round("win-1", "lab-1")
		if got := a.call(wire.KindReport, bad); got.Code == 0 || len(got.Here) != 2 || got.Here[0].Closed != "" || got.Here[1].Closed != "paused" {
			t.Errorf("a report that is refused: %+v", got)
		}
	})
}

// The first report of an agent opens no machine: it rests. When it does not any more, the agent hears it.
func TestAMachineThatRests(t *testing.T) {
	work(t, nil, func(d *desk) {
		a := d.agent("lab-1")
		var said []string
		for range 20 {
			time.Sleep(5 * time.Second)
			for _, h := range a.good(wire.KindReport, round("lab-1")).Here {
				if !h.Until.IsZero() {
					t.Errorf("%+v", h) // only of a pause somebody has said when it ends
				}
				said = append(said, h.Closed)
			}
		}
		if !slices.Equal(said, []string{"resting", ""}) {
			t.Errorf("%q", said)
		}
	})
}

// Times of day are made anew from the clock of the computer, which somebody sets right now and then. That is no news.
func TestATimeThatShifts(t *testing.T) {
	at := time.Date(2026, 12, 28, 4, 30, 0, 0, time.UTC)
	for shift, want := range map[time.Duration]time.Time{0: at, -time.Second: at, time.Second: at, 3 * time.Second: at.Add(3 * time.Second), -time.Hour: at.Add(-time.Hour)} {
		if got := steady(at.Add(shift), at); !got.Equal(want) {
			t.Errorf("%s later: %s, want %s", shift, got, want)
		}
	}
	if got := steady(time.Time{}, at); !got.IsZero() {
		t.Errorf("none: %s", got)
	}
	if got := steady(at, time.Time{}); !got.Equal(at) {
		t.Errorf("a first one: %s", got)
	}
}

// shifted is the time of a computer whose clock somebody has set, by whole seconds. Only the time of day is another one: nothing else in
// package time can do that. The first word of a time has its seconds above the 30 bits for the nanoseconds.
func shifted(at time.Time, seconds int64) time.Time {
	*(*uint64)(unsafe.Pointer(&at)) += uint64(seconds << 30)
	return at
}

// The clock of the controller moves to and fro over a second. Neither the end of a pause nor the beginning of a job is news then.
func TestAClockThatShiftsIsNoNews(t *testing.T) {
	outside := time.Now() // on the clock of synctest a time has no monotonic reading
	synctest.Test(t, func(t *testing.T) {
		if at := outside; shifted(at, 1).Sub(at) != 0 || shifted(at, 1).Round(0).Sub(at.Round(0)) != time.Second || shifted(at, -1).Round(0).Sub(at.Round(0)) != -time.Second {
			t.Fatal("this version of Go keeps a time in another way")
		}
		var by atomic.Int64
		began := time.Now()
		d := start(t, &folder{}, func(o *Options) {
			o.Now = func() time.Time { return shifted(outside.Add(time.Since(began)), by.Load()) }
		})
		defer d.close()
		w := d.staff()
		o := d.owner()
		o.good(wire.KindPause, wire.Pause{Machine: "win-1", Paused: true, For: 7200})
		c := d.command("one", "win-1")
		id := c.good(wire.KindSubmit, request("a", 1)).Job.ID
		time.Sleep(2 * time.Second)
		c.good(wire.KindHold, wire.Hold{ID: id})
		report := func() []wire.Here {
			return w.agents["win-1"].good(wire.KindReport, round("win-1", "win-1/wsl")).Here
		}
		if got := report(); len(got) != 2 || got[0].Until.IsZero() {
			t.Fatalf("a pause: %+v", got)
		}
		if got := w.agents["linux-1"].hears(wire.KindSeats); len(got) == 0 || !strings.Contains(got[len(got)-1], `"started":"`) {
			t.Fatalf("a job that runs: %q", got)
		}
		for i := range int64(6) {
			by.Store(i % 2)
			time.Sleep(5 * time.Second)
			if got := report(); got != nil {
				t.Errorf("the pause again: %+v", got)
			}
			w.agents["linux-1"].good(wire.KindReport, round("linux-1"))
			// A change elsewhere, after which every agent is looked at. The other one has no room.
			waits := d.command(fmt.Sprint("other ", i), "win-1")
			waits.good(wire.KindSubmit, request(fmt.Sprint("b", i), 62))
			if got := w.agents["linux-1"].hears(wire.KindSeats); len(got) != 0 {
				t.Errorf("the seat again: %q", got)
			}
		}
	})
}

// A seat has the name of its job and since when it works, for those who look at that computer.
func TestTheNameOfASeat(t *testing.T) {
	work(t, nil, func(d *desk) {
		w := d.staff()
		c := d.command("one", "win-1")
		id := c.good(wire.KindSubmit, request("a", 1)).Job.ID
		a := w.agents["linux-1"]
		seats := func() (out []wire.Watch) {
			t.Helper()
			for _, l := range a.hears(wire.KindSeats) {
				out = append(out, parse[wire.Seats](t, l).Seats...)
			}
			return out
		}
		if got := seats(); len(got) != 1 || got[0].ID != id || got[0].Name != "test" || !got[0].Started.IsZero() {
			t.Fatalf("a seat that waits: %+v", got)
		}
		time.Sleep(2 * time.Second)
		began := time.Now()
		c.good(wire.KindHold, wire.Hold{ID: id})
		got := seats()
		if len(got) != 1 || got[0].Started.Sub(began).Abs() > time.Second {
			t.Fatalf("since %s: %+v", began, got)
		}
		w.beats = append(w.beats, func() { c.good(wire.KindHold, wire.Hold{ID: id}) })
		w.pass(2 * time.Minute)
		if again := seats(); len(again) != 0 {
			t.Errorf("the same seat again: %+v", again)
		}
	})
}
