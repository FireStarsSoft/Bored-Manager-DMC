package hold

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// written makes the record of a command by hand, in the folder dmc-jobs in root.
func written(t *testing.T, root, name, text string) string {
	t.Helper()
	dir := filepath.Join(root, ".dmc", name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, fileJob), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// cannotTell is a system that says nothing about its commands: then the lock of a record counts.
func cannotTell(Name) (works, known bool) { return false, false }

func TestLook(t *testing.T) {
	one, two := t.TempDir(), t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)
	at := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339) }
	rec := func(job, state, more string) string {
		return fmt.Sprintf(`{"hold":1,"project":"shop","job":%q,"machine":"win-2","key":"k","made":%q,"state":%q,"since":%q%s}`, job, at(-time.Hour), state, at(-time.Minute), more)
	}
	times := fmt.Sprintf(`,"cut":%q,"suspends":%q,"ends":%q`, at(-20*time.Minute), at(10*time.Minute), at(24*time.Hour))
	name := func(job, step string) Looked {
		return Looked{Name: Name{"shop", job, step}, Unit: "dmc-" + Name{"shop", job, step}.String(), Machine: "win-2", Since: now.Add(-time.Minute)}
	}
	seen := func(job string, change func(*Looked)) Looked {
		s := name(job, "")
		if change != nil {
			change(&s)
		}
		return s
	}
	var want []Looked
	add := func(root, job, text string, holder bool, s Looked) {
		dir := written(t, root, s.Name.String(), text)
		if holder {
			free, err := lock(dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(free)
		}
		want = append(want, s)
	}
	add(one, "j1", rec("j1", "running", `,"drive":"home","drive_kind":"ssd"`), true, seen("j1", func(s *Looked) { s.Working, s.Drive, s.Kind = true, "home", "ssd" }))
	add(one, "j2", rec("j2", "running", times), true, seen("j2", func(s *Looked) {
		s.Working, s.Cut, s.Suspends = true, now.Add(-20*time.Minute), now.Add(10*time.Minute)
	}))
	add(one, "j3", rec("j3", "suspended", times), true, seen("j3", func(s *Looked) {
		s.Working, s.Cut, s.Suspended, s.Ends = true, now.Add(-20*time.Minute), now.Add(-time.Minute), now.Add(24*time.Hour)
	}))
	add(one, "j12", rec("j12", "running", `,"stays":true`), true, seen("j12", func(s *Looked) { s.Working, s.Stays = true, true }))
	add(one, "j4", rec("j4", "suspended", ""), true, seen("j4", func(s *Looked) { s.Working, s.Suspended = true, now.Add(-time.Minute) })) // it is never ended
	add(one, "j5", rec("j5", "running", times+`,"drive":"d"`), false, seen("j5", func(s *Looked) { s.Drive = "d" }))                       // its holder is dead
	add(one, "j6", rec("j6", "ended", `,"end":{"what":"ended","in":0,"exit":1,"limit_s":86400}`), true, seen("j6", func(s *Looked) { s.Over = true }))
	add(one, "j7", rec("j7", "ended", `,"end":{"what":"ended","in":0,"exit":1}`), false, seen("j7", nil))
	add(one, "j8", rec("j8", "taken", `,"end":{"what":"ended","in":0,"exit":1,"limit_s":86400}`), false, seen("j8", nil))
	add(one, "j9", strings.Replace(rec("j9", "claimed", ""), at(-time.Hour), at(-time.Second), 1), false, seen("j9", func(s *Looked) { s.Waits = true }))
	add(two, "j1", rec("j10", "claimed", ""), false, seen("j10", nil)) // so old that nobody waits for it
	add(two, "j2", `{"hold":1,"lunch":{"at":12},"project":"shop","job":"j11","step":"s1","machine":"win-2/wsl","state":"running","since":"`+at(-time.Minute)+`"}`, true,
		func() Looked { s := name("j11", "s1"); s.Machine, s.Working = "win-2/wsl", true; return s }())

	written(t, one, ".new-abc", "half")
	os.WriteFile(filepath.Join(one, ".dmc", "file"), nil, 0o600)
	bad := map[string]string{
		written(t, one, "shop-j20", `{"hold":2,"project":["shop"],"state":7}`):          "version 2",
		written(t, one, "shop-j21", `{"hold":1,"project":"shop","jo`):                   "JSON",
		written(t, one, "shop-j22", rec("j23", "running", "")):                          "it is about shop-j23",
		written(t, one, "shop-j24", `{"hold":1,"project":"../shop","job":"j24"}`):       "no name of a job",
		written(t, two, "shop-j25", `{"hold":1,"project":"shop","job":"j25","cut":12}`): "cut",
	}
	before := files(t, one, two)

	l := newLooker(func() []string { return []string{one, two, filepath.Join(two, "away")} })
	clock := time.Now()
	l.now, l.lives = func() time.Time { return clock }, cannotTell
	for round := range 3 {
		list, wrong := l.Look()
		got := map[string]Looked{}
		for _, s := range list {
			got[s.Name.String()] = s
		}
		for _, w := range want {
			g := got[w.Name.String()]
			for _, at := range []*time.Time{&g.Since, &g.Cut, &g.Suspends, &g.Suspended, &g.Ends} {
				*at = at.UTC()
			}
			if !reflect.DeepEqual(g, w) {
				t.Errorf("%s:\n%+v, want\n%+v", w.Name, g, w)
			}
		}
		if len(list) != len(want) {
			t.Errorf("%d commands, want %d", len(list), len(want))
		}
		for dir, why := range bad {
			if n := strings.Count(strings.Join(wrong, "\n"), filepath.Join(dir, fileJob)+" is left out: "); n != 1 || !strings.Contains(strings.Join(wrong, "\n"), why) {
				t.Errorf("%s: %q, want %q", dir, wrong, why)
			}
		}
		if n := len(bad) + round/2; len(wrong) != n { // the file has no job.json in it, which is said after some time
			t.Errorf("round %d: %d are named, want %d: %q", round, len(wrong), n, wrong)
		}
		clock = clock.Add(failsMost / 2)
	}
	if after := files(t, one, two); !reflect.DeepEqual(before, after) {
		t.Errorf("it has changed something:\n%v\n%v", before, after)
	}

	// A new one in the place of an old one, and one that is away.
	written(t, one, "shop-j7", rec("j7", "taken", ""))
	written(t, one, "shop-j20", rec("j20", "ended", ""))
	os.RemoveAll(filepath.Join(one, ".dmc", "shop-j8"))
	list, wrong := l.Look()
	if n := len(want) - 1 + 1; len(list) != n || len(wrong) != len(bad) {
		t.Errorf("%d commands, want %d; %q", len(list), n, wrong)
	}
}

