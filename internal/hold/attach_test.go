package hold

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
)

// back is a dmc attach.
func (p *place) back(q Request) *caller {
	return p.begin(Attach, Asked{Request: Request{Name: q.Name}, Dial: p.dial})
}

// ask is a dmc stop.
func (p *place) ask(q Request) *caller {
	return p.begin(Stop, Asked{Request: Request{Name: q.Name}, Dial: p.dial})
}

// leaves is the death of a dmc run: its ssh goes with it.
func (p *place) leaves(c *caller, q Request) {
	p.t.Helper()
	c.Leave()
	if e := <-c.end; e.What != Left || !e.Seen {
		p.t.Fatalf("%+v", e)
	}
	until(p.t, "the holder to see it", func() bool { r, err := readRecord(p.record(q)); return err == nil && !r.Cut.IsZero() })
}

// gate is a way that can be shut for one caller alone.
type gate struct {
	p    *place
	shut atomic.Bool
}

func (g *gate) dial(ctx context.Context) (io.ReadWriteCloser, error) {
	c, err := g.p.dial(ctx)
	if err == nil && g.shut.Load() {
		c.(*wireTap).kill()
	}
	return c, err
}

// The dmc run is gone in the middle. Who comes back gets all of it from the beginning, also when that line breaks too, and then the output
// goes. Whoever comes after that is told the exit code, and that the rest was fetched.
func TestAttach(t *testing.T) {
	t.Parallel()
	const size = 20 << 20
	p := newPlace(t, nil)
	want := sum(noise(size))
	q := newRequest(p.do("echo", "7", "2s")) // so it still lives when the dmc run goes
	c := p.call(q, noise(size))
	until(t, "all of stdin to go", func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.eof && len(c.in) == 0 })
	time.Sleep(200 * time.Millisecond) // the word that there is no more
	p.leaves(c, q)

	b := p.back(q)
	until(t, "the output", func() bool { return len(b.out.String()) > 5<<20 })
	p.last().kill()
	if e := b.ends(Ended, 7); !e.Started {
		t.Errorf("%+v", e)
	}
	if sum(strings.NewReader(b.out.String())) != want || strings.Count(b.err.String(), "\n") != 20000 {
		t.Errorf("%d bytes and %d lines are not what it has printed", len(b.out.String()), strings.Count(b.err.String(), "\n"))
	}
	if strings.Contains(b.notes.String(), "stdin") {
		t.Error("the person was told: ", b.notes.String())
	}
	until(t, "the output to go", func() bool { return p.gone(q) })
	if e := p.back(q).ends(Lost, 7); !e.Past {
		t.Errorf("%+v", e)
	}
}

// While a dmc run is there nobody takes its place. When it comes back after somebody has, it is told so and ends, and nothing runs twice.
func TestAttachWhileItLives(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	way := &gate{p: p}
	q := newRequest(p.do("tick", p.path("ticks")))
	c := p.begin(Start, Asked{Request: q, Dial: way.dial, In: strings.NewReader("")})
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	if e := p.back(q).ends(Refused, 0); !e.Held || e.Code != 5 || e.Never || e.Else {
		t.Errorf("%+v", e)
	}
	n := len(c.out.String())
	until(t, "the dmc run to go on", func() bool { return len(c.out.String()) > n })

	way.shut.Store(true)
	p.lines[0].kill()
	until(t, "the note", func() bool { return strings.Contains(c.notes.String(), "goes on over there") })
	b := p.back(q)
	until(t, "the output", func() bool { return b.out.String() != "" })
	way.shut.Store(false)
	if e := c.ends(Refused, 0); !e.Else || e.Code != 75 || e.Never || e.Held {
		t.Errorf("%+v", e)
	}
	n = len(b.out.String())
	until(t, "the attach to go on", func() bool { return len(b.out.String()) > n })
	// Another one in its place, and then the first one comes back.
	again := q
	again.Want, again.Key, again.Again = wantAttach, "of one before", true
	if s := hears(t, p.talk(again)); s.What != Refused || !s.Else {
		t.Errorf("%+v", s)
	}
	b.Stop()
	b.Stop()
	if e := <-b.end; e.What != Ended || e.Exit == 0 {
		t.Errorf("%+v", e)
	}
	if n := strings.Count(p.read("ticks"), "pid"); n != 1 {
		t.Errorf("it was started %d times", n)
	}
}

