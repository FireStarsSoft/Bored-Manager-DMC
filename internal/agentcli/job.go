package agentcli

import (
	"context"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/hold"
	"github.com/FireStarsSoft/DevMachinesController/internal/host"
)

// carry is dmc-agent job. Stdout has only the language of package hold.
func carry(p *program) int {
	o, err := holding(p)
	if err == nil {
		err = hold.Job(o, p.in, p.out)
	}
	if err != nil {
		return p.fail(codeAway, "%v", err)
	}
	return codeOK
}

// keep is dmc-agent hold: it keeps one command, whose record is in a folder.
func keep(p *program, args []string) int {
	if len(args) != 1 {
		return p.fail(codeWrong, "hold is started by dmc-agent job")
	}
	o, err := holding(p)
	if err == nil {
		err = hold.Hold(o, args[0])
	}
	if err != nil {
		return p.fail(codeAway, "%v", err)
	}
	return codeOK
}

func holding(p *program) (hold.Options, error) {
	files, home, err := places()
	return hold.Options{Home: home, Config: files.Config, Self: p.Self, Agent: host.Worker(files.Status), Version: host.Version, Times: hold.DefaultTimes(), Look: lookNow}, err
}

// sweep removes now and then what nobody has come for. dmc-agent job does it too, but on a computer without new jobs nobody would.
func sweep(ctx context.Context, o hold.Options) {
	for {
		hold.Sweep(o)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		}
	}
}