// files are all that is there, with the sizes of the files and when they were changed.
func files(t *testing.T, roots ...string) map[string]string {
	t.Helper()
	all := map[string]string{}
	for _, root := range roots {
		filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				t.Fatal(err)
			}
			if i, err := d.Info(); err == nil && !d.IsDir() { // Windows is late with the times of folders
				all[path] = fmt.Sprint(i.Size(), i.ModTime())
			} else {
				all[path] = ""
			}
			return nil
		})
	}
	return all
}

// A record that somebody has just now stays as it was seen, for a while.
func TestLookAtOneThatIsInUse(t *testing.T) {
	root := t.TempDir()
	dir := written(t, root, "shop-j1", `{"hold":1,"project":"shop","job":"j1","machine":"win-2","state":"ended","end":{"what":"ended","exit":1,"limit_s":5}}`)
	l, clock := newLooker(func() []string { return []string{root} }), time.Now()
	l.now = func() time.Time { return clock }
	if list, _ := l.Look(); len(list) != 1 || !list[0].Over {
		t.Fatalf("%+v", list)
	}
	path := filepath.Join(dir, fileJob)
	if err := os.Rename(path, path+".away"); err != nil {
		t.Fatal(err)
	}
	for i := range 10 { // so many can fall into one moment
		if list, wrong := l.Look(); len(list) != 1 || !list[0].Over || len(wrong) != 0 {
			t.Fatalf("look %d: %+v, %q", i, list, wrong)
		}
	}
	for range 2 {
		clock = clock.Add(failsMost)
		if list, wrong := l.Look(); len(list) != 0 || len(wrong) != 1 || !strings.Contains(wrong[0], path) {
			t.Fatalf("%+v, %q", list, wrong)
		}
	}
	if err := os.Rename(path+".away", path); err != nil {
		t.Fatal(err)
	}
	if list, wrong := l.Look(); len(list) != 1 || len(wrong) != 0 {
		t.Fatalf("%+v, %q", list, wrong)
	}
}

