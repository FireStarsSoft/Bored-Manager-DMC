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

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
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
//
// It also decides whether a command may start, works or is over, together with a second file beside it: a lock that the holder has from before
// the start until nothing of the command runs any more. The record on the drive only says how it has ended and what it has printed.
//
//   - [Options.begins] is the one leave to start it.
//   - [Options.alive] is the one answer to whether it works.
//   - [Options.loses] is the one way to call it over when its drive has nothing of it.
//
// A holder takes the lock and then looks for an End. Whoever writes an End looks at the lock before. Both do so with the lock of the seat, so
// one of the two finds the other: what was called over does not start, and what has started is not called over.
type where struct {
	Hold int `json:"hold"` // Language
	Name
	Machine string    `json:"machine,omitempty"` // of the seat; absent: an older dmc-agent has written this
	Key     string    `json:"key"`
	Made    time.Time `json:"made"`
	Drive   *placed   `json:"drive,omitempty"` // absent: none was right, see End
	End     *State    `json:"end,omitempty"`   // with one it is not started any more, whoever asks for it
	Sure    bool      `json:"sure,omitempty"`  // End is what its record has said, see known
}

// known returns the end of the command as far as it is certain. That it is lost can also mean that another drive stood in the place of its
// own for a moment. So whoever comes later looks at the drive again.
func (w where) known() *State {
	if w.End != nil && w.End.What == Lost && !w.End.Past && !w.Sure && w.Drive != nil {
		return nil
	}
	return w.End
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
	o.base, o.drive, o.kind = d.Folder, d.Name, d.Kind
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

// works is the lock file of a command, beside its where.json. Where it is missing, an older dmc-agent has placed the command.
func (o Options) works(n Name) string {
	name := "works"
	if n.Step != "" {
		name += "-" + n.Step
	}
	return filepath.Join(o.seat(n), name)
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
//
// Only a request to run chooses. One to attach or to stop has a key of its own, so for these two another key is no reason to refuse.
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
		case at.Key != q.Key && q.Want != wantAttach && q.Want != wantStop:
			r := record{Name: q.Name}
			if at.End != nil {
				r.State = wasTaken
			} else if on, err := readRecord(o.on(conf.Drive(*at.Drive)).record(q.Name)); err == nil && on.Key == at.Key {
				r = on
			}
			no := refuseKey(r)
			end = &no
		default:
			end = at.known()
		}
		return true, nil
	}
	if yes, err := known(); yes || err != nil {
		return at, false, end, err
	}
	switch {
	case q.Want == wantAttach || q.Want == wantStop: // its first request can still be on its way
		return at, false, &State{What: Refused, Code: 69, Why: "nothing is known of " + q.Job + " on this computer yet"}, nil
	case q.Want == wantRun && q.strange != "" && !q.Again:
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
	at = where{Hold: Language, Name: q.Name, Machine: q.Machine, Key: q.Key, Made: time.Now().UTC()}
	if q.Want == wantBack {
		st := o.gone(at, State{What: Lost, Why: "nothing is known of it on this computer"})
		return at, false, &st, nil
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
			return at, false, nil, o.leads(at)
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
	return at, true, nil, o.leads(at)
}

// leads writes down where a command is, and makes its lock file before that: where that is free, nothing of the command works.
func (o Options) leads(at where) error {
	path := o.works(at.Name)
	if _, err := os.Lstat(path); isGone(err) {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0o600)
		if err != nil {
			return err
		}
		f.Close()
	}
	return save(o.seat(at.Name), whereFile(at.Step), at)
}

// begins is the one leave to start a command: the holder asks for it right before. With an end that was written down there is none, and this
// returns that end. over gives back the lock that says that the command works. An error is no answer: the same request comes again.
func (o Options) begins(n Name, key string) (over func(), end *State, err error) {
	if o.Config == "" { // a test of what stands on one drive
		return func() {}, nil, nil
	}
	if over, err = lockFileWithin(o.works(n), soon); err != nil {
		return nil, nil, err
	}
	free, err := lockSoon(o.seat(n))
	if err != nil {
		over()
		return nil, nil, err
	}
	defer free()
	w, err := readWhere(filepath.Join(o.seat(n), whereFile(n.Step)))
	switch {
	case err != nil:
	case w.Key != key:
		err = errOther
	case w.End != nil:
		end = w.End
	case w.Drive == nil || !sameFolder(w.Drive.Folder, o.root()): // each of two drives can have a record that starts it
		err = fmt.Errorf("%s has its place on another drive", n.Job)
	default:
		return over, nil, nil
	}
	over()
	return nil, end, err
}

