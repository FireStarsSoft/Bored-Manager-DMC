package store

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	perDay   = "2006-01-02"
	perMonth = "2006-01"
	ending   = ".jsonl"
)

// kinds says how the files of each kind are named, always in UTC, and for how many days a line is kept.
var kinds = map[Kind]struct {
	layout string
	days   int
}{
	Jobs:     {perMonth, 90},
	Events:   {perDay, 90},
	Minutes:  {perDay, 14},
	Quarters: {perMonth, 90},
}

// period is one file of lines, with the time that it is for: start is in it, end is not.
type period struct {
	path       string
	start, end time.Time
}

// list returns the files of a kind, the oldest first. What has another name is not ours.
func (d *Dir) list(k Kind) ([]period, error) {
	kind, known := kinds[k]
	if !known {
		return nil, fmt.Errorf("there are no lines of the kind %q", k)
	}
	all, err := os.ReadDir(d.file(string(k))) // sorted by name, which is by time
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var found []period
	for _, e := range all {
		name, ok := strings.CutSuffix(e.Name(), ending)
		start, err := time.Parse(kind.layout, name)
		if !ok || err != nil {
			continue
		}
		end := start.AddDate(0, 0, 1)
		if kind.layout == perMonth {
			end = start.AddDate(0, 1, 0)
		}
		found = append(found, period{filepath.Join(d.path, string(k), e.Name()), start, end})
	}
	return found, nil
}

// Add writes lines, each a JSON object, at the end of the file of that moment, all in one write. at must be the time by which Each looks
// for them, the end of a job or the time of the others: with another one they can be in a file where it does not look. After an error
// none of them is there, as far as the disk lets it take them back.
func (d *Dir) Add(k Kind, at time.Time, lines ...any) error {
	kind, known := kinds[k]
	if !known {
		return fmt.Errorf("there are no lines of the kind %q", k)
	}
	var b bytes.Buffer
	b.WriteByte('\n') // used only after a half-written line
	for _, l := range lines {
		one, err := json.Marshal(l)
		if err != nil {
			return err
		}
		if one[0] != '{' {
			return fmt.Errorf("a line must be an object, not a %T", l) // Each would leave it out
		}
		b.Write(one)
		b.WriteByte('\n')
	}
	if len(lines) == 0 {
		return nil
	}
	if err := d.begin(); err != nil {
		return err
	}
	defer d.mu.Unlock()
	if err := os.MkdirAll(d.file(string(k)), 0o700); err != nil {
		return err
	}
	path := filepath.Join(d.path, string(k), at.UTC().Format(kind.layout)+ending)
	var f *os.File
	err := patient(func() (err error) {
		f, err = os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
		return err
	})
	if err != nil {
		return err
	}
	sync := func(*os.File) error { return nil }
	if k == Jobs || k == Events {
		sync = d.sync // they are few, and what the owner did must be found again also after a power cut
		i, err := f.Stat()
		if err == nil && i.Size() == 0 { // the file is new, and its folder may be
			err = errors.Join(d.syncDir(filepath.Dir(path)), d.syncDir(d.path))
		}
		if err != nil {
			return errors.Join(err, f.Close())
		}
	}
	return errors.Join(add(f, b.Bytes(), sync), f.Close())
}

// add writes text, which begins with a line end, behind what is in the file. When that has a line end of its own, the one of text is left
// out. A line that was cut off when the machine stopped stays as it is, and the next one starts on its own.
func add(f *os.File, text []byte, sync func(*os.File) error) error {
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	last := []byte{'\n'}
	if size > 0 {
		if _, err := f.ReadAt(last, size-1); err != nil {
			return err
		}
	}
	if last[0] == '\n' {
		text = text[1:]
	}
	_, err = f.WriteAt(text, size)
	if err == nil {
		err = sync(f)
	}
	if err != nil {
		_ = f.Truncate(size) // the caller may add them again
	}
	return err
}

// Each calls f with every line of a kind whose time is from from to to, both included: the end of a job, the time of the others. They come
// in the order in which they were written, file after file. A line that is not whole is left out, wherever it is: half-written,
// or spoiled by a power cut. An error of f ends it and is returned as it is. f may keep the line, and may add
// others: what is added to a file while it is being read is not seen.
func (d *Dir) Each(k Kind, from, to time.Time, f func(line []byte) error) error {
	files, err := d.list(k)
	if err != nil {
		return err
	}
	for _, p := range files {
		if p.start.After(to) || !p.end.After(from) {
			continue
		}
		if err := each(p.path, k, from, to, f); err != nil {
			return err
		}
	}
	return nil
}

func each(path string, k Kind, from, to time.Time, f func(line []byte) error) error {
	var file *os.File
	err := patient(func() (err error) {
		file, err = os.Open(path)
		return err
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil // Prune was faster
	}
	if err != nil {
		return err
	}
	defer file.Close()
	i, err := file.Stat()
	if err != nil {
		return err
	}
	r := bufio.NewReader(io.LimitReader(file, i.Size())) // or it would never end when f adds lines
	for {
		line, end := r.ReadBytes('\n')
		if end != nil && end != io.EOF {
			return end
		}
		line = bytes.TrimSpace(line)
		// Most lines of a file can be about another time. Those are not read any further: the last hour is a small part of its day.
		if at, first := begins(line); k != Jobs && first && (at.Before(from) || at.After(to)) {
			line = nil
		}
		// The start of an object is never an object, so this also finds the line that Add is writing at this moment.
		var t struct {
			Time  time.Time `json:"time"`
			Ended time.Time `json:"ended"`
		}
		if len(line) > 0 && line[0] == '{' && json.Unmarshal(line, &t) == nil {
			at := t.Time
			if k == Jobs {
				at = t.Ended
			}
			// Without a time of its own a line has that of its file.
			if at.IsZero() || !at.Before(from) && !at.After(to) {
				if err := f(line); err != nil {
					return err
				}
			}
		}
		if end == io.EOF {
			return nil
		}
	}
}

// begins returns the time with which a line begins, as those of an Event and a Load do. false: it begins with something else.
func begins(line []byte) (time.Time, bool) {
	text, begun := bytes.CutPrefix(line, []byte(`{"time":"`))
	text, _, ended := bytes.Cut(text, []byte{'"'})
	if !begun || !ended {
		return time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339, string(text))
	return at, err == nil && !at.IsZero()
}

// Prune removes each file whose last line may go. One that cannot be removed now, because it is being read, goes the next time.
func (d *Dir) Prune(now time.Time) error {
	if err := d.begin(); err != nil {
		return err
	}
	defer d.mu.Unlock()
	var errs []error
	for k, kind := range kinds {
		files, err := d.list(k)
		errs = append(errs, err)
		for _, p := range files {
			if !p.end.AddDate(0, 0, kind.days).After(now) {
				errs = append(errs, os.Remove(p.path))
			}
		}
	}
	return errors.Join(errs...)
}
