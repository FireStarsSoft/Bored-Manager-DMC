package hold

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
)

// linked is a place whose drive d is a link, so that another drive can take its place while a holder has something open there.
func linked(t *testing.T) *place {
	t.Helper()
	p := newPlace(t, func(s *setup) { s.Times.Drive = 2 * time.Second })
	if err := os.MkdirAll(p.path(filepath.Join("real", "jobs")), 0o700); err != nil {
		t.Fatal(err)
	}
	link(t, p.path("disk-d"), p.path("real"))
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
	return p
}

// swap puts an empty drive in the place of d, and unswap takes it away again.
func (p *place) swap() {
	p.t.Helper()
	p.pull("d")
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
}

func (p *place) unswap() {
	p.t.Helper()
	p.move("disk-d", "other-d")
	p.plug("d")
}

// words are all who can ask about a command, each with the last word that it hears.
var words = map[string]func(*place, Request) State{
	"a dmc run": func(p *place, q Request) State { return hears(p.t, p.talk(q)) },
	"a dmc run that has seen it": func(p *place, q Request) State {
		q.Want, q.Args = wantBack, nil
		return hears(p.t, p.talk(q))
	},
	"attach": func(p *place, q Request) State { return (<-p.back(q).end).State },
	"stop":   func(p *place, q Request) State { return (<-p.ask(q).end).State },
}

// A late request has passed its place and stands there. Another drive is found where the one of the command was, and somebody is told so. Then
// the right drive comes back and the request goes on. When it was said that the command is over, it must not start any more.
func TestAnEndBeforeALateRequest(t *testing.T) {
	t.Parallel()
	for word, asks := range words {
		for _, up := range []bool{true, false} {
			for _, busy := range []bool{true, false} {
				name := word
				if up {
					name += ", a holder waits"
				}
				if busy {
					name += ", the seat is busy"
				}
				t.Run(name, func(t *testing.T) { t.Parallel(); endsBefore(t, asks, up, busy) })
			}
		}
	}
}

func endsBefore(t *testing.T, asks func(*place, Request) State, up, busy bool) {
	p := linked(t)
	q := newRequest(p.do("exit", "7", p.path("ran")))
	q.Want, q.Again = wantRun, true
	o := options(p.base, p.s)
	at, fresh, end, err := o.place(q)
	if !fresh || end != nil || err != nil {
		t.Fatal(fresh, end, err)
	}
	dir := o.on(conf.Drive(*at.Drive)).record(q.Name)
	if up {
		if err := o.spawn(context.Background(), q, dir); err != nil {
			t.Fatal(err)
		}
		until(t, "the holder", func() bool { _, err := os.Lstat(filepath.Join(dir, fileSocket)); return err == nil && isHeld(dir) })
	}
	stands, goes, came := make(chan struct{}), make(chan struct{}), make(chan State, 1)
	go func() {
		first := true
		o := o
		o.Home = os.TempDir() // see inFolder
		c, end := o.reach(q, func() {
			if first {
				first = false
				close(stands)
				<-goes
			}
		})
		if c == nil {
			came <- end.st
			return
		}
		l := newLine(c, 10*time.Second)
		defer l.close()
		writeLine(l.c, environ{os.Environ(), nil})
		writeLine(l.c, q)
		for {
			kind, data, err := l.get()
			var s State
			if err != nil {
				s.Why = err.Error()
			} else if kind != toldKind || json.Unmarshal(data, &s) != nil || s.What == running {
				continue
			}
			came <- s
			return
		}
	}()
	<-stands
	p.swap()
	free := func() {}
	if busy {
		if free, err = lock(o.seat(q.Name)); err != nil {
			t.Fatal(err)
		}
	}
	told := asks(p, q)
	free()
	p.unswap()
	close(goes)
	late := <-came
	over := told.What == Lost || told.Never
	if over == busy || !over && (told.What != Refused || told.Code != 69) {
		t.Errorf("told: %+v", told) // it is not said when it cannot be written down
	}
	if over && (late.What != told.What || late.Why != told.Why || p.ran() != 0) || !over && (late.Exit != 7 || p.ran() != 1) {
		t.Errorf("told: %+v, then the late one: %+v, and it ran %d times", told, late, p.ran())
	}
}

