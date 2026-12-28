package controller

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/sched"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// The alias of a runner is for other machines: on the computer where the job was typed there may be no such alias, and no key.
func TestTheWayToTheMachine(t *testing.T) {
	work(t, nil, func(d *desk) {
		d.staff()
		for from, want := range map[string]string{"linux-1": "local", "win-1": "linux-1", "win-1/wsl": "linux-1"} {
			r := request("from "+from, 1)
			r.Runner = "linux-1"
			if a := d.command("on "+from, from).good(wire.KindSubmit, r); a.Seat == nil || a.Seat.SSH != want {
				t.Errorf("typed on %s: %+v, want %s", from, a.Seat, want)
			}
		}
	})
}

// A job from the request to its end, as dmc run does it.
func TestRunAJob(t *testing.T) {
	work(t, nil, func(d *desk) {
		w := d.staff()
		c := d.command("c1", "win-1")
		w.agents["linux-1"].hears(wire.KindSeats)
		a := c.good(wire.KindSubmit, request("k1", 40))
		want := wire.Seat{ID: "j1", Project: "shop", Runner: "linux-1", Machine: "linux-1", SSH: "linux-1", Given: view.Amount{CPU: 1000, Mem: 40 << 30}, Why: "linux-1 fits"}
		if a.Seat == nil || *a.Seat != want || a.Job.Phase != "granted" {
			t.Fatalf("the seat is %+v of %+v, want %+v", a.Seat, a.Job, want)
		}
		if s := w.agents["linux-1"].hears(wire.KindSeats); len(s) != 1 || !strings.Contains(s[0], `"id":"j1"`) {
			t.Errorf("the agent hears %s", s)
		}
		if again := c.good(wire.KindSubmit, request("k1", 40)); again.Job.ID != "j1" || again.Seat == nil {
			t.Errorf("the same request again: %+v", again)
		}
		if h := c.good(wire.KindHold, wire.Hold{ID: "j1"}); h.Seat == nil || h.Job.Phase != "running" {
			t.Errorf("after the hold: %+v", h)
		}
		w.works["linux-1"] = seen1("j1", "shop-j1")
		w.pass(20 * time.Second)

		step := d.command("c2", "win-1/wsl")
		if a := step.good(wire.KindHold, wire.Hold{ID: "j1", Step: "s1"}); a.Seat == nil {
			t.Error("a step gets no seat")
		}
		step.good(wire.KindHold, wire.Hold{ID: "j1", Step: "s1"})
		step.good(wire.KindDone, wire.Done{ID: "j1", Step: "s1"})
		step.good(wire.KindDone, wire.Done{ID: "j1", Step: "s1"})

		if a := c.good(wire.KindDone, wire.Done{ID: "j1", Exit: exit(3)}); a.Job.Phase != "closing" {
			t.Errorf("after the end: %+v", a.Job)
		}
		w.works["linux-1"] = nil
		w.pass(15 * time.Second)
		if s := w.agents["linux-1"].hears(wire.KindSeats); len(s) != 2 || !strings.Contains(s[0], `"started":"`) || s[1] != `{"seats":[]}` {
			t.Errorf("the agent hears %s", s)
		}
		c.refused(wire.KindDone, wire.Done{ID: "j1", Exit: exit(3)}, 4, "j1 has ended: released") // sent again
		d.phase("j1", view.ResultFailed)
		if got, want := d.steps("j1"), []string{"queued", "granted", "running", "step", "step-ended", "closing", "ended"}; !slices.Equal(got, want) {
			t.Errorf("the steps are %q, want %q", got, want)
		}
	})
}