// The folder of all records cannot be read for a while, as on a drive that hangs: its commands go on, and then it is named. One that is not
// there any more had some.
func TestLookIntoAFolderThatCannotBeRead(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	const rec = `{"hold":1,"project":"shop","job":%q,"machine":"win-2/wsl","state":"running"}`
	free, err := lock(written(t, root, "shop-j1", fmt.Sprintf(rec, "j1")))
	if err != nil {
		t.Fatal(err)
	}
	defer free()
	written(t, root, "shop-j2", "half")
	written(t, other, "shop-j3", fmt.Sprintf(rec, "j3"))
	l, clock, fault := newLooker(func() []string { return []string{root, other} }), time.Now(), error(nil)
	l.now, l.lives = func() time.Time { return clock }, cannotTell
	at := filepath.Join(root, ".dmc")
	l.list = func(folder string) ([]os.DirEntry, error) {
		if folder == at && fault != nil {
			return nil, &fs.PathError{Op: "open", Path: folder, Err: fault}
		}
		return os.ReadDir(folder)
	}
	look := func(what string, first bool, named string) { // otherwise nobody knows whether the first one works
		t.Helper()
		list, wrong := l.Look()
		if len(list) != 2 || list[0].Job != "j1" || list[0].Working != first || list[0].Unsure == first || list[1].Job != "j3" {
			t.Errorf("%s: %+v", what, list)
		}
		if named == "" && len(wrong) > 0 || named != "" && (len(wrong) != 1 || !strings.HasPrefix(wrong[0], named+" is left out: ")) {
			t.Errorf("%s: %q, want %q", what, wrong, named)
		}
	}
	broken := filepath.Join(at, "shop-j2", fileJob)
	look("before", true, broken)
	fault = errors.New("it does not answer")
	for range 10 {
		look("just now", true, broken)
	}
	clock = clock.Add(failsMost - 1)
	look("a little later", true, broken)
	clock = clock.Add(1)
	look("too long", false, at)
	look("and again", false, at)
	fault = nil
	look("it is back", true, broken)
	fault = errors.New("it does not answer")
	look("once more", true, broken)
	fault = fs.ErrNotExist
	look("away", false, "")
}

// A drive hangs: what asks it does not come back. One look waits a moment for it, and the next ones do not, nor does anybody ask it again. The
// others are seen all the time.
func TestLookAtADriveThatHangs(t *testing.T) {
	t.Parallel()
	hangs, other := t.TempDir(), t.TempDir()
	for _, root := range []string{hangs, other} {
		free, err := lock(written(t, root, "shop-j1", `{"hold":1,"project":"shop","job":"j1","machine":"`+filepath.Base(root)+`","state":"running"}`))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(free)
	}
	roots := []string{hangs, other}
	l, clock := newLooker(func() []string { return roots }), time.Now()
	l.now, l.lives = func() time.Time { return clock }, cannotTell
	var asked atomic.Int32
	var gate atomic.Pointer[chan struct{}]
	at := filepath.Join(hangs, ".dmc")
	l.list = func(folder string) ([]os.DirEntry, error) {
		if folder == at {
			asked.Add(1)
			if g := gate.Load(); g != nil {
				<-*g
			}
		}
		return os.ReadDir(folder)
	}
	look := func(what string, commands, questions int, named string, most time.Duration) {
		t.Helper()
		begun := time.Now()
		list, wrong := l.Look()
		if took := time.Since(begun); took > most {
			t.Errorf("%s: it took %v", what, took)
		}
		if len(list) != commands || len(list) == 0 || !list[len(list)-1].Working || list[len(list)-1].Machine != filepath.Base(other) {
			t.Errorf("%s: %+v", what, list)
		}
		if n := asked.Swap(0); int(n) != questions {
			t.Errorf("%s: it was asked %d times, want %d", what, n, questions)
		}
		if got := strings.Join(wrong, "; "); named == "" && got != "" || !strings.Contains(got, named) {
			t.Errorf("%s: %q, want %q", what, got, named)
		}
	}
	const short = lookMost / 2
	look("before", 2, 1, "", lookMost)
	shut := make(chan struct{})
	gate.Store(&shut)
	look("it hangs", 2, 1, "", lookMost+short)
	for range 3 {
		clock = clock.Add(silentMost/3 - time.Second)
		look("the next ones", 2, 0, "", short)
	}
	clock = clock.Add(3 * time.Second)
	look("too long", 2, 0, at+" is left out: it does not answer", short)
	// It leaves the list and comes back, and the question is still open.
	roots = []string{other}
	look("not in the list", 1, 0, "", short)
	roots = []string{hangs, other}
	look("in the list again", 2, 0, at, short)
	gate.Store(nil)
	close(shut)
	until(t, "the answer", func() bool { list, _ := l.Look(); return len(list) == 2 && !list[0].Unsure })
	asked.Store(0)
	look("it is back", 2, 1, "", lookMost)

	// Nobody has looked for long. What came in the meantime says how it was then.
	shut = make(chan struct{})
	gate.Store(&shut)
	look("it hangs again", 2, 1, "", lookMost+short)
	gate.Store(nil)
	close(shut)
	until(t, "the answer to lie there", func() bool { return len(l.last[at].out) == 1 })
	asked.Store(0)
	clock = clock.Add(silentMost + time.Second)
	look("much later", 2, 1, "", lookMost)
}

