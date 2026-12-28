// Package host runs one agent: it makes sure that it is the only one on this computer and in a place where one may run, links it to
// the controller, and gives it the readers of its machines. A program that is only an agent needs this and nothing of the controller.
package host

import (
	"context"
	"errors"
	"fmt"
	"runtime"

	"github.com/FireStarsSoft/DevMachinesController/internal/agent"
	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/read"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// Version is that of the program. It is set when a release is built:
// -ldflags "-X github.com/FireStarsSoft/DevMachinesController/internal/host.Version=0.1.0".
// Build it with -trimpath: else the paths of the computer that built it stand in the program.
var Version = "dev"

// Place refuses where an agent must not run, before it connects: a second one, or one in the wrong place, would make the
// controller believe that the machine has restarted, and end its jobs. free ends the claim to be the only one.
func Place() (free func(), err error) {
	if read.InWSL() {
		return nil, errors.New("no agent runs inside WSL: the one on Windows measures it too. Start dmc agent there. For a job in WSL there is dmc run --runner here")
	}
	return onlyAgent(agentName)
}

// agentName is the same for every user of the computer.
const agentName = `Global\dmc-agent`

// Run is the agent of this computer: it measures machine for the controller that d reaches, until ctx ends or it is not wanted.
func Run(ctx context.Context, machine string, c conf.Agent, d link.Dialer, say func(string)) error {
	// The link outlives ctx, so that the agent ends first and nothing speaks into a closed connection.
	l := link.Start(context.Background(), d, wire.Hello{Proto: wire.Proto, Version: Version, Machine: machine})
	defer l.Close()
	return agent.Run(ctx, agent.Options{Link: l, Open: opener(c), Log: say})
}

// opener starts the reader of a machine. Which distribution and which disk stands in the configuration of this computer.
func opener(c conf.Agent) func(wire.Watched) (read.Reader, error) {
	return func(w wire.Watched) (read.Reader, error) {
		switch {
		case w.Kind == view.KindWSL && runtime.GOOS == "windows":
			// The disk of the configuration is a path of Windows. Without one the reader looks where Docker keeps its data.
			return read.WSL(read.Options{Distro: c.Distro})
		case w.Kind == runtime.GOOS: // the words are those of Go
			return read.Here(read.Options{Disk: c.Disk, Temp: w.Temp})
		}
		return nil, fmt.Errorf("%s is configured as %s, but its agent runs on %s", w.Name, w.Kind, runtime.GOOS)
	}
}
