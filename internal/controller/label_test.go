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

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// What people type is the name of a machine or its ID.
func TestAnIDInPlaceOfAName(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := start(t, &folder{}, func(o *Options) {
			r := &o.Conf.Sched.Runners[3]
			r.Exclusive, r.Labels = "lab", append(r.Labels, "lab")
		})
		defer d.close()
		o := d.owner()
		o.good(wire.KindPause, wire.Pause{Machine: "m3", Paused: true})
		if m := o.queue().Machines[2]; m.Name != "linux-1" || m.ID != "m3" || !m.Paused {
			t.Errorf("%+v", m)
		}
		o.good(wire.KindPause, wire.Pause{Machine: "m3"})
		if m := o.queue().Machines[2]; m.Paused {
			t.Error("resume with the ID does nothing")
		}
		o.good(wire.KindAllow, wire.Allow{Machine: "m4", Project: "shop", Until: time.Now().Add(time.Hour)})
		if r := o.queue().Runners[3]; len(r.Allow) != 1 || r.Allow[0].Project != "shop" {
			t.Errorf("%+v", r)
		}
		if a := o.call(wire.KindPause, wire.Pause{Machine: "m9", Paused: true}); a.Code != 2 || !strings.Contains(a.Reason, "m9") {
			t.Errorf("%+v", a)
		}
	})
}

// What an agent says of its computer is shown while it is connected. An agent that does not say it is as good as before.
func TestTheComputerOfAnAgent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := start(t, &folder{}, nil)
		defer d.close()
		o := d.owner()
		a := d.agent("lab-1")
		r := round("lab-1")
		a.good(wire.KindReport, r)
		if m := o.queue().Machines[3]; m.Agent == "" || m.Host != "" || m.Address != "" || m.Addresses != nil {
			t.Errorf("an old agent: %+v", m)
		}
		r.Computer = &wire.Computer{Host: "box", Addresses: []string{"nonsense", "192.0.2.14", "", "fe80::1%\x1b[31m", "198.51.100.14"}}
		a.good(wire.KindReport, r)
		r.Computer = nil // it does not say it every time
		a.good(wire.KindReport, r)
		if m := o.queue().Machines[3]; m.Host != "box" || m.Address != "192.0.2.14" || !reflect.DeepEqual(m.Addresses, []string{"192.0.2.14", "198.51.100.14"}) {
			t.Errorf("%+v", m)
		}
		r.Computer = &wire.Computer{Host: strings.Repeat("x", 254), Addresses: strings.Fields(strings.Repeat("192.0.2.1 ", 9))}
		a.good(wire.KindReport, r)
		if m := o.queue().Machines[3]; m.Host != "" || len(m.Addresses) != wire.MostAddresses {
			t.Errorf("%+v", m)
		}
		a.Close()
		synctest.Wait()
		if m := o.queue().Machines[3]; m.Agent != "" || m.Host != "" || m.Address != "" || m.Addresses != nil {
			t.Errorf("without an agent: %+v", m)
		}

		// The address of the configuration stays, and those of the agent stand beside it. The machine inside has none of its own.
		b, w := round("linux-1"), round("win-1", "win-1/wsl")
		b.Computer = &wire.Computer{Host: "linux-1", Addresses: []string{"198.51.100.13"}}
		w.Computer = &wire.Computer{Host: "WIN-1", Addresses: []string{}}
		d.agent("linux-1").good(wire.KindReport, b)
		d.agent("win-1").good(wire.KindReport, w)
		all := o.queue().Machines
		if m := all[2]; m.Address != "192.0.2.13" || !reflect.DeepEqual(m.Addresses, []string{"198.51.100.13"}) {
			t.Errorf("%+v", m)
		}
		if m := all[0]; m.Host != "WIN-1" || m.Address != "" || m.Addresses == nil {
			t.Errorf("%+v", m)
		}
		if m := all[1]; m.Host != "" || m.Addresses != nil || m.Agent == "" {
			t.Errorf("%+v", m)
		}
	})
}

