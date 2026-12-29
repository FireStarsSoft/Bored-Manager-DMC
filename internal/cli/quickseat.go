package cli

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/read"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/run"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// What a small job asks for.
var quickSize = view.Amount{CPU: 500, Mem: 128 << 20}

// trial is the test of one runner.
type trial struct {
	Tested
	q     *quickTest
	m     *view.Machine // of the runner
	outer *view.Machine // the computer
	r     view.Runner
	named map[string]bool // the machines that were asked for by name
	far   bool            // it is on another computer than this one
	part  stage           // what is done now
	never bool            // it can never be tested from here, as things are
	away  bool            // the controller has not answered
	there onto            // the ways of dmc run --there, once they are needed
	said  noted           // what these say of themselves
	speed string          // of the line between the computer and the controller, as it was measured last; empty: not known
}

// stage is a part of a test: one seat, and what is done in it.
type stage struct {
	name  string // of the job
	about string // what the job is for
	size  view.Amount
	seat  time.Duration // the waiting for the seat
	all   time.Duration // the whole test, up to the end of this part
	work  func(t *trial, ctx context.Context, env []string) int64
}

func quickStage() stage {
	return stage{quickName, "looks whether a job gets to", quickSize, quickTimes.seat, quickTimes.all, (*trial).work}
}

func (t *trial) set(result, why string) { t.Result, t.Why = result, why }

func (t *trial) no(why string) {
	t.never = true
	t.set(testNot, why)
}

// did notes a step, with what was said meanwhile of the ways to the computer: that is no fault of the step.
func (t *trial) did(name string, since time.Time, v verdict) {
	t.Steps = append(t.Steps, TestStep{Name: name, Result: cmp.Or(v.result, testOK), Seconds: tenth(time.Since(since)), Why: v.why, More: sentences(v.more, t.said.take())})
}

// verdict is how a step went. An empty result is a good one.
type verdict struct{ result, why, more string }

// good tells whether nothing has gone wrong until now, and nothing was left out.
func (t *trial) good() bool {
	return t.Result == "" && !slices.ContainsFunc(t.Steps, func(s TestStep) bool { return s.Result != testOK })
}

// conclude makes the result of the steps: a step that failed counts most, and one that was left out is never taken for a good one.
func (t *trial) conclude() {
	if t.Result != "" {
		return
	}
	for _, r := range [][2]string{{testFailed, testFailed}, {testBusy, testBusy}, {testSkipped, testNot}} {
		for _, s := range t.Steps {
			if s.Result == r[0] {
				t.set(r[1], s.Name+": "+s.Why)
				return
			}
		}
	}
	t.set(testOK, "")
}

// test does everything on one runner. The end of ctx is the wish of a person to stop.
func (t *trial) test(ctx context.Context) {
	begin := time.Now()
	defer func() { t.Seconds = tenth(time.Since(begin)) }()
	if ctx.Err() != nil {
		t.set(testNot, whyStopped)
		return
	}
	t.part = quickStage()
	limited, done := context.WithTimeout(ctx, t.part.all)
	defer done()
	switch {
	case t.closed(begin):
		_, paused := wantedThere(t.m.Closed)
		if k := t.m.Closed.Kind; t.far && (k == "paused" || k == "resting" || paused) { // no job gets in, but the way can be seen
			since := time.Now()
			v := t.way(limited)
			t.did("way", since, v)
			if v.result == testFailed {
				t.set(testFailed, "way: "+v.why)
			}
		}
	case t.q.hold[t.m.Name] != "":
		id := t.q.hold[t.m.Name]
		t.did("seat", begin, verdict{testBusy, id + " of a dmc test before still has its seat", "Another dmc test works there, or one was killed less than two minutes ago. dmc job " + id + " shows it"})
	default:
		t.inASeat(limited)
		if t.q.full && t.good() {
			t.part = fullStage()
			longer, over := context.WithDeadline(ctx, begin.Add(t.part.all))
			defer over()
			t.inASeat(longer)
		}
	}
	if ctx.Err() != nil && t.Result != testFailed {
		t.set(testNot, whyStopped)
	}
	t.conclude()
}

