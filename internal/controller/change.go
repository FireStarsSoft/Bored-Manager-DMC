package controller

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/board"
	"github.com/FireStarsSoft/DevMachinesController/internal/sched"
	"github.com/FireStarsSoft/DevMachinesController/internal/store"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

const (
	codeInvalid = int(sched.CodeInvalid)
	codeGone    = int(sched.CodeGone)
	codeAway    = 69 // the controller cannot do it now: try again later. Package sched does not have it
)

// change makes the next state. f gets a copy of all that is known, with the time of now, and puts new values into it: a State from
// Apply, a Side or a Live that it has made. It must not change what State, Side and Live point to, because others are reading it.
//
// What has to outlive a restart is on the disk before anybody can see it or gets an answer that follows from it: that is so when f
// returns a Result with Save, or has put another Side. After an error nothing has happened: the state is the one from before, and
// answer with [unstored].
//
// Before f the time that has gone by is looked at: see [Controller.wake] and [Controller.expire]. After it everybody whom it concerns
// is told, except the one who asked: that one has the answer. The lines for the history are written later, by [Controller.settle].
//
// Only the loop may call it.
func (c *Controller) change(f func(n *board.Now) sched.Result) (sched.Result, error) {
	old := c.now.Load()
	n := *old
	n.Made = c.o.Now()
	err := c.wake(&n)
	var expired sched.Result
	var gone []store.Event
	if err == nil {
		expired, gone, err = c.expire(&n)
	}
	if err != nil {
		return sched.Result{}, c.keep(old, err)
	}
	res := f(&n)
	res.Changes = slices.Concat(expired.Changes, res.Changes)
	res.Save = res.Save || expired.Save
	steps := append(gone, c.happened(old, &n, res)...)
	if res.Save || n.Side != old.Side {
		c.forget(&n)
		if err := c.save(&n); err != nil {
			return sched.Result{}, c.keep(old, err)
		}
		c.unsaved, c.stored, c.failed = false, true, ""
		clear(c.written)
	}
	n.Trouble = c.trouble()
	c.now.Store(&n)
	c.made = n.Made
	c.owe(steps...)
	c.follow(old, &n, res)
	return res, nil
}

// keep goes on with the state from before, because the next one could not be stored.
func (c *Controller) keep(old *board.Now, err error) error {
	if text := "cannot store: " + err.Error(); text != c.failed {
		c.failed = text
		c.o.Log(text)
	}
	c.unsaved = true
	kept := *old
	kept.Trouble = c.trouble()
	c.now.Store(&kept)
	return err
}

// wake goes on as after a restart when the state is older than Timing.Late. Then this computer has slept, or nothing could be stored
// for so long. The commands have sent their signs meanwhile, but none of them was taken in: to go by the time alone would take their
// seats away. The age of the state is what counts, not how long the loop has rested, because after a failed store the loop has not
// rested at all.
//
// On Linux the monotonic clock stands still while the computer sleeps, so the state does not grow old. There the readings from before
// would count as new. Only the wall clock shows it: it has gone further than the monotonic one. When somebody sets it forward by so
// much the same happens, and does no harm.
func (c *Controller) wake(n *board.Now) error {
	late := c.o.Conf.Timing.Late
	slept := n.Made.Round(0).Sub(c.made.Round(0)) - n.Made.Sub(c.made)
	if n.Clock.At(n.Made).Sub(n.State.Now()) <= late && slept <= late {
		return nil
	}
	s, err := sched.Restore(c.approved(n), n.State.Snapshot())
	if err != nil {
		return fmt.Errorf("the state is too old and cannot be read again: %w", err)
	}
	n.State, n.Clock = s, sched.StartClock(s.Now(), n.Made)
	return nil
}

// apply gives one event to package sched.
func apply(n *board.Now, ev sched.Event) (res sched.Result) {
	n.State, res = n.State.Apply(n.Clock.At(n.Made), ev)
	return res
}

func (c *Controller) save(n *board.Now) error {
	side, err := json.Marshal(n.Side)
	if err != nil {
		return err
	}
	return c.o.Store.Save(store.Saved{Program: c.o.Version, Time: n.Made.UTC().Round(0), Sched: n.State.Snapshot(), Side: side})
}

// tick lets time pass. After a state could not be stored it tries again, so the trouble is over soon after its reason is.
func (c *Controller) tick(save bool) error {
	c.space()
	untested := c.untested()
	_, err := c.change(func(n *board.Now) sched.Result {
		res := c.close(n, untested)
		res.Save = res.Save || save
		return res
	})
	if err == nil {
		c.measure()
		c.places()
	}
	c.settle()
	c.clean()
	return err
}

// untested names the machines with a mark. When that cannot be found out, it is as it was: a machine does not open because a folder cannot
// be read.
func (c *Controller) untested() []string {
	known := c.now.Load().Untested
	if c.o.Untested == nil {
		return known
	}
	now, err := c.o.Untested()
	if err != nil {
		if text := "cannot see which machines are untested, so that stays as it was: " + err.Error(); text != c.blind {
			c.blind = text
			c.o.Log(text)
		}
		return known
	}
	c.blind = ""
	return now
}

// close lets time pass, with these machines untested from now on.
func (c *Controller) close(n *board.Now, untested []string) sched.Result {
	if slices.Equal(untested, n.Untested) {
		return apply(n, sched.Tick{})
	}
	before := *n
	n.Untested = untested
	res, err := c.reconfigure(n)
	if err != nil {
		c.o.Log(err.Error())
		*n = before
		return apply(n, sched.Tick{})
	}
	return res
}

// leastFree is how much of the disk is left for the state alone.
const leastFree = 200 << 20

// space looks whether there is room for the history. When it cannot be found out there is: the store then says more.
func (c *Controller) space() {
	free, err := c.o.Store.Free()
	c.full = err == nil && free < leastFree
}

// clean removes what is too old, at the start and once a day.
func (c *Controller) clean() {
	now := c.o.Now().UTC()
	if day := now.Format(time.DateOnly); day != c.day {
		c.day = day
		c.past.prune(now)
		if err := c.o.Store.Prune(now); err != nil {
			c.o.Log("cannot remove old files: " + err.Error())
		}
	}
}

// trouble is what everybody who looks shall know.
func (c *Controller) trouble() string {
	switch {
	case c.full && c.failed != "":
		return c.failed + "; less than 200 MB are free"
	case c.full:
		return "less than 200 MB are free: no history is written"
	case c.failed != "":
		return c.failed
	}
	return c.silent
}

func unstored(err error) wire.Answer {
	return wire.Answer{Code: codeAway, Reason: fmt.Sprintf("cannot store: %v; nothing has changed, try again later", err)}
}
