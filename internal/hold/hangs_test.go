package hold

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func (p *place) hangs(path string) { p.file("hangs", path) }

func (p *place) answers() {
	p.t.Helper()
	until(p.t, "the file to go", func() bool { // Windows: one that looks at it just now has it open
		err := os.Remove(p.path("hangs"))
		return err == nil || os.IsNotExist(err)
	})
}

// slowDrive lets a drive be silent for so long that a slow computer has the time to answer when its drive does, and a line for longer than that.
func (s *setup) slowDrive() { s.Times.Drive, s.Times.Silence = 2*time.Second, 6*time.Second }

func hanging(t *testing.T) (*place, func(q Request, x End)) {
	p := newPlace(t, func(s *setup) { s.slowDrive() })
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
	return p, func(q Request, x End) {
		t.Helper()
		if want := q.Job + " has its place on the drive d, and that does not answer"; x.Code != 69 || x.Never || x.Words(q.Job) != want {
			t.Errorf("%q, %+v", x.Words(q.Job), x)
		}
	}
}

// Who comes back to a command, or wants it to end, does not wait for ever for its drive, and is told why. Nothing is lost by that.
func TestDriveThatHangs(t *testing.T) {
	t.Parallel()
	for word, start := range map[string]func(*place, Request) *caller{"attach": (*place).back, "stop": (*place).ask} {
		t.Run(word, func(t *testing.T) {
			t.Parallel()
			p, silent := hanging(t)
			q := newRequest(p.do("gate", p.path("ran"), p.path("go")))
			p.endsAlone("d", q, p.call(q, nil))
			p.hangs("disk-d/")
			silent(q, start(p, q).ends(Refused, 0))
			if all := p.list(q); len(all) != 1 || all[0].State != Away || all[0].Made.IsZero() {
				t.Errorf("%+v", all)
			}
			p.answers()
			b := p.back(q)
			if b.ends(Ended, 7); b.out.String() != "all of it" {
				t.Errorf("%q", b.out.String())
			}
		})
	}
	t.Run("only its output", func(t *testing.T) {
		t.Parallel()
		p, silent := hanging(t)
		q := newRequest(p.do("gate", p.path("ran"), p.path("go")))
		p.endsAlone("d", q, p.call(q, nil))
		p.hangs("/" + q.String() + "/" + fileOut)
		silent(q, p.back(q).ends(Refused, 0))
		if s := p.stateOn("d", q); s != Ended {
			t.Error(s)
		}
		p.answers()
		b := p.back(q)
		if b.ends(Ended, 7); b.out.String() != "all of it" {
			t.Errorf("%q", b.out.String())
		}
	})
	// Its dmc run goes on trying, and does not blame the line.
	t.Run("a dmc run", func(t *testing.T) {
		t.Parallel()
		p, _ := hanging(t)
		q := newRequest(p.do("tick", p.path("ticks")))
		c := p.call(q, nil)
		until(t, "the command", func() bool { return p.dots("ticks") > 0 })
		p.hangs("disk-d/")
		p.last().kill()
		until(t, "the reason", func() bool {
			return strings.Contains(c.notes.String(), "\n"+q.Job+" has its place on the drive d, and that does not answer\n"+q.Job+" goes on over there. Trying again\n")
		})
		p.answers()
		until(t, "the drive", func() bool { return strings.Contains(c.notes.String(), q.Job+" answers again\n") })
		if text := c.notes.String(); strings.Contains(text, "the line is up again") {
			t.Error(text)
		}
		c.Stop()
		c.Stop()
		if x := <-c.end; x.What != Ended || strings.Count(p.read("ticks"), "pid") != 1 {
			t.Errorf("%+v", x)
		}
		// Without a connection a Ctrl-C ends it, with the reason.
		q = newRequest(p.do("tick", p.path("more")))
		c = p.call(q, nil)
		until(t, "the command", func() bool { return p.dots("more") > 0 })
		p.hangs("disk-d/")
		p.last().kill()
		until(t, "the reason", func() bool { return strings.Contains(c.notes.String(), "does not answer") })
		until(t, "the pause", func() bool {
			c.mu.Lock()
			defer c.mu.Unlock()
			return c.line == nil
		})
		c.Stop()
		if x := <-c.end; x.What == Left && !strings.HasSuffix(x.Why, "does not answer") {
			t.Errorf("%+v", x)
		}
		p.answers()
		if x := <-p.ask(q).end; x.What != Ended {
			t.Errorf("%+v", x)
		}
	})
	// To the first request nothing is said that could be taken for an end: it hears no word, as when the line is cut.
	t.Run("the first request", func(t *testing.T) {
		t.Parallel()
		p, _ := hanging(t)
		q := newRequest(p.do("exit", "7", p.path("ran")))
		q.Want = wantRun
		p.hangs("/" + q.String() + "/" + fileJob)
		said := make(chan State, 1)
		l := p.talk(q)
		go func() {
			for {
				kind, _, err := l.get()
				if err != nil {
					return
				}
				said <- State{What: string(kind)}
			}
		}()
		select {
		case s := <-said:
			t.Errorf("%+v", s)
		case <-time.After(p.s.Times.Drive + 1500*time.Millisecond):
		}
		q.Again = true
		if s := hears(t, p.talk(q)); s.What != Refused || s.Code != 69 || s.Never {
			t.Errorf("%+v", s)
		}
		p.answers()
		p.call(q, nil).ends(Ended, 7)
		if p.ran() != 1 {
			t.Errorf("it ran %d times", p.ran())
		}
	})
}

