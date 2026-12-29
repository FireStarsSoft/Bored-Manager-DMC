package run

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

const (
	firstTime   = time.Minute      // for the first answer, also when --wait is shorter: it says whether there is a controller at all
	doneTime    = time.Minute      // to say how the work ended
	leaveTime   = 4 * time.Second  // to say anything after a signal: Windows kills a program 5 seconds after its window was closed
	troubleTime = 5 * time.Second  // before asking again a controller that is there but cannot do it now
	givenTime   = 15 * time.Second // see grantTime: the least
	lookTime    = 5 * time.Second  // how often to look whether there is something to tell the person who waits
	repeatTime  = 10 * time.Minute
	defaultBeat = 30 * time.Second // until the controller has said another one
)

// runner is one command. Everything in it belongs to the goroutine of Run. The only other ones are that of a request, which gives
// back one reply, that which waits for the work, and that of the printer.
type runner struct {
	o     Options
	errs  *printer        // for Options.Err
	base  context.Context // for requests: a signal must not cut the one that says goodbye
	start time.Time

	id    string
	step  string // set when the work is a further command in a seat
	seat  *wire.Seat
	job   *view.Job // as the controller last told it
	early *wire.Seat

	// The request that is said again and again. reply is nil while none is on its way.
	kind   string
	body   any
	reply  chan reply
	cancel context.CancelFunc
	send   *time.Timer
	soon   bool // ask again at once after the reply: something has happened that it may not know yet
	unsure bool // the request may have arrived although no answer came

	limit *time.Timer
	look  *time.Ticker
	stop  <-chan os.Signal
	ended <-chan struct{} // of the ctx of Run
	exit  chan int64      // of the work

	measured <-chan measured    // see gauge; nil while nothing is measured
	cut      context.CancelFunc // ends that
	halted   bool               // the controller has said to end it before it has begun here

	nested  bool   // the seat is that of DMC_JOB
	quiet   bool   // the work runs: stderr is its own
	trouble string // why the controller cannot do it now; empty after an answer
	said    string // the last thing that once has said
	away    bool   // told that the controller is away
	line    string
	key     string // what line says, without amounts
	shown   time.Time
}

type reply struct {
	answer wire.Answer
	err    error
}

func newRunner(ctx context.Context, o Options) *runner {
	r := &runner{o: o, errs: newPrinter(o.Err), base: context.WithoutCancel(ctx), start: time.Now(), stop: o.Stop, ended: ctx.Done(), cancel: func() {}}
	r.send, r.limit, r.look = time.NewTimer(time.Hour), time.NewTimer(time.Hour), time.NewTicker(lookTime)
	r.send.Stop()
	r.limit.Stop()
	return r
}

func (r *runner) close() {
	r.cancel()
	r.send.Stop()
	r.limit.Stop()
	r.look.Stop()
	r.errs.close()
}

// what is something that ends a wait of the runner.
type what int

const (
	answered what = iota // answer: any code but 69
	seated               // the controller said on its own that the work may start
	final                // err: asking again does not help
	late                 // the time that until gave is over
	stopped              // sig, nil when it was the ctx
	exited               // exit
	gauged               // gauge
)

type event struct {
	what   what
	answer wire.Answer
	err    error
	sig    os.Signal
	exit   int64
	gauge  measured
}

// say makes this the request, after a while. What came before is forgotten, also when its answer is still on its way.
func (r *runner) say(kind string, body any, after time.Duration) {
	r.cancel()
	r.reply, r.kind, r.body, r.unsure = nil, kind, body, false
	if r.soon {
		after, r.soon = 0, false
	}
	r.send.Reset(after)
}

// hush ends the asking.
func (r *runner) hush() {
	r.cancel()
	r.reply, r.kind = nil, ""
	r.send.Stop()
}

// sent tells whether the controller may have the request although it has not answered.
func (r *runner) sent() bool { return r.unsure || r.reply != nil && r.o.Link.State().Up }

