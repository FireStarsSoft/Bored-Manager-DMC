package hold

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Looked is what somebody who only looks can say about one command. A time that does not count is zero.
type Looked struct {
	Name
	Unit    string // its systemd unit, or its job object
	Machine string // of the seat. One inside this computer has its commands here all the same: they are what works in there
	Working bool   // the command works, see Options.alive
	Blank   bool   // with Working: that is all that is known now, because nobody sees its record
	Waits   bool   // it has its name since a moment ago, and is about to start
	Unsure  bool   // it may work: nobody sees its record, and the system does not say it either
	Since   time.Time
	Drive   string // the name of the one with its folder; empty: not known, as Kind
	Kind    string // of Drive

	Cut       time.Time // nobody is connected; when its caller was heard last
	Suspends  time.Time // when it will be suspended if nobody comes back
	Suspended time.Time // since when it is
	Ends      time.Time // when it will be ended then
	Over      bool      // it was ended because nobody came back, and nobody has come for that end yet
	Stays     bool      // it would not be suspended, whatever agent.toml says
}

// startMost is how long a command may take from its name to its start. After that whoever asked for it has gone away.
const startMost = 2 * time.Minute

// Looker reads the records of a computer for others. A record that it cannot see, because its drive is away or hangs or the file is broken,
// does not mean that nothing works: whether a command does is asked without its drive, see Options.alive. It changes nothing in them, and makes
// nobody wait: a record is opened only when it has changed, and its lock is tried once. Each folder is asked by a goroutine of its own, because it can be on a drive that hangs: that one costs
// lookMost once, and then nothing until it answers.
type Looker struct {
	folders func() []string
	sent    func() []Looked                            // the commands that have a drive, and of which no end is known; nil: nobody knows
	lives   func(Name) (works, known bool)             // see Options.alive
	list    func(folder string) ([]os.DirEntry, error) // what is in a folder
	now     func() time.Time

	mu   sync.Mutex // guards the rest
	last map[string]*shelf
	at   time.Time // of the last Look
}

// shelf is what is known of the folder of the records of one drive.
type shelf struct {
	looks  map[string]*look // of the goroutine that asks, for as long as one does
	list   []Looked         // of the last answer that was one
	wrong  []string
	failed time.Time // since when there is none; zero: there is

	out  chan answer // nil: nobody asks. There is never more than one who does
	late bool        // it did not answer in time: nobody waits for it again
}

// answer is what one look into a folder has found.
type answer struct {
	looks map[string]*look
	list  []Looked
	wrong []string
	err   error // the names in it cannot be read
}

// look is what was seen of one record.
type look struct {
	at     time.Time // of the file
	size   int64
	good   bool      // rec is what the file says
	rec    record    // otherwise what it has said before
	wrong  string    // the file is of no use, and why
	failed time.Time // since when it cannot be read; zero: it can
	asked  time.Time // when the file was looked at last, and was there
}

// NewLooker looks into the folders for jobs on all drives of this computer, see [Folders].
func NewLooker(o Options) *Looker {
	l := newLooker(Folders(o))
	l.sent, l.lives = o.sent(), o.alive
	return l
}

// newLooker asks for the folders each time.
func newLooker(folders func() []string) *Looker {
	return &Looker{folders: folders, lives: Options{}.alive, list: os.ReadDir, now: time.Now, last: map[string]*shelf{}}
}

const (
	// failsMost is how long a record, or the folder of all, may not be readable before it is named: a scanner can have it for a moment. It
	// is a time, because several look, one right after the other.
	failsMost = 3 * time.Second
	// silentMost is the same for a folder that does not answer: a disk that sleeps needs some seconds, and the drives themselves have as long.
	silentMost = 30 * time.Second
	// lookMost is how long one Look waits for all folders together.
	lookMost = time.Second
	// takenRest is how long a record that was taken is not looked at again. It stays for days and does not change, and there can be hundreds.
	takenRest = time.Minute
)

