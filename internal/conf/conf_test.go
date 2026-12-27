package conf

import (
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/sched"
)

// The usual times keep the rule at Timing.Late, with room for the way over the network.
func TestLateLeavesTimeForTheSigns(t *testing.T) {
	d, lost := DefaultTiming(), sched.DefaultTimes().HolderLost
	if sum := d.Beat + d.Answer + d.Late; sum >= lost {
		t.Errorf("a sign can be %v old, and commands are gone after %v", sum, lost)
	}
	if d.Late <= 2*d.Tick {
		t.Errorf("late %v is too close to a tick of %v", d.Late, d.Tick)
	}
}
