package site

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
)

// While one change waits for the controller, another one is refused, and nothing of the first one is touched.
func TestTwoChangesAtOnce(t *testing.T) {
	p := newPlace(t)
	var other []Answer
	p.starts = func() {
		if p.restarts == 1 {
			for _, q := range []Ask{{Want: Put, New: true, Machine: "win-3", Plan: planned("win-3", "windows", true)}, {Want: Put, New: true, Machine: "win-2", Plan: planned("win-2", "windows", true)}, {Want: Docker, Machine: "linux-1"}, {Want: Remove, Machine: "win-2"},
				{Want: Invite, Machine: "win-2", Kind: "windows"}, {Want: Open, Machine: "win-2", Tested: true}, {Want: Unpin, Machine: "win-2"}} {
				other = append(other, p.ask(q))
			}
		}
	}
	p.ok(Ask{Want: Put, New: true, Machine: "win-2", Plan: planned("win-2", "windows", true)})
	for _, a := range other {
		if a.OK || a.Back || !strings.Contains(a.Why, "another dmc agent add or remove is at work there; nothing was changed") {
			t.Errorf("the other one got %+v", a)
		}
	}
	if len(other) != 7 || p.restarts != 1 || len(p.files()) != 2 || p.files()[".win-2.add"] == "" {
		t.Errorf("%d answers, %d restarts, %q", len(other), p.restarts, p.files())
	}
	p.ok(Ask{Want: Remove, Machine: "win-2"}) // the lock is free again
}

// Two dmc agent add of one name: the second one has waited for a person, while the first one was at work. It must neither change anything nor
// take anything back.
func TestWhatSomebodyHasChangedMeanwhile(t *testing.T) {
	p := newPlace(t)
	p.door()
	p.ok(Ask{Want: Put, New: true, Machine: "win-2", Plan: planned("win-2", "windows", false)})
	if len(p.files()) != 1 {
		t.Errorf("one that is only measured has nothing to test: %q", p.files())
	}
	check := func(q Ask, says string) {
		t.Helper()
		before, restarts := p.files(), p.restarts
		if a := p.ask(q); a.OK || a.Back || !strings.Contains(a.Why, says) || !strings.Contains(a.Why, "somebody has changed that meanwhile") {
			t.Errorf("%s: %+v", q.Want, a)
		}
		if after := p.files(); !maps.Equal(before, after) || p.restarts != restarts {
			t.Errorf("%s: %d restarts, %q", q.Want, p.restarts-restarts, after)
		}
	}
	check(Ask{Want: Put, New: true, Machine: "win-2", Plan: planned("win-2", "windows", true)}, "win-2 is there already")
	check(Ask{Want: Unpin, New: true, Machine: "win-2"}, "win-2 is there already")
	check(Ask{Want: Put, Machine: "win-3", Plan: planned("win-3", "windows", true)}, "win-3 is not there any more")
	p.ok(Ask{Want: Put, Machine: "win-2", Plan: planned("win-2", "windows", true)})
	check(Ask{Want: Put, Machine: "win-2", Plan: planned("win-2", "windows", true)}, "win-2 has the runner win-2 already")

	// A mark from a machine that is gone says nothing of a new one.
	p.put("machines.d/.win-4.add", `{"well":true}`)
	next := planned("win-4", "windows", true)
	next.ID = "m6"
	p.ok(Ask{Want: Put, New: true, Machine: "win-4", Plan: next})
	if n := p.marked("win-4"); n == nil || len(n.Ways) > 0 {
		t.Errorf("the mark is %+v", n)
	}
}

