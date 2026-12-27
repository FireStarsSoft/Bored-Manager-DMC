package store

import (
	"errors"
	"os"
	"slices"
	"testing"

	"golang.org/x/sys/unix"
)

// /dev/full takes nothing, as a disk without room.
func TestAFullDisk(t *testing.T) {
	d := open(t, t.TempDir())
	must(t, d.Save(state("0.1.0", "1")))
	must(t, os.Symlink("/dev/full", d.file(halfName)))
	if err := d.Save(state("0.1.0", "2")); !errors.Is(err, unix.ENOSPC) {
		t.Errorf("a full disk: %v", err)
	}
	wantState(t, d, "1")
	if n := names(t, d); slices.Contains(n, halfName) {
		t.Errorf("files: %v", n)
	}
	must(t, d.Save(state("0.1.0", "3")))
	wantState(t, d, "3")
}

func TestOnlyForThisUser(t *testing.T) {
	path := t.TempDir() + "/dmc"
	d := open(t, path)
	must(t, d.Save(state("0.1.0", "1")))
	must(t, d.Add(Events, noon, event(noon, "a")))
	for name, want := range map[string]os.FileMode{"": 0o700, lockName: 0o600, stateName: 0o600, "events": 0o700, "events/2026-12-27.jsonl": 0o600} {
		i, err := os.Stat(d.file(name))
		must(t, err)
		if i.Mode().Perm() != want {
			t.Errorf("%q has the mode %o, want %o", name, i.Mode().Perm(), want)
		}
	}
}
