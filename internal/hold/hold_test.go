package hold

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	mathrand "math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// noise is a stream that is the same every time.
func noise(n int64) io.Reader {
	return io.LimitReader(mathrand.NewChaCha8([32]byte{1}), n)
}

func sum(r io.Reader) [32]byte {
	h := sha256.New()
	io.Copy(h, r)
	return [32]byte(h.Sum(nil))
}

func TestHoldExit(t *testing.T) {
	t.Parallel()
	p := newPlace(t, func(s *setup) { s.Times.Look = time.Minute })
	start := time.Now()
	codes := map[string]int64{"0": 0, "7": 7, "0xC0000005": 0xC0000005}
	if runtime.GOOS != "windows" {
		codes = map[string]int64{"0": 0, "7": 7, "255": 255}
	}
	for text, code := range codes {
		q := newRequest(p.do("exit", text))
		if e := p.call(q, nil).ends(Ended, code); !e.Started {
			t.Errorf("%+v", e)
		}
		until(t, "the output to go", func() bool { return p.gone(q) })
	}
	if took := time.Since(start); took > 5*time.Second { // each one that waits for the other side to hang up takes 2 more
		t.Errorf("three commands that do nothing took %v", took)
	}
}

// The hard one: much in both directions, and the line breaks in the middle in each way that there is.
func TestHoldCut(t *testing.T) {
	t.Parallel()
	const size = 40 << 20
	p := newPlace(t, nil)
	want := sum(noise(size))
	c := p.call(newRequest(p.do("echo", "7")), noise(size))
	at := func(mb int) {
		t.Helper()
		until(t, "the output", func() bool { c.out.mu.Lock(); defer c.out.mu.Unlock(); return c.out.b.Len() >= mb<<20 })
	}
	at(5)
	p.last().kill()
	at(15)
	n := p.count()
	p.last().silence()
	until(t, "the silence to be a cut", func() bool { return p.count() > n })
	at(25)
	w := p.last()
	w.mu.Lock()
	w.cut = 1<<20 + 123 // not at the end of a frame
	w.mu.Unlock()
	c.ends(Ended, 7)
	if sum(strings.NewReader(c.out.String())) != want {
		t.Error("stdout is not what went in")
	}
	if lines := strings.Split(c.err.String(), "\n"); len(lines) != 20001 || lines[19999] != "line 19999 of stderr" {
		t.Errorf("stderr has %d lines", len(lines))
	}
	if p.count() < 4 {
		t.Errorf("only %d connections: the test has not cut enough", p.count())
	}
	if !strings.Contains(c.notes.String(), "the line is down") || !strings.Contains(c.notes.String(), "nothing came for 3 s") || !strings.Contains(c.notes.String(), "the line is up again") {
		t.Error("the person who waits was told: ", c.notes.String())
	}
}

// The answer to the command is lost: nobody here knows whether it was started, and still it runs once.
func TestHoldOnce(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	for range 5 {
		os.Remove(p.path("ran"))
		q := newRequest(p.do("exit", "7", p.path("ran")))
		c := p.call(q, nil)
		var w *wireTap
		until(t, "a connection", func() bool { w = p.last(); return w != nil && w.c.Process != nil })
		w.mu.Lock()
		w.cut = 60 // the greeting has come, and the rest is gone
		w.mu.Unlock()
		c.ends(Ended, 7)
		if got := p.read("ran"); got != "ran\n" {
			t.Fatalf("it ran %d times", strings.Count(got, "ran"))
		}
	}
}

// The same, and then the holder dies too. What stands on the disk is enough to know that the command may have run.
func TestHoldOnceAndLost(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	q := newRequest(p.do("tick", p.path("ticks")))
	c := p.call(q, nil)
	var w *wireTap
	until(t, "a connection", func() bool { w = p.last(); return w != nil })
	w.mu.Lock()
	w.cut = 60
	w.mu.Unlock()
	p.reachable(false)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	w.kill()
	h, err := os.FindProcess(p.pid(q))
	if err != nil {
		t.Fatal(err)
	}
	h.Kill()
	p.reachable(true)
	c.ends(Lost, 0)
	if n := strings.Count(p.read("ticks"), "pid"); n != 1 {
		t.Errorf("it was started %d times", n)
	}
}

// Two connections with one key at the same moment, and the command ends at once. What the first one has taken away must not look to the
// other one like a command that nobody has sent.
func TestHoldTwoAtOnce(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	for i := range 25 {
		ran := p.path("ran-" + strconv.Itoa(i))
		q := newRequest(p.do("exit", "7", ran))
		calls := []*caller{p.call(q, nil), p.call(q, nil)}
		ended := 0
		for _, c := range calls {
			switch e := c.Wait(); {
			case e.What == Ended && e.Exit == 7:
				ended++
			case e.What != Lost || !strings.Contains(e.Why, "was fetched before"):
				t.Errorf("%+v\n%s", e, c.notes.String())
			}
		}
		if b, _ := os.ReadFile(ran); string(b) != "ran\n" || ended == 0 {
			t.Fatalf("round %d: it ran %d times, and %d have heard its end", i, strings.Count(string(b), "ran"), ended)
		}
	}
}

// The first connection is cut and its request is still on its way, while the next one does everything. It arrives at any time from then on.
func TestHoldLate(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	for i := range 25 {
		ran := p.path("ran-" + strconv.Itoa(i))
		q := newRequest(p.do("exit", "7", ran))
		q.Want = wantRun
		slow := p.greeted()
		arrives := func() { writeLine(slow.c, q) }
		after := i%5 == 0
		if !after {
			time.AfterFunc(time.Duration(i)*8*time.Millisecond, arrives)
		}
		p.call(q, nil).ends(Ended, 7)
		if after {
			until(t, "the output to go", func() bool { return p.gone(q) })
			arrives()
			if s := hears(t, slow); s.What != Lost || s.Never {
				t.Errorf("%+v", s)
			}
		} else { // it may be cut by the other one, or get to the end too
			for {
				if _, _, err := slow.get(); err != nil {
					break
				}
				slow.put(taken, nil)
			}
		}
		if b, _ := os.ReadFile(ran); string(b) != "ran\n" {
			t.Fatalf("round %d: it ran %d times", i, strings.Count(string(b), "ran"))
		}
	}
}

