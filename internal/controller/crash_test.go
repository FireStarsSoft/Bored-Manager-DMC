package controller

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/board"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/store"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// world is a small day with a controller that dies. Commands and the agent do what package link does: without an answer they connect
// again under the same name and say the same line again.
type world struct {
	*testing.T
	name   string
	d      *desk
	files  *folder
	dead   chan struct{}
	second int // the next controller dies with this call; 0: it does not
	deaths int
	all    []*desk

	peers map[string]*peer
	seats []wire.Watch      // what the agent knows
	ids   map[string]string // by the Key
	told  map[string]bool   // the seats that a command knows of and has not given back
}

func (w *world) start() {
	w.d = start(w.T, w.files, nil)
	w.all = append(w.all, w.d)
	w.peers = map[string]*peer{}
}

// again starts the next controller with what the folder holds at the moment of the death.
func (w *world) again() {
	w.Helper()
	w.files.mu.Lock()
	died := w.files.died
	next := &folder{last: w.files.last, lines: map[store.Kind][]line{}, dead: w.dead, dies: w.second}
	for k, l := range w.files.lines {
		next.lines[k] = slices.Clone(l)
	}
	w.files.mu.Unlock()
	if !died {
		w.Fatalf("%s: no answer from a controller that lives", w.name)
	}
	w.deaths++
	w.second = 0
	for _, p := range w.peers {
		p.Close()
	}
	w.files = next
	w.start()
	stored := map[string]bool{}
	for _, j := range seatsIn(w, w.files) {
		stored[j.ID] = true
	}
	for id := range w.told {
		if w.files.stored() != nil && !stored[id] {
			w.Errorf("%s: the seat %s was told and is lost with the restart", w.name, id)
		}
	}
}

// hear returns the next line, or false when none comes.
func hear(p *peer) (wire.Line, bool) {
	select {
	case l, open := <-p.lines:
		return l, open
	case <-time.After(20 * time.Second):
		return wire.Line{}, false
	}
}

func (w *world) peer(who string) *peer {
	if p := w.peers[who]; p != nil {
		return p
	}
	h, g := hello("win-1"), wire.Gate{Role: wire.Owner}
	h.Who = who
	if who == "agent" {
		h, g = hello("linux-1"), wire.Gate{Role: wire.Agent, Machine: "linux-1"}
	}
	p := w.d.enter(g, h)
	if l, ok := hear(p); !ok || l.Kind != wire.KindWelcome {
		return nil
	}
	w.peers[who] = p
	return p
}

// ask says a line until it is answered.
func (w *world) ask(who, kind string, body any) wire.Answer {
	w.Helper()
	for range 10 {
		p := w.peer(who)
		if p == nil {
			w.again()
			continue
		}
		p.n++
		p.say(kind, p.n, body)
		for {
			l, ok := hear(p)
			if !ok {
				w.again()
				break
			}
			switch l.Kind {
			case wire.KindSeats:
				w.seats = decode[wire.Seats](w.T, l).Seats
			case wire.KindSeat:
				w.seat(decode[wire.Granted](w.T, l).Seat)
			case wire.KindAnswer:
				a := decode[wire.Answer](w.T, l)
				if a.Seat != nil {
					w.seat(*a.Seat)
				}
				return a
			}
		}
	}
	w.Fatalf("%s: %s gets no answer to %s", w.name, who, kind)
	return wire.Answer{}
}

// seat looks at a seat that a command was told: it has to be on the disk, with what was there before, and there must be room for it.
func (w *world) seat(s wire.Seat) {
	w.Helper()
	var held int64
	there := false
	for _, j := range seatsIn(w, w.files) {
		held += j.Given.Mem
		there = there || j.ID == s.ID
	}
	if !there {
		w.Errorf("%s: %s was told and is not stored", w.name, s.ID)
	}
	if held > 62<<30 {
		w.Errorf("%s: %d GiB of 62 are given", w.name, held>>30)
	}
	var side board.Side
	if err := json.Unmarshal(w.files.stored().Side, &side); err != nil {
		w.Fatal(err)
	}
	if s.ID == w.ids["a"] && !slices.Equal(side.Jobs[s.ID].Old, []string{"old-1"}) {
		w.Errorf("%s: %s was told before it was stored what was there: %q", w.name, s.ID, side.Jobs[s.ID].Old)
	}
	w.told[s.ID] = true
}

func (w *world) round(works ...wire.Work) {
	w.Helper()
	time.Sleep(5 * time.Second)
	r := round("linux-1")
	r.Works = works
	w.ask("agent", wire.KindReport, r)
	for _, s := range w.seats {
		if s.Look {
			w.ask("agent", wire.KindSeen, wire.Seen{ID: s.ID, Containers: []string{"old-1"}})
		}
	}
}

// submit asks for a job, and the same Key always gives the same one.
func (w *world) submit(who, key string, r wire.Submit) wire.Answer {
	w.Helper()
	a := w.ask(who, wire.KindSubmit, r)
	if a.Code != 0 {
		w.Fatalf("%s: %s: code %d, %s", w.name, key, a.Code, a.Reason)
	}
	for k, id := range w.ids {
		if (k == key) != (id == a.Job.ID) {
			w.Errorf("%s: %s has %s and %s has %s", w.name, k, id, key, a.Job.ID)
		}
	}
	w.ids[key] = a.Job.ID
	return a
}

