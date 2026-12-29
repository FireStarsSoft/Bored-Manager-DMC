package read

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// diskWait is how long a disk may take. The system answers at once, unless the disk is broken or far away.
const diskWait = 2 * time.Second

// disk is where the free space is measured. A disk that hangs knows no deadline, so each question has a goroutine of its own, and
// there is never more than one.
type disk struct {
	path string
	room func(path string) (free, size int64, err error)
	out  chan space // nil: no question is open
}

// newDrives returns nil when there is only one disk to look at.
func newDrives(o Options, look func(Drive) (spot, error), kind func(spot) string) *drives {
	if o.Drives == nil {
		return nil
	}
	if o.Mounts == nil {
		o.Mounts = &Mounts{}
	}
	return &drives{list: o.Drives, saw: o.Saw, look: look, kind: kind, now: time.Now, mounts: o.Mounts}
}

// room fills in the free space: that of the drives, when there is a list of them. Without one also how large the disk is.
func (k *kernel) room(ctx context.Context, one *disk, list *drives) (err error) {
	if list != nil {
		k.disk, k.drives, err = list.measure(ctx)
	} else {
		k.disk, k.size, err = one.look(ctx)
	}
	return err
}

type space struct {
	free, size int64
	err        error
}

// look returns the free bytes, and how many there are. After a question that was late, the next one takes its answer.
func (d *disk) look(ctx context.Context) (free, size int64, err error) {
	if d.out == nil {
		out, room := make(chan space, 1), d.room
		go func() {
			free, size, err := room(d.path)
			out <- space{free, size, err}
		}()
		d.out = out
	}
	ctx, cancel := context.WithTimeout(ctx, diskWait)
	defer cancel()
	select {
	case s := <-d.out:
		d.out = nil
		if s.err != nil {
			return 0, 0, noSpace(d.path, s.err)
		}
		return s.free, s.size, nil
	case <-ctx.Done():
		return 0, 0, noSpace(d.path, errors.New("it does not answer"))
	}
}

func noSpace(path string, err error) error {
	return fmt.Errorf("cannot see how much is free on the disk of %q, is the path right: %w", path, err)
}