// slow is a stdin of which a part has come.
type slow struct {
	first io.Reader
	stop  chan struct{}
}

func (s *slow) Read(b []byte) (int, error) {
	n, err := s.first.Read(b)
	if err == nil {
		return n, nil
	}
	<-s.stop
	return 0, io.EOF
}

func TestAttachStdin(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	open := make(chan struct{})
	t.Cleanup(func() { close(open) })

	// Half of a script has come. To say that this was all would run it to its middle.
	q := newRequest(p.do("echo", "0"))
	c := p.call(q, &slow{strings.NewReader("rm old"), open})
	until(t, "the first half", func() bool { return c.out.String() == "rm old" })
	p.leaves(c, q)
	for range 2 {
		if e := p.back(q).ends(Refused, 0); e.Code != 5 || e.Held || e.Never || !strings.Contains(e.Why, "dmc stop "+q.Job) {
			t.Errorf("%+v", e)
		}
	}
	if s := p.state(q); s != running {
		t.Error("it is ", s)
	}
	p.ask(q).Wait()
	b := p.back(q)
	if e := <-b.end; e.What != Ended || e.Exit == 0 || b.out.String() != "rm old" {
		t.Errorf("%+v with %q", e, b.out.String())
	}

	// Nothing has come, as from a pipe that nobody closes. That counts as empty.
	q = newRequest(p.do("echo", "7"))
	c = p.call(q, &slow{strings.NewReader(""), open})
	until(t, "the command", func() bool { return strings.Contains(c.err.String(), "line 9 ") })
	p.leaves(c, q)
	b = p.back(q)
	b.ends(Ended, 7)
	if !strings.Contains(b.notes.String(), "nothing had come of the stdin of "+q.Job) {
		t.Error("the person was told: ", b.notes.String())
	}

	// The command has closed its stdin, so nobody misses the rest.
	h := Options{Times: DefaultTimes()}.holder(t.TempDir(), record{})
	h.begun, h.tree, h.in.got, h.in.shut = true, still{}, 5, true
	if no := h.refuse(Request{Want: wantAttach, Key: "x"}); no != nil || h.caller != "x" {
		t.Errorf("%+v", no)
	}
}

// Nobody is there when it ends: by itself, by the limit, or with its holder. All that it has printed comes, and the reason.
func TestAttachAfterTheEnd(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	q := newRequest(p.do("clean", p.path("one"), "3"))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return c.out.String() != "" })
	p.leaves(c, q)
	p.ask(q).ends(Ended, 3)
	until(t, "the holder to go", func() bool { return !isAlive(p.pid(q)) })
	b := p.back(q)
	if e := b.ends(Ended, 3); b.out.String() != "ready cleaned" || !e.Started || e.Asked != 1 || e.Limit != 0 {
		t.Errorf("%+v, %q", e, b.out.String())
	}
	until(t, "the output to go", func() bool { return p.gone(q) })

	q = newRequest(p.do("tick", p.path("ticks")))
	c = p.call(q, nil)
	until(t, "the command", func() bool { return strings.Count(c.out.String(), "tick") > 5 })
	p.leaves(c, q)
	h, err := os.FindProcess(p.pid(q))
	if err != nil {
		t.Fatal(err)
	}
	h.Kill()
	b = p.back(q)
	if e := b.ends(Lost, 0); e.Past || e.Why == "" || strings.Count(b.out.String(), "tick") < 5 {
		t.Errorf("%+v, %q", e, b.out.String())
	}
	if e := p.back(q).ends(Lost, 0); e.Past { // the next one hears the same, without the output
		t.Errorf("%+v", e)
	}

	p.file("agent.toml", "job_suspend_after = \"0\"\njob_end_after = \"1s\"")
	q = newRequest(p.do("clean", p.path("two"), "0"))
	c = p.call(q, nil)
	until(t, "the command", func() bool { return c.out.String() != "" })
	c.Leave()
	until(t, "the end", func() bool { return p.state(q) == Ended })
	b = p.back(q)
	if e := b.ends(Ended, 0); e.Limit != 1 || b.out.String() != "ready cleaned" {
		t.Errorf("%+v, %q", e, b.out.String())
	}
}

