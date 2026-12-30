package hold

import (
	"encoding/json"
	"fmt"
	mathrand "math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fate is one command with two drives, in whatever order things happen to it.
type fate struct {
	*place
	q       Request
	d, e    disk   // d goes away and is replaced too; e only fills up
	other   string // the folder that stands for it
	others  int
	killed  bool // its holder
	stopped bool
	early   bool // its first connection was cut before anything had started
	calls   []*caller
	did     []string
	again   sync.WaitGroup // the late requests
	waits   chan struct{}  // closed to let the one go on that stands behind its place

	mu      sync.Mutex
	fetched bool     // somebody has all of its output and its exit code
	over    []string // who was told that it is over before it had started
	exits   []string // each exit code that somebody was told
	wrong   []string
}

// hears compares one word with what is so at this moment: the command itself is asked, and nothing of dmc.
func (f *fate) hears(who string, s State) {
	f.mu.Lock()
	defer f.mu.Unlock()
	over := s.What == Lost || s.What == Ended || s.Never
	if over && f.ran() == 0 {
		f.over = append(f.over, fmt.Sprintf("%s: %+v", who, s))
	}
	if over && f.works() {
		f.wrong = append(f.wrong, fmt.Sprintf("%s was told that it is over, and it works: %+v", who, s))
	}
	if text := strconv.FormatInt(s.Exit, 10); (s.What == Ended || s.Past) && s.Unable == 0 && !slices.Contains(f.exits, text) {
		f.exits = append(f.exits, text)
	}
	// It ends with 7, and with 95 when it began while its folder for temporary files was away. Only who stops it gets another code.
	if (s.What == Ended || s.Past) && s.Unable == 0 && s.Exit != 7 && s.Exit != 95 && !f.stopped {
		f.wrong = append(f.wrong, fmt.Sprintf("%s was told an exit code that is not its own: %+v", who, s))
	}
}

func (f *fate) works() bool {
	pid, err := strconv.Atoi(f.read("ran.pid"))
	return err == nil && isAlive(pid)
}

// late asks once more for the start, as a Call does whose first connection was cut.
func (f *fate) late() Request {
	q := f.q
	q.Want, q.Again = wantRun, true
	return q
}

// behind is a late request that has passed its place. It stands there until f.waits is closed.
func (f *fate) behind() {
	goes, first := make(chan struct{}), true
	f.waits = goes
	f.again.Add(1)
	go func() {
		defer f.again.Done()
		o := options(f.base, f.s)
		o.Home = os.TempDir() // this program goes there, and must not stay in the folder of the test
		c, end := o.reach(f.late(), func() {
			if first {
				first = false
				<-goes
			}
		})
		if c == nil {
			f.hears("the one behind its place", end.st)
			return
		}
		l := newLine(c, 2*time.Second)
		defer l.close()
		if writeLine(l.c, environ{os.Environ(), nil}) == nil && writeLine(l.c, f.late()) == nil {
			f.word("the one behind its place", l)
		}
	}()
}

// word takes the first word about the command that comes over a connection.
func (f *fate) word(who string, l *line) {
	for {
		kind, data, err := l.get()
		if err != nil {
			return
		}
		var s State
		if kind == toldKind && json.Unmarshal(data, &s) == nil {
			f.hears(who, s)
			return
		}
	}
}

func (f *fate) note(format string, a ...any) { f.did = append(f.did, fmt.Sprintf(format, a...)) }

// follow follows a caller to its end.
func (f *fate) follow(c *caller) {
	f.calls = append(f.calls, c)
	f.again.Add(1)
	go func() {
		defer f.again.Done()
		x := c.Wait()
		f.hears(c.want, x.State)
		f.mu.Lock()
		defer f.mu.Unlock()
		switch out := c.out.String(); {
		case x.What == Ended && !x.Past && f.ran() == 1 && out == "all of it":
			f.fetched = true
		case x.What == Ended && !x.Past && f.ran() == 1 && x.Unable == 0 && !f.stopped:
			f.wrong = append(f.wrong, fmt.Sprintf("an end without the output: %q, %+v", out, x))
		}
	}()
}

// back brings the drive that was away. When the command has begun on the one that stood for it, that one is it from now on.
func (f *fate) back() {
	f.answers()
	if _, err := os.Lstat(f.path("pulled-d")); err == nil {
		if f.other != "" && f.stateOn("d", f.q) != "" {
			os.Remove(f.path("pulled-d"))
		} else {
			if f.other != "" {
				os.Remove(f.path("disk-d"))
			}
			f.plug("d")
		}
	}
	f.other, f.d.Gone, f.d.Free, f.d.Out, f.e.Free = "", "", 50, false, 50
	f.drives(f.d, f.e)
}

func (f *fate) step() {
	time.Sleep(time.Duration(mathrand.IntN(4)*mathrand.IntN(40)) * time.Millisecond)
	_, gone := os.Lstat(f.path("pulled-d"))
	n := mathrand.IntN(17)
	switch {
	case f.early && f.ran() == 0: // most of what can go wrong with a start happens before it
		n = []int{3, 9, 9, 14, 15, 17, 17}[mathrand.IntN(7)]
	case n >= 14 && !f.early && !strings.Contains(f.calls[0].notes.String(), "the line is down"):
		n = 0 // nobody asks again before the first connection was cut
	}
	switch n {
	case 0, 1:
		f.note("cut")
		if l := f.last(); l != nil {
			l.kill()
		}
	case 2:
		f.note("all leave")
		for _, c := range f.calls {
			c.Leave()
		}
	case 3, 4:
		f.note("attach")
		f.follow(f.place.back(f.q))
	case 5:
		if mathrand.IntN(3) == 0 {
			f.note("stop")
			f.mu.Lock()
			f.stopped = true
			f.mu.Unlock()
			f.follow(f.ask(f.q))
		}
	case 6:
		if h, err := os.FindProcess(f.pid(f.q)); mathrand.IntN(3) == 0 && f.pid(f.q) != 0 && err == nil && isHolder(f.pid(f.q), f.base) {
			f.note("kill")
			f.killed = true
			h.Kill()
		}
	case 7:
		f.d.Free, f.e.Free = int64(mathrand.IntN(2)*50), int64(mathrand.IntN(2)*50)
		f.note("free %d, %d", f.d.Free, f.e.Free)
		f.drives(f.d, f.e)
	case 8:
		f.d.Out = !f.d.Out
		f.note("out of the list %v", f.d.Out)
		f.drives(f.d, f.e)
	case 9, 10:
		if gone == nil {
			f.note("back")
			f.back()
			return
		}
		f.pull("d")
		if mathrand.IntN(2) == 0 {
			f.note("another drive")
			f.others++
			f.other = f.path(fmt.Sprintf("other-%d", f.others))
			os.MkdirAll(filepath.Join(f.other, "jobs"), 0o700)
			link(f.t, f.path("disk-d"), f.other)
		} else {
			f.note("away")
			f.d.Gone = "it is not there"
			f.drives(f.d, f.e)
		}
	case 11:
		f.note("hangs")
		f.file("hangs", "disk-d")
	case 12, 13:
		f.note("it may end")
		f.file("go", "")
	case 14:
		f.note("a late request")
		c, err := f.dial(f.t.Context())
		if err != nil {
			f.t.Fatal(err)
		}
		f.again.Add(1)
		go func() {
			defer f.again.Done()
			l := newLine(c, 2*time.Second)
			defer l.close()
			if _, err := greeting(l.r); err == nil && writeLine(l.c, f.late()) == nil {
				f.word("a late request", l)
			}
		}()
	case 15, 16:
		if f.waits == nil {
			f.note("a late request stands behind its place")
			f.behind()
			return
		}
		f.note("it goes on")
		close(f.waits)
		f.waits = nil
	case 17:
		if f.stateOn("d", f.q) == claimed && !isHeld(f.on("d", f.q)) {
			f.note("a holder waits for its request")
			options(f.base, f.s).spawn(f.t.Context(), f.q, f.on("d", f.q))
			for end := time.Now().Add(time.Second); time.Now().Before(end) && !isHeld(f.on("d", f.q)); {
				time.Sleep(5 * time.Millisecond)
			}
		}
	}
}

// Whatever happens to a command and its drives: it never starts twice, only one drive has it, and what it has written and its exit code are
// there as long as nobody has fetched them. Who is told that it is over is told so of one that does not work and never starts later, and with
// no exit code but its own, always the same one. When every drive is back, there is an answer. $DMC_TEST_ROUNDS asks for more of it.
func TestAnyOrder(t *testing.T) {
	t.Parallel()
	rounds, seen := 36, map[string]int{}
	if s := os.Getenv("DMC_TEST_ROUNDS"); s != "" {
		fmt.Sscan(s, &rounds)
	}
	for i := range rounds {
		p := newPlace(t, func(s *setup) { s.Times.Drive, s.Times.First = time.Second, 3*time.Second })
		f := &fate{place: p, d: disk{Name: "d", Kind: "ssd", Size: 100, Free: 50}, e: disk{Name: "e", Kind: "hdd", Size: 100, Free: 50}}
		os.MkdirAll(p.path("real/jobs"), 0o700)
		link(t, p.path("disk-d"), p.path("real"))
		p.drives(f.d, f.e)
		f.q = newRequest(p.do("gate", p.path("ran"), p.path("go")))
		f.q.Spare = 10 << 30
		if f.early = mathrand.IntN(3) == 0; f.early {
			f.note("the first request is cut behind its place")
			f.q.Want = wantRun
			if _, _, end, err := options(p.base, p.s).place(f.q); end != nil || err != nil {
				t.Fatal(end, err)
			}
		} else {
			f.follow(p.call(f.q, nil))
		}
		for range 4 + mathrand.IntN(9) {
			f.step()
		}
		f.note("the end")
		f.back()
		p.file("go", "")
		if f.waits != nil {
			close(f.waits)
		}
		if mathrand.IntN(2) == 0 {
			for _, c := range f.calls {
				c.Leave()
			}
		}
		f.again.Wait()
		x := f.place.back(f.q)
		e := x.Wait()
		// The last one has just left, or the system still ends what a killed holder has left, which can take ten seconds. Every drive is back, so
		// there is an answer then, except about a command that never got a place. On a slow computer nobody may have greeted within Times.First:
		// then nothing was asked yet.
		_, never := os.Stat(filepath.Join(options(p.base, p.s).seat(f.q.Name), whereFile("")))
		away := func() bool {
			return e.What == Away || e.What == Refused && !e.Never && (e.Held || e.Code == 69) && !isGone(never)
		}
		for end := time.Now().Add(25 * time.Second); away() && time.Now().Before(end); e = x.Wait() {
			if e.What == Away { // that is only slow, but many of them would be a sign of something else
				seen["attached again after Away"]++
			}
			time.Sleep(50 * time.Millisecond)
			x = f.place.back(f.q)
		}
		f.hears("the last one", e.State)
		if away() {
			f.wrong = append(f.wrong, "nobody gets to it any more")
		}
		if len(f.exits) > 1 {
			f.wrong = append(f.wrong, "it has several exit codes: "+strings.Join(f.exits, ", "))
		}
		n, places := p.ran(), 0
		for _, d := range []string{"d", "e"} {
			if s := p.stateOn(d, f.q); s != "" && s != claimed { // a claim that was cut before anything led to it has started nothing
				places++
			}
		}
		if n > 0 && len(f.over) > 0 {
			f.wrong = append(f.wrong, "it has started behind that: "+strings.Join(f.over, "; "))
		}
		lost := n == 1 && !f.killed && !f.fetched && !(e.What == Ended && (e.Exit == 7 || f.stopped) && x.out.String() == "all of it")
		if n > 1 || places > 1 || lost || len(f.wrong) > 0 {
			var notes []string
			for _, c := range append(f.calls, x) {
				notes = append(notes, c.notes.String())
			}
			t.Fatalf("round %d: it ran %d times, on %d drives, fetched %v, lost %v, %q\nat last %+v %q\nwhat happened: %s\n%s", i, n, places, f.fetched, lost, f.wrong, e, x.out.String(), strings.Join(f.did, "; "), strings.Join(notes, "--\n"))
		}
		seen[fmt.Sprintf("%s, ran %d, killed %v, stopped %v", e.What, n, f.killed, f.stopped)]++
		p.clean()
	}
	t.Log(seen)
}