// Every row of the table of a ticket and a seat, and every other way to an end.
func TestTheLifeOfAJob(t *testing.T) {
	// fill gives linux-1 to a job, so that the next one waits.
	fill := func(w *crew) *peer {
		c := w.command("filler", "win-1")
		c.good(wire.KindSubmit, request("filler", 40))
		c.good(wire.KindHold, wire.Hold{ID: "j1"})
		w.beats = append(w.beats, func() { c.good(wire.KindHold, wire.Hold{ID: "j1"}) })
		return c
	}
	for name, f := range map[string]func(w *crew){
		"waits, is parked, comes back": func(w *crew) {
			fill(w)
			c := w.command("c1", "win-1")
			if a := c.good(wire.KindSubmit, request("k", 40)); a.Seat != nil || a.Job.Phase != "queued" || a.QueueLength != 1 || len(a.Job.Choices) != 1 {
				w.Errorf("it waits: %+v", a)
			}
			w.phase("j2", "queued")
			w.pass(4 * time.Minute)
			w.phase("j2", "parked")
			c = w.command("c1", "win-1")
			if a := c.good(wire.KindWait, wire.Wait{ID: "j2", Runs: true}); a.Job.Phase != "queued" {
				w.Errorf("a command waits again: %+v", a.Job)
			}
			if got, want := w.steps("j2"), []string{"queued", "parked", "queued"}; !slices.Equal(got, want) {
				w.Errorf("the steps are %q, want %q", got, want)
			}
		},
		"parked for a day": func(w *crew) {
			fill(w)
			w.command("c1", "win-1").good(wire.KindSubmit, request("k", 40))
			w.pass(24*time.Hour + 5*time.Minute)
			w.phase("j2", "expired")
			w.command("c1", "win-1").refused(wire.KindWait, wire.Wait{ID: "j2", Runs: true}, 4, "j2 has ended: expired")
		},
		"cancelled": func(w *crew) {
			fill(w)
			c := w.command("c1", "win-1")
			c.good(wire.KindSubmit, request("k", 40))
			w.owner().good(wire.KindCancel, wire.One{ID: "j2"})
			w.phase("j2", "cancelled")
			w.hasEnded(c, "j2", 4, "cancelled")
			w.owner().refused(wire.KindCancel, wire.One{ID: "j2"}, 4, "j2 has ended")
			w.owner().refused(wire.KindCancel, wire.One{ID: "j1"}, 2, "release it")
		},
		"cancelled while it is parked": func(w *crew) {
			fill(w)
			w.command("c1", "win-1").good(wire.KindSubmit, request("k", 40))
			w.pass(4 * time.Minute)
			w.phase("j2", "parked")
			w.owner().good(wire.KindCancel, wire.One{ID: "j2"})
			w.phase("j2", "cancelled")
			w.command("c1", "win-1").refused(wire.KindWait, wire.Wait{ID: "j2", Runs: true}, 4, "j2 has ended: cancelled")
		},
		"its turn comes": func(w *crew) {
			f := fill(w)
			c := w.command("c1", "win-1")
			c.good(wire.KindSubmit, request("k", 40))
			w.beats = []func(){func() { c.good(wire.KindWait, wire.Wait{ID: "j2", Runs: true}) }}
			f.good(wire.KindDone, wire.Done{ID: "j1", Exit: exit(0)})
			w.pass(20 * time.Second)
			s := c.hears(wire.KindSeat)
			if len(s) != 1 || parse[wire.Granted](w.T, s[0]).Seat.ID != "j2" {
				w.Errorf("it hears %s", s)
			}
			w.phase("j2", "granted")
			c.good(wire.KindHold, wire.Hold{ID: "j2"})
			w.phase("j2", "running")
		},
		"work is seen before the command says so": func(w *crew) {
			w.command("c1", "win-1").good(wire.KindSubmit, request("k", 40))
			w.works["linux-1"] = seen1("j1", "shop-j1")
			w.pass(5 * time.Second)
			w.phase("j1", "running")
		},
		"never started": func(w *crew) {
			w.command("c1", "win-1").good(wire.KindSubmit, request("k", 40))
			w.pass(20 * time.Minute)
			w.phase("j1", "never-started")
		},
		"idle, and the command is gone": func(w *crew) {
			c := w.command("c1", "win-1")
			c.good(wire.KindSubmit, request("k", 40))
			c.good(wire.KindHold, wire.Hold{ID: "j1"})
			c.Close()
			w.pass(14 * time.Minute)
			w.phase("j1", "running")
			w.pass(5 * time.Minute)
			w.phase("j1", "idle")
			if got, want := w.steps("j1"), []string{"queued", "granted", "running", "command-gone", "ended"}; !slices.Equal(got, want) {
				w.Errorf("the steps are %q, want %q", got, want)
			}
		},
		"the command is gone, its work is not": func(w *crew) {
			c := w.command("c1", "win-1")
			c.good(wire.KindSubmit, request("k", 40))
			c.good(wire.KindHold, wire.Hold{ID: "j1"})
			c.Close()
			w.works["linux-1"] = seen1("j1", "shop-j1")
			w.pass(time.Hour)
			if j := w.job("j1"); j.Phase != "running" || j.Command {
				w.Errorf("it is %+v", j)
			}
			w.command("c1", "win-1").good(wire.KindHold, wire.Hold{ID: "j1"})
			if got, want := w.steps("j1"), []string{"queued", "granted", "running", "command-gone", "command-back"}; !slices.Equal(got, want) {
				w.Errorf("the steps are %q, want %q", got, want)
			}
		},
		"given back": func(w *crew) {
			c := fill(w)
			w.owner().refused(wire.KindRelease, wire.One{ID: "j1"}, 5, "still works")
			c.Close()
			w.beats = nil
			w.works["linux-1"] = seen1("j1", "shop-j1")
			w.pass(2 * time.Minute)
			w.owner().good(wire.KindRelease, wire.One{ID: "j1"})
			w.pass(time.Minute)
			w.phase("j1", "closing") // its work goes on
			w.works["linux-1"] = nil
			w.pass(15 * time.Second)
			w.phase("j1", "released")
		},
		"the agent is silent": func(w *crew) {
			c := fill(w)
			w.silent["linux-1"] = true
			w.pass(time.Hour)
			w.phase("j1", "running")
			c.Close()
			w.beats = nil
			w.pass(time.Hour) // silence does not mean that it is over
			w.phase("j1", "running")
		},
		"the machine restarts": func(w *crew) {
			c := fill(w)
			w.boot = " again"
			w.pass(5 * time.Second)
			w.phase("j1", "lost")
			w.hasEnded(c, "j1", 76, "linux-1 restarted or stopped")
			c.refused(wire.KindHold, wire.Hold{ID: "j1"}, 76, "j1 was lost")
			w.beats = nil
		},
		"the machine around it restarts, or WSL stops": func(w *crew) {
			for i, id := range []string{"j1", "j2"} {
				c := w.command("c"+id, "win-1")
				r := request(id, 1)
				r.Runner = "wsl"
				if a := c.good(wire.KindSubmit, r); a.Seat == nil || a.Seat.SSH != "local" {
					w.Fatalf("no seat: %+v", a)
				}
				if i == 0 {
					w.boot = " again"
				} else {
					w.off = []string{"win-1/wsl"}
				}
				w.pass(10 * time.Second)
				w.phase(id, "lost")
				w.hasEnded(c, id, 76, "restarted or stopped")
				w.pass(6 * time.Minute) // it rests
			}
		},
		"dropped": func(w *crew) {
			c := fill(w)
			next := w.command("c1", "win-1")
			next.good(wire.KindSubmit, request("k", 40))
			w.owner().good(wire.KindDrop, wire.One{ID: "j1"})
			w.phase("j1", "dropped")
			w.hasEnded(c, "j1", 4, "j1 has ended: dropped")
			w.beats = nil
			w.pass(time.Minute)
			w.phase("j2", "queued") // the machine rests: what was dropped may still run
			w.owner().good(wire.KindDrop, wire.One{ID: "j2"})
			w.phase("j2", "dropped")
		},
		"another command takes its place": func(w *crew) {
			fill(w)
			first := w.command("c1", "win-1")
			first.good(wire.KindSubmit, request("k", 40))
			second := w.command("c2", "win-1")
			second.good(wire.KindWait, wire.Wait{ID: "j2", Runs: true})
			w.hasEnded(first, "j2", 75, "another command has taken its place")
			first.refused(wire.KindWait, wire.Wait{ID: "j2", Runs: true}, 75, "has taken the place")
			w.command("c3", "win-1").refused(wire.KindWait, wire.Wait{ID: "j1", Runs: true}, 5, "has the seat j1 already")
			w.command("c4", "linux-1").refused(wire.KindWait, wire.Wait{ID: "j2", Runs: true}, 3, "can only be used there")
			if got, want := w.steps("j2"), []string{"queued", "replaced"}; !slices.Equal(got, want) {
				w.Errorf("the steps are %q, want %q", got, want)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			work(t, nil, func(d *desk) { f(d.staff()) })
		})
	}
}

