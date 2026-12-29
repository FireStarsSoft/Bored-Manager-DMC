package controller

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/site"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// unit is the service of this controller, for the half of dmc agent add beside it.
type unit struct {
	d        *desk
	restarts int
}

func (u *unit) Runs(context.Context) error                         { return nil }
func (u *unit) Restart(context.Context) error                      { u.restarts++; return nil }
func (u *unit) Pause(context.Context, string, time.Duration) error { return nil }
func (u *unit) Look(context.Context) (*view.Answer, error) {
	a := u.d.allSeats()
	return &a, nil
}

// allSeats asks as dmc agent add and remove do.
func (d *desk) allSeats() (a view.Answer) {
	d.Helper()
	o := d.owner()
	defer o.Close()
	if err := json.Unmarshal(o.good(wire.KindRead, site.Seats).View, &a); err != nil {
		d.Fatal(err)
	}
	return a
}

// alone is the work of a command of dmc run --there whose dmc run is gone: its agent says how it stands, and has nothing to measure for it.
func alone(id string, change func(*wire.Work)) wire.Work {
	w := wire.Work{ID: id, Parts: []view.Part{{Kind: view.PartHeld, Name: "dmc-shop-" + id}}, Heard: time.Now().Add(-time.Hour).UTC().Truncate(time.Second)}
	if change != nil {
		change(&w)
	}
	return w
}

func isSuspended(w *wire.Work) {
	w.Suspended, w.Ends = w.Heard.Add(30*time.Minute), w.Heard.Add(24*time.Hour)
}

