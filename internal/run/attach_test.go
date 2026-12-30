package run

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/hold"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// left is what a job has left on the other computer: what a list says, and what each command does when somebody connects.
type left struct {
	side
	list []string        // guarded by mu of side while an attach goes on
	asks []time.Duration // when the controller was asked something
	does map[string]func(*session)
}

func (l *left) begin() {
	l.do = func(n int, s *session) {
		l.mu.Lock()
		q, list := l.requests[n-1], l.list
		l.mu.Unlock()
		if q.Want == "list" {
			for _, f := range list {
				s.frame('f', f)
			}
			s.frame('s', `{"what":"listed"}`)
			return
		}
		if q.Want != "attach" || q.Key == "" || q.Args != nil {
			s.frame('s', `{"what":"refused","code":2,"never":true,"why":"what is this"}`)
			return
		}
		l.does[q.Step](s)
	}
}

// plays reads all the time, as a real one does: what it says may have to wait for its turn.
func plays(frames ...string) func(*session) {
	return func(s *session) {
		over := make(chan bool, 1)
		go func() { over <- s.hears('a') }()
		for _, f := range frames {
			if after, ok := strings.CutPrefix(f, "after "); ok {
				d, _ := time.ParseDuration(after)
				time.Sleep(d)
				continue
			}
			s.frame(f[0], f[1:])
		}
		<-over
	}
}

const main1 = `{"project":"shop","job":"j143","state":"running"}`

func step(name, more string) string {
	return fmt.Sprintf(`{"project":"shop","job":"j143","step":%q,%s}`, name, more)
}

// room is the controller for a seat that has lost its command, or will.
type room struct {
	mu       sync.Mutex // guards all below: a command can ask for the next thing before the last answer is there
	job      view.Job
	since    time.Time
	quiet    time.Duration // the command from before counts as there for so long
	code     int           // of every Hold; 0: as it should be
	done     []wire.Done
	released int
	holds    []wire.Hold
}

func (c *room) on(_ int, kind string, body any) (wire.Answer, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.since.IsZero() {
		c.since = time.Now()
	}
	there := time.Since(c.since) < c.quiet
	j := c.job
	switch kind {
	case wire.KindRead:
		j.Command = there || c.holds != nil
		if c.quiet > 0 && !there && c.job.Moments == nil {
			j.Moments = []view.Moment{{What: "running"}, {What: "step"}, {What: "command-gone"}, {What: "step-ended"}}
		}
		b, _ := json.Marshal(view.Answer{Job: &j})
		return wire.Answer{View: b}, nil
	case wire.KindHold:
		h := body.(wire.Hold)
		switch {
		case c.code != 0:
			return wire.Answer{Code: c.code, Reason: "code " + fmt.Sprint(c.code)}, nil
		case there && h.Step == "":
			return wire.Answer{Code: 5, Reason: "another command works there"}, nil
		}
		c.holds = append(c.holds, h)
		return wire.Answer{Job: &j, Seat: &seat}, nil
	case wire.KindDone:
		c.done = append(c.done, body.(wire.Done))
		return wire.Answer{Job: &j}, nil
	case wire.KindLeave:
		return wire.Answer{Job: &j}, nil
	case wire.KindRelease:
		c.released++
		return wire.Answer{Job: &j}, nil
	}
	return wire.Answer{Code: 2, Reason: "what is " + kind}, nil
}

// attach plays one dmc attach.
func attach(t *testing.T, c *room, l *left, during func(f *fake)) (got outcome, printed string) {
	t.Helper()
	outside(t)
	l.begin()
	if c.job.ID == "" {
		c.job = view.Job{ID: "j143", Project: "shop", Phase: view.PhaseRunning, Asked: asked, Given: &asked, Runner: "tests", Machine: "win-1/wsl"}
	}
	synctest.Test(t, func(t *testing.T) {
		f := newFake(c.on)
		var out, errs, text bytes.Buffer
		b := &Back{Job: c.job, Dial: l.dial, Where: "win-2", Quiet: 90 * time.Second, Times: hold.DefaultTimes(), Out: &text, Err: &text}
		if during != nil {
			go during(f)
		}
		start := time.Now()
		got.exit = Attach(t.Context(), Options{Link: f, Stop: f.stop, Out: &out, Err: &errs}, b)
		got.took, got.out, got.errs, printed = time.Since(start), out.String(), errs.String(), text.String()
		f.mu.Lock() // a last question can still be on its way
		l.asks = slices.Clone(f.at)
		f.mu.Unlock()
		time.Sleep(time.Hour)
	})
	return got, printed
}