// Look returns the commands, and in words the records that are of no use: they are broken, or of a newer dmc-agent. See Looked.Unsure for
// what nobody knows.
func (l *Looker) Look() (list []Looked, wrong []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	old := now.Sub(l.at).Abs() > silentMost
	l.at = now
	shelves := map[string]*shelf{}
	var order []string
	for _, root := range l.folders() {
		at := filepath.Join(root, ".dmc")
		if shelves[at] != nil {
			continue
		}
		s := l.last[at]
		if s == nil {
			s = &shelf{}
		}
		if old { // what has waited for so long is not about now
			s.take(nil)
		}
		s.ask(at, l.list, l.lives, now)
		shelves[at], order = s, append(order, at)
	}
	over, stop := context.WithTimeout(context.Background(), lookMost)
	defer stop()
	for _, at := range order {
		s := shelves[at]
		s.settle(at, l.lives, now, over.Done())
		list, wrong = append(list, s.list...), append(wrong, s.wrong...)
	}
	for at, s := range l.last { // one that has left the list and still owes an answer must not get a second question when it comes back
		if shelves[at] == nil && s.out != nil {
			shelves[at] = s
		}
	}
	l.last = shelves
	if l.sent != nil {
		seen := map[Name]bool{}
		for _, s := range list {
			seen[s.Name] = true
		}
		for _, s := range l.sent() {
			if !seen[s.Name] {
				list = append(list, s.unseen(l.lives, true))
			}
		}
	}
	slices.Sort(wrong)
	return list, wrong
}

// ask starts a look into the folder, unless one is under way.
func (s *shelf) ask(at string, names func(string) ([]os.DirEntry, error), lives func(Name) (bool, bool), now time.Time) {
	if s.out != nil {
		return
	}
	out, looks := make(chan answer, 1), s.looks
	go func() { out <- lookInto(at, names, lives, looks, now) }()
	s.out = out
}

// take waits for the answer until over is closed, and for one that was late already not at all. With nil it only looks whether it is there.
func (s *shelf) take(over <-chan struct{}) (a answer, came bool) {
	select {
	case a = <-s.out:
	default:
		if s.late || over == nil {
			return a, false
		}
		select {
		case a = <-s.out:
		case <-over:
			s.late = true
			return a, false
		}
	}
	s.out, s.late, s.looks = nil, false, a.looks
	return a, true
}

// settle brings s up to date. A drive that does not answer has not ended its commands: what is known of them stays, and whether they work is
// asked without it.
func (s *shelf) settle(at string, lives func(Name) (bool, bool), now time.Time, over <-chan struct{}) {
	a, came := s.take(over)
	err, most := a.err, failsMost
	if !came {
		err, most = errors.New("it does not answer"), silentMost
	}
	if err == nil {
		s.list, s.wrong, s.failed = a.list, a.wrong, time.Time{}
		return
	}
	if s.failed.IsZero() {
		s.failed = now
	}
	long := now.Sub(s.failed) >= most
	for i, c := range s.list {
		if c.Working || c.Waits || c.Unsure {
			s.list[i] = c.unseen(lives, long)
		}
	}
	if long {
		s.wrong = []string{fmt.Sprintf("%s is left out: %v", at, err)}
	}
}

// unseen brings up to date what is known of a command whose record is out of sight. long: that is so for some time, and it does not count any
// more how the command was seen last.
func (s Looked) unseen(lives func(Name) (bool, bool), long bool) Looked {
	works, known := lives(s.Name)
	if !works && !known && !long {
		return s
	}
	was := s
	s = Looked{Name: s.Name, Unit: s.Unit, Machine: s.Machine, Since: s.Since, Drive: s.Drive, Kind: s.Kind, Working: works, Blank: works, Unsure: !works && !known}
	past := func(at time.Time) bool { return !at.IsZero() && at.Before(time.Now()) }
	switch {
	case works && was.Working && !past(was.Suspends) && !past(was.Ends): // its holder goes by its own clock all the same
		s = was
	case !works && known:
		s.Waits = was.Suspended.IsZero() && time.Since(s.Since).Abs() < startMost // else it has begun long ago
	}
	return s
}

