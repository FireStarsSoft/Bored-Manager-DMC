package host

import (
	"github.com/FireStarsSoft/DevMachinesController/internal/agent"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// Held is a command of dmc run --there on this computer. Who runs the agent reads them: this package does not know the holders.
type Held = agent.Held

// objects are the names under which Windows has those of one machine. One for a machine inside this computer only waits here for what works
// there, so its object is no work of this computer.
func objects(machine string, held func() []Held) func() []string {
	if held == nil {
		return nil
	}
	return func() (names []string) {
		for _, h := range held() {
			if h.Working && h.Machine == machine {
				names = append(names, h.Unit)
			}
		}
		return names
	}
}

// stands adds how the commands of dmc run --there in these seats stand. That is known here also while the controller is not there.
func (n *Status) stands(seats []wire.Watch, held func() []Held) {
	if held == nil || len(seats) == 0 {
		return
	}
	all := held()
	for i, w := range seats {
		s, _ := agent.Stand(w, all)
		j := &n.Jobs[i]
		j.Cut, j.Suspends, j.Suspended, j.Ends = s.Heard, s.Suspends, s.Suspended, s.Ends
		j.Held = s.Held
	}
}
