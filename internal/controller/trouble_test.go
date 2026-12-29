package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"

	"github.com/FireStarsSoft/DevMachinesController/internal/site"
	"github.com/FireStarsSoft/DevMachinesController/internal/store"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// worked is one job that works on linux-1 and one that waits for its place, each with its command.
func worked(w *crew) (holder, waiter *peer) {
	holder, waiter = w.command("c1", "win-1"), w.command("c2", "win-1")
	holder.good(wire.KindSubmit, request("a", 40))
	holder.good(wire.KindHold, wire.Hold{ID: "j1"})
	if a := waiter.good(wire.KindSubmit, request("b", 40)); a.Seat != nil {
		w.Fatal("both have a seat")
	}
	return holder, waiter
}

// alive makes sure that neither the seat nor the place was lost meanwhile, and that the commands still can come back.
func alive(d *desk) {
	d.Helper()
	time.Sleep(time.Minute) // the time to come back is longer
	holder, waiter := d.command("c1", "win-1"), d.command("c2", "win-1")
	if a := holder.good(wire.KindHold, wire.Hold{ID: "j1"}); a.Seat == nil {
		d.Errorf("the seat: %+v", a)
	}
	if a := waiter.good(wire.KindWait, wire.Wait{ID: "j2", Runs: true}); a.Seat != nil || a.Job.Phase != "queued" {
		d.Errorf("the ticket: %+v", a)
	}
	if got := d.steps("j1"); slices.Contains(got, commandGone) || slices.Contains(got, "ended") {
		d.Errorf("the steps of the seat are %q", got)
	}
	if got := d.steps("j2"); slices.Contains(got, "parked") {
		d.Errorf("the steps of the ticket are %q", got)
	}
}

// The computer sleeps, or the disk does not answer. All signs of that time are too old when they are read, which says nothing about the
// commands.
func TestStandingStillForTenMinutes(t *testing.T) {
	work(t, nil, func(d *desk) {
		worked(d.staff())
		block := make(chan struct{})
		d.files.set(nil, block)
		d.owner().say(wire.KindPause, 1, wire.Pause{Machine: "lab-1", Paused: true})
		time.Sleep(10 * time.Minute)
		close(block)
		d.files.set(nil, nil)
		synctest.Wait()
		alive(d)
		for _, m := range d.owner().queue().Machines {
			if m.Open {
				t.Errorf("%s is open, and nobody has read it since", m.Name)
			}
		}
	})
}

func TestADiskThatFailsForTenMinutes(t *testing.T) {
	work(t, nil, func(d *desk) {
		w := d.staff()
		holder, waiter := worked(w)
		d.files.set(errors.New("no space"), nil)
		codes := map[int]bool{}
		w.beats = []func(){
			func() { codes[holder.call(wire.KindHold, wire.Hold{ID: "j1"}).Code] = true },
			func() { codes[waiter.call(wire.KindWait, wire.Wait{ID: "j2", Runs: true}).Code] = true },
		}
		c := d.command("c3", "win-1")
		for end := time.Now().Add(10 * time.Minute); time.Now().Before(end); {
			time.Sleep(5 * time.Second)
			for _, name := range []string{"win-1", "linux-1", "lab-1"} {
				w.agents[name].call(wire.KindReport, round(name)) // some of them are refused
			}
			if w.sent++; w.sent%6 == 0 {
				for _, beat := range w.beats {
					beat()
				}
				if a := c.call(wire.KindSubmit, request("c", 1)); a.Code != 69 || a.Seat != nil || !strings.Contains(a.Reason, "cannot store: no space") {
					t.Fatalf("a job without a disk: %+v", a)
				}
			}
		}
		for code := range codes {
			if code != 0 && code != 69 {
				t.Errorf("a sign was answered with %d", code)
			}
		}
		if q := d.owner().queue(); q.Controller.Trouble != "cannot store: no space" || len(q.Running) != 1 {
			t.Errorf("trouble %q, %d run", q.Controller.Trouble, len(q.Running))
		}
		d.files.set(nil, nil)
		time.Sleep(5 * time.Second)
		synctest.Wait()
		alive(d)
		if q := d.owner().queue(); q.Controller.Trouble != "" {
			t.Errorf("trouble %q", q.Controller.Trouble)
		}
	})
}

