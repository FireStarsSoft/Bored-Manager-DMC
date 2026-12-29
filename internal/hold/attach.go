package hold

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
)

// Found is one command of a job, as it stands on the disk of the other computer.
type Found struct {
	Name
	State string    `json:"state"` // as of the last holder: whether that still lives shows when somebody connects. Away: so is its drive
	Made  time.Time `json:"made"`
	End   *State    `json:"end,omitempty"`
	Held  bool      `json:"held,omitempty"`  // somebody is connected to it, as far as the disk knows
	Wrong string    `json:"wrong,omitempty"` // why its record cannot be read; then the rest may be missing
}

// Taken tells whether its output was fetched before. Then only its end is left.
func (f Found) Taken() bool { return f.State == wasTaken }

// Over tells whether it has ended.
func (f Found) Over() bool { return f.State == wasTaken || f.State == Ended }

// Attach is Start for one who comes back to a command whose dmc run is gone: it gets the output from the beginning. While somebody is
// connected it is refused with Held.
func Attach(a Asked) *Call { return start(a, wantAttach) }

// Stop asks a command to end, and waits until it has. Whoever is connected to it stays connected, and hears the end too. In the last State
// Held says whether somebody was that at the end, and so has the output: one who was cut in the meantime does not count.
func Stop(a Asked) *Call { return start(a, wantStop) }

// List asks for the commands of a job, or, without a Project, of all jobs with this ID. After Wait they are in Found, the oldest first.
func List(a Asked) *Call { return start(a, wantList) }

// Here is a way to the commands of this computer.
func Here(o Options) func(context.Context) (io.ReadWriteCloser, error) {
	ours := sync.OnceValue(func() error { // it asks each drive, and those do not change hands in between
		err := mine(o.seats())
		for _, s := range o.known() {
			if err != nil || s.Gone != "" {
				continue
			}
			told := make(chan error, 1)
			go func() { told <- mine(o.on(s.Drive).records()) }()
			select {
			case err = <-told:
			case <-time.After(o.Times.Drive):
				err = fmt.Errorf("the drive %s does not answer", s.Name)
			}
		}
		return err
	})
	return func(context.Context) (io.ReadWriteCloser, error) {
		if err := ours(); err != nil {
			return nil, err
		}
		in, to := io.Pipe()
		from, out := io.Pipe()
		go func() {
			err := Job(o, in, out)
			in.CloseWithError(cmp.Or(err, io.ErrClosedPipe))
			out.CloseWithError(cmp.Or(err, io.EOF))
		}()
		return &inside{from, to}, nil
	}
}

// inside is a connection within this program.
type inside struct {
	*io.PipeReader
	to *io.PipeWriter
}

func (i *inside) Write(b []byte) (int, error) { return i.to.Write(b) }
func (i *inside) Close() error                { return errors.Join(i.to.Close(), i.PipeReader.Close()) }

// StopAll asks all of these to end that have not ended, each at once, and waits for them for at most most. The ends are in the order of
// list. One that did not end in time has Left, and Seen when it has heard of it.
func StopAll(a Asked, list []Found, most time.Duration) []End {
	calls := make([]*Call, len(list))
	for i, f := range list {
		if !f.Over() && f.Wrong == "" {
			b := a
			b.Request.Name, b.Title = f.Name, Title(f, list)
			calls[i] = Stop(b)
		}
	}
	defer time.AfterFunc(most, func() {
		for _, c := range calls {
			if c != nil {
				c.Leave()
			}
		}
	}).Stop()
	ends := make([]End, len(list))
	for i, c := range calls {
		if c != nil {
			ends[i] = c.Wait()
		} else if list[i].End != nil {
			ends[i].State = *list[i].End
		}
	}
	return ends
}

// StopTime is how long a command that is told to end can take for it: its time to clean up, and that of the system for the rest.
func (t Times) StopTime() time.Duration { return 2*t.Grace + killTime + 5*time.Second }

// Title is what a person calls one of the commands of a job. Those that were sent one by one have names that nobody has seen, so they are
// counted.
func Title(f Found, all []Found) string {
	if f.Step == "" {
		return f.Job
	}
	n, at := 0, 0
	for _, o := range all {
		if o.Step != "" && o.Project == f.Project {
			if n++; o.Name == f.Name {
				at = n
			}
		}
	}
	return fmt.Sprintf("step %d of %d of %s", at, n, f.Job)
}

