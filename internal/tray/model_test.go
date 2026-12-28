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
	m := newModel(Options{Files: files, Self: []string{`D:\apps\dmc-agent.exe`}, Say: func(string) {}, Page: func() error { return err }}, still())
	for _, c := range []struct{ state, line string }{{"new", "line Connect to a Controller\\u2026\n"}, {"up", "line Connection\\u2026\n"}} {
		write(c.state, "")
		m.do(Resume) // which looks
		use := "info Use: " + shown(`D:\apps\dmc-agent.exe`) + " connect\n"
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
