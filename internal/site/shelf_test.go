package site

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/door"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// The controller hears of the file that lies there now, and of none while that is not known. It never waits for a file to be read.
func TestShelf(t *testing.T) {
	dir := t.TempDir()
	s := NewShelf(dir)
	path := filepath.Join(dir, door.AgentLinux)
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	put := func(text string, at time.Time) string {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(text))
		return hex.EncodeToString(sum[:])
	}
	// look is the first answer after the time between two looks, and settled the one when all is read.
	look := func() (int64, string) {
		s.mu.Lock()
		for _, f := range s.files {
			f.looked = time.Time{}
		}
		s.mu.Unlock()
		return s.Program(view.KindLinux)
	}
	settled := func() (int64, string) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
			s.mu.Lock()
			reads := s.files[view.KindLinux].reads
			s.mu.Unlock()
			if !reads {
				return s.Program(view.KindLinux)
			}
		}
		t.Fatal("it reads for ever")
		return 0, ""
	}

	if _, sum := look(); sum != "" {
		t.Errorf("no file: %q", sum)
	}
	first := put("the first", old)
	if _, sum := s.Program(view.KindLinux); sum != "" {
		t.Errorf("looked again too soon: %q", sum)
	}
	if _, sum := look(); sum != "" {
		t.Errorf("it has waited until the file was read: %q", sum)
	}
	if n, sum := settled(); n != 9 || sum != first {
		t.Errorf("the first: %d, %q", n, sum)
	}
	if _, sum := look(); sum != first || s.files[view.KindLinux].reads {
		t.Errorf("the same file is read again, or forgotten: %q", sum)
	}

	// Another one of the same size. What was said before does not count from the look that sees it.
	second := put("the other", old.Add(time.Minute))
	if _, sum := look(); sum != "" {
		t.Errorf("the file is another one, and it still says %q", sum)
	}
	if _, sum := settled(); sum != second {
		t.Errorf("the other: %q", sum)
	}

	// One that was written just now could be written once more in the same tick. It is said, and read again.
	third := put("the third", time.Now())
	look()
	if _, sum := settled(); sum != third || !s.files[view.KindLinux].fresh {
		t.Errorf("a fresh one: %q", sum)
	}
	at := s.files[view.KindLinux].changed
	fourth := put("the forth", at)
	if _, sum := look(); sum != third {
		t.Errorf("while a fresh one is read again: %q", sum)
	}
	if _, sum := settled(); sum != fourth {
		t.Errorf("written again in the same tick: %q", sum)
	}

	if _, sum := s.Program(view.KindWSL); sum != "" {
		t.Errorf("for WSL: %q", sum)
	}
	if _, sum := s.Program(view.KindWindows); sum != "" {
		t.Errorf("there is none for Windows: %q", sum)
	}
	put("", old)
	if _, sum := look(); sum != "" {
		t.Errorf("an empty one: %q", sum)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	err = f.Truncate(wire.MostProgram + 1)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, sum := look(); sum != "" || s.files[view.KindLinux].reads {
		t.Errorf("one that is too large: %q", sum)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, sum := look(); sum != "" || s.files[view.KindLinux].reads {
		t.Errorf("a folder: %q", sum)
	}
}
