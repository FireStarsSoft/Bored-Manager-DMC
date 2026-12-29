package run

import (
	"cmp"
	"context"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// gaugeTime is the most by which the lines may hold up a job, from its seat on: for the question whether they may be measured now, which
// is answered when the agent there has done its own part, and for the way from here to the machine of the seat.
const gaugeTime = 5 * time.Second

// endTime is for the end of an ssh that was killed. Of the 5 seconds that Windows gives, most are for saying goodbye.
const endTime = 500 * time.Millisecond

// tooSlow is the reason of package speed for that.
const tooSlow = "it took too long"

// measured is what Options.Gauge has given.
type measured struct {
	to, back int64
	err      error
}

// gauge lets the lines be measured while the work has its seat and has not begun. Whatever comes of it, the work begins; nil says so. Only
// a signal, or a seat with a name that no ssh may get, ends the command here.
func (r *runner) gauge() *result {
	if r.o.Gauge == nil {
		return nil
	}
	over := time.Now().Add(gaugeTime)
	if out := r.doubt(); out != nil {
		return out
	}
	r.until(over)
	r.say(wire.KindGauge, wire.Gauge{Job: r.id}, 0)
	var a wire.Answer
	for asked := false; !asked; {
		switch e := r.next(); e.what {
		case answered:
			a, asked = e.answer, true
		case stopped:
			return r.giveBack()
		case late, final: // what is final comes again with the next question
			r.hush()
			return nil
		}
	}
	r.hush()
	if a.Code != 0 || r.halted { // not now, or not any more; or the controller is older and does not know this
		return nil
	}

	ctx, cut := context.WithCancel(r.base)
	defer cut()
	r.cut = cut
	defer func() { r.cut = nil }()
	done, seat := make(chan measured, 1), *r.seat
	go func() {
		to, back, err := r.o.Gauge(ctx, seat, a.There)
		done <- measured{to, back, err}
	}()
	r.measured = done
	defer func() { r.measured = nil }()
	name := r.o.From + " to " + cmp.Or(a.To, r.seat.Machine)
	for {
		switch e := r.next(); e.what {
		case gauged:
			g := wire.Gauged{To: a.To, Bits: e.gauge.to, Back: e.gauge.back}
			switch stopped := ctx.Err() != nil; { // by the controller: somebody else has a seat now
			case e.gauge.err != nil:
				if g = (wire.Gauged{To: a.To, Why: e.gauge.err.Error()}); !stopped {
					r.note(name + ": not measured, " + g.Why)
				}
			default:
				r.note(name + ": " + (&view.Speed{Bits: g.Bits, Back: g.Back}).Rate())
			}
			r.say(wire.KindGauged, g, 0) // before the work begins: else its beginning would count as the end of a measurement that took too long
		case answered:
			return nil
		case late:
			if r.measured != nil {
				cut()
				r.note(name + ": not measured, " + tooSlow)
				r.placeFree(a.To, tooSlow)
			}
			return nil
		case stopped:
			if cut(); r.measured != nil {
				r.until(time.Now().Add(endTime))
				r.ends()
				r.placeFree(a.To, "") // that says nothing about the line
			}
			return r.giveBack()
		case final:
			return nil
		}
	}
}

// ends waits a moment until what was measured with has ended: when dmc is gone, nobody ends an ssh any more.
func (r *runner) ends() {
	for {
		if e := r.next(); e.what == gauged || e.what == late {
			return
		}
	}
}

// placeFree tells the controller that nothing is measured here any more. With a why that is a failure of the line. Nobody waits for the answer.
func (r *runner) placeFree(to, why string) {
	ctx, stop := context.WithTimeout(r.base, leaveTime)
	go func(ask func(context.Context, string, any) (wire.Answer, error)) {
		defer stop()
		ask(ctx, wire.KindGauged, wire.Gauged{To: to, Why: why})
	}(r.o.Link.Ask)
}
