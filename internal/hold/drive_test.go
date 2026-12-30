package hold

import (
	"encoding/json"
	"errors"
	"fmt"
	mathrand "math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
)

// disk is a drive of a test: a folder, and what a look at it is to find.
type disk struct {
	Name       string
	Kind       string
	Size, Free int64 // GiB
	Gone       string
	Out        bool // it is not in the list of agent.toml
	Slow       bool // a look at all of them takes a second
	Back       bool // it was pulled out, and comes back with the second look at it alone
}

// looking reads drives.json at each look, so that a test can fill or take away a drive in the middle.
func looking(base string) func([]conf.Drive) []Seen {
	if _, err := os.Stat(filepath.Join(base, "drives.json")); err != nil {
		return nil
	}
	var alone atomic.Int32
	return func(list []conf.Drive) (all []Seen) {
		var disks []disk
		for range 50 { // the test may be writing it
			b, _ := os.ReadFile(filepath.Join(base, "drives.json"))
			if json.Unmarshal(b, &disks) == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		for _, d := range list {
			s := Seen{Drive: d, Gone: "nobody knows it"}
			for _, k := range disks {
				if k.Name == d.Name {
					if k.Slow && len(list) > 1 {
						time.Sleep(time.Second)
					}
					if k.Back && len(list) == 1 && alone.Add(1) == 2 { // a Sweep looks at all of them
						os.Rename(filepath.Join(base, "pulled-"+k.Name), filepath.Join(base, "disk-"+k.Name))
					}
					if k.Back && alone.Load() > 1 {
						k.Gone = ""
					}
					s.Kind, s.Size, s.Free, s.Gone = k.Kind, k.Size<<30, k.Free<<30, k.Gone
				}
			}
			if _, err := os.Stat(d.Folder); err != nil && s.Gone == "" {
				s.Gone = "the folder is not there"
			}
			all = append(all, s)
		}
		return all
	}
}

func (p *place) root(name string) string { return p.path(filepath.Join("disk-"+name, "jobs")) }

func (p *place) on(name string, q Request) string {
	return filepath.Join(p.root(name), ".dmc", q.String())
}

// drives gives this computer its drives, and makes their folders the first time.
func (p *place) drives(disks ...disk) {
	p.t.Helper()
	own := &conf.OwnAgent{}
	for _, d := range disks {
		if _, err := os.Stat(p.path("disk-" + d.Name)); err != nil && d.Gone == "" {
			if err := os.MkdirAll(p.root(d.Name), 0o700); err != nil {
				p.t.Fatal(err)
			}
		}
		if !d.Out {
			own.Drives = append(own.Drives, conf.Drive{Name: d.Name, Folder: p.root(d.Name)})
		}
	}
	b, _ := json.Marshal(disks)
	p.file("drives.json", string(b))
	if err := own.Save(p.path("agent.toml")); err != nil {
		p.t.Fatal(err)
	}
}

// pull takes a drive out, and plug puts it back.
func (p *place) pull(name string) { p.move("disk-"+name, "pulled-"+name) }
func (p *place) plug(name string) { p.move("pulled-"+name, "disk-"+name) }

func (p *place) move(from, to string) {
	p.t.Helper()
	var err error
	for range 100 { // Windows waits for the last program with something open there
		if err = os.Rename(p.path(from), p.path(to)); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	p.t.Fatal(err)
}

// placed names the drives on which there is a record of a command, or its folder of the project.
func (p *place) placed(q Request) (names []string) {
	found, _ := filepath.Glob(p.path(filepath.Join("disk-*", "jobs", ".dmc", q.String())))
	for _, f := range found {
		rel, _ := filepath.Rel(p.base, f)
		names = append(names, strings.TrimPrefix(strings.Split(rel, string(filepath.Separator))[0], "disk-"))
	}
	return names
}

func (p *place) ran() int { return strings.Count(p.read("ran"), "ran") }

func TestDriveChoice(t *testing.T) {
	t.Parallel()
	gone := "nothing is mounted there"
	three := []disk{{Name: "d", Kind: "nvme", Size: 900, Free: 60}, {Name: "e", Kind: "ssd", Size: 400, Free: 200}, {Name: "f", Kind: "hdd", Size: 4000, Free: 3000}}
	with := func(i int, change func(*disk)) []disk {
		all := slices.Clone(three)
		change(&all[i])
		return all
	}
	for _, x := range []struct {
		what  string
		disks []disk
		drive string
		disk  int64
		want  string   // the drive, or nothing
		says  []string // when nothing is right
	}{
		{"nothing is asked for", three, "", 0, "d", nil},
		{"a name", three, "e", 0, "e", nil},
		{"a kind", three, "hdd", 0, "f", nil},
		{"nvme is an ssd", three, "ssd", 0, "d", nil},
		{"an ssd is no nvme", with(0, func(d *disk) { d.Kind = "hdd" }), "nvme", 0, "", []string{"d: it is hdd, and nvme was asked for", "e: it is ssd, and nvme was asked for"}},
		{"room on the first", three, "", 50, "d", nil},
		{"with the part that stays free the first is too small", three, "", 51, "e", nil},
		{"only the last has room", three, "", 1000, "f", nil},
		{"no ssd has room", three, "ssd", 300, "", []string{"d: 60 GiB free, and 310 needed: 300 for the command, and 10 that have to stay free", "e: 200 GiB free", "f: it is hdd, and ssd was asked for"}},
		{"the named one has no room", three, "d", 55, "", []string{"\n  d: 60 GiB free, and 65 needed"}},
		{"the first is away", with(0, func(d *disk) { d.Gone = gone }), "", 0, "e", nil},
		{"the named one is away", with(0, func(d *disk) { d.Gone = gone }), "d", 0, "", []string{"\n  d: it is not there: " + gone}},
		{"the first is under what stays free", with(0, func(d *disk) { d.Free = 9 }), "", 0, "e", nil},
		{"the named one is under it", with(0, func(d *disk) { d.Free = 9 }), "d", 0, "", []string{"d: 9 GiB free, and 10 have to stay free"}},
		{"a name that has left the list", three[1:], "d", 0, "", []string{"e: it is not d", "f: it is not d"}},
		{"a name goes before a kind of later", with(1, func(d *disk) { d.Name = "tape" }), "tape", 0, "tape", nil},
		{"a kind that nobody knows", with(2, func(d *disk) { d.Kind = "" }), "hdd", 0, "", []string{"f: nobody knows of which kind it is, and hdd was asked for"}},
	} {
		p := newPlace(t, nil)
		p.drives(x.disks...)
		q := newRequest(nil)
		q.Want, q.Drive, q.Disk, q.Spare = wantRun, x.drive, x.disk<<30, 10<<30
		at, fresh, end, err := options(p.base, p.s).place(q)
		if err != nil {
			t.Errorf("%s: %v", x.what, err)
			continue
		}
		if x.want != "" {
			if end != nil || !fresh || at.Drive.Name != x.want || strings.Join(p.placed(q), " ") != x.want {
				t.Errorf("%s: %+v, %+v, records on %v; want %s", x.what, at.Drive, end, p.placed(q), x.want)
			}
			continue
		}
		if end == nil || end.What != Refused || !end.Never || end.Code != 4 || len(p.placed(q)) > 0 {
			t.Errorf("%s: %+v, %+v, records on %v", x.what, at.Drive, end, p.placed(q))
			continue
		}
		for _, s := range x.says {
			if !strings.Contains(end.Why, s) {
				t.Errorf("%s: %s\nis missing in\n%s", x.what, s, end.Why)
			}
		}
		if strings.Contains(end.Why, "%!") || slices.ContainsFunc(x.disks, func(d disk) bool { return d.Name == x.drive }) && strings.Count(end.Why, "\n") != 2 {
			t.Errorf("%s: %s", x.what, end.Why)
		}
	}
}

// Where the command is, what it is told, and what is left when it has ended.
func TestDriveOfACommand(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 5}, disk{Name: "e", Kind: "ssd", Size: 100, Free: 50})
	work := filepath.Join(p.root("e"), "test")
	for name, want := range map[string]string{"DMC_DIR": work, "DMC_DRIVE": "e", "DMC_JOB": "yes"} {
		q := newRequest(p.do("env", name))
		q.Disk, q.Env = 20<<30, []string{"DMC_JOB=yes"}
		c := p.call(q, nil)
		c.ends(Ended, 0)
		lines := strings.Split(strings.TrimSpace(c.out.String()), "\n")
		if len(lines) != 2 || !sameFile(strings.TrimSpace(lines[0]), work) || strings.TrimSpace(lines[1]) != want {
			t.Errorf("%s: %q, want %s", name, lines, want)
		}
	}
	for _, name := range []string{"TEMP", "TMP", "TMPDIR"} {
		q := newRequest(p.do("litter", name))
		q.Drive = "e"
		c := p.call(q, nil)
		c.ends(Ended, 0)
		if want := filepath.Join(p.on("e", q), folderTemp); c.out.String() != want {
			t.Errorf("%s: %q, want %s", name, c.out.String(), want)
		}
		until(t, "the temporary files to go", func() bool { return !p.temp("e", q) })
	}
	// The files of the project are its own.
	if err := os.WriteFile(filepath.Join(work, "result"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	q := newRequest(p.do("exit", "0"))
	q.Drive = "e"
	p.call(q, nil).ends(Ended, 0)
	if _, err := os.Stat(filepath.Join(work, "result")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(p.path(conf.JobsFolder)); err == nil {
		t.Error("there are drives, and still a folder was made in the home folder")
	}
}

func (p *place) stateOn(name string, q Request) string {
	r, _ := readRecord(p.on(name, q))
	return r.State
}

func (p *place) temp(name string, q Request) bool {
	_, err := os.Lstat(filepath.Join(p.on(name, q), folderTemp))
	return err == nil
}

// Whoever asks again after nothing was right hears the same, also when there is room by then: the first answer has given the seat back.
func TestDriveNothingRight(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 5})
	q := newRequest(p.do("exit", "0", p.path("ran")))
	q.Disk = 20 << 30
	e := p.call(q, nil).ends(Refused, 0)
	if e.Code != 4 || !e.Never || e.Started {
		t.Errorf("%+v", e)
	}
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 90})
	q.Want, q.Again = wantRun, true
	if s := hears(t, p.talk(q)); s != e.State {
		t.Errorf("%+v\nwas\n%+v", s, e.State)
	}
	if p.ran() != 0 || len(p.placed(q)) != 0 {
		t.Error("it ran, or it is on ", p.placed(q))
	}
}

