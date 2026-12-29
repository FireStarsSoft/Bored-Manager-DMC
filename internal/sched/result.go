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
	CodeReplaced   Code = 75 // a newer command has taken the place of this one, while the ticket waited or in the seat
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
	// Choices say why each runner can never take the job: with CodeImpossible as the answer to a Submit.
	Choices []Choice
	// Used are the machines of a Report of which it was used, those without a reading too. With CodeInvalid it is empty, except when
	// only a machine inside has a twin: that one is missing, and what the report says of the others was used.
	Used []string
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
	CauseExpired      Cause = "expired"       // parked for too long, or it made room for a newer job: see Most in Submit
	CauseCancelled    Cause = "cancelled"
	CauseDropped      Cause = "dropped"
)

// Job is a ticket, a seat or an ended job. An ended one keeps only what it asked for, its place, its amounts, its times, its Cause
// with Exit and LostWith, and the notice about a request that was far too large.
type Job struct {
	ID            string // "j" and a number that counts the tickets of all projects: j1, j142
	Project, Name string
	Description   string // what it does, for people
	From          string // the machine it was typed on
	Important     bool
	Reason        string   // why it is important
	Only          string   // as Runner in Submit
	Need          []string // as in Submit, with the label that was added

	Phase    Phase
	Cause    Cause
	Why      string // why it waits, or why it got this runner
	Exit     *int64 // of the command, from the Done that closed the seat; nil: not known
	LostWith string // CauseLost: the machine that restarted or stopped, which may be one around Machine

	Asked          Amount // the least it needs
	CPUMax, MemMax bool
	MemSoft        int64
	Given          Amount // the size of the seat
	Used, Peak     Amount // measured now, and the highest so far
	Work           []string
	Held           bool     // a command works in the seat, or got it and is about to
	Steps          []string // the further commands in the seat, also one that was cut off as long as it may come back
	Holder         string   // the command that does the work of the ticket, while it is there; the one that got the seat
	Sign           Point    // the last sign of the Holder, or the newest one of the commands that wait; zero: there is none
	Runner         string
	Machine        string
	Position       int      // place in the queue, from 1
	Notices        []string // what the job should know, such as an overheated machine
	Overheated     bool     // its machine is far too hot: the work should stop

	Containers     []string // as in Submit
	ComposeProject string

	Arrived, Granted, Started, Ended Point // zero: not yet; [Clock.Wall] gives the time of day
	Expires                          Point // when a parked ticket ends at the latest
}

// Machine is the state of one machine.
type Machine struct {
	Name, Parent string
	Open         bool
	Why          string // why it is closed
	Closed       *Block // the same as Why, as data; nil: it is open
	Since        Point  // closed since, for whatever reasons; zero: it is open
	Read         Point  // the last reading that was used; zero: none since the start, or since a job there was dropped
	Total        Level  // as last measured
	Reserve      Level  // as configured
	Outside      Level  // used by anything that has no seat
	Held         Level  // promised to jobs here and in the machines inside
	Free         Level  // Total - reserve - Outside - Held; below zero when overdrawn

	FreeDisk int64   // bytes, as last measured
	TempC    float64 // as last measured
	Paused   bool    // by the person who runs the machines
	// PausedUntil is when the pause ends by itself; zero: it does not.
	PausedUntil Point
	Untested    bool // as configured
	Restarts    int  // how often it was seen to come back with a new identity
}