// A record can be read between two changes that fall into one tick of the clock of the file system.
func TestLookBetweenTwoChangesInOneTick(t *testing.T) {
	root, tick := t.TempDir(), time.Now()
	l, clock := newLooker(func() []string { return []string{root} }), tick
	l.now = func() time.Time { return clock }
	write := func(state string) {
		dir := written(t, root, "shop-j1", `{"hold":1,"project":"shop","job":"j1","machine":"win-2","state":"`+state+`","end":{"what":"ended","exit":1,"limit_s":5}}`)
		if err := os.Chtimes(filepath.Join(dir, fileJob), tick, tick); err != nil {
			t.Fatal(err)
		}
	}
	write("taken")
	if list, _ := l.Look(); len(list) != 1 || list[0].Over {
		t.Fatalf("%+v", list)
	}
	write("ended") // as long as the word before
	clock = clock.Add(5 * time.Second)
	if list, _ := l.Look(); len(list) != 1 || !list[0].Over {
		t.Errorf("the change is not seen: %+v", list)
	}
}

// A record that was taken stays for days, and does not change: it costs nothing to have hundreds.
func TestLookAtOneThatWasTaken(t *testing.T) {
	root := t.TempDir()
	l, clock := newLooker(func() []string { return []string{root} }), time.Now().Add(time.Hour)
	l.now = func() time.Time { return clock }
	wrote := time.Now()
	write := func(state string) {
		dir := written(t, root, "shop-j1", `{"hold":1,"project":"shop","job":"j1","machine":"win-2","state":"`+state+`","end":{"what":"ended","exit":1,"limit_s":5}}`)
		wrote = wrote.Add(time.Second) // two of these can fall into one tick of the file system, and Look believes that it is an hour later
		if err := os.Chtimes(filepath.Join(dir, fileJob), wrote, wrote); err != nil {
			t.Fatal(err)
		}
	}
	over := func(what string, want bool) {
		t.Helper()
		if list, wrong := l.Look(); len(list) != 1 || list[0].Over != want || len(wrong) != 0 {
			t.Errorf("%s: %+v, %q", what, list, wrong)
		}
	}
	write("ended")
	over("ended", true)
	write("taken")
	over("taken", false)
	write("ended") // which no holder does: so it shows who looks
	clock = clock.Add(takenRest - 1)
	over("it rests", false)
	clock = clock.Add(1)
	over("it is looked at again", true)
}

// Somebody looks all the time while a command starts, ends and is taken. The caller sees nothing of that; and when a holder is killed, its
// command is seen as one that does not work any more.
func TestLookAtARealOne(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	l := newLooker(func() []string { return []string{p.path("dmc-jobs")} })
	of := func(q Request) (s Looked) {
		list, wrong := l.Look()
		if len(wrong) > 0 {
			t.Error(wrong)
		}
		for _, s = range list {
			if s.Name == q.Name {
				return s
			}
		}
		return Looked{}
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
				l.Look()
			}
		}
	}()
	defer func() { close(stop); <-done }()
	for i := range 5 {
		q := newRequest(p.do("exit", "7"))
		c := p.call(q, nil)
		if c.ends(Ended, 7); c.notes.String() != "" {
			t.Errorf("%d: %s", i, c.notes.String())
		}
		until(t, "the end", func() bool { return p.gone(q) })
		if s := of(q); s.Working || s.Waits || s.Over {
			t.Errorf("%+v", s)
		}
	}
	q := newRequest(p.do("tick", p.path("ticks")))
	p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	if s := of(q); !s.Working || s.Machine != "win-2" || s.Unit != q.unit() || time.Since(s.Since).Abs() > time.Minute {
		t.Errorf("%+v", s)
	}
	pid := pidIn(t, p.read("ticks"))
	h, err := os.FindProcess(p.pid(q))
	if err != nil {
		t.Fatal(err)
	}
	h.Kill()
	until(t, "the command to end with its holder", func() bool { return !isAlive(pid) })
	until(t, "the lock", func() bool { return !of(q).Working })
	if p.state(q) != running {
		t.Error("the record is ", p.state(q))
	}
}

// Over is read from the word that State writes.
func TestLimitInARecord(t *testing.T) {
	b, err := json.Marshal(record{Hold: Language, Name: Name{Project: "shop", Job: "j1"}, State: Ended, End: &State{What: Ended, Limit: 5}})
	if err != nil {
		t.Fatal(err)
	}
	var r record
	if err := r.parse(b, "shop-j1"); err != nil || !r.seen("", nil).Over {
		t.Errorf("%+v, %v", r, err)
	}
}