// The request of the dmc run is still on its way when somebody else says that nothing was started. After that nothing is.
func TestAttachBeforeTheStart(t *testing.T) {
	t.Parallel()
	for word, start := range map[string]func(Asked) *Call{"attach": Attach, "stop": Stop} {
		p := newPlace(t, nil)
		q := newRequest(p.do("exit", "7", p.path("ran")))
		q.Want = wantRun
		if _, fresh, _, err := options(p.base, p.s).place(q); err != nil || !fresh {
			t.Fatal(fresh, err)
		}
		if e := p.begin(start, Asked{Request: Request{Name: q.Name}, Dial: p.dial}).ends(Refused, 0); !e.Never || e.Code != 4 || e.Started {
			t.Errorf("%s: %+v", word, e)
		}
		if e := p.call(q, nil).ends(Refused, 0); !e.Never || p.read("ran") != "" {
			t.Errorf("%s: %+v, and it has run: %q", word, e, p.read("ran"))
		}
		q.Job += "0" // of this one nothing is known
		if e := p.begin(start, Asked{Request: Request{Name: q.Name}, Dial: p.dial}).ends(Refused, 0); e.Never || e.Code != 69 || e.Why != "nothing is known of "+q.Job+" on this computer yet" {
			t.Errorf("%s: %+v", word, e)
		}
	}
}

// The message of a dmc stop leaves the dmc run where it is.
func TestStop(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	q := newRequest(p.do("clean", p.path("state"), "3", "300ms"))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return c.out.String() != "" })
	s := p.ask(q)
	c.ends(Ended, 3)
	if c.out.String() != "ready cleaned" || p.count() != 2 || !strings.Contains(c.notes.String(), "has to end: somebody has typed dmc stop") {
		t.Errorf("%q over %d connections, and the person was told: %s", c.out.String(), p.count(), c.notes.String())
	}
	if e := <-s.end; !e.Held || e.What != Ended && !e.Past || e.Exit != 3 {
		t.Errorf("%+v", e)
	}
	// It is over: there is nothing to end any more.
	if e := p.ask(q).ends(Lost, 3); !e.Past {
		t.Errorf("%+v", e)
	}
}

// The dmc run goes while the command still has its time to clean up. So at the end nobody has the output.
func TestStopAndTheCallerGoes(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	q := newRequest(p.do("deaf", p.path("ticks")))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	s := p.ask(q)
	until(t, "the message", func() bool { return strings.Contains(c.notes.String(), "dmc stop") })
	p.leaves(c, q)
	if e := s.ends(Ended, killed); e.Held {
		t.Errorf("%+v", e)
	}
	if p.state(q) != Ended {
		t.Error("the record is ", p.state(q))
	}
}

