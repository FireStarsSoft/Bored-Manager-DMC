package hold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
)

func (p *place) list(q Request) []Found {
	p.t.Helper()
	return p.begin(List, Asked{Request: Request{Name: Name{Job: q.Job}}, Dial: p.dial}).ends(Listed, 0).Found
}

// Another drive stands for a while where the one of the command was, and somebody asks for the command. What is said then is about that
// moment: with the right drive all of it is there again.
func TestDriveReplacedForAWhile(t *testing.T) {
	t.Parallel()
	d := disk{Name: "d", Kind: "ssd", Size: 100, Free: 50}
	swapped := func(p *place, do func()) {
		p.t.Helper()
		p.pull("d")
		p.drives(d)
		do()
		p.move("disk-d", "other-d")
		p.plug("d")
	}
	asks := map[string]func(*place, Request) *caller{"attach": (*place).back, "stop": (*place).ask, "a late dmc run": (*place).back}
	for word, start := range asks {
		t.Run("ended, "+word, func(t *testing.T) {
			t.Parallel()
			p := newPlace(t, nil)
			p.drives(d)
			q := newRequest(p.do("gate", p.path("ran"), p.path("go")))
			p.endsAlone("d", q, p.call(q, nil))
			late := q
			late.Want, late.Again = wantRun, true
			swapped(p, func() {
				if word == "a late dmc run" {
					if s := hears(t, p.talk(late)); s.What != Lost {
						t.Errorf("%+v", s)
					}
				}
				if x := start(p, q).ends(Lost, 0); !strings.Contains(x.Why, "the drive d does not have") {
					t.Errorf("%+v", x)
				}
			})
			if all := p.list(q); len(all) != 1 || all[0].State != Ended {
				t.Errorf("%+v", all)
			}
			again := p.back
			if word == "a late dmc run" { // what it was told before was about another drive
				again = func(q Request) *caller { return p.call(q, nil) }
			}
			b := again(q)
			if b.ends(Ended, 7); b.out.String() != "all of it" || p.ran() != 1 {
				t.Errorf("%q, and it ran %d times", b.out.String(), p.ran())
			}
			// That end is one that the record has said, so it holds without the drive.
			until(t, "the end to be written down", func() bool { return len(Placed(options(p.base, p.s), p.root("d"))) == 0 })
			p.pull("d")
			for _, start := range []func(Request) *caller{p.back, p.ask} {
				if x := start(q).ends(Lost, 7); !x.Past {
					t.Errorf("%+v", x)
				}
			}
		})
		t.Run("at work, "+word, func(t *testing.T) {
			t.Parallel()
			start := start // the test before runs beside this one
			if word == "a late dmc run" {
				start = func(p *place, q Request) *caller { return p.call(q, nil) }
			}
			p := newPlace(t, nil)
			// Windows gives no other name to a folder in which somebody works, but to what leads there.
			if err := os.MkdirAll(p.path(filepath.Join("real", "jobs")), 0o700); err != nil {
				t.Fatal(err)
			}
			link(t, p.path("disk-d"), p.path("real"))
			p.drives(d)
			q := newRequest(p.do("tick", p.path("ticks")))
			c := p.call(q, nil)
			until(t, "the command", func() bool { return p.dots("ticks") > 0 })
			c.Leave()
			<-c.end
			swapped(p, func() {
				if x := start(p, q).ends(Refused, 0); x.Code != 69 || x.Never || !strings.HasPrefix(x.Why, q.Job+" still works, but the drive d does not have") {
					t.Errorf("%+v", x)
				}
			})
			if all := p.list(q); len(all) != 1 || all[0].State != running || all[0].Over() {
				t.Errorf("%+v", all)
			}
			if x := <-p.ask(q).end; x.What != Ended {
				t.Errorf("%+v", x)
			}
			b := p.back(q)
			if x := <-b.end; x.What != Ended || b.out.String() == "" || strings.Count(p.read("ticks"), "pid") != 1 {
				t.Errorf("%+v, %q", x, b.out.String())
			}
		})
	}
}

