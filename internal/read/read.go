// Package read measures the machine that it runs on, and on Windows also the virtual machine of WSL. It changes nothing but the
// limits of a container, it never starts WSL, and it never puts a value into the text of a script: the loop that reads inside WSL is a
// constant, and what it needs comes as data.
package read

import (
	"context"
	"errors"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// Options say what to read. They come from the configuration on this computer.
type Options struct {
	Disk   string // with Drives it is not looked at
	Temp   bool   // look for the temperature
	Distro string // only for the virtual machine of WSL
	// Drives gives those for jobs, and is asked in each round: a change needs no new Reader. An empty list: there are
	// entries, and none can be used. nil: there is only Disk. Not for WSL.
	Drives func() []Drive
	// Saw hears what each look at them has found, also when that is the end of the round. nil: nobody wants to know.
	Saw func([]Seen)
	// Mounts is for all readers of this computer, one after the other or at once. nil: this one remembers for itself.
	Mounts *Mounts
	// Jobs gives the names of the job objects of dmc, and is asked in each round. They become the Units of Windows: nothing there lists them.
	// nil: there are none. Only for Windows itself; Linux finds its units without it.
	Jobs func() []string
}

// Round is what was read at one time. CPU is the mean of the last 5 seconds, or since the round before when that is longer ago.
type Round struct {
	Boot       string // another one after a restart
	Docker     string // identity of Docker. Always empty for Windows itself: every side gives the same, and it is that of WSL
	NoDocker   error  // why Docker could not be asked; the rest is right all the same
	Total      view.Level
	Used       view.Level
	Disk       int64 // free bytes; with Drives: of the one with the most
	DiskSize   int64 // how large that disk is, only without Drives; 0: not known
	Drives     []Seen
	TempC      float64
	Containers []Container
	Units      []Unit // whose name begins with dmc-
}

// Container is one container of Docker.
type Container struct {
	ID      string // whole
	Name    string
	Job     string // its label dmc.job
	Compose string // its compose project
	Running bool   // stopped ones have no use
	New     bool   // it has not been seen for 5 seconds, so its CPU can be far from what Use says
	// Measured: its cgroup was read. Without that Use and Limit are 0 because nobody knows them: it starts or ends just now, waits to
	// be started again, or has its cgroup in another place than usual.
	Measured bool
	Use      view.Amount
	Limit    view.Amount // 0: none, when it was measured
	OOM      int64       // how often something in it was killed for memory
}

// Unit is one unit of systemd in which something runs, or one job object of Windows.
type Unit struct {
	Name string // dmc-chat-j149.service, or dmc-chat-j149
	Use  view.Amount
}

// Errors of a round that are no fault.
var (
	ErrFirst = errors.New("the first rounds: CPU needs two that are 5 seconds apart")
	ErrOff   = errors.New("no distribution of WSL is running") // seen, not guessed
)

// Usual is the time between two rounds that the limits here and in the agent were made for. Rounds can come much faster, and what a
// machine or a job is seen to use must not follow from that. Jitter is how much earlier than due a round may come.
const (
	Usual  = 5 * time.Second
	Jitter = 500 * time.Millisecond
)

// Reader belongs to one goroutine. After any other error than the two above the next Read begins anew.
type Reader interface {
	// Read takes one round. fresh: ask Docker for its containers also when nothing seems to have changed.
	Read(ctx context.Context, fresh bool) (Round, error)
	// Limit sets what is above 0 on one container that was measured in the last round, with docker update.
	Limit(ctx context.Context, id string, to view.Amount) error
	// Killed tells whether Docker says of one container of the last round that it was killed for memory. false: also when nobody knows,
	// because the container is gone by now or Docker does not answer.
	Killed(ctx context.Context, id string) bool
	Close() error
}