// A controller answers, but it does not have what was written.
func TestAControllerWithAnotherFile(t *testing.T) {
	p := newPlace(t)
	p.put("machines.d/linux-8.toml", "[node.linux-8]\nkind = \"linux\"\nreserve = { cpu = 1, ram = 1 }\n")
	p.put("machines.d/linux-9.toml", "[node.linux-9]\nkind = \"linux\"\nreserve = { cpu = 1, ram = 1 }\n[runner.linux-9]\nnode = \"linux-9\"\nlabels = [\"linux\"]\n")
	p.Restart(context.Background())
	p.other = true
	p.door()
	before := p.files()
	for _, q := range []Ask{
		{Want: Put, New: true, Machine: "win-2", Plan: planned("win-2", "windows", false)},
		{Want: Put, New: true, Machine: "win-2", Plan: planned("win-2", "windows", true)},
		{Want: Put, Machine: "linux-8", Plan: planned("linux-8", "linux", true)},
		{Want: Docker, Machine: "linux-9"},
		{Want: Remove, Machine: "linux-9"},
	} {
		p.refused(q, "the controller did not come back", "it runs, but not with this file")
		if q.Want == Remove { // it stays closed: see TestARemovalThatFails
			os.Remove(p.path(".linux-9.add"))
		}
		if after := p.files(); !maps.Equal(before, after) {
			t.Errorf("%s: %q", q.Want, after)
		}
	}
}

// The one who asks is gone in the middle: the change is brought to its end all the same.
func TestAChangeDoesNotEndWithTheOneWhoAsks(t *testing.T) {
	p := newPlace(t)
	ctx, stop := context.WithCancel(context.Background())
	p.starts = stop
	if a := p.Answer(ctx, Ask{Want: Put, New: true, Machine: "win-2", Plan: planned("win-2", "windows", true)}); !a.OK || p.running == nil || p.running.Tree("win-2") == nil || p.restarts != 1 {
		t.Errorf("%+v, %d restarts, %q", a, p.restarts, p.files())
	}
}

// A runner makes a machine open for jobs, and its agent can be there already. So its mark stands there before the runner, and the controller has
// closed it when it says that it knows the runner.
func TestTheMarkComesBeforeTheRunner(t *testing.T) {
	jobs := func(name string, fresh bool) Ask {
		return Ask{Want: Put, New: fresh, Machine: name, Plan: planned(name, "linux", true)}
	}
	p := newPlace(t)
	p.put("machines.d/linux-8.toml", "[node.linux-8]\nkind = \"linux\"\nreserve = { cpu = 1, ram = 1 }\n")
	p.Restart(context.Background())
	p.paused["linux-8"] = time.Now().Add(time.Hour) // of the owner, and it stays his
	p.notes()
	for _, q := range []Ask{jobs("win-2", true), jobs("linux-8", false)} {
		p.settled = nil
		p.ok(q)
		if len(p.settled) != 2 || p.settled[0] != "."+q.Machine+".add" || p.settled[1] != q.Machine+".toml" || p.machine(q.Machine).Open {
			t.Errorf("%s: written %q, %+v", q.Machine, p.settled, p.machine(q.Machine))
		}
	}
	if !slices.Equal(p.pauses, nil) || len(p.paused) != 1 {
		t.Errorf("asked for the pauses %q, paused %v", p.pauses, p.paused)
	}

	// An older controller would leave it open, so it gets no runner.
	p = newPlace(t)
	p.put("machines.d/linux-8.toml", "[node.linux-8]\nkind = \"linux\"\nreserve = { cpu = 1, ram = 1 }\n")
	p.Restart(context.Background())
	p.old, p.restarts = true, 0
	before := p.files()
	for _, q := range []Ask{jobs("win-2", true), jobs("linux-8", false)} {
		if a := p.ask(q); a.OK || !a.Back || !strings.Contains(a.Why, "it does not say that the machine is untested") {
			t.Errorf("%s: %+v", q.Machine, a)
		}
		if after := p.files(); !maps.Equal(before, after) {
			t.Errorf("%s: %q", q.Machine, after)
		}
	}
	if p.restarts != 4 {
		t.Errorf("%d restarts", p.restarts)
	}
	// A mark from before the change comes back with the way back.
	p.put("machines.d/.linux-8.add", `{"well":true}`)
	if a := p.ask(jobs("linux-8", false)); a.OK || p.files()[".linux-8.add"] != `{"well":true}` {
		t.Errorf("%+v, %q", a, p.files())
	}
	p.door()
	// It is only measured, so an older one is good enough.
	next := Ask{Want: Put, New: true, Machine: "win-2", Plan: planned("win-2", "windows", false)}
	if p.ok(next); p.files()[".win-2.add"] != "" {
		t.Errorf("%q", p.files())
	}
}

