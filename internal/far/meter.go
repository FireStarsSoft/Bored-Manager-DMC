package far

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/speed"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// Meter measures how fast bytes get here from the door, and from here to it, each time that the door calls for one of the two. How much
// that may be in a day is decided here: the door may have been captured. It could then still call again and again and end each one before
// anything counts. That only costs this computer a connection and a short file each time.
type Meter struct {
	perDay func() int64
	day    *speed.Day

	taken chan struct{} // has one for each call that is worked on, also one that waits for the place
	place chan struct{} // for the one that measures
}

// NewMeter makes one. perDay is how many bytes the configuration of this computer allows for a day just now; 0: none.
func NewMeter(perDay func() int64, day *speed.Day) *Meter {
	return &Meter{perDay: perDay, day: day, taken: make(chan struct{}, 2), place: make(chan struct{}, 1)}
}

const noTwo = "the speed of this computer is measured just now"

// take answers a call of the door: it comes back with the token, or says no. It does not wait for that, but all does.
func (m *Meter) take(ctx context.Context, w Way, call wire.DoorLine, all *sync.WaitGroup, no func(why string)) {
	switch {
	case call.Way != wire.WayTo && call.Way != wire.WayFrom:
		no(declines(call.Do + " " + call.Way))
		return
	case m.perDay() == 0:
		no(wire.NoSpeed)
		return
	}
	select {
	case m.taken <- struct{}{}:
	default:
		no(noTwo)
		return
	}
	all.Go(func() {
		defer func() { <-m.taken }()
		late := time.NewTimer(shortly) // the end of the way before may not have arrived here yet
		defer late.Stop()
		select {
		case m.place <- struct{}{}:
		case <-late.C:
			no(noTwo)
			return
		case <-ctx.Done():
			return
		}
		defer func() { <-m.place }()
		if why := m.measure(ctx, w, call); why != "" {
			no(why)
		}
	})
}

// measure is one way, from the call to its end. why is why it did not begin. What goes wrong later, the door sees too.
func (m *Meter) measure(ctx context.Context, w Way, call wire.DoorLine) (why string) {
	ways := int64(1)
	if call.Way == wire.WayTo { // the way back comes after it, and without that all was for nothing
		ways = 2
	}
	room, done, err := m.day.Reserve(m.perDay(), speed.Bytes, ways)
	switch {
	case err != nil: // its text has a path of this computer in it
		return "it cannot write down how much was measured today, and without that it does not measure"
	case room == 0:
		return wire.NoMore
	}
	used := int64(0)
	defer func() { done(used) }()
	d, err := w.enter(ctx, wire.DoorAsk{Want: wire.WantSpeed, Token: call.Token})
	if err != nil {
		return fmt.Sprintf("it cannot come back to the door: %v", err)
	}
	defer d.NetConn().Close()
	defer context.AfterFunc(ctx, func() { d.NetConn().Close() })()
	if call.Way == wire.WayFrom {
		_, used, _ = speed.Give(d, room)
	} else if speed.Echo(d) == nil {
		_, used, _ = speed.Take(d, room)
	}
	return ""
}