// hasEnded makes sure that a connection was told that its job is over.
func (w *crew) hasEnded(p *peer, id string, code int, reason string) {
	w.Helper()
	all := p.hears(wire.KindEnded)
	if len(all) != 1 {
		w.Fatalf("%s hears %s", id, all)
	}
	if e := parse[wire.Ended](w.T, all[0]); e.ID != id || e.Code != code || !strings.Contains(e.Reason, reason) {
		w.Errorf("it hears %+v, want %s with %d, %q", e, id, code, reason)
	}
}

// A seat that was given while the command left must not stand empty, and one that somebody counts on must not go.
func TestALeaveThatCrossesTheSeat(t *testing.T) {
	lease := func(key string) wire.Submit {
		r := request(key, 40)
		r.Runs = false
		return r
	}
	free := func(w *crew, id string, want bool) {
		w.Helper()
		w.pass(15 * time.Second)
		if j := w.job(id); (j.Phase == "ended") != want {
			w.Errorf("%s is %s %s", id, j.Phase, j.Result)
		}
	}
	work(t, nil, func(d *desk) {
		w := d.staff()
		c := d.command("c1", "win-1")
		c.good(wire.KindSubmit, request("a", 40))
		c.good(wire.KindLeave, wire.One{ID: "j1"})
		c.call(wire.KindLeave, wire.One{ID: "j1"}) // sent again
		free(w, "j1", true)

		c.good(wire.KindSubmit, lease("b"))
		c.good(wire.KindLeave, wire.One{ID: "j2"})
		free(w, "j2", true)

		// Somebody else waited too, and goes on with the seat.
		c.good(wire.KindSubmit, request("c", 40))
		c.good(wire.KindHold, wire.Hold{ID: "j3"})
		c.good(wire.KindSubmit, lease("d"))
		other := d.command("c2", "win-1")
		other.good(wire.KindWait, wire.Wait{ID: "j4"})
		c.good(wire.KindDone, wire.Done{ID: "j3"})
		w.pass(15 * time.Second)
		d.phase("j4", "granted")
		c.good(wire.KindLeave, wire.One{ID: "j4"})
		c.good(wire.KindLeave, wire.One{ID: "j4"})
		free(w, "j4", false)
		// This one came later and has nothing to give back.
		third := d.command("c3", "win-1")
		third.good(wire.KindWait, wire.Wait{ID: "j4"})
		third.good(wire.KindLeave, wire.One{ID: "j4"})
		free(w, "j4", false)
		other.good(wire.KindLeave, wire.One{ID: "j4"})
		free(w, "j4", true)

		// The command of another ticket, and one whose work has begun.
		c.good(wire.KindSubmit, request("e", 40))
		other.good(wire.KindLeave, wire.One{ID: "j5"})
		free(w, "j5", false)
		c.good(wire.KindHold, wire.Hold{ID: "j5"})
		c.good(wire.KindLeave, wire.One{ID: "j5"})
		free(w, "j5", false)
	})
}