func TestAFullDisk(t *testing.T) {
	work(t, nil, func(d *desk) {
		w := d.staff()
		d.files.let(func() { d.files.full = true })
		w.pass(5 * time.Second)
		lines := func() int {
			return len(read[store.Event](t, d.files, store.Events)) + len(read[store.Load](t, d.files, store.Minutes))
		}
		before := lines()
		c := d.command("c1", "win-1")
		if a := c.good(wire.KindSubmit, request("a", 1)); a.Seat == nil || len(seatsIn(t, d.files)) != 1 {
			t.Errorf("the state is not stored any more: %+v", a)
		}
		c.good(wire.KindHold, wire.Hold{ID: "j1"})
		c.good(wire.KindDone, wire.Done{ID: "j1", Exit: exit(0)})
		w.pass(2 * time.Minute)
		if after := lines(); after != before {
			t.Errorf("%d lines were written", after-before)
		}
		if q := d.owner().queue(); q.Controller.Trouble != "less than 200 MB are free: no history is written" {
			t.Errorf("trouble %q", q.Controller.Trouble)
		}
		d.files.let(func() { d.files.full = false })
		w.pass(10 * time.Second)
		if j := read[map[string]any](t, d.files, store.Jobs); len(j) != 1 || lines() <= before {
			t.Errorf("after there is room again: %v, %d lines more", j, lines()-before)
		}
		if q := d.owner().queue(); q.Controller.Trouble != "" {
			t.Errorf("trouble %q", q.Controller.Trouble)
		}
	})
}

func TestAHotController(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := start(t, &folder{}, func(o *Options) { o.Conf.Here = "lab-1" })
		defer d.close()
		a, o := d.agent("lab-1"), d.owner()
		say := func(temp float64) {
			r := round("lab-1")
			r.Readings[0].TempC = temp
			a.good(wire.KindReport, r)
		}
		age := func() time.Duration { return time.Since(o.queue().Made).Round(time.Second) }
		say(84)
		age()
		time.Sleep(3 * time.Second)
		say(84)
		if got := age(); got != 0 {
			t.Errorf("at 84 degrees it is %s old", got)
		}
		say(85)
		time.Sleep(10 * time.Second)
		if got := age(); got < 10*time.Second {
			t.Errorf("at 85 degrees it was made again after %s", 10*time.Second-got)
		}
		time.Sleep(6 * time.Second)
		if got := age(); got > 5*time.Second {
			t.Errorf("it is %s old", got)
		}
		time.Sleep(3 * time.Second)
		say(85)
		var v view.Answer
		json.Unmarshal(o.ask(wire.KindRead, site.Seats).View, &v) // dmc agent add and remove decide by it
		if got, old := time.Since(v.Made).Round(time.Second), age(); got != 0 || old < 3*time.Second {
			t.Errorf("the seats are %s old, and the overview %s", got, old)
		}
	})
}

// asleep is the time t after a sleep of d in which the monotonic clock stood still, as it does on Linux.
func asleep(at time.Time, d time.Duration) time.Time {
	later := at
	// The first word of a time with a monotonic reading has the seconds of the wall clock from bit 30 on.
	*(*uint64)(unsafe.Pointer(&later)) += uint64(d/time.Second) << 30
	if later.Sub(at) != 0 || later.Round(0).Sub(at.Round(0)) != d {
		panic(fmt.Sprintf("this Go keeps a time in another way: %s is %s after %s", later, later.Sub(at), at))
	}
	return later
}

