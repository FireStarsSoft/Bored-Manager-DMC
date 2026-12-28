package hold

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
)

// where is a small file for each command that says on which drive its record is. It stands beside agent.toml and not on the drive: a drive
// can be full, taken out or another one the next time, and still a command must not start a second time on the next one.
//
// It is written when the record is there and before a holder is started. So
//
//   - without it nothing was started, whatever a connection that was cut in the middle has left on a drive;
//   - with it the command has this drive for good. When that has no record, the command may have run: it is lost, and not started again.
//
// All commands of a seat have one folder and one lock, which is held from the look at the drives until this is written. So of two
// connections with one command only one chooses, and a later step finds the drive of the first one.
type where struct {
	Hold int `json:"hold"` // Language
	Name
	Key   string    `json:"key"`
	Made  time.Time `json:"made"`
	Drive *placed   `json:"drive,omitempty"` // absent: none was right, see End
	End   *State    `json:"end,omitempty"`   // it does not run and will not, or it is lost
}

// placed is a conf.Drive as it is written down.
type placed struct {
	Name      string `json:"name"`
	Folder    string `json:"folder"`
	Kind      string `json:"kind,omitempty"`
	MountedAt string `json:"mounted_at,omitempty"`
	Home      bool   `json:"home,omitempty"`
}

// on gives the options for what stands on one drive.
func (o Options) on(d conf.Drive) Options {
	o.base, o.drive = d.Folder, d.Name
	return o
}

func (o Options) seats() string { return filepath.Join(filepath.Dir(o.Config), "jobs") }

func (o Options) seat(n Name) string {
	n.Step = ""
	return filepath.Join(o.seats(), n.String())
}

// The files of a seat are where.json for its own command and where-<step>.json for the others.
func whereFile(step string) string {
	if step != "" {
		step = "-" + step
	}
	return "where" + step + ".json"
}

func readWhere(path string) (w where, err error) {
	b, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(b, &w)
	}
	if err == nil && w.Hold != Language {
		err = fmt.Errorf("%s: %w that speaks version %d, and this one speaks version %d", path, errLanguage, w.Hold, Language)
	}
	if err == nil && w.Drive == nil && w.End == nil {
		err = fmt.Errorf("%s names no drive", path)
	}
	return w, err
}

func readSeat(dir string) (list []where) {
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if !strings.HasPrefix(f.Name(), "where") || filepath.Ext(f.Name()) != ".json" {
			continue
		}
		if w, err := readWhere(filepath.Join(dir, f.Name())); err == nil {
			list = append(list, w)
		}
	}
	return list
}

