// Package agent reads the machines of one computer every few seconds, finds the work of each job, and tells the controller.
package agent

import (
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/read"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// Options are what the agent works with.
type Options struct {
	Link link.Link
	// Open starts the reader of a machine. The caller adds what stands in the configuration of this computer.
	Open func(w wire.Watched) (read.Reader, error)
	Log  func(text string)
	// Trouble says why this computer shall get no new job although it can be read, one text for each reason; an empty one is none. Its
	// numbers go on. It is asked with each reading. nil: there is never one.
	Trouble func() []string
	// Show, when it is there, hears what the agent knows, whenever something in it is new. The agent waits until it returns.
	Show func(Shown)
	// Held gives the commands of dmc run --there on this computer, once in each round. nil: there can be none.
	Held func() []Held
	// Computer looks up what the computer is called and its addresses. nil: from the system.
	Computer func() wire.Computer
	// Direct tells whether direct connections are on here, once in each round. nil: they are not.
	Direct func() bool
	// Gauge measures the line to the controller. nil: that is not done.
	Gauge *Gauge
	// Clock counts from any time on, finely enough for a ping. nil: that of the system.
	Clock func() time.Duration
}

// Shown is what somebody at this computer may want to know. What is behind the pointer and in the list does not change any more.
type Shown struct {
	Seats   []wire.Watch // as the controller has said them last
	Report  *wire.Report // the last one that the controller has used; nil: none yet
	Used    time.Time    // when its answer came
	Ping    time.Duration
	Refused string // why the last one was not used; empty: it was
	// Here is what the controller has said last of the machines of this computer. nil: an older controller, which does not say it.
	Here []wire.Here
	// Offer is the newer dmc-agent at the door, as the last answer had it. The agent does nothing with it. nil: there is none.
	Offer *wire.Offer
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