// One that does not listen has its time to clean up. A message that is said again because its answer was cut does not make that shorter, and
// a second dmc stop does.
func TestStopTwice(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	for i, twice := range []bool{false, true} {
		ticks := "ticks" + string(rune('0'+i))
		q := newRequest(p.do("deaf", p.path(ticks)))
		c := p.call(q, nil)
		until(t, "the command", func() bool { return p.dots(ticks) > 0 })
		at := time.Now()
		p.ask(q)
		until(t, "the message", func() bool { return strings.Contains(c.notes.String(), "dmc stop") })
		if twice {
			p.ask(q)
		} else {
			p.last().kill()
		}
		c.ends(Ended, killed)
		if took := time.Since(at); twice == (took > 1500*time.Millisecond) || !twice && took < 1800*time.Millisecond {
			t.Errorf("twice %v: ended after %v", twice, took)
		}
	}
}

// A suspended command wakes for it, cleans up, and is not suspended again in the meantime.
func TestStopSuspended(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.file("agent.toml", "job_suspend_after = \"0\"")
	q := newRequest(p.do("clean", p.path("state"), "3", "700ms"))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return c.out.String() != "" })
	c.Leave()
	until(t, "the suspension", func() bool { return p.state(q) == suspended })
	if e := p.ask(q).ends(Ended, 3); e.Held {
		t.Errorf("%+v", e)
	}
	if !strings.HasSuffix(p.read("state"), "cleaned\n") {
		t.Errorf("%q", p.read("state"))
	}
	p.back(q).ends(Ended, 3)
}

// A Ctrl-C of the one before is not counted for the one who comes back: its own first one still says something.
func TestAttachCtrlC(t *testing.T) {
	t.Parallel()
	p := newPlace(t, func(s *setup) { s.Times.Grace = 15 * time.Second })
	q := newRequest(p.do("deaf", p.path("ticks")))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	c.Stop()
	until(t, "the wish to arrive", func() bool {
		l := p.talk(Request{Want: wantBack, Name: q.Name, Key: q.Key})
		defer l.close()
		return hears(t, l).Stops == 1
	})
	p.leaves(c, q)
	b := p.back(q)
	until(t, "the output", func() bool { return b.out.String() != "" })
	at := time.Now()
	b.Stop()
	b.ends(Ended, killed)
	if took := time.Since(at); took > 5*time.Second {
		t.Errorf("it took %v", took)
	}
}