// A later command of the seat takes the drive of the first one, unless it asks for another.
func TestDriveOfASeat(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	d, e := disk{Name: "d", Kind: "ssd", Size: 100, Free: 50}, disk{Name: "e", Kind: "hdd", Size: 900, Free: 500}
	p.drives(d, e)
	seat := newRequest(nil)
	step := func(name, drive string, size int64) *caller {
		q := seat
		q.Step, q.Args, q.Drive, q.Disk = name, p.do("env", "DMC_DRIVE"), drive, size<<30
		return p.call(q, nil)
	}
	on := func(c *caller, want string) {
		t.Helper()
		c.ends(Ended, 0)
		if got := strings.TrimSpace(c.out.String()[strings.Index(c.out.String(), "\n"):]); got != want {
			t.Errorf("it is on %s, want %s", got, want)
		}
	}
	if x := step("s0", "", 1000).ends(Refused, 0); x.Code != 4 {
		t.Errorf("%+v", x)
	}
	on(step("s1", "hdd", 0), "e") // what found no drive before does not count
	on(step("s2", "", 0), "e")
	on(step("s3", "d", 0), "d")
	on(step("s4", "", 0), "e")
	if x := step("s5", "", 600).ends(Refused, 0); x.Code != 4 || !strings.Contains(x.Why, "before this one have worked on this drive") || strings.Contains(x.Why, "  d:") {
		t.Errorf("%+v", x)
	}
	e.Out = true
	p.drives(d, e)
	on(step("s6", "", 0), "e")
	e.Gone = "it was pulled out"
	p.drives(d, e)
	if x := step("s7", "", 0).ends(Refused, 0); x.Code != 4 || !strings.Contains(x.Why, "e: it is not there: it was pulled out") {
		t.Errorf("%+v", x)
	}
	// Another seat is free to choose.
	q := newRequest(p.do("env", "DMC_DRIVE"))
	on(p.call(q, nil), "d")

	// A command that got a drive and was refused before it could start has left nothing there.
	seat = newRequest(p.do("env", "DMC_DRIVE"))
	seat.Spare = 10 << 30
	q = seat
	q.Step, q.Want = "s1", wantRun
	e.Out, e.Gone = false, ""
	p.drives(d, e)
	if at, _, _, err := options(p.base, p.s).place(q); err != nil || at.Drive == nil || at.Drive.Name != "d" {
		t.Fatal(at, err)
	}
	d.Free = 1
	p.drives(d, e)
	if x := p.call(q, nil).ends(Refused, 0); x.Code != 4 {
		t.Errorf("%+v", x)
	}
	on(step("s2", "", 0), "e")
}