// quiet are the times between two signs that are too long.
func quiet(at []time.Duration) (long []time.Duration) {
	was := time.Duration(0)
	for _, a := range at {
		if a-was > 45*time.Second {
			long = append(long, a-was)
		}
		was = a
	}
	return long
}

func TestAttach(t *testing.T) {
	const state, tail = `s{"what":"running"}`, " asked=8/6g"
	for name, c := range map[string]struct {
		end   string
		exit  int
		last  string
		says  string
		stays bool // the seat
	}{
		"well":    {`{"what":"ended","exit":0}`, 0, "started=yes state=released exit=0 code=0", "the output of j143 on win-2, from its beginning", false},
		"seven":   {`{"what":"ended","exit":7}`, 7, "started=yes state=released exit=7 code=0", "", false},
		"stopped": {`{"what":"ended","exit":137,"asked":1}`, 137, "started=yes state=released exit=137 code=0", "", false},
		"limit": {`{"what":"ended","exit":0,"limit_s":86400}`, 76, "started=yes state=released exit=0 code=76",
			"dmc: j143 was ended after 24 h suspended, because nobody came back to it\n", false},
		"lost": {`{"what":"lost","why":"the holder is gone"}`, 76, "started=yes state=lost exit=none code=76", "j143 is lost: the holder is gone", false},
		"past": {`{"what":"lost","past":true,"exit":4}`, 125, "started=yes state=released exit=4 code=4",
			"j143 has ended with exit code 4, and what it has printed was fetched before", false},
		"never": {`{"what":"refused","never":true,"code":4,"why":"j143 was never started, and will not be"}`, 125, "started=no state=released exit=none code=4",
			"was never started", false},
		"in part": {`{"what":"refused","code":5,"why":"only a part of the stdin of j143 had come. To end it: dmc stop j143"}`, 125,
			"started=yes state=running exit=none code=5", "To end it: dmc stop j143", true},
		"replaced": {`{"what":"refused","code":75,"else":true,"why":"a dmc attach goes on with j143"}`, 75, "started=yes state=running exit=none code=75",
			"a dmc attach goes on", true},
	} {
		t.Run(name, func(t *testing.T) {
			frames, want := []string{state, "ohello", "s" + c.end}, "hello"
			if strings.Contains(c.end, "refused") || strings.Contains(c.end, "past") { // that is the first word
				frames, want = frames[2:], ""
			}
			r, l := &room{}, &left{list: []string{main1}, does: map[string]func(*session){"": plays(frames...)}}
			got, text := attach(t, r, l, nil)
			check(t, got, c.exit, "DMC_RESULT id=j143 "+c.last+tail)
			contains(t, got.errs, c.says)
			if text != want || strings.Contains(got.out, "JOB=") {
				t.Errorf("%q, %q", text, got.out)
			}
			if (len(r.done) == 0) != c.stays || r.released != 0 || len(r.holds) == 0 || r.holds[0].Step != "" {
				t.Errorf("%+v", r)
			}
			if name == "stopped" && strings.Contains(got.errs, "lack of memory") {
				t.Error("somebody has ended it")
			}
		})
	}
}