// closed is the step controller: what it knows of the machine. true: it takes no job now, and t has its result.
func (t *trial) closed(since time.Time) bool {
	b := t.m.Closed
	if t.m.Open && !isCurrent(t.m) { // an agent whose reports are not used
		b = &view.Block{Kind: "silent", Machine: t.m.Name, Why: cmp.Or(t.m.Refused, "nothing new comes from the agent of "+t.m.Name)}
	}
	if b == nil && !t.m.Open {
		b = &view.Block{Kind: "trouble", Machine: t.m.Name, Why: "it is closed, and the controller does not say why"}
	}
	t.m.Closed = b
	if b == nil {
		why := "agent " + cmp.Or(t.outer.Agent, "not known")
		if t.outer.Ping != nil {
			why += fmt.Sprintf(", %.1f ms", *t.outer.Ping)
		}
		if s := t.q.a.Speed(t.outer.Name, ""); s.Known() { // of the line between the two, as it was measured last. A slow one is no fault
			t.speed = s.Rate() + ", measured " + s.Measured(t.q.a.Made)
			why += ", " + t.speed
		}
		t.did("controller", since, verdict{why: why})
		return false
	}
	result, why := testNot, b.Why
	switch b.Kind {
	case "paused", "resting", "untested":
	case "off":
		if t.m.Kind == view.KindWSL {
			why = "WSL does not run there"
		}
	default: // it gets no job, and nobody has wanted that
		if t.named[t.m.Name] || t.named[b.Machine] {
			result = testFailed
		}
		if t.m.Kind == view.KindWSL && b.Machine == t.m.Name && b.Kind == "trouble" && read.SaysOff(b.Why) {
			result = testNot
		}
		if wanted, _ := wantedThere(b); wanted {
			result = testNot
		}
	}
	step := testSkipped
	if result == testFailed {
		step = testFailed
	}
	t.did("controller", since, verdict{step, why, ""})
	t.set(result, why)
	return true
}

// wantedThere tells whether somebody at the computer itself has closed it, with a pause or by the yes to an update.
func wantedThere(b *view.Block) (wanted, paused bool) {
	if b.Kind != "trouble" {
		return false, false
	}
	return view.Wanted(b.Machine, b.Why)
}

// inASeat does the steps that need a seat, and gives it back.
func (t *trial) inASeat(ctx context.Context) {
	begin := time.Now()
	d, err := newDesk()
	if err != nil {
		t.did("seat", begin, verdict{testFailed, err.Error(), ""})
		return
	}
	d.who, d.within = rand.Text(), seatWithin
	defer d.close()

	w := &trialWork{t: t, ctx: ctx, begin: begin, end: make(chan int64, 1)}
	var out, errs spoken
	stop, over := make(chan os.Signal, 1), make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
		case <-over:
			return
		}
		for { // again and again: package run hears it once while it waits, and once more while it says how the work ended
			select {
			case stop <- os.Interrupt:
			default:
			}
			select {
			case <-time.After(5 * time.Second):
			case <-over:
				return
			}
		}
	}()
	run.Run(context.Background(), run.Options{Link: d.link(), Child: w, Most: t.part.seat, Stop: stop, Out: &out, Err: &errs, Submit: wire.Submit{
		Project: testProject, Name: t.part.name, Description: "dmc test " + t.part.about + " " + t.r.Name, Asked: t.part.size, Runner: t.r.Name}})
	close(over)
	started := false
	var state string
	var code int
	for line := range strings.Lines(out.String()) {
		line = strings.TrimSpace(line)
		if id, ok := strings.CutPrefix(line, "JOB="); ok {
			t.Job = id
		}
		if !strings.HasPrefix(line, "DMC_RESULT ") {
			continue
		}
		for _, field := range strings.Fields(line) {
			switch name, value, _ := strings.Cut(field, "="); name {
			case "started":
				started = value == "yes"
			case "state":
				state = value
			case "code":
				code, _ = strconv.Atoi(value)
			}
		}
	}
	if started {
		t.back(ctx, d, state)
		return
	}
	reason := strings.TrimPrefix(lastLine(errs.String()), "dmc: ")
	switch code {
	case codeAway:
		t.away = true
		v := verdict{testSkipped, cmp.Or(reason, "the controller does not answer"), ""}
		if t.Job != "" {
			v.more = t.Job + " may still wait: dmc cancel " + t.Job + " takes it out of the queue"
		}
		t.did("seat", begin, v)
	case codeNever:
		t.never = true
		first, _, _ := strings.Cut(strings.TrimSpace(errs.String()), "\n")
		t.did("seat", begin, verdict{testSkipped, cmp.Or(strings.TrimPrefix(first, "dmc: "), "the controller refuses it"), reason})
	case codeWrong:
		t.did("seat", begin, verdict{testFailed, reason, ""})
	default:
		var why verdict
		switch late := time.Since(begin) >= t.part.seat; {
		case isStopped(ctx):
			why = verdict{testSkipped, whyStopped, ""}
		case late && state == "queued":
			why = t.whyBusy(d)
		case late: // it came at the last moment, and is given back
			why = verdict{testBusy, cmp.Or(reason, "no seat within "+inSeconds(t.part.seat)), ""}
		default: // somebody has ended it
			why = verdict{testSkipped, cmp.Or(reason, "the waiting has ended"), "See dmc job " + t.Job}
		}
		if state == "queued" || state == "unknown" {
			if err := t.withdraw(d); err != nil {
				why.more = strings.TrimSpace(fmt.Sprintf("%s %s may still be in the queue: %v. dmc cancel %s takes it out", why.more, t.Job, err, t.Job))
			}
		}
		t.did("seat", begin, why)
	}
}