// A disk that sleeps does not answer the first look. The command goes to it all the same.
func TestDriveAsleep(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50}, disk{Name: "e", Kind: "ssd", Size: 100, Free: 50})
	for _, drive := range []string{"", "d", "ssd"} {
		o, looks := options(p.base, p.s), 0
		look := o.Look
		o.Look = func(list []conf.Drive) []Seen {
			all := look(list)
			if looks++; looks == 1 {
				all[0].Gone, all[0].Kind = "it does not answer", ""
			}
			return all
		}
		q := newRequest2(wantRun)
		q.Drive = drive
		if at, fresh, end, err := o.place(q); err != nil || end != nil || !fresh || at.Drive.Name != "d" || looks != 2 {
			t.Errorf("%q: %+v, %+v, %v after %d looks", drive, at.Drive, end, err, looks)
		}
	}
}

// The connection is cut at each moment between the choice and the start, and then the drives have changed. The command starts once, where it
// was going to, or nowhere.
func TestDriveCut(t *testing.T) {
	t.Parallel()
	d, e := disk{Name: "d", Kind: "ssd", Size: 100, Free: 50}, disk{Name: "e", Kind: "ssd", Size: 100, Free: 50}
	full, away := d, d
	full.Free, away.Gone = 1, "it was pulled out"
	moments := map[string]func(*place, Options, Request){
		"nothing yet": func(*place, Options, Request) {},
		"the folder of the seat": func(p *place, o Options, q Request) {
			if err := errors.Join(private(o.seats()), private(o.seat(q.Name))); err != nil {
				t.Error(err)
			}
		},
		"half of a record": func(p *place, o Options, q Request) {
			if err := errors.Join(private(filepath.Join(p.root("d"), ".dmc")), private(filepath.Join(p.root("d"), ".dmc", ".new-x"))); err != nil {
				t.Error(err)
			}
		},
		"a record that nothing leads to": func(p *place, o Options, q Request) {
			if err := o.on(conf.Drive{Name: "d", Folder: p.root("d")}).claim(q); err != nil {
				t.Error(err)
			}
		},
		"half of what leads there": func(p *place, o Options, q Request) {
			_, _, _, err := o.place(q)
			path := filepath.Join(o.seat(q.Name), whereFile(""))
			if err := errors.Join(err, os.Rename(path, path+".tmp")); err != nil {
				t.Error(err)
			}
		},
		"before the holder": func(p *place, o Options, q Request) {
			if _, _, _, err := o.place(q); err != nil {
				t.Error(err)
			}
		},
		"a holder that nobody has asked": func(p *place, o Options, q Request) {
			_, _, _, err := o.place(q)
			args := p.do("hold", p.on("d", q))
			c := fromOutside(args)
			if err := errors.Join(err, c.Start()); err != nil {
				t.Error(err)
			}
			until(t, "the holder", func() bool { return isHeld(p.on("d", q)) })
			c.Process.Kill()
			c.Wait()
		},
		"a holder with its temporary folder": func(p *place, o Options, q Request) {
			_, _, _, err := o.place(q)
			if _, bad := makeTemp(p.on("d", q), q.Key); err != nil || bad != nil {
				t.Error(err, bad)
			}
		},
	}
	placed := []string{"before the holder", "a holder that nobody has asked", "a holder with its temporary folder"}
	left := append([]string{"a record that nothing leads to", "half of what leads there"}, placed...)
	for name, cut := range moments {
		for what, now := range map[string]disk{"as before": d, "full": full, "away": away} {
			t.Run(name+", "+what, func(t *testing.T) {
				t.Parallel()
				p := newPlace(t, func(s *setup) { s.Times.First = 3 * time.Second })
				p.drives(d, e)
				q := newRequest(p.do("exit", "7", p.path("ran")))
				q.Want, q.Spare = wantRun, 10<<30
				cut(p, options(p.base, p.s), q)
				if now.Gone != "" {
					p.pull("d")
				}
				p.drives(now, e)
				q.Again = true
				at, s := "", hears(t, p.talk(q))
				if s.What == running {
					s = State{}
					until(t, "the end", func() bool { return p.ran() > 0 })
				}
				switch {
				case what == "away" && slices.Contains(placed, name):
					// Nobody can tell from here whether it has run on that drive. It comes back, and only then it starts.
					if s.What != Refused || s.Never || s.Code != 69 || !strings.Contains(s.Why, "drive d, and that is not there: it was pulled out") {
						t.Errorf("%+v", s)
					}
					if p.ran() != 0 {
						t.Error("it ran on another drive")
					}
					p.plug("d")
					p.drives(d, e)
					hears(t, p.talk(q))
					at = "d"
				case what == "full" && slices.Contains(left, name):
					if s.What != Refused || !s.Never || s.Code != 4 || !strings.Contains(s.Why, "d: 1 GiB free") {
						t.Errorf("%+v", s)
					}
				case what == "as before":
					at = "d"
				default:
					at = "e"
				}
				if at != "" {
					until(t, "the command", func() bool { return p.ran() > 0 })
					if _, err := os.Stat(filepath.Join(p.root(at), "test")); err != nil {
						t.Errorf("it did not run on %s: %v", at, err)
					}
				}
				// The same request is still on its way, and comes twice more, with all drives right.
				if _, err := os.Stat(p.path("pulled-d")); err == nil {
					p.plug("d")
				}
				p.drives(d, e)
				for range 2 {
					hears(t, p.talk(q))
				}
				if n := p.ran(); n > 1 || (n == 1) != (at != "") {
					t.Errorf("it ran %d times, want it on %q", n, at)
				}
			})
		}
	}
}

// The same with a dmc-agent job that dies at any moment, while the room on the drives changes.
func TestDriveCutAnywhere(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	a, b := disk{Name: "d", Kind: "ssd", Size: 100, Free: 50}, disk{Name: "e", Kind: "ssd", Size: 100, Free: 50}
	for i := range 25 {
		os.Remove(p.path("ran"))
		a.Free, b.Free = 50, 50
		p.drives(a, b)
		q := newRequest(p.do("exit", "7", p.path("ran")))
		q.Spare = 10 << 30
		c := p.call(q, nil)
		for range 3 {
			n := p.count()
			until(t, "a connection", func() bool { return p.last() != nil })
			time.Sleep(time.Duration(mathrand.IntN(60)) * time.Millisecond)
			p.last().kill()
			a.Free, b.Free = int64(mathrand.IntN(2))*50, 50
			p.drives(a, b)
			until(t, "the next one, or the end", func() bool { return p.count() > n || len(c.end) > 0 })
		}
		end := c.Wait()
		if n := p.ran(); n > 1 || end.What == Refused && n != 0 || end.What == Ended && n != 1 {
			t.Fatalf("%d: it ran %d times: %+v\nrecords on %v\n%s", i, n, end, p.placed(q), c.notes.String())
		}
	}
}