// The one from before counts as there for 90 seconds after its last word. When it is there longer than that, it is there.
func TestAttachWaits(t *testing.T) {
	ends := map[string]func(*session){"": plays(`s{"what":"running"}`, `s{"what":"ended","exit":7}`)}
	r := &room{quiet: 89 * time.Second}
	got, _ := attach(t, r, &left{list: []string{main1}, does: ends}, nil)
	check(t, got, 7, "DMC_RESULT id=j143 started=yes state=released exit=7 code=0 asked=8/6g")
	contains(t, got.errs, "Trying for 90 seconds")
	if got.took < 89*time.Second || got.took > 95*time.Second || strings.Count(got.errs, "Trying") != 1 || len(r.done) != 1 {
		t.Errorf("after %v: %+v\n%s", got.took, r, got.errs)
	}
	r = &room{quiet: time.Hour}
	got, _ = attach(t, r, &left{list: []string{main1}, does: ends}, nil)
	check(t, got, 125, "DMC_RESULT id=j143 started=yes state=running exit=none code=5 asked=8/6g")
	if got.took < 90*time.Second || got.took > 96*time.Second || r.done != nil {
		t.Errorf("after %v: %+v", got.took, r)
	}

	// Its line over there is what is left of it, or that was not written down. Then its holder says how it is.
	held := strings.Replace(main1, "}", `,"held":true}`, 1)
	r, l := &room{}, &left{list: []string{held}, does: ends}
	got, _ = attach(t, r, l, func(*fake) {
		time.Sleep(20 * time.Second)
		l.mu.Lock()
		defer l.mu.Unlock()
		l.list = []string{main1}
	})
	check(t, got, 7, "DMC_RESULT id=j143 started=yes state=released exit=7 code=0 asked=8/6g")
	if got.took < 20*time.Second || got.took > 30*time.Second {
		t.Error(got.took)
	}
	l = &left{list: []string{held}, does: ends}
	got, _ = attach(t, &room{}, l, nil)
	check(t, got, 7, "DMC_RESULT id=j143 started=yes state=released exit=7 code=0 asked=8/6g")
	if got.took < 85*time.Second || got.took > 100*time.Second {
		t.Error(got.took)
	}
	if n := len(quiet(l.asks)); n > 0 {
		t.Errorf("the controller would have cut the line %d times", n)
	}
	r = &room{}
	got, _ = attach(t, r, &left{list: []string{held}, does: map[string]func(*session){"": plays(`s{"what":"refused","code":5,"held":true,"why":"somebody is connected"}`)}}, nil)
	check(t, got, 125, "DMC_RESULT id=j143 started=yes state=running exit=none code=5 asked=8/6g")
	if r.done != nil {
		t.Error("the seat was given back under the one that is there")
	}
}

// The seat is gone. What the job has left is there all the same.
func TestAttachWithoutASeat(t *testing.T) {
	ends := map[string]func(*session){"": plays(`s{"what":"ended","exit":7}`)}
	r := &room{job: view.Job{ID: "j143", Project: "shop", Phase: view.PhaseEnded, Result: view.ResultIdle}}
	got, _ := attach(t, r, &left{list: []string{main1}, does: ends}, nil)
	check(t, got, 7, "DMC_RESULT id=j143 started=yes state=idle exit=7 code=0")
	if r.holds != nil || r.done != nil {
		t.Errorf("%+v", r)
	}
	r = &room{code: 4}
	got, _ = attach(t, r, &left{list: []string{main1}, does: ends}, nil)
	check(t, got, 7, "DMC_RESULT id=j143 started=yes state=idle exit=7 code=0 asked=8/6g")
	if r.done != nil {
		t.Errorf("%+v", r)
	}
	got, _ = attach(t, &room{code: 3}, &left{list: []string{main1}, does: ends}, nil)
	check(t, got, 125, "DMC_RESULT id=j143 started=yes state=running exit=none code=3 asked=8/6g")
}

func TestAttachNothingThere(t *testing.T) {
	r := &room{}
	got, _ := attach(t, r, &left{}, nil)
	check(t, got, 125, "DMC_RESULT id=j143 started=no state=running exit=none code=3 asked=8/6g")
	contains(t, got.errs, "win-2 has nothing of j143: it was not sent with --there")
	got, _ = attach(t, r, &left{list: []string{`{"job":"shop-j143","wrong":"D:/job.json: version 2"}`}}, nil)
	check(t, got, 125, "DMC_RESULT id=j143 started=yes state=running exit=none code=69 asked=8/6g")
	contains(t, got.errs, "version 2")
	l := &left{}
	l.cut = true
	got, _ = attach(t, r, l, nil)
	check(t, got, 125, "DMC_RESULT id=j143 started=yes state=running exit=none code=69 asked=8/6g")
	contains(t, got.errs, "no answer from win-2 about j143")
	if got.took != time.Minute || r.holds != nil || r.done != nil {
		t.Errorf("after %v: %+v", got.took, r)
	}
}

