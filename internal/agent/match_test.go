package agent

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/read"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// id makes a whole ID of a container from one digit.
func id(digit string) string { return strings.Repeat(digit, 64) }

func on1(project, job string) wire.Watch {
	return wire.Watch{ID: job, Project: project, Machine: "linux-1", Given: view.Amount{CPU: 2000, Mem: 4 << 30}}
}

func with(w wire.Watch, f func(*wire.Watch)) wire.Watch {
	f(&w)
	return w
}

func TestMatch(t *testing.T) {
	demo14, demo142 := on1("demo", "j14"), on1("demo", "j142")
	e2e := func(job string) wire.Watch {
		return with(on1("shop", job), func(w *wire.Watch) { w.Compose = "shop-e2e" })
	}
	db := with(on1("shop", "j14"), func(w *wire.Watch) { w.Containers = []string{"shop-db", "db", "shopping-db"} })
	looks := func(w *wire.Watch) { w.Look = true }
	old := func(w *wire.Watch) { w.Old = []string{id("a")} }
	away := func(w *wire.Watch) { w.Machine = "win-1/wsl" }
	unit := func(name string) read.Unit { return read.Unit{Name: name} }
	labelled := func(job, compose string) read.Container { return read.Container{Job: job, Compose: compose} }
	named := func(name string) read.Container { return read.Container{Name: name} }

	for _, c := range []struct {
		what  string
		seats []wire.Watch
		see   any
		owner string // empty: nobody
		bound bool
		job   string // of the stray
	}{
		// What belongs to which job.
		{"a longer ID", []wire.Watch{demo14}, unit("dmc-demo-j142"), "", false, ""},
		{"a part of a unit", []wire.Watch{demo14, demo142}, unit("dmc-demo-j14-db"), "j14", false, ""},
		{"the longer name", []wire.Watch{demo14, on1("demo-j14", "j5")}, unit("dmc-demo-j14-j5"), "j5", false, ""},
		{"the longer name has no seat", []wire.Watch{demo14}, unit("dmc-demo-j14-j5"), "", false, ""},
		{"the label comes first", []wire.Watch{demo142, demo14}, labelled("j14", "demo-j142"), "j14", true, ""},
		{"the seat given first", []wire.Watch{e2e("j14"), e2e("j20")}, labelled("", "shop-e2e"), "j14", true, ""},
		{"nobody has looked yet", []wire.Watch{with(e2e("j14"), looks)}, labelled("", "shop-e2e"), "", false, ""},
		{"a seat on another machine", []wire.Watch{with(demo14, away)}, labelled("j14", ""), "", false, "j14"},

		// Units.
		{"with .service", []wire.Watch{demo14}, unit("dmc-demo-j14.service"), "j14", false, ""},
		{"with .scope", []wire.Watch{demo14}, unit("dmc-demo-j14.scope"), "j14", false, ""},
		{"a part after a dot", []wire.Watch{demo14}, unit("dmc-demo-j14.db.service"), "j14", false, ""},
		{"an ID after a dot is a part", []wire.Watch{demo14}, unit("dmc-demo-j14.x-j5.service"), "j14", false, ""},
		{"an ended job with a part", []wire.Watch{demo14}, unit("dmc-demo-j14-j5-db.service"), "", false, ""},
		{"an ended job of a longer project", []wire.Watch{demo14}, unit("dmc-demo-j14-x-j5.service"), "", false, ""},
		{"another prefix", []wire.Watch{demo14}, unit("demo-j14.service"), "", false, ""},

		// Containers.
		{"the project of the ID", []wire.Watch{demo14}, labelled("", "demo-j14"), "j14", true, ""},
		{"only a part of that project", []wire.Watch{demo14}, labelled("", "demo-j14-db"), "", false, ""},
		{"a label without a seat beside a project with one", []wire.Watch{demo142}, labelled("j14", "demo-j142"), "", false, "j14"},
		{"a fixed name", []wire.Watch{db}, named("shop-db"), "j14", true, ""},
		{"a fixed name of an older container", []wire.Watch{with(db, old)}, named("shop-db"), "", false, ""},
		{"a fixed name without the project", []wire.Watch{db}, named("db"), "j14", false, ""},
		{"a fixed name of another project", []wire.Watch{db}, named("shopping-db"), "j14", false, ""},
		{"no fixed name", []wire.Watch{db}, named("shop-db-2"), "", false, ""},
		{"an old compose project, then a new seat", []wire.Watch{with(e2e("j14"), old), e2e("j20")}, labelled("", "shop-e2e"), "j20", true, ""},
		{"a label on an older container", []wire.Watch{with(demo14, old)}, labelled("j14", ""), "j14", false, ""},
		{"the project of the ID on an older container", []wire.Watch{with(demo14, old)}, labelled("", "demo-j14"), "j14", false, ""},
		{"a label while nobody has looked", []wire.Watch{with(demo14, looks)}, labelled("j14", ""), "j14", false, ""},

		// Seats that no honest controller gives.
		{"empty names", []wire.Watch{with(demo14, func(w *wire.Watch) { w.Containers = []string{""} })}, named(""), "", false, ""},
		{"a seat without an ID", []wire.Watch{on1("shop", "")}, labelled("", "shop-"), "", false, ""},
		{"a seat with a word as ID", []wire.Watch{on1("shop", "db")}, labelled("", "shop-db"), "", false, ""},
		{"a seat without a project", []wire.Watch{with(db, func(w *wire.Watch) { w.Project = "" })}, named("shop-db"), "", false, ""},
	} {
		t.Run(c.what, func(t *testing.T) {
			var r read.Round
			switch see := c.see.(type) {
			case read.Container:
				see.ID, see.Running, see.Measured = id("a"), true, true
				r.Containers = []read.Container{see}
			case read.Unit:
				r.Units = []read.Unit{see}
			}
			f := Match("linux-1", c.seats, r)
			owner, job := "", ""
			if len(f.Works) == 1 {
				owner = f.Works[0].ID
			}
			if len(f.Strays) == 1 {
				job = f.Strays[0].Job
			}
			if len(f.Works)+len(f.Strays) != 1 || owner != c.owner || job != c.job {
				t.Errorf("owner %q, want %q; job of the stray %q, want %q: %+v", owner, c.owner, job, c.job, f)
			}
			if bound := slices.Equal(f.Bound, []string{id("a")}); bound != c.bound || !bound && len(f.Bound) > 0 {
				t.Errorf("bound: %q, want %v", f.Bound, c.bound)
			}
		})
	}
}