// A request waits for the drive. In the meantime another one of the same dmc run has heard an end, and the record does not have
// that: its drive was away then, or another one stood for it. The one that was here first must not start it after all.
func TestAnEndWhileTheDriveHangs(t *testing.T) {
	for _, said := range []State{{What: Refused, Never: true, Code: 69, Why: "it was away"}, {What: Lost, Why: "it was another drive"}} {
		t.Run(said.What, func(t *testing.T) { t.Parallel(); endsMeanwhile(t, said) })
	}
}

func endsMeanwhile(t *testing.T, said State) {
	p, _ := hanging(t)
	q := newRequest(p.do("exit", "7", p.path("ran")))
	q.Want = wantRun
	o := options(p.base, p.s)
	at, fresh, end, err := o.place(q)
	if !fresh || end != nil || err != nil {
		t.Fatal(fresh, end, err)
	}
	p.hangs("/" + q.String() + "/" + fileJob)
	first := p.talk(q)
	until(t, "the look at the record", func() bool { _, err := os.Stat(p.path("waits")); return err == nil })
	if s := o.loses(at, said); s != said {
		t.Fatalf("%+v", s)
	}
	p.answers()
	if s := hears(t, first); s.What != said.What || s.Never != said.Never || s.Why != said.Why {
		t.Errorf("%+v", s)
	}
	until(t, "the end in the record", func() bool { return p.stateOn("d", q) == wasTaken })
	if p.ran() != 0 {
		t.Error("it was started")
	}
}

// As long as nothing is known of the command, a Ctrl-C ends the dmc attach at once, and not only between two connections.
func TestAttachCtrlCBeforeAnyWord(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
	q := newRequest(p.do("gate", p.path("ran"), p.path("go")))
	p.endsAlone("d", q, p.call(q, nil))
	p.hangs("disk-d/")
	b := p.back(q)
	until(t, "the connection", func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.line != nil
	})
	b.Stop()
	at := time.Now()
	if x := b.ends(Left, 0); x.Seen || time.Since(at) > 3*time.Second {
		t.Errorf("%+v after %v", x, time.Since(at))
	}
	p.answers()
	if _, err := os.Stat(filepath.Join(p.on("d", q), fileOut)); err != nil {
		t.Error(err)
	}
}

// It has seen its command. Then the line is cut and the drive hangs: a Ctrl-C ends the dmc attach or the dmc run also while a new connection is
// open, over which nothing has come yet.
func TestCtrlCOnASilentConnection(t *testing.T) {
	t.Parallel()
	t.Run("attach", func(t *testing.T) { t.Parallel(); silentCtrlC(t, true) })
	t.Run("a dmc run", func(t *testing.T) { t.Parallel(); silentCtrlC(t, false) })
}

func silentCtrlC(t *testing.T, attach bool) {
	p := newPlace(t, nil)
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
	q := newRequest(p.do("tick", p.path("ticks")))
	b := p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	if attach {
		b.Leave()
		<-b.end
		b = p.back(q)
	}
	until(t, "the output", func() bool { return b.out.String() != "" })
	p.hangs("disk-d/")
	n := p.count()
	p.last().kill()
	until(t, "the next connection", func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return p.count() > n && b.line != nil
	})
	at := time.Now()
	b.Stop()
	if x := b.ends(Left, 0); !x.Seen || time.Since(at) > 3*time.Second {
		t.Errorf("%+v after %v", x, time.Since(at))
	}
	p.answers()
	if n := p.dots("ticks"); n > 0 {
		until(t, "more of it", func() bool { return p.dots("ticks") > n }) // it was not told to end
	}
	<-p.ask(q).end
}

