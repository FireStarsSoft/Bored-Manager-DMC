package run

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/hold"
	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// againTime is how often dmc attach looks whether the command from before is gone.
const againTime = 5 * time.Second

// Back is the work of dmc attach: the commands that a job has left on another computer. Most often there is one. A script here that has
// sent its steps one by one leaves several, and what it would have done after them is lost with it.
type Back struct {
	Job      view.Job
	Dial     link.Dialer
	Where    string        // that computer, for a person
	Quiet    time.Duration // for so long the controller counts a command that says nothing as still there
	Times    hold.Times
	Out, Err io.Writer

	found  []hold.Found
	ends   []hold.End
	main   int  // the one that does the work of the seat; below 0: there are only steps
	script bool // the seat had a command of its own, which is gone. Else it is one of dmc lease
	say    func(string)

	mu    sync.Mutex
	calls []*hold.Call
	turns []chan struct{} // closed when its output may come
	over  chan struct{}   // closed when nothing more is printed
	at    int             // whose turn it is
	code  int             // as in There
}

// RefuseBack is Refuse for dmc attach, where the job is known.
func RefuseBack(out, errs io.Writer, id string, err error) int { return refuse(out, errs, id, err) }

// Attach is dmc attach. It takes the place of a dmc run that is gone, never that of one which is still there.
func Attach(ctx context.Context, o Options, b *Back) int {
	o.Child = b
	r := newRunner(ctx, o)
	defer r.close()
	r.id, r.job, b.say = b.Job.ID, &b.Job, r.note
	r.seat = &wire.Seat{ID: b.Job.ID, Project: b.Job.Project, Runner: b.Job.Runner, Machine: b.Job.Machine}
	if b.Job.Given != nil {
		r.seat.Given = *b.Job.Given
	}
	return r.finish(r.back(b))
}

func (r *runner) back(b *Back) result {
	gone := ""
	if b.Job.Phase == view.PhaseEnded {
		gone = endState(wire.Answer{Job: &b.Job}, released)
	}
	end := r.start.Add(b.Quiet + againTime)
	r.sign(0)
	for first := true; ; first = false {
		if out := r.kept(b, gone); out != nil {
			return *out
		}
		// What the disk says is only a reason to wait. With a full disk it can be old, and the holder has the last word.
		if !slices.ContainsFunc(b.found, func(f hold.Found) bool { return f.Held }) || time.Now().Add(againTime).After(end) {
			break
		}
		if first {
			r.waits(b)
		}
		if out := r.sleep(gone); out != nil {
			return *out
		}
	}
	b.main = slices.IndexFunc(b.found, func(f hold.Found) bool { return f.Step == "" && f.Wrong == "" })
	if gone == "" {
		var out *result
		if gone, out = r.take(b, end); out != nil {
			return *out
		}
	}
	if gone != "" {
		r.hush() // there is no seat to speak of any more
	}
	return r.work(gone)
}

func (r *runner) waits(b *Back) {
	r.note(fmt.Sprintf("a dmc run or dmc attach is still there for %s, or was until just now. Trying for %d seconds", r.id, int64(b.Quiet/time.Second)))
}

// goesOn is the end of dmc attach while the job is left as it is.
func (r *runner) goesOn(gone string, code int) result {
	return result{started: true, state: cmp.Or(gone, working), none: true, code: code, leave: notStarted}
}

// stopped is for a signal before anything is connected.
func (r *runner) stopped(gone string, sig os.Signal) *result {
	out := r.goesOn(gone, 69)
	if s, ok := sig.(syscall.Signal); ok {
		out.leave = 128 + int(s)
	}
	r.note(leftAlone(r.id))
	return &out
}

func leftAlone(id string) string {
	return fmt.Sprintf("%s is left as it is. To come back to it: dmc attach %s. To end it: dmc stop %s", id, id, id)
}

// StopBack is for a signal before Attach, while nobody has said yet where the job is. It ends as Attach does then.
func StopBack(out, errs io.Writer, id string, sig os.Signal) int {
	note(errs, leftAlone(id))
	fmt.Fprintf(out, "DMC_RESULT id=%s started=yes state=%s exit=none code=69\n", word(id), working)
	if s, ok := sig.(syscall.Signal); ok {
		return 128 + int(s)
	}
	return notStarted
}

// sign asks something now and then: the controller cuts a connection that says nothing for as long as a command may be silent.
func (r *runner) sign(after time.Duration) {
	r.say(wire.KindRead, wire.Read{What: "job", ID: r.id}, after)
}

func (r *runner) sleep(gone string) *result {
	r.until(time.Now().Add(againTime))
	for {
		switch e := r.next(); e.what {
		case answered:
			r.sign(r.beat())
		case late:
			return nil
		case stopped:
			return r.stopped(gone, e.sig)
		}
	}
}

