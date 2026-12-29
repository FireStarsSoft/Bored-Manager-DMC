package tray

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// To find out what can be opened takes long, and a look comes every two seconds: only a menu that is about to open asks for it.
func TestALookDoesNotSearch(t *testing.T) {
	files, write := place(t)
	write("up", "")
	h, searched := still(), 0
	h.offers = func(s *Seen) { searched++; s.Overview = searched == 1; s.Log = true }
	m := newModel(Options{Files: files}, h)
	for range 3 {
		m.look()
	}
	if searched != 0 {
		t.Errorf("%d times in 3 looks", searched)
	}
	m.ask(0)
	m.look()
	if s := m.now(); searched != 1 || !s.Overview || !s.Log || s.SignIn == nil {
		t.Errorf("after %d times: %+v", searched, s)
	}
	m.ask(time.Hour)
	if searched != 1 {
		t.Error("again too soon")
	}
	m.ask(0)
	if s := m.now(); searched != 2 || s.Overview {
		t.Errorf("dmc is gone, after %d times: %+v", searched, s)
	}
}

// When no browser opens the page, the menu says what to type in place of the line for it, and also what went wrong.
func TestThePageCannotBeOpened(t *testing.T) {
	files, write := place(t)
	err := errors.New("no browser is here")
	m := newModel(Options{Files: files, Typed: `D:\apps\dmc-agent.exe`, Say: func(string) {}, Page: func() error { return err }}, still())
	for _, c := range []struct{ state, line string }{{"new", "line Connect to a Controller\\u2026\n"}, {"up", "line Connection\\u2026\n"}} {
		write(c.state, "")
		m.do(Resume) // which looks
		use := "info Use: D:\\apps\\dmc-agent.exe connect\n"
		if text := written(Lines(m.now(), Windows, now)); !strings.Contains(text, c.line) || strings.Contains(text, use) {
			t.Errorf("%s before:\n%s", c.state, text)
		}
		m.do(Page)
		if text := written(Lines(m.now(), Windows, now)); strings.Contains(text, c.line) || !strings.Contains(text, use) || !strings.Contains(text, "info That did not work: no browser is here\n") {
			t.Errorf("%s:\n%s", c.state, text)
		}
		m.look()
		if !m.now().PageGone {
			t.Error("the next look forgets it")
		}
		m.noPage = time.Now().Add(-keepFailed - time.Second)
		m.look()
		if m.now().PageGone {
			t.Error("it is never tried again")
		}
	}
}

// A click is a yes to the version that stood in the line. By then the door may have another one, or none. Windows closes a menu before anything
// else happens; the desktop of Linux keeps one that is open, while this side looks again every two seconds.
func TestTheYesIsForWhatTheMenuHasShown(t *testing.T) {
	files, write := place(t)
	h := still()
	var did []string
	h.agent = func(words ...string) error { did = append(did, strings.Join(words, " ")); return nil }
	m := newModel(Options{Files: files, Say: func(string) {}}, h)
	menu := func(system, version string) []Line {
		t.Helper()
		more := ""
		if version != "" {
			more = `,"offer":{"version":"` + version + `","size":5,"sha256":"ab"}`
		}
		write("up", more)
		m.look()
		return Lines(m.now(), system, now)
	}
	shown := menu(Windows, "0.4.0")
	menu(Windows, "0.4.1")
	if m.do(Update, chosen(shown, Update)); len(did) != 1 || did[0] != "update 0.4.0" {
		t.Errorf("Windows: %q", did)
	}
	if v := chosen(menu(Windows, ""), Update); v != "" {
		t.Errorf("nothing is offered, and the menu has %q", v)
	}

	var o offers
	number := func(version string) (n int32) {
		t.Helper()
		list := menu(Linux, version)
		o.number(list)
		for _, l := range list {
			for _, l := range append(l.More, l) {
				if l.Do == Update {
					n = l.Number
				} else if l.Number != 0 {
					t.Errorf("%q has the number %d", l.Text, l.Number)
				}
			}
		}
		return n
	}
	first, next := number("0.4.0"), number("0.5.0")
	if number(""); o.version(first) != "0.4.0" || o.version(next) != "0.5.0" || number("0.4.0") != first {
		t.Errorf("%d is %q, and %d is %q", first, o.version(first), next, o.version(next))
	}
	for _, n := range []int32{-1, 0, int32(Update), int32(Quit), 100, first - 1, next + 1} {
		if v := o.version(n); v != "" {
			t.Errorf("%d is a yes to %q", n, v)
		}
	}
}