// What stands in the record while nobody is connected, for those who look.
func TestWhatBecomesOfIt(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	now := func(q Request) record {
		r, _ := readRecord(p.record(q))
		return r
	}
	about := func(what string, at time.Time, want time.Time) {
		t.Helper()
		if at.IsZero() || at.Sub(want).Abs() > 3*time.Second || at.Location() != time.UTC || at.Nanosecond() != 0 {
			t.Errorf("%s is %v, want about %v", what, at, want)
		}
	}
	p.file("agent.toml", "job_suspend_after = \"1h\"\njob_end_after = \"2h\"")
	q := newRequest(p.do("tick", p.path("ticks")))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	if r := now(q); r.alone != (alone{}) {
		t.Errorf("somebody is connected: %+v", r)
	}
	// Also then it is known whether it would be suspended.
	p.file("names", "docker")
	until(t, "it to stay", func() bool { return now(q).alone == (alone{Stays: true}) })
	p.file("names", "")
	until(t, "it not to stay", func() bool { return now(q).alone == (alone{}) })
	p.reachable(false)
	p.last().kill()
	until(t, "the cut", func() bool { return !now(q).Cut.IsZero() })
	cut := time.Now()
	r := now(q)
	about("cut", r.Cut, cut)
	about("suspends", r.Suspends, cut.Add(time.Hour))
	if !r.Ends.IsZero() || r.State != running {
		t.Errorf("%+v", r)
	}

	// Something whose work is elsewhere, and then no more.
	p.file("names", "docker")
	until(t, "no suspension", func() bool { r := now(q); return r.Suspends.IsZero() && !r.Cut.IsZero() })
	p.file("names", "")
	until(t, "a suspension", func() bool { return !now(q).Suspends.IsZero() })

	p.file("agent.toml", "job_suspend_after = \"never\"")
	until(t, "never", func() bool { r := now(q); return r.Suspends.IsZero() && !r.Cut.IsZero() })
	p.file("agent.toml", "job_suspend_after = \"0\"\njob_end_after = \"2h\"")
	until(t, "the suspension", func() bool { return now(q).State == suspended })
	r = now(q)
	about("cut", r.Cut, cut)
	until(t, "the end to count", func() bool { return !now(q).Ends.IsZero() })
	about("ends", now(q).Ends, r.Since.Add(2*time.Hour))
	if !r.Suspends.IsZero() {
		t.Errorf("%+v", r)
	}
	p.file("agent.toml", "job_suspend_after = \"0\"\njob_end_after = \"5h\"")
	until(t, "another end", func() bool { return now(q).Ends.After(time.Now().Add(4 * time.Hour)) })
	if again := now(q); again.Since != r.Since || again.State != suspended {
		t.Errorf("%+v, and then %+v", r, again)
	}
	p.file("agent.toml", "job_suspend_after = \"0\"\njob_end_after = \"never\"")
	until(t, "no end", func() bool { return now(q).Ends.IsZero() })
	p.reachable(true)
	until(t, "the line", func() bool { r := now(q); return r.State == running && r.alone == (alone{}) })

	p.file("agent.toml", "job_suspend_after = \"1h\"")
	p.leaves(c, q)
	p.ask(q).Wait()
	if r := now(q); r.State != Ended || r.alone != (alone{}) {
		t.Errorf("after its end: %+v", r)
	}

	// A computer that cannot suspend.
	p = newPlace(t, func(s *setup) { s.Firm = true })
	p.file("agent.toml", "job_suspend_after = \"500ms\"")
	q = newRequest(p.do("tick", p.path("ticks")))
	c = p.call(q, nil)
	until(t, "it to know that", func() bool { return now(q).alone == (alone{Stays: true}) })
	p.leaves(c, q)
	until(t, "the cut", func() bool { r := now(q); return !r.Cut.IsZero() && r.Suspends.IsZero() && r.Stays })
}

// A time in the file that has not stood there for long does not count, and is not shown.
func TestShowOnlyWhatCounts(t *testing.T) {
	t.Parallel()
	o := Options{Config: filepath.Join(t.TempDir(), "agent.toml"), Times: DefaultTimes()}
	h := o.holder(t.TempDir(), record{State: suspended})
	write := func(want bool) { // as keeps does
		t.Helper()
		if len(h.dirty) == 0 {
			t.Error("nothing is to be written")
		} else if <-h.dirty; (h.save() == nil) != want {
			t.Error("it was written: ", !want)
		}
	}
	h.begun, h.tree, h.frozen = true, still{}, true
	h.since = clock() - time.Minute // no more: the clock starts with the computer
	h.heard = h.since
	h.mu.Lock()
	h.show()
	h.mu.Unlock()
	was := h.rec.Ends
	if d := time.Until(was); d < 22*time.Hour || d > 24*time.Hour {
		t.Fatal(was)
	}
	os.WriteFile(o.Config, []byte("job_suspend_after = \"30s\"\njob_end_after = \"never\""), 0o600)
	if h.look(); !h.rec.Ends.Equal(was) {
		t.Errorf("%v after one look", h.rec.Ends)
	}
	h.endAt -= o.Times.Sure
	if h.look(); !h.rec.Ends.IsZero() {
		t.Errorf("%v, and there is no end", h.rec.Ends)
	}
	// It is not suspended while it is on its way to its end, and that is not shown either.
	h.frozen, h.times.Suspend, h.heard = false, time.Hour, clock()
	if a := h.left(); a.Suspends.IsZero() {
		t.Errorf("%+v", a)
	}
	h.st.Asked = 1
	if a := h.left(); !a.Suspends.IsZero() || a.Cut.IsZero() {
		t.Errorf("%+v, and it was asked to end", a)
	}
	h.st.Asked, h.frozen, h.times.Suspend = 0, true, conf.DefaultJobTimes().Suspend
	// What could not be written comes later.
	write(true)
	os.Mkdir(filepath.Join(h.dir, stuck), 0o700)
	h.line = &line{}
	h.look()
	write(false)
	os.Remove(filepath.Join(h.dir, stuck))
	if h.look(); len(h.dirty) > 0 {
		t.Error("it is tried again at once")
	}
	h.again = 0
	h.look()
	write(true)
	if r, err := readRecord(h.dir); err == nil || r.alone != (alone{}) { // this record has no number of the language
		t.Errorf("%v: %+v", err, r)
	}
}