// The controller starts without the machine, so it forgets that it is paused, and then the file is put back. The pause is the owner's, and the
// machine stays closed whether he had one or not: nobody knows what has come of it.
func TestARemovalThatFails(t *testing.T) {
	const file = "[node.linux-9]\nkind = \"linux\"\nreserve = { cpu = 1, ram = 1 }\n[runner.linux-9]\nnode = \"linux-9\"\nlabels = [\"linux\"]\n"
	start := func(t *testing.T) *place {
		p := newPlace(t)
		p.door()
		p.put("machines.d/linux-9.toml", file)
		p.Restart(context.Background())
		p.restarts = 0
		p.slow = func(m *conf.Machines) bool { return m.Tree("linux-9") == nil }
		p.starts = func() {
			if p.files()[".linux-9.add"] == "" {
				t.Error("the controller starts, and the machine has no mark")
			}
		}
		return p
	}
	remove := Ask{Want: Remove, Machine: "linux-9"}
	hour := time.Now().Add(time.Hour)
	for name, was := range map[string]map[string]time.Time{"open": {}, "paused": {"linux-9": {}}, "paused for a time": {"linux-9": hour}, "it is over now": {"linux-9": time.Now().Add(time.Second)}} {
		p := start(t)
		p.paused = maps.Clone(was)
		p.refused(remove, "the file of linux-9 is back and the controller runs as before")
		want, had := was["linux-9"]
		until, has := p.paused["linux-9"]
		if name == "it is over now" {
			had = false
		}
		if has != had || until.IsZero() != want.IsZero() && has || until.Sub(want).Abs() > time.Minute && has || p.restarts != 2 {
			t.Errorf("%s: paused %v until %v, %d restarts", name, has, until, p.restarts)
		}
		if n := p.marked("linux-9"); n == nil || len(n.Ways) == 0 || p.machine("linux-9").Open {
			t.Errorf("%s: the mark is %+v", name, n)
		}
	}

	// What he has set meanwhile counts.
	p := start(t)
	p.paused["linux-9"] = time.Time{}
	starts := p.starts
	p.starts = func() {
		if starts(); p.restarts == 2 {
			p.later = func() { p.paused["linux-9"] = hour }
		}
	}
	p.refused(remove, "the file of linux-9 is back")
	if !p.paused["linux-9"].Equal(hour) {
		t.Errorf("paused until %v, asked for %q", p.paused["linux-9"], p.pauses)
	}

	// The controller does not take it.
	p = start(t)
	p.paused["linux-9"], p.mute = time.Time{}, true
	p.refused(remove, "the file of linux-9 is back", "your pause of linux-9 is lost: no answer. dmc pause linux-9 sets it again")

	// It needs longer than its time with the files from before too.
	p = start(t)
	p.paused["linux-9"], p.Back = time.Time{}, 3*time.Second
	var up time.Time
	p.starts = func() { up = time.Now().Add(p.Back + p.Back/5) }
	p.slow = func(m *conf.Machines) bool { return m.Tree("linux-9") == nil || time.Now().Before(up) }
	p.refused(remove, "with the files from before it does not answer either")
	if _, ok := p.paused["linux-9"]; !ok {
		t.Errorf("not paused, asked for %q", p.pauses)
	}

	// It works.
	p = start(t)
	p.slow, p.starts = nil, nil
	p.ok(remove)
	if len(p.files()) != 0 {
		t.Errorf("%q", p.files())
	}
}