// Whether direct connections are on is what the last report says. An old agent does not say it, and then they count as off.
func TestDirectOfAnAgent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := start(t, &folder{}, nil)
		defer d.close()
		o := d.owner()
		a := d.agent("win-1")
		for i, on := range []bool{false, true, false, true} {
			r := round("win-1", "win-1/wsl")
			r.Direct = on
			a.good(wire.KindReport, r)
			if m := o.queue().Machines; m[0].Direct != on || m[1].Direct || m[2].Direct {
				t.Errorf("report %d: %v, inside %v, another one %v; want %v", i+1, m[0].Direct, m[1].Direct, m[2].Direct, on)
			}
		}
		a.Close()
		synctest.Wait()
		if m := o.queue().Machines[0]; m.Agent != "" || m.Direct {
			t.Errorf("nobody is connected: %+v", m)
		}
	})
}

// A machine that is off ends its jobs after 5 seconds in which nothing else was seen, however often the agent looks.
func TestOffLastsAsLongInFastRounds(t *testing.T) {
	for _, every := range []time.Duration{100 * time.Millisecond, time.Second, 5 * time.Second} {
		t.Run(every.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := start(t, &folder{}, func(o *Options) { o.Conf.Timing.Refresh = every })
				defer d.close()
				w := d.staff()
				s := request("a", 1)
				s.Runner = "wsl"
				id := d.command("one", "win-1").good(wire.KindSubmit, s).Job.ID
				d.phase(id, "granted")
				says := func(off bool) view.Machine {
					r := round("win-1", "win-1/wsl")
					if off {
						r = round("win-1")
						r.NotRunning = []string{"win-1/wsl"}
					}
					w.agents["win-1"].good(wire.KindReport, r)
					return d.owner().queue().Machines[1]
				}
				// A hiccup: off for a moment, and back.
				if m := says(true); m.Open || m.Closed == nil {
					t.Errorf("it is open: %+v", m)
				}
				time.Sleep(every)
				says(false)
				time.Sleep(every)
				for gone := time.Duration(0); gone <= 5*time.Second; gone += every {
					d.phase(id, "granted")
					if m := says(true); m.Open {
						t.Errorf("open after %s", gone)
					}
					time.Sleep(every)
				}
				d.phase(id, view.ResultLost)
			})
		})
	}
}

// A program can be newer than the controller that it talks to: what that one does not know is skipped.
func TestAReportWithMoreThanIsKnown(t *testing.T) {
	work(t, nil, func(d *desk) {
		more := struct {
			wire.Report
			Later map[string]any `json:"later"`
		}{round("lab-1"), map[string]any{"x": []int{1}}}
		if d.agent("lab-1").good(wire.KindReport, more); d.owner().queue().Machines[3].Read.IsZero() {
			t.Error("its numbers do not count")
		}
	})
}

// The ping of an agent is shown while something comes from it. A connection that is half dead looks as a lost one once the machine closes.
func TestThePingOfAnAgent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := start(t, &folder{}, nil)
		defer d.close()
		o := d.owner()
		see := func(what string, lost bool, ping float64, connected int) {
			t.Helper()
			a := o.queue()
			m, got := a.Machines[0], 0.0
			if m.Ping != nil {
				got = *m.Ping
			}
			if n, _ := a.Agents(); m.Lost != lost || a.Machines[1].Lost != lost || a.Machines[1].Ping != nil || got != ping || n != connected {
				t.Errorf("%s: lost %v and %v, ping %v, %d connected", what, m.Lost, a.Machines[1].Lost, got, n)
			}
		}
		see("no agent", true, 0, 0)
		a := d.agent("win-1")
		see("just here", false, 0, 1)
		r := round("win-1", "win-1/wsl")
		if got := a.good(wire.KindReport, r); got.Took < 1 {
			t.Errorf("the answer says %d", got.Took)
		}
		see("an old agent", false, 0, 1)
		for _, wrong := range []int64{-5, time.Hour.Microseconds()} {
			r.Ping = wrong
			a.good(wire.KindReport, r)
			see("nonsense", false, 0, 1)
		}
		r.Ping = 1234
		a.good(wire.KindReport, r)
		see("known", false, 1.234, 1)
		time.Sleep(15 * time.Second)
		see("not yet too long ago", false, 1.234, 1)
		time.Sleep(d.o.Conf.Timing.Tick + time.Second)
		see("half dead", true, 0, 0)
		a.good(wire.KindReport, r)
		see("back", false, 1.234, 1)
		r.Readings[0].Total.CPU = -1 // refused
		for range 20 {
			time.Sleep(time.Second)
			a.refused(wire.KindReport, r, 2, "")
		}
		see("its reports are refused", false, 1.234, 1)
		a.Close()
		synctest.Wait()
		see("gone", true, 0, 0)
	})
}

