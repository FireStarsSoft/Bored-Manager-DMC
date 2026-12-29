package tui

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// press fits and presses, as Run does.
func press(m Model, width, height int, keys ...Key) (Model, Do) {
	do := Nothing
	for _, k := range keys {
		m, do = m.fit(width, height).Press(k)
	}
	return m.fit(width, height), do
}

func start(t testing.TB, name string) Model {
	return Model{Focus: Waiting, Now: here}.take(answer(t, name), here)
}

func TestKeysMoveTheMark(t *testing.T) {
	const w, h = 120, 31 // four of nine jobs run in sight, three of eleven wait
	for _, c := range []struct {
		name string
		keys []Key
		list List
		id   string
		top  [2]int
	}{
		{"at the start on the first that waits", nil, Waiting, "j161", [2]int{0, 0}},
		{"down", []Key{KeyDown}, Waiting, "j154", [2]int{0, 0}},
		{"down over the edge", []Key{KeyDown, KeyDown, KeyDown}, Waiting, "j162", [2]int{0, 1}},
		{"and up again without a jump", []Key{KeyDown, KeyDown, KeyDown, KeyUp}, Waiting, "j160", [2]int{0, 1}},
		{"up at the top", []Key{KeyUp}, Waiting, "j161", [2]int{0, 0}},
		{"a page down", []Key{KeyPgDn}, Waiting, "j162", [2]int{0, 3}},
		{"a page down and up", []Key{KeyPgDn, KeyPgUp}, Waiting, "j161", [2]int{0, 0}},
		{"to the end", []Key{KeyPgDn, KeyPgDn, KeyPgDn, KeyPgDn, KeyPgDn}, Waiting, "j169", [2]int{0, 8}},
		{"the machines come after the last list", []Key{KeyTab}, Machines, "win-1", [2]int{0, 0}},
		{"then the jobs that run", []Key{KeyTab, KeyTab}, Running, "j150", [2]int{0, 0}},
		{"all around", []Key{KeyTab, KeyTab, KeyTab}, Waiting, "j161", [2]int{0, 0}},
		{"and back", []Key{KeyBack}, Running, "j150", [2]int{0, 0}},
		{"back to the machines", []Key{KeyBack, KeyBack}, Machines, "win-1", [2]int{0, 0}},
		{"down in them", []Key{KeyTab, KeyDown, KeyDown}, Machines, "linux-1", [2]int{0, 0}},
		{"not over their end", []Key{KeyTab, KeyPgDn, KeyDown}, Machines, "lab-1", [2]int{0, 0}},
		{"they keep the mark", []Key{KeyTab, KeyDown, KeyTab, KeyBack}, Machines, "win-1/wsl", [2]int{0, 0}},
		{"each list scrolls by itself; four jobs are in sight", []Key{KeyPgDn, KeyBack, KeyPgDn}, Running, "j155", [2]int{4, 3}},
		{"and keeps its place", []Key{KeyPgDn, KeyBack, KeyPgDn, KeyTab}, Waiting, "j162", [2]int{4, 3}},
	} {
		m, _ := press(start(t, "screen-busy").fit(w, h), w, h, c.keys...)
		id := m.Selected
		if m.Focus == Machines {
			id = m.Machine
		}
		if m.Focus != c.list || id != c.id || [2]int(m.Top[:2]) != c.top {
			t.Errorf("%s: list %d, %s, from %v; want list %d, %s, from %v", c.name, m.Focus, id, m.Top, c.list, c.id, c.top)
		}
	}
}