// Whatever happens in the middle, a code comes only after the controller has closed the machine, and only the tested one opens.
func TestInviteAndOpen(t *testing.T) {
	const measured = "[node.linux-9]\nkind = \"linux\"\nreserve = { cpu = 1, ram = 1 }\n"
	const file = measured + "[runner.linux-9]\nnode = \"linux-9\"\nlabels = [\"linux\"]\n"
	start := func(t *testing.T, text string) (*place, string) {
		p := newPlace(t)
		address := p.door()
		p.put("machines.d/linux-9.toml", text)
		p.Restart(context.Background())
		return p, address
	}
	invite, open := Ask{Want: Invite, Machine: "linux-9", Kind: "linux"}, Ask{Want: Open, Machine: "linux-9"}
	is := func(p *place, what string, isOpen bool) {
		p.Helper()
		if m := p.machine("linux-9"); m.Open != isOpen || m.Untested == isOpen || (p.marked("linux-9") == nil) != isOpen {
			p.Errorf("%s: %+v, the mark is %+v", what, m, p.marked("linux-9"))
		}
	}

	p, address := start(t, file)
	p.pauses = nil
	a := p.ok(invite)
	is(p, "with a line", false)
	if j, err := pin.ReadJoin(a.Code); err != nil || j.Address != address || a.LeftS != 900 || a.Door != nil || a.Hash == "" {
		t.Errorf("the line: %v, %+v", err, a)
	}
	if k := p.ok(Ask{Want: Agree, Machine: "linux-9"}).Look; !k.Marked || !k.Well {
		t.Errorf("nobody has used the line: %+v", k)
	}
	p.ok(open)
	is(p, "a line that nobody has used", true)
	if err := p.join(a.Code); err == nil {
		t.Error("the line is still good")
	}

	// Somebody has used it. Only the one that was tested opens, and a second line changes nothing about that.
	a = p.ok(invite)
	if err := p.join(a.Code); err != nil {
		t.Fatal(err)
	}
	k := p.ok(Ask{Want: Agree, Machine: "linux-9"}).Look
	if !k.Marked || k.Well || k.Door == nil {
		t.Fatalf("somebody has joined: %+v", k)
	}
	if n := p.marked("linux-9"); len(n.Ways) == 0 || !n.Since.IsZero() {
		t.Errorf("the mark is %+v", n)
	}
	second := p.ok(invite)
	if n := p.marked("linux-9"); !n.Since.IsZero() {
		t.Errorf("a second line has changed the mark: %+v", n)
	}
	if a := p.ask(open); a.OK || a.Back || !strings.Contains(a.Why, "linux-9 is not tested, so it stays closed") {
		t.Errorf("%+v", a)
	}
	tested := p.tested("linux-9", time.Time{})
	if a := p.ask(tested); a.OK || a.Back || !strings.Contains(a.Why, "the key of linux-9 has changed since the test began") {
		t.Errorf("another one was tested: %+v", a)
	}
	is(p, "refused", false)
	if err := p.join(second.Code); err == nil {
		t.Error("the end of the line comes before everything else")
	}
	tested.Since = k.Door.Since
	if a := p.ok(tested); a.Door == nil || !a.Door.Since.Equal(k.Door.Since) {
		t.Errorf("%+v", a)
	}
	is(p, "tested", true)

	// Now it has a key. A line for it that nobody uses gives it back too.
	a = p.ok(invite)
	if n := p.marked("linux-9"); len(n.Ways) == 0 || !n.Since.Equal(k.Door.Since) || a.Door == nil {
		t.Errorf("the mark is %+v, %+v", n, a)
	}
	p.ok(open)
	is(p, "the same as before", true)
	p.ok(open) // it was typed again
	p.ok(Ask{Want: Unpin, Machine: "linux-9"})
	is(p, "without its key", false)
	if k := p.ok(Ask{Want: Agree, Machine: "linux-9"}).Look; k.Well || k.Door != nil {
		t.Errorf("it is not the one from before: %+v", k)
	}

	// The mark cannot be removed: a folder stands in its place.
	path := p.path(".linux-9.add")
	os.Remove(path)
	os.MkdirAll(filepath.Join(path, "x"), 0o700)
	p.refused(tested, "the key of linux-9 has changed")
	tested.Since = time.Time{}
	p.refused(tested, "linux-9 stays closed, because its mark cannot be removed")
	is(p, "it cannot be opened", false)
	os.RemoveAll(path)

	// One that is only measured takes no jobs, so there is nothing to test. See TestARunnerThatSomebodyWrites.
	p, _ = start(t, measured)
	a = p.ok(invite)
	if m := p.machine("linux-9"); m.Untested || !m.Open || p.marked("linux-9") == nil {
		t.Errorf("only measured, with a line: %+v", m)
	}
	if err := p.join(a.Code); err != nil {
		t.Fatal(err)
	}
	// Nothing is closed, so this is no refusal. But a runner can come, and nobody was told who has joined.
	told := open
	told.Told, told.Since = true, p.ok(open).Door.Since
	untold, another := told, told
	untold.Told, another.Since = false, told.Since.Add(-time.Second)
	for _, q := range []Ask{untold, another} {
		if p.ok(q); p.marked("linux-9") == nil {
			t.Errorf("the mark is gone with %+v", q)
		}
	}
	p.dumb, p.Back = 2, 10*time.Second // the controller has much to do
	p.ok(told)
	is(p, "only measured", true)
	p.ok(invite)
	p.ok(open)
	is(p, "only measured, and nobody has used the line", true)
	p.refused(Ask{Want: Invite, Machine: "win-7", Kind: "windows"}, "win-7 is not there any more")
	p.refused(Ask{Want: Open, Machine: "win-7"}, "win-7 is not there any more")

	// No code: the controller is older, or does not answer, or there is no program to give away.
	for what, c := range map[string]struct {
		breaks func(p *place)
		says   string
	}{
		"older":          {func(p *place) { p.old = true }, "the controller did not close linux-9 within 1s: it runs, but it does not say that the machine is untested"},
		"no answer":      {func(p *place) { p.slow = func(*conf.Machines) bool { return true } }, "the controller does not say what it has of linux-9: the controller does not run here"},
		"no program":     {func(p *place) { os.Remove(filepath.Join(p.dir, "agents", "agent-linux")) }, "the door has no agent for linux to give away"},
		"another folder": {func(p *place) { p.running.Sched.Machines = p.running.Sched.Machines[:1] }, "it does not have linux-9 of machines.d/linux-9.toml yet"},
	} {
		p, _ := start(t, file)
		before := p.ok(invite) // a line that is good
		p.ok(open)
		c.breaks(p)
		if a := p.ask(invite); a.OK || a.Code != "" || !strings.Contains(a.Why, c.says) {
			t.Errorf("%s: %+v", what, a)
		}
		if differs := what == "another folder"; (p.marked("linux-9") != nil) != differs || p.join(before.Code) == nil {
			t.Errorf("%s: it was well, and is not any more: %q", what, p.files())
		}
	}
}

