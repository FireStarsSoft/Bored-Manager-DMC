package tray

import (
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
