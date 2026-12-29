package hold

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
)

// Seen is a drive as it is now.
type Seen struct {
	conf.Drive // the kind is there also when only the computer knows it
	Size, Free int64
	Gone       string // why it is not there; empty: it is
}

func (o Options) look(list []conf.Drive) []Seen {
	if o.Look != nil {
		return o.Look(list)
	}
	var all []Seen
	for _, d := range list {
		all = append(all, Seen{Drive: d, Size: math.MaxInt64, Free: math.MaxInt64})
	}
	return all
}

// fileTime is how long a file that somebody writes just now may be empty or half written.
const fileTime = 2 * time.Second

// drives are those that this computer offers, best first, each with the folder that jobs have there. usual: nobody has chosen any, so it is
// the one with the home folder, and its folder may have to be made. The one of a chosen drive is never made here: without it, the drive
// is not there.
func (o Options) drives() (list []conf.Drive, usual bool, err error) {
	var own *conf.OwnAgent
	for end := time.Now().Add(fileTime); ; time.Sleep(20 * time.Millisecond) {
		own, err = conf.WatchOwnAgent(o.Config)
		i, bad := os.Stat(o.Config)
		empty := bad == nil && i.Size() == 0 // it would mean the drive with the home folder
		if err == nil && !empty || time.Now().After(end) {
			break
		}
	}
	if err != nil {
		return nil, false, fmt.Errorf("nobody can tell which drives of this computer are for jobs: %w", err)
	}
	list, usual = o.offered(own)
	return list, usual, nil
}

// offered is what drives makes of agent.toml.
func (o Options) offered(own *conf.OwnAgent) (list []conf.Drive, usual bool) {
	list = own.Reads(o.Home).Drives
	if own.Drives == nil {
		list[0].Folder = filepath.Join(o.Home, conf.JobsFolder)
		usual = true
	}
	return list, usual
}

// means tells which of the drives a request is about.
func means(seen []Seen, q Request) func(Seen) bool {
	var names []string
	for _, s := range seen {
		names = append(names, s.Name)
	}
	is := conf.MeansDrive(q.Drive, names)
	return func(s Seen) bool { return is(s.Name, s.Kind) }
}

// seeFor measures drives for a request. One that is not there gets a second look: a disk that sleeps needs some seconds to turn, and
// without it the command would go to another drive than the last time.
func (o Options) seeFor(list []conf.Drive, q Request) []Seen {
	seen := o.look(list)
	is := means(seen, q)
	if slices.ContainsFunc(seen, func(s Seen) bool { return s.Gone != "" && (is(s) || s.Kind == "") }) {
		seen = o.look(list)
	}
	return seen
}

// pick returns the first drive that is right for the command, or says what each one lacks. first: they are not all, but the one that the
// commands before it in this seat have.
func pick(seen []Seen, q Request, first bool) (one *Seen, why string) {
	is := means(seen, q)
	named := slices.ContainsFunc(seen, func(s Seen) bool { return s.Name == q.Drive })
	lines := ""
	for i, s := range seen {
		lack := ""
		if !is(s) {
			switch {
			case named: // the others do not matter
				continue
			case !conf.IsDriveKind(q.Drive):
				lack = "it is not " + q.Drive
			case s.Gone != "":
				lack = "it is not there: " + s.Gone
			case s.Kind == "":
				lack = "nobody knows of which kind it is, and " + q.Drive + " was asked for"
			default:
				lack = "it is " + s.Kind + ", and " + q.Drive + " was asked for"
			}
		} else if lack = s.lacks(q); lack == "" {
			return &seen[i], ""
		}
		lines += "\n  " + s.Name + ": " + lack
	}
	switch {
	case len(seen) == 0:
		return nil, "none of the drives in agent.toml over there can be used, so the command was not started. dmc-agent status on that computer says why"
	case first:
		why = "the commands of " + q.Job + " before this one have worked on this drive, and it is not right for this one, so it was not started:"
	default:
		why = "no drive there is right for the command now, so it was not started:"
	}
	return nil, why + lines + "\nThe same would come again at once. Wait until there is room, or ask for another drive"
}

// lacks says why a command cannot work on a drive that it means, or nothing.
func (s Seen) lacks(q Request) string {
	up := func(n int64) int64 { return (n + 1<<30 - 1) >> 30 }
	switch {
	case s.Gone != "":
		return "it is not there: " + s.Gone
	case s.Free-q.Spare >= q.Disk:
		return ""
	case q.Disk == 0:
		return fmt.Sprintf("%d GiB free, and %d have to stay free", s.Free>>30, up(q.Spare))
	case q.Spare == 0:
		return fmt.Sprintf("%d GiB free, and %d needed", s.Free>>30, up(q.Disk))
	}
	return fmt.Sprintf("%d GiB free, and %d needed: %d for the command, and %d that have to stay free", s.Free>>30, up(q.Disk+q.Spare), up(q.Disk), up(q.Spare))
}

// still looks once more at the drive of a command that was placed by another connection and not started yet. That can be hours ago. What it
// returns is the end of the command; nothing: it can start.
func (o Options) still(w where, q Request) (st State) {
	s := o.seeFor([]conf.Drive{conf.Drive(*w.Drive)}, Request{})
	if lack := s[0].lacks(q); lack != "" {
		st = State{What: Refused, Never: true, Code: 4, Why: "the drive that was chosen for " + q.Job + " is not right any more, so the command was not started:\n  " + w.Drive.Name + ": " + lack}
	}
	return st
}

// missing is for a command whose drive has no record of it. A drive that is away can come back with it, so then this is no end.
func (o Options) missing(w where) (st State, final bool) {
	s := o.seeFor([]conf.Drive{conf.Drive(*w.Drive)}, Request{})
	if s[0].Gone != "" {
		return State{What: Refused, Code: 69, Why: fmt.Sprintf("%s has its place on the drive %s, and that is not there: %s", w.Job, w.Drive.Name, s[0].Gone)}, false
	}
	return State{What: Lost, Why: fmt.Sprintf("the drive %s does not have what was written down there about it. It is another drive than before, or somebody has removed that", w.Drive.Name)}, true
}

var errLinked = errors.New("it is a link or a file, and a command works only in a folder on its drive. Take it away, or give it another name")

// folderFor makes the folder of the project, or uses the one that is there. A link would lead to a place that nobody has looked at.
func (o Options) folderFor(n Name) (string, error) {
	work := o.work(n)
	if i, err := os.Lstat(work); err == nil && !i.IsDir() {
		return "", fmt.Errorf("%s: %w", work, errLinked)
	}
	return work, private(work)
}