// Two starts with one name ask for different drives. One of them runs, and only one drive has it.
func TestDriveTwoAtOnce(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50}, disk{Name: "e", Kind: "hdd", Size: 100, Free: 50})
	for i := range 10 {
		os.Remove(p.path("ran"))
		one := newRequest(p.do("exit", "7", p.path("ran")))
		one.Drive = "d"
		two := one
		two.Drive = "e"
		if i%2 == 0 {
			two.Key = "another"
		}
		calls := []*caller{p.call(one, nil), p.call(two, nil)}
		for _, c := range calls {
			if e := c.Wait(); e.What != Ended && e.What != Lost && (e.What != Refused || e.Code != 5 || i%2 != 0) {
				t.Errorf("%+v", e)
			}
		}
		if p.ran() != 1 || len(p.placed(one)) != 1 {
			t.Errorf("it ran %d times, and is on %v", p.ran(), p.placed(one))
		}
	}
}

// Another drive stands where the one of the command was. What was written down on the first one is not here, so it may have run.
func TestDriveReplaced(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	d := disk{Name: "d", Kind: "ssd", Size: 100, Free: 50}
	p.drives(d)
	q := newRequest(p.do("exit", "7", p.path("ran")))
	p.call(q, nil).ends(Ended, 7)
	forgetEnd(t, options(p.base, p.s), q)
	p.pull("d")
	p.drives(d)
	q.Want, q.Again = wantRun, true
	for range 2 {
		if s := hears(t, p.talk(q)); s.What != Lost || !strings.Contains(s.Why, "the drive d does not have") {
			t.Errorf("%+v", s)
		}
	}
	if p.ran() != 1 {
		t.Errorf("it ran %d times", p.ran())
	}
	// Without its folder the drive is not there, and nobody makes that anew.
	if err := os.RemoveAll(p.root("d")); err != nil {
		t.Fatal(err)
	}
	q = newRequest(p.do("exit", "7", p.path("ran")))
	if e := p.call(q, nil).ends(Refused, 0); e.Code != 4 {
		t.Errorf("%+v", e)
	}
	if _, err := os.Stat(p.root("d")); err == nil {
		t.Error("the folder was made")
	}
}

// endsAlone lets a command to which nobody is connected any more go through its gate, and waits until its holder has gone too.
func (p *place) endsAlone(drive string, q Request, c *caller) {
	p.t.Helper()
	until(p.t, "the command", func() bool { return p.ran() > 0 })
	c.Leave()
	p.file("go", "")
	until(p.t, "the end", func() bool { return p.stateOn(drive, q) == Ended && !isHeld(p.on(drive, q)) })
}

// The end of a command that ended alone is known here too when it was fetched, for when the drive is away.
func TestDriveFetchedLater(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
	q := newRequest(p.do("gate", p.path("ran"), p.path("go")))
	p.endsAlone("d", q, p.call(q, nil))
	placed := func() []Name { return Placed(options(p.base, p.s), p.root("d")) }
	if all := placed(); len(all) != 1 {
		t.Errorf("before: %+v", all)
	}
	c := p.call(q, nil)
	c.ends(Ended, 7)
	if c.out.String() != "all of it" {
		t.Errorf("%q", c.out.String())
	}
	until(t, "the end to be written down", func() bool { return len(placed()) == 0 })
}

// The drive comes back between two looks at it. What was written down there counts, not that it was away a moment ago.
func TestDriveComesBack(t *testing.T) {
	t.Parallel()
	d, e := disk{Name: "d", Kind: "ssd", Size: 100, Free: 50}, disk{Name: "e", Kind: "ssd", Size: 100, Free: 50}
	start := func(t *testing.T, word string) (*place, Request, *caller) {
		p := newPlace(t, nil)
		// Windows gives no other name to a folder in which somebody works, but to what leads there.
		if err := os.MkdirAll(p.path(filepath.Join("real", "jobs")), 0o700); err != nil {
			t.Fatal(err)
		}
		link(t, p.path("disk-d"), p.path("real"))
		p.drives(d, e)
		q := newRequest(p.do(word, p.path("ran"), p.path("go")))
		return p, q, p.call(q, nil)
	}
	back := func(p *place) {
		p.pull("d")
		gone := d
		gone.Gone, gone.Back = "it was pulled out", true
		p.drives(gone, e)
	}
	t.Run("ended", func(t *testing.T) {
		t.Parallel()
		p, q, c := start(t, "gate")
		p.endsAlone("d", q, c)
		back(p)
		c = p.call(q, nil)
		c.ends(Ended, 7)
		if c.out.String() != "all of it" {
			t.Errorf("%q", c.out.String())
		}
	})
	t.Run("running", func(t *testing.T) {
		t.Parallel()
		p, q, c := start(t, "tick")
		until(t, "the command", func() bool { return p.dots("ran") > 0 })
		c.Leave()
		back(p)
		c = p.call(q, nil)
		until(t, "its output", func() bool { return c.out.String() != "" || len(c.end) > 0 })
		c.Stop()
		c.Stop()
		if x := <-c.end; x.What != Ended || strings.Count(p.read("ran"), "pid") != 1 {
			t.Errorf("%+v", x)
		}
	})
}

// forgetEnd is a holder that has died before it could write down here how the command has ended.
func forgetEnd(t *testing.T, o Options, q Request) {
	t.Helper()
	path := filepath.Join(o.seat(q.Name), whereFile(q.Step))
	var w where
	until(t, "the end of the command", func() (yes bool) { w, _ = readWhere(path); return w.End != nil })
	w.End = nil
	if err := save(filepath.Dir(path), filepath.Base(path), w); err != nil {
		t.Fatal(err)
	}
}

// The drive goes in the middle of a job. The holder is on it, so here it is only its agent that does not find it any more.
func TestDriveAway(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	d := disk{Name: "d", Kind: "ssd", Size: 100, Free: 50}
	e := disk{Name: "e", Kind: "ssd", Size: 100, Free: 50}
	p.drives(d, e)
	q := newRequest(p.do("tick", p.path("ticks")))
	c := p.call(q, nil)
	c.explains(func() string { return p.fares(q, p.on("d", q), "ticks", c) })
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	// It is out of the list, and full: neither stops the command or keeps anybody from it.
	d.Out, d.Free = true, 0
	p.drives(d, e)
	p.last().kill()
	until(t, "the line", func() bool { return strings.Contains(c.notes.String(), "the line is up again") })
	n := p.dots("ticks")
	until(t, "more", func() bool { return p.dots("ticks") > n })
	until(t, "the record of it", func() bool {
		all, err := At(p.root("d"))
		return err == nil && len(all) == 1 && all[0] == Held{Name: q.Name, Machine: "win-2"}
	})
	if all, err := At(p.root("e")); err != nil || len(all) != 0 {
		t.Errorf("%+v, %v", all, err)
	}
	if all := Placed(options(p.base, p.s), p.root("d")); len(all) != 1 || all[0] != q.Name {
		t.Errorf("%+v", all)
	}
	c.Stop()
	c.Stop()
	<-c.end
	until(t, "the end", func() bool { return len(Placed(options(p.base, p.s), p.root("d"))) == 0 })
	if all, _ := At(p.root("d")); len(all) != 0 {
		t.Errorf("%+v", all)
	}
	if strings.Count(p.read("ticks"), "pid") != 1 {
		t.Error("it was started again")
	}
}