// Words say how a command has ended, for a person.
func (e End) Words(name string) string {
	switch {
	case e.What == Ended && e.Unable != 0:
		return name + " could not be started: " + e.Why
	case e.What == Ended && e.Limit > 0:
		return fmt.Sprintf("%s was ended after %s suspended, because nobody came back to it. Its exit code was %d", name, Lasted(e.Limit), e.Exit)
	case e.What == Ended:
		return fmt.Sprintf("%s has ended with exit code %d", name, e.Exit)
	case e.Past:
		return fmt.Sprintf("%s has ended with exit code %d, and what it has printed was fetched before", name, e.Exit)
	case e.What == Lost:
		return name + " is lost: " + e.Why
	case e.What == Left && e.Seen:
		return name + " was asked to end, and has not ended yet"
	case e.What == Left || e.What == Called:
		return name + " may not have heard that it has to end"
	case strings.HasPrefix(e.Why, name+" "):
		return e.Why
	}
	return name + ": " + e.Why
}

// Lasted writes seconds for a person.
func Lasted(s int64) string {
	switch {
	case s%3600 == 0:
		return fmt.Sprintf("%d h", s/3600)
	case s%60 == 0:
		return fmt.Sprintf("%d min", s/60)
	}
	return fmt.Sprintf("%d s", s)
}

// list answers wantList. It only reads.
func (o Options) list(l *line, q Request) error {
	refuse := func(code int, err error) error {
		return l.tell(toldKind, State{What: Refused, Never: true, Code: code, Why: err.Error()})
	}
	if !jobName.MatchString(q.Job) || q.Project != "" && conf.WrongProject(q.Project) != "" {
		return refuse(2, fmt.Errorf("%q is no ID of a job", q.Job))
	}
	all, err := o.found(q.Name)
	if err != nil {
		return refuse(69, err)
	}
	for _, f := range all {
		if err := l.tell(foundKind, f); err != nil {
			return err
		}
	}
	return l.tell(toldKind, State{What: Listed})
}

// found looks at what is written beside agent.toml: only a command that stands there can have been started. The rest is asked of its drive,
// also when that has left the list. Of a drive that is away nobody knows more than that the command was sent there.
func (o Options) found(n Name) (all []Found, err error) {
	seats, err := os.ReadDir(o.seats())
	if err != nil && !isGone(err) {
		return nil, err
	}
	var at []where // of the same command as the one in all
	add := func(f Found, w where) { all, at = append(all, f), append(at, w) }
	for _, e := range seats {
		project, ok := strings.CutSuffix(e.Name(), "-"+n.Job)
		if !ok || strings.HasPrefix(e.Name(), ".") || n.Project != "" && project != n.Project {
			continue
		}
		dir := filepath.Join(o.seats(), e.Name())
		files, err := os.ReadDir(dir)
		if err != nil && !isGone(err) {
			return nil, err
		}
		for _, file := range files {
			if !strings.HasPrefix(file.Name(), "where") || filepath.Ext(file.Name()) != ".json" {
				continue
			}
			path := filepath.Join(dir, file.Name())
			var w where
			err := again(func() (err error) { w, err = readWhere(path); return err })
			switch {
			case isGone(err): // it went just now
			case err != nil:
				step := strings.TrimPrefix(strings.TrimSuffix(strings.TrimPrefix(file.Name(), "where"), ".json"), "-")
				add(Found{Name: Name{project, n.Job, step}, Wrong: fmt.Sprintf("%s: %v", path, err)}, w)
			case w.known() != nil: // it is said without its drive to whoever connects, too
				add(Found{Name: w.Name, State: wasTaken, Made: w.Made, End: w.End}, w)
			default:
				add(Found{Name: w.Name, Made: w.Made}, w) // also of one that was called lost: its drive says more
			}
		}
	}

	list, _, _ := o.drives() // without a list there are still those that are needed here
	for _, w := range at {
		if w.Drive != nil {
			list = withDrive(list, conf.Drive(*w.Drive))
		}
	}
	seen := o.seeFor(list, Request{})
	type records struct{ own, rest []Found }
	looks, own := make([]chan records, len(seen)), make([][]int, len(seen))
	for d, s := range seen {
		var here []Found
		var keys []string
		for i, w := range at {
			if w.Drive != nil && w.known() == nil && sameFolder(w.Drive.Folder, s.Folder) {
				own[d], here, keys = append(own[d], i), append(here, all[i]), append(keys, w.Key)
				all[i].State = Away
			}
		}
		if s.Gone != "" {
			continue
		}
		on, look := o.on(s.Drive), make(chan records, 1)
		looks[d] = look
		go func() {
			for i := range here {
				on.stands(&here[i], keys[i])
			}
			look <- records{here, on.unplaced(n)}
		}()
	}
	late, stop := context.WithTimeout(context.Background(), o.Times.Drive)
	defer stop()
	for d, look := range looks {
		if look == nil {
			continue
		}
		var r records
		select {
		case r = <-look: // also when another drive has used up the time
		default:
			select {
			case r = <-look:
			case <-late.Done(): // it hangs, and that is as if it were away
			}
		}
		for i, f := range r.own {
			all[own[d][i]] = f
		}
		for _, f := range r.rest {
			if !slices.ContainsFunc(all, func(o Found) bool { return o.Name == f.Name }) {
				add(f, where{})
			}
		}
	}
	slices.SortStableFunc(all, func(a, b Found) int { return a.Made.Compare(b.Made) })
	return all, nil
}

