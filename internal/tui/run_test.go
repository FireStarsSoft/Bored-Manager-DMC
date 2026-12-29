package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// screen is a terminal without a window.
type screen struct {
	mu         sync.Mutex
	out        strings.Builder
	seen       int // of out, by shown
	w, h       int
	keys       chan string
	stopped    chan struct{}
	restored   bool
	readEnded  bool // the last read is over
	brokenRead bool
	full       bool // nothing can be written
}

func newScreen() *screen {
	return &screen{w: 120, h: 30, keys: make(chan string), stopped: make(chan struct{})}
}

func (s *screen) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.full {
		return 0, errors.New("no window")
	}
	return s.out.Write(p)
}

func (s *screen) size() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w, s.h
}

func (s *screen) read(wait time.Duration) ([]byte, error) {
	var late <-chan time.Time
	if wait > 0 {
		late = time.After(wait)
	}
	if s.brokenRead {
		panic("read is broken")
	}
	select {
	case k, ok := <-s.keys:
		if !ok {
			return nil, errors.New("hung up")
		}
		return []byte(k), nil
	case <-late:
		return nil, nil
	case <-s.stopped:
		time.Sleep(time.Millisecond) // a system needs a moment
		s.readEnded = true
		return nil, errStopped
	}
}

func (s *screen) stop()                     { close(s.stopped) }
func (s *screen) restore()                  { s.restored = true }
func (s *screen) resized() <-chan os.Signal { return nil }

// shown returns what was written since the last call.
func (s *screen) shown() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	from := s.seen
	s.seen = s.out.Len()
	return s.out.String()[from:]
}

// source answers from a file.
type source struct {
	mu    sync.Mutex
	a     *view.Answer
	err   error
	panic bool
	hang  bool
	slow  time.Duration
	every time.Duration // the option --refresh
	asked int
	hour  *view.Answer // for every question for Curves; nil: an error
	jobs  []string

	lag        time.Duration // of an answer with Curves
	past       []string      // what was asked for them
	open, most int           // the questions for them that wait now, and at most
}

func (s *source) Overview(ctx context.Context) (*view.Answer, error) {
	s.mu.Lock()
	s.asked++
	a, err, hang := s.a, s.err, s.hang
	s.mu.Unlock()
	select {
	case <-time.After(s.slow):
	case <-ctx.Done():
	}
	if s.panic {
		panic("the source is broken")
	}
	if hang {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return a, err
}

func (s *source) Job(_ context.Context, id string) (*view.Answer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.jobs = append(s.jobs, id)
	return s.a, nil
}

func (s *source) Curves(_ context.Context, machine string, long int64) (*view.Answer, error) {
	s.mu.Lock()
	s.past = append(s.past, fmt.Sprintf("%s %d", machine, long))
	s.open++
	s.most = max(s.most, s.open)
	s.mu.Unlock()
	time.Sleep(s.lag)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.open--
	if s.hour == nil {
		return nil, errors.New("this source has no curves")
	}
	return s.hour, nil
}

func (s *source) Next() time.Time { return time.Now().Add(3 * time.Second) }

func (s *source) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.asked
}

// session runs show, lets f use it, and checks that the terminal is given back.
func session(t *testing.T, src *source, f func(s *screen, end chan os.Signal, cancel func())) (err error, panicked any) {
	t.Helper()
	var s *screen
	synctest.Test(t, func(t *testing.T) {
		s = newScreen()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		end, done := make(chan os.Signal, 1), make(chan struct{})
		go func() {
			defer close(done)
			defer func() { panicked = recover() }()
			err = show(ctx, src, s, None, false, end, src.every)
			if !s.readEnded && !strings.HasPrefix(errText(err), "the terminal is gone") {
				t.Error("it came back while the reader could still take a key")
			}
		}()
		synctest.Wait()
		f(s, end, cancel)
		time.Sleep(10 * time.Millisecond)
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Error("it goes on")
			cancel()
			<-done
		}
		select {
		case <-s.stopped:
		default:
			t.Error("the reader goes on")
		}
	})
	if out := s.out.String(); !s.restored || !s.full && !strings.HasSuffix(out, leave) {
		t.Errorf("the terminal is not given back: %v, %.60q", s.restored, out[max(0, len(out)-60):])
	}
	return err, panicked
}

