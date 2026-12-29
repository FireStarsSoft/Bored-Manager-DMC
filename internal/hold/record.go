package hold

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// record is job.json, one for each command, in a folder of its own with the output. The holder writes it, and an agent may read it. It has
// neither the arguments nor the environment: there can be secrets in them.
type record struct {
	Hold int `json:"hold"` // Language
	Name
	Machine string    `json:"machine"`              // of the seat
	Drive   string    `json:"drive,omitempty"`      // the name of the one with this file
	Kind    string    `json:"drive_kind,omitempty"` // of Drive; absent: not known, or an older dmc-agent has written this
	Key     string    `json:"key"`
	Made    time.Time `json:"made"`  // not rounded: the steps of a job are shown in this order
	State   string    `json:"state"` // see below
	Since   time.Time `json:"since"` // of that
	End     *State    `json:"end,omitempty"`
	alone
}

// alone is what becomes of a command without a caller, for those who look. The holder goes by its own clock and not by this.
// The times are UTC and whole seconds, and one that does not count is absent.
type alone struct {
	Cut      time.Time `json:"cut,omitzero"`      // the last word of the caller was heard then
	Suspends time.Time `json:"suspends,omitzero"` // also absent when it will not be, as far as is known now
	Ends     time.Time `json:"ends,omitzero"`     // only of one that is suspended
	// Stays is also said while somebody is connected: without a caller it would run on to its end, whatever agent.toml says, because its work
	// goes on in WSL or in a container, or because this computer cannot suspend.
	Stays bool `json:"stays,omitempty"`
}

// near tells whether two say the same: a time that is worked out again can come out a second beside the first one.
func (a alone) near(b alone) bool {
	same := func(x, y time.Time) bool { return x.IsZero() == y.IsZero() && x.Sub(y).Abs() <= time.Second }
	return same(a.Cut, b.Cut) && same(a.Suspends, b.Suspends) && same(a.Ends, b.Ends) && a.Stays == b.Stays
}

// The states of a record, besides the words of State.What. All of them have the key, and they only follow each other downwards. Who
// changes one has the lock, and makes the folder in one step before there is anything to lock.
//
//	                     lock held: a holder lives             lock free: it is dead, or not there yet
//	(no record)          -                                     nothing was started. A request to run claims the name
//	claimed              waits; the first request starts it    nothing was started. A request to run starts a holder
//	running, suspended   the command runs                      lost. It may have run, so nothing starts it again
//	ended                its output waits, or is being sent    likewise, and dmc-agent job sends it
//	taken                is about to go                        nothing is left but this file
//
// A command is started in one place only: by a holder with the lock that has read claimed, has the leave of [Options.begins], and has written
// running before. So a request that comes late or twice finds one of the lower lines, and starts nothing. To say for certain that a command never ran and never will,
// taken is written first; then a holder or a request that is still on its way finds that. The program can die behind each step: what
// stands there then is a line with a free lock.
//
// The record is on the drive on which the command works. That a command has only one is seen to by [where].
//
// What may have run is forgotten only by Sweep, after Times.Keep. A Call that has been away for so long does not ask to run any more.
const (
	claimed  = "claimed"
	wasTaken = "taken" // the end was heard, or it was given up before it was started; see record.End
)

// The files in the folder of a record.
const (
	fileJob    = "job.json"
	fileLock   = "lock" // held by the holder, for as long as it lives
	fileOut    = "out"
	fileErr    = "err"
	fileSocket = "s"
	fileOld    = "old" // empty: Sweep has seen that it is time for this record to go
	folderTemp = "tmp" // the temporary files of the command, see clearTemp
)

// These three are only replaced by tests, for a drive that hangs. writes is called before a file is written.
var readFile, openFile, writes = os.ReadFile, os.Open, func(path string) {}