// Of a command of which this computer knows nothing, the first request can still be on its way. So a dmc run that has seen it hears that it is
// lost, and that is for good; the others hear that nobody knows.
func TestAnEndOfWhatNobodyKnows(t *testing.T) {
	t.Parallel()
	for word, asks := range words {
		p := newPlace(t, nil)
		q := newRequest(p.do("exit", "7", p.path("ran")))
		q.Want = wantRun
		if word == "a dmc run" {
			continue // it starts
		}
		told := asks(p, q)
		x := <-p.call(q, nil).end
		if word == "a dmc run that has seen it" {
			if told.What != Lost || x.What != Lost || x.Why != told.Why || p.ran() != 0 {
				t.Errorf("%s: %+v, then %+v, and it ran %d times", word, told, x, p.ran())
			}
		} else if told.What != Refused || told.Code != 69 || told.Never || x.What != Ended || p.ran() != 1 {
			t.Errorf("%s: %+v, then %+v, and it ran %d times", word, told, x, p.ran())
		}
	}
}

// begins gives leave to one holder, and none when an end stands there, when the command has another drive or is another one, or when nobody can
// read that. Who has the leave is seen as the one who works.
func TestBegins(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50}, disk{Name: "e", Kind: "ssd", Size: 100, Free: 50})
	o, q := options(p.base, p.s), newRequest(nil)
	q.Want, q.Drive = wantRun, "d"
	at, _, _, err := o.place(q)
	if err != nil {
		t.Fatal(err)
	}
	on, path := o.on(conf.Drive(*at.Drive)), filepath.Join(o.seat(q.Name), whereFile(""))
	no := func(what string, o Options, key string) {
		t.Helper()
		if over, end, err := o.begins(q.Name, key); over != nil || end != nil || err == nil {
			t.Errorf("%s: %v, %+v, %v", what, over != nil, end, err)
		}
		if works, known := o.alive(q.Name); works || !known {
			t.Errorf("%s: it works %v, known %v", what, works, known)
		}
	}
	no("another drive", o.on(conf.Drive{Name: "e", Folder: p.root("e")}), q.Key)
	no("another command", on, "of another")
	good, _ := os.ReadFile(path)
	os.WriteFile(path, []byte("half"), 0o600)
	no("half a file", on, q.Key)
	os.WriteFile(path, good, 0o600)

	os.Remove(o.works(q.Name)) // an older dmc-agent has placed it
	over, end, err := on.begins(q.Name, q.Key)
	if over == nil || end != nil || err != nil {
		t.Fatal(end, err)
	}
	if works, known := o.alive(q.Name); !works || !known {
		t.Errorf("it works %v, known %v", works, known)
	}
	if s := o.loses(at, State{What: Lost, Why: "its drive has nothing of it"}); s.What != Refused || s.Code != 69 || s.Why != q.Job+" still works, but its drive has nothing of it" {
		t.Errorf("%+v", s)
	}
	if two, end, err := on.begins(q.Name, q.Key); two != nil || end != nil || err == nil {
		t.Error("two have the leave")
	}
	over()
	if s := o.loses(at, State{What: Lost, Why: "its drive has nothing of it"}); s.What != Lost {
		t.Errorf("%+v", s)
	}
	if over, end, err := on.begins(q.Name, q.Key); over != nil || end == nil || end.What != Lost || err != nil {
		t.Errorf("%+v, %v", end, err)
	}
}

// begins has the lock that says that the command works before it looks for an end, and looks with the lock of the seat. Somebody who has that
// is about to write an end here, and it must not start behind that.
func TestBeginsLooksBehindItsLock(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
	o, q := options(p.base, p.s), newRequest(nil)
	q.Want = wantRun
	at, _, _, err := o.place(q)
	if err != nil {
		t.Fatal(err)
	}
	free, err := lock(o.seat(q.Name))
	if err != nil {
		t.Fatal(err)
	}
	type leave struct {
		over func()
		end  *State
		err  error
	}
	came := make(chan leave, 1)
	go func() {
		over, end, err := o.on(conf.Drive(*at.Drive)).begins(q.Name, q.Key)
		came <- leave{over, end, err}
	}()
	until(t, "the lock", func() bool { has, _ := heldFile(o.works(q.Name)); return has })
	time.Sleep(200 * time.Millisecond)
	if len(came) > 0 {
		t.Error("it did not wait for the seat")
	}
	at.End = &State{What: Lost, Why: "its drive has nothing of it"}
	if err := save(o.seat(q.Name), whereFile(""), at); err != nil {
		t.Fatal(err)
	}
	free()
	if l := <-came; l.over != nil || l.end == nil || l.end.What != Lost || l.err != nil {
		t.Errorf("it may start: %v, %+v, %v", l.over != nil, l.end, l.err)
	}
}