// attach, stop and the list find a command on the drive that it has, also when that has left the list. While it is away they say that, and
// not that the command is unknown or over; and they never put anything anywhere.
func TestAttachOnADrive(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	d, e := disk{Name: "d", Kind: "ssd", Size: 100, Free: 50}, disk{Name: "e", Kind: "ssd", Size: 100, Free: 50}
	list := func(job string) []Found {
		t.Helper()
		return p.begin(List, Asked{Request: Request{Name: Name{Job: job}}, Dial: p.dial}).ends(Listed, 0).Found
	}
	p.drives(d, e)
	q := newRequest(p.do("gate", p.path("ran"), p.path("go")))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.ran() > 0 })
	c.Leave()
	<-c.end
	d.Out, d.Free = true, 0
	p.drives(d, e)
	if all := list(q.Job); len(all) != 1 || all[0].Name != q.Name || all[0].State != running || all[0].Wrong != "" {
		t.Errorf("%+v", all)
	}
	until(t, "the times of the one at work there", func() bool {
		at, _ := At(p.root("d"))
		return len(at) == 1 && !at[0].Cut.IsZero() && at[0].Suspends.After(at[0].Cut) && at[0].Suspended.IsZero() && at[0].Ends.IsZero()
	})
	b := p.back(q)
	p.file("go", "")
	if b.ends(Ended, 7); b.out.String() != "all of it" {
		t.Errorf("%q", b.out.String())
	}
	until(t, "the end to be written down", func() bool { return len(Placed(options(p.base, p.s), p.root("d"))) == 0 })

	// One that has ended alone, and then its drive goes.
	d.Out, d.Free = false, 60
	p.drives(d, e)
	os.Remove(p.path("go"))
	os.Remove(p.path("ran"))
	q = newRequest(p.do("gate", p.path("ran"), p.path("go")))
	p.endsAlone("d", q, p.call(q, nil))
	p.pull("d")
	for _, out := range []bool{false, true} {
		d.Gone, d.Out = "it was pulled out", out
		p.drives(d, e)
		if all := list(q.Job); len(all) != 1 || all[0].State != Away || all[0].Over() || all[0].Wrong != "" || all[0].Made.IsZero() {
			t.Errorf("out of the list %v: %+v", out, all)
		}
		for word, start := range map[string]func(Request) *caller{"attach": p.back, "stop": p.ask} {
			x := start(q).ends(Refused, 0)
			if want := q.Job + " has its place on the drive d, and that is not there: "; x.Code != 69 || x.Never || !strings.HasPrefix(x.Words(q.Job), want) {
				t.Errorf("%s: %q, %+v", word, x.Words(q.Job), x)
			}
		}
	}
	// The other ones do not stop at that.
	r := newRequest(p.do("tick", p.path("ticks")))
	r.Job = q.Job
	r.Step = "s1"
	r.Drive = "e"
	c = p.call(r, nil)
	until(t, "the command on the other drive", func() bool { return p.dots("ticks") > 0 })
	all := list(q.Job)
	if len(all) != 2 || all[0].State != Away || all[1].State != running || !all[1].Held {
		t.Errorf("%+v", all)
	}
	a := Asked{Request: Request{Name: Name{Job: q.Job}}, Dial: p.dial, Times: p.s.Times, Note: func(string) {}}
	if ends := StopAll(a, all, p.s.Times.StopTime()); len(ends) != 2 || ends[0].Code != 69 || ends[1].What != Ended {
		t.Errorf("%+v", ends)
	}
	if x := <-c.end; x.What != Ended {
		t.Errorf("%+v", x)
	}

	p.plug("d")
	d.Gone = ""
	p.drives(d, e) // it is back, and not in the list
	b = p.back(q)
	if b.ends(Ended, 7); b.out.String() != "all of it" || p.ran() != 1 {
		t.Errorf("%q, and it ran %d times", b.out.String(), p.ran())
	}
	// Its end is known here from now on.
	p.pull("d")
	d.Gone = "it was pulled out"
	p.drives(d, e)
	until(t, "the end to be known", func() bool { return len(Placed(options(p.base, p.s), p.root("d"))) == 0 })
	if all := list(q.Job); len(all) != 2 || !all[0].Taken() || all[0].End.Exit != 7 {
		t.Errorf("%+v", all)
	}
	for _, start := range []func(Request) *caller{p.back, p.ask} {
		if x := start(q).ends(Lost, 7); !x.Past {
			t.Errorf("%+v", x)
		}
	}

	// Of this one nobody knows anything, and that stays so.
	q = newRequest(nil)
	for _, start := range []func(Request) *caller{p.back, p.ask} {
		if x := start(q).ends(Refused, 0); x.Code != 69 || x.Never {
			t.Errorf("%+v", x)
		}
	}
	if _, err := os.Stat(options(p.base, p.s).seat(q.Name)); err == nil || len(p.placed(q)) != 0 || len(list(q.Job)) != 0 {
		t.Errorf("something was made for it: %v, %v", err, p.placed(q))
	}
}

// Its holder was killed while it had its drive for itself. Who asks it to end finds that out, and then it is over here as well. One of which
// the drive has nothing is lost each time that somebody asks, and never for good: the right drive can come back.
func TestStopOneThatIsLost(t *testing.T) {
	t.Parallel()
	for word, start := range map[string]func(*place, Request) *caller{"attach": (*place).back, "stop": (*place).ask} {
		p := newPlace(t, nil)
		p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
		placed := func() int { return len(Placed(options(p.base, p.s), p.root("d"))) }
		q := newRequest(p.do("tick", p.path("ticks")))
		c := p.call(q, nil)
		until(t, "the command", func() bool { return p.dots("ticks") > 0 })
		c.Leave()
		<-c.end
		h, err := os.FindProcess(p.pid(q))
		if err != nil {
			t.Fatal(err)
		}
		h.Kill()
		if placed() != 1 {
			t.Errorf("%s: it is over before", word)
		}
		start(p, q).ends(Lost, 0)
		if word == "stop" { // its output waits for a dmc attach
			p.back(q).ends(Lost, 0)
		}
		until(t, word+": its end to be written down", func() bool { return placed() == 0 })

		// And one whose record somebody has removed.
		q = newRequest(p.do("exit", "0"))
		q.Want = wantRun
		if _, fresh, _, err := options(p.base, p.s).place(q); err != nil || !fresh {
			t.Fatal(fresh, err)
		}
		if err := os.RemoveAll(p.on("d", q)); err != nil {
			t.Fatal(err)
		}
		if all := p.begin(List, Asked{Request: Request{Name: q.Name}, Dial: p.dial}).ends(Listed, 0).Found; len(all) != 1 || all[0].State != Lost {
			t.Errorf("%s: %+v", word, all)
		}
		if x := start(p, q).ends(Lost, 0); !strings.Contains(x.Why, "the drive d does not have") || placed() != 1 {
			t.Errorf("%s: %+v, %d", word, x, placed())
		}
	}
}