func readRecord(dir string) (r record, err error) {
	b, err := readFile(filepath.Join(dir, fileJob))
	if err == nil {
		err = json.Unmarshal(b, &r)
	}
	if err == nil && r.Hold != Language {
		err = fmt.Errorf("%w that speaks version %d, and this one speaks version %d", errLanguage, r.Hold, Language)
	}
	return r, err
}

var errLanguage = errors.New("it was written by a dmc-agent")

// write replaces the file. It is on the disk when this returns.
func (r record) write(dir string) error { return save(dir, fileJob, r) }

func save(dir, name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, name)
	half := path + ".tmp"
	writes(half)
	f, err := os.OpenFile(half, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	for range 50 { // Windows does not replace a file that somebody reads, as an agent does for a moment
		if err = os.Rename(half, path); err == nil || runtime.GOOS != "windows" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		return err
	}
	return syncFolder(dir)
}

// claim makes the folder of a new command, whole or not at all. The error is fs.ErrExist when there is one with this name.
func (o Options) claim(q Request) error {
	if o.base == "" { // else somebody has chosen it: without it, the drive is not there
		if err := private(o.root()); err != nil {
			return err
		}
	}
	if err := private(o.records()); err != nil {
		return err
	}
	half := filepath.Join(o.records(), ".new-"+rand.Text())
	if err := private(half); err != nil {
		return err
	}
	now := time.Now().UTC().Round(time.Second)
	r := record{Hold: Language, Name: q.Name, Machine: q.Machine, Drive: o.drive, Kind: o.kind, Key: q.Key, Made: time.Now().UTC(), State: claimed, Since: now}
	err := r.write(half)
	if err == nil {
		there := false
		err = again(func() error { // the Sweep of another dmc-agent job can look into it just now
			err := os.Rename(half, o.record(q.Name))
			if err != nil {
				_, gone := os.Stat(o.record(q.Name))
				there = gone == nil
			}
			if there {
				return nil
			}
			return err
		})
		if there {
			err = fs.ErrExist
		}
	}
	if err != nil {
		os.RemoveAll(half)
		return err
	}
	return syncFolder(o.records())
}

// retire keeps nothing of a command but its name, its key and its end. It is called with the lock.
func (o Options) retire(dir string, r record) error {
	r.State, r.Since = wasTaken, time.Now().UTC().Round(time.Second)
	err := r.write(dir)
	for _, name := range []string{fileOut, fileErr, fileSocket} {
		again(func() error { return os.Remove(filepath.Join(dir, name)) }) // what stays goes with Sweep
	}
	if err != nil { // the output may have taken all the room
		err = r.write(dir)
	}
	o.over(r.Name, r.Key, r.last())
	return err
}

// again tries for a second: Windows waits for the last one who reads there.
func again(do func() error) error {
	err := do()
	for range 50 {
		if err == nil || runtime.GOOS != "windows" || isGone(err) {
			break
		}
		time.Sleep(20 * time.Millisecond)
		err = do()
	}
	return err
}

// last is what the end of a command that was taken says to its own key.
func (r record) last() State {
	if r.End == nil || r.End.What == Ended {
		var s State
		if r.End != nil {
			s = *r.End
		}
		s.What, s.Past, s.Why = Lost, true, "it has ended, and what it has printed was fetched before"
		return s
	}
	return *r.End
}

// forget removes the folder of a record. It goes away in one step: a part of it would be a name that nobody can use.
func (o Options) forget(dir string) error {
	gone := filepath.Join(o.records(), ".gone-"+rand.Text())
	if err := again(func() error { return os.Rename(dir, gone) }); err != nil {
		return err
	}
	return os.RemoveAll(gone)
}

// halfDone is how old something half done has to be before it is taken for left behind.
const halfDone = time.Hour

// oldFor is how long a record has to be seen as too old. The clock of a computer can jump by years when it is set right, and then the
// output of a moment ago seems to be as old.
const oldFor = 24 * time.Hour

