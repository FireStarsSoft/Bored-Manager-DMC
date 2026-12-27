package store

import (
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/windows"
)

// hold opens a file as a scanner does: nobody can write or replace it meanwhile.
func hold(t *testing.T, path string) (letGo func()) { return share(t, path, windows.FILE_SHARE_READ) }

func share(t *testing.T, path string, mode uint32) (letGo func()) {
	t.Helper()
	p, err := windows.UTF16PtrFromString(path)
	must(t, err)
	h, err := windows.CreateFile(p, windows.GENERIC_READ, mode, nil, windows.OPEN_EXISTING, 0, 0)
	must(t, err)
	return func() { windows.CloseHandle(h) }
}

// The waits are those of a bubble, so they take no time.
func TestAScannerHasTheFile(t *testing.T) {
	d := open(t, t.TempDir())
	must(t, d.Save(state("0.1.0", "1")))
	must(t, d.Add(Events, noon, event(noon, "a")))
	synctest.Test(t, func(t *testing.T) {
		letGo := hold(t, d.file(stateName))
		go func() {
			time.Sleep(500 * time.Millisecond)
			letGo()
		}()
		must(t, d.Save(state("0.1.0", "2")))
		wantState(t, d, "2")

		letGo = hold(t, d.file("events/2026-12-27.jsonl"))
		go func() {
			time.Sleep(500 * time.Millisecond)
			letGo()
		}()
		must(t, d.Add(Events, noon, event(noon, "b")))

		// It never lets go: the loop must not wait for long, and the old state stays.
		letGo = hold(t, d.file(stateName))
		start := time.Now()
		if d.Save(state("0.1.0", "3")) == nil {
			t.Error("a file that is held was replaced")
		}
		if took := time.Since(start); took < time.Second || took > 5*time.Second {
			t.Errorf("it gave up after %v", took)
		}
		letGo()
		wantState(t, d, "2")
	})
	if got := texts(t, d, noon, noon); got != "a b" {
		t.Errorf("lines %q", got)
	}
}

// One that lets nobody read either.
func TestAScannerHasTheFileAlone(t *testing.T) {
	d := open(t, t.TempDir())
	must(t, d.Save(state("0.1.0", "1")))
	must(t, d.Add(Events, noon, event(noon, "a")))
	synctest.Test(t, func(t *testing.T) {
		alone := func(name string) {
			letGo := share(t, d.file(name), 0)
			go func() {
				time.Sleep(500 * time.Millisecond)
				letGo()
			}()
		}
		alone(stateName)
		wantState(t, d, "1")
		alone(stateName)
		must(t, d.Keep("0.1.0"))
		alone("events/2026-12-27.jsonl")
		if got := texts(t, d, noon, noon); got != "a" {
			t.Errorf("lines %q", got)
		}
	})
}