// lookInto reads the records in a folder. last is what was seen of each before.
func lookInto(at string, list func(string) ([]os.DirEntry, error), lives func(Name) (bool, bool), last map[string]*look, now time.Time) answer {
	names, err := list(at)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return answer{looks: last, err: err}
	}
	a := answer{looks: map[string]*look{}}
	for _, n := range names {
		if strings.HasPrefix(n.Name(), ".") { // half made, or half gone
			continue
		}
		dir := filepath.Join(at, n.Name())
		k := last[n.Name()]
		if k == nil {
			k = &look{}
		}
		k.read(dir, now)
		a.looks[n.Name()] = k
		if k.wrong != "" {
			a.wrong = append(a.wrong, k.wrong)
		}
		if k.good {
			a.list = append(a.list, k.rec.seen(dir, lives))
		} else if k.rec.open() {
			a.list = append(a.list, k.rec.said().unseen(lives, true))
		}
	}
	for name, k := range last { // the folder can have gone with its drive, or another drive is in its place
		if a.looks[name] == nil && k.rec.open() {
			if s := k.rec.said().unseen(lives, true); s.Working || s.Unsure {
				a.looks[name], a.list = k, append(a.list, s)
			}
		}
	}
	return a
}

// open tells whether the record says nothing of an end.
func (r *record) open() bool {
	return r.State == claimed || r.State == running || r.State == suspended
}

// read brings k up to date. What cannot be read just now stays as it was.
func (k *look) read(dir string, now time.Time) {
	// Two changes can fall into one tick of the clock of a file system. So one that was read a moment after it was written is read again.
	settled := k.failed.IsZero() && k.asked.Sub(k.at).Abs() > 2*time.Second
	if settled && k.good && k.rec.State == wasTaken && now.Sub(k.asked).Abs() < takenRest {
		return
	}
	path, was := filepath.Join(dir, fileJob), k.rec
	i, err := os.Stat(path)
	if err == nil {
		if (k.good || k.wrong != "") && settled && i.ModTime().Equal(k.at) && i.Size() == k.size {
			k.asked = now
			return
		}
		var b []byte
		if b, err = os.ReadFile(path); err == nil {
			var r record
			err := r.parse(b, filepath.Base(dir))
			if *k = (look{at: i.ModTime(), size: i.Size(), asked: now, good: err == nil, rec: r}); err != nil {
				k.rec, k.wrong = was, fmt.Sprintf("%s is left out: %v", path, err)
			}
			return
		}
	}
	if k.failed.IsZero() {
		k.failed = now
	}
	if now.Sub(k.failed) >= failsMost && (k.good || k.wrong == "") {
		k.good, k.wrong = false, fmt.Sprintf("%s is left out: %v", path, err)
	}
}

func (r *record) parse(b []byte, folder string) error {
	var v struct{ Hold int }
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	if v.Hold != Language { // first: the rest can have another form there
		return fmt.Errorf("%w that speaks version %d, and this one speaks version %d", errLanguage, v.Hold, Language)
	}
	if err := json.Unmarshal(b, r); err != nil {
		return err
	}
	if err := r.Name.check(); err != nil {
		return err
	}
	if r.Name.String() != folder { // its lock would say nothing about the command that it names
		return fmt.Errorf("it is about %s", r.Name)
	}
	return nil
}

// seen makes of a record what counts now. A command works when something of it runs. Its holder can be there for longer: it does not go before
// the end is written down, and the output of the command may have taken all the room for that. It can also work before its record says so.
func (r *record) seen(dir string, lives func(Name) (works, known bool)) Looked {
	s := r.said()
	if !r.open() {
		return s
	}
	works, known := lives(s.Name)
	switch {
	case works && !s.Working:
		s.Working, s.Blank, s.Waits = true, true, false
	case !works && s.Working && (known || !held(dir)): // where nobody knows it, the holder counts
		return Looked{Name: s.Name, Unit: s.Unit, Machine: s.Machine, Since: s.Since, Drive: s.Drive, Kind: s.Kind}
	}
	return s
}

// held tells whether a holder has the lock of a record. When nobody can tell, there is none.
func held(dir string) bool {
	has, _ := heldFile(filepath.Join(dir, fileLock))
	return has
}

// said is what a record says by itself.
func (r *record) said() Looked {
	s := Looked{Name: r.Name, Unit: r.unit(), Machine: r.Machine, Since: r.Since, Drive: r.Drive, Kind: r.Kind}
	switch r.State {
	case claimed:
		s.Waits = time.Since(r.Made).Abs() < startMost
	case running, suspended:
		s.Working = true
		if s.Cut, s.Stays = r.Cut, r.Stays; r.State == suspended {
			s.Suspended, s.Ends = r.Since, r.Ends
		} else if !r.Cut.IsZero() {
			s.Suspends = r.Suspends
		}
	case Ended:
		s.Over = r.End != nil && r.End.Limit > 0
	}
	return s
}
