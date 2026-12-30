package host

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// newer stands for what changes the program. It only writes down what it is asked for.
type newer struct {
	bad    string // why the file may not take the place any more
	taken  bool   // an install works here
	mu     sync.Mutex
	began  []conf.Program // guarded by mu
	marks  int
	clears int
	ends   chan error // what the other program ends with
	lacks  []string
}

func (n *newer) Good(conf.Program) error {
	if n.bad != "" {
		return errors.New(n.bad)
	}
	return nil
}

func (n *newer) Begin(_ context.Context, p conf.Program) error {
	n.mu.Lock()
	n.began = append(n.began, p)
	n.mu.Unlock()
	return <-n.ends
}

func (n *newer) Mark() { n.marks++ }

func (n *newer) Clear() bool {
	if !n.taken {
		n.clears++
	}
	return !n.taken
}

func (n *newer) Lacks(context.Context) []string { return n.lacks }

// watched is a renewal, and the computer as it looks at the moment.
type watched struct {
	*testing.T
	*newer
	r      *renewal
	path   string
	now    present
	status *Status // of the last look
	said   []string
}

func watches(t *testing.T) *watched {
	t.Helper()
	w := &watched{T: t, newer: &newer{ends: make(chan error, 1)}, path: filepath.Join(t.TempDir(), "update.json")}
	w.now = present{status: &Status{State: Up}, conn: time.Now()}
	w.again()
	return w
}

// again is another start of the agent.
func (w *watched) again() {
	w.r = &renewal{Updater: w.newer, path: w.path, say: func(text string) { w.said = append(w.said, text) }, most: time.Minute, poke: func() {}}
}

var two = conf.Program{Version: "0.0.2", SHA256: strings.Repeat("b", 64)}

func (w *watched) agrees(ago time.Duration) {
	w.Helper()
	w.change(func(u *conf.Update) { u.Agreed = &conf.Agreed{Program: two, At: time.Now().Add(-ago).UTC()} })
}

func (w *watched) change(change func(u *conf.Update)) {
	w.Helper()
	if _, err := conf.ChangeUpdate(w.Context(), w.path, func(u *conf.Update) bool { change(u); return true }); err != nil {
		w.Fatal(err)
	}
}

func (w *watched) file() conf.Update {
	w.Helper()
	u, err := conf.LoadUpdate(w.path)
	if err != nil {
		w.Fatal(err)
	}
	return u
}

// looks is one look of the agent. step is what the status has to say of the update then; empty: that there is none.
func (w *watched) looks(step, why string) {
	w.Helper()
	s := *w.now.status
	w.status = &s
	p := w.now
	p.status = w.status
	w.r.look(w.Context(), p)
	is, text := "", ""
	if s.Update != nil {
		is, text = s.Update.Step, s.Update.Why
	}
	if is != step || !strings.Contains(text, why) || (text == "") != (why == "") {
		w.Fatalf("the update %q: %s; want %q: %s\n%s", is, text, step, why, strings.Join(w.said, "\n"))
	}
	if closed := w.r.trouble() != ""; closed != (step == Closes || step == Changes && w.r.ended != nil) {
		w.Fatalf("no new job shall come: %v, and it %s", closed, step)
	}
}

// answered lets the controller use a report that was made just now.
func (w *watched) answered() {
	w.now.report = &wire.Report{}
	if text := w.r.trouble(); text != "" {
		w.now.report.Troubles = []wire.Trouble{{Machine: "win-2", Reason: "something else; " + text}}
	}
	time.Sleep(time.Millisecond) // the clock of Windows goes in steps
	w.now.used = time.Now()
	time.Sleep(time.Millisecond)
}

// ended is what is written of an update that did not come to its end.
func (w *watched) ended(why string) {
	w.Helper()
	u := w.file()
	if u.Agreed != nil || u.Last == nil || u.Last.Program != two || u.Last.Done || u.Last.Broken || !strings.Contains(u.Last.Why, why) {
		w.Fatalf("%+v, want %s", u.Last, why)
	}
	if l := w.status.Updated; l == nil || !strings.Contains(l.Why, why) {
		w.Fatalf("the status says %+v, want %s", l, why)
	}
	if w.r.trouble() != "" {
		w.Fatal("no job comes any more")
	}
}