// The caller was told that nothing runs and nothing will, and the disk does not take that. Until it does the holder stays: the record still
// says that the next one may start it.
func TestHoldRefusedAndNotWritten(t *testing.T) {
	t.Parallel()
	p := newPlace(t, func(s *setup) { s.Bare, s.Stuck = true, true })
	q := newRequest(p.do("exit", "0", p.path("ran")))
	if e := p.call(q, nil).ends(Refused, 0); !e.Never {
		t.Fatalf("%+v", e)
	}
	if s := staysUntilWritten(t, p, q); s.What != Refused || !s.Never {
		t.Errorf("%+v", s)
	}
	// Its program is not there. It can come later, and must not be started then.
	p = newPlace(t, func(s *setup) { s.Stuck = true })
	q = newRequest([]string{p.path("no-program")})
	if e := p.call(q, nil).ends(Ended, 0); e.Unable != 127 {
		t.Fatalf("%+v", e)
	}
	if s := staysUntilWritten(t, p, q); s.What != Lost || !s.Past {
		t.Errorf("%+v", s)
	}
}

// staysUntilWritten sees the holder stay while the disk is full, and returns what the same request hears when that is over.
func staysUntilWritten(t *testing.T, p *place, q Request) State {
	t.Helper()
	for end := time.Now().Add(500 * time.Millisecond); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if free, err := lock(p.record(q)); !errors.Is(err, errBusy) {
			if err == nil {
				free()
			}
			t.Fatalf("the record says %s, and nobody has it: %v", p.state(q), err)
		}
	}
	os.Remove(filepath.Join(p.record(q), stuck))
	until(t, "the record", func() bool { return p.gone(q) && !isAlive(p.pid(q)) })
	q.Want = wantRun
	return hears(t, p.talk(q))
}