func TestAttachSignals(t *testing.T) {
	type is = map[string]func(*session)
	after := func(d time.Duration, s os.Signal) func(*fake) {
		return func(f *fake) { time.Sleep(d); f.stop <- s }
	}
	// With a line a Ctrl-C ends the job, and its own exit code counts.
	r := &room{}
	got, _ := attach(t, r, &left{list: []string{main1}, does: is{"": func(s *session) {
		s.frame('s', `{"what":"running"}`)
		if s.hears('k') {
			s.frame('s', `{"what":"ended","exit":3,"stops":1}`)
			s.hears('a')
		}
	}}}, after(45*time.Second, os.Interrupt))
	check(t, got, 3, "DMC_RESULT id=j143 started=yes state=released exit=3 code=0 asked=8/6g")
	if len(r.done) != 1 {
		t.Errorf("%+v", r)
	}

	// Without one it cannot.
	for sig, c := range map[os.Signal]struct {
		exit int
		says string
	}{
		os.Interrupt:    {130, "the line is down: j143 goes on and keeps its seat. To end it: dmc stop j143"},
		syscall.SIGTERM: {143, "dmc: j143 goes on and keeps its seat"},
	} {
		r, l := &room{}, &left{list: []string{main1}}
		l.does = is{"": func(s *session) { s.frame('s', `{"what":"running"}`); l.hangsUp(true) }}
		got, _ = attach(t, r, l, after(10*time.Minute, sig))
		check(t, got, c.exit, "DMC_RESULT id=j143 started=yes state=running exit=none code=69 asked=8/6g")
		contains(t, got.errs, c.says)
		if r.done != nil {
			t.Error("the seat was given back under the command")
		}
	}

	// Over there nobody has said anything about the command yet, as when its drive hangs. So this says neither that it goes on nor that the
	// line is down.
	r = &room{}
	got, _ = attach(t, r, &left{list: []string{main1}, does: is{"": func(s *session) { s.hears('k') }}}, after(20*time.Second, os.Interrupt))
	check(t, got, 130, "DMC_RESULT id=j143 started=yes state=running exit=none code=69 asked=8/6g")
	contains(t, got.errs, "dmc: j143 is left as it is. To come back to it: dmc attach j143. To end it: dmc stop j143")
	if got.took > 21*time.Second || strings.Contains(got.errs, "goes on") || r.done != nil {
		t.Errorf("after %v: %s", got.took, got.errs)
	}

	// Nothing is connected yet: while it asks, and while the one from before counts as there.
	l := &left{}
	l.cut = true
	got, _ = attach(t, &room{}, l, after(20*time.Second, os.Interrupt))
	check(t, got, 130, "DMC_RESULT id=j143 started=yes state=running exit=none code=69 asked=8/6g")
	contains(t, got.errs, "To end it: dmc stop j143")
	got, _ = attach(t, &room{quiet: time.Hour}, &left{list: []string{main1}}, after(20*time.Second, os.Interrupt))
	check(t, got, 130, "DMC_RESULT id=j143 started=yes state=running exit=none code=69 asked=8/6g")

	// It has ended, and has printed so much that nobody wants to wait for it.
	r = &room{}
	got, _ = attach(t, r, &left{list: []string{strings.Replace(main1, "running", "ended", 1)}, does: is{"": func(s *session) {
		s.frame('s', `{"what":"running"}`)
		s.hears('k')
	}}}, after(20*time.Second, os.Interrupt))
	check(t, got, 130, "DMC_RESULT id=j143 started=yes state=running exit=none code=69 asked=8/6g")
	contains(t, got.errs, "What it has printed is still there: dmc attach j143")
}