// A restart forgets who waited. Then nothing is given back that may be in use.
func TestALeaseAfterARestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		files, lease := &folder{}, request("a", 1)
		lease.Runs = false
		d := start(t, files, nil)
		d.staff()
		if a := d.command("c1", "win-1").good(wire.KindSubmit, lease); a.Seat == nil {
			t.Fatal("no seat") // from now on somebody works there, and nobody holds it
		}
		d.close()
		d = start(t, files, nil)
		defer d.close()
		c := d.command("c2", "win-1")
		if a := c.good(wire.KindWait, wire.Wait{ID: "j1"}); a.Seat == nil {
			t.Error("no seat after the restart")
		}
		c.good(wire.KindLeave, wire.One{ID: "j1"})
		d.phase("j1", "granted")
	})
}

func TestALeaveAfterARestart(t *testing.T) {
	saved := yesterday(t)
	work(t, saved, func(d *desk) {
		c := d.command("c9", "win-1")
		c.good(wire.KindWait, wire.Wait{ID: "j2"})
		c.good(wire.KindLeave, wire.One{ID: "j2"})
		d.phase("j2", "granted")
		d.command("c-win-1", "win-1").good(wire.KindLeave, wire.One{ID: "j2"}) // its own
		d.phase("j2", "closing")
	})
}

func TestTwoConnectionsOfOneCommand(t *testing.T) {
	work(t, nil, func(d *desk) {
		d.staff()
		first := d.command("c1", "win-1")
		first.good(wire.KindSubmit, request("k", 40))
		second := d.command("c1", "win-1")
		first.bye(false, "a newer connection with the same name")
		second.good(wire.KindHold, wire.Hold{ID: "j1"})
		d.owner().good(wire.KindDrop, wire.One{ID: "j1"})
		if len(second.hears(wire.KindEnded)) != 1 {
			t.Error("the newer connection was not told")
		}
	})
}