// ready brings it to where the next look begins with the change.
func (w *watched) ready() {
	w.Helper()
	w.looks("", "")
	w.agrees(0)
	w.looks(Closes, "")
	w.answered()
	w.looks(Closes, "")
	w.answered()
}

func (w *watched) hasBegun(want int) {
	w.Helper()
	time.Sleep(20 * time.Millisecond)
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.began) != want || want > 0 && w.began[want-1] != two {
		w.Fatalf("it has begun %v, want %d", w.began, want)
	}
}

// A new version waits for the last job, and for the last connection. While it waits, jobs come. Only then none comes any more.
func TestAnUpdateWaitsUntilNothingRuns(t *testing.T) {
	w := watches(t)
	w.looks("", "")
	w.agrees(0)
	s := w.now.status
	s.Jobs = []Job{{ID: "j1", Project: "demo"}, {ID: "j2", Project: "shop"}}
	s.Carried = 1
	w.looks(Waits, "j1 of demo, j2 of shop run here")
	s.Jobs = s.Jobs[:1]
	w.looks(Waits, "j1 of demo runs here")
	s.Jobs = nil
	w.now.held = []Held{{Working: true}}
	w.looks(Waits, "a command of dmc run --there works here")
	w.now.held = []Held{{}} // only its output waits to be fetched
	w.looks(Waits, "somebody works here over SSH")
	s.Carried = 0
	s.State = Lost
	w.looks(Waits, "this computer is not connected to its controller")
	s.State = Up
	w.looks(Closes, "")
	for range 3 {
		w.looks(Closes, "") // nothing has come from the controller since
	}
	w.answered()
	w.looks(Closes, "")
	w.looks(Closes, "") // the same answer
	w.hasBegun(0)
	w.answered()
	w.looks(Changes, "")
	w.hasBegun(1)
	if a := w.file().Agreed; a == nil || a.Program != two || a.Begun.IsZero() {
		t.Errorf("%+v", a)
	}
	w.looks(Changes, "")
	w.hasBegun(1)
}

// The controller has given a seat before it has heard that none shall be given.
func TestASeatThatIsGivenAtThatMoment(t *testing.T) {
	for _, late := range []bool{false, true} { // it is known with the first answer, or only with the one after that
		w := watches(t)
		w.looks("", "")
		w.agrees(0)
		w.looks(Closes, "")
		if w.answered(); late {
			w.looks(Closes, "")
			w.answered()
		}
		w.now.status.Jobs = []Job{{ID: "j7", Project: "shop"}}
		w.looks(Waits, "j7 of shop runs here")
		w.answered() // now without the word about the update
		w.looks(Waits, "j7 of shop runs here")
		w.now.status.Jobs = nil
		w.looks(Closes, "")
		w.looks(Closes, "")
		w.answered()
		w.looks(Closes, "") // what was heard before does not count any more
		w.hasBegun(0)
		w.answered()
		w.looks(Changes, "")
		w.hasBegun(1)
	}
}

// Over another connection nothing is known of what the controller has heard over the one before.
func TestAnotherConnectionWhileItCloses(t *testing.T) {
	w := watches(t)
	w.looks("", "")
	w.agrees(0)
	w.looks(Closes, "")
	w.answered()
	w.looks(Closes, "")
	w.now.conn = time.Now()
	w.answered()
	w.looks(Closes, "")
	w.hasBegun(0)
	w.answered()
	w.looks(Changes, "")
}