// A script here has sent its steps one by one, and is gone.
func TestAttachSteps(t *testing.T) {
	steps := func() *left {
		return &left{list: []string{
			step("sa", `"state":"taken","end":{"what":"lost","past":true,"exit":4}`),
			step("sb", `"state":"ended","end":{"what":"ended","exit":0}`),
			step("sc", `"state":"running"`),
			step("sd", `"state":"running"`),
		}, does: map[string]func(*session){
			"sb": plays(`s{"what":"running"}`, "oB", `s{"what":"ended","exit":0}`),
			"sc": plays(`s{"what":"running"}`, "after 40s", "oC", `s{"what":"ended","exit":0}`),
			"sd": plays(`s{"what":"running"}`, "oD", `s{"what":"ended","exit":5}`), // it ends before the one that was sent before it
		}}
	}
	const last = "DMC_RESULT id=j143 started=yes state=lost exit=none code=76 asked=8/6g"
	r := &room{quiet: 40 * time.Second}
	got, text := attach(t, r, steps(), nil)
	check(t, got, 76, last)
	at := 0
	for _, line := range []string{
		"step 1 of 4 of j143 has ended with exit code 4, and what it has printed was fetched before",
		"step 2 of 4 of j143 has ended with exit code 0", "step 3 of 4 of j143 has ended with exit code 0", "step 4 of 4 of j143 has ended with exit code 5",
		"what comes after them was not done",
	} {
		i := strings.Index(got.errs[at:], line)
		if i < 0 {
			t.Fatalf("%q is missing, or not in its place:\n%s", line, got.errs)
		}
		at += i
	}
	if text != "BCD" {
		t.Errorf("%q", text)
	}
	if len(r.done) != 1 || r.done[0].Step == "" || r.released != 1 || got.took < 40*time.Second || got.took > 90*time.Second {
		t.Errorf("after %v: %+v", got.took, r)
	}

	// The seat of dmc lease never had a command of its own, and is not given back.
	r = &room{}
	got, _ = attach(t, r, steps(), nil)
	check(t, got, 76, last)
	contains(t, got.errs, "To give it back: dmc release j143")
	if len(r.done) != 1 || r.done[0].Step == "" || r.released != 0 {
		t.Errorf("%+v", r)
	}

	// The script works.
	r = &room{quiet: time.Hour}
	got, text = attach(t, r, steps(), nil)
	check(t, got, 125, "DMC_RESULT id=j143 started=yes state=running exit=none code=5 asked=8/6g")
	if text != "" || r.done != nil || r.holds != nil || r.released != 0 {
		t.Errorf("%q, %+v", text, r)
	}

	// All of it was there for somebody before, and the seat is gone.
	r = &room{job: view.Job{ID: "j143", Project: "shop", Phase: view.PhaseEnded, Result: view.ResultReleased}}
	l := steps()
	l.list = l.list[:1]
	got, _ = attach(t, r, l, nil)
	check(t, got, 125, "DMC_RESULT id=j143 started=yes state=released exit=none code=4")

	// There is a command that does the work of the seat, and it has asked for steps. Its exit code is that of the job.
	r, l = &room{}, steps()
	l.list = append(l.list, main1)
	l.does[""] = plays(`s{"what":"running"}`, "oE", `s{"what":"ended","exit":9}`)
	got, text = attach(t, r, l, nil)
	check(t, got, 9, "DMC_RESULT id=j143 started=yes state=released exit=9 code=0 asked=8/6g")
	if text != "BCDE" || len(r.done) != 1 || r.done[0].Step != "" || r.released != 1 {
		t.Errorf("%q, %+v", text, r)
	}
}

// Somebody types dmc stop while a dmc run is connected: its exit code comes, and the person knows why.
func TestThereStoppedByAnother(t *testing.T) {
	outside(t)
	d, s := &desk{turn: 1}, &side{do: func(_ int, x *session) {
		x.frame('s', `{"what":"running"}`)
		x.frame('s', `{"what":"running","asked":1}`)
		x.frame('s', `{"what":"ended","exit":137,"asked":1}`)
		x.hears('a')
	}}
	var out bytes.Buffer
	got, _ := run(t, Options{Submit: submit, Child: s.far(&out), Most: -1}, d.on, nil)
	check(t, got, 137, "DMC_RESULT id=j143 started=yes state=released exit=137 code=0 asked=8/6g")
	contains(t, got.errs, "somebody has typed dmc stop")
	contains(t, got.errs, "To come back to it: dmc attach j143. To end it: dmc stop j143")
	if strings.Contains(got.errs, "lack of memory") {
		t.Error(got.errs)
	}
}

// It was cut, and a dmc attach has taken its place in the meantime.
func TestThereReplaced(t *testing.T) {
	outside(t)
	d, s := &desk{turn: 1}, &side{do: func(n int, x *session) {
		if n == 1 {
			x.frame('s', `{"what":"running"}`)
			return
		}
		x.frame('s', `{"what":"refused","code":75,"else":true,"why":"a dmc attach goes on with j143 in place of this one"}`)
	}}
	got, _ := run(t, Options{Submit: submit, Child: s.far(&bytes.Buffer{}), Most: -1}, d.on, nil)
	check(t, got, 75, "DMC_RESULT id=j143 started=yes state=running exit=none code=75 asked=8/6g")
	if d.end {
		t.Error("the seat was given back under the other one")
	}
}