// kept asks the other computer what it has of the job.
func (r *runner) kept(b *Back, gone string) *result {
	c := hold.List(b.asked(hold.Name{Project: b.Job.Project, Job: r.id}))
	var e hold.End
	done := make(chan int64, 1)
	r.exit = done
	go func() { e = c.Wait(); done <- 0 }()
	for {
		switch n := r.next(); n.what {
		case answered:
			r.sign(r.beat())
		case stopped:
			c.Leave()
			return r.stopped(gone, n.sig)
		case exited:
			r.exit = nil
			if out, err := r.goesOn(gone, 0), Kept(e, r.id, b.Where); err != nil {
				r.note(err.Error())
				out.code = codeOf(err)
				if out.code == 3 || out.code == 4 {
					out.started = false
				}
				return &out
			}
			b.found = e.Found
			return nil
		}
	}
}

// coded is an error with a code for the last line.
type coded struct {
	code int
	text string
}

func (c *coded) Error() string { return c.text }
func (c *coded) ExitCode() int { return c.code }

// Kept says what is wrong with the end of a hold.List, for a person who wants to come back to that job or to end it.
func Kept(e hold.End, id, where string) error {
	switch {
	case e.What != hold.Listed && e.What != hold.Refused:
		return &coded{69, fmt.Sprintf("no answer from %s about %s: %s", where, id, e.Why)}
	case e.What == hold.Refused:
		return &coded{cmp.Or(e.Code, 69), where + ": " + e.Why}
	case len(e.Found) == 0:
		return &coded{3, fmt.Sprintf("%s has nothing of %s: it was not sent with --there, or it ended more than 7 days ago, or it has not started there yet: then type this again in a moment, or press Ctrl-C at its dmc run", where, id)}
	case !slices.ContainsFunc(e.Found, func(f hold.Found) bool { return f.Wrong == "" }):
		return &coded{69, fmt.Sprintf("%s: what is there of %s cannot be read: %s", where, id, e.Found[0].Wrong)}
	}
	return nil
}

// take makes this the command that works in the seat. gone is the state when there is no seat any more.
//
// Steps are another case: the end of the first command closes the seat, and one of dmc lease is not for this program to close. So it joins
// them as one more step, when the script that had the seat is gone.
func (r *runner) take(b *Back, end time.Time) (gone string, out *result) {
	kind, body := wire.KindHold, any(r.held())
	if b.main < 0 {
		kind, body = wire.KindRead, wire.Read{What: "job", ID: r.id}
	}
	r.until(time.Now().Add(firstTime))
	r.say(kind, body, 0)
	for told := false; ; {
		switch e := r.next(); e.what {
		case answered:
			r.until(time.Now().Add(againTime + firstTime))
			a := e.answer
			busy := a.Code == 5
			switch {
			case a.Code == 4 || a.Code == 76:
				return endState(a, idle), nil
			case busy:
			case a.Code != 0:
				return "", r.no(a.Reason, a.Code)
			case kind == wire.KindRead:
				j, err := jobOf(a)
				if err != nil {
					return "", r.no(err.Error(), 69)
				}
				if j.Phase == view.PhaseEnded || j.Phase == view.PhaseClosing {
					return endState(wire.Answer{Job: j}, released), nil
				}
				b.script = hasLeft(j)
				if busy = j.Command && !b.script; !busy {
					r.step = rand.Text()
					kind, body = wire.KindHold, r.held()
					r.say(kind, body, 0)
					continue
				}
			default:
				if a.Seat != nil {
					r.seat = a.Seat
				}
				return "", nil
			}
			if time.Now().Add(againTime).After(end) {
				return "", r.no(fmt.Sprintf("another dmc run or dmc attach works in %s, and has its output. To end the job: dmc stop %s", r.id, r.id), 5)
			}
			if !told {
				told = true
				r.waits(b)
			}
			r.say(kind, body, againTime)
		case stopped:
			return "", r.stopped("", e.sig)
		case late:
			return "", r.no(r.silence(), 69)
		case final:
			return "", r.no(e.err.Error(), 69)
		}
	}
}

func (r *runner) no(why string, code int) *result {
	r.note(why)
	out := r.goesOn("", code)
	return &out
}

func jobOf(a wire.Answer) (*view.Job, error) {
	var v view.Answer
	if err := json.Unmarshal(a.View, &v); err != nil || v.Job == nil {
		return nil, fmt.Errorf("the answer of the controller cannot be read: %v", err)
	}
	return v.Job, nil
}

// hasLeft tells whether the seat had a command of its own, not only steps, that is gone.
func hasLeft(j *view.Job) bool {
	for _, m := range slices.Backward(j.Moments) {
		switch m.What {
		case "command-gone":
			return true
		case "command-back":
			return false
		}
	}
	return false
}