var errOther = errors.New("another command has its place")

// alive is the one answer to whether a command works. The lock of its holder says it, also when the command has left its unit and when its
// drive is away. When that is free, the system can still know of something that a killed holder has left for a moment. Without the file only
// the system is asked. What such a holder had outside of its unit nobody finds.
func (o Options) alive(n Name) (works, known bool) {
	ask := o.Lives
	if ask == nil {
		ask = lives
	}
	if o.Config == "" {
		return ask(n.unit())
	}
	has, err := heldFile(o.works(n))
	if has {
		return true, true
	}
	works, known = ask(n.unit())
	return works, works || err == nil || known && isGone(err)
}

// doubt is what is said of a command that seems to be over and is not, or of which nobody knows that. nil: nothing of it works.
func (o Options) doubt(n Name, but string) *State {
	works, known := o.alive(n)
	how := "may still work"
	if works {
		how = "still works"
	} else if known {
		return nil
	}
	return &State{What: Refused, Code: 69, Why: fmt.Sprintf("%s %s, but %s", n.Job, how, but)}
}

// loses is the one way to call a command over of which its drive has nothing: st is said only when nothing of it works and when that is
// written down, because a request that is still on its way could start it. Otherwise this returns that nobody knows.
func (o Options) loses(at where, st State) State {
	free, err := lockSoon(o.seat(at.Name))
	if err == nil {
		defer free()
		var w where
		if w, err = readWhere(filepath.Join(o.seat(at.Name), whereFile(at.Step))); err == nil && w.Key != at.Key {
			err = errOther
		}
		if err == nil {
			return o.gone(w, st)
		}
	}
	return unwritten(st, err)
}

// gone is loses with the lock of the seat.
func (o Options) gone(w where, st State) State {
	if end := w.known(); end != nil {
		return *end
	}
	if no := o.doubt(w.Name, st.Why); no != nil {
		return *no
	}
	if w.End == nil {
		w.End = &st
		if err := save(o.seat(w.Name), whereFile(w.Step), w); err != nil {
			return unwritten(st, err)
		}
	}
	return st
}

// unwritten is said in place of an end that is not on the disk: then it is none.
func unwritten(st State, err error) State {
	return State{What: Refused, Code: 69, Why: fmt.Sprintf("%s, and this cannot be written down: %v", st.Why, err)}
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

// over writes down the end that the record of a command has said, or was to say: for when its drive is away or has no record of it any more.
// It is called with the lock of the record. It replaces what was said when somebody did not find the record, and only that of one that was
// taken stays.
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
	if err != nil || w.Key != key || w.End != nil && w.End.Past || w.Drive == nil || !sameFolder(w.Drive.Folder, o.root()) {
		return
	}
	w.End, w.Sure = &st, true
	save(dir, whereFile(n.Step), w)
}

// ended is the end that was written down for a command, or nothing. With any end it is not started any more.
func (o Options) ended(at where) *State {
	w, err := readWhere(filepath.Join(o.seat(at.Name), whereFile(at.Step)))
	if err != nil || w.Key != at.Key {
		return nil
	}
	return w.End
}

// known measures the drives on which there can be records: those of the list, and those on which a command was before.
func (o Options) known() []Seen {
	if o.Config == "" { // a test of what stands on one drive
		return []Seen{{Drive: conf.Drive{Folder: o.root()}}}
	}
	list, _, _ := o.drives()
	return o.look(o.withPlaced(list))
}