// The line is cut behind the request, and that computer cannot start anything. The next connection learns for certain that nothing was
// started, and after that nothing is, although the trouble has passed.
func TestHoldGivenUp(t *testing.T) {
	t.Parallel()
	p := newPlace(t, func(s *setup) { s.Times.First = 3 * time.Second })
	mend := p.cannotSpawn()
	q := newRequest(p.do("exit", "7", p.path("ran")))
	c := p.call(q, nil)
	var w *wireTap
	until(t, "a connection", func() bool { w = p.last(); return w != nil })
	w.mu.Lock()
	w.cut = 60
	w.mu.Unlock()
	if e := c.ends(Refused, 0); !e.Never || e.Code != 69 || e.Started || !strings.Contains(e.Why, "the program that holds the job") {
		t.Errorf("%+v", e)
	}
	if !strings.Contains(c.notes.String(), q.Job+" may run there") || strings.Contains(c.notes.String(), "goes on") {
		t.Error("the person was told: ", c.notes.String())
	}

	// The same for one that was sent before, and nobody knows what came of it.
	r := newRequest(q.Args)
	r.Want, r.Again = wantRun, true
	if s := hears(t, p.talk(r)); s.What != Refused || !s.Never {
		t.Errorf("%+v", s)
	}
	mend()
	for _, q := range []Request{q, r} {
		if !p.gone(q) {
			t.Error("the record is ", p.state(q))
		}
		for _, q.Again = range []bool{false, true} {
			q.Want = wantRun
			if s := hears(t, p.talk(q)); s.What != Refused || !s.Never {
				t.Errorf("%+v", s)
			}
		}
	}
	if p.read("ran") != "" {
		t.Error("it was started after that")
	}
}

// A holder to which nobody comes goes, and it has started nothing. So who comes later gets another one.
func TestHoldNobodyCame(t *testing.T) {
	t.Parallel()
	p := newPlace(t, func(s *setup) { s.Times.First = time.Second })
	q := newRequest(p.do("exit", "7", p.path("ran")))
	o := options(p.base, p.s)
	if err := o.claim(q); err != nil {
		t.Fatal(err)
	}
	args := p.do("hold", o.record(q.Name))
	if out, err := fromOutside(args).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if s := p.state(q); s != claimed {
		t.Fatal("it is ", s)
	}
	p.s.Times.First = 20 * time.Second
	p.call(q, nil).ends(Ended, 7)
	if p.read("ran") != "ran\n" {
		t.Errorf("%q", p.read("ran"))
	}
}

// The other side forgets after Times.Keep what it has started. Who comes back so late must not start it again.
func TestCallAfterALongTime(t *testing.T) {
	t.Parallel()
	times := DefaultTimes()
	times.Again, times.Keep = []time.Duration{50 * time.Millisecond}, 10*time.Millisecond
	got := make(chan Request, 9)
	c := Start(Asked{Request: newRequest([]string{"x"}), Times: times, In: strings.NewReader(""), Note: func(string) {}, Dial: func(context.Context) (io.ReadWriteCloser, error) {
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			writeLine(b, Greeting{Hold: Language})
			l := newLine(b, time.Minute)
			text, err := readLine(l.r, mostLine)
			if err != nil {
				return
			}
			var q Request
			json.Unmarshal(text, &q)
			if got <- q; q.Again {
				l.tell(toldKind, State{What: Lost})
			}
		}()
		return a, nil
	}})
	if e := c.Wait(); e.What != Lost {
		t.Errorf("%+v", e)
	}
	if first, second := <-got, <-got; first.Want != wantRun || second.Want != wantBack || len(second.Args) != 0 {
		t.Errorf("%+v, and then %+v", first, second)
	}
}

func TestHoldAnotherKey(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	q := newRequest(p.do("tick", p.path("ticks")))
	first := p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	other := q
	other.Key = "another"
	if e := p.call(other, nil).ends(Refused, 0); e.Code != 5 || e.Started || e.Never || !strings.Contains(e.Why, q.Job) {
		t.Errorf("%+v", e)
	}
	n := p.dots("ticks")
	until(t, "the first one to go on", func() bool { return p.dots("ticks") > n })
	first.Stop()
	first.Stop()
	if e := <-first.end; e.What != Ended {
		t.Errorf("%+v", e)
	}

	// Also when the first one has ended and nobody has come for it.
	q = newRequest(p.do("lines", "300"))
	first = p.call(q, nil)
	until(t, "the command", func() bool { return first.out.String() != "" })
	first.Leave()
	until(t, "the end", func() bool { return p.state(q) == Ended })
	other = q
	other.Key = "another"
	if e := p.call(other, nil).ends(Refused, 0); e.Code != 5 {
		t.Errorf("%+v", e)
	}
	again := p.call(q, nil)
	again.ends(Ended, 7)
	if n := strings.Count(again.out.String(), "\n"); n != 300 {
		t.Errorf("%d lines", n)
	}
	until(t, "the output to go", func() bool { return p.gone(q) })
	if e := p.call(other, nil).ends(Refused, 0); e.Code != 5 || !e.Never || !strings.Contains(e.Why, "that one is over") {
		t.Errorf("%+v", e)
	}
}

func TestHoldNobodyGreets(t *testing.T) {
	t.Parallel()
	p := newPlace(t, func(s *setup) { s.Times.First = time.Second })
	p.reachable(false)
	start := time.Now()
	e := p.call(newRequest(p.do("exit", "0")), nil).ends(Away, 0)
	if took := time.Since(start); e.Started || took < time.Second || took > 5*time.Second || e.Why != "the connection was cut" || p.count() < 3 {
		t.Errorf("%+v after %v and %d tries", e, took, p.count())
	}
	if _, err := os.Stat(p.path("dmc-jobs")); err == nil {
		t.Error("something was written down there")
	}
}