func TestMatchAdds(t *testing.T) {
	use := func(n int64) view.Amount { return view.Amount{CPU: n, Mem: 10 * n} }
	r := read.Round{
		Containers: []read.Container{
			{ID: id("1"), Name: "a", Job: "j1", Running: true, Measured: true, Use: use(1), Limit: use(5), OOM: 2},
			{ID: id("2"), Name: "b", Job: "j1", Running: true, Measured: true, Use: use(2)},
			{ID: id("3"), Name: "stopped", Job: "j1"},
			{ID: id("4"), Name: "stopped-too", Compose: "map"},
			{ID: id("5"), Name: "map-1", Compose: "map", Running: true, Measured: true, Use: use(4)},
			{ID: id("6"), Name: "map-2", Compose: "map", Running: true, Measured: true, Use: use(8)},
			{ID: id("7"), Name: "map-3", Compose: "map", Job: "j9", Running: true, Measured: true, Use: use(16)},
			{ID: id("9"), Name: "c", Job: "j1", Running: true}, // not measured
			{ID: id("8"), Name: "alone", Running: true, Measured: true, Use: use(32)},
		},
		Units: []read.Unit{{Name: "dmc-chat-j1.service", Use: use(64)}, {Name: "dmc-chat-j8.service", Use: use(128)}},
	}
	none, five := view.Amount{}, use(5)
	want := Found{
		Works: []wire.Work{{ID: "j1", Use: use(67), Parts: []view.Part{
			{Kind: "container", Name: "a", Use: use(1), Limit: &five, OOM: 2},
			{Kind: "container", Name: "b", Use: use(2), Limit: &none},
			{Kind: "container", Name: "c"},
			{Kind: "unit", Name: "dmc-chat-j1.service", Use: use(64)},
		}}},
		Strays: []view.Stray{
			{Machine: "linux-1", Name: "map", Containers: 2, Use: use(12)},
			{Machine: "linux-1", Name: "map", Job: "j9", Containers: 1, Use: use(16)},
			{Machine: "linux-1", Name: "alone", Containers: 1, Use: use(32)},
			{Machine: "linux-1", Name: "dmc-chat-j8.service", Use: use(128)},
		},
		Bound: []string{id("1"), id("2")},
	}
	if got := Match("linux-1", []wire.Watch{on1("chat", "j2"), on1("chat", "j1")}, r); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}