func TestTheTerminalIsGivenBack(t *testing.T) {
	good := func() *source { return &source{a: answer(t, "job")} }
	for _, c := range []struct {
		name  string
		src   *source
		f     func(s *screen, end chan os.Signal, cancel func())
		err   string
		panic string
	}{
		{"q", good(), func(s *screen, _ chan os.Signal, _ func()) { s.keys <- "q" }, "", ""},
		{"Ctrl-C", good(), func(s *screen, _ chan os.Signal, _ func()) { s.keys <- "\x03" }, "", ""},
		{"SIGTERM", good(), func(_ *screen, end chan os.Signal, _ func()) { end <- syscall.SIGTERM }, "", ""},
		{"the caller ends it", good(), func(_ *screen, _ chan os.Signal, cancel func()) { cancel() }, "", ""},
		{"while an answer is open", &source{hang: true}, func(s *screen, _ chan os.Signal, _ func()) { s.keys <- "q" }, "", ""},
		{"the window is gone", good(), func(s *screen, _ chan os.Signal, _ func()) { close(s.keys) }, "the terminal is gone: hung up", ""},
		{"nothing can be written", good(), func(s *screen, _ chan os.Signal, _ func()) {
			s.mu.Lock()
			s.full = true
			s.mu.Unlock()
			s.keys <- "?"
		}, "cannot write to the terminal: no window", ""},
		{"a panic of the source", &source{panic: true}, func(*screen, chan os.Signal, func()) {}, "", "the source is broken"},
		{"a panic of the reader", good(), func(s *screen, _ chan os.Signal, _ func()) { s.brokenRead = true; s.keys <- "?" }, "", "read is broken"},
		{"a panic of the picture", good(), func(s *screen, _ chan os.Signal, _ func()) {
			s.mu.Lock()
			s.w = 1 << 62 // more spaces than a string can have
			s.mu.Unlock()
			s.keys <- "?"
		}, "", "Repeat"},
	} {
		t.Run(c.name, func(t *testing.T) {
			err, panicked := session(t, c.src, c.f)
			if text := errText(err); text != c.err {
				t.Errorf("error %q, want %q", text, c.err)
			}
			text := ""
			if e, ok := panicked.(error); ok {
				text = e.Error()
			} else if panicked != nil {
				text = panicked.(string)
			}
			if !strings.Contains(text, c.panic) || (text == "") != (c.panic == "") {
				t.Errorf("panic %q, want %q", text, c.panic)
			}
		})
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestShow(t *testing.T) {
	src := &source{a: answer(t, "job"), every: 5 * time.Second}
	session(t, src, func(s *screen, _ chan os.Signal, _ func()) {
		wait := func(d time.Duration) string {
			time.Sleep(d)
			synctest.Wait()
			return s.shown()
		}
		press := func(k string) string {
			s.keys <- k
			synctest.Wait()
			return s.shown()
		}
		says(t, "the first picture", s.shown(), enter, "Asking the controller.", "j143")
		if out := wait(4 * time.Second); out != "" || src.count() != 1 {
			t.Errorf("between two answers it asked %d times and wrote %.80q", src.count(), out)
		}
		if out := wait(time.Second); !strings.Contains(out, "10:02:15") || src.count() != 2 {
			t.Errorf("after 5 seconds it has asked %d times", src.count())
		}
		press("+")
		wait(2 * time.Second)
		if n := src.count(); n != 3 {
			t.Errorf("with + it asked %d times, want 3", n)
		}
		says(t, "a job", press("\r"), "Asking for the rest.", "Earlier Runs")
		if len(src.jobs) != 1 || src.jobs[0] != "j143" {
			t.Errorf("asked for the jobs %v", src.jobs)
		}
		// An ESC alone is a key only after a moment; one that goes on is another key.
		if out := press("\x1b"); out != "" {
			t.Error("ESC counts at once")
		}
		says(t, "Esc", wait(escapeTime), "Without a Seat")
		press("\x1b")
		says(t, "an arrow in two pieces", press("[B"), "Without a Seat", "Parked", "winter tile set")

		// A size that no system told of.
		s.mu.Lock()
		s.w, s.h = 80, 24
		s.mu.Unlock()
		says(t, "another size", wait(time.Second), "\x1b[24;1H", "!!\x1b[25;1H")

		src.mu.Lock()
		src.err = errors.New("cut")
		src.mu.Unlock()
		says(t, "no answer", wait(2*time.Second), "has not answered since 10:02:15", "The next try is in 3 seconds.")
		if out := wait(time.Second); !strings.Contains(out, "No answer") {
			t.Error("the seconds do not go on")
		}
		src.mu.Lock()
		src.err = nil
		src.mu.Unlock()
		says(t, "an answer again", wait(5*time.Second), "Refresh Rate")
		press("q")
	})
}

// The pace is the one that was chosen, also after a key that asked at once and while the answers take most of it.
func TestThePaceOfASlowSource(t *testing.T) {
	src := &source{a: answer(t, "job"), slow: 1500 * time.Millisecond, every: 5 * time.Second}
	session(t, src, func(s *screen, _ chan os.Signal, _ func()) {
		s.keys <- "+"
		time.Sleep(10300 * time.Millisecond)
		s.keys <- "\r"
		time.Sleep(5 * time.Second)
		before := src.count()
		time.Sleep(time.Minute)
		if n := src.count() - before; n < 29 || n > 31 {
			t.Errorf("asked %d times in a minute, want 30", n)
		}
		s.keys <- "q"
	})
}

func TestASignalEndsAStuckScreen(t *testing.T) {
	for _, stuck := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			from, to, over := make(chan os.Signal, 1), make(chan os.Signal, 1), make(chan struct{})
			killed := 0
			go pass(from, to, over, func() { killed++ })
			from <- syscall.SIGTERM
			synctest.Wait()
			if len(to) != 1 {
				t.Error("the signal is not passed on")
			}
			if !stuck {
				close(over)
			}
			time.Sleep(patience + time.Second)
			if synctest.Wait(); (killed == 1) != stuck {
				t.Errorf("stuck %v: ended %d times", stuck, killed)
			}
		})
	}
}

