package hold

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
)

// A record goes out of sight. Then the system says whether its command works, and what it does not say is not known; nobody says that nothing
// works there.
func TestLookAtWhatCannotBeSeen(t *testing.T) {
	t.Parallel()
	const long = silentMost + time.Second
	type drive struct {
		*Looker
		p     *place
		at    string
		clock *time.Time
		stop  chan struct{}
		other string // the record of the second command
	}
	hangs := func(d *drive) {
		d.list = func(folder string) ([]os.DirEntry, error) {
			if folder == d.at {
				<-d.stop
			}
			return os.ReadDir(folder)
		}
	}
	for name, c := range map[string]struct {
		does  func(d *drive) // to the drive, behind a first look
		new   bool           // there was none: the agent has just started
		times bool           // it is still known since when nobody is connected
		named string         // in the log, after some time
		since time.Duration  // so long ago it was to be suspended
	}{
		"the folder has gone": {does: func(d *drive) { os.RemoveAll(filepath.Dir(d.at)) }, times: true},
		"another drive":       {does: func(d *drive) { os.RemoveAll(d.at); os.MkdirAll(d.at, 0o700) }, times: true},
		"it hangs":            {does: hangs, times: true, named: "it does not answer"},
		"it gives an error": {does: func(d *drive) {
			d.list = func(folder string) ([]os.DirEntry, error) { return nil, errors.New("the disk is broken") }
		}, times: true, named: "the disk is broken"},
		"one record cannot be read": {does: func(d *drive) { os.Remove(filepath.Join(d.other, fileJob)) }, times: true, named: fileJob},
		"one record is broken":      {does: func(d *drive) { d.p.t.Helper(); written(d.p.t, filepath.Dir(d.at), filepath.Base(d.other), "half") }, times: true, named: "is left out"},
		"one is of a newer version": {does: func(d *drive) { written(d.p.t, filepath.Dir(d.at), filepath.Base(d.other), `{"hold":2}`) }, times: true, named: "version 2"},

		"it hangs, and it was to be suspended": {does: hangs, named: "it does not answer", since: 5 * time.Minute},

		"the folder has gone, for a new agent": {does: func(d *drive) { os.RemoveAll(filepath.Dir(d.at)) }, new: true},
		"it hangs, for a new agent":            {does: hangs, new: true, named: "it does not answer"},
		"a broken record, for a new agent":     {does: func(d *drive) { written(d.p.t, filepath.Dir(d.at), filepath.Base(d.other), "half") }, new: true, named: "is left out"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPlace(t, nil)
			p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
			o := options(p.base, p.s)
			works, known := []string{}, true
			o.Lives = func(unit string) (bool, bool) { return known && slices.Contains(works, unit), known }
			q := newRequest(nil)
			q.Want = wantRun
			at, _, _, err := o.place(q)
			if err != nil {
				t.Fatal(err)
			}
			cut, on := time.Now().UTC().Truncate(time.Second).Add(-10*time.Minute), o.on(conf.Drive(*at.Drive))
			suspends := time.Now().UTC().Add(cmp.Or(-c.since, 10*time.Minute))
			text := fmt.Sprintf(`{"hold":1,"project":"test","job":%q,"machine":"win-2","key":%q,"state":"running","since":%[3]q,"cut":%[3]q,"suspends":%[4]q,"drive":"d","drive_kind":"ssd"}`, q.Job, q.Key, cut.Format(time.RFC3339), suspends.Format(time.RFC3339))
			written(t, p.root("d"), q.String(), text)
			setMade(t, o, q.Name, cut)
			works = append(works, q.unit())

			clock := time.Now()
			d := &drive{Looker: NewLooker(o), p: p, at: on.records(), clock: &clock, stop: make(chan struct{}), other: on.record(q.Name)}
			t.Cleanup(func() { close(d.stop) })
			d.now = func() time.Time { return clock }
			look := func(what string) (s Looked, wrong string) {
				t.Helper()
				list, all := d.Look()
				if len(list) != 1 || list[0].Name != q.Name || list[0].Machine != "win-2" || list[0].Drive != "d" || list[0].Kind != "ssd" || list[0].Over {
					t.Fatalf("%s: %+v, %q", what, list, all)
				}
				return list[0], strings.Join(all, "\n")
			}
			if !c.new {
				if s, _ := look("before"); !s.Working || !s.Cut.Equal(cut) {
					t.Fatalf("%+v", s)
				}
			}
			c.does(d)
			for i := range 4 { // at once, and after a long time
				if s, _ := look("at work"); !s.Working || s.Unsure || s.Cut.Equal(cut) != c.times || s.Blank == c.times || s.Blank && !s.Suspends.IsZero() {
					t.Errorf("look %d: %+v", i, s)
				}
				clock = clock.Add(long / 3)
			}
			if _, wrong := look("at work"); c.named == "" && wrong != "" || !strings.Contains(wrong, c.named) {
				t.Errorf("%q", wrong)
			}
			known = false
			if err := os.Remove(o.works(q.Name)); err != nil { // with that file it is always known
				t.Fatal(err)
			}
			if s, _ := look("nobody knows"); s.Working || !s.Unsure || s.Waits {
				t.Errorf("nobody knows: %+v", s)
			}
			known = true
			if s, _ := look("at work again"); !s.Working || s.Unsure {
				t.Errorf("at work again: %+v", s)
			}
			works = nil
			if s, _ := look("over"); s.Working || s.Unsure || s.Waits {
				t.Errorf("over: %+v", s)
			}
		})
	}
}