// Whatever makes this controller refuse to start without a machine is in its answer about the queue, and dmc agent add beside it sees it there: a
// seat where nothing has begun, one at work, one whose command is gone, one whose command goes on without its dmc run or is suspended or lost, and
// one whose work comes to its end. A job that only waits is no reason.
func TestEverySeatThatForbidsAStart(t *testing.T) {
	const rest = `
[node.win-1]
id = "m1"
kind = "windows"
reserve = { cpu = 2, ram = 10, commit = 10 }
[node."win-1/wsl"]
id = "m2"
kind = "wsl-vm"
parent = "win-1"
reserve = { cpu = 2, ram = 2 }
[node.lab-1]
id = "m4"
kind = "linux"
reserve = { cpu = 2, ram = 2 }
[runner.lab-1]
node = "lab-1"
labels = ["linux"]
ssh = "lab-1"
`
	const its = `
[node.linux-1]
id = "m3"
kind = "linux"
reserve = { cpu = 2, ram = 2 }
[runner.linux-1]
node = "linux-1"
labels = ["linux"]
ssh = "linux-1"
`
	seat := func(w *crew) *peer {
		c := w.command("c1", "win-1")
		c.good(wire.KindSubmit, request("k", 40))
		return c
	}
	holds := func(w *crew) *peer {
		c := seat(w)
		c.good(wire.KindHold, wire.Hold{ID: "j1"})
		return c
	}
	for name, c := range map[string]struct {
		does  func(w *crew)
		phase string
		seat  bool
	}{
		"granted":             {func(w *crew) { seat(w) }, "granted", true},
		"running":             {func(w *crew) { holds(w) }, "running", true},
		"the command is gone": {func(w *crew) { holds(w).Close(); w.pass(10 * time.Minute) }, "running", true},
		"the agent is silent": {func(w *crew) { holds(w).Close(); w.silent["linux-1"] = true; w.pass(time.Hour) }, "running", true},
		"held": {func(w *crew) {
			holds(w).Close()
			w.works["linux-1"] = []wire.Work{alone("j1", nil)}
			w.pass(time.Hour)
		}, "running", true},
		"suspended": {func(w *crew) {
			holds(w).Close()
			w.works["linux-1"] = []wire.Work{alone("j1", isSuspended)}
			w.pass(time.Hour)
		}, "running", true},
		"lost": {func(w *crew) { // nothing works any more, and nobody has said an end
			holds(w).Close()
			w.works["linux-1"] = []wire.Work{alone("j1", nil)}
			w.pass(time.Hour)
			w.works["linux-1"] = nil
			w.pass(10 * time.Minute)
		}, "running", true},
		"closing": {func(w *crew) { holds(w).good(wire.KindDone, wire.Done{ID: "j1", Exit: exit(0)}) }, "closing", true},
		"over": {func(w *crew) {
			holds(w).good(wire.KindDone, wire.Done{ID: "j1", Exit: exit(0)})
			w.pass(time.Minute)
		}, view.ResultFinished, false},
		"queued": {func(w *crew) {
			w.silent["linux-1"] = true
			w.pass(5 * time.Minute)
			seat(w)
		}, "queued", false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			config, file := filepath.Join(dir, "machines.toml"), filepath.Join(dir, "machines.d", "linux-1.toml")
			write := func(path, text string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			read := func() *conf.Machines {
				t.Helper()
				m, err := conf.LoadMachines(config)
				if err != nil {
					t.Fatal(err)
				}
				m.Timing = timing()
				return m
			}
			write(config, rest)
			write(file, its)
			synctest.Test(t, func(t *testing.T) {
				d := start(t, &folder{}, func(o *Options) { o.Conf = read() })
				defer d.close()
				c.does(d.staff())
				d.phase("j1", c.phase)

				if err := os.Remove(file); err != nil { // by hand, and he has not restarted the controller
					t.Fatal(err)
				}
				u := &unit{d: d}
				s := &site.Site{Config: config, Door: filepath.Join(dir, "door.toml"), Agents: dir, Socket: filepath.Join(dir, "door.sock"), Service: u, Back: time.Second}
				p := conf.Propose("linux-9", view.KindLinux)
				p.ID = "m9"
				a := s.Answer(context.Background(), site.Ask{Want: site.Put, Machine: "linux-9", New: true, Plan: &p})
				_, err := New(Options{Conf: read(), Store: d.files, Now: time.Now})
				if !c.seat {
					if err != nil || u.restarts == 0 {
						t.Errorf("no job has a seat: %v, %d restarts, %+v", err, u.restarts, a)
					}
					return
				}
				if err == nil || err.Error() != "j1 has a seat on linux-1, which is not configured any more" {
					t.Errorf("it starts: %v", err)
				}
				if a.OK || !a.Back || !strings.HasPrefix(a.Why, "j1 has a seat on linux-1, which the files do not have, and without it the controller does not start.") || u.restarts != 0 {
					t.Errorf("%d restarts, %+v", u.restarts, a)
				}
				if _, err := os.Stat(filepath.Join(dir, "machines.d", "linux-9.toml")); err == nil {
					t.Error("the new file is there")
				}
			})
		})
	}
}

// The limit in that question is not one for the seats: all of them are in the answer, also those whose dmc run is gone.
func TestAllSeatsInOneAnswer(t *testing.T) {
	work(t, nil, func(d *desk) {
		w := d.staff()
		for _, id := range []string{"j1", "j2", "j3", "j4"} {
			c := w.command("c"+id, "win-1")
			c.good(wire.KindSubmit, request(id, 1))
			c.good(wire.KindHold, wire.Hold{ID: id})
			c.Close()
		}
		w.works["linux-1"] = []wire.Work{alone("j1", nil), alone("j2", isSuspended), alone("j3", nil)}
		w.pass(10 * time.Minute)
		w.works["linux-1"] = w.works["linux-1"][:2] // j3 is lost, and nothing was ever seen of j4
		w.pass(4 * time.Minute)
		var all []string
		for _, j := range d.allSeats().Running {
			if j.Machine == "linux-1" && j.Phase == "running" && j.Cut.IsZero() == (j.ID > "j2") && j.Suspended.IsZero() == (j.ID != "j2") {
				all = append(all, j.ID)
			}
		}
		slices.Sort(all)
		if got := strings.Join(all, " "); got != "j1 j2 j3 j4" {
			t.Errorf("%s: %+v", got, d.allSeats().Running)
		}
	})
}