// stands fills in what the record of a command says. One with another key is of another command, so the drive is not the one of this.
func (o Options) stands(f *Found, key string) {
	dir := o.record(f.Name)
	var r record
	err := again(func() (err error) { r, err = readRecord(dir); return err })
	_, there := os.Lstat(dir)
	switch {
	case isGone(err) && there != nil:
		f.State = Lost // whoever connects is told why
	case err != nil:
		f.Wrong = fmt.Sprintf("%s: %v", filepath.Join(dir, fileJob), err)
	case r.Key != key:
		f.State = Away
	default:
		f.State, f.End = r.State, r.End
		switch {
		case f.Taken():
			s := r.last()
			f.End = &s
		case r.State == running && r.Cut.IsZero():
			free, err := lock(dir)
			if err == nil { // its holder is gone, so it cannot have written that
				free()
			}
			f.Held = errors.Is(err, errBusy)
		}
	}
}

// unplaced are the commands of a job on one drive that may have run. When nothing beside agent.toml leads to one, somebody has removed that,
// and nobody can connect to it: that is said, because it can still be at work.
func (o Options) unplaced(n Name) (all []Found) {
	dirs, _ := os.ReadDir(o.records())
	for _, e := range dirs {
		dir := filepath.Join(o.records(), e.Name())
		if strings.HasPrefix(e.Name(), ".") || !strings.Contains(e.Name(), "-"+n.Job) {
			continue
		}
		r, err := readRecord(dir)
		if err != nil || r.Job != n.Job || n.Project != "" && r.Project != n.Project || r.State == claimed || r.State == wasTaken {
			continue
		}
		all = append(all, Found{Name: r.Name, Made: r.Made, Wrong: fmt.Sprintf("%s: nothing in %s leads to this command any more, so nobody can connect to it. If it still runs, end its processes there", dir, o.seats())})
	}
	return all
}

// refuse says why a caller may not go on with the command, or nil: then it is the one who does. It is called with mu held.
func (h *holder) refuse(q Request) *State {
	other := &State{What: Refused, Code: 75, Else: true, Why: "a dmc attach goes on with " + h.rec.Job + " in place of this one"}
	switch {
	case h.done && h.line == nil: // whoever comes may have the end
	case q.Want != wantAttach:
		if h.caller != "" {
			return other
		}
		return nil
	case q.Key == h.caller:
		return nil
	case q.Again:
		return other
	case h.line != nil:
		return &State{What: Refused, Code: 5, Held: true, Why: "a dmc run or dmc attach is connected to " + h.rec.Job}
	case h.in.got > 0 && !h.in.end && !h.in.shut:
		return &State{What: Refused, Code: 5, Why: fmt.Sprintf("only a part of the stdin of %s had come when its dmc run was gone, and the rest went with that. It cannot go on as it should. To end it: dmc stop %s", h.rec.Job, h.rec.Job)}
	}
	if q.Want != wantAttach {
		return nil
	}
	h.caller = q.Key
	h.st.Bare = h.st.Bare || !h.in.end && !h.in.shut // a Call for wantAttach says at once that there is no more
	return nil
}

// heed serves one who wants the command to end. It says how things stand, and then how it has ended.
func (h *holder) heed(l *line, q Request) {
	h.mu.Lock()
	if !h.begun { // there is nothing yet that could end: this comes again
		h.mu.Unlock()
		return
	}
	var then func()
	if !h.done && !slices.Contains(h.heeded, q.Key) {
		h.heeded = append(h.heeded, q.Key)
		then = h.asked(&h.st.Asked)
	}
	h.mu.Unlock()
	if then != nil {
		go then() // the system can need its time for it, and who asked is told that it was heard
	}
	go l.beat(h.o.Times.Beat)
	go func() {
		for {
			if _, _, err := l.get(); err != nil {
				l.close()
				return
			}
		}
	}()
	for said := false; ; {
		h.mu.Lock()
		s, done, news := h.state(), h.done, h.news
		s.Held = h.line != nil || h.isTaken()
		h.mu.Unlock()
		if done || !said {
			if said = true; l.tell(toldKind, s) != nil {
				return
			}
		}
		if done {
			<-l.gone
			return
		}
		select {
		case <-news:
		case <-l.gone:
			return
		}
	}
}