// place finds the drive of a command, and chooses it when nobody has done so before: then fresh is true, and nothing was started. end is
// what is to be said without any drive. The error is errBusy when it is worth to try again in a moment.
func (o Options) place(q Request) (at where, fresh bool, end *State, err error) {
	dir, file := o.seat(q.Name), whereFile(q.Step)
	path := filepath.Join(dir, file)
	known := func() (bool, error) {
		switch at, err = readWhere(path); {
		case isGone(err):
			return false, nil
		case errors.Is(err, errLanguage):
			return false, err
		case err != nil:
			return false, fmt.Errorf("%w: %w", errBusy, err)
		case at.Key != q.Key:
			r := record{Name: q.Name}
			if at.End != nil {
				r.State = wasTaken
			} else if on, err := readRecord(o.on(conf.Drive(*at.Drive)).record(q.Name)); err == nil && on.Key == at.Key {
				r = on
			}
			no := refuseKey(r)
			end = &no
		default:
			end = at.End
		}
		return true, nil
	}
	if yes, err := known(); yes || err != nil {
		return at, false, end, err
	}
	switch {
	case q.Want != wantRun:
		return at, false, &State{What: Lost, Why: "nothing is known of it on this computer"}, nil
	case q.strange != "" && !q.Again:
		return at, false, &State{What: Refused, Never: true, Code: 69, Why: o.tooOld(q).Error()}, nil
	}

	if err := os.MkdirAll(filepath.Dir(o.Config), 0o700); err != nil {
		return at, false, nil, err
	}
	for _, d := range []string{o.seats(), dir} {
		if err := private(d); err != nil {
			return at, false, nil, err
		}
		if err := syncFolder(filepath.Dir(d)); err != nil {
			return at, false, nil, err
		}
	}
	free, err := lock(dir)
	if err != nil {
		return at, false, nil, err
	}
	defer free()
	if yes, err := known(); yes || err != nil { // another connection was faster
		return at, false, end, err
	}

	list, usual, err := o.drives()
	if err != nil {
		return at, false, nil, err
	}
	if usual {
		if err := private(list[0].Folder); err != nil {
			return at, false, nil, err
		}
	}
	first := firstOf(readSeat(dir))
	if first != nil && q.Drive == "" { // also when it has left the list: what the steps before have written is there
		list = []conf.Drive{*first}
	} else {
		first = nil
	}
	seen := o.seeFor(list, q)
	at = where{Hold: Language, Name: q.Name, Key: q.Key, Made: time.Now().UTC()}
	// A connection can have been cut behind the claim. Its record has started nothing, and is used instead of a second one.
	for _, s := range seen {
		if s.Gone != "" {
			continue
		}
		r, err := readRecord(o.on(s.Drive).record(q.Name))
		switch {
		case isGone(err):
		case err != nil && !errors.Is(err, errLanguage):
			return at, false, nil, fmt.Errorf("%w: %w", errBusy, err)
		case err != nil:
			return at, false, nil, err
		case r.Key != q.Key:
			no := refuseKey(r)
			return at, false, &no, nil
		default:
			d := placed(s.Drive)
			at.Drive = &d
			return at, false, nil, save(dir, file, at)
		}
	}
	one, why := pick(seen, q, first != nil)
	if one == nil { // written down before it is said: the same request can still be on its way, and find room a moment later
		at.End = &State{What: Refused, Never: true, Code: 4, Why: why}
		return at, false, at.End, save(dir, file, at)
	}
	if err := o.on(one.Drive).claim(q); err != nil {
		return at, false, nil, fmt.Errorf("on the drive %s: %w", one.Name, err)
	}
	d := placed(one.Drive)
	at.Drive = &d
	return at, true, nil, save(dir, file, at)
}

// firstOf returns the drive of the first command of a seat that got one. One that was refused later has left nothing there.
func firstOf(all []where) *conf.Drive {
	all = slices.DeleteFunc(all, func(w where) bool { return w.Drive == nil || w.End != nil && w.End.What == Refused })
	if len(all) == 0 {
		return nil
	}
	w := slices.MinFunc(all, func(a, b where) int { return a.Made.Compare(b.Made) })
	d := conf.Drive(*w.Drive)
	return &d
}

// over writes down the end of a command, for when its drive is away or has no record of it any more. Without that the next one who asks
// finds the same end in the record.
func (o Options) over(n Name, key string, st State) {
	if o.Config == "" {
		return
	}
	dir := o.seat(n)
	free, err := lockSoon(dir)
	if err != nil {
		return
	}
	defer free()
	w, err := readWhere(filepath.Join(dir, whereFile(n.Step)))
	if err != nil || w.Key != key || w.End != nil || !sameFolder(w.Drive.Folder, o.root()) {
		return
	}
	w.End = &st
	save(dir, whereFile(n.Step), w)
}

// known measures the drives on which there can be records: those of the list, and those on which a command was before.
func (o Options) known() []Seen {
	if o.Config == "" { // a test of what stands on one drive
		return []Seen{{Drive: conf.Drive{Folder: o.root()}}}
	}
	list, _, _ := o.drives()
	seats, _ := os.ReadDir(o.seats())
	for _, e := range seats {
		for _, w := range readSeat(filepath.Join(o.seats(), e.Name())) {
			if w.Drive != nil && !slices.ContainsFunc(list, func(d conf.Drive) bool { return sameFolder(d.Folder, w.Drive.Folder) }) {
				list = append(list, conf.Drive(*w.Drive))
			}
		}
	}
	return o.look(list)
}