// After a sleep the readings from before it are worth nothing, also where the monotonic clock does not know of it.
func TestASleepThatOnlyTheWallClockShows(t *testing.T) {
	for _, c := range []struct {
		slept  time.Duration
		resets bool
	}{{30 * time.Second, false}, {10 * time.Minute, true}} { // times.late is 35 s
		real := time.Now() // the time of synctest has no monotonic reading
		synctest.Test(t, func(t *testing.T) {
			var slept atomic.Int64
			begin := time.Now()
			d := start(t, &folder{}, func(o *Options) {
				o.Now = func() time.Time { return asleep(real.Add(time.Since(begin)), time.Duration(slept.Load())) }
			})
			defer d.close()
			worked(d.staff())
			slept.Store(int64(c.slept))
			p := d.command("c3", "win-1")
			r := request("k", 1)
			r.Runner = "win-1"
			if a := p.good(wire.KindSubmit, r); (a.Seat == nil) != c.resets {
				t.Errorf("after %s the first one gets the seat %+v: %s", c.slept, a.Seat, a.Job.Why)
			}
			n := d.now.Load().State
			time.Sleep(5 * time.Second)
			synctest.Wait()
			if again := d.now.Load().State; again.Now().Sub(n.Now()) != 5*time.Second {
				t.Errorf("%s of the count in 5 seconds", again.Now().Sub(n.Now()))
			}
			alive(d)
		})
	}
}

// One that was replaced and never heard of it must not run the work a second time.
func TestAReplacedCommandDoesNotRunTheWorkAgain(t *testing.T) {
	work(t, nil, func(d *desk) {
		w := d.staff()
		f, a := d.command("f", "win-1"), d.command("a", "win-1")
		f.good(wire.KindSubmit, request("f", 40))
		f.good(wire.KindHold, wire.Hold{ID: "j1"})
		a.good(wire.KindSubmit, request("k", 40))
		a.Close()
		b := d.command("b", "win-1")
		b.good(wire.KindWait, wire.Wait{ID: "j2", Runs: true})
		f.good(wire.KindDone, wire.Done{ID: "j1"})
		w.pass(15 * time.Second)
		b.good(wire.KindHold, wire.Hold{ID: "j2"})
		b.Close()
		w.works["linux-1"] = seen1("j2", "shop-j2")
		w.pass(2 * time.Minute)
		a = d.command("a", "win-1")
		a.refused(wire.KindWait, wire.Wait{ID: "j2", Runs: true}, 75, "has taken the place")
		a.refused(wire.KindHold, wire.Hold{ID: "j2"}, 75, "has taken the place")
		d.command("b", "win-1").good(wire.KindHold, wire.Hold{ID: "j2"})
	})
}

// One that got the seat, was cut off before it could say so, and was followed by another one: also when that one is cut off too it must
// not run the work a second time, and nothing that it says gives the seat back.
func TestAFollowedCommandDoesNotRunTheWorkAgain(t *testing.T) {
	work(t, nil, func(d *desk) {
		w := d.staff()
		b := d.command("b", "win-1")
		if a := b.good(wire.KindSubmit, request("k", 40)); a.Seat == nil {
			t.Fatalf("no seat: %+v", a.Job)
		}
		b.Close()
		w.pass(2 * time.Minute)
		c := d.command("c", "win-1")
		c.good(wire.KindWait, wire.Wait{ID: "j1", Runs: true})
		c.good(wire.KindHold, wire.Hold{ID: "j1"})
		w.works["linux-1"] = seen1("j1", "shop-j1")

		late := func(end int) {
			t.Helper()
			b := d.command("b", "win-1")
			defer b.Close()
			b.refused(wire.KindWait, wire.Wait{ID: "j1", Runs: true}, 75, "has taken the place")
			b.refused(wire.KindHold, wire.Hold{ID: "j1"}, 75, "has taken the place")
			b.good(wire.KindLeave, wire.One{ID: "j1"})
			if a := b.call(wire.KindDone, wire.Done{ID: "j1", Exit: exit(0)}); a.Code != end {
				t.Errorf("its end: code %d, %s; want %d", a.Code, a.Reason, end)
			}
			d.phase("j1", "running")
		}
		late(5)
		c.Close()
		w.pass(2 * time.Minute)
		if j := d.job("j1"); j.Command {
			t.Fatalf("somebody is there: %+v", j)
		}
		late(0)
		d.command("c", "win-1").good(wire.KindHold, wire.Hold{ID: "j1"})
	})
}