func (b *Back) asked(n hold.Name) hold.Asked {
	return hold.Asked{Request: hold.Request{Name: n}, Dial: b.Dial, Said: link.Said, Times: b.Times, Note: b.say}
}

// Start connects to each one that still runs, not only to the first: one to which nobody is connected is suspended after a while.
func (b *Back) Start([]string) error {
	n := len(b.found)
	b.ends, b.calls, b.turns = make([]hold.End, n), make([]*hold.Call, n), make([]chan struct{}, n)
	b.over = make(chan struct{})
	b.say(fmt.Sprintf("the output of %s on %s, from its beginning. Ctrl-C ends the job", b.Job.ID, b.Where))
	for i, f := range b.found {
		b.turns[i] = make(chan struct{})
		if !f.Over() && f.Wrong == "" {
			b.begin(i)
		}
	}
	return nil
}

// begin connects to one, or gives nil when a signal has come.
func (b *Back) begin(i int) *hold.Call {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.calls[i] == nil && b.code == 0 {
		a := b.asked(b.found[i].Name)
		a.Title, a.Out, a.Err = hold.Title(b.found[i], b.found), &inTurn{b.turns[i], b.over, b.Out}, &inTurn{b.turns[i], b.over, b.Err}
		b.calls[i] = hold.Attach(a)
	}
	return b.calls[i]
}

// inTurn keeps the output of several commands in the order in which they were sent. When its turn never comes that is an error, so its Call
// does not say that it has the output, and that is kept over there.
type inTurn struct {
	turn, over chan struct{}
	w          io.Writer
}

func (i *inTurn) Write(b []byte) (int, error) {
	select {
	case <-i.turn:
		return i.w.Write(b)
	case <-i.over:
		return 0, io.ErrClosedPipe
	}
}

// Wait goes through the commands, up to one whose end does not come. One that only cannot be asked now, as when its drive is away, keeps the
// others from nothing: what they have printed can be fetched all the same. No Call is left when it returns: it could still say something.
func (b *Back) Wait() int64 {
	defer b.rest()
	for i, f := range b.found {
		b.mu.Lock()
		b.at = i
		b.mu.Unlock()
		name := hold.Title(f, b.found)
		switch {
		case f.Wrong != "": // it may run, as far as anybody knows
			b.ends[i] = hold.End{State: hold.State{What: hold.Refused, Code: 69, Why: f.Wrong}}
			b.say(f.Wrong)
			continue
		case f.Taken():
			b.ends[i].State = *f.End
		default:
			c := b.begin(i)
			if c == nil {
				b.ends[i].What = hold.Left
				return 0
			}
			close(b.turns[i])
			b.ends[i] = c.Wait()
		}
		if apart(b.ends[i]) {
			continue
		}
		if stays(b.ends[i]) {
			return 0
		}
		if f.Step != "" {
			b.say(b.ends[i].Words(name))
		}
	}
	return 0
}

// rest ends the calls behind the one at which Wait has stopped. Those that were just asked to end have the time of a dmc stop for it.
func (b *Back) rest() {
	close(b.over)
	behind := map[int]*hold.Call{}
	b.mu.Lock()
	for i, c := range b.calls {
		if c != nil && i > b.at {
			behind[i] = c
		}
	}
	leave := func() {
		for _, c := range behind {
			c.Leave()
		}
	}
	asked := b.code == 128+int(syscall.SIGINT)
	if !asked {
		leave()
	}
	b.mu.Unlock()
	if asked && len(behind) > 0 {
		b.say("waiting for the end of what else runs of " + b.Job.ID + ". Another Ctrl-C ends it at once")
		defer time.AfterFunc(b.Times.StopTime(), leave).Stop()
	}
	for i, c := range behind {
		b.ends[i] = c.Wait()
	}
}

// stays tells whether the command is still there after this end of a connection to it.
func stays(e hold.End) bool { return e.What != hold.Ended && e.What != hold.Lost && !e.Never }

// apart tells whether the other computer has answered, and only this command could not be asked.
func apart(e hold.End) bool {
	return e.What == hold.Refused && e.Code == 69 && !e.Never && !e.Else && !e.Held
}

