package hold

import (
	"os"
	"path/filepath"
	"testing"
)

// The jobs belong to the user whose agent works there. Nobody else gets at them, root neither.
func TestMine(t *testing.T) {
	dir := t.TempDir()
	other := "/"
	if os.Getuid() == 0 {
		other = filepath.Join(dir, "theirs")
		if err := os.Mkdir(other, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(other, 65534, -1); err != nil {
			t.Fatal(err)
		}
	}
	for _, mines := range []string{dir, filepath.Join(dir, "none")} {
		if err := mine(mines); err != nil {
			t.Error(err)
		}
	}
	if err := mine(other); err == nil {
		t.Errorf("%s belongs to somebody else", other)
	}
}

// Somebody has removed the folder while its holder waits for room in it. There is nothing to wait for any more.
func TestHoldRefusedAndRemoved(t *testing.T) {
	t.Parallel()
	p := newPlace(t, func(s *setup) { s.Bare, s.Stuck = true, true })
	q := newRequest(p.do("exit", "0", p.path("ran")))
	p.call(q, nil).ends(Refused, 0)
	if !isAlive(p.pid(q)) {
		t.Fatal("the holder has gone before")
	}
	if err := os.RemoveAll(p.record(q)); err != nil {
		t.Fatal(err)
	}
	until(t, "the holder to go", func() bool { return !isAlive(p.pid(q)) })
}