// The same with a real command: its drive goes and it works, its holder goes and it does not.
func TestLookAtARealOneWithoutItsDrive(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	if err := os.MkdirAll(p.path(filepath.Join("real", "jobs")), 0o700); err != nil {
		t.Fatal(err)
	}
	link(t, p.path("disk-d"), p.path("real"))
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
	q := newRequest(p.do("tick", p.path("ticks")))
	p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	was, is := NewLooker(options(p.base, p.s)), NewLooker(options(p.base, p.s))
	is.lives = func(n Name) (bool, bool) {
		works, known := options(p.base, p.s).alive(n)
		if !known {
			t.Error("this system does not know its commands")
		}
		return works, known
	}
	if list, _ := was.Look(); len(list) != 1 || list[0].Drive != "d" || list[0].Kind != "ssd" {
		t.Errorf("before: %+v", list)
	}
	p.pull("d")
	pid := p.pid(q)
	for what, l := range map[string]*Looker{"seen before": was, "a new agent": is} {
		if list, _ := l.Look(); len(list) != 1 || !list[0].Working || list[0].Machine != "win-2" {
			t.Errorf("%s: %+v", what, list)
		}
	}
	h, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	h.Kill()
	for what, l := range map[string]*Looker{"seen before": was, "a new agent": is} {
		until(t, what, func() bool { list, _ := l.Look(); return len(list) == 1 && !list[0].Working && !list[0].Unsure })
	}
	p.plug("d")
}

// The command has ended, and that cannot be written down. Its holder is there for as long as that lasts, and keeps no seat with it.
func TestLookAtAnEndThatCannotBeWritten(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"its record", "its output"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPlace(t, nil)
			q := newRequest(p.do("gate", p.path("ran"), p.path("go")))
			way := filepath.Join(p.record(q), stuck)
			if name == "its output" {
				way = p.path("full")
				p.file("full", "")
			}
			c := p.call(q, nil)
			until(t, "the command", func() bool { return p.ran() > 0 })
			l := NewLooker(options(p.base, p.s))
			one := func() Looked {
				t.Helper()
				list, _ := l.Look()
				if len(list) != 1 {
					t.Fatalf("%+v", list)
				}
				return list[0]
			}
			if s := one(); !s.Working {
				t.Errorf("%+v", s)
			}
			if name == "its record" { // with the way blocked before, it could not start
				until(t, "the way of the record", func() bool { return os.Mkdir(way, 0o700) == nil }) // it can be written just now
			}
			c.Leave()
			p.file("go", "")
			until(t, "the end of the command", func() bool { return !one().Working })
			s := ""
			until(t, "the record", func() bool { s = p.state(q); return s != "" }) // Windows: it can be replaced just now
			if s != running || !isHeld(p.record(q)) {
				t.Errorf("the record is %s, its holder there: %v", s, isHeld(p.record(q)))
			}
			os.Remove(way)
			until(t, "the end on the disk", func() bool { return p.state(q) == Ended })
			b := p.back(q)
			if b.ends(Ended, 7); b.out.String() != "all of it" {
				t.Errorf("%q", b.out.String())
			}
		})
	}
}
