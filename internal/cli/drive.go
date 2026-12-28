package cli

import (
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// drives are the flags about where a command of --there works. The controller hears nothing of them: dmc-agent over there chooses, right
// before the command starts.
func (r *request) drives(f *flag.FlagSet) {
	f.Func("drive", "with --there: the `drive` to work on, by its name or kind: d, nvme, ssd, hdd; not given: the first with room", func(text string) error {
		if why := conf.WrongDriveWord(text); why != "" {
			return errors.New(why)
		}
		r.drive = text
		return nil
	})
	f.Func("disk", "with --there: the free `space` it needs on its drive: 50g (GiB) or 500m (MiB)", func(text string) (err error) {
		r.disk, err = readDisk(text)
		return err
	})
}

func readDisk(text string) (int64, error) {
	if memNumber.FindStringSubmatch(text) == nil {
		return 0, errors.New("write the space as 50g for GiB or 500m for MiB")
	}
	n, err := readMem(text)
	if err == nil && (n <= 0 || n > 1<<50) {
		err = errors.New("no drive has so much")
	}
	return n, err
}

// isCurrent tells whether what is known of a machine is of now. Of one that is away or in trouble nobody knows what it will be, and a seat
// waits for it.
func isCurrent(m *view.Machine) bool {
	return !m.Lost && m.Refused == "" && !m.Read.IsZero() && !(m.Closed != nil && m.Closed.Kind == "trouble")
}

// neverFits says why no drive of a machine can ever be right, or nothing. One that is full or away can be right when the seat is there.
func neverFits(m *view.Machine, r request) error {
	if len(m.Drives) == 0 || !isCurrent(m) {
		return nil
	}
	var names, all, small []string
	for _, d := range m.Drives {
		names = append(names, d.Name)
	}
	means := conf.MeansDrive(r.drive, names)
	for _, d := range m.Drives {
		all = append(all, strings.TrimSpace(d.Name+" "+view.DriveKind(d.Kind)))
		switch {
		case !means(d.Name, d.Kind) && !(d.Kind == "" && conf.IsDriveKind(r.drive) && !slices.Contains(names, r.drive)):
		case d.Size > 0 && d.Size-m.MinDisk < r.disk:
			small = append(small, fmt.Sprintf("%s has %d GiB", d.Name, d.Size>>30))
		default:
			return nil
		}
	}
	if small == nil {
		return &failure{codeNever, fmt.Errorf("--drive: %s has no drive %s for jobs. It has: %s", m.Name, r.drive, strings.Join(all, ", "))}
	}
	text := fmt.Sprintf("--disk: %s can never have so much free", m.Name)
	if r.disk == 0 { // nobody has typed it: the drives are too small for any job
		text = m.Name + " can never have room for a job"
		if r.drive != "" {
			text += " on " + r.drive
		}
	}
	text += ": " + strings.Join(small, ", ")
	if m.MinDisk > 0 {
		text += fmt.Sprintf(", and %d have to stay free", (m.MinDisk+1<<30-1)>>30)
	}
	return &failure{codeNever, errors.New(text)}
}