// An agent whose reports cannot be stored is not lost, also when another one comes and the time on the screen goes on.
func TestAFullDiskLosesNoAgent(t *testing.T) {
	work(t, nil, func(d *desk) {
		a, r := d.agent("win-1"), round("win-1", "win-1/wsl")
		a.good(wire.KindReport, r)
		d.files.set(errors.New("full"), nil)
		r.Ping = 700
		for range 7 * 60 {
			time.Sleep(time.Second)
			a.call(wire.KindReport, r)
		}
		if got := a.call(wire.KindReport, r); got.Code != 69 {
			t.Fatalf("it was stored: %+v", got)
		}
		d.agent("linux-1")
		all := d.owner().queue()
		if n, _ := all.Agents(); n != 2 || all.Machines[0].Lost || all.Machines[2].Lost || all.Machines[0].Ping == nil {
			t.Errorf("%d connected: %+v", n, all.Machines[0])
		}
	})
}

// Only the answer to a report says how long the controller had it: all of that time, also while it waited for the disk.
func TestHowLongAReportTook(t *testing.T) {
	work(t, nil, func(d *desk) {
		a, r := d.agent("win-1"), round("win-1", "win-1/wsl")
		a.good(wire.KindReport, r)
		block := make(chan struct{})
		d.files.set(nil, block)
		o := d.owner()
		o.say(wire.KindPause, 1, wire.Pause{Machine: "lab-1", Paused: true})
		synctest.Wait()
		time.AfterFunc(80*time.Millisecond, func() { close(block) })
		if got := a.good(wire.KindReport, r); got.Took != 80_000 {
			t.Errorf("%d", got.Took)
		}
		var got wire.Answer
		if err := json.Unmarshal(o.expect(wire.KindAnswer).Body, &got); err != nil || got.Took != 0 {
			t.Errorf("the answer to a pause: %+v, %v", got, err)
		}
	})
}