// pager is a slow reader: it stops at what comes behind stop, until it may go on.
type pager struct {
	stop    atomic.Bool
	reached chan struct{}
	on      chan struct{}
}

func (s *pager) Write(b []byte) (int, error) {
	if s.stop.CompareAndSwap(true, false) {
		close(s.reached)
		<-s.on
	}
	return len(b), nil
}

// The command ends while the line is cut. Then the rest of its output comes, and nothing says that it works. A Ctrl-C in the middle of that has
// nobody to end, and must not leave the end behind, or say that the command goes on.
func TestCtrlCInTheRestOfTheOutput(t *testing.T) {
	t.Parallel()
	for what, start := range map[string]func(Asked) *Call{"attach": Attach, "a dmc run": Start} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			p := newPlace(t, nil)
			// more than fits on the way: what is there already is read also after a call was left
			q := newRequest(p.do("lines", "300", "20000"))
			out := &pager{reached: make(chan struct{}), on: make(chan struct{})}
			ask := func(start func(Asked) *Call) *Call {
				c := start(Asked{Request: q, Times: p.s.Times, Dial: p.dial, In: strings.NewReader(""), Out: out, Err: io.Discard, Note: func(string) {}})
				t.Cleanup(c.Leave)
				return c
			}
			c := ask(Start)
			until(t, "the command", func() bool { return p.state(q) == running })
			if what == "attach" {
				c.Leave()
				<-c.end
			} else {
				until(t, "the word that it works", func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.word })
				p.reachable(false)
				p.last().kill()
			}
			until(t, "its end", func() bool { return p.state(q) == Ended })
			out.stop.Store(true)
			p.reachable(true)
			if what == "attach" {
				c = ask(start)
			}
			<-out.reached
			c.Stop()
			close(out.on)
			if x := c.Wait(); x.What != Ended || x.Exit != 7 {
				t.Errorf("%+v", x)
			}
		})
	}
}

// quickly is the end of a caller that must not wait for the drive.
func (c *caller) quickly(what string) End {
	c.t.Helper()
	select {
	case x := <-c.end:
		return x
	case <-time.After(c.a.Times.Drive + 7*time.Second):
		c.t.Fatalf("%s waits for the drive; notes: %s", what, c.notes.String())
	}
	return End{}
}

