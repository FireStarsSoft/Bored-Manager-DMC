package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// copies is how many copies of the state are kept, each from another version of the program.
const copies = 3

// Load returns the state, or nil when there has never been one. [ErrDamaged]: there was one, and the seats in it are not known any
// more. A state of a newer form is another error, because it is whole.
func (d *Dir) Load() (*Saved, error) {
	b, err := read(d.file(stateName))
	if errors.Is(err, fs.ErrNotExist) {
		sign, err := d.trace()
		if err != nil {
			return nil, fmt.Errorf("there is no state, and it is not clear whether there was one: %w", err)
		}
		if sign != "" {
			return nil, d.damaged("it is missing, but there is " + sign)
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s Saved
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, d.damaged(err.Error())
	}
	if s.Format > Format {
		return nil, fmt.Errorf("%s has format %d and was written by version %q; this program knows format %d: start that version, or put back a copy of the state from before it",
			d.file(stateName), s.Format, s.Program, Format)
	}
	if err := s.check(); err != nil {
		return nil, d.damaged(err.Error())
	}
	return &s, nil
}

// read returns what is in a file.
func read(path string) (b []byte, err error) {
	err = patient(func() (err error) {
		b, err = os.ReadFile(path)
		return err
	})
	return b, err
}

func (d *Dir) damaged(why string) error {
	return fmt.Errorf("%w: %s: %s; put back a copy (state-<version>.json), or start with an empty queue (--new-state)", ErrDamaged, d.file(stateName), why)
}

func (s *Saved) check() error {
	none := func(m json.RawMessage) bool { return len(m) == 0 || bytes.Equal(m, []byte("null")) }
	switch {
	case s.Format != Format:
		return fmt.Errorf("it has format %d", s.Format)
	case none(s.Sched):
		return errors.New("it has no part of sched")
	case none(s.Side):
		return errors.New("it has no part of the controller")
	}
	return nil
}

// whole tells whether this is a state, also one of a newer form.
func whole(b []byte) bool {
	var s Saved
	return json.Unmarshal(b, &s) == nil && (s.Format > Format || s.check() == nil)
}

// trace names something that is only there when there was a state. For that the caller stores one before it adds its first line;
// only the event of its start may come earlier.
func (d *Dir) trace() (string, error) {
	old, err := d.copies()
	if err != nil {
		return "", err
	}
	if len(old) > 0 {
		return old[0].Name(), nil
	}
	found := errors.New("found")
	end := time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
	for _, k := range []Kind{Jobs, Events, Minutes, Quarters} {
		files, err := d.list(k)
		if err != nil {
			return "", err
		}
		for _, p := range files {
			readable := false
			err := each(p.path, k, time.Time{}, end, func(line []byte) error {
				readable = true
				var l struct {
					What string                     `json:"what"`
					Jobs map[string]json.RawMessage `json:"jobs"`
				}
				_ = json.Unmarshal(line, &l) // of one that is no such line, what could be read counts
				if k == Jobs || k == Events && l.What != "start" || len(l.Jobs) > 0 {
					return found
				}
				return nil
			})
			if err == found {
				return p.path, nil
			}
			if err != nil {
				return "", err
			}
			if !readable && (k == Jobs || k == Events) {
				// A line that cannot be read any more was one, too.
				if i, err := os.Stat(p.path); err != nil {
					return "", err
				} else if i.Size() > 0 {
					return p.path, nil
				}
			}
		}
	}
	return "", nil
}

// Save writes the whole state and returns when it is on the disk; it fills in Format. After an error the state before it is still
// there, with one exception: when only the last step failed, that of the folder, the new one is there but may not outlive a power
// cut. Both are whole.
func (d *Dir) Save(s Saved) error {
	s.Format = Format
	if err := s.check(); err != nil {
		return fmt.Errorf("this is not a state: %w", err)
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := d.begin(); err != nil {
		return err
	}
	defer d.mu.Unlock()
	return d.replace(stateName, b)
}

// replace puts a file with this content in the place of name. The content is on the disk before the name points to it, so at every
// moment there is the old file or the new one. The caller has mu.
func (d *Dir) replace(name string, content []byte) error {
	half := d.file(halfName)
	err := d.write(half, content)
	if err == nil {
		err = patient(func() error { return os.Rename(half, d.file(name)) })
	}
	if err != nil {
		_ = os.Remove(half) // the disk may be full
		return err
	}
	return d.syncDir(d.path)
}

func (d *Dir) write(path string, content []byte) error {
	var f *os.File
	err := patient(func() (err error) {
		f, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
		return err
	})
	if err != nil {
		return err
	}
	_, err = f.Write(content)
	if err == nil {
		err = d.sync(f)
	}
	return errors.Join(err, f.Close())
}

// Keep makes a copy of the state, as it is and also when it is damaged, as state-<name>.json. name is the version that wrote it. A
// copy that is there already gives way to it, except a whole one to a damaged state: that one may be worth more. Of all copies only
// the newest stay.
func (d *Dir) Keep(name string) error {
	// It comes out of a file, and it must not lead to another folder.
	if name == "" || strings.Trim(strings.ToLower(name), "abcdefghijklmnopqrstuvwxyz0123456789.+-_()") != "" {
		return fmt.Errorf("a copy of the state cannot be named %q", name)
	}
	if err := d.begin(); err != nil {
		return err
	}
	defer d.mu.Unlock()
	file := "state-" + name + ".json"
	b, err := read(d.file(stateName))
	if err != nil {
		return err
	}
	switch there, err := read(d.file(file)); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	case bytes.Equal(b, there) || !whole(b) && whole(there):
		return nil
	}
	if err := d.replace(file, b); err != nil {
		return err
	}
	old, err := d.copies()
	if err != nil {
		return err
	}
	// The one just made stays, whatever the clock said when the others were made.
	old = slices.DeleteFunc(old, func(i fs.FileInfo) bool { return i.Name() == file })
	for _, i := range old[min(len(old), copies-1):] {
		_ = os.Remove(d.file(i.Name())) // one too many does no harm, and the next Keep tries again
	}
	return nil
}

// copies returns the copies of the state, the newest first.
func (d *Dir) copies() ([]fs.FileInfo, error) {
	all, err := os.ReadDir(d.path)
	if err != nil {
		return nil, err
	}
	var found []fs.FileInfo
	for _, e := range all {
		if ok, _ := filepath.Match("state-*.json", e.Name()); !ok {
			continue
		}
		i, err := e.Info()
		if err != nil {
			return nil, err
		}
		found = append(found, i)
	}
	slices.SortFunc(found, func(a, b fs.FileInfo) int { return b.ModTime().Compare(a.ModTime()) })
	return found, nil
}
