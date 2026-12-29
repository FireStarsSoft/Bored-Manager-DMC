package cli

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/run"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// thereUntil finds out, before anything is queued, whether the command can run on the machine of its runner. It gives t the way there:
// there goes to an alias, see [desk.onward].
func thereUntil(stop <-chan os.Signal, d *desk, r request, t *run.There, there onto) (err error) {
	if !untilStopped(stop, d, func() { err = aim(d, r, t, there) }) {
		return &failure{codeAway, errors.New("stopped before the controller had said what the machine of the runner can do")}
	}
	return err
}

func aim(d *desk, r request, t *run.There, there onto) error {
	a, err := d.look(wire.Read{What: "machines"})
	if err != nil {
		return err
	}
	way := func(runner string) (link.Dialer, error) {
		dial, m, err := wayTo(a, runner, there)
		if err != nil {
			return nil, err
		}
		t.Spare = m.MinDisk
		return dial, neverFits(m, r)
	}
	t.Way = func(s wire.Seat) (link.Dialer, error) { return way(s.Runner) }
	runner := r.Runner
	switch id := cmp.Or(r.ticket, r.lease); {
	case id != "":
		b, err := d.look(wire.Read{What: "job", ID: id})
		if err != nil {
			return err
		}
		if b.Job == nil {
			return &failure{codeAway, fmt.Errorf("the controller says nothing about %s", id)}
		}
		if runner = b.Job.Only; r.lease != "" {
			runner = cmp.Or(b.Job.Runner, runner)
		}
		if runner == "" {
			return &failure{codeWrong, fmt.Errorf("--there needs a runner, and %s was queued without --runner. Queue it again with one", id)}
		}
	case runner == "":
		if runner = os.Getenv("DMC_RUNNER"); runner == "" {
			return nil // a step in a seat: the controller says where that is
		}
	}
	if !slices.ContainsFunc(a.Runners, func(x view.Runner) bool { return x.Name == runner }) {
		return nil // the controller refuses it, and names those that there are
	}
	_, err = way(runner)
	return err
}

// wayTo is the way to dmc-agent on the computer of a runner, and that computer. Of a runner in WSL that is the Windows around it.
func wayTo(a *view.Answer, runner string, there onto) (link.Dialer, *view.Machine, error) {
	i := slices.IndexFunc(a.Runners, func(r view.Runner) bool { return r.Name == runner })
	if i < 0 {
		return nil, nil, &failure{codeNever, fmt.Errorf("--there: nothing is known of the runner %s", runner)}
	}
	r := a.Runners[i]
	m := outermost(a, r.Machine)
	switch {
	case m == nil:
		return nil, nil, &failure{codeNever, fmt.Errorf("--there: nothing is known of the machine of %s", runner)}
	case withoutAgent(m):
		return nil, nil, &failure{codeNever, fmt.Errorf("--there needs dmc-agent on %s, and there is none. Leave --there out: then the command runs here, and has to go to $DMC_MACHINE by itself", m.Name)}
	case r.SSH == "" || r.SSH == "local":
		return nil, nil, &failure{codeNever, fmt.Errorf("--there: the runner %s has no ssh in the configuration of the controller, so there is no way to it", runner)}
	}
	return there(r.SSH, m), m, nil
}

// outermost is the computer around a machine.
func outermost(a *view.Answer, name string) *view.Machine {
	at := func(name string) *view.Machine {
		if k := slices.IndexFunc(a.Machines, func(m view.Machine) bool { return m.Name == name }); k >= 0 {
			return &a.Machines[k]
		}
		return nil
	}
	m := at(name)
	for range a.Machines {
		if m == nil || m.Parent == "" {
			break
		}
		m = at(m.Parent)
	}
	return m
}

// withoutAgent: only dmc-agent lists drives. Of a machine that is away or in trouble nobody knows, and then the seat waits for it.
func withoutAgent(m *view.Machine) bool {
	return len(m.Drives) == 0 && isCurrent(m)
}
