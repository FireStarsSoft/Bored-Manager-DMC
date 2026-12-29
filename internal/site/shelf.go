package site

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// Shelf knows which programs the door gives away, for a controller that asks again and again and must not wait. It reads a file only when that
// is another one than before, and in a goroutine of its own: until that has ended, there is none.
type Shelf struct {
	folder string
	mu     sync.Mutex
	files  map[string]*shelved // by the kind of the machine
}

// shelved is what is known of one file.
type shelved struct {
	looked  time.Time
	reads   bool
	size    int64
	changed time.Time
	sum     string // of the file with this size and this time; empty: none
	fresh   bool   // it was written just before it was read, so another one could have the same size and time
}

const (
	shelfLook = 5 * time.Second // between two looks at a file
	// shelfFresh is far more than the clock of a file system may be coarse.
	shelfFresh = 3 * time.Second
)

// NewShelf is for the folder with the programs, see Agents of [Site].
func NewShelf(folder string) *Shelf { return &Shelf{folder: folder, files: map[string]*shelved{}} }

// Program returns the size and the SHA-256 of the one for this kind of machine, in 64 digits. The sum is empty when there is none, or when it
// is not known yet.
func (s *Shelf) Program(kind string) (size int64, sum string) {
	name := programs[kind]
	if name == "" {
		return 0, ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.files[kind]
	if f == nil {
		f = &shelved{}
		s.files[kind] = f
	}
	if !f.reads && time.Since(f.looked) >= shelfLook {
		f.looked = time.Now()
		path := filepath.Join(s.folder, name)
		i, err := os.Stat(path)
		switch {
		case err != nil || !i.Mode().IsRegular() || i.Size() == 0 || i.Size() > wire.MostProgram:
			*f = shelved{looked: f.looked}
		case f.sum == "" || f.fresh || i.Size() != f.size || !i.ModTime().Equal(f.changed):
			if i.Size() != f.size || !i.ModTime().Equal(f.changed) {
				f.sum = "" // what was said of the one before is wrong by now
			}
			f.reads = true
			go s.read(f, path)
		}
	}
	return f.size, f.sum
}

// read takes the sum of a file. One that changes meanwhile has none: the next look finds it again.
func (s *Shelf) read(f *shelved, path string) {
	now := shelved{}
	if in, err := os.Open(path); err == nil {
		began := time.Now()
		was, err := in.Stat()
		h := sha256.New()
		if err == nil && was.Mode().IsRegular() {
			var n int64
			if n, err = io.Copy(h, io.LimitReader(in, wire.MostProgram+1)); err == nil {
				if is, err := os.Stat(path); err == nil && n == was.Size() && is.Size() == n && is.ModTime().Equal(was.ModTime()) && os.SameFile(was, is) {
					now = shelved{size: n, changed: was.ModTime(), sum: hex.EncodeToString(h.Sum(nil)), fresh: began.Sub(was.ModTime()).Abs() < shelfFresh}
				}
			}
		}
		in.Close()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now.looked = f.looked
	*f = now
}
