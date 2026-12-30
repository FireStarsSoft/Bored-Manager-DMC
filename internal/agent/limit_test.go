package agent

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/read"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

const gib = 1 << 30

func TestLimitAmounts(t *testing.T) {
	seat := view.Amount{CPU: 2000, Mem: 4 * gib} // the machine has 8000 and 32 GiB
	senseless := "the amount of the seat makes no sense for this machine"
	for _, c := range []struct {
		what              string
		given             view.Amount
		has, use, to, not view.Amount
		err               string
		silent            bool
	}{
		{what: "no limit", given: seat, to: seat},
		{what: "only memory is missing", given: seat, has: view.Amount{CPU: 500}, use: view.Amount{CPU: 3000}, to: view.Amount{Mem: 4 * gib}},
		{what: "only threads are missing", given: seat, has: view.Amount{Mem: gib}, use: view.Amount{Mem: 5 * gib}, to: view.Amount{CPU: 2000}},
		{what: "it has both", given: seat, has: view.Amount{CPU: 9000, Mem: 40 * gib}, silent: true},
		{what: "it has both, and the seat makes no sense", has: seat, silent: true},
		{what: "as much as the machine has", given: view.Amount{CPU: 8000, Mem: 32 * gib}, to: view.Amount{CPU: 8000, Mem: 32 * gib}},
		{what: "exactly what it uses", given: seat, use: seat, to: seat},
		{what: "it uses more memory", given: seat, use: view.Amount{Mem: 4*gib + 1}, to: view.Amount{CPU: 2000}, not: view.Amount{Mem: 4 * gib}, err: "it uses more already"},
		{what: "it uses more threads", given: seat, use: view.Amount{CPU: 2001}, to: view.Amount{Mem: 4 * gib}, not: view.Amount{CPU: 2000}, err: "it uses more already"},
		{what: "it uses more of both", given: seat, use: view.Amount{CPU: 2001, Mem: 5 * gib}, not: seat, err: "it uses more already"},
		{what: "it uses more, and has the other one", given: seat, has: view.Amount{Mem: gib}, use: view.Amount{CPU: 2001}, not: view.Amount{CPU: 2000}, err: "it uses more already"},
		{what: "nothing", err: senseless},
		{what: "below zero", given: view.Amount{CPU: -1, Mem: -1}, not: view.Amount{CPU: -1, Mem: -1}, err: senseless},
		{what: "too few threads", given: view.Amount{CPU: 99, Mem: gib}, not: view.Amount{CPU: 99, Mem: gib}, err: senseless},
		{what: "too little memory", given: view.Amount{CPU: 1000, Mem: 1}, not: view.Amount{CPU: 1000, Mem: 1}, err: senseless},
		{what: "more threads than there are", given: view.Amount{CPU: 8001, Mem: gib}, not: view.Amount{CPU: 8001, Mem: gib}, err: senseless},
		{what: "more memory than there is", given: view.Amount{CPU: 1000, Mem: 32*gib + 1}, not: view.Amount{CPU: 1000, Mem: 32*gib + 1}, err: senseless},
		{what: "endless", given: view.Amount{CPU: math.MaxInt64, Mem: math.MaxInt64}, not: view.Amount{CPU: math.MaxInt64, Mem: math.MaxInt64}, err: senseless},
		{what: "senseless in the part that is not needed", given: view.Amount{CPU: 1000, Mem: -1}, has: view.Amount{Mem: gib}, not: view.Amount{CPU: 1000}, err: senseless},
	} {
		t.Run(c.what, func(t *testing.T) {
			inBubble(t, func(t *testing.T, d *desk) {
				w := on1("shop", "j1")
				w.Given = c.given
				r := d.ready(w)
				r.round.Containers = []read.Container{{ID: id("1"), Name: "shop-j1-web", Job: "j1", Running: true, Measured: true, Limit: c.has, Use: c.use}}
				d.pass(4) // once, although it goes on lacking
				got := said[wire.Limited](d.link, wire.KindLimited)
				if c.silent {
					if len(r.limits)+len(got) != 0 {
						t.Errorf("%+v, said %+v", r.limits, got)
					}
					return
				}
				var want []limited
				var say []wire.Limited // what was set comes last
				if c.err != "" {
					say = append(say, wire.Limited{ID: "j1", Container: id("1"), Name: "shop-j1-web", Limit: c.not, Error: c.err})
				}
				if c.to != (view.Amount{}) {
					say = append(say, wire.Limited{ID: "j1", Container: id("1"), Name: "shop-j1-web", Limit: c.to})
					want = []limited{{id("1"), c.to}}
				}
				if !reflect.DeepEqual(got, say) {
					t.Errorf("said %+v, want %+v", got, say)
				}
				if !reflect.DeepEqual(r.limits, want) {
					t.Errorf("limits %+v, want %+v", r.limits, want)
				}
			})
		})
	}
}