// What an agent says of its drives is shown. A list that makes no sense is left out whole, and refuses nothing.
func TestTheDrivesOfAMachine(t *testing.T) {
	work(t, nil, func(d *desk) {
		a, o := d.agent("lab-1"), d.owner()
		free := func(n int64) *int64 { return &n }
		good := []view.Drive{{Name: "home", Kind: "nvme", Size: 9, Free: free(0)}, {Name: "data", Kind: "hdd", Gone: true}, {Name: "x-1", Size: 9, Free: free(7)}}
		says := func(list []view.Drive) view.Machine {
			t.Helper()
			r := round("lab-1")
			r.Readings[0].Drives = list
			a.good(wire.KindReport, r)
			m := o.queue().Machines[3]
			if m.Refused != "" || m.Disk == nil || *m.Disk != 100<<30 {
				t.Errorf("%+v: %+v", list, m)
			}
			return m
		}
		if m := says(nil); m.Drives != nil {
			t.Errorf("without a list: %+v", m.Drives)
		}
		if m := says(good); !reflect.DeepEqual(m.Drives, good) {
			t.Errorf("got %+v, want %+v", m.Drives, good)
		}
		many := func(n int) (list []view.Drive) {
			for i := range n {
				list = append(list, view.Drive{Name: fmt.Sprint("n", i), Size: 9, Free: free(1)})
			}
			return list
		}
		if m := says(many(16)); len(m.Drives) != 16 {
			t.Errorf("%d of 16", len(m.Drives))
		}
		for what, list := range map[string][]view.Drive{
			"too many": many(17), "no name": {{Size: 9, Free: free(1)}}, "a long name": {{Name: strings.Repeat("x", 17), Size: 9, Free: free(1)}},
			"an order for the terminal": {{Name: "d\x1b[2J", Size: 9, Free: free(1)}}, "a name that is a kind": {{Name: "ssd", Size: 9, Free: free(1)}},
			"a name twice": {good[2], good[2]}, "a kind that nobody knows": {{Name: "d", Kind: "\x1b[31m", Size: 9, Free: free(1)}},
			"less than nothing is free": {{Name: "d", Size: 9, Free: free(-1)}}, "a negative size": {{Name: "d", Size: -9, Free: free(1)}},
			"no size": {{Name: "d", Free: free(1)}}, "not how much is free": {{Name: "d", Size: 9}},
		} {
			says(good)
			if m := says(append([]view.Drive{good[0]}, list...)); m.Drives != nil {
				t.Errorf("%s: %+v", what, m.Drives)
			}
		}
		if m := says([]view.Drive{{Name: "d", Gone: true, Size: -5, Free: free(-5)}}); len(m.Drives) != 1 || !m.Drives[0].Gone || m.Drives[0].Size != 0 || m.Drives[0].Free != nil {
			t.Errorf("one that is gone has no numbers: %+v", m.Drives)
		}

		// While the machine cannot be read, nobody knows which are there: what was seen last would say that they are.
		says(good)
		r := round()
		r.Troubles = []wire.Trouble{{Machine: "lab-1", Reason: "cannot be read: none of its drives for jobs is there: home, data"}}
		a.good(wire.KindReport, r)
		if m := o.queue().Machines[3]; m.Open || m.Closed == nil || !strings.Contains(m.Closed.Why, "home, data") || m.Drives != nil {
			t.Errorf("%+v, %+v", m, m.Closed)
		}
		if m := says(good); m.Closed != nil && m.Closed.Kind == "trouble" {
			t.Errorf("the trouble stays: %+v", m.Closed)
		} else if len(m.Drives) != 3 {
			t.Errorf("they are back: %+v", m.Drives)
		}
		r = round("lab-1") // read, and closed for something else
		r.Readings[0].Drives, r.Troubles = good, r.Troubles[:0]
		r.Troubles = append(r.Troubles, wire.Trouble{Machine: "lab-1", Reason: "something else"})
		a.good(wire.KindReport, r)
		if m := o.queue().Machines[3]; m.Open || len(m.Drives) != 3 {
			t.Errorf("a machine that was read: %+v", m)
		}
	})
}

// A computer that has lost all its drives takes no further job, and the one that has a seat keeps it.
func TestASeatOutlivesTheDrives(t *testing.T) {
	work(t, nil, func(d *desk) {
		w := d.staff()
		c := d.command("c1", "win-1")
		if a := c.good(wire.KindSubmit, request("a", 1)); a.Seat == nil {
			t.Fatalf("no seat: %+v", a)
		}
		gone := round()
		gone.Troubles = []wire.Trouble{{Machine: "linux-1", Reason: "cannot be read: none of its drives for jobs is there: d, e"}}
		w.silent["linux-1"] = true // it says this in place of its round
		w.beats = []func(){func() { c.good(wire.KindHold, wire.Hold{ID: "j1"}) }}
		for range 24 {
			w.pass(5 * time.Second)
			w.agents["linux-1"].good(wire.KindReport, gone)
		}
		q := d.owner().queue()
		if m := q.Machines[2]; m.Name != "linux-1" || m.Open || m.Closed == nil || !strings.Contains(m.Closed.Why, "d, e") || len(q.Running) != 1 || q.Running[0].ID != "j1" {
			t.Errorf("%+v, %+v, %d run", m, m.Closed, len(q.Running))
		}
		if a := c.good(wire.KindSubmit, request("b", 1)); a.Seat != nil {
			t.Errorf("another job has a seat: %+v", a.Seat)
		}
		w.silent["linux-1"] = false
		w.pass(70 * time.Second)
		if q := d.owner().queue(); !q.Machines[2].Open || len(q.Running) == 0 || q.Running[0].ID != "j1" {
			t.Errorf("a drive is back: %+v, %d run", q.Machines[2].Closed, len(q.Running))
		}
	})
}