// The command itself has ended, and the system still ends what it has left behind. Until that is done it counts as at work.
func TestAtWorkUntilNothingIsLeft(t *testing.T) {
	t.Parallel()
	p := newPlace(t, func(s *setup) { s.Tough = true })
	p.file("tough", "")
	q := newRequest(p.do("gate", p.path("ran"), p.path("go")))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.ran() > 0 })
	pid, err := strconv.Atoi(p.read("ran.pid"))
	if err != nil {
		t.Fatal(err)
	}
	p.file("go", "")
	until(t, "its end", func() bool { return !isAlive(pid) })
	time.Sleep(300 * time.Millisecond)
	if has, err := heldFile(options(p.base, p.s).works(q.Name)); !has || err != nil {
		t.Errorf("it seems to be over: %v", err)
	}
	os.Remove(p.path("tough"))
	c.ends(Ended, 7)
}

// The holder is gone, as after a restart of the computer or when it was killed, and the record still says running. It is lost as soon as nothing
// of it works; until then, and as long as its drive is away, nobody says so.
func TestRestart(t *testing.T) {
	t.Parallel()
	d := disk{Name: "d", Kind: "ssd", Size: 100, Free: 50}
	const alone = ", but the program that holds it cannot be reached. When that stays so, end its processes on the computer where it works"
	for name, c := range map[string]struct {
		works, known, older, away bool
		want                      string
	}{
		"nothing works":            {known: true},
		"nobody knows the system":  {},
		"something works":          {works: true, known: true, want: " still works" + alone},
		"its drive is away":        {known: true, away: true, want: " has its place on the drive d, and that is not there: it is away"},
		"an older one":             {known: true, older: true},
		"an older one, not known":  {older: true, want: " may still work" + alone},
		"an older one, that works": {works: true, known: true, older: true, want: " still works" + alone},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPlace(t, func(s *setup) { s.Times.First, s.Times.Drive = 4*time.Second, 500*time.Millisecond })
			p.drives(d)
			o := options(p.base, p.s)
			o.Home, o.Lives = os.TempDir(), func(string) (bool, bool) { return c.works, c.known }
			q := newRequest(nil)
			q.Want = wantRun
			at, _, _, err := o.place(q)
			if err != nil {
				t.Fatal(err)
			}
			dir := p.on("d", q)
			r, err := readRecord(dir)
			if r.State = running; err != nil || r.write(dir) != nil {
				t.Fatal(err)
			}
			if c.older {
				os.Remove(o.works(at.Name))
			}
			if c.away {
				p.pull("d")
				d := d
				d.Gone = "it is away"
				p.drives(d)
			}
			for _, q.Want = range []string{wantRun, wantBack, wantAttach, wantStop} {
				q.Again = true
				at := time.Now()
				conn, end := o.reach(q, func() {})
				if took := time.Since(at); q.Want != wantRun && took > 3*time.Second { // only one that can start it waits for a new holder
					t.Errorf("%s waits for %v", q.Want, took)
				}
				if conn != nil {
					t.Fatal("somebody holds it")
				}
				if s := end.st; c.want == "" && s.What != Lost || c.want != "" && (s.What != Refused || s.Code != 69 || s.Never || s.Why != q.Job+c.want) {
					t.Errorf("%s: %+v", q.Want, s)
				}
			}
		})
	}
}