// What ends a yes, and that nothing is changed then.
func TestWhatEndsAYes(t *testing.T) {
	t.Run("a new start of the agent", func(t *testing.T) {
		w := watches(t)
		w.looks("", "")
		w.now.status.Jobs = []Job{{ID: "j1", Project: "demo"}}
		w.agrees(0)
		w.looks(Waits, "j1 of demo runs here")
		clears := w.clears
		w.again()
		w.looks("", "")
		w.ended("the agent was started again while it waited")
		if w.clears != clears+1 || w.marks < 2 {
			t.Error("the new file is still there")
		}
	})
	t.Run("24 hours", func(t *testing.T) {
		w := watches(t)
		w.looks("", "")
		w.now.status.Jobs = []Job{{ID: "j1", Project: "demo"}}
		w.agrees(24*time.Hour - time.Second)
		w.looks(Waits, "j1 of demo runs here")
		w.agrees(24 * time.Hour)
		w.looks("", "")
		w.ended("it has waited for 24 h 00, at last because j1 of demo runs here")
		w.now.status.Jobs = nil
		w.looks("", "")
	})
	t.Run("a clock that was set back", func(t *testing.T) {
		w := watches(t)
		w.looks("", "")
		w.agrees(-time.Hour)
		w.looks("", "")
		w.ended("nobody can tell any more how long ago")
	})
	t.Run("a cancel while it waits", func(t *testing.T) {
		w := watches(t)
		w.looks("", "")
		w.agrees(0)
		w.looks(Closes, "")
		w.change(func(u *conf.Update) { u.End(time.Now(), "somebody has stopped it", false) })
		w.looks("", "")
		w.ended("somebody has stopped it")
	})
	t.Run("another file", func(t *testing.T) {
		w := watches(t)
		w.ready()
		w.bad = "the new program is another file now"
		w.looks("", "")
		w.ended("the new program is another file now")
		clears := w.clears
		if w.looks("", ""); w.clears != clears+1 {
			t.Error("the new file is still there")
		}
	})
	t.Run("a file that nobody can read", func(t *testing.T) {
		w := watches(t)
		w.ready()
		if err := os.WriteFile(w.path, []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		w.looks("", "")
		w.looks("", "")
		if n := slices.IndexFunc(w.said, func(text string) bool { return strings.Contains(text, "nobody has agreed to one") }); n < 0 || w.r.trouble() != "" {
			t.Errorf("%q", w.said)
		}
	})
}

// The other program could not do its work, and this agent still runs: jobs come again, and it is known why.
func TestAnUpdateThatEndsWithoutAChange(t *testing.T) {
	t.Run("it says why", func(t *testing.T) {
		w := watches(t)
		w.ready()
		w.looks(Changes, "")
		w.change(func(u *conf.Update) { u.End(time.Now(), "another install works here", false) })
		w.ends <- errors.New("exit status 1")
		time.Sleep(20 * time.Millisecond)
		w.looks("", "")
		w.ended("another install works here")
	})
	t.Run("it cannot be started", func(t *testing.T) {
		w := watches(t)
		w.ready()
		w.looks(Changes, "")
		w.ends <- errors.New("access is denied")
		time.Sleep(20 * time.Millisecond)
		w.looks("", "")
		w.ended("could not work: access is denied")
	})
	t.Run("somebody has connected over SSH", func(t *testing.T) { // the yes still counts
		w := watches(t)
		w.ready()
		w.looks(Changes, "")
		w.change(func(u *conf.Update) { u.Agreed.Begun = time.Time{} })
		w.now.status.Carried = 1
		w.ends <- errors.New("exit status 1")
		time.Sleep(20 * time.Millisecond)
		w.looks(Waits, "somebody works here over SSH")
		if a := w.file().Agreed; a == nil || a.Program != two {
			t.Fatalf("%+v", a)
		}
		w.now.status.Carried = 0
		w.looks(Closes, "")
		w.answered()
		w.looks(Closes, "")
		w.answered()
		w.looks(Changes, "")
		w.hasBegun(2)
	})
	t.Run("it hangs", func(t *testing.T) {
		w := watches(t)
		w.ready()
		w.looks(Changes, "")
		w.r.most = -1 // not 0: the clock of Windows can stand still from the begin to the next look
		w.looks("", "")
		w.ended("has not begun within")
		// The next one waits until that program has gone: two of them would be in each other's way.
		w.agrees(0)
		w.looks(Waits, "the program of the last update has not ended")
		w.ends <- nil
		time.Sleep(20 * time.Millisecond)
		w.looks(Closes, "")
	})
}

// What an agent finds of an update that an earlier one has begun.
func TestAnAgentThatStartsInTheMiddleOfAnUpdate(t *testing.T) {
	begun := func(t *testing.T, version string) *watched {
		w := watches(t)
		w.change(func(u *conf.Update) {
			u.Agreed = &conf.Agreed{Program: conf.Program{Version: version, SHA256: two.SHA256}, At: time.Now().UTC(), Begun: time.Now().UTC()}
		})
		return w
	}
	t.Run("the other program looks at it", func(t *testing.T) {
		w := begun(t, two.Version)
		w.taken = true
		for range 3 {
			w.looks(Changes, "")
		}
		if a := w.file().Agreed; a == nil || w.clears > 0 || w.r.trouble() != "" {
			t.Errorf("%+v, %d", a, w.clears)
		}
		w.change(func(u *conf.Update) { u.End(time.Now(), "", false) })
		w.taken = false
		if w.looks("", ""); w.status.Updated == nil || !w.status.Updated.Done {
			t.Errorf("%+v", w.status.Updated)
		}
	})
	t.Run("a power cut before the change", func(t *testing.T) {
		w := begun(t, two.Version)
		w.looks("", "")
		w.ended("the update was ended before it was done")
	})
	t.Run("a power cut after the change", func(t *testing.T) {
		w := begun(t, Version)
		if w.looks("", ""); w.file().Agreed != nil || w.status.Updated == nil || !w.status.Updated.Done {
			t.Errorf("%+v", w.status.Updated)
		}
	})
	t.Run("somebody has installed this version while the yes to it waited", func(t *testing.T) {
		w := watches(t)
		w.change(func(u *conf.Update) {
			u.Agreed = &conf.Agreed{Program: conf.Program{Version: Version, SHA256: two.SHA256}, At: time.Now().UTC()}
		})
		if w.looks("", ""); w.file().Agreed != nil || w.status.Updated == nil || !w.status.Updated.Done || len(w.said) != 0 {
			t.Errorf("%+v, said %q", w.status.Updated, w.said)
		}
	})
	t.Run("somebody has installed this version after it was not put in place", func(t *testing.T) {
		w := watches(t)
		for version, says := range map[string]bool{Version: false, two.Version: true} {
			w.change(func(u *conf.Update) {
				u.Last = &conf.Tried{Program: conf.Program{Version: version, SHA256: two.SHA256}, At: time.Now().UTC(), Why: "somebody at this computer has stopped it"}
			})
			if w.looks("", ""); (w.status.Updated != nil) != says {
				t.Errorf("%s runs, and of %s the status says %+v", Version, version, w.status.Updated)
			}
		}
	})
	t.Run("a file without a yes", func(t *testing.T) {
		w := watches(t)
		w.taken = true
		w.looks("", "")
		w.taken = false
		w.looks("", "")
		if w.looks("", ""); w.clears != 1 {
			t.Errorf("it was cleared away %d times", w.clears)
		}
	})
}

// Somebody says cancel at the moment in which it would begin.
func TestACancelAtTheLastMoment(t *testing.T) {
	w := watches(t)
	w.ready()
	w.r.Updater = cancels{w}
	w.looks("", "")
	w.r.Updater = w.newer
	w.hasBegun(0)
	w.ended("somebody has stopped it")
}

// cancels is a look at the file during which somebody says cancel.
type cancels struct{ *watched }

func (c cancels) Good(conf.Program) error {
	c.change(func(u *conf.Update) { u.End(time.Now(), "somebody has stopped it", false) })
	return nil
}

// What is not as it should be is in the status, until it is.
func TestWhatAnAgentLacks(t *testing.T) {
	w := watches(t)
	w.lacks = []string{"The SSH server for jobs is of an older version"}
	ctx, stop := context.WithCancel(t.Context())
	pokes := make(chan struct{}, 10)
	w.r.poke = func() { pokes <- struct{}{} }
	done := make(chan struct{})
	go func() { w.r.watch(ctx); close(done) }()
	<-pokes
	if w.looks("", ""); !slices.Equal(w.status.Lacks, w.lacks) || len(w.said) != 1 || !strings.HasSuffix(w.said[0], "dmc-agent install") {
		t.Errorf("%q, %q", w.status.Lacks, w.said)
	}
	stop()
	<-done
}

// An agent that nobody has installed has no such thing.
func TestAnAgentThatIsNotInstalled(t *testing.T) {
	w := watches(t)
	w.agrees(0)
	w.r.Updater = nil
	if w.looks("", ""); w.file().Agreed == nil {
		t.Error("it has changed the file")
	}
}