// The PC goes back only when it hears that the files did.
func TestWhetherTheFilesAreBack(t *testing.T) {
	p := newPlace(t)
	put := Ask{Want: Put, New: true, Machine: "win-2", Plan: planned("win-2", "windows", true)}
	p.refuses = func(m *conf.Machines) bool { return m.Tree("win-2") != nil }
	if a := p.ask(put); a.OK || !a.Back {
		t.Errorf("after the way back: %+v", a)
	}
	if a := p.ask(Ask{Want: Put, Machine: "win-2"}); a.OK || !a.Back {
		t.Errorf("before anything was done: %+v", a)
	}

	// The folder fails after the rename: the new file stands there, and must not stay.
	old := settle
	defer func() { settle = old }()
	fails := 1
	settle = func(folder string) error {
		if _, err := os.Stat(p.path("win-2.toml")); err != nil {
			return nil // that was the mark
		}
		if fails--; fails >= 0 {
			return errors.New("input/output error")
		}
		return nil
	}
	restarts := p.restarts
	if a := p.ask(put); a.OK || !a.Back || !strings.Contains(a.Why, "nothing was changed") || len(p.files()) != 0 || p.restarts != restarts {
		t.Errorf("%+v, %q, %d restarts", a, p.files(), p.restarts-restarts)
	}
	fails = 1000 // the way back says the same, but it has done its work
	if a := p.ask(put); a.OK || !a.Back || len(p.files()) != 0 {
		t.Errorf("%+v, %q", a, p.files())
	}
	// Already the mark cannot be written, or so it says.
	settle = func(string) error { return errors.New("input/output error") }
	if a := p.ask(put); a.OK || !a.Back || !strings.Contains(a.Why, "nothing was changed") || len(p.files()) != 0 || p.restarts != restarts {
		t.Errorf("%+v, %q, %d restarts", a, p.files(), p.restarts-restarts)
	}
	// It cannot be put back: a folder stands in its place.
	settle = func(string) error {
		path := p.path("win-2.toml")
		if i, err := os.Stat(path); err != nil {
			return nil
		} else if !i.IsDir() {
			os.Remove(path)
			os.MkdirAll(filepath.Join(path, "x"), 0o700)
		}
		return errors.New("input/output error")
	}
	if a := p.ask(put); a.OK || a.Back || strings.Contains(a.Why, "nothing was changed") || !strings.Contains(a.Why, "cannot be put back") {
		t.Errorf("%+v", a)
	}
	if p.marked("win-2") == nil {
		t.Error("its runner can stay, and nobody has tested it")
	}
}