// Nothing that the controller says on its own is needed: with all of it lost a command still gets its seat and gives it back.
func TestWithoutAWordOnItsOwn(t *testing.T) {
	work(t, nil, func(d *desk) {
		w := d.staff()
		f, c := d.command("f", "win-1"), d.command("c1", "win-1")
		f.good(wire.KindSubmit, request("f", 40))
		f.good(wire.KindHold, wire.Hold{ID: "j1"})
		c.good(wire.KindSubmit, request("k", 40))
		f.good(wire.KindDone, wire.Done{ID: "j1"})
		w.pass(20 * time.Second)
		if len(c.hears(wire.KindSeat)) != 1 {
			t.Error("it was not told")
		}
		a := c.good(wire.KindWait, wire.Wait{ID: "j2", Runs: true}) // as if it had not heard it
		if a.Seat == nil {
			t.Fatalf("the answer has no seat: %+v", a)
		}
		c.good(wire.KindHold, wire.Hold{ID: "j2"})
		c.good(wire.KindDone, wire.Done{ID: "j2", Exit: exit(0)})
		w.pass(15 * time.Second)
		d.phase("j2", "finished")
	})
}

func TestTheWayInTheQueue(t *testing.T) {
	work(t, nil, func(d *desk) {
		w := d.staff()
		f := d.command("f", "win-1")
		f.good(wire.KindSubmit, request("f", 40))
		f.good(wire.KindHold, wire.Hold{ID: "j1"})
		first, second := d.command("c1", "win-1"), d.command("c2", "win-1")
		first.good(wire.KindSubmit, request("a", 40))
		if a := second.good(wire.KindSubmit, request("b", 40)); a.Job.Position != 2 || a.QueueLength != 2 {
			t.Errorf("its place is %d of %d", a.Job.Position, a.QueueLength)
		}
		w.pass(20 * time.Second)
		if q := second.hears(wire.KindQueue); len(q) != 0 {
			t.Errorf("nothing has changed, but it hears %s", q)
		}
		first.good(wire.KindLeave, wire.One{ID: "j2"})
		d.owner().good(wire.KindCancel, wire.One{ID: "j2"})
		w.pass(10 * time.Second)
		q := second.hears(wire.KindQueue)
		if len(q) != 1 {
			t.Fatalf("it hears %s", q)
		}
		if b := parse[wire.Queue](t, q[0]); b.Job.ID != "j3" || b.Job.Position != 1 || b.QueueLength != 1 || len(b.Job.Choices) == 0 {
			t.Errorf("it hears %+v", b)
		}
	})
}

func TestTheWayInTheQueueIsNotToldTooOften(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := start(t, &folder{}, func(o *Options) { o.Conf.Timing.Tick = time.Second })
		defer d.close()
		c, o := d.command("c1", "win-1"), d.owner() // no machine was read yet, so all of them wait
		for _, key := range []string{"a", "b", "c"} {
			c.good(wire.KindSubmit, request(key, 1))
		}
		for _, id := range []string{"j1", "j2"} {
			o.good(wire.KindCancel, wire.One{ID: id})
			time.Sleep(2 * time.Second)
		}
		if q := c.hears(wire.KindQueue); len(q) != 0 {
			t.Errorf("after 4 seconds it hears %s", q)
		}
		time.Sleep(2 * time.Second)
		if q := c.hears(wire.KindQueue); len(q) != 1 || parse[wire.Queue](t, q[0]).Job.Position != 1 {
			t.Errorf("after 6 seconds it hears %s", q)
		}
	})
}

func TestWhatIsWrongWithARequest(t *testing.T) {
	work(t, nil, func(d *desk) {
		d.staff()
		c := d.command("c1", "win-1")
		r := request("", 1)
		c.refused(wire.KindSubmit, r, 2, "no key")
		r = request("k", 1)
		r.Project = "Shop"
		c.refused(wire.KindSubmit, r, 2, "the project must be")
		d.owner().refused(wire.KindSubmit, request("k", 1), 2, "has no name")
		r = request("k", 1)
		r.Runner, r.Need = "", []string{"kvm"}
		a := c.call(wire.KindSubmit, r)
		if a.Code != int(sched.CodeImpossible) || len(a.Choices) != 4 || !a.Choices[0].Never || a.Job != nil {
			t.Errorf("no runner has kvm: %+v", a)
		}
		for _, kind := range []string{"submit", "wait", "leave", "hold", "done", "release", "cancel", "drop", "pause", "allow"} {
			c.refused(kind, "nonsense", 2, "cannot be read")
		}
	})
}