func TestHoldArguments(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	args := []string{"", "a b", `c:\d e\`, `"`, `\"`, "%PATH%", "$HOME", "*", "a'b", "^&|<>", "\u1ea5", "x\ny"}
	c := p.call(newRequest(p.do(append([]string{"args"}, args...)...)), nil)
	c.ends(Ended, 0)
	var got []string
	if err := json.Unmarshal([]byte(c.out.String()), &got); err != nil || !slices.Equal(got, args) {
		t.Errorf("%q, want %q", got, args)
	}

	q := newRequest(p.do("env", "DMC_JOB"))
	q.Env = []string{"DMC_JOB=" + q.Job}
	c = p.call(q, nil)
	c.ends(Ended, 0)
	dir, _ := filepath.EvalSymlinks(p.path("dmc-jobs/test"))
	if got := strings.Fields(c.out.String()); len(got) != 2 || !sameFile(got[0], dir) || got[1] != q.Job {
		t.Errorf("%q, want %s and %s", got, dir, q.Job)
	}
	// The environment is that of the connection, not of the holder.
	c = p.call(newRequest(p.do("env", "DMC_TEST_THERE")), nil)
	c.ends(Ended, 0)
	if !strings.HasSuffix(strings.TrimSpace(c.out.String()), "yes") {
		t.Errorf("%q", c.out.String())
	}
}

func sameFile(a, b string) bool {
	x, err1 := os.Stat(a)
	y, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(x, y)
}

func TestHoldCannotStart(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	if e := p.call(newRequest([]string{"dmc-no-such-program"}), nil).ends(Ended, 0); e.Unable != 127 || e.Started || !strings.Contains(e.Why, "dmc-no-such-program") {
		t.Errorf("%+v", e)
	}
	q := newRequest(p.do("exit", "0"))
	q.Project = "../../x"
	if e := p.call(q, nil).ends(Refused, 0); e.Code != 2 || !e.Never {
		t.Errorf("%+v", e)
	}

	// The computer cannot do it. Nobody needs the record of that.
	p = newPlace(t, func(s *setup) { s.Bare = true })
	q = newRequest(p.do("exit", "0"))
	if e := p.call(q, nil).ends(Refused, 0); e.Code != 69 || !e.Never || e.Started || e.Why != "there is no tree" {
		t.Errorf("%+v", e)
	}
	until(t, "the output to go", func() bool { return p.gone(q) })

	// Not even the record can be made. When the same was sent before, another connection may still get there.
	p = newPlace(t, nil)
	p.file("dmc-jobs", "")
	q = newRequest(p.do("exit", "0"))
	q.Want = wantRun
	for _, q.Again = range []bool{false, true} {
		if s := hears(t, p.talk(q)); s.What != Refused || s.Code != 69 || s.Never == q.Again {
			t.Errorf("%+v", s)
		}
	}
}

// It cannot be started, and so it ends before its caller is served. The holder must not take that for an end without anybody.
func TestHoldStaysForItsCaller(t *testing.T) {
	t.Parallel()
	o := Options{Home: t.TempDir(), Times: DefaultTimes()}
	if err := private(o.root()); err != nil {
		t.Fatal(err)
	}
	h := o.holder(t.TempDir(), record{Name: newRequest(nil).Name})
	h.grow = func(string) (tree, error) { return nil, errors.New("there is no tree") }
	a, b := net.Pipe()
	defer b.Close()
	l := newLine(a, time.Minute)
	defer l.close()
	h.start(l, Request{}, environ{})
	<-h.written
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.done || h.line != l {
		t.Errorf("done: %v, connected: %v", h.done, h.line != nil)
	}
}

// Who wants to end what could not be started does not end the holder: the process that it would ask is none.
func TestHoldStopOfNothing(t *testing.T) {
	t.Parallel()
	for _, bare := range []bool{false, true} {
		p := newPlace(t, func(s *setup) { s.Bare = bare })
		q := newRequest([]string{"dmc-no-such-program"})
		q.Want = wantRun
		l := p.talk(q)
		said := hears(t, l)
		l.put(stop, nil)
		l.put(stop, nil)
		time.Sleep(300 * time.Millisecond)
		if !isAlive(p.pid(q)) {
			t.Fatalf("after %+v the holder is gone", said)
		}
		if again := hears(t, p.talk(q)); again.What != said.What || again.Why != said.Why {
			t.Errorf("%+v, and then %+v", said, again)
		}
	}
}

// Two lines of one caller: the holder has read something from the old one and gets to it only when the new one was told what is there.
// The caller sends that again, and it must not count twice.
func TestHoldOldLine(t *testing.T) {
	t.Parallel()
	h := Options{Times: DefaultTimes()}.holder(t.TempDir(), record{})
	h.begun, h.tree = true, still{}
	connect := func() *line {
		a, b := net.Pipe()
		go h.serve(newLine(a, time.Minute), Request{})
		l := newLine(b, time.Minute)
		t.Cleanup(l.close)
		return l
	}
	old := connect()
	hears(t, old)
	h.mu.Lock()
	next := connect()
	time.Sleep(50 * time.Millisecond) // it waits for the lock first
	old.c.Write([]byte("k\x00\x00\x00\x00i\x00\x00\x00\x08rm old; "))
	time.Sleep(50 * time.Millisecond)
	h.mu.Unlock()
	if s := hears(t, next); s.In != 0 {
		t.Fatalf("%+v", s)
	}
	next.put(input, []byte("rm old; "))
	next.put(inputZ, nil)
	until(t, "the end of stdin", func() bool { h.mu.Lock(); defer h.mu.Unlock(); return h.in.end })
	h.mu.Lock()
	defer h.mu.Unlock()
	if string(h.in.wait) != "rm old; " || h.st.Stops != 0 {
		t.Errorf("the command gets %q and was asked %d times to end", h.in.wait, h.st.Stops)
	}
}

// A Ctrl-C has come over the old line when the next one is told how things stand. It is told of it, or the caller sends it again, and the
// second one ends the command by force.
func TestHoldStopCountsOnce(t *testing.T) {
	t.Parallel()
	h := Options{Times: DefaultTimes()}.holder(t.TempDir(), record{})
	h.begun, h.tree = true, still{}
	connect := func() *line {
		a, b := net.Pipe()
		go h.serve(newLine(a, time.Minute), Request{})
		l := newLine(b, time.Minute)
		t.Cleanup(l.close)
		return l
	}
	old := connect()
	hears(t, old)
	h.mu.Lock()
	old.c.Write([]byte("k\x00\x00\x00\x00"))
	time.Sleep(50 * time.Millisecond) // it waits for the lock first
	next := connect()
	time.Sleep(50 * time.Millisecond)
	h.mu.Unlock()
	h.mu.Lock() // one that waits and does not get it asks for it in turn: from now on each of them gets it once
	time.Sleep(5 * time.Millisecond)
	h.mu.Unlock()
	if s := hears(t, next); s.Stops != 1 {
		t.Errorf("the next one is told of %d", s.Stops)
	}
}

// Something has killed a suspended command. Who comes then wakes nothing, and the end on the disk stays.
func TestHoldEndedWhileSuspended(t *testing.T) {
	t.Parallel()
	h := Options{Times: DefaultTimes()}.holder(t.TempDir(), record{Hold: Language})
	h.tree, h.frozen, h.exited = still{}, true, true
	h.finish(State{What: Ended})
	<-h.written
	h.mu.Lock()
	defer h.mu.Unlock()
	h.wake()
	if r, err := readRecord(h.dir); err != nil || r.State != Ended {
		t.Errorf("%v: %s", err, r.State)
	}
}

// Somebody has job.json open, or it is broken. The command runs, so this is no reason to give it up.
func TestHoldUnreadable(t *testing.T) {
	t.Parallel()
	// Drive is longer than Silence, and in that a slow computer has to begin a new connection.
	p := newPlace(t, func(s *setup) { s.Times.Silence, s.Times.Drive = 6*time.Second, 7*time.Second })
	q := newRequest(p.do("clean", p.path("state"), "3"))
	c := p.call(q, nil)
	c.explains(func() string {
		return fmt.Sprintf("%d connections, the command has said %q", p.count(), p.read("state"))
	})
	until(t, "the command", func() bool { return p.read("state") != "" && c.out.String() != "" })
	release := block(t, filepath.Join(p.record(q), fileJob))
	p.last().kill()
	until(t, "the note", func() bool { return strings.Contains(c.notes.String(), fileJob) })
	release()
	until(t, "the record", func() bool { return strings.Contains(c.notes.String(), q.Job+" answers again") })
	c.Stop()
	c.ends(Ended, 3)

	// A short trouble is not even told.
	q = newRequest(p.do("tick", p.path("ticks")))
	q.Want = wantRun
	l := p.talk(q)
	hears(t, l)
	release = block(t, filepath.Join(p.record(q), fileJob))
	l.close()
	time.AfterFunc(300*time.Millisecond, release)
	q.Want = wantBack
	if s := hears(t, p.talk(q)); s.What != running {
		t.Errorf("%+v", s)
	}
}

// What this version does not know it names, and leaves nothing out.
func TestHoldStrange(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	q := newRequest(p.do("exit", "0", p.path("ran")))
	q.Want = wantRun
	newer := struct {
		Request
		Tape string `json:"tape"`
	}{q, "d"}
	if s := hears(t, p.talk(newer)); s.What != Refused || !s.Never || !strings.Contains(s.Why, `"tape"`) || !strings.Contains(s.Why, "0.0-test on this computer is too old") {
		t.Errorf("%+v", s)
	}
	if p.read("ran") != "" || p.state(q) != "none" {
		t.Error("it was started all the same")
	}
	// It was sent before, perhaps to one that knows it. That one must not start it any more.
	newer.Again = true
	if s := hears(t, p.talk(newer)); !s.Never || !strings.Contains(s.Why, `"tape"`) || !p.gone(q) {
		t.Errorf("%+v, and the record is %s", s, p.state(q))
	}

	// A word that only a later dmc-agent job knows. The holder is the one from before, and has a caller.
	q = newRequest(p.do("tick", p.path("ticks")))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	conn, err := net.Dial("unix", filepath.Join(p.record(q), fileSocket))
	if err != nil {
		t.Fatal(err)
	}
	l := newLine(conn, 10*time.Second)
	defer l.close()
	writeLine(conn, environ{})
	other := q
	other.Want = "later"
	writeLine(conn, other)
	if s := hears(t, l); s.What != Refused || s.Never || !strings.Contains(s.Why, `too old for "later"`) {
		t.Errorf("%+v", s)
	}
	n := strings.Count(c.out.String(), "tick")
	until(t, "more of the output", func() bool { return strings.Count(c.out.String(), "tick") > n+3 })
	if c.notes.String() != "" || p.count() != 3 {
		t.Errorf("%d connections; the caller was told: %s", p.count(), c.notes.String())
	}
	c.Stop()
	c.Stop()
	c.Wait()
}

// The end comes while an old line still stands. Who comes back takes everything, and then the holder has to go with the record.
func TestHoldForgets(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	q := newRequest(p.do("exit", "7"))
	first := q
	first.Want = wantRun
	l := p.talk(first)
	until(t, "the end", func() bool { return p.state(q) == Ended })
	p.call(q, nil).ends(Ended, 7)
	until(t, "the output to go", func() bool { return p.gone(q) })
	l.close()
}

// The disk takes its time with the last of the output.
func TestHoldSlowDisk(t *testing.T) {
	t.Parallel()
	p := newPlace(t, func(s *setup) { s.Slow, s.Times.Grace = 900*time.Millisecond, time.Second })
	c := p.call(newRequest(p.do("lines", "40")), nil)
	if e := c.ends(Ended, 7); e.Short || strings.Count(c.out.String(), "\n") != 40 {
		t.Errorf("%+v with %d lines", e, strings.Count(c.out.String(), "\n"))
	}
	// Who ends it by force does not wait for a disk that hangs, and hears that something is missing.
	p = newPlace(t, func(s *setup) { s.Slow, s.Times.Grace = 10*time.Second, time.Second })
	c = p.call(newRequest(p.do("tick", p.path("ticks"))), nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	at := time.Now()
	c.Stop()
	c.Stop()
	if e := <-c.end; e.What != Ended || !e.Short || time.Since(at) > 5*time.Second {
		t.Errorf("%+v after %v", e, time.Since(at))
	}
}

type reader func([]byte) (int, error)

func (r reader) Read(b []byte) (int, error) { return r(b) }

// Half of a script came, and then the disk was gone. That is not its end.
func TestHoldBrokenStdin(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	half := false
	c := p.call(newRequest(p.do("clean", p.path("state"), "3")), reader(func(b []byte) (int, error) {
		if !half {
			half = true
			return copy(b, "half"), nil
		}
		for p.read("state") == "" {
			time.Sleep(5 * time.Millisecond)
		}
		return 0, errors.New("the disk of the script is gone")
	}))
	if e := c.ends(Ended, 3); e.Stops != 1 {
		t.Errorf("%+v", e)
	}
	if !strings.Contains(c.notes.String(), "the disk of the script is gone") {
		t.Error("the person was told: ", c.notes.String())
	}

	for err, end := range map[error]bool{io.EOF: true, os.ErrInvalid: true, noStdin: true, &os.PathError{Op: "read", Err: noStdin}: true, syscall.EIO: false, errors.New("x"): false} {
		if got := (&Call{a: Asked{In: strings.NewReader("")}}).isEnd(err); got != end {
			t.Errorf("%v: %v", err, got)
		}
	}
}

// The command never reads. Then only so much of stdin is taken as may be on its way.
func TestHoldWindow(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	var n atomic.Int64
	from := noise(1 << 40)
	c := p.call(newRequest(p.do("tick", p.path("ticks"))), reader(func(b []byte) (int, error) {
		m, err := from.Read(b)
		n.Add(int64(m))
		return m, err
	}))
	until(t, "all that may be on its way", func() bool { return n.Load() >= window })
	time.Sleep(500 * time.Millisecond)
	if got := n.Load(); got > window+window/2 {
		t.Errorf("%d bytes were taken", got)
	}
	c.Stop()
	c.Stop()
	c.Wait()
}

// Nobody else on the computer reads what is kept there.
func TestHoldClosedToOthers(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	q := newRequest(p.do("tick", p.path("ticks")))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	dir := p.record(q)
	for _, folder := range []string{p.path("dmc-jobs"), filepath.Dir(dir), dir, p.path("dmc-jobs/test")} {
		closed(t, folder, true)
	}
	for _, name := range []string{fileJob, fileLock, fileOut, fileErr, fileSocket} {
		closed(t, filepath.Join(dir, name), false)
	}
	c.Stop()
	c.Stop()
	c.Wait()
}

// Somebody saves agent.toml, and for a moment it is empty, or has only its beginning, or is not there. A job that may wait for ever goes on
// waiting. When the file stays like that, it counts.
func TestLookAtAFileInTheMaking(t *testing.T) {
	t.Parallel()
	o := Options{Config: filepath.Join(t.TempDir(), "agent.toml"), Times: DefaultTimes()}
	o.Times.Sure = 700 * time.Millisecond
	save := func(text string) {
		if err := os.WriteFile(o.Config, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const never = "job_suspend_after = \"1m\"\njob_end_after = \"never\""
	h := o.holder(t.TempDir(), record{})
	h.begun, h.tree, h.frozen = true, still{}, true
	h.since = clock() - 25*time.Hour
	h.heard = h.since
	save(never)
	if h.look() {
		t.Fatal("never, and still the end")
	}
	for _, text := range []string{"", "job_suspend_after = \"1m\"", "gone"} {
		if save(text); text == "gone" {
			os.Remove(o.Config)
		}
		if h.look() {
			t.Errorf("one look at %q has ended it", text)
		}
		save(never)
		h.look()
	}
	os.Remove(o.Config)
	if h.look() {
		t.Error("ended at once")
	}
	time.Sleep(o.Times.Sure + 50*time.Millisecond)
	if !h.look() {
		t.Error("without the file the usual limit has to count in the end")
	}
	// The same time all along, as after a sleep of the computer: nothing has to be waited for.
	h = o.holder(t.TempDir(), record{})
	h.begun, h.tree, h.frozen = true, still{}, true
	h.since = clock() - 25*time.Hour
	h.heard = h.since
	if !h.look() {
		t.Error("the limit is over, and it waits")
	}
}

func TestHoldSuspends(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.file("agent.toml", "job_suspend_after = \"2s\"")
	q := newRequest(p.do("tick", p.path("ticks")))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	p.reachable(false)
	cut := time.Now()
	p.last().kill()
	time.Sleep(time.Second)
	n := p.dots("ticks")
	until(t, "it to go on for some time", func() bool { return p.dots("ticks") > n })
	until(t, "the suspension", func() bool { return p.state(q) == suspended })
	if took := time.Since(cut); took < 1500*time.Millisecond || took > 4*time.Second {
		t.Errorf("suspended after %v", took)
	}
	pid := pidIn(t, p.read("ticks"))
	text, cpu := p.read("ticks"), usedCPU(t, q, pid)
	time.Sleep(5 * time.Second)
	if p.read("ticks") != text {
		t.Error("it has written something")
	}
	if more := usedCPU(t, q, pid) - cpu; more != 0 {
		t.Errorf("it has worked for %v", more)
	}
	p.reachable(true)
	n = p.dots("ticks")
	until(t, "it to go on", func() bool { return p.dots("ticks") > n+5 })
	note := regexp.MustCompile(regexp.QuoteMeta(q.Job) + ` was suspended for \d+ s because nobody was connected to it`)
	until(t, "the note", func() bool { return note.MatchString(c.notes.String()) })
	c.Stop()
	c.Stop()
	c.Wait()
	if got := strings.Count(c.out.String(), "tick"); got < n || got > p.dots("ticks")+1 {
		t.Errorf("%d ticks have come, of %d", got, p.dots("ticks"))
	}
}

func pidIn(t *testing.T, text string) (pid int) {
	t.Helper()
	for line := range strings.Lines(text) {
		if n, ok := strings.CutPrefix(strings.TrimSpace(line), "pid "); ok {
			json.Unmarshal([]byte(n), &pid)
			return pid
		}
	}
	t.Fatalf("no process in %q", text)
	return 0
}

func TestHoldTimesInTheFile(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.file("agent.toml", "job_suspend_after = \"never\"\njob_end_after = \"1s\"")
	q := newRequest(p.do("tick", p.path("ticks")))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	p.reachable(false)
	p.last().kill()
	time.Sleep(1500 * time.Millisecond)
	if s := p.state(q); s != running {
		t.Fatal("never, and still ", s)
	}
	p.file("agent.toml", "job_suspend_after = \"0\"\njob_end_after = \"never\"") // while it runs
	until(t, "the suspension", func() bool { return p.state(q) == suspended })
	time.Sleep(1500 * time.Millisecond)
	if s := p.state(q); s != suspended {
		t.Fatal("no end, and still ", s)
	}
	p.file("agent.toml", "job_suspend_after = \"1 hour\"") // a slip: the ones before go on
	time.Sleep(300 * time.Millisecond)
	if s := p.state(q); s != suspended {
		t.Fatal("after a slip in the file it is ", s)
	}
	p.file("agent.toml", "job_suspend_after = \"never\"") // while it is suspended
	until(t, "it to go on without anybody", func() bool { return p.state(q) == running })
	p.file("agent.toml", "job_suspend_after = \"0\"\njob_end_after = \"0\"")
	time.Sleep(300 * time.Millisecond)
	if s := p.state(q); s != running {
		t.Fatal("a value that is refused has worked: ", s)
	}
	p.reachable(true)
	until(t, "the note", func() bool { return strings.Contains(c.notes.String(), "would end a job in the moment") })
	c.Stop()
	c.Stop()
	c.Wait()
}

func TestHoldAtOnce(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.file("agent.toml", "job_suspend_after = \"0\"")
	q := newRequest(p.do("tick", p.path("ticks")))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	p.reachable(false)
	p.last().kill()
	until(t, "the suspension", func() bool { return p.state(q) == suspended })
	c.Leave()
	if e := <-c.end; e.What != Left || !e.Started {
		t.Errorf("%+v", e)
	}
}

// A tree that makes processes all the time: none of them gets away.
func TestHoldBrood(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.file("agent.toml", "job_suspend_after = \"0\"")
	q := newRequest(p.do("brood", p.path("ran")))
	c := p.call(q, nil)
	ran := func() int { return strings.Count(p.read("ran"), "ran") }
	c.explains(func() string { return fmt.Sprintf("%d of them ran, and the command is %s", ran(), p.state(q)) })
	until(t, "the first ones", func() bool { return ran() > 10 })
	for range 3 {
		p.reachable(false)
		p.last().kill()
		until(t, "the suspension", func() bool { return p.state(q) == suspended })
		n := ran()
		time.Sleep(500 * time.Millisecond)
		if more := ran() - n; more != 0 {
			t.Errorf("%d processes went on", more)
		}
		p.reachable(true)
		until(t, "it to go on", func() bool { return p.state(q) == running && ran() > n+10 })
	}
	c.Stop()
	c.Stop()
	c.Wait()
	n := ran()
	time.Sleep(300 * time.Millisecond)
	if ran() != n {
		t.Error("something is left after the end")
	}
}

func TestHoldFirm(t *testing.T) {
	t.Parallel()
	p := newPlace(t, func(s *setup) { s.Firm = true })
	p.file("agent.toml", "job_suspend_after = \"0\"\njob_end_after = \"100ms\"")
	q := newRequest(p.do("tick", p.path("ticks")))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	p.reachable(false)
	p.last().kill()
	time.Sleep(time.Second)
	n := p.dots("ticks")
	until(t, "it to go on", func() bool { return p.dots("ticks") > n })
	p.reachable(true)
	until(t, "the note", func() bool { return strings.Contains(c.notes.String(), "cannot suspend jobs on this computer") })
	c.Stop()
	c.Stop()
	if e := <-c.end; e.What != Ended || e.Limit != 0 {
		t.Errorf("%+v", e)
	}
}

func TestHoldOutside(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"wsl.exe", "docker"} {
		p := newPlace(t, nil)
		p.file("agent.toml", "job_suspend_after = \"0\"\njob_end_after = \"100ms\"")
		p.file("names", name)
		q := newRequest(p.do("tick", p.path("ticks")))
		c := p.call(q, nil)
		until(t, "the command", func() bool { return p.dots("ticks") > 0 })
		p.reachable(false)
		p.last().kill()
		time.Sleep(700 * time.Millisecond)
		if s := p.state(q); s != running {
			t.Fatalf("with %s in it, it is %s", name, s)
		}
		p.file("agent.toml", "job_suspend_after = \"0\"")
		p.file("names", "")
		until(t, "the suspension of the rest", func() bool { return p.state(q) == suspended })
		c.Leave()
	}
	// The system does not say what is in it.
	b := newPlace(t, nil)
	b.file("agent.toml", "job_suspend_after = \"0\"")
	b.file("blind", "")
	r := newRequest(b.do("tick", b.path("ticks")))
	blind := b.call(r, nil)
	until(t, "the command", func() bool { return b.dots("ticks") > 0 })
	b.reachable(false)
	b.last().kill()
	time.Sleep(700 * time.Millisecond)
	if s := b.state(r); s != running {
		t.Error("nobody knows what is in it, and it is ", s)
	}
	os.Remove(b.path("blind"))
	until(t, "the suspension", func() bool { return b.state(r) == suspended })
	blind.Leave()
	// One that starts after the first look is seen by the second.
	p := newPlace(t, func(s *setup) { s.Times.Inside = time.Minute })
	p.file("agent.toml", "job_suspend_after = \"0\"")
	p.file("names-late", "wsl.exe")
	q := newRequest(p.do("tick", p.path("ticks")))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	p.reachable(false)
	p.last().kill()
	until(t, "the second look", func() bool { return p.read("names") != "" })
	time.Sleep(200 * time.Millisecond)
	if n := p.dots("ticks"); p.state(q) != running {
		t.Error("it is ", p.state(q))
	} else {
		until(t, "it to go on", func() bool { return p.dots("ticks") > n })
	}
	c.Leave()
	for name, want := range map[string]bool{"WSL.EXE": true, "docker.exe": true, "wslhost.exe": false, "dockerd": false, "": false} {
		if isOutside(name) != want {
			t.Errorf("%q", name)
		}
	}
}

func TestHoldLimit(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.file("agent.toml", "job_suspend_after = \"500ms\"\njob_end_after = \"1s\"")
	q := newRequest(p.do("clean", p.path("state"), "0"))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.read("state") != "" })
	p.reachable(false)
	p.last().kill()
	until(t, "the suspension", func() bool { return p.state(q) == suspended })
	at := time.Now()
	until(t, "the end", func() bool { return p.state(q) == Ended })
	if took := time.Since(at); took < 700*time.Millisecond || took > 2*time.Second {
		t.Errorf("ended after %v", took)
	}
	p.reachable(true)
	if e := c.ends(Ended, 0); e.Limit != 1 { // it has cleaned up and says that all is well: the limit tells that it is not
		t.Errorf("%+v", e)
	}
	if c.out.String() != "ready cleaned" {
		t.Errorf("%q", c.out.String())
	}
	until(t, "the output to go", func() bool { return p.gone(q) })
}

// One that does not listen is ended after the time to clean up, and a new connection before the limit starts the count again.
func TestHoldLimitDeaf(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.file("agent.toml", "job_suspend_after = \"0\"\njob_end_after = \"2s\"")
	q := newRequest(p.do("deaf", p.path("ticks")))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	for range 2 {
		p.reachable(false)
		p.last().kill()
		until(t, "the suspension", func() bool { return p.state(q) == suspended })
		time.Sleep(1200 * time.Millisecond)
		p.reachable(true)
		until(t, "it to go on", func() bool { return p.state(q) == running })
	}
	p.reachable(false)
	p.last().kill()
	until(t, "the suspension", func() bool { return p.state(q) == suspended })
	at := time.Now()
	until(t, "the end", func() bool { return p.state(q) == Ended })
	if took := time.Since(at); took < 3500*time.Millisecond || took > 7*time.Second {
		t.Errorf("ended after %v", took)
	}
	p.reachable(true)
	if e := c.ends(Ended, killed); e.Limit != 2 {
		t.Errorf("%+v", e)
	}
	if isAlive(pidIn(t, p.read("ticks"))) {
		t.Error("it is still there")
	}
}

func TestHoldLimitChanges(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.file("agent.toml", "job_suspend_after = \"0\"\njob_end_after = \"1h\"")
	q := newRequest(p.do("tick", p.path("ticks")))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	p.reachable(false)
	p.last().kill()
	until(t, "the suspension", func() bool { return p.state(q) == suspended })
	p.file("agent.toml", "job_suspend_after = \"0\"\njob_end_after = \"10ms\"")
	until(t, "the end", func() bool { return p.state(q) == Ended })
	p.reachable(true)
	if e := <-c.end; e.What != Ended || e.Limit != 1 {
		t.Errorf("%+v", e)
	}
}

func TestHoldStop(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	c := p.call(newRequest(p.do("clean", p.path("state"), "3")), nil)
	until(t, "the command", func() bool { return p.read("state") != "" })
	c.Stop()
	c.ends(Ended, 3)
	if c.out.String() != "ready cleaned" {
		t.Errorf("%q", c.out.String())
	}

	c = p.call(newRequest(p.do("deaf", p.path("deaf"))), nil)
	until(t, "the command", func() bool { return p.dots("deaf") > 0 })
	at := time.Now()
	c.Stop()
	c.ends(Ended, killed)
	if took := time.Since(at); took < 1800*time.Millisecond {
		t.Errorf("ended after %v", took)
	}

	c = p.call(newRequest(p.do("deaf", p.path("deaf2"))), nil)
	until(t, "the command", func() bool { return p.dots("deaf2") > 0 })
	at = time.Now()
	c.Stop()
	c.Stop()
	c.ends(Ended, killed)
	if took := time.Since(at); took > 1500*time.Millisecond {
		t.Errorf("the second time it took %v", took)
	}
}

// Who cleans up is not suspended in the middle of it.
func TestHoldStopAndCut(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.file("agent.toml", "job_suspend_after = \"0\"")
	q := newRequest(p.do("clean", p.path("state"), "3", "700ms"))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.read("state") != "" })
	c.Stop()
	time.Sleep(200 * time.Millisecond)
	p.reachable(false)
	p.last().kill()
	until(t, "the end", func() bool { return p.state(q) == Ended })
	p.reachable(true)
	c.ends(Ended, 3)
}