// The drive hangs in the middle of a write to the record. Whoever asks for the command, wants it to end or waits for its end gets an answer all
// the same, and when the drive answers again, the newest that is known stands there.
func TestDriveThatHangsInAWrite(t *testing.T) {
	t.Parallel()
	start := func(t *testing.T, args ...string) (*place, Request, *caller, func()) {
		t.Parallel()
		p := newPlace(t, func(s *setup) { s.slowDrive(); s.Times.Grace = 300 * time.Millisecond })
		p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
		q := newRequest(p.do(args[0], p.path("ran"), p.path("go")))
		c := p.call(q, nil)
		until(t, "the command", func() bool { return p.read("ran") != "" })
		return p, q, c, func() { p.hangs("/" + q.String() + "/" + fileJob + ".tmp") }
	}
	cut := func(t *testing.T, p *place, c *caller) { // what is to be written now is that nobody is connected
		c.Leave()
		<-c.end
		until(t, "the write", func() bool { _, err := os.Stat(p.path("waits")); return err == nil })
	}
	for _, word := range []string{"tick", "deaf"} {
		t.Run(word+", attach and Ctrl-C", func(t *testing.T) {
			p, q, c, hangs := start(t, word)
			hangs()
			cut(t, p, c)
			b := p.back(q)
			until(t, "the output", func() bool { return b.out.String() != "" })
			b.Stop()
			if x := b.quickly("attach"); x.What != Ended || x.Stops != 1 {
				t.Errorf("%+v", x)
			}
			p.answers()
			until(t, "the record", func() bool { return p.stateOn("d", q) == wasTaken })
		})
		t.Run(word+", stop", func(t *testing.T) {
			p, q, c, hangs := start(t, word)
			hangs()
			cut(t, p, c)
			x := p.ask(q).quickly("stop")
			if x.What != Ended || x.Held {
				t.Errorf("%+v", x)
			}
			p.answers()
			until(t, "the record", func() bool { return p.stateOn("d", q) == Ended })
			if b := p.back(q).quickly("attach"); b.What != Ended || b.Exit != x.Exit {
				t.Errorf("%+v, and stop has heard %+v", b, x)
			}
		})
	}
	t.Run("it ends by itself", func(t *testing.T) {
		p, q, c, hangs := start(t, "gate")
		hangs()
		p.file("go", "")
		if x := c.quickly("dmc run"); x.What != Ended || x.Exit != 7 || c.out.String() != "all of it" {
			t.Errorf("%+v, %q", x, c.out.String())
		}
		if s := p.stateOn("d", q); s != running {
			t.Error("the test does not keep it from writing: ", s)
		}
		p.answers()
		until(t, "the record", func() bool { return p.stateOn("d", q) == wasTaken })
		until(t, "the holder to go", func() bool { return !isAlive(p.pid(q)) })
		if s := p.stateOn("d", q); s != wasTaken { // nothing was written late
			t.Error(s)
		}
	})
	// It hangs before the command has begun. Who comes back to it or wants it to end is told so and not left alone with a line that seems to be
	// down, and it still starts once.
	t.Run("it is to start", func(t *testing.T) {
		t.Parallel()
		p, silent := hanging(t)
		q := newRequest(p.do("gate", p.path("ran"), p.path("go")))
		p.hangs("/" + q.String() + "/" + fileJob + ".tmp")
		c := p.call(q, nil)
		until(t, "the write", func() bool { _, err := os.Stat(p.path("waits")); return err == nil })
		first := p.last()
		b, s := p.back(q), p.ask(q)
		silent(q, b.quickly("attach"))
		silent(q, s.quickly("stop"))
		if text := b.notes.String() + s.notes.String() + c.notes.String(); text != "" {
			t.Error(text)
		}
		first.kill()
		until(t, "the reason", func() bool {
			return strings.Contains(c.notes.String(), "\n"+q.Job+" has its place on the drive d, and that does not answer\n"+q.Job+" may run there. Trying again\n")
		})
		if len(c.end) > 0 || p.ran() != 0 {
			t.Errorf("it ran %d times: %s", p.ran(), c.notes.String())
		}
		p.answers()
		p.file("go", "")
		if c.ends(Ended, 7); c.out.String() != "all of it" || p.ran() != 1 {
			t.Errorf("%q, and it ran %d times", c.out.String(), p.ran())
		}
	})
	// The output goes to the disk itself before the end does.
	t.Run("its output, at the end", func(t *testing.T) {
		p, q, c, _ := start(t, "gate")
		c.Leave()
		<-c.end
		p.file("no-"+fileOut, "")
		p.file("no-"+fileErr, "")
		p.file("go", "")
		for _, name := range []string{fileOut, fileErr} {
			until(t, name, func() bool {
				_, err := os.Stat(p.path("no-" + name + "-waits"))
				return err == nil || p.stateOn("d", q) == Ended
			})
			time.Sleep(200 * time.Millisecond)
			if s := p.stateOn("d", q); s != running {
				t.Errorf("before %s is on the disk, the record says %s", name, s)
			}
			os.Remove(p.path("no-" + name))
		}
		until(t, "the record", func() bool { return p.stateOn("d", q) == Ended })
		if b := p.back(q); b.ends(Ended, 7).Short || b.out.String() != "all of it" {
			t.Errorf("%q", b.out.String())
		}
	})
	// It could not be started, and that is not in the record. When its holder is killed then, it still does not start.
	t.Run("it cannot start", func(t *testing.T) {
		t.Parallel()
		p := newPlace(t, func(s *setup) { s.slowDrive(); s.Bare = true })
		p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50})
		q := newRequest(p.do("exit", "7", p.path("ran")))
		q.Want = wantRun
		if _, _, _, err := options(p.base, p.s).place(q); err != nil {
			t.Fatal(err)
		}
		p.hangs("/" + q.String() + "/" + fileJob + ".tmp")
		if x := p.call(q, nil).quickly("dmc run"); x.What != Refused || !x.Never {
			t.Fatalf("%+v", x)
		}
		h, err := os.FindProcess(p.pid(q))
		if err != nil {
			t.Fatal(err)
		}
		h.Kill()
		p.answers()
		if s := p.stateOn("d", q); s != claimed {
			t.Error("the record says ", s)
		}
		p.s.Bare = false
		b, _ := json.Marshal(p.s)
		p.file("setup.json", string(b))
		q.Again = true
		if s := hears(t, p.talk(q)); s.What != Refused || !s.Never || p.ran() != 0 {
			t.Errorf("%+v, and it ran %d times", s, p.ran())
		}
	})
}