// sweepSeats removes what says where commands are, when their records have gone or they were never placed. As long as a drive is away nobody
// knows what is on it, so what leads there stays.
func (o Options) sweepSeats(seen []Seen) {
	if o.Config == "" {
		return
	}
	list, _ := os.ReadDir(o.seats())
	for _, e := range list {
		dir := filepath.Join(o.seats(), e.Name())
		if strings.HasPrefix(e.Name(), ".") {
			os.RemoveAll(dir)
			continue
		}
		used := slices.ContainsFunc(readSeat(dir), func(w where) bool {
			if w.Drive == nil {
				return false
			}
			d := conf.Drive(*w.Drive)
			there := slices.ContainsFunc(seen, func(s Seen) bool { return s.Gone == "" && sameFolder(s.Folder, d.Folder) })
			_, err := os.Stat(o.on(d).record(w.Name))
			return !there || !isGone(err)
		})
		if used {
			os.Remove(filepath.Join(dir, fileOld))
			continue
		}
		if !overdue(dir, newest(dir), o.Times.Keep) {
			continue
		}
		if free, err := lock(dir); err == nil {
			free() // Windows gives no other name to a folder in which something is open; so it also does not when somebody has come
			gone := filepath.Join(o.seats(), ".gone-"+e.Name())
			if os.Rename(dir, gone) == nil {
				os.RemoveAll(gone)
			}
		}
	}
}

// Held is a command at work on this computer.
type Held struct {
	Name
	Machine string // of the seat
}

// At returns the commands that work in a folder for jobs just now: those whose holder lives.
func At(folder string) ([]Held, error) {
	o := Options{base: folder}
	list, err := os.ReadDir(o.records())
	if isGone(err) {
		return nil, nil
	}
	var all []Held
	for _, e := range list {
		dir := filepath.Join(o.records(), e.Name())
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if r, err := readRecord(dir); err == nil && (r.State == running || r.State == suspended) && isHeld(dir) {
			all = append(all, Held{r.Name, r.Machine})
		}
	}
	return all, err
}

// isHeld tells whether a holder has a record. Somebody else who only looks has it for no more than a moment.
func isHeld(dir string) bool {
	for range 3 {
		free, err := lock(dir)
		if err == nil {
			free()
		}
		if !errors.Is(err, errBusy) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
	return true
}

// Placed returns the commands that were sent to a folder for jobs and are not known to have ended. It is for a drive that is away, on
// which nobody can look.
func Placed(o Options, folder string) (all []Name) {
	seats, _ := os.ReadDir(o.seats())
	for _, e := range seats {
		for _, w := range readSeat(filepath.Join(o.seats(), e.Name())) {
			if w.Drive != nil && w.End == nil && sameFolder(w.Drive.Folder, folder) {
				all = append(all, w.Name)
			}
		}
	}
	return all
}

// among says which other jobs of the project work in the same folder, or nothing.
func (o Options) among(n Name) string {
	list, _ := At(o.root())
	var jobs []string
	for _, h := range list {
		if h.Project == n.Project && h.Job != n.Job && !slices.Contains(jobs, h.Job) {
			jobs = append(jobs, h.Job)
		}
	}
	if len(jobs) == 0 {
		return ""
	}
	work := "works"
	if len(jobs) > 1 {
		work = "work"
	}
	return fmt.Sprintf("%s of %s %s in this folder too: %s", strings.Join(jobs, " and "), n.Project, work, o.work(n))
}

func sameFolder(a, b string) bool { rel, err := filepath.Rel(a, b); return err == nil && rel == "." }
