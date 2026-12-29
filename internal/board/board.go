// Package board makes the public form, a view.Answer, from what the controller knows at one moment. It reads and never changes
// anything, so it can work beside the loop that decides.
package board

import (
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/store"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// SideFormat is the number of the form of [Side].
const SideFormat = 1

// Side is what the controller stores beside the state of package sched, in the same file and the same write. Every change of it
// is stored before anything follows from it, also when sched asks for no Save.
type Side struct {
	Format int              `json:"format"`
	Jobs   map[string]Extra `json:"jobs"`  // by ID; until the line of the ended job is written
	Allow  []Allow          `json:"allow"` // given with dmc allow; those in machines.toml are not here
}

// Extra is what belongs to one job.
type Extra struct {
	Moments []view.Moment `json:"moments"` // by the wall clock; a list that has grown goes through [Shorten]
	// Old are the IDs of the containers that had a fixed name of the job before it got its seat. null: nobody has looked yet, also
	// after a restart; until then the agent is asked again, and what is there then is old.
	Old    []string `json:"old"`
	Limits []Limit  `json:"limits,omitempty"`    // set by dmc
	OOM    int64    `json:"oom_kills,omitempty"` // over all of its containers so far
}

// Limit is one that dmc has set on a container, or could not set.
type Limit struct {
	Container string      `json:"container"` // its ID
	Name      string      `json:"name"`
	Limit     view.Amount `json:"limit"`
	Error     string      `json:"error,omitempty"`
}

// Allow is a project that may use the exclusive runners of a machine.
type Allow struct {
	Machine string    `json:"machine"`
	Project string    `json:"project"`
	Until   time.Time `json:"until,omitzero"`
}

// Now is all that the controller knows at one moment. Nothing in it is changed after it was handed over.
type Now struct {
	Made    time.Time
	State   *sched.State
	Clock   sched.Clock
	Side    *Side
	Live    *Live
	Conf    *conf.Machines
	Version string // of the controller
	Started time.Time
	Trouble string
	// Untested names the machines that have a mark, see conf.Untested. It is not stored: the marks are files.
	Untested []string
}

// Live is what agents said last. It is not stored.
type Live struct {
	Agents map[string]Heard       // by the outermost machine; only those that are connected
	Parts  map[string][]view.Part // by the ID of the job
	Strays []view.Stray
	Drives map[string][]view.Drive // by machine: those of its last round; none when that was a trouble
	Sizes  map[string]int64        // by machine: how large its disk is, when its agent lists no drives and says it; from its last reading, as the free space
	Held   map[string]Held         // by the ID of the job: those of dmc run --there
	// Speeds are the lines that were tried; nil: nothing is ever measured. A Why there is only for a try that has failed. That there was no
	// try, that an agent is not there, or that it is too old to measure, the answer finds by itself. Gauges has the agents that measure
	// theirs. The controller makes a new one of the two for each change, so others can share them.
	Speeds map[Way]Speed
	Gauges map[string]bool // by the outermost machine
}

// Held is how a job of dmc run --there stands, see [view.Job]. A time that does not come is zero.
type Held struct {
	Cut, Suspends, Suspended, Ends time.Time
	Then                           *view.Held
	Drive                          *view.Drive // Name and Kind alone; nil: not known
}

// Heard is what is known of a connected agent.
type Heard struct {
	Version string
	// Outdated: it speaks a language that is too old for this controller, so its machines take no job.
	Outdated bool
	Refused  string // why its last report was not used; empty: it was
	// Computer is what it says of the one that it runs on. nil: it has not said it.
	Computer *wire.Computer
	Ping     time.Duration // to the agent and back; 0: not known
	Direct   bool          // direct connections were on there in its last report
	At       time.Time     // its last report, or when it came
}

// Past is the history. Work is kept in memory and quick; Each reads files.
type Past interface {
	Work(project, name string) (w view.Work, known bool)
	Each(k store.Kind, from, to time.Time, f func(line []byte) error) error
}