// stopping looks for a signal without waiting for one.
func (r *runner) stopping() bool {
	select {
	case _, ok := <-r.stop:
		if ok {
			return true
		}
		r.stop = nil
	default:
	}
	select {
	case <-r.ended:
		return true
	default:
		return false
	}
}

func (r *runner) until(t time.Time) { r.limit.Reset(time.Until(t)) }

func (r *runner) beat() time.Duration {
	if ms := r.o.Link.State().Welcome.Beat; ms > 0 {
		return time.Duration(ms) * time.Millisecond
	}
	return defaultBeat
}

// grantTime is how long to stay after --wait for a seat that is given while an agent still looks what was there before. The controller
// waits 10 seconds for that, or two rounds of the agent.
func (r *runner) grantTime() time.Duration {
	return max(givenTime, 2*time.Duration(r.o.Link.State().Welcome.Round)*time.Millisecond+5*time.Second)
}

func (r *runner) ask() {
	if r.kind == "" || r.reply != nil {
		return
	}
	r.send.Stop()
	ctx, cancel := context.WithCancel(r.base)
	back := make(chan reply, 1)
	r.reply, r.cancel = back, cancel
	link, kind, body := r.o.Link, r.kind, r.body
	go func() {
		a, err := link.Ask(ctx, kind, body)
		back <- reply{a, err}
	}()
}

// next goes on with the request until something happens that its caller has to decide. It takes every line of the controller:
// a connection whose lines nobody takes is cut.
func (r *runner) next() event {
	for {
		select {
		case p := <-r.reply:
			r.reply = nil
			r.cancel()
			switch {
			case p.err == nil && p.answer.Code != 69:
				r.trouble = ""
				if p.answer.Job != nil {
					r.job = p.answer.Job
				}
				return event{what: answered, answer: p.answer}
			case p.err == nil:
				r.tell(p.answer.Reason)
				r.send.Reset(troubleTime)
			case errors.Is(p.err, link.ErrBye), errors.Is(p.err, link.ErrLong):
				return event{what: final, err: p.err}
			case errors.Is(p.err, link.ErrCut):
				r.unsure = true
				r.ask() // Ask itself waits for the next connection
			default:
				r.send.Reset(time.Second)
			}
		case <-r.send.C:
			r.ask()
		case <-r.o.Link.Up():
			r.ask()
		case l := <-r.o.Link.Lines():
			if r.hear(l) {
				return event{what: seated}
			}
		case <-r.look.C:
			r.watch()
		case <-r.limit.C:
			return event{what: late}
		case sig, ok := <-r.stop:
			if ok {
				return event{what: stopped, sig: sig}
			}
			r.stop = nil
		case <-r.ended:
			r.ended = nil
			return event{what: stopped}
		case n := <-r.exit:
			return event{what: exited, exit: n}
		case m := <-r.measured:
			r.measured = nil
			return event{what: gauged, gauge: m}
		}
	}
}

// hear takes in what the controller says on its own. It only makes a wait shorter, so that a job has ended is asked for, not
// believed. true: the work may start.
func (r *runner) hear(l wire.Line) bool {
	switch l.Kind {
	case wire.KindGaugeStop:
		if r.cut != nil {
			r.cut()
		} else { // its yes has come too late or is still on its way, so this side has not begun, and never does
			r.halted = true
			r.placeFree("", tooSlow)
		}
	case wire.KindQueue:
		var q wire.Queue
		if json.Unmarshal(l.Body, &q) == nil && q.Job.ID == r.id && r.seat == nil {
			r.job = &q.Job
			r.show(q.QueueLength)
		}
	case wire.KindSeat:
		var g wire.Granted
		if json.Unmarshal(l.Body, &g) != nil || r.seat != nil {
			return false
		}
		if r.id == "" { // it has overtaken the answer to the submit
			r.early = &g.Seat
		} else if g.Seat.ID == r.id {
			r.seat = &g.Seat
			return true
		}
	case wire.KindEnded:
		var e wire.Ended
		if json.Unmarshal(l.Body, &e) != nil || (r.id != "" && e.ID != r.id) {
			return false
		}
		if r.soon = r.reply != nil; !r.soon {
			r.ask()
		}
	}
	return false
}