// An ID that a machine had does not come to mean another one, also when it was the highest.
func TestAnIDIsNotGivenTwice(t *testing.T) {
	p := newPlace(t)
	p.door()
	win := planned("win-2", "windows", true)
	win.WSL = true
	p.ok(Ask{Want: Put, New: true, Machine: "win-2", Plan: win})
	p.ok(Ask{Want: Remove, Machine: "win-2"})
	if k := p.ok(Ask{Want: Look, Machine: "win-3"}).Look; k.Next != [2]string{"m6", "m7"} {
		t.Errorf("the next IDs are %q", k.Next)
	}
	// One that somebody has written, and that dmc has not seen before the removal.
	p.put("machines.d/win-9.toml", "[node.win-9]\nid = \"m9\"\nkind = \"linux\"\nreserve = { cpu = 1, ram = 1 }\n")
	p.ok(Ask{Want: Remove, Machine: "win-9"})
	if k := p.ok(Ask{Want: Look, Machine: "win-3"}).Look; k.Next != [2]string{"m10", "m11"} {
		t.Errorf("the next IDs are %q", k.Next)
	}
	// Somebody can also set it.
	p.put("machines.d/"+lastName, "m40\n")
	if k := p.ok(Ask{Want: Look, Machine: "win-3"}).Look; k.Next[0] != "m41" {
		t.Errorf("the next IDs are %q", k.Next)
	}
}