// withPlaced adds to a list the drives on which a command was before.
func (o Options) withPlaced(list []conf.Drive) []conf.Drive {
	seats, _ := os.ReadDir(o.seats())
	for _, e := range seats {
		for _, w := range readSeat(filepath.Join(o.seats(), e.Name())) {
			if w.Drive != nil {
				list = withDrive(list, conf.Drive(*w.Drive))
			}
		}
	}
	return list
}

func withDrive(list []conf.Drive, d conf.Drive) []conf.Drive {
	if slices.ContainsFunc(list, func(o conf.Drive) bool { return sameFolder(o.Folder, d.Folder) }) {
		return list
	}
	return append(list, d)
}

// placedEvery is how often the drives of all commands are read again for a Looker: there can be hundreds, and a drive that leaves the list
// is known from before.
const placedEvery = time.Minute

// Folders gives a [Looker] the folders for jobs on every drive with commands, those of the list and those that have left it. It asks no
// drive, only the files beside agent.toml, and it does not wait: as long as agent.toml cannot be read, the drives from before stay.
func Folders(o Options) func() []string {
	var all []conf.Drive
	var at time.Time
	return func() (folders []string) {
		own, err := conf.WatchOwnAgent(o.Config)
		if now := time.Now(); now.Sub(at).Abs() >= placedEvery {
			if err == nil {
				all = nil
			}
			all, at = o.withPlaced(all), now
		}
		if err == nil {
			list, _ := o.offered(own)
			for _, d := range list {
				all = withDrive(all, d)
			}
		}
		for _, d := range all {
			folders = append(folders, d.Folder)
		}
		return folders
	}
}

// sent gives a [Looker] the commands that have a drive and of which no end is known here. Most of them have one on their drive.
func (o Options) sent() func() []Looked {
	var all []Looked
	var at time.Time
	return func() []Looked {
		if now := time.Now(); now.Sub(at).Abs() >= placedEvery {
			all, at = nil, now
			seats, _ := os.ReadDir(o.seats())
			for _, e := range seats {
				for _, w := range readSeat(filepath.Join(o.seats(), e.Name())) {
					if w.Drive != nil && w.known() == nil {
						all = append(all, Looked{Name: w.Name, Unit: w.unit(), Machine: w.Machine, Since: w.Made, Drive: w.Drive.Name, Kind: w.Drive.Kind})
					}
				}
			}
		}
		return all
	}
}

// sweepSeats removes what says where commands are, when their records have gone or they were never placed. As long as a drive is away nobody
// knows what is on it, so what leads there stays. So does the seat of a command that works.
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
		all, long := readSeat(dir), oldFor
		used := slices.ContainsFunc(all, func(w where) bool {
			if w.Drive == nil {
				return false
			}
			d := conf.Drive(*w.Drive)
			there := slices.ContainsFunc(seen, func(s Seen) bool { return s.Gone == "" && sameFolder(s.Folder, d.Folder) })
			_, err := os.Stat(o.on(d).record(w.Name))
			works, _ := o.alive(w.Name)
			return works || !there || !isGone(err)
		})
		if used {
			os.Remove(filepath.Join(dir, fileOld))
			continue
		}
		if slices.ContainsFunc(all, func(w where) bool { return w.known() == nil }) {
			// Its files are from its start. It can have ended just now, and its drive can come back with that: only since the mark is it missed.
			long = max(long, o.Times.Keep)
		}
		if !overdue(dir, newest(dir), o.Times.Keep, long) {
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

	Cut, Suspends, Suspended, Ends time.Time // as in Looked
}

// At returns the commands that work in a folder for jobs just now: those whose holder lives. Of one whose record cannot be read nothing but
// the name is known.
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
		r, err := readRecord(dir)
		if n, ok := NameOf(dir); err != nil && !isGone(err) && ok && isHeld(dir) {
			all = append(all, Held{Name: n})
		}
		if err == nil && (r.State == running || r.State == suspended) && isHeld(dir) {
			s := r.said()
			all = append(all, Held{r.Name, r.Machine, s.Cut, s.Suspends, s.Suspended, s.Ends})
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
			if w.Drive != nil && w.known() == nil && sameFolder(w.Drive.Folder, folder) {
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