// Every case tries to get a limit onto a container that is not of the job. One container beside it is, so the limits do work.
func TestLimitTouchesNothingElse(t *testing.T) {
	mine := read.Container{ID: id("e"), Name: "shop-j1-web", Job: "j1", Running: true, Measured: true}
	victim := func(f func(c *read.Container)) read.Container {
		c := read.Container{ID: id("a"), Name: "shop-db", Running: true, Measured: true}
		f(&c)
		return c
	}
	fixed := func(w *wire.Watch) { w.Containers = []string{"shop-db"} }
	for _, c := range []struct {
		what   string
		victim read.Container
		seat   func(w *wire.Watch)
	}{
		{"the same name as an old container", victim(func(c *read.Container) {}), func(w *wire.Watch) { fixed(w); w.Old = []string{id("a")} }},
		{"an old one with the label", victim(func(c *read.Container) { c.Job = "j1" }), func(w *wire.Watch) { w.Old = []string{id("a")} }},
		{"a name that was not given", victim(func(c *read.Container) {}), func(w *wire.Watch) {}},
		{"a name of another project", victim(func(c *read.Container) { c.Name = "chat-db" }), func(w *wire.Watch) { w.Containers = []string{"chat-db"} }},
		{"a compose project of another one", victim(func(c *read.Container) { c.Compose = "chat" }), func(w *wire.Watch) { w.Compose = "chat" }},
		{"the label of a job without a seat here", victim(func(c *read.Container) { c.Job, c.Compose = "j9", "shop-j1" }), fixed},
		{"one that could not be measured", victim(func(c *read.Container) { c.Job, c.Measured = "j1", false }), func(w *wire.Watch) {}},
		{"a stopped one", victim(func(c *read.Container) { c.Job, c.Running, c.Measured = "j1", false, false }), func(w *wire.Watch) {}},
	} {
		t.Run(c.what, func(t *testing.T) {
			inBubble(t, func(t *testing.T, d *desk) {
				w := on1("shop", "j1")
				c.seat(&w)
				r := d.ready(w)
				r.round.Containers = []read.Container{c.victim, mine}
				d.pass(3)
				if len(r.limits) != 1 || r.limits[0].id != mine.ID {
					t.Errorf("%+v", r.limits)
				}
			})
		})
	}
}

// The agent has seen the containers before it heard of the seat. That counts, whatever the controller says is old.
func TestOlderThanTheSeat(t *testing.T) {
	inBubble(t, func(t *testing.T, d *desk) {
		r := d.start()
		r.round.Containers = []read.Container{
			{ID: id("1"), Name: "shop-db", Running: true, Measured: true},
			{ID: id("2"), Name: "x", Job: "j7", Running: true, Measured: true},
			{ID: id("3"), Name: "y", Compose: "shop-j7", Running: true, Measured: true},
			{ID: id("4"), Name: "shop-stopped"},
		}
		d.pass(2)
		w := on1("shop", "j7")
		w.Containers = []string{"shop-db", "shop-stopped"}
		d.link.seats(w)
		d.pass(1)
		r.round.Containers[3].Running = true
		r.round.Containers = append(r.round.Containers, read.Container{ID: id("5"), Name: "shop-db", Running: true, Measured: true})
		d.pass(1)
		d.link.connect(linux1) // the controller restarts, and the agent has not forgotten
		d.link.seats(w)
		d.pass(2)
		if len(r.limits) != 1 || r.limits[0].id != id("5") {
			t.Errorf("only the container that is newer than the seat: %+v", r.limits)
		}

		// The seat stays, but now it names something else that stands there already.
		r.round.Containers = append(r.round.Containers, read.Container{ID: id("6"), Name: "shop-web", Running: true, Measured: true})
		d.pass(1)
		w.Containers = []string{"shop-web"}
		d.link.seats(w)
		d.pass(2)
		if len(r.limits) != 1 {
			t.Errorf("another name makes another seat: %+v", r.limits)
		}
	})
	t.Run("an agent that starts while the job runs", func(t *testing.T) {
		inBubble(t, func(t *testing.T, d *desk) {
			r := d.readers["linux-1"]
			r.round.Containers = []read.Container{{ID: id("1"), Name: "shop-db", Running: true, Measured: true}, {ID: id("2"), Name: "shop-web", Running: true, Measured: true}}
			d.link.connect(linux1)
			d.pass(2)
			w := on1("shop", "j1")
			w.Containers, w.Old = []string{"shop-db", "shop-web"}, []string{id("1")}
			d.link.seats(w)
			d.pass(1)
			if len(r.limits) != 0 {
				t.Errorf("nobody can prove that one of them is newer than the seat: %+v", r.limits)
			}
			rep := said[wire.Report](d.link, wire.KindReport)
			if len(rep) != 1 || len(rep[0].Works) != 1 || rep[0].Works[0].Parts[0].Name != "shop-web" {
				t.Errorf("the work is still that of the job: %+v", rep)
			}
			r.round.Containers = append(r.round.Containers, read.Container{ID: id("3"), Name: "shop-web", Running: true, Measured: true})
			d.pass(1)
			if len(r.limits) != 1 || r.limits[0].id != id("3") {
				t.Errorf("a new one is limited: %+v", r.limits)
			}
		})
	})
	t.Run("a container that starts in the round in which the seat comes", func(t *testing.T) {
		inBubble(t, func(t *testing.T, d *desk) {
			r := d.start()
			d.pass(1)
			r.during = func() {
				r.during = nil
				d.link.seats(on1("shop", "j1"))
				r.round.Containers = []read.Container{{ID: id("1"), Name: "x", Job: "j1", Running: true, Measured: true}}
			}
			d.pass(1)
			if len(r.limits) != 1 {
				t.Errorf("it is new: %+v", r.limits)
			}
		})
	})
}