// Sweep removes what nobody has come for in time: the output of a command that has ended or is lost for as long as Times.Keep says. The
// record of one that was taken stays as long, for a request that is late.
//
// It looks at every drive that is there, also at one that has left the list. The temporary files of a command whose holder was killed go at
// once.
func Sweep(o Options) {
	seen := o.known()
	for _, s := range seen {
		if s.Gone == "" {
			o.on(s.Drive).sweep()
		}
	}
	o.sweepSeats(seen)
}

// sweep is that of one drive.
func (o Options) sweep() {
	list, err := os.ReadDir(o.records())
	if err != nil {
		return
	}
	for _, e := range list {
		dir := filepath.Join(o.records(), e.Name())
		if strings.HasPrefix(e.Name(), ".") {
			if time.Since(newest(dir)) > halfDone {
				os.RemoveAll(dir)
			}
			continue
		}
		if n, ok := NameOf(dir); ok { // its lock is on the drive, and is free when that was away for a moment
			if works, _ := o.alive(n); works {
				continue
			}
		}
		r, err := readRecord(dir)
		if err == nil { // also of one that is claimed: its holder can have died right before the start
			clearLeft(dir, r.Key)
		}
		at, most := newest(dir), o.Times.Keep
		switch {
		case err != nil: // of another version, or broken: its files say how old it is
		case r.State == Ended && r.Since.After(at):
			at = r.Since
		case r.State == claimed:
			most = min(most, halfDone)
		}
		if !overdue(dir, at, most, oldFor) || hasTemp(dir) { // what could not be cleared must not go with the rest: see clearTemp
			continue
		}
		if free, err := lock(dir); err == nil { // else its holder lives
			ok := true
			if r, err := readRecord(dir); err == nil && r.State == claimed { // Windows removes nothing that is locked, and behind free a holder can come
				r.End = &State{What: Refused, Never: true, Code: 69, Why: "nobody came to start it"}
				ok = o.retire(dir, r) == nil
			}
			if free(); ok {
				o.forget(dir)
			}
		}
	}
}

// overdue tells whether what stands in a folder, and is from this time, was seen as too old for so long.
func overdue(dir string, at time.Time, most, long time.Duration) bool {
	mark := filepath.Join(dir, fileOld)
	if time.Since(at) <= most {
		os.Remove(mark)
		return false
	}
	i, err := os.Stat(mark)
	if err != nil || time.Since(i.ModTime()) < 0 {
		os.Remove(mark)
		os.WriteFile(mark, nil, 0o600)
		return false
	}
	return time.Since(i.ModTime()) >= long
}

// newest is when something in a folder has changed last, except the mark of Sweep.
func newest(dir string) (at time.Time) {
	list, _ := os.ReadDir(dir)
	for _, e := range list {
		if i, err := e.Info(); err == nil && e.Name() != fileOld && i.ModTime().After(at) {
			at = i.ModTime()
		}
	}
	if i, err := os.Stat(dir); err == nil && at.IsZero() { // also when what was in it has just got another name
		at = i.ModTime()
	}
	return at
}

// errBusy is what lock says while a holder lives.
var errBusy = errors.New("its holder is at work")

// lock takes the folder of a record or of a seat. The system gives it back when this process ends, however it ends.
func lock(dir string) (free func(), err error) { return lockFile(filepath.Join(dir, fileLock)) }

// soon is how long somebody waits for a lock that nobody has for long.
const soon = 2 * time.Second

func lockSoon(dir string) (free func(), err error) { return lockWithin(dir, soon) }

func lockWithin(dir string, most time.Duration) (free func(), err error) {
	return lockFileWithin(filepath.Join(dir, fileLock), most)
}

func lockFileWithin(path string, most time.Duration) (free func(), err error) {
	free, err = lockFile(path)
	for end := time.Now().Add(most); errors.Is(err, errBusy) && time.Now().Before(end); free, err = lockFile(path) {
		time.Sleep(20 * time.Millisecond)
	}
	return free, err
}