// The drive hangs while the output of a command at work is read from it. Its caller waits with the command, but not longer than for its end.
func TestDriveThatHangsWithTheOutput(t *testing.T) {
	t.Parallel()
	p, silent := hanging(t)
	q := newRequest(p.do("gate", p.path("ran"), p.path("go")))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.ran() > 0 })
	c.Leave()
	<-c.end
	p.hangs("/" + q.String() + "/" + fileOut)
	b := p.back(q)
	time.Sleep(2 * p.s.Times.Drive)
	if len(b.end) > 0 {
		t.Fatal("it did not wait for the command")
	}
	p.file("go", "")
	until(t, "the reason", func() bool {
		return strings.Contains(b.notes.String(), q.Job+" has its place on the drive d, and that does not answer")
	})
	silent(q, p.back(q).ends(Refused, 0))
	p.answers()
	if b.ends(Ended, 7); b.out.String() != "all of it" {
		t.Errorf("%q", b.out.String())
	}
}

// Nothing ends the command, not even by force. After the time that it has for that, one more Ctrl-C ends whoever waits for it, with the reason.
func TestCtrlCWhenNothingEndsIt(t *testing.T) {
	t.Parallel()
	for word, start := range map[string]func(*place, Request) *caller{"attach": (*place).back, "dmc run": nil} {
		p := newPlace(t, func(s *setup) { s.Tough, s.Times.Grace = true, 100*time.Millisecond })
		p.file("tough", "")
		q := newRequest(p.do("tick", p.path("ticks")))
		c := p.call(q, nil)
		until(t, "the command", func() bool { return p.dots("ticks") > 0 && c.out.String() != "" })
		if start != nil {
			c.Leave()
			<-c.end
			c = start(p, q)
			until(t, "the output", func() bool { return c.out.String() != "" })
		}
		for range 3 { // these count for the command
			c.Stop()
		}
		until(t, "the answer", func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.heard })
		time.Sleep(300 * time.Millisecond)
		if len(c.end) > 0 {
			t.Fatalf("%s: it did not wait: %+v", word, <-c.end)
		}
		c.mu.Lock()
		c.asked -= p.s.Times.StopTime()
		c.mu.Unlock()
		c.Stop()
		if x := c.ends(Left, 0); !x.Seen || x.Why != q.Job+" was asked to end, and has not ended yet" {
			t.Errorf("%s: %+v", word, x)
		}
		a := Asked{Request: Request{Name: Name{Job: q.Job}}, Dial: p.dial, Times: p.s.Times, Note: func(string) {}}
		if ends := StopAll(a, p.list(q), 500*time.Millisecond); len(ends) != 1 || ends[0].What != Left || !ends[0].Seen {
			t.Errorf("%s: %+v", word, ends)
		}
		os.Remove(p.path("tough"))
		until(t, "the end", func() bool { return p.state(q) == Ended })
	}
}

// The cable is out, and nobody has noticed that yet. So nobody knows whether the command has heard of a Ctrl-C, and nobody says that it has.
func TestCtrlCOverADeadLine(t *testing.T) {
	t.Parallel()
	p := newPlace(t, func(s *setup) { s.Times.Silence = 20 * time.Second })
	q := newRequest(p.do("tick", p.path("ticks")))
	c := p.call(q, nil)
	until(t, "the output", func() bool { return c.out.String() != "" })
	p.last().silence()
	c.Stop()
	c.mu.Lock()
	c.asked -= p.s.Times.StopTime() + time.Second
	c.mu.Unlock()
	c.Stop()
	if x := c.ends(Left, 0); !x.Seen || x.Why != q.Job+" may not have heard that it has to end" {
		t.Errorf("%+v", x)
	}
}

// One of two drives hangs, and what the other one says is in the list all the same, each time.
func TestListWithADriveThatHangs(t *testing.T) {
	t.Parallel()
	p := newPlace(t, func(s *setup) { s.Times.Drive = time.Second }) // each look lasts so long, and the drive that answers has no more either
	p.drives(disk{Name: "d", Kind: "ssd", Size: 100, Free: 50}, disk{Name: "e", Kind: "ssd", Size: 100, Free: 50})
	q := newRequest(p.do("tick", p.path("ticks")))
	q.Drive = "e"
	c := p.call(q, nil)
	c.explains(func() string { return p.fares(q, p.on("e", q), "ticks", c) })
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	s := q
	s.Want, s.Step, s.Drive = wantRun, "s1", "d"
	if _, _, _, err := options(p.base, p.s).place(s); err != nil {
		t.Fatal(err)
	}
	p.hangs("disk-d/")
	for i := range 12 { // it is no matter of luck
		if all := p.list(q); len(all) != 2 || all[0].State != running || !all[0].Held || all[1].State != Away {
			b, _ := json.Marshal(all) // %+v writes only the names
			t.Fatalf("look %d: %s", i, b)
		}
	}
	p.answers()
	c.Stop()
	<-c.end
}
