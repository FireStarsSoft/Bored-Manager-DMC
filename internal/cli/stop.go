package cli

import (
	"cmp"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/hold"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/run"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// releaseAgain is how often dmc stop tries to give a seat back, and stopTime how long it waits for the end of the commands. Tests have less.
var releaseAgain, stopTime = 5 * time.Second, hold.DefaultTimes().StopTime()

// stopJob is dmc stop: a word to the commands of a job, and then its seat. Who is connected to them stays that, and hears how they have ended.
func stopJob(c command, args []string, s streams) int {
	id, code, ok := c.parse(newFlags(c.name), args, s)
	if !ok {
		return code
	}
	d, err := newDesk()
	if err != nil {
		return s.fail(err)
	}
	d.who = rand.Text() // see mayEnd
	defer d.close()
	f, err := find(d, id, "dmc cancel "+id+" takes it out of the queue", d.onward(s, false)) // a word needs no fast way
	if err != nil {
		return s.fail(noStop(err, id))
	}
	a := hold.Asked{Request: hold.Request{Name: hold.Name{Project: f.job.Project, Job: id}}, Dial: f.dial, Said: link.Said, Times: hold.DefaultTimes(),
		Note: func(text string) { s.say("%s", text) }}
	list := hold.List(a).Wait()
	if err := run.Kept(list, id, f.where); err != nil {
		var known interface{ ExitCode() int }
		if errors.As(err, &known) {
			err = &failure{known.ExitCode(), err}
		}
		return s.fail(noStop(err, id))
	}
	if err := mayEnd(d, id); err != nil {
		return s.fail(err)
	}
	held, left := false, false
	for i, e := range hold.StopAll(a, list.Found, stopTime) {
		one := list.Found[i]
		if one.Wrong != "" {
			s.say("%s", one.Wrong)
			code = codeAway
			continue
		}
		s.say("%s", e.Words(hold.Title(one, list.Found)))
		held = held || e.Held && one.Step == "" // the end of a step gives nothing back
		left = left || e.What == hold.Ended && !e.Held
		switch {
		case e.What == hold.Ended || e.What == hold.Lost || e.Never:
		case e.What == hold.Left && e.Seen:
			code = codeFull
		default:
			code = cmp.Or(e.Code, codeAway)
		}
	}
	switch {
	case code != codeOK:
		s.say("%s keeps its seat. Type dmc stop %s again", id, id)
		return code
	case held:
		s.say("the dmc run or dmc attach that is connected to %s has its output, and gives the seat back", id)
		return codeOK
	case left:
		s.say("what it has printed is kept for 7 days: dmc attach %s", id)
	}
	if f.job.Phase == view.PhaseEnded {
		return codeOK
	}
	return giveBack(d, s, f)
}

// mayEnd asks the controller whether this client may give the seat back, before anything is ended: the way to the other computer does not
// ask for that. The question is the end of a step that never was. It needs the same right and changes nothing.
func mayEnd(d *desk, id string) error {
	_, err := d.ask(wire.KindDone, wire.Done{ID: id, Step: rand.Text()})
	var f *failure
	if errors.As(err, &f) {
		switch f.code {
		case codeGone, codeLost: // what it has left behind can still be ended
			return nil
		case codeWrong, codeNever:
			return &failure{codeNever, fmt.Errorf("only who may give the seat of %s back may end it, and nothing was ended: %w", id, err)}
		}
	}
	return err
}

// noStop adds what there is in place of dmc stop, for a job that has nothing over there.
func noStop(err error, id string) error {
	var f *failure
	if errors.As(err, &f) && f.code == codeNever {
		return &failure{f.code, fmt.Errorf("%w. One without --there is ended where its dmc run was typed; dmc release %s only gives its seat back", err, id)}
	}
	return err
}

// giveBack releases a seat in which nothing works any more. For a while the controller takes a dmc run that has just died for one that is
// still there.
func giveBack(d *desk, s streams, j *afar) int {
	id, end := j.job.ID, time.Now().Add(j.quiet+2*releaseAgain)
	for first := true; ; first = false {
		a, err := d.ask(wire.KindRelease, wire.One{ID: id})
		var f *failure
		switch {
		case err == nil:
			s.say("%s", released(id, a))
			return codeOK
		case !errors.As(err, &f):
			return s.fail(err)
		case f.code == codeGone:
			s.say("%s is over: %v", id, err)
			return codeOK
		case f.code != codeHeld:
			return s.fail(err)
		case !time.Now().Before(end):
			s.say("what ran of %s over there has ended, but a dmc run on %s still works in its seat and keeps that: %v\nA script there that sends its steps one by one goes on with the next one. End it where it was typed", id, j.job.From, err)
			return f.code
		case first:
			s.say("its dmc run is still there, or was until just now. Trying for %d seconds to give the seat back", int64(j.quiet/time.Second))
		}
		time.Sleep(releaseAgain)
	}
}