// What the PC has to know before it cuts anything: dmc will not be able to take the machine out.
func TestWhatIsLeftToTheOwner(t *testing.T) {
	p := newPlace(t)
	p.door()
	const node = "[node.NAME]\nkind = \"linux\"\nreserve = { cpu = 1, ram = 1 }\n"
	p.put("machines.d/linux-2.toml", strings.ReplaceAll(node, "NAME", "linux-2")+"[runner.linux-1b]\nnode = \"linux-1\"\nlabels = [\"linux\"]\n")
	p.put("machines.d/two.toml", strings.ReplaceAll(node, "NAME", "a")+strings.ReplaceAll(node, "NAME", "b"))
	p.put("machines.d/c.toml", strings.ReplaceAll(node, "NAME", "c"))
	p.put("machines.d/d.toml", strings.ReplaceAll(node, "NAME", "d"))
	p.put("machines.d/f.toml", strings.ReplaceAll(node, "NAME", "f")+"[runner.f]\nnode = \"f\"\nlabels = [\"linux\"]\n")
	p.put("machines.d/e.toml", "[runner.d]\nnode = \"d\"\nlabels = [\"linux\"]\n")
	before := p.files()
	for name, want := range map[string]string{
		"linux-1": "linux-1 stands in machines.toml, which dmc does not change",
		"linux-2": "machines.d/linux-2.toml also has [runner.linux-1b] of linux-1, so dmc does not remove it",
		"a":       "machines.d/two.toml also has b, so dmc does not remove it",
		"c":       "",
		"f":       "",
		"d":       "without machines.d/d.toml the configuration cannot be used",
	} {
		k := p.ok(Ask{Want: Look, Machine: name}).Look
		if (k.ByHand == "") != (want == "") || !strings.Contains(k.ByHand, want) {
			t.Errorf("%s: %q", name, k.ByHand)
		}
		// Its key goes, and it can have a way over ssh too: only one that dmc takes out is closed for that.
		if p.ok(Ask{Want: Unpin, Machine: name}); (p.marked(name) != nil) != (want == "") {
			t.Errorf("%s: the mark is %+v", name, p.marked(name))
		}
		if want != "" {
			p.refused(Ask{Want: Remove, Machine: name}, want, "When no job has a seat", "systemctl --user restart")
		}
	}
	os.Remove(p.path(".c.add"))
	os.Remove(p.path(".f.add"))
	if after := p.files(); p.restarts != 0 || len(after) != len(before) || after["linux-2.toml"] != before["linux-2.toml"] {
		t.Errorf("%d restarts, %q", p.restarts, after)
	}
}

// A file keeps the controller from starting, and the one who wrote it is gone.
func TestRemovingWithoutAController(t *testing.T) {
	p := newPlace(t)
	p.door()
	p.ok(Ask{Want: Put, New: true, Machine: "win-2", Plan: planned("win-2", "windows", true)})
	p.refuses = func(m *conf.Machines) bool { return m.Tree("win-2") != nil }
	p.Restart(context.Background())
	p.refused(Ask{Want: Put, New: true, Machine: "win-3", Plan: planned("win-3", "windows", false)}, "nothing was changed")
	p.ok(Ask{Want: Remove, Machine: "win-2"})
	if p.running == nil || len(p.files()) != 0 {
		t.Errorf("runs %v, %q", p.running != nil, p.files())
	}
	// One that runs without the service is not taken for that.
	p.refuses = nil
	p.ok(Ask{Want: Put, New: true, Machine: "win-2", Plan: planned("win-2", "windows", true)})
	p.foreign, p.restarts = true, 0
	p.refused(Ask{Want: Remove, Machine: "win-2"}, "does not run as the user service", "; the file of win-2 was not changed, and its mark stays")
	if p.restarts != 0 || p.files()["win-2.toml"] == "" {
		t.Errorf("%d restarts, %q", p.restarts, p.files())
	}
}

// A machine that somebody has named otherwise than dmc would can be marked too, for dmc agent remove. Never one whose name leads elsewhere.
func TestTheNameOfAMark(t *testing.T) {
	p := newPlace(t)
	if err := p.mark("Big-Box", note{}); err != nil || p.files()[".Big-Box.add"] != "{}\n" {
		t.Errorf("%v, %q", err, p.files())
	}
	for _, name := range []string{"../x", "a/b", `a\b`} {
		if err := p.mark(name, note{}); err == nil {
			t.Errorf("a mark for %q", name)
		}
	}
	p.put("machines.d/.linux-1.add", "no JSON")
	if n := p.marked("linux-1"); n == nil || len(n.Ways) > 0 {
		t.Errorf("one that is broken: %+v", n)
	}
}

// The time that the controller has is a part of what the owner was promised.
func TestTheUsualPlaces(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "APPDATA", "XDG_RUNTIME_DIR", "LOCALAPPDATA"} {
		t.Setenv(name, dir)
	}
	s, err := Here("9.9.9")
	if err != nil {
		t.Fatal(err)
	}
	if s.Back != 20*time.Second || !strings.HasSuffix(filepath.ToSlash(s.Agents), "/.local/share/dmc-door/agents") {
		t.Errorf("%+v", s)
	}
}
