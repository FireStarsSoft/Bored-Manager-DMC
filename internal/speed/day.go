package speed

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// least is what a way has to have of what is left of a day. With less, a fast line would be over before it has found its speed.
const least = 100_000_000

// Day keeps how much one computer has given and taken today, in a file, so that it is still known after a restart. Only one program may
// use the file.
type Day struct {
	path string
	mu   sync.Mutex // guards the file
}

// NewDay makes one. The file does not have to be there.
func NewDay(path string) *Day { return &Day{path: path} }

// used is the file.
type used struct {
	Format int    `json:"format"`
	Day    string `json:"day"` // by the calendar of this computer
	Bytes  int64  `json:"bytes"`
}

const dayFormat = 1

func today() string { return time.Now().Format(time.DateOnly) }

// Reserve sets apart what limit leaves for today, and no more than most. ways is how many are still to come, with this one: it gets only
// its share, so that there is enough for the others. room is 0 when that is too little. Until done says how much it was in the end, all of
// it counts as used, also after a restart in the middle.
func (d *Day) Reserve(limit, most, ways int64) (room int64, done func(bytes int64), err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	u, err := d.read()
	switch {
	case errors.Is(err, errDamaged): // nobody knows how much it was, so it was all; tomorrow that is over
		return 0, nil, d.write(used{dayFormat, today(), limit})
	case err != nil:
		return 0, nil, err
	case (limit-u.Bytes)/ways < least:
		return 0, nil, nil
	}
	room = min(most, (limit-u.Bytes)/ways)
	u.Bytes += room
	if err := d.write(u); err != nil {
		return 0, nil, err
	}
	return room, func(bytes int64) { d.settle(u.Day, bytes-room) }, nil
}

// settle corrects what counts for a day. When that is over, or the file cannot be written, nothing has to be done: what was set apart counts.
func (d *Day) settle(day string, more int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if u, err := d.read(); err == nil && u.Day == day {
		u.Bytes += more
		d.write(u)
	}
}

var errDamaged = errors.New("the file is damaged")

func (d *Day) read() (used, error) {
	fresh := used{Format: dayFormat, Day: today()}
	b, err := os.ReadFile(d.path)
	if errors.Is(err, fs.ErrNotExist) {
		return fresh, nil
	}
	if err != nil {
		return fresh, err
	}
	var u used
	if json.Unmarshal(b, &u) != nil || u.Format != dayFormat || u.Bytes < 0 {
		return fresh, errDamaged
	}
	switch {
	case u.Day < fresh.Day:
		return fresh, nil
	case u.Day > fresh.Day: // the clock was set back, which makes no new day. From now on this counts for today only
		u.Day = fresh.Day
		return u, d.write(u)
	}
	return u, nil
}

// write replaces the file, so that a power cut leaves this one or the one before.
func (d *Day) write(u used) error {
	b, err := json.Marshal(u)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(d.path), 0o700); err != nil {
		return err
	}
	half := d.path + ".tmp"
	f, err := os.OpenFile(half, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(half, d.path)
	}
	if err != nil {
		return fmt.Errorf("cannot write down how much was measured: %w", err)
	}
	return nil
}