// A source that is slow is asked one question at a time. A key that needs an answer meanwhile is not lost: its question comes next.
func TestAskAgain(t *testing.T) {
	src := &source{a: answer(t, "job"), slow: 3 * time.Second, every: 5 * time.Second}
	session(t, src, func(s *screen, end chan os.Signal, _ func()) {
		time.Sleep(6 * time.Second) // answered at 3, asked again at 5
		s.keys <- "\r"
		synctest.Wait()
		if n := src.count(); n != 2 {
			t.Errorf("asked %d times, want 2", n)
		}
		time.Sleep(5500 * time.Millisecond) // the second answer at 8, the one with the job at 11
		synctest.Wait()
		if len(src.jobs) != 1 {
			t.Errorf("asked for the jobs %v", src.jobs)
		}
		end <- os.Interrupt
	})
}

// The first answer says how often to ask. Without an answer it is asked neither faster than each second nor slower than every 5.
func TestHowOftenItAsks(t *testing.T) {
	for _, c := range []struct {
		every, says time.Duration
		away        bool
		want        int // in 20 seconds
	}{
		{0, 250 * time.Millisecond, false, 80},
		{2 * time.Second, 250 * time.Millisecond, false, 10},
		{100 * time.Millisecond, time.Second, false, 200},
		{0, time.Second, false, 20},
		{100 * time.Millisecond, time.Second, true, 20},
		{30 * time.Second, time.Second, true, 4},
		{0, time.Second, true, 20},
	} {
		a := answer(t, "job")
		a.Controller.Refresh = c.says.Milliseconds()
		src := &source{a: a, every: c.every}
		if c.away {
			src.err = errors.New("cut")
		}
		session(t, src, func(s *screen, _ chan os.Signal, _ func()) {
			time.Sleep(20*time.Second - 50*time.Millisecond)
			if n := src.count(); n != c.want {
				t.Errorf("%+v: asked %d times", c, n)
			}
			s.keys <- "q"
		})
	}
}

// One question for Curves at a time, beside the others: a slow one holds up neither the numbers nor the keys, and what was asked for while it was
// open is asked for after it.
func TestCurvesHoldNothingUp(t *testing.T) {
	src := &source{a: answer(t, "screen-main"), hour: answer(t, "curves-main"), every: time.Second, lag: 3 * time.Second}
	session(t, src, func(s *screen, _ chan os.Signal, _ func()) {
		says(t, "before the first Curves", s.shown(), "CPU, Last Hour", "!!▅▅▄▄▅▅")
		time.Sleep(2500 * time.Millisecond)
		if n := src.count(); n != 3 {
			t.Errorf("asked %d times for the numbers, want 3", n)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		says(t, "the first Curves, which need no colour", s.shown(), "▅▅▄▄▅▅", "!!▒▒▒▒▒▒▒▒▒▒▒▒▒")
		for _, k := range []string{"\t", "\r", "\x1b[C", "\x1b[C"} { // the page, and two longer times at once
			s.keys <- k
			synctest.Wait()
		}
		says(t, "the page", s.shown(), "Asking for the last 6 hours.", "Asking for the last 7 days.")
		time.Sleep(6500 * time.Millisecond)
		synctest.Wait()
		says(t, "its Curves, which would need two", s.shown(), "▒▒▒▒▒", "Held by Jobs", "!!▃")
		s.keys <- "q"
	})
	if want := []string{" 3600", "win-1 21600", "win-1 604800"}; !slices.Equal(src.past, want) || src.most != 1 {
		t.Errorf("asked for %q, want %q; %d at a time", src.past, want, src.most)
	}
}

func TestATerminalWithASCII(t *testing.T) {
	src := &source{a: answer(t, "screen-main"), hour: answer(t, "curves-main"), every: time.Second}
	src.a.Running[0].Description = "Größe 日本"
	synctest.Test(t, func(t *testing.T) {
		s, end, done := newScreen(), make(chan os.Signal, 1), make(chan struct{})
		go func() {
			defer close(done)
			show(t.Context(), src, s, True, true, end, src.every)
		}()
		time.Sleep(100 * time.Millisecond)
		s.keys <- "q"
		<-done
		out := s.shown()
		if i := strings.IndexFunc(out, func(r rune) bool { return r >= 0x80 }); i >= 0 {
			t.Errorf("not ASCII: %q", out[i:i+20])
		}
		says(t, "signs", out, "///", "===", "###", "...", "^240 v950", "Gr??e ????", "58 *C", "!!___")
	})
}