// Somebody has removed job.json, or has put a file in the place of the folder. Nobody waits for that to change.
func TestReachWithoutARecord(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	for _, file := range []bool{false, true} {
		q := newRequest(p.do("exit", "0", p.path("ran")))
		q.Want = wantRun
		if _, fresh, _, err := options(p.base, p.s).place(q); err != nil || !fresh {
			t.Fatal(fresh, err)
		}
		err := os.Remove(filepath.Join(p.record(q), fileJob))
		if file {
			os.RemoveAll(p.record(q))
			err = os.WriteFile(p.record(q), nil, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, q.Want = range []string{wantRun, wantBack, wantAttach, wantStop} {
			at := time.Now()
			s := hears(t, p.talk(q))
			if s.What != Refused || s.Code != 69 || s.Never || !strings.Contains(s.Why, p.record(q)) || time.Since(at) > 5*time.Second {
				t.Errorf("%s: %+v after %v", q.Want, s, time.Since(at))
			}
		}
	}
	if p.read("ran") != "" {
		t.Error("it was started")
	}
}

// The disk is full while nobody is connected. Who comes back is told, and when there is room it goes on.
func TestAttachFull(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	q := newRequest(p.do("lines", "2000"))
	c := p.call(q, nil)
	until(t, "the first lines", func() bool { return strings.Contains(c.out.String(), "line 9\n") })
	p.leaves(c, q)
	p.file("full", "")
	b := p.back(q)
	until(t, "the note", func() bool { return strings.Contains(b.notes.String(), "for the output of "+q.Job) })
	time.Sleep(200 * time.Millisecond)
	os.Remove(p.path("full"))
	b.ends(Ended, 7)
	if got := strings.Split(b.out.String(), "\n"); len(got) != 2001 || got[1999] != "line 1999" {
		t.Errorf("%d lines", len(got))
	}

	// And who only wants it to end need not make room for that. There is room again only for its record.
	q = newRequest(p.do("lines", "2000"))
	c = p.call(q, nil)
	until(t, "the first lines", func() bool { return strings.Contains(c.out.String(), "line 9\n") })
	p.leaves(c, q)
	p.file("full", "")
	time.Sleep(100 * time.Millisecond)
	if e := p.ask(q).Wait(); e.What != Ended || e.Exit == 0 {
		t.Errorf("%+v", e)
	}
	os.Remove(p.path("full"))
	b = p.back(q)
	if e := <-b.end; e.What != Ended || !e.Short || !strings.Contains(b.out.String(), "line 9\n") {
		t.Errorf("%+v", e)
	}
}

// setMade changes when a command was placed: the list is in that order.
func setMade(t *testing.T, o Options, n Name, at time.Time) {
	t.Helper()
	w, err := readWhere(filepath.Join(o.seat(n), whereFile(n.Step)))
	if err != nil {
		t.Fatal(err)
	}
	w.Made = at
	if err := save(o.seat(n), whereFile(n.Step), w); err != nil {
		t.Fatal(err)
	}
}

func TestList(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	o := options(p.base, p.s)
	at := time.Now().UTC().Truncate(time.Second)
	keep := func(n Name, state string, age time.Duration, end *State) {
		t.Helper()
		if _, fresh, _, err := o.place(Request{Name: n, Key: "secret-key", Want: wantRun}); err != nil || !fresh {
			t.Fatal(fresh, err)
		}
		r := record{Hold: Language, Name: n, Key: "secret-key", Made: at.Add(-age), State: state, End: end}
		if err := r.write(o.record(n)); err != nil {
			t.Fatal(err)
		}
		setMade(t, o, n, r.Made)
	}
	keep(Name{"j7-x", "j7", "sb"}, wasTaken, time.Hour, &State{What: Ended, Exit: 4})
	keep(Name{"j7-x", "j7", "sa"}, running, time.Minute, nil)
	keep(Name{"other", "j7", ""}, Ended, 2*time.Hour, &State{What: Ended})
	keep(Name{"j7-x", "j71", ""}, running, 0, nil)
	keep(Name{"j7-x", "j7", "sc"}, running, 0, nil)
	broken := filepath.Join(o.record(Name{"j7-x", "j7", "sc"}), fileJob)
	os.WriteFile(broken, []byte(`{"hold":2}`), 0o600)
	names := func(n Name, dial func(context.Context) (io.ReadWriteCloser, error)) string {
		t.Helper()
		e := p.begin(List, Asked{Request: Request{Name: n}, Dial: dial}).ends(Listed, 0)
		var all []string
		for _, f := range e.Found {
			text := Title(f, e.Found) + " " + f.State
			if f.End != nil {
				text = End{State: *f.End}.Words(Title(f, e.Found))
			}
			if f.Wrong != "" {
				text = "wrong"
				if !strings.Contains(f.Wrong, broken) || !strings.Contains(f.Wrong, "version 2") {
					t.Error(f.Wrong)
				}
			}
			all = append(all, text)
		}
		return strings.Join(all, "; ")
	}
	const fetched = "step 1 of 3 of j7 has ended with exit code 4, and what it has printed was fetched before"
	const want = fetched + "; step 2 of 3 of j7 running; wrong"
	if got := names(Name{Project: "j7-x", Job: "j7"}, p.dial); got != want {
		t.Errorf("%s\nwant %s", got, want)
	}
	if got := names(Name{Job: "j7"}, Here(o)); got != "j7 has ended with exit code 0; "+want {
		t.Error(got)
	}
	if got := names(Name{Project: "none", Job: "j7"}, p.dial); got != "" {
		t.Error(got)
	}
	if b, _ := os.ReadFile(broken); string(b) != `{"hold":2}` {
		t.Errorf("%q", b)
	}
	for _, bad := range []Name{{Job: "../j7"}, {Project: "..", Job: "j7"}} {
		if e := p.begin(List, Asked{Request: Request{Name: bad}, Dial: p.dial}).ends(Refused, 0); e.Code != 2 {
			t.Errorf("%+v", e)
		}
	}
	// Nobody answers: there is an end to that.
	p.reachable(false)
	p.s.Times.First = time.Second
	p.begin(List, Asked{Request: Request{Name: Name{Job: "j7"}}, Dial: p.dial}).ends(Away, 0)
}

// The person at that computer: every command of the job at once, over a way that has no ssh in it.
// Not beside others: Here goes into the folder of the job with this whole process, and what another test starts in that moment stays in it.
func TestStopHere(t *testing.T) {
	p := newPlace(t, nil)
	if was, err := os.Getwd(); err != nil {
		t.Fatal(err)
	} else {
		t.Cleanup(func() { os.Chdir(was) }) // Here ends in the folder that is removed after this
	}
	q := newRequest(p.do("clean", p.path("one"), "3"))
	q.Step = "sone"
	r := q
	r.Step, r.Key, r.Args = "stwo", "two", p.do("deaf", p.path("two"))
	c := []*caller{p.call(q, nil), p.call(r, nil)}
	d := p.call(newRequest(p.do("tick", p.path("three"))), nil) // of another job
	until(t, "all of them", func() bool { return p.read("one") != "" && p.dots("two") > 0 && p.dots("three") > 0 })
	a := Asked{Request: Request{Name: Name{Job: q.Job}}, Dial: Here(options(p.base, p.s)), Times: p.s.Times, Note: func(s string) { t.Log(s) }}
	list := List(a).Wait()
	if len(list.Found) != 2 || !list.Found[0].Held || !list.Found[1].Held {
		t.Fatalf("%+v", list)
	}
	early := StopAll(a, list.Found, 500*time.Millisecond)
	late := 0
	for i := range early {
		if list.Found[i].Step == "stwo" {
			late = i
		}
	}
	if e := early[late]; e.What != Left || !e.Seen || !strings.Contains(e.Words("j1"), "j1 was asked to end, and has not ended yet") {
		t.Errorf("%+v", e)
	}
	if e := early[1-late]; !e.Held || e.Exit != 3 {
		t.Errorf("%+v", e)
	}
	c[0].ends(Ended, 3)
	c[1].ends(Ended, killed)
	n := p.dots("three")
	until(t, "the other job to go on", func() bool { return p.dots("three") > n })
	d.Stop()
	d.Stop()
	d.Wait()
}

// Something else about the command changes in the moment in which it ends. The end still does not get to the disk before its output.
func TestTheEndWaitsForTheOutput(t *testing.T) {
	t.Parallel()
	o := Options{Config: filepath.Join(t.TempDir(), "agent.toml"), Times: DefaultTimes()}
	dir := t.TempDir()
	h := o.holder(dir, record{Hold: Language, State: running})
	says := func(want string) {
		t.Helper()
		if err := h.save(); err != nil {
			t.Fatal(err)
		}
		if r, err := readRecord(dir); err != nil || r.State != want {
			t.Errorf("%q, %v", r.State, err)
		}
	}
	says(running)
	for _, name := range []string{fileOut, fileErr} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h.sync = func(*os.File) error {
		says(running)
		return nil
	}
	h.finish(State{What: Ended, Exit: 7})
	<-h.written
	if r, err := readRecord(dir); err != nil || r.State != Ended {
		t.Errorf("%q, %v", r.State, err)
	}
}