// afterwards lets the desk ask for a moment more, whatever has ended before.
func afterwards(d *desk, within time.Duration) (done func()) {
	ctx, stop := context.WithTimeout(context.Background(), within)
	d.stopped = ctx
	return stop
}

// whyBusy looks who is there, while the ticket still waits.
func (t *trial) whyBusy(d *desk) verdict {
	v := verdict{testBusy, "no seat within " + inSeconds(t.part.seat), ""}
	defer afterwards(d, 5*time.Second)()
	a, err := d.look(wire.Read{What: "job", ID: t.Job})
	if err != nil {
		return v
	}
	var there []string
	for _, j := range a.Running {
		if computer(t.q.a, j.Machine) == t.outer.Name && j.ID != t.Job {
			there = append(there, j.ID+" of "+j.Project)
		}
	}
	if len(there) > 0 {
		v.why += "; there: " + strings.Join(there, ", ")
	}
	if a.Job != nil {
		if all := view.StartsAt(*a.Job, a.Made, false); len(all) > 0 {
			v.more = all[0]
		}
	}
	return v
}

// withdraw takes the ticket out of the queue at once: one that waits can keep others from their seats. The seat can have come at that moment.
func (t *trial) withdraw(d *desk) error {
	defer afterwards(d, 10*time.Second)()
	_, err := d.ask(wire.KindCancel, wire.One{ID: t.Job})
	if err != nil && exitCode(err) == codeWrong {
		_, err = d.ask(wire.KindRelease, wire.One{ID: t.Job})
	}
	if err != nil && exitCode(err) == codeGone {
		return nil
	}
	return err
}

// back waits until the seat is free: only then the agent has seen that nothing of the job runs any more.
func (t *trial) back(ctx context.Context, d *desk, state string) {
	begin, whole := time.Now(), ctx
	unseen := verdict{testSkipped, "the time was over before the seat was seen to be free", "dmc job " + t.Job + " shows whether it is"}
	if state != "released" {
		unseen = verdict{testFailed, "the seat may not be free yet", "dmc release " + t.Job + " gives it back"}
	}
	if ctx.Err() != nil { // the time for all of it is over, or somebody has stopped it
		if isStopped(ctx) {
			unseen.result, unseen.why = testSkipped, whyStopped
		}
		t.did("back", begin, unseen)
		return
	}
	ctx, stop := context.WithTimeout(ctx, quickTimes.back)
	defer stop()
	d.stopped = ctx
	end, _ := ctx.Deadline()
	heard := begin // when the controller has answered
	last := "the controller does not say it"
	for {
		a, err := d.look(wire.Read{What: "job", ID: t.Job})
		if err == nil {
			heard = time.Now()
		}
		switch {
		case err != nil && exitCode(err) == codeGone:
			t.did("back", begin, verdict{})
			return
		case err != nil && ctx.Err() == nil:
			t.away = passes(err)
			t.did("back", begin, verdict{testFailed, err.Error(), "dmc job " + t.Job + " shows whether the seat is free"})
			return
		case err != nil || a.Job == nil:
		case a.Job.Phase == view.PhaseEnded:
			v := verdict{}
			if !slices.Contains([]string{view.ResultFinished, view.ResultFailed, view.ResultReleased}, a.Job.Result) {
				v = verdict{testFailed, "the job has ended as " + a.Job.Result, "See dmc job " + t.Job}
			}
			t.did("back", begin, v)
			return
		default:
			last = "nothing of it is seen, but it is not over"
			var parts []string
			for _, p := range a.Job.Parts {
				parts = append(parts, p.Kind+" "+p.Name)
			}
			if len(parts) > 0 {
				last = "still there: " + strings.Join(parts, ", ")
			}
		}
		select {
		case <-time.After(quickTimes.look):
		case <-ctx.Done():
			if isStopped(ctx) {
				t.did("back", begin, verdict{testSkipped, whyStopped, last + ". See dmc job " + t.Job})
				return
			}
			// As in asks. But since the last look some time is always over, and that alone is no silence.
			if silent := time.Since(heard); silent > max(end.Sub(begin)/2, 2*quickTimes.look) {
				t.away = true
				t.did("back", begin, verdict{testFailed, "the controller has not answered for " + inSeconds(silent.Round(100*time.Millisecond)), "dmc job " + t.Job + " shows whether the seat is free"})
				return
			}
			if whole.Err() != nil { // it had less time than a seat may take: that says nothing about the machine
				t.did("back", begin, unseen)
				return
			}
			t.did("back", begin, verdict{testFailed, "the seat is not free after " + inSeconds(time.Since(begin).Round(time.Second)), last + ". See dmc job " + t.Job})
			return
		}
	}
}

// spoken is what somebody has said until now. Two goroutines use it.
type spoken struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *spoken) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.b.Len() < mostSpoken { // what comes from another computer has no end that is known here
		s.b.Write(b[:min(len(b), mostSpoken-s.b.Len())])
	}
	return len(b), nil
}

func (s *spoken) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

const mostSpoken = 1 << 20
