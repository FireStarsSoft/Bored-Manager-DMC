package setup

import (
	"errors"
	"time"
)

// turn is the right to change the dmc-agent of this account. An install, an update, a repair and an uninstall each move its program and stop and start
// it, so two at once would undo what the other has done. The program that does the work has the turn. The system takes it back when that program ends,
// however it does, and nothing of it is written to the disk.
type turn struct {
	free func() // nil: somebody else has it, or nobody
}

// errTaken is what takeTurn says while another program has it.
var errTaken = errors.New("another program has it")

const (
	takenNow  = "Another install, update or uninstall of dmc-agent works here, or waits for an answer in another window. Nothing was changed. Type the same line again when that has ended."
	takenThen = "another install, update or uninstall of dmc-agent has begun meanwhile. Type the same line again when that has ended"
)

// unitMost is how long the unit of an update waits for its turn: an install that has slipped in may only look. Only a test changes it.
var unitMost = 10 * time.Second

// take takes the turn, and is false when another program has it for longer than most. Where this system has no such thing, the work goes on with a word
// about it: two at once are rare.
func (o Options) take(most time.Duration) bool {
	for end := time.Now().Add(most); ; time.Sleep(20 * time.Millisecond) {
		free, err := takeTurn((&setup{Options: o}).target(), o.Home)
		switch {
		case err == nil:
			o.turn.free = free
			return true
		case !errors.Is(err, errTaken):
			(&setup{Options: o}).say("Nothing keeps a second install, update or uninstall of dmc-agent away here (%v). Do not start one until this has ended.", err)
			return true
		case time.Now().After(end):
			return false
		}
	}
}

// give gives it back.
func (t *turn) give() {
	if t.free != nil {
		t.free()
		t.free = nil
	}
}