// Somebody has removed what leads to a command. It may still run, so it is named, and nobody says that there is nothing.
func TestListOneThatNothingLeadsTo(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
	q := newRequest(p.do("tick", p.path("ticks")))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	if err := os.Remove(filepath.Join(options(p.base, p.s).seat(q.Name), whereFile(""))); err != nil {
		t.Fatal(err)
	}
	all := p.begin(List, Asked{Request: Request{Name: Name{Job: q.Job}}, Dial: p.dial}).ends(Listed, 0).Found
	if len(all) != 1 || all[0].Name != q.Name || !strings.Contains(all[0].Wrong, p.on("d", q)) {
		t.Errorf("%+v", all)
	}
	c.Stop()
	c.Stop()
	<-c.end
}

// Who looks at the commands gets the folders of all drives, and those that have left the list.
func TestFolders(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	folders := Folders(options(p.base, p.s))
	is := func(what string, get func() []string, want ...string) {
		t.Helper()
		got := get()
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}
	is("no list", folders, p.path(conf.JobsFolder))
	d, e := disk{Name: "d", Kind: "ssd", Size: 100, Free: 50}, disk{Name: "e", Kind: "ssd", Size: 100, Free: 50}
	p.drives(d, e)
	is("a list", folders, p.path(conf.JobsFolder), p.root("d"), p.root("e"))
	is("somebody new", Folders(options(p.base, p.s)), p.root("d"), p.root("e"))
	q := newRequest(nil)
	q.Want, q.Drive = wantRun, "d"
	if _, fresh, _, err := options(p.base, p.s).place(q); err != nil || !fresh {
		t.Fatal(fresh, err)
	}
	d.Out = true
	p.drives(d, e)
	is("one has left it", folders, p.path(conf.JobsFolder), p.root("d"), p.root("e"))
	is("somebody new knows it from the command", Folders(options(p.base, p.s)), p.root("d"), p.root("e"))
	p.file("agent.toml", "[[drive]\n")
	at := time.Now()
	is("a slip in the file", folders, p.path(conf.JobsFolder), p.root("d"), p.root("e"))
	is("somebody new, with the slip", Folders(options(p.base, p.s)), p.root("d"))
	if took := time.Since(at); took > time.Second {
		t.Errorf("it waited %v", took)
	}
}

func TestDriveNoList(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.file("agent.toml", "[[drive]\n")
	q := newRequest(p.do("exit", "0", p.path("ran")))
	if e := p.call(q, nil).ends(Refused, 0); !e.Never || e.Code != 69 || !strings.Contains(e.Why, "nobody can tell which drives") {
		t.Errorf("%+v", e)
	}
	// There are entries, and none can be used. That is not the same as none.
	p.file("agent.toml", "[[drive]]\nname = 'd'\nfolder = 'jobs'\n")
	q = newRequest(p.do("exit", "0", p.path("ran")))
	if e := p.call(q, nil).ends(Refused, 0); e.Code != 4 || !strings.Contains(e.Why, "none of the drives in agent.toml") {
		t.Errorf("%+v", e)
	}
	if _, err := os.Stat(p.path(conf.JobsFolder)); err == nil || p.ran() != 0 {
		t.Error("it went to the home folder")
	}
}

