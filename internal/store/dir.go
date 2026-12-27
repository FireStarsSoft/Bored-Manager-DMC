package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// The files beside those of the lines. There is one name for all that is half-written: only one process works here, and it writes
// one such file at a time.
const (
	lockName  = "lock"
	stateName = "state.json"
	halfName  = "state.tmp"
)

// Dir is the folder of one controller. Its methods may be called from several goroutines: mu is held by those that write; Load, Each
// and Free only read files.
type Dir struct {
	path string
	mu   sync.Mutex
	lock *os.File // owned by mu; nil: closed

	// How a file and a folder reach the disk. Only tests put something else here, before they use d.
	sync    func(*os.File) error
	syncDir func(path string) error
}

// Open makes the folder when it is missing, takes its lock and removes a half-written state. The system gives the lock back when
// the process ends, however it ends. [ErrBusy]: another process has it.
func Open(path string) (*Dir, error) {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(path, lockName), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lock(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	d := &Dir{path: path, lock: f, sync: (*os.File).Sync, syncDir: syncDir}
	// It was never the state. One that cannot be removed does no harm: the next Save writes over it.
	_ = os.Remove(d.file(halfName))
	return d, nil
}

// Close gives the lock back. Nothing can be written after it.
func (d *Dir) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.lock == nil {
		return nil
	}
	f := d.lock
	d.lock = nil
	return f.Close()
}

// Free returns the bytes that this user can still write on the file system of the folder.
func (d *Dir) Free() (int64, error) { return free(d.path) }

func (d *Dir) file(name string) string { return filepath.Join(d.path, name) }

// begin takes mu for something that writes. Without the lock the folder may belong to another process.
func (d *Dir) begin() error {
	d.mu.Lock()
	if d.lock == nil {
		d.mu.Unlock()
		return errors.New("the folder of the state is closed")
	}
	return nil
}

// patient tries again for about a second while another program has the file open: on Windows a virus scanner does that to a file that
// was just written, and some let nobody read it either. The loop of the controller waits meanwhile, so it must not be much longer.
func patient(f func() error) error {
	for wait := 5 * time.Millisecond; ; wait *= 2 {
		err := f()
		if err == nil || !inUse(err) || wait > time.Second {
			return err
		}
		time.Sleep(wait)
	}
}