// A wish to end that went into a dead line arrives with the next one. Without any line there is nobody to tell.
func TestHoldStopWithoutALine(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	c := p.call(newRequest(p.do("clean", p.path("state"), "3")), nil)
	until(t, "the command", func() bool { return p.read("state") != "" })
	p.last().silence()
	c.Stop()
	c.ends(Ended, 3)

	q := newRequest(p.do("tick", p.path("ticks")))
	c = p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	p.reachable(false)
	p.last().kill()
	until(t, "the note", func() bool { return strings.Contains(c.notes.String(), "goes on over there") })
	c.Stop()
	if e := <-c.end; e.What != Left {
		t.Errorf("%+v", e)
	}
	if s := p.state(q); s != running {
		t.Error("it is ", s)
	}
}

func TestHoldLost(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	q := newRequest(p.do("tick", p.path("ticks")))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 5 })
	pid := pidIn(t, p.read("ticks"))
	h, err := os.FindProcess(p.pid(q))
	if err != nil {
		t.Fatal(err)
	}
	h.Kill()
	if e := c.ends(Lost, 0); !e.Started || e.Why == "" {
		t.Errorf("%+v", e)
	}
	until(t, "the command to go with its holder", func() bool { return !isAlive(pid) })
	if n := strings.Count(p.read("ticks"), "pid"); n != 1 {
		t.Errorf("it was started %d times", n)
	}
	if !strings.Contains(c.out.String(), "tick") {
		t.Error("what was printed before is gone")
	}
}

