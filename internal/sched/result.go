package sched

// Code is the exit code that a command gives for a decision.
type Code int

// The codes that this package returns.
const (
	CodeOK         Code = 0
	CodeInvalid    Code = 2  // the request is wrong or incomplete, or the project has an important ticket already
	CodeImpossible Code = 3  // no runner could ever take it, or it was typed on the wrong machine
	CodeGone       Code = 4  // no such ticket or seat (any more)
	CodeHeld       Code = 5  // a command still holds the seat
	CodeReplaced   Code = 75 // the ticket still waits, but a newer command has taken the place of this one
	CodeLost       Code = 76 // the machine restarted under the job
)

// Result is the answer to one event.
type Result struct {
	Code Code
	// Reason says in a sentence why Code is not CodeOK.
	Reason string
	// Repeated: the Key of a Submit was known, and Job is the one it made then.
	Repeated bool
	// Replaced names the command that waited with Runs until this event put another one in its place. Tell it to end.
	Replaced string
	// Job is the job that the event was about, as it is now. Its Why says why it waits, or why it got its seat.
	Job Job
	// Changes lists every job that went to another phase during this event, in order.
	Changes []Change
	// Save: what must outlive a restart has changed; store the Snapshot before acting on this result.
	Save bool
}

// Change is one step in the life of a job.
type Change struct {
	ID    string
	Phase Phase
	Cause Cause // only with PhaseEnded
}

// Phase is where a job is in its life.
type Phase string

// The phases. A job in PhaseGranted, PhaseRunning or PhaseClosing has a seat.
const (
	PhaseQueued  Phase = "queued"  // waits for its turn
	PhaseParked  Phase = "parked"  // no command waits for it: keeps its place in the queue but is not let in
	PhaseGranted Phase = "granted" // has a seat; its command has not sent Hold yet, and no work was seen
	PhaseRunning Phase = "running"
	PhaseClosing Phase = "closing" // given back; ends when no work is left
	PhaseEnded   Phase = "ended"
)

// Cause is why a job ended.
type Cause string

// The causes.
const (
	CauseReleased     Cause = "released"      // given back, and no work was left
	CauseIdle         Cause = "idle"          // no holder and no work for a while
	CauseNeverStarted Cause = "never-started" // the same, and nothing had ever run
	CauseLost         Cause = "lost"          // the machine restarted or stopped
	CauseExpired      Cause = "expired"       // parked for too long
	CauseCancelled    Cause = "cancelled"
	CauseDropped      Cause = "dropped"
)

// Job is a ticket, a seat or an ended job. An ended one keeps only its names, its amounts, its times, its Cause and the
// notice about a request that was far too large.
type Job struct {
	ID            string // "j" and a number that counts the tickets of all projects: j1, j142
	Project, Name string
	Description   string // what it does, for people
	From          string // the machine it was typed on
	Important     bool
	Reason        string // why it is important

	Phase Phase
	Cause Cause
	Why   string // why it waits, or why it got this runner

	Asked          Amount // the least it needs
	CPUMax, MemMax bool
	MemSoft        int64
	Given          Amount // the size of the seat
	Used, Peak     Amount // measured now, and the highest so far
	Work           []string
	Held           bool   // a command works in the seat, or got it and is about to
	Holder         string // the command that does the work of the ticket, while it is there; the one that got the seat
	Runner         string
	Machine        string
	Position       int      // place in the queue, from 1
	Notices        []string // what the job should know, such as an overheated machine

	Containers     []string // as in Submit
	ComposeProject string

	Arrived, Granted, Started, Ended Point // zero: not yet; [Clock.Wall] gives the time of day
}

// Machine is the state of one machine.
type Machine struct {
	Name, Parent string
	Open         bool
	Why          string // why it is closed
	Total        Level  // as last measured
	Outside      Level  // used by anything that has no seat
	Held         Level  // promised to jobs here and in the machines inside
	Free         Level  // Total - reserve - Outside - Held; below zero when overdrawn

	FreeDisk int64   // bytes, as last measured
	TempC    float64 // as last measured
	Paused   bool    // by the person who runs the machines
	// PausedUntil is when the pause ends by itself; zero: it does not.
	PausedUntil Point
	Restarts    int // how often it was seen to come back with a new identity
}
