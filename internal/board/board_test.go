package board

import (
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/golden"
	"github.com/FireStarsSoft/DevMachinesController/internal/sched"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

func TestTheSideStays(t *testing.T) {
	var s Side
	golden.Trip(t, golden.File(t, "testdata/side.json"), &s)
	if s.Format != SideFormat {
		t.Errorf("format %d, want %d", s.Format, SideFormat)
	}
	if s.Jobs["j150"].Old != nil || s.Jobs["j142"].Old == nil {
		t.Error("nobody has looked, and there was nothing, must not become the same")
	}
	golden.Full(t, s)
}

// The two packages must not know each other, so nothing else would notice when their words drift apart.
func TestTheWordsAreThoseOfSched(t *testing.T) {
	for word, want := range map[string]string{
		view.PhaseQueued: string(sched.PhaseQueued), view.PhaseParked: string(sched.PhaseParked), view.PhaseGranted: string(sched.PhaseGranted),
		view.PhaseRunning: string(sched.PhaseRunning), view.PhaseClosing: string(sched.PhaseClosing), view.PhaseEnded: string(sched.PhaseEnded),
		view.ResultReleased: string(sched.CauseReleased), view.ResultIdle: string(sched.CauseIdle), view.ResultLost: string(sched.CauseLost),
		view.ResultNeverStarted: string(sched.CauseNeverStarted), view.ResultExpired: string(sched.CauseExpired),
		view.ResultCancelled: string(sched.CauseCancelled), view.ResultDropped: string(sched.CauseDropped),
	} {
		if word != want {
			t.Errorf("view says %q, sched says %q", word, want)
		}
	}
}