func TestHoldLeftBehind(t *testing.T) {
	t.Parallel()
	p := newPlace(t, func(s *setup) { s.Times.Grace = 15 * time.Second })
	at := time.Now()
	p.call(newRequest(p.do("leave", p.path("ticks"))), nil).ends(Ended, 6)
	if took := time.Since(at); took > 10*time.Second {
		t.Errorf("it took %v", took)
	}
	if isAlive(pidIn(t, p.read("ticks"))) {
		t.Error("what it left behind goes on")
	}
}

func TestHoldFull(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	c := p.call(newRequest(p.do("lines", "2000")), nil)
	until(t, "the first lines", func() bool { return strings.Contains(c.out.String(), "line 9\n") })
	p.file("full", "")
	until(t, "the note", func() bool {
		return strings.Contains(c.notes.String(), "no space on ") && strings.Contains(c.notes.String(), " for the output of j")
	})
	n := len(c.out.String())
	time.Sleep(500 * time.Millisecond)
	if got := len(c.out.String()); got > n {
		t.Errorf("%d bytes came from a full disk", got-n)
	}
	os.Remove(p.path("full"))
	c.ends(Ended, 7)
	if got := strings.Split(c.out.String(), "\n"); len(got) != 2001 || got[1999] != "line 1999" {
		t.Errorf("%d lines", len(got))
	}

	// Nobody has to wait for room to get rid of it.
	c = p.call(newRequest(p.do("tick", p.path("ticks"))), nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	p.file("full", "")
	time.Sleep(100 * time.Millisecond)
	c.Stop()
	c.Stop()
	if e := <-c.end; e.What != Ended || !e.Short {
		t.Errorf("%+v", e)
	}
}

func TestHoldClosedStdin(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	// It never reads, so most of this is still on its way when it ends.
	p.call(newRequest(p.do("lines", "50")), noise(8<<20)).ends(Ended, 7)
	// It runs on although stdin stays open.
	r, w := io.Pipe()
	defer w.Close()
	p.call(newRequest(p.do("exit", "7")), r).ends(Ended, 7)
}

func TestHoldTwoSteps(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	q := newRequest(p.do("tick", p.path("one")))
	q.Step = "sone"
	r := q
	r.Step, r.Key, r.Args = "stwo", "two", p.do("exit", "7")
	c := p.call(q, nil)
	until(t, "the first step", func() bool { return p.dots("one") > 0 })
	p.call(r, nil).ends(Ended, 7)
	n := p.dots("one")
	until(t, "the first one to go on", func() bool { return p.dots("one") > n })
	c.Stop()
	c.Stop()
	c.Wait()
}

func TestSweep(t *testing.T) {
	base := t.TempDir()
	o := Options{Home: base, Times: Times{Keep: 7 * 24 * time.Hour}}
	day := 24 * time.Hour
	want := map[string]bool{}
	age := func(dir string, by time.Duration) {
		list, _ := os.ReadDir(dir)
		for _, e := range list {
			at := time.Now().Add(-by)
			os.Chtimes(filepath.Join(dir, e.Name()), at, at)
		}
	}
	for _, x := range []struct {
		state string
		age   time.Duration
		held  bool
		stays bool
	}{
		{Ended, 6 * day, false, true}, {Ended, 8 * day, false, false}, {Ended, 8 * day, true, true},
		{running, 6 * day, false, true}, {running, 8 * day, false, false}, {suspended, 8 * day, true, true},
		{claimed, time.Minute, false, true}, {claimed, 2 * time.Hour, false, false},
		{wasTaken, 6 * day, false, true}, {wasTaken, 8 * day, false, false},
	} {
		q := newRequest(nil)
		if err := o.claim(q); err != nil {
			t.Fatal(err)
		}
		if err := o.claim(q); !os.IsExist(err) {
			t.Error("the same name again: ", err)
		}
		dir := o.record(q.Name)
		r, err := readRecord(dir)
		if err != nil {
			t.Fatal(err)
		}
		r.State, r.Since = x.state, time.Now().Add(-x.age)
		r.write(dir)
		if x.held {
			free, err := lock(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer free()
			if _, err := lock(dir); err != errBusy {
				t.Error("two hold the same: ", err)
			}
		}
		age(dir, x.age)
		want[dir] = x.stays
	}
	// The clock was wrong and has jumped: all of them may be new. So they get a day in which they can be fetched.
	for range 2 {
		Sweep(o)
		for dir := range want {
			if _, err := os.Stat(dir); err != nil {
				t.Errorf("%s went at once", dir)
			}
		}
	}
	for dir := range want {
		at := time.Now().Add(-oldFor - time.Minute)
		os.Chtimes(filepath.Join(dir, fileOld), at, at)
	}
	Sweep(o)
	for dir, stays := range want {
		if _, err := os.Stat(dir); (err == nil) != stays {
			t.Errorf("%s: %v, want %v", dir, err, stays)
		}
	}
	// One that has changed since is not old any more, whatever it was before.
	q := newRequest(nil)
	o.claim(q)
	dir := o.record(q.Name)
	age(dir, 8*day)
	Sweep(o)
	if r, err := readRecord(dir); err != nil || r.write(dir) != nil {
		t.Fatal(err)
	}
	Sweep(o)
	if _, err := os.Stat(filepath.Join(dir, fileOld)); err == nil {
		t.Error("the mark is still there")
	}
}

// A record is written while the Sweep of another dmc-agent job looks at it: its only file has another name a moment later. That is not old.
func TestSweepLooksAtANewOne(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	over := make(chan error, 1)
	r := record{Hold: Language}
	if err := r.write(dir); err != nil {
		t.Fatal(err)
	}
	go func() {
		for range 300 {
			os.Remove(filepath.Join(dir, fileJob))
			if err := r.write(dir); err != nil {
				over <- err
				return
			}
		}
		over <- nil
	}()
	for {
		if at := newest(dir); time.Since(at) > halfDone {
			t.Fatal("it seems to be of ", at)
		}
		select {
		case err := <-over:
			if err != nil {
				t.Error(err)
			}
			return
		default:
		}
	}
}

// Before a claimed record goes it says that nothing is started any more: a holder can come to it in that moment. Here it cannot go, so what
// it says is seen.
func TestSweepSaysItFirst(t *testing.T) {
	t.Parallel()
	o := Options{Home: t.TempDir(), Times: DefaultTimes()}
	q := newRequest(nil)
	if err := o.claim(q); err != nil {
		t.Fatal(err)
	}
	dir := o.record(q.Name)
	long := time.Now().Add(-oldFor - 2*time.Hour)
	for _, name := range []string{fileJob, fileOld, "open"} {
		if name != fileJob {
			os.WriteFile(filepath.Join(dir, name), nil, 0o600)
		}
		os.Chtimes(filepath.Join(dir, name), long, long)
	}
	f, err := os.Open(filepath.Join(dir, "open")) // for Windows, and the rights for Linux
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	os.Chmod(o.records(), 0o500)
	defer os.Chmod(o.records(), 0o700)
	Sweep(o)
	r, err := readRecord(dir)
	if isGone(err) {
		t.Skip("nothing keeps this user from removing it")
	}
	if err != nil || r.State != wasTaken || !r.last().Never {
		t.Errorf("%v: %+v", err, r)
	}
}

// Nothing that a person has typed gets to the disk, except what the command itself prints.
func TestHoldWritesNoSecret(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	q := newRequest(append(p.do("tick", p.path("ticks")), "a-secret-word"))
	q.Env = []string{"TOKEN=another-secret-word"}
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	filepath.WalkDir(p.path("dmc-jobs"), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == fileSocket || d.Name() == fileLock {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil || strings.Contains(string(b), "secret-word") {
			t.Errorf("%s: %v", path, err)
		}
		return nil
	})
	c.Stop()
	c.Stop()
	c.Wait()
}

// An uninstall tells by it which jobs would end.
func TestNameOf(t *testing.T) {
	for _, n := range []Name{{Project: "shop", Job: "j142"}, {Project: "shop", Job: "j142", Step: "s1"}, {Project: "a-j1-b", Job: "j2"}} {
		o := Options{Home: t.TempDir()}
		if got, ok := NameOf(o.record(n)); !ok || got != n {
			t.Errorf("%s is taken for %+v, %v", o.record(n), got, ok)
		}
	}
	for _, dir := range []string{"", ".", "j142", "shop", "shop-142", "Shop-j142", "shop-j142-1"} {
		if got, ok := NameOf(dir); ok {
			t.Errorf("%q is taken for %+v", dir, got)
		}
	}
}

// It is the name that the controller takes: another one would be refused only here, after the job has its seat.
func TestTheNameOfAProject(t *testing.T) {
	for project, want := range map[string]bool{"shop": true, "a": true, "a-1": true, "3d-shop": false, "shop-": false, "": false, "a_b": false, "abcdefghijklmnopq": false} {
		if err := (Name{Project: project, Job: "j1"}).check(); (err == nil) != want {
			t.Errorf("%q: %v", project, err)
		}
	}
}