// The seat of a command that works stays, also when its drive has nothing of it.
func TestSweepSeatsAtWork(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
	o, q := options(p.base, p.s), newRequest(nil)
	q.Want = wantRun
	if _, _, _, err := o.place(q); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(p.on("d", q))
	free, err := lockFile(o.works(q.Name))
	if err != nil {
		t.Fatal(err)
	}
	o.Times.Keep = -time.Hour // everything is too old
	sweeps := func() bool {
		Sweep(o)
		at := time.Now().Add(-2 * oldFor)
		os.Chtimes(filepath.Join(o.seat(q.Name), fileOld), at, at)
		Sweep(o)
		_, err := os.Stat(o.seat(q.Name))
		return isGone(err)
	}
	if sweeps() {
		t.Error("it has gone while the command works")
	}
	if free(); !sweeps() {
		t.Error("it stays")
	}
}

// Its files are of the start, and it has ended a moment ago. For more than a day another drive stands in the place of its own, and then that is
// back: whoever comes for the output still finds it.
func TestSweepSeatsKeepsOneThatHasJustEnded(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
	o, q := options(p.base, p.s), newRequest(nil)
	q.Want = wantRun
	if _, _, _, err := o.place(q); err != nil {
		t.Fatal(err)
	}
	dir := p.on("d", q)
	r, err := readRecord(dir)
	if r.State, r.End = Ended, (&State{What: Ended, Exit: 7}); err != nil || r.write(dir) != nil {
		t.Fatal(err)
	}
	ages(o.seat(q.Name), 8*24*time.Hour)
	goes := func(missed time.Duration) bool {
		if err := os.Rename(dir, p.path("elsewhere")); err != nil {
			t.Fatal(err)
		}
		Sweep(o)
		at := time.Now().Add(-missed)
		if err := os.Chtimes(filepath.Join(o.seat(q.Name), fileOld), at, at); err != nil {
			t.Fatal(err)
		}
		Sweep(o)
		if err := os.Rename(p.path("elsewhere"), dir); err != nil {
			t.Fatal(err)
		}
		_, err := os.Stat(o.seat(q.Name))
		return isGone(err)
	}
	if goes(25 * time.Hour) {
		t.Fatal("nothing leads to it any more")
	}
	Sweep(o) // its drive is back, so it is not missed any more
	if _, err := os.Stat(filepath.Join(o.seat(q.Name), fileOld)); !isGone(err) {
		t.Errorf("the mark: %v", err)
	}
	p.back(q).ends(Ended, 7)
	q = newRequest(nil) // one that was missed for as long as an output is kept
	q.Want = wantRun
	if _, _, _, err := o.place(q); err != nil {
		t.Fatal(err)
	}
	dir = p.on("d", q)
	ages(o.seat(q.Name), 8*24*time.Hour)
	if !goes(8 * 24 * time.Hour) {
		t.Error("it stays for ever")
	}
}

// The drive of a command at work was away for a moment and is back: the files are the same, and the lock that its holder has there is not. Its
// temporary files stay, and so does its record, whatever stands in that and however old it is.
func TestSweepOfADriveThatWasAway(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{"a good record": "", "one that cannot be read": "half"} {
		p := newPlace(t, nil)
		p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
		o, q := options(p.base, p.s), newRequest(nil)
		q.Want = wantRun
		if _, _, _, err := o.place(q); err != nil {
			t.Fatal(err)
		}
		dir := p.on("d", q)
		r, err := readRecord(dir)
		if r.State = running; err != nil || r.write(dir) != nil {
			t.Fatal(err)
		}
		stays := filepath.Join(dir, fileJob)
		if text != "" {
			written(t, p.root("d"), q.String(), text)
		} else if stays, err = makeTemp(dir, q.Key); err != nil {
			t.Fatal(err)
		}
		free, err := lockFile(o.works(q.Name))
		if err != nil {
			t.Fatal(err)
		}
		o.Times.Keep = -time.Hour // everything is too old
		sweeps := func() {
			Sweep(o)
			at := time.Now().Add(-2 * oldFor)
			os.Chtimes(filepath.Join(dir, fileOld), at, at)
			Sweep(o)
		}
		sweeps()
		if _, err := os.Stat(stays); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		free()
		if sweeps(); !isGone(isFolder(dir)) {
			t.Errorf("%s: it stays when nothing works", name)
		}
	}
}