// The drive in its place has a record with this name from another command: nothing of that is shown, changed or removed.
func TestRecordOfAnotherCommand(t *testing.T) {
	t.Parallel()
	for word, start := range map[string]func(*place, Request) *caller{"attach": (*place).back, "stop": (*place).ask} {
		for _, state := range []string{Ended, claimed, wasTaken} {
			p := newPlace(t, nil)
			p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
			q := newRequest(p.do("gate", p.path("ran"), p.path("go")))
			p.endsAlone("d", q, p.call(q, nil))
			dir := p.on("d", q)
			own, err := readRecord(dir)
			if err != nil {
				t.Fatal(err)
			}
			other := own
			if other.Key, other.State = "of another", state; state == claimed {
				other.End = nil
			}
			if err := other.write(dir); err != nil {
				t.Fatal(err)
			}
			before := p.read(filepath.Join("disk-d", "jobs", ".dmc", q.String(), fileJob))
			s := start(p, q)
			x := s.ends(Refused, 0)
			if x.Code != 69 || x.Never || !strings.Contains(x.Why, " has its place on the drive d, and what stands there under its name is another command") || s.out.String() != "" {
				t.Errorf("%s, %s: %+v, %q", word, state, x, s.out.String())
			}
			if all := p.list(q); len(all) != 1 || all[0].State != Away || all[0].End != nil || all[0].Held {
				t.Errorf("%s, %s: %+v", word, state, all)
			}
			if now := p.read(filepath.Join("disk-d", "jobs", ".dmc", q.String(), fileJob)); now != before {
				t.Errorf("%s, %s: it was changed to %s", word, state, now)
			}
			if b, err := os.ReadFile(filepath.Join(dir, fileOut)); err != nil || string(b) != "all of it" {
				t.Errorf("%s, %s: %q, %v", word, state, b, err)
			}
			if err := own.write(dir); err != nil {
				t.Fatal(err)
			}
			b := p.back(q)
			if b.ends(Ended, 7); b.out.String() != "all of it" {
				t.Errorf("%s, %s: %q", word, state, b.out.String())
			}
		}
	}
}

// What is known of an end is not replaced by what somebody could not find.
func TestOverOnlyGetsBetter(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
	o, q := options(p.base, p.s), newRequest(nil)
	q.Want = wantRun
	at, fresh, _, err := o.place(q)
	if err != nil || !fresh {
		t.Fatal(fresh, err)
	}
	on := o.on(conf.Drive(*at.Drive))
	read := func() (w where) {
		t.Helper()
		w, err := readWhere(filepath.Join(o.seat(q.Name), whereFile("")))
		if err != nil || w.End == nil {
			t.Fatal(w, err)
		}
		return w
	}
	lost, ended := State{What: Lost, Why: "it is not here"}, State{What: Lost, Past: true, Exit: 7}
	if s := o.loses(at, lost); s != lost {
		t.Errorf("%+v", s)
	}
	if w := read(); w.Sure || w.End.Why != lost.Why {
		t.Errorf("%+v", w)
	}
	if all := Placed(o, p.root("d")); len(all) != 1 { // so nobody says that nothing of it is on that drive
		t.Errorf("%+v", all)
	}
	on.over(q.Name, q.Key, ended)
	if s := o.loses(at, lost); s != ended {
		t.Errorf("%+v", s)
	}
	on.over(q.Name, q.Key, lost)
	if w := read(); !w.Sure || w.End.Exit != 7 {
		t.Errorf("%+v", w)
	}
}

// Between the look at the record and that at the output somebody else fetches both, or the drive goes. Then nobody hears of an end without
// output: the answer to that would remove what is there.
func TestAnEndGoesWithItsOutput(t *testing.T) {
	root := t.TempDir()
	o := Options{base: root, Times: DefaultTimes()}
	text := func(state, key string) string {
		return `{"hold":1,"project":"demo","job":"j1","key":"` + key + `","state":"` + state + `","end":{"what":"ended","exit":7}}`
	}
	dir := written(t, root, "demo-j1", text(Ended, "k"))
	r, err := readRecord(dir)
	if err != nil {
		t.Fatal(err)
	}
	if h := o.fromDisk(dir, r); h == nil || h.out[0].size != 0 { // it could not even be started
		t.Errorf("%+v", h)
	}
	if err := os.WriteFile(filepath.Join(dir, fileOut), []byte("all of it"), 0o600); err != nil {
		t.Fatal(err)
	}
	if h := o.fromDisk(dir, r); h == nil || h.out[0].size != 9 {
		t.Errorf("%+v", h)
	}
	os.Remove(filepath.Join(dir, fileOut))
	for _, now := range []string{text(wasTaken, "k"), text(Ended, "another"), ""} {
		if written(t, root, "demo-j1", now); now == "" {
			os.RemoveAll(dir)
		}
		if h := o.fromDisk(dir, r); h != nil {
			t.Errorf("%q: %+v", now, h.st)
		}
	}
}
