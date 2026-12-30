package controller

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// A mark closes a machine and the one inside it from the next tick on, and nothing but its end opens them: no dmc resume, no restart, no
// start without the machine, and no folder that cannot be read.
func TestAMarkClosesAMachine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		config := filepath.Join(t.TempDir(), "machines.toml")
		mark := filepath.Join(filepath.Dir(config), "machines.d", conf.MarkName("win-1"))
		if err := os.Mkdir(filepath.Dir(mark), 0o700); err != nil {
			t.Fatal(err)
		}
		var mu sync.Mutex
		var unreadable error // guarded by mu
		breaks := func(err error) {
			mu.Lock()
			defer mu.Unlock()
			unreadable = err
		}
		files := &folder{}
		with := func(change func(o *Options), do func(d *desk)) {
			t.Helper()
			d := start(t, files, func(o *Options) {
				o.Untested = func() ([]string, error) {
					mu.Lock()
					defer mu.Unlock()
					if unreadable != nil {
						return nil, unreadable
					}
					return conf.Untested(config)
				}
				if change != nil {
					change(o)
				}
			})
			defer d.close()
			do(d)
		}
		is := func(d *desk, what string, untested bool) {
			t.Helper()
			for i, m := range d.owner().queue().Machines[:2] {
				closed := m.Closed != nil && m.Closed.Kind == "untested" && m.Closed.Machine == "win-1"
				if closed != untested || m.Open == untested || m.Untested != (untested && i == 0) {
					t.Errorf("%s: %s is open %v, untested %v, %+v", what, m.Name, m.Open, m.Untested, m.Closed)
				}
			}
		}
		with(nil, func(d *desk) {
			w, c := d.staff(), d.command("c1", "win-1")
			r := request("a", 1)
			r.Runner = "wsl"
			c.good(wire.KindSubmit, r)
			c.good(wire.KindHold, wire.Hold{ID: "j1"})
			if err := os.WriteFile(mark, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			w.pass(5 * time.Second)
			is(d, "after a tick", true)
			if d.job("j1").Phase != "running" {
				t.Errorf("what runs goes on: %+v", d.job("j1"))
			}
			r.Key = "b"
			if a := c.good(wire.KindSubmit, r); a.Seat != nil {
				t.Error("an untested machine takes a job")
			}
			o := d.owner()
			o.good(wire.KindPause, wire.Pause{Machine: "win-1", Paused: true, For: 20})
			o.good(wire.KindPause, wire.Pause{Machine: "win-1"})
			o.good(wire.KindPause, wire.Pause{Machine: "win-1", Paused: true, For: 20})
			is(d, "with a pause of the owner", true)
			w.pass(25 * time.Second)
			is(d, "after dmc resume, and after a pause that has ended by itself", true)
			breaks(errors.New("the disk is broken"))
			w.pass(15 * time.Second)
			is(d, "while the folder cannot be read", true)
			breaks(nil)
			w.pass(5 * time.Second)
			said := 0
			for _, l := range d.logs {
				if strings.Contains(l, "the disk is broken") {
					said++
				}
			}
			if said != 1 {
				t.Errorf("it was said %d times: %q", said, d.logs)
			}
			c.good(wire.KindDone, wire.Done{ID: "j1"})
			c.good(wire.KindCancel, wire.One{ID: "j2"})
			w.pass(20 * time.Second)
		})
		again := func(what string) {
			t.Helper()
			with(nil, func(d *desk) {
				w := &crew{desk: d, agents: map[string]*peer{}, works: map[string][]wire.Work{}, silent: map[string]bool{}}
				for _, name := range []string{"win-1", "linux-1", "lab-1"} {
					w.agents[name] = d.agent(name)
				}
				w.pass(3 * time.Minute)
				is(d, what, true)
			})
		}
		again("after a restart")
		with(func(o *Options) {
			o.Conf = without("win-1/wsl")
			o.Conf.Sched.Machines[0].Name = "win-9"
			o.Conf.Sched.Runners = nil
		}, func(d *desk) {
			d.owner().good(wire.KindPause, wire.Pause{Machine: "win-9", Paused: true}) // something is stored without it
		})
		again("after a start without the machine")

		broken := errors.New("the disk is broken")
		if _, err := New(Options{Conf: office(), Store: files, Version: "0.2.0", Now: time.Now, Untested: func() ([]string, error) { return nil, broken }}); err == nil || !strings.Contains(err.Error(), "the disk is broken") {
			t.Errorf("a start without knowing it: %v", err)
		}
		for _, saved := range []*folder{files, {}} { // before anybody can ask for something
			c, err := New(Options{Conf: office(), Store: saved, Version: "0.2.0", Now: time.Now, Untested: func() ([]string, error) { return conf.Untested(config) }})
			if err != nil {
				t.Fatal(err)
			}
			if m := c.now.Load().State.Machines()[0]; !m.Untested {
				t.Errorf("from the start: %+v", m)
			}
		}
		files.last = nil
		again("without a stored state")
		if err := os.Remove(mark); err != nil {
			t.Fatal(err)
		}
		with(nil, func(d *desk) {
			d.staff()
			is(d, "without the mark", false)
		})
	})
}

// An agent hears that kind like every other, so that the tray and dmc-agent status can say it.
func TestAnAgentHearsThatItIsUntested(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := start(t, &folder{}, func(o *Options) { o.Untested = func() ([]string, error) { return []string{"win-1"}, nil } })
		defer d.close()
		a := d.agent("win-1")
		time.Sleep(5 * time.Second)
		if got := a.good(wire.KindReport, round("win-1", "win-1/wsl")).Here; len(got) != 2 || got[0].Closed != "untested" || got[1].Closed == "" {
			t.Errorf("%+v", got)
		}
	})
}

// A machine that is only measured can have a mark, for the case that somebody writes a runner for it. Until then there is nothing to test.
func TestAMarkOfAMeasuredMachine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, runner := range []bool{false, true} {
			var mu sync.Mutex
			var marks []string // guarded by mu
			d := start(t, &folder{}, func(o *Options) {
				o.Untested = func() ([]string, error) {
					mu.Lock()
					defer mu.Unlock()
					return marks, nil
				}
				o.Conf.Sched.Runners = slices.DeleteFunc(o.Conf.Sched.Runners, func(r sched.RunnerConfig) bool {
					return r.Machine == "win-1" || r.Machine == "lab-1" && !runner // the one inside win-1 stays
				})
			})
			w := d.staff()
			mu.Lock()
			marks = []string{"win-1", "lab-1"}
			mu.Unlock()
			w.pass(5 * time.Second)
			for _, m := range d.owner().queue().Machines {
				want := m.Name == "win-1" || m.Name == "lab-1" && runner
				if m.Untested != want || m.Open != (m.Name == "linux-1" || m.Name == "lab-1" && !runner) {
					t.Errorf("runner %v: %s is open %v, untested %v, %+v", runner, m.Name, m.Open, m.Untested, m.Closed)
				}
			}
			d.close()
		}
	})
}