func TestSeatGoneMeanwhile(t *testing.T) {
	two := []read.Container{{ID: id("1"), Name: "a", Job: "j1", Running: true, Measured: true}, {ID: id("2"), Name: "b", Job: "j1", Running: true, Measured: true}}
	for _, c := range []struct {
		what string
		do   func(d *desk, r *fakeReader)
		want int
	}{
		{"nothing happens", func(d *desk, r *fakeReader) {}, 2},
		{"while it reads", func(d *desk, r *fakeReader) { r.during = func() { r.during = nil; d.link.seats() } }, 0},
		{"after the first limit", func(d *desk, r *fakeReader) { r.onLimit = func() { d.link.seats() } }, 1},
		{"the connection is cut", func(d *desk, r *fakeReader) { d.link.state.Up = false }, 0},
		{"a new connection has not said the seats", func(d *desk, r *fakeReader) { d.link.connect(linux1) }, 0},
	} {
		t.Run(c.what, func(t *testing.T) {
			inBubble(t, func(t *testing.T, d *desk) {
				r := d.ready(on1("shop", "j1"))
				r.round.Containers = two
				c.do(d, r)
				d.pass(3)
				if len(r.limits) != c.want {
					t.Errorf("%d limits, want %d", len(r.limits), c.want)
				}
			})
		})
	}
}

func TestLimitedArrives(t *testing.T) {
	inBubble(t, func(t *testing.T, d *desk) {
		r := d.ready(on1("shop", "j1"))
		r.refuse = errors.New("no such container")
		r.round.Containers = []read.Container{{ID: id("1"), Name: "a", Job: "j1", Running: true, Measured: true}}
		d.link.answer = func(kind string, _ any) (wire.Answer, error) {
			if kind == wire.KindLimited {
				return wire.Answer{}, link.ErrCut
			}
			return wire.Answer{}, nil
		}
		d.pass(4) // it goes with the report after
		got := said[wire.Limited](d.link, wire.KindLimited)
		if len(got) != 3 || got[0].Error != "no such container" || len(r.limits) != 1 {
			t.Errorf("said again until it arrives, set only once: %+v, %+v", got, r.limits)
		}
		d.link.answer = nil
		d.pass(3)
		if got := said[wire.Limited](d.link, wire.KindLimited); len(got) != 1 {
			t.Errorf("%+v", got)
		}
	})
}

