package cli

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/hold"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/run"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// afar is a job of dmc run --there, with the way to the computer where its commands are.
type afar struct {
	job   view.Job
	from  bool // it was sent from this computer
	dial  link.Dialer
	where string
	quiet time.Duration // see run.Back
}

// find asks the controller about a job that may have left something on another computer. waits is what to do with one that has not started.
func find(d *desk, id, waits string, there onto) (*afar, error) {
	b, err := d.look(wire.Read{What: "job", ID: id})
	if err != nil {
		return nil, err
	}
	a, err := d.look(wire.Read{What: "machines"})
	if err != nil {
		return nil, err
	}
	j := b.Job
	switch {
	case j == nil:
		return nil, &failure{codeAway, fmt.Errorf("the controller says nothing about %s", id)}
	case j.Phase == view.PhaseQueued || j.Phase == view.PhaseParked:
		return nil, &failure{codeWrong, fmt.Errorf("%s still waits for its seat, and nothing of it runs: %s", id, waits)}
	case j.Runner == "":
		return nil, &failure{codeGone, fmt.Errorf("%s has ended before it had a seat", id)}
	}
	f := &afar{job: *j, from: computer(a, j.From) == computer(a, d.conf.Machine), quiet: time.Duration(a.Controller.Times["holder_lost"]) * time.Second}
	if f.quiet <= 0 {
		f.quiet = 90 * time.Second
	}
	f.dial, f.where, err = wayBack(a, j, there)
	return f, err
}

// computer is the machine around this one and all others, by its name.
func computer(a *view.Answer, name string) string {
	if m := outermost(a, name); m != nil {
		return m.Name
	}
	return name
}

// wayBack is wayTo for a job that was there.
func wayBack(a *view.Answer, j *view.Job, there onto) (link.Dialer, string, error) {
	i := slices.IndexFunc(a.Runners, func(r view.Runner) bool { return r.Name == j.Runner })
	if i < 0 || a.Runners[i].SSH == "" {
		return nil, "", &failure{codeNever, fmt.Errorf("the configuration of the controller has no way to the runner %s of %s any more", j.Runner, j.ID)}
	}
	r := a.Runners[i]
	m := outermost(a, r.Machine)
	if m == nil || r.SSH == "local" || withoutAgent(m) {
		return nil, "", &failure{codeNever, fmt.Errorf("%s was not sent with --there: its command runs where its dmc run was typed, and %s has nothing of it", j.ID, j.Machine)}
	}
	return there(r.SSH, m), r.SSH, nil
}

// thereBy is link.There, the usual way. Tests put another one in its place.
var thereBy = link.There

func attach(c command, args []string, s streams) int {
	id, code, ok := c.parse(newFlags(c.name), args, s)
	if !ok {
		return code
	}
	refuse := func(err error) int {
		if passes(err) {
			err = &failure{codeAway, err}
		}
		return run.RefuseBack(s.out, s.errs, id, err)
	}
	d, err := newDesk()
	if err != nil {
		return refuse(err)
	}
	d.who, d.within = rand.Text(), seatWithin
	defer d.close()
	stop := signals() // before the first question, as in seat
	var f *afar
	if sig := untilSignal(stop, d, func() { f, err = find(d, id, "dmc run --ticket "+id+" -- <command>", d.onward(s, true)) }); sig != nil {
		return run.StopBack(s.out, s.errs, id, sig)
	}
	if err != nil {
		return refuse(err)
	}
	if !f.from {
		return refuse(&failure{codeNever, fmt.Errorf("%s was sent from %s: type this there. dmc stop %s works from here too", id, f.job.From, id)})
	}
	return run.Attach(context.Background(), run.Options{Link: d.link(), Stop: stop, Out: s.out, Err: s.errs},
		&run.Back{Job: f.job, Dial: f.dial, Where: f.where, Quiet: f.quiet, Times: hold.DefaultTimes(), Out: os.Stdout, Err: os.Stderr})
}