func TestPages(t *testing.T) {
	const w, h = 120, 30
	m := start(t, "job")
	m, do := press(m, w, h, KeyEnter)
	if m.Page != Detail || do != Ask || m.Selected != "j143" {
		t.Fatalf("Enter: page %d, do %d, %s", m.Page, do, m.Selected)
	}
	if m, do = press(m, w, h, KeyUp); m.Selected != "j142" || m.Focus != Running || do != Ask {
		t.Errorf("up on the page of a job goes through both lists: %s, list %d, do %d", m.Selected, m.Focus, do)
	}
	if m, do = press(m, w, h, KeyUp, KeyUp, KeyUp); m.Selected != "j140" || do != Nothing {
		t.Errorf("at the first job: %s, do %d", m.Selected, do)
	}
	if m, _ = press(m, w, h, KeyHelp); m.Page != Help {
		t.Errorf("?: page %d", m.Page)
	}
	if m, _ = press(m, w, h, KeyEsc); m.Page != Overview || m.Selected != "j140" || m.Focus != Running {
		t.Errorf("Esc: page %d, %s, list %d", m.Page, m.Selected, m.Focus)
	}
	for _, k := range []Key{KeyQuit, KeyCtrlC} {
		for _, p := range []Page{Overview, Detail, Help} {
			m.Page = p
			if _, do := m.Press(k); do != Quit {
				t.Errorf("%q on page %d does %d", k, p, do)
			}
		}
	}
	m = start(t, "job")
	m.Away = errors.New("cut")
	if m, do = press(m, w, h, KeyEnter); m.Page != Overview || do != Nothing {
		t.Error("Enter opens a page that nobody can fill")
	}
	// Help is longer than a small window.
	m, _ = press(start(t, "job"), 80, 24, KeyHelp, KeyPgDn, KeyPgDn, KeyPgDn)
	if text := m.Draw(80, 24).Text(); !strings.Contains(text, "This screen only shows.") || strings.Contains(text, "What the Words Mean") {
		t.Errorf("the end of the help is not reached:\n%s", text)
	}
	says(t, "keys of a long page", m.Draw(80, 24).Text(), "PgUp PgDn Scroll")
	says(t, "keys of a page that fits", m.Draw(120, 60).Text(), "!!PgUp PgDn Scroll")
	if up, _ := press(m, 80, 24, KeyUp); up.Skip != m.Skip-1 {
		t.Errorf("up at the end: from %d to %d", m.Skip, up.Skip)
	}
}

func TestPace(t *testing.T) {
	for _, c := range []struct {
		from int64
		k    Key
		want []int64
	}{
		{0, KeyFaster, []int64{500, 250, 100, 100}},
		{0, KeySlower, []int64{2000, 5000, 10000, 30000, 30000}},
		{700, KeyFaster, []int64{500}},
		{700, KeySlower, []int64{1000}},
		{40000, KeySlower, []int64{40000}},
		{40000, KeyFaster, []int64{30000}},
	} {
		m := Model{Every: time.Duration(c.from) * time.Millisecond}
		for i, want := range c.want {
			if m, _ = m.Press(c.k); m.Every.Milliseconds() != want {
				t.Errorf("from %d, %q %d times: %v, want %d ms", c.from, c.k, i+1, m.Every, want)
			}
		}
	}
}

// The pace is that of the controller until somebody chooses another one.
func TestWhoSaysThePace(t *testing.T) {
	said := func(ms int64) *view.Answer {
		a := answer(t, "job")
		a.Controller.Refresh = ms
		return a
	}
	m := Model{Now: here}
	says(t, "before the first answer", m.Draw(120, 30).Text(), "  Every 1000 ms  ")
	says(t, "that of the controller", m.take(said(250), here).Draw(120, 30).Text(), "  Every 250 ms  ")
	says(t, "in milliseconds, however long", m.take(said(15000), here).Draw(120, 30).Text(), "  Every 15000 ms  ")
	says(t, "an old controller does not say it", m.take(said(0), here).Draw(120, 30).Text(), "  Every 1000 ms  ")
	says(t, "without sense", m.take(said(1), here).Draw(120, 30).Text(), "  Every 100 ms  ")
	says(t, "without sense", m.take(said(1<<62), here).Draw(120, 30).Text(), "  Every 1000 ms  ")
	m, _ = m.take(said(5000), here).Press(KeyFaster)
	if m = m.take(said(5000), here); m.Every != 2*time.Second {
		t.Errorf("an answer takes back what + has set: %v", m.Every)
	}
	m = Model{Every: 300 * time.Millisecond, Chosen: true}
	if m = m.take(said(5000), here); m.Every != 300*time.Millisecond {
		t.Errorf("the option does not win: %v", m.Every)
	}
}