// What the controller changes about a machine does not make its containers new, and a seat that comes before the first list of
// Docker has nothing that is surely newer.
func TestOldAfterAnotherWatch(t *testing.T) {
	hot := linux1
	hot.Temp = true
	for _, c := range []struct {
		what string
		do   func(d *desk)
	}{
		{"the same", func(d *desk) { d.link.connect(linux1) }},
		{"read in another way", func(d *desk) { d.link.connect(hot) }},
		{"not watched for a while", func(d *desk) {
			d.link.connect()
			d.link.seats()
			d.pass(2)
			d.link.connect(linux1)
		}},
	} {
		t.Run(c.what, func(t *testing.T) {
			inBubble(t, func(t *testing.T, d *desk) {
				r := d.ready()
				r.round.Containers = []read.Container{{ID: id("1"), Name: "chat-db", Running: true, Measured: true}}
				d.pass(1)
				c.do(d)
				w := on1("chat", "j7")
				w.Containers = []string{"chat-db"}
				d.link.seats(w)
				said[wire.Report](d.link, wire.KindReport)
				d.pass(2)
				if len(r.limits) != 0 {
					t.Errorf("the old one is limited: %+v", r.limits)
				}
				for _, rep := range said[wire.Report](d.link, wire.KindReport) {
					if len(rep.Works) != 0 {
						t.Errorf("the old one is taken for work of the job: %+v", rep.Works)
					}
				}
				r.round.Containers = append(r.round.Containers, read.Container{ID: id("2"), Name: "chat-db", Running: true, Measured: true})
				d.pass(1)
				if len(r.limits) != 1 || r.limits[0].id != id("2") {
					t.Errorf("the new one is limited: %+v", r.limits)
				}
			})
		})
	}
	t.Run("the first list", func(t *testing.T) {
		inBubble(t, func(t *testing.T, d *desk) {
			r := d.readers["linux-1"]
			r.round.NoDocker = errors.New("away")
			r.round.Containers = nil
			d.start(on1("shop", "j1"))
			d.pass(2)
			r.round.NoDocker = nil
			r.round.Containers = []read.Container{{ID: id("1"), Name: "x", Job: "j1", Running: true, Measured: true}}
			d.pass(2)
			if len(r.limits) != 0 {
				t.Errorf("it was there when Docker answered first: %+v", r.limits)
			}
		})
	})
}

// A Docker that is slow with the limits does not hold up the reports, and what it did not do in time is asked for again.
func TestSlowLimits(t *testing.T) {
	many := func(n int) []read.Container {
		var list []read.Container
		for i := range n {
			list = append(list, read.Container{ID: fmt.Sprintf("%064d", i), Name: "x", Job: "j1", Running: true, Measured: true})
		}
		return list
	}
	t.Run("every one of them hangs", func(t *testing.T) {
		inBubble(t, func(t *testing.T, d *desk) {
			r := d.ready(on1("shop", "j1"))
			d.reports(1)
			r.round.Containers, r.slow = many(25), time.Hour
			d.pass(3)
			d.reports(3)
			if len(r.limits) != 3 || r.limits[2].id != r.limits[0].id || len(said[wire.Limited](d.link, wire.KindLimited)) != 0 {
				t.Errorf("one try in a round, and nothing is said yet: %+v", r.limits)
			}
			d.pass(1) // that one is given up, and the next one has its turn
			got := said[wire.Limited](d.link, wire.KindLimited)
			if len(got) != 1 || got[0].Error == "" || got[0].Container != r.limits[0].id || r.limits[3].id == r.limits[0].id {
				t.Errorf("said %+v, asked %+v", got, r.limits)
			}
		})
	})
	t.Run("a second each", func(t *testing.T) {
		inBubble(t, func(t *testing.T, d *desk) {
			r := d.ready(on1("shop", "j1"))
			r.round.Containers, r.slow = many(3), 900*time.Millisecond
			d.pass(3)
			got := said[wire.Limited](d.link, wire.KindLimited)
			if len(got) != 3 || got[0].Error+got[1].Error+got[2].Error != "" {
				t.Errorf("all have one in the end: %+v", got)
			}
		})
	})
	t.Run("done, but answered too late", func(t *testing.T) {
		inBubble(t, func(t *testing.T, d *desk) {
			r := d.ready(on1("shop", "j1"))
			r.round.Containers, r.slow = many(1), time.Hour
			d.pass(1)
			r.round.Containers = many(1)
			r.round.Containers[0].Limit = view.Amount{CPU: 2000, Mem: 4 * gib}
			d.pass(2)
			got := said[wire.Limited](d.link, wire.KindLimited)
			if len(got) != 1 || got[0].Error != "" || got[0].Limit != r.limits[0].to || len(r.limits) != 1 {
				t.Errorf("it is told who has set it: %+v, asked %+v", got, r.limits)
			}
		})
	})
}