func TestDriveAmong(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50}, disk{Name: "e", Kind: "ssd", Size: 100, Free: 50})
	first := newRequest(p.do("tick", p.path("ticks")))
	c := p.call(first, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	for what, x := range map[string]struct {
		change func(*Request)
		says   bool
	}{
		"another job":        {func(*Request) {}, true},
		"on another drive":   {func(q *Request) { q.Drive = "e" }, false},
		"another project":    {func(q *Request) { q.Project = "shop" }, false},
		"a step of the same": {func(q *Request) { q.Job, q.Step = first.Job, "s1" }, false},
	} {
		// It ends when its output has come: who else works there is said before that. One that has ended before anybody was connected says its end
		// only, and on a slow computer the first connection can be cut.
		os.Remove(p.path("go"))
		q := newRequest(p.do("gate", p.path("ran"), p.path("go")))
		x.change(&q)
		n := p.call(q, nil)
		n.explains(func() string { return what })
		within(t, 40*time.Second, "the output of "+what, func() bool { return n.out.String() != "" })
		p.file("go", "")
		n.ends(Ended, 7)
		want := ""
		if x.says {
			want = fmt.Sprintf("%s of test works in this folder too: %s\n", first.Job, filepath.Join(p.root("d"), "test"))
		}
		if got := n.calm(); got != want {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}
	if c.calm() != "" {
		t.Error(c.notes.String())
	}
	c.Stop()
	c.Stop()
	<-c.end
}

// ---- what is removed ----

// litters puts things into a folder that is about to go, and gives a file elsewhere that a link in it leads to.
func litters(t *testing.T, temp, outside string) (keep string) {
	t.Helper()
	keep = filepath.Join(outside, "keep")
	if err := errors.Join(os.MkdirAll(filepath.Join(temp, "a", "b"), 0o700), os.MkdirAll(outside, 0o700), os.WriteFile(filepath.Join(temp, "a", "b", "c"), nil, 0o400), os.WriteFile(keep, nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	link(t, filepath.Join(temp, "a", "leads"), outside)
	return keep
}

func TestTempGoes(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
	o := options(p.base, p.s)
	d := o.on(conf.Drive{Name: "d", Folder: p.root("d")})
	is := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	made := func() (q Request, dir, temp string) {
		q = newRequest(nil)
		if err := d.claim(q); err != nil {
			t.Fatal(err)
		}
		dir = d.record(q.Name)
		temp, err := makeTemp(dir, q.Key)
		if err != nil {
			t.Fatal(err)
		}
		return q, dir, temp
	}
	state := func(dir, state string, age time.Duration) {
		r, err := readRecord(dir)
		if err != nil {
			t.Fatal(err)
		}
		r.State, r.Since = state, time.Now().Add(-age)
		r.write(dir)
	}

	q, dir, temp := made()
	keep := litters(t, temp, p.path("outside"))
	if runtime.GOOS != "windows" { // as Go leaves its modules
		os.Chmod(filepath.Join(temp, "a", "b"), 0o500)
	}
	if err := clearTemp(dir, "another"); err == nil || !is(temp) {
		t.Error("the folder of another command has gone: ", err)
	}
	if err := clearTemp(dir, q.Key); err != nil || is(temp) || !is(keep) || !is(dir) {
		t.Errorf("%v; the folder is there: %v; what a link in it leads to: %v", err, is(temp), is(keep))
	}

	// A link in its place stays, and so does what it leads to. No command starts with it.
	link(t, temp, p.path("outside"))
	if err := clearTemp(dir, q.Key); err != nil || !is(temp) || !is(keep) {
		t.Errorf("%v; the link: %v; what it leads to: %v", err, is(temp), is(keep))
	}
	if _, err := makeTemp(dir, q.Key); err == nil {
		t.Error("a command would write to where a link leads")
	}
	if err := os.Remove(temp); err != nil || !is(keep) {
		t.Fatal(err)
	}

	// The same for the whole record.
	elsewhere := p.path("elsewhere")
	if err := os.Rename(dir, elsewhere); err != nil {
		t.Fatal(err)
	}
	os.Mkdir(filepath.Join(elsewhere, folderTemp), 0o700)
	link(t, dir, elsewhere)
	if clearTemp(dir, q.Key); !is(filepath.Join(elsewhere, folderTemp)) {
		t.Error("it was removed through a link")
	}
	os.Remove(dir)

	// The same when the holder was killed right before the start. Nothing else has happened there, so the record waits for its time.
	begun := newRequest2(wantRun)
	if _, _, _, err := o.place(begun); err != nil {
		t.Fatal(err)
	}
	begunDir := d.record(begun.Name)
	begunTemp, err := makeTemp(begunDir, begun.Key)
	if err != nil {
		t.Fatal(err)
	}

	// Sweep does it for a holder that was killed, and leaves the one alone that lives. It does so on a drive that has left the list.
	_, dead, deadTemp := made()
	state(dead, running, 0)
	keep = litters(t, deadTemp, p.path("outside-2"))
	_, lives, livesTemp := made()
	state(lives, running, 0)
	free, err := lock(lives)
	if err != nil {
		t.Fatal(err)
	}
	defer free()
	w, _, _, err := o.place(newRequest2(wantRun))
	if err != nil || w.Drive == nil {
		t.Fatal(w, err)
	}
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50, Out: true}, disk{Name: "e", Kind: "ssd", Size: 100, Free: 50})
	Sweep(options(p.base, p.s))
	if is(deadTemp) || !is(dead) || !is(keep) || !is(livesTemp) {
		t.Errorf("of the dead one: %v; its record: %v; what is outside: %v; of the living one: %v", is(deadTemp), is(dead), is(keep), is(livesTemp))
	}
	if is(begunTemp) || !is(begunDir) {
		t.Errorf("of the one before its start: %v; its record: %v", is(begunTemp), is(begunDir))
	}
	for range 4 {
		ages(begunDir, 40*24*time.Hour)
		ages(o.seat(begun.Name), 40*24*time.Hour)
		Sweep(o)
	}
	if is(begunDir) || is(o.seat(begun.Name)) {
		t.Errorf("after a long time the record is there: %v; what leads to it: %v", is(begunDir), is(o.seat(begun.Name)))
	}
}

// While the end cannot be written down for want of room, the temporary files go: it can be they that have taken it.
func TestTempMakesRoom(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
	q := newRequest(p.do("gate", p.path("ran"), p.path("go")))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.ran() > 0 })
	c.Leave()
	inTheWay := filepath.Join(p.on("d", q), fileJob+".tmp")
	until(t, "the way of the record", func() bool { return os.Mkdir(inTheWay, 0o700) == nil }) // it can be written just now
	p.file("go", "")
	until(t, "the files to go", func() bool { return !p.temp("d", q) })
	if s := p.stateOn("d", q); s != running {
		t.Error("the test does not keep it from writing: it is ", s)
	}
	os.Remove(inTheWay)
	until(t, "the end", func() bool { return p.stateOn("d", q) == Ended })
}

// Who has fetched the end of a command without a holder can meet a Sweep at its temporary files. The end is written down behind that.
func TestTempAndSettle(t *testing.T) {
	t.Parallel()
	o := Options{Home: t.TempDir(), Times: DefaultTimes()}
	q := newRequest(nil)
	if err := o.claim(q); err != nil {
		t.Fatal(err)
	}
	dir := o.record(q.Name)
	r, err := readRecord(dir)
	if err != nil {
		t.Fatal(err)
	}
	r.End = &State{What: Ended}
	free, err := lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(3*time.Second, free)
	if err := o.settle(dir, r); err != nil {
		t.Error(err)
	}
	if r, err := readRecord(dir); err != nil || r.State != wasTaken {
		t.Errorf("it is %s, %v", r.State, err)
	}
}

func ages(dir string, by time.Duration) {
	list, _ := os.ReadDir(dir)
	for _, e := range list {
		at := time.Now().Add(-by)
		os.Chtimes(filepath.Join(dir, e.Name()), at, at)
	}
}

// What cannot be cleared keeps its record, however old that is: with the record would go what is mounted in the folder. It is not parallel,
// because it replaces something for the whole program.
func TestTempWithAMount(t *testing.T) {
	base := t.TempDir()
	o := Options{Home: base, Times: DefaultTimes()}
	q := newRequest(nil)
	if err := o.claim(q); err != nil {
		t.Fatal(err)
	}
	dir := o.record(q.Name)
	temp, err := makeTemp(dir, q.Key)
	if err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(temp, "keep")
	r, err := readRecord(dir)
	r.State, r.Since = running, time.Now().Add(-40*24*time.Hour)
	if err := errors.Join(err, os.WriteFile(keep, nil, 0o600), r.write(dir)); err != nil {
		t.Fatal(err)
	}
	defer func() { mounted = mountedIn }()
	mounted = func(string) (string, error) { return keep, nil }
	sweeps := func() {
		for range 3 {
			ages(dir, 40*24*time.Hour)
			Sweep(o)
		}
	}
	sweeps()
	if _, err := os.Stat(keep); err != nil {
		t.Error("what was mounted has gone: ", err)
	}
	if _, err := readRecord(dir); err != nil {
		t.Error("the record has gone: ", err)
	}
	mounted = mountedIn
	sweeps()
	if _, err := os.Stat(dir); err == nil {
		t.Error("the record stays for ever")
	}
}

