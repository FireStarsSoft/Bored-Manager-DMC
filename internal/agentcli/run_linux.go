package agentcli

import (
	"context"

	"github.com/FireStarsSoft/DevMachinesController/internal/host"
)

// guarded has nothing to do here: systemd starts the service again.
func guarded(p *program) int { return serve(p) }

// record has nothing to do: the journal keeps what a service says.
func record(say func(string), _ host.Files) func(string) { return say }

// beside has nothing to do: the desktop starts the icon.
func (p *program) beside(context.Context, func(), host.Files, func(string)) (gone func()) {
	return func() {}
}