// Pass is that of There. When the command has ended already and only its output still comes, a Ctrl-C is about that.
func (b *Back) Pass(sig os.Signal) {
	s, ok := sig.(syscall.Signal)
	if !ok {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.code = 128 + int(s)
	for i, c := range b.calls {
		switch {
		case c == nil:
		case sig == os.Interrupt && !b.found[i].Over():
			c.Stop()
		default:
			c.Leave()
		}
	}
}

// returned says how the job has ended.
func (r *runner) returned(b *Back, gone string) result {
	r.exit = nil
	if e := b.ends[b.at]; stays(e) && !apart(e) {
		return r.without(b, gone)
	}
	if slices.ContainsFunc(b.ends, apart) {
		for i, e := range b.ends {
			if apart(e) && b.found[i].Wrong == "" { // else it was said at once
				r.note(e.Words(hold.Title(b.found[i], b.found)))
			}
		}
		out := r.goesOn(gone, 69)
		if b.main < 0 || apart(b.ends[b.main]) {
			return out
		}
		return r.rest(b, gone)
	}
	if b.main < 0 {
		return r.steps(b, gone)
	}
	out := r.mainEnd(b, gone)
	if gone == "" && len(b.found) > 1 { // steps of callers that are gone would keep the seat for a while
		r.until(time.Now().Add(leaveTime))
		r.last(wire.KindRelease, wire.One{ID: r.id})
	}
	return out
}

// mainEnd is about the command that does the work of the seat. With a state in gone the controller is told nothing.
func (r *runner) mainEnd(b *Back, gone string) result {
	e := b.ends[b.main]
	if !e.Past {
		return r.afar(&There{end: e}, gone)
	}
	r.note(e.Words(r.id))
	out := result{started: true, state: gone, exit: e.Exit, asked: true, code: 4, leave: notStarted}
	if gone == "" {
		out.state = r.report(&e.Exit)
	}
	return out
}

// without is for a command whose end has not come.
func (r *runner) without(b *Back, gone string) result {
	out := r.stayed(b, gone)
	if b.code != 0 {
		for i, c := range b.calls {
			if c == nil || i <= b.at {
				continue
			}
			text := hold.Title(b.found[i], b.found) + " may still run there. To end it: dmc stop " + r.id
			if !stays(b.ends[i]) {
				text = b.ends[i].Words(hold.Title(b.found[i], b.found))
			}
			r.note(text)
		}
	}
	if b.main < 0 || b.main >= b.at || apart(b.ends[b.main]) {
		return out
	}
	return r.rest(b, gone)
}

// rest is the end of the command that did the work of the seat, while a step of it is still there.
func (r *runner) rest(b *Back, gone string) result {
	// Its output was fetched just now, so this is the last time that its end can be told. The seat stays with what is left in it.
	r.note(fmt.Sprintf("the command that did the work of %s is over, and the last line is about that one. For what is left of its steps: dmc attach %s, or dmc stop %s", r.id, r.id, r.id))
	return r.mainEnd(b, cmp.Or(gone, working))
}

// stayed says why there is no end of the command at which Wait has stopped.
func (r *runner) stayed(b *Back, gone string) result {
	at, where := b.at, b.Where
	switch e := b.ends[at]; {
	case e.What == hold.Left && b.found[at].Over():
		r.note(fmt.Sprintf("%s has ended. What it has printed is still there: dmc attach %s", hold.Title(b.found[at], b.found), r.id))
		out := r.goesOn(gone, 69)
		out.leave = b.code
		return out
	case e.What == hold.Left && !e.Seen && e.Why == "" && b.code != 0: // so nobody knows whether it goes on, nor that the line is down
		return *r.stopped(gone, syscall.Signal(b.code-128))
	case e.What == hold.Left || e.What == hold.Called:
		e.What, e.Seen = hold.Left, true
		return r.afar(&There{end: e, code: b.code}, gone)
	case e.What == hold.Away:
		r.note(fmt.Sprintf("no answer from %s: %s. %s is left as it is", where, e.Why, r.id))
		return r.goesOn(gone, 69)
	default:
		r.note(e.Why)
		out := r.goesOn(gone, cmp.Or(e.Code, 69))
		if e.Else {
			out.leave = e.Code
		}
		return out
	}
}

// steps is for a job whose script is gone. Nobody knows what that would have done next, so this is never an end that went well.
func (r *runner) steps(b *Back, gone string) result {
	if gone != "" && !slices.ContainsFunc(b.ends, func(e hold.End) bool { return !e.Past && !e.Never }) {
		r.note("all that is left of " + r.id + " was fetched before")
		return r.goesOn(gone, 4)
	}
	r.note(fmt.Sprintf("%s was a script of several steps, and that is gone. These are the steps that it had sent; what comes after them was not done. Look at what is there before you run it again", r.id))
	if gone == "" {
		r.until(time.Now().Add(leaveTime))
		_, ok := r.last(wire.KindDone, wire.Done{ID: r.id, Step: r.step})
		if !b.script {
			r.note(fmt.Sprintf("its seat is one of dmc lease, and stays. To give it back: dmc release %s", r.id))
		} else if a, told := r.last(wire.KindRelease, wire.One{ID: r.id}); !ok || !told || a.Code != 0 && a.Code != 4 {
			r.note(cmp.Or(a.Reason, "could not tell the controller") + ". To give the seat back: dmc release " + r.id)
		}
	}
	return result{started: true, state: lost, none: true, code: 76, leave: 76}
}