// Temporary files can take long to go. The end of the command does not wait for that, and is known when the holder dies in the meantime.
func TestTempTakesLong(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	d, e := disk{Name: "d", Kind: "ssd", Size: 100, Free: 50, Slow: true}, disk{Name: "e", Kind: "ssd", Size: 100, Free: 50}
	p.drives(d, e)
	p.file("stuck", "")
	p.file("go", "")
	first := newRequest(p.do("gate", p.path("ran"), p.path("go")))
	p.call(first, nil).ends(Ended, 7)
	if s := p.stateOn("d", first); s != Ended || !p.temp("d", first) {
		t.Errorf("it is %s, and its temporary files are there: %v", s, p.temp("d", first))
	}
	os.Remove(p.path("go"))
	os.Remove(p.path("ran"))

	kill := func(q Request) {
		h, err := os.FindProcess(p.pid(q))
		if err != nil {
			t.Fatal(err)
		}
		h.Kill()
		until(t, "nobody at work", func() bool { return !isHeld(p.on("d", q)) })
	}
	q := newRequest(first.Args)
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.ran() > 0 })
	c.Leave()
	p.file("go", "")
	until(t, "the end", func() bool { return p.stateOn("d", q) == Ended })
	if !p.temp("d", q) {
		t.Error("the temporary files went first")
	}
	kill(q)
	os.Remove(p.path("stuck"))
	c = p.call(q, nil)
	c.ends(Ended, 7)
	if c.out.String() != "all of it" {
		t.Errorf("%q", c.out.String())
	}

	// Of a command that was lost they go before that is said, and the one who waits hears signs of life.
	q = newRequest(p.do("tick", p.path("ticks")))
	c = p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	p.file("stuck", "")
	kill(q)
	time.Sleep(p.s.Times.Silence + 2*time.Second)
	if strings.Contains(c.notes.String(), "nothing came") || len(c.end) > 0 {
		t.Error("it did not wait: ", c.notes.String())
	}
	os.Remove(p.path("stuck"))
	c.ends(Lost, 0)
	until(t, "the files to go", func() bool { return !p.temp("d", q) })
}

// As long as they go, the holder stays: whoever comes back hears the end from it, with all that the command has printed.
func TestTempKeepsTheHolder(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
	p.file("stuck", "")
	q := newRequest(p.do("lines", "5"))
	for range 2 {
		c := p.call(q, nil)
		c.ends(Ended, 7)
		if !strings.HasSuffix(strings.TrimSpace(c.out.String()), "line 4") {
			t.Errorf("%q", c.out.String())
		}
		time.Sleep(200 * time.Millisecond)
		if s := p.stateOn("d", q); s != Ended || !isHeld(p.on("d", q)) {
			t.Errorf("it is %s, with a holder: %v", s, isHeld(p.on("d", q)))
		}
	}
	os.Remove(p.path("stuck"))
	until(t, "the end of the holder", func() bool { return p.stateOn("d", q) == wasTaken && !p.temp("d", q) })
}

// It can take longer than a holder may need to answer. Nobody hears then that there is one.
func TestTempOfALostOneTakesLong(t *testing.T) {
	t.Parallel()
	p := newPlace(t, func(s *setup) { s.Times.First = 4 * time.Second })
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
	q := newRequest(p.do("tick", p.path("ticks")))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	p.file("stuck", "")
	h, err := os.FindProcess(p.pid(q))
	if err != nil {
		t.Fatal(err)
	}
	h.Kill()
	time.Sleep(p.s.Times.First + 2*time.Second)
	if s := c.notes.String(); strings.Contains(s, "does not answer") || len(c.end) > 0 {
		t.Error("it did not wait: ", s)
	}
	os.Remove(p.path("stuck"))
	c.ends(Lost, 0)
}

func newRequest2(want string) Request {
	q := newRequest(nil)
	q.Want = want
	return q
}

// The temporary files of a command that was killed with its holder go when somebody comes back to it.
func TestTempOfALostOne(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
	q := newRequest(p.do("tick", p.path("ticks")))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	if !p.temp("d", q) {
		t.Fatal("it has no folder for temporary files")
	}
	h, err := os.FindProcess(p.pid(q))
	if err != nil {
		t.Fatal(err)
	}
	p.reachable(false)
	h.Kill()
	until(t, "nobody at work", func() bool { all, err := At(p.root("d")); return err == nil && len(all) == 0 })
	if s := p.stateOn("d", q); s != running {
		t.Error("the record says ", s)
	}
	p.reachable(true)
	c.ends(Lost, 0)
	until(t, "the files to go", func() bool { return !p.temp("d", q) })
}

// A link in place of the folder of the project leads to where nobody has looked for room.
func TestDriveLinkedFolder(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
	if err := os.Mkdir(p.path("outside"), 0o700); err != nil {
		t.Fatal(err)
	}
	link(t, filepath.Join(p.root("d"), "test"), p.path("outside"))
	q := newRequest(p.do("exit", "0", p.path("ran")))
	e := p.call(q, nil).ends(Refused, 0)
	if e.Code != 69 || !e.Never || !strings.Contains(e.Why, "it is a link or a file") || p.ran() != 0 || p.temp("d", q) {
		t.Errorf("%+v", e)
	}
	if list, err := os.ReadDir(p.path("outside")); err != nil || len(list) != 0 {
		t.Error(list, err)
	}
}

// What leads to a record goes after it, and stays while its drive is away.
func TestSweepSeats(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	d, e := disk{Name: "d", Kind: "ssd", Size: 100, Free: 50}, disk{Name: "e", Kind: "ssd", Size: 100, Free: 50}
	p.drives(d, e)
	o := options(p.base, p.s)
	seat := func(drive string, size int64) (dir string, q Request) {
		q = newRequest2(wantRun)
		q.Drive, q.Disk = drive, size<<30
		if _, _, _, err := o.place(q); err != nil {
			t.Fatal(err)
		}
		return o.seat(q.Name), q
	}
	there, _ := seat("d", 0)
	forgotten, q := seat("d", 0)
	never, _ := seat("d", 99)
	away, _ := seat("e", 0)
	if err := os.RemoveAll(p.on("d", q)); err != nil {
		t.Fatal(err)
	}
	fresh, _ := seat("d", 99)
	e.Gone = "it was pulled out"
	p.drives(d, e)
	old := func(name string) {
		for _, dir := range []string{there, forgotten, never, away} {
			list, _ := os.ReadDir(dir)
			for _, f := range list {
				if name == "" || f.Name() == name {
					at := time.Now().Add(-9 * 24 * time.Hour)
					os.Chtimes(filepath.Join(dir, f.Name()), at, at)
				}
			}
		}
	}
	old("")
	Sweep(o)
	for _, dir := range []string{there, forgotten, never, away, fresh} {
		if _, err := os.Stat(dir); err != nil {
			t.Error("it went at once: ", err)
		}
	}
	old(fileOld)
	Sweep(o)
	for dir, stays := range map[string]bool{there: true, forgotten: false, never: false, away: true, fresh: true} {
		if _, err := os.Stat(dir); (err == nil) != stays {
			t.Errorf("%v, want it to stay: %v", err, stays)
		}
	}
}