func TestTheMarkStaysOnItsJob(t *testing.T) {
	m := start(t, "screen-busy")
	m.Selected = "j160"
	a := answer(t, "screen-busy")
	slices.Reverse(a.Waiting)
	if m = m.take(a, here); m.Selected != "j160" || m.Focus != Waiting {
		t.Errorf("another order: %s", m.Selected)
	}
	a = answer(t, "screen-busy")
	a.Running, a.Waiting = append(a.Running, a.Waiting[2]), slices.Delete(a.Waiting, 2, 3)
	if m = m.take(a, here); m.Selected != "j160" || m.Focus != Running {
		t.Errorf("it got its seat: %s in list %d", m.Selected, m.Focus)
	}
	a = answer(t, "screen-busy")
	a.Waiting = slices.Delete(a.Waiting, 2, 3)
	if m = m.take(a, here); m.Selected != "j159" || m.Focus != Running {
		t.Errorf("it ended: %s in list %d, want the last that runs", m.Selected, m.Focus)
	}
	m.Page, m.Selected = Detail, "j159"
	a.Running = a.Running[:3]
	if m = m.take(a, here); m.Selected != "j159" {
		t.Errorf("on its page it ended: %s", m.Selected)
	}
	a = answer(t, "screen-start")
	m.Page = Overview
	if m = m.take(a, here); m.Selected != "" || m.Focus != Machines || m.Machine != "win-1" {
		t.Errorf("no job is left: %q, list %d, %s", m.Selected, m.Focus, m.Machine)
	}
	m.Machine = "linux-1"
	if m = m.take(answer(t, "job"), here); m.Focus != Machines || m.Machine != "linux-1" {
		t.Errorf("jobs again: the mark leaves its machine for %q", m.Selected)
	}
	a = answer(t, "job")
	a.Machines = slices.Delete(a.Machines, 2, 3)
	if m = m.take(a, here); m.Machine != "lab-1" {
		t.Errorf("the machine is gone: %q, want the one in its place", m.Machine)
	}
	a.Machines = nil
	if m = m.take(a, here); m.Focus != Waiting || m.Selected != "j143" {
		t.Errorf("no machine is left: list %d, %q", m.Focus, m.Selected)
	}
	if m = start(t, "screen-start"); m.Focus != Machines || m.Machine != "win-1" {
		t.Errorf("at the start without a job: list %d, %q", m.Focus, m.Machine)
	}
}

// late: an answer about another job than the one of the page.
func TestDetailsOfAnotherJobAreLate(t *testing.T) {
	m, _ := press(start(t, "job"), 120, 30, KeyEnter)
	a := answer(t, "job")
	if n := m.hear(news{data: a, detail: a, id: "j142"}, here); n.Detail != nil {
		t.Error("they are shown")
	}
	n := m.hear(news{data: a, detail: a, id: "j143"}, here)
	if n.Detail == nil {
		t.Error("those of the job are not shown")
	}
	if n = n.hear(news{data: a, missing: errors.New("no job j143"), id: "j143"}, here); n.Detail == nil || n.Missing == nil || n.Away != nil {
		t.Error("an answer without details takes away the old ones, or counts as no answer")
	}
	if n = n.hear(news{err: errors.New("cut")}, here); n.Data == nil || n.Away == nil {
		t.Error("the old numbers are gone")
	}
}

// Any keys, answers and sizes, in any order: no panic, and the picture has its size.
func TestRandomKeys(t *testing.T) {
	keys := []Key{KeyUp, KeyDown, KeyPgUp, KeyPgDn, KeyEnter, KeyEsc, KeyTab, KeyBack, KeyLeft, KeyRight, KeyFaster, KeySlower, KeyHelp, "x", KeyDown, KeyDown, KeyEnter}
	all, curves := samples(t), odd(t)
	for seed := range uint64(300) {
		r := rand.New(rand.NewPCG(seed, 1))
		m, w, h := Model{}, 120, 30
		var did []string
		func() {
			defer func() {
				if p := recover(); p != nil {
					t.Errorf("seed %d, %v: %v", seed, did, p)
				}
			}()
			for range 120 {
				switch n := r.IntN(20); {
				case n == 0:
					w, h = r.IntN(260), r.IntN(70)
				case n == 1:
					a := all[r.IntN(len(all))]
					m = m.hear(news{data: a, detail: a, id: m.Selected}, here)
				case n == 2:
					m = m.hear(news{err: errors.New("cut")}, here)
				case n == 3:
					m = m.recall(past{question: question{machine: m.Machine, span: m.Span}, data: curves[r.IntN(len(curves))]})
				case n == 4:
					m = m.recall(past{data: curves[r.IntN(len(curves))]})
				case n == 5:
					m = m.recall(past{question: question{machine: m.Machine, span: m.Span}, err: errors.New(evil)})
				default:
					k := keys[r.IntN(len(keys))]
					did = append(did, string(k))
					m, _ = m.Press(k)
				}
				m = m.fit(w, h)
				right(t, fmt.Sprintf("seed %d after %v", seed, did), m.Draw(w, h), w, h)
			}
		}()
		if t.Failed() {
			return
		}
	}
}

// samples are all answers there are, and some that no controller should send.
func samples(t testing.TB) []*view.Answer {
	all := []*view.Answer{hostile(t), {}, {Job: &view.Job{}}, crowded(t)}
	for _, d := range drawings {
		all = append(all, answer(t, d.file()))
	}
	return append(all, answer(t, "job"), answer(t, "closed"), answer(t, "history"))
}