// enter waits for the seat and works in it.
func (w *world) enter(who, key string) {
	w.Helper()
	id := w.ids[key]
	for range 60 {
		a := w.ask(who, wire.KindWait, wire.Wait{ID: id, Runs: true})
		if a.Code != 0 {
			w.Fatalf("%s: %s waits: code %d, %s", w.name, id, a.Code, a.Reason)
		}
		if a.Seat != nil {
			if a := w.ask(who, wire.KindHold, wire.Hold{ID: id}); a.Code != 0 {
				w.Errorf("%s: %s may not start: code %d, %s", w.name, id, a.Code, a.Reason)
			}
			return
		}
		w.round()
	}
	w.Fatalf("%s: %s gets no seat", w.name, id)
}

func (w *world) done(who, key string) {
	w.Helper()
	id := w.ids[key]
	delete(w.told, id)
	if a := w.ask(who, wire.KindDone, wire.Done{ID: id, Exit: exit(0)}); a.Code != 0 && a.Code != 4 {
		w.Errorf("%s: the end of %s: code %d, %s", w.name, id, a.Code, a.Reason)
	}
}

// day runs the whole of it. It returns how many calls that write there were.
func day(t *testing.T, dies, second int, after bool) (calls int) {
	synctest.Test(t, func(t *testing.T) {
		w := &world{T: t, name: fmt.Sprintf("death at call %d (after it: %v), then at %d", dies, after, second), dead: make(chan struct{}), second: second,
			ids: map[string]string{}, told: map[string]bool{}}
		w.files = &folder{dies: dies, after: after, dead: w.dead}
		w.start()
		defer func() {
			close(w.dead)
			for _, d := range w.all {
				d.close()
			}
		}()
		for range 14 {
			w.round()
		}
		a := request("a", 40)
		a.Containers = []string{"shop-db"}
		w.submit("ca", "a", a)
		w.submit("cb", "b", request("b", 40))
		w.enter("ca", "a")
		w.round(seen1(w.ids["a"], "shop-db")...)
		w.ask("owner", wire.KindPause, wire.Pause{Machine: "lab-1", Paused: true})
		w.done("ca", "a")
		w.enter("cb", "b")
		w.submit("cc", "c", request("c", 40))
		w.done("cb", "b")
		w.round()
		w.round()
		w.ask("cc", wire.KindLeave, wire.One{ID: w.ids["c"]}) // it has the seat by now, or it waits
		delete(w.told, w.ids["c"])
		w.ask("owner", wire.KindCancel, wire.One{ID: w.ids["c"]})
		for range 65 { // until the state was stored once more
			w.round()
		}

		if want := min(dies, 1) + min(second, 1); w.deaths != want {
			t.Errorf("%s: it died %d times, want %d", w.name, w.deaths, want)
		}
		if s := seatsIn(w, w.files); len(s) != 0 {
			t.Errorf("%s: at the end there are still %d seats", w.name, len(s))
		}
		lines, count := read[view.Job](t, w.files, store.Jobs), map[string]int{}
		for _, j := range lines {
			count[j.ID]++
			for _, what := range []string{"granted", "running", "ended"} {
				n := 0
				for _, m := range j.Moments {
					if m.What == what {
						n++
					}
				}
				if n > 1 || n == 0 && j.ID != w.ids["c"] {
					t.Errorf("%s: %s was %s %d times: %+v", w.name, j.ID, what, n, j.Moments)
				}
			}
			if j.ID != w.ids["c"] && j.Result != "finished" {
				t.Errorf("%s: %s is %s", w.name, j.ID, j.Result)
			}
		}
		if want := map[string]int{w.ids["a"]: 1, w.ids["b"]: 1, w.ids["c"]: 1}; !maps.Equal(count, want) {
			t.Errorf("%s: the lines of the jobs are %v, want %v", w.name, count, want)
		}
		var side board.Side
		if err := json.Unmarshal(w.files.stored().Side, &side); err != nil || len(side.Jobs) != 0 {
			t.Errorf("%s: beside the state there is still %+v, %v", w.name, side.Jobs, err)
		}
		pauses := 0
		for _, e := range read[store.Event](t, w.files, store.Events) {
			if e.What == "pause" {
				pauses++
			}
		}
		if pauses == 0 {
			t.Errorf("%s: there is no trace of the pause", w.name)
		}
		w.files.let(func() { calls = w.files.calls })
	})
	return calls
}

// The controller dies at each of its calls of the Store, before it has any effect and after it, and the next one dies again soon after.
// No seat is lost or given twice, and what a command was told stays true.
func TestDyingAtEveryStep(t *testing.T) {
	calls := day(t, 0, 0, false)
	if calls < 40 {
		t.Fatalf("only %d calls: this day is too short", calls)
	}
	t.Logf("%d calls", calls)
	for _, after := range []bool{false, true} {
		for _, second := range []int{0, 1, 2, 3} {
			t.Run(fmt.Sprint("after ", after, ", again at ", second), func(t *testing.T) {
				t.Parallel()
				for dies := 1; dies <= calls && !t.Failed(); dies++ {
					day(t, dies, second, after)
				}
			})
		}
	}
}
