package wire

import (
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/golden"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// bodies has the type of the body for each kind.
var bodies = map[string]func() any{
	KindGate: func() any { return new(Gate) }, KindHello: func() any { return new(Hello) }, KindWelcome: func() any { return new(Welcome) },
	KindSubmit: func() any { return new(Submit) }, KindWait: func() any { return new(Wait) }, KindLeave: func() any { return new(One) },
	KindHold: func() any { return new(Hold) }, KindDone: func() any { return new(Done) }, KindRelease: func() any { return new(One) },
	KindCancel: func() any { return new(One) }, KindRead: func() any { return new(Read) }, KindDrop: func() any { return new(One) },
	KindPause: func() any { return new(Pause) }, KindAllow: func() any { return new(Allow) }, KindReport: func() any { return new(Report) },
	KindSeen: func() any { return new(Seen) }, KindLimited: func() any { return new(Limited) }, KindAnswer: func() any { return new(Answer) },
	KindQueue: func() any { return new(Queue) }, KindSeat: func() any { return new(Granted) }, KindEnded: func() any { return new(Ended) },
	KindSeats: func() any { return new(Seats) }, KindBye: func() any { return new(Bye) },
}

// testdata/lines.jsonl has every kind of line. A change that makes this test fail breaks the programs that are installed: give the
// field another name, or raise Proto.
func TestTheLanguageStays(t *testing.T) {
	seen := map[string]bool{}
	var all []any
	for _, raw := range golden.Lines(t, "testdata/lines.jsonl") {
		var l Line
		golden.Trip(t, raw, &l)
		body := bodies[l.Kind]
		if body == nil {
			t.Errorf("no body is known for %q", l.Kind)
			continue
		}
		seen[l.Kind] = true
		b := body()
		golden.Trip(t, l.Body, b)
		if a, ok := b.(*Answer); ok && a.View != nil {
			golden.Trip(t, a.View, new(view.Answer))
		}
		all = append(all, b)
	}
	for kind := range bodies {
		if !seen[kind] {
			t.Errorf("no line has the kind %q", kind)
		}
	}
	golden.Full(t, all...)
}
