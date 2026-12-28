// Package agent reads the machines of one computer every few seconds, finds the work of each job, and tells the controller.
package agent

import (
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/read"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// Options are what the agent works with.
type Options struct {
	Link link.Link
	// Open starts the reader of a machine. The caller adds what stands in the configuration of this computer.
	Open func(w wire.Watched) (read.Reader, error)
	Log  func(text string)
	// Computer looks up what the computer is called and its addresses. nil: from the system.
	Computer func() wire.Computer
	// Clock counts from any time on, finely enough for a ping. nil: that of the system.
	Clock func() time.Duration
}

// Found is what is made of one round on one machine.
type Found struct {
	Works  []wire.Work
	Strays []view.Stray
	// Bound are the IDs of the containers that dmc may limit. Each was measured, is not known to be older than the seat, and carries
	// the label of the job, or is in the compose project made from its ID, or has a fixed name of the job that begins with the name of
	// the project.
	Bound []string
}
