package door

import (
	"fmt"
	"time"
)

// outcome is how a connection has ended, for the log.
type outcome int

const (
	stranger outcome = iota // it did not sign in
	refused                 // it had a key that may come this far, and was told why it goes no further
	away                    // likewise, because the controller does not answer
	entered                 // it was let in, and was counted then; or it is the owner, who is not counted
)

// tally counts connections. The log has only these numbers: what strangers send, and how often they come, must not fill it.
type tally struct {
	letIn  int
	ended  [entered]int
	pushed int // of the strangers: closed to make room
	failed int // the system did not give it to the door
	files  int // downloads of dmc-agent. The connections count as those without a sign-in
}

func (t *tally) add(how outcome, pushed bool) {
	if how == entered {
		return
	}
	t.ended[how]++
	if pushed && how == stranger {
		t.pushed++
	}
}

func (t tally) String() string {
	text := fmt.Sprintf("connections: %d let in, %d refused, %d without a controller, %d without a sign-in, %d of them closed to make room",
		t.letIn, t.ended[refused], t.ended[away], t.ended[stranger], t.pushed)
	if t.files > 0 {
		text += fmt.Sprintf("; %d times dmc-agent was downloaded", t.files)
	}
	if t.failed > 0 {
		text += fmt.Sprintf("; %d times the system could not open one", t.failed)
	}
	return text
}

// keepLog writes now and then what was counted, and for the last time when quiet is closed.
func (d *Door) keepLog(quiet <-chan struct{}) {
	tick := time.NewTicker(d.o.Limits.Log)
	defer tick.Stop()
	for goes := true; goes; {
		select {
		case <-tick.C:
		case <-quiet:
			goes = false
		}
		d.mu.Lock()
		seen := d.seen
		d.seen = tally{}
		d.mu.Unlock()
		if seen != (tally{}) {
			d.o.Log(seen.String())
		}
	}
}