// A record that cannot be read just now: as long as a holder has it, its drive is in use.
func TestAtOneThatCannotBeRead(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
	o, q := options(p.base, p.s), newRequest(nil)
	q.Want = wantRun
	if _, _, _, err := o.place(q); err != nil {
		t.Fatal(err)
	}
	written(t, p.root("d"), q.String(), "half")
	free, err := lock(p.on("d", q))
	if err != nil {
		t.Fatal(err)
	}
	if list, err := At(p.root("d")); len(list) != 1 || list[0] != (Held{Name: q.Name}) || err != nil {
		t.Errorf("%+v, %v", list, err)
	}
	free()
	if list, err := At(p.root("d")); len(list) != 0 || err != nil {
		t.Errorf("without a holder: %+v, %v", list, err)
	}
}

// The holder is from before there were an attach and a stop: it takes their key for that of another dmc run. Nobody hears that from it, and its
// own dmc run gets to it as before.
func TestAnOlderHolder(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	q := newRequest(nil)
	q.Want = wantRun
	o := options(p.base, p.s)
	if _, _, _, err := o.place(q); err != nil {
		t.Fatal(err)
	}
	os.Remove(o.works(q.Name))
	dir := p.record(q)
	r, err := readRecord(dir)
	if r.State = running; err != nil || r.write(dir) != nil {
		t.Fatal(err)
	}
	free, err := lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer free()
	door, err := net.Listen("unix", filepath.Join(dir, fileSocket))
	if err != nil {
		t.Fatal(err)
	}
	defer door.Close()
	go func() {
		for {
			c, err := door.Accept()
			if err != nil {
				return
			}
			go func() {
				l := newLine(c, 10*time.Second)
				defer l.close()
				readLine(l.r, mostLine)
				b, _ := readLine(l.r, mostLine)
				var x Request
				switch json.Unmarshal(b, &x); x.Key {
				case "": // it was hung up
				case q.Key:
					l.tell(toldKind, State{What: Ended, Exit: 7})
				default:
					l.tell(toldKind, refuseKey(record{Name: q.Name}))
				}
			}()
		}
	}()
	for word, c := range map[string]*caller{"attach": p.back(q), "stop": p.ask(q)} {
		want := q.Job + ` was started by an older dmc-agent, and the program that holds it does not know "` + word + `". Only its own dmc run gets to it`
		if x := c.ends(Refused, 0); x.Code != 69 || x.Never || x.Words(q.Job) != want {
			t.Errorf("%s: %+v", word, x)
		}
	}
	p.call(q, nil).ends(Ended, 7)
}

// Two steps of a seat have two locks, and none of these files is taken for one that says where something is.
func TestLockFiles(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
	o, q := options(p.base, p.s), newRequest(nil)
	q.Want = wantRun
	for _, q.Step = range []string{"", "s1"} {
		if _, _, _, err := o.place(q); err != nil {
			t.Fatal(err)
		}
	}
	free, err := lockFile(o.works(q.Name))
	if err != nil {
		t.Fatal(err)
	}
	defer free()
	for step, want := range map[string]bool{"": false, "s1": true} {
		q.Step = step
		if works, known := o.alive(q.Name); works != want || !known {
			t.Errorf("%q: it works %v, known %v", step, works, known)
		}
	}
	if list, lost := Used(o); len(list) != 1 || len(lost) != 0 || len(readSeat(o.seat(q.Name))) != 2 {
		t.Errorf("%+v, %q", list, lost)
	}
	names, _ := os.ReadDir(o.seat(q.Name))
	var all []string
	for _, n := range names {
		all = append(all, n.Name())
	}
	if got := strings.Join(all, " "); got != "lock where-s1.json where.json works works-s1" {
		t.Error(got)
	}
}

// This program is for a moment in the folder of a command when it looks for its holder, see dial. What another test starts in just that moment
// must not stay there: on Windows nobody could remove that folder for as long as it lives.
func TestWhatATestStartsIsNotInTheFolderOfAnother(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	other := filepath.Join(t.TempDir(), "shop-j1")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	inFolder.Lock()
	err := os.Chdir(other)
	c, no := p.dial(t.Context())
	back := os.Chdir(os.TempDir())
	inFolder.Unlock()
	if err != nil || no != nil || back != nil {
		t.Fatal(err, no, back)
	}
	defer c.Close()
	if _, err := greeting(bufio.NewReader(c)); err != nil { // so it is there
		t.Fatal(err)
	}
	if err := os.Remove(other); err != nil {
		t.Error(err)
	}
}
