package tui

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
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
	return Model{Focus: Waiting, Every: Paces[1], Now: here}.take(answer(t, name), here)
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
		{"the other list", []Key{KeyTab}, Running, "j150", [2]int{0, 0}},
		{"each list scrolls by itself; with the details gone five jobs are in sight", []Key{KeyPgDn, KeyTab, KeyPgDn}, Running, "j156", [2]int{4, 3}},
		{"and keeps its place", []Key{KeyPgDn, KeyTab, KeyPgDn, KeyTab}, Waiting, "j162", [2]int{4, 3}},
	} {
		m, _ := press(start(t, "screen-busy").fit(w, h), w, h, c.keys...)
		if m.Focus != c.list || m.Selected != c.id || m.Top != c.top {
			t.Errorf("%s: list %d, %s, from %v; want list %d, %s, from %v", c.name, m.Focus, m.Selected, m.Top, c.list, c.id, c.top)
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
	says(t, "keys of a page that fits", m.Draw(120, 60).Text(), "!!PgUp")
	if up, _ := press(m, 80, 24, KeyUp); up.Skip != m.Skip-1 {
		t.Errorf("up at the end: from %d to %d", m.Skip, up.Skip)
	}
}

func TestPace(t *testing.T) {
	m := Model{}
	for _, c := range []struct {
		k    Key
		want time.Duration
	}{{KeyFaster, 2}, {KeyFaster, 2}, {KeySlower, 5}, {KeySlower, 10}, {KeySlower, 30}, {KeySlower, 30}, {KeyFaster, 10}} {
		if m, _ = m.Press(c.k); m.Every != c.want*time.Second {
			t.Fatalf("%q: %v, want %d s", c.k, m.Every, c.want)
		}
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
	if m = m.take(a, here); m.Selected != "" {
		t.Errorf("no job is left: %s", m.Selected)
	}
	if m = m.take(answer(t, "job"), here); m.Selected != "j143" {
		t.Errorf("jobs again: %q", m.Selected)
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
	keys := []Key{KeyUp, KeyDown, KeyPgUp, KeyPgDn, KeyEnter, KeyEsc, KeyTab, KeyFaster, KeySlower, KeyHelp, "x", KeyDown, KeyDown, KeyEnter}
	all := samples(t)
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
		all = append(all, answer(t, "screen-"+d.name))
	}
	return append(all, answer(t, "job"), answer(t, "closed"), answer(t, "history"))
}
