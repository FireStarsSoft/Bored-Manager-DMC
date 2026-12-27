package sched

// Event is something that happened. The types in this file are the only events.
type Event interface{ apply(*turn) string }

// Size is a ready-made request.
type Size string

// The sizes. SizeAuto takes the highest CPU and 1.5 times the highest memory seen in earlier runs of the same work (the same
// Project and Name), and SizeM for what is not known. More than SizeL is refused with CodeInvalid: the caller has to state the
// amounts then.
const (
	SizeS    Size = "s" // 2 threads, 2 GiB
	SizeM    Size = "m" // 8 threads, 6 GiB
	SizeL    Size = "l" // 12 threads, 12 GiB
	SizeAuto Size = "auto"
)

// Submit asks for a seat. The command that sends it also waits, as if it had sent [Wait]. With a Key seen before it makes
// no second ticket: it is then a [Wait] for the job that the Key made the first time, with the answers of a Wait. Only for
// a job that has ended the answer is CodeOK with that job.
//
// Codes: [CodeOK], [CodeInvalid], also when there are too many jobs already, [CodeImpossible] with [Result.Choices], and those of
// [Wait] for a Key seen before.
type Submit struct {
	// Key is made up by the caller, one per request. The same Key never makes a second ticket.
	Key string
	// Who names the command that waits, From the machine it was typed on. No two commands may have the same name.
	Who, From string
	// Runs: the command starts the work itself and holds the seat meanwhile (`dmc run`). Without it the seat has no holder
	// and lives by the work that is seen (`dmc lease`).
	Runs bool

	// Project is a name of 1 to 16 small letters, digits and "-". It starts with a letter and does not end with "-".
	Project string
	// Name says which work it is, and is the same for every run of it: the history is grouped by Project and Name. 1 to 24
	// small letters, digits, ".", "_" and "-", with a letter or a digit first. What changes from run to run, such as a commit
	// or a date, belongs in the Description.
	Name string
	// Description tells people what the job does, in any language: one line of 1 to 200 characters, without control and
	// format characters, which also rules out emoji that are joined from several. Space around it is dropped. It decides
	// nothing.
	Description string
	Important   bool
	// Reason says why it is important, under the rule of the Description. It is looked at and kept only for an important job.
	Reason string

	// Size, or CPU and Mem.
	Size Size
	// Peak is the most that earlier runs of the same work used. Only for SizeAuto; zero when there were none.
	Peak     Amount
	CPU, Mem int64
	// CPUMax, MemMax: take as much as is free and delays nobody. CPU and Mem are then the least that will do.
	CPUMax, MemMax bool
	// MemSoft is the usual use, for the memory limit of a container. It does not make the seat smaller.
	MemSoft int64

	// Runner names one runner. Empty: any that has the labels in Need. Without a runner and without "windows" in Need,
	// "linux" is added.
	Runner string
	Need   []string

	// Containers and ComposeProject are fixed names that the work uses instead of names made from the ID. The caller
	// recognises the work by them; this package only keeps them. At most 20, and no name longer than [LongestName], as in Need.
	Containers     []string
	ComposeProject string

	// Most is the share of the queue for a command that the caller trusts less than others: so many jobs from the machine From that were
	// all asked for with a share may wait or have a seat. Jobs that came without one, such as those of people there, are not counted.
	// 0: only the limit of 500 for all together counts.
	//
	// When the share is full, the oldest parked ticket among those jobs ends as CauseExpired and this one is taken; with none
	// parked it is refused. At the limit for all it is the same, and a request without a share then ends the oldest parked ticket
	// that came with one, from any machine. A request that is refused, or whose Key was seen before, ends nothing.
	Most int
}

// Wait says that a command waits for a ticket. Send it when the command starts and then every 30 seconds. A parked ticket
// goes back to its old place in the queue. For a job that has its seat already it answers CodeOK, and from the command in the
// seat it counts as a sign of life, like [Hold]. A seat that is closing answers CodeGone.
//
// At most one command with Runs waits for a ticket. A new one takes the place of the older one, which is named in
// [Result.Replaced] and must be told: it ends without having run anything. If it asks again it gets CodeReplaced, also when the
// ticket has become a seat and nobody is there: the newer one may have worked. Once a command works in the seat, or is about to,
// another one with Runs gets CodeHeld. The one that a new holder followed gets CodeReplaced too: see [Hold].
//
// Codes: [CodeOK], [CodeImpossible] when typed on another machine than the one the ticket came from, [CodeInvalid]
// without Who, [CodeHeld], [CodeReplaced], [CodeGone], [CodeLost].
type Wait struct {
	ID, Who, From string
	Runs          bool // as in Submit
}

// Leave says that a command no longer waits. A name that is not waiting changes nothing.
//
// Codes: [CodeOK], [CodeGone], [CodeLost].
type Leave struct{ ID, Who string }

// Hold says that a command works in the seat. Send it before the work starts, start the work only when the answer is
// CodeOK, and send it again every 30 seconds. The first one makes a granted job a running one.
//
// Who names the command. Step is empty for the one that does the work of the ticket, and a name for every further command
// in the same seat. A command whose connection was cut simply sends Hold again. While one is there, another Who for the
// same Step gets CodeHeld. A restart of the caller counts as a sign of every command that was there, those of steps too, so they
// have [Times.HolderLost] from then on to come back. A seat that is closing takes no new holder. A command that was replaced while
// the ticket waited gets CodeReplaced; see [Wait]. So does one that had the seat, was gone, and was followed by another one: from
// then on it cannot come back, also when nobody is there. If it works all the same it goes on without the seat, and its end
// changes nothing.
//
// No Reason of any answer has the Who of a command: with it somebody else could end the work of that one.
//
// Codes: [CodeOK], [CodeImpossible] when typed on another machine, [CodeInvalid] without Who, for a ticket that still waits or with
// 1,000 further commands in the seat, [CodeHeld], [CodeReplaced], [CodeGone], [CodeLost].
type Hold struct{ ID, Who, Step, From string }

// Done says that a command in the seat has ended. The end of the first command (empty Step) closes the seat; it is free
// when no further command and no visible work is left. The end of a step closes nothing. The end of a command that is not
// the one in the seat, or in the step, changes nothing, also when nobody ever was; [Release] gives such a seat back.
//
// Codes: [CodeOK], [CodeInvalid] without Who or for a ticket that still waits, [CodeHeld] when another command works
// there, [CodeGone], [CodeLost].
type Done struct {
	ID, Who, Step string
	Exit          *int64 // of the command; nil: not known. Kept only when this Done closes the seat
}

// Release gives a seat back that no command holds.
//
// Codes: [CodeOK], [CodeHeld] while a command holds it, [CodeInvalid] for a ticket that still waits, [CodeGone],
// [CodeLost].
type Release struct{ ID string }

// Cancel takes a ticket out of the queue.
//
// Codes: [CodeOK], [CodeInvalid] when it has its seat already, [CodeGone], [CodeLost].
type Cancel struct{ ID string }

// Drop ends a ticket or a seat at once, whatever still runs. After a seat, its machine and every machine around it take no new
// job for [Times.WarmDrop], and their load is measured from the start again: what the work still uses is then outside load.
// Only the person who runs the machines should send it.
//
// Codes: [CodeOK], [CodeGone], [CodeLost].
type Drop struct{ ID string }

// Pause closes a machine to new jobs, or opens it again. Jobs on it keep running. It outlives a restart of the caller.
//
// Codes: [CodeOK], [CodeInvalid] when the machine is not configured, or when Until has passed already.
type Pause struct {
	Machine string
	Paused  bool
	// Until ends the pause by itself. Zero: it lasts until the next Pause. The time during which the caller does not run does
	// not count, as for every limit.
	Until Point
}

// Tick lets time pass.
type Tick struct{}

// Report is one round of readings by the agent of an outermost machine: that machine, the machines inside it, and the
// jobs on all of them, read together. A report about a machine that is not configured, or that belongs to another agent,
// is refused as a whole ([CodeInvalid]) and changes nothing, and so is one with an amount that no machine has.
//
// While two machines report one identity, they are one machine that is configured twice, or an agent runs in the wrong place.
// Both are closed, what is reported of them is not used, and the answer is CodeInvalid. It is over when one of them reports
// another identity, or nothing for [Times.Stale]. Not being used, their readings leave a gap like any other: see [Times.WarmAgent].
//
// Otherwise a new identity always means that the machine has restarted: its jobs end as lost. So an agent that speaks under the
// name of another machine, while the agent of that machine is silent, ends jobs that still run. Their places are not given away
// twice by that, because the machine rests for [Times.WarmBoot] and their work is measured as outside load meanwhile. The caller
// has to make sure of the names, for example by one key for each agent.
type Report struct {
	// Machine is the outermost machine that the agent runs on.
	Machine string
	// NewConnection: the first report since the agent connected.
	NewConnection bool
	// Readings of the machines. One that is up but could not be read is left out.
	Readings []Reading
	// Troubles say why machines take no new job although they are up: one that could not be read, or one that was read
	// but shall not be used, for example because its agent is too old. Each holds until the next report.
	Troubles []Trouble
	// NotRunning lists inner machines that the agent has seen to be off.
	NotRunning []string
	// Jobs seen on the machines in Readings. A seat that is not listed has no visible work.
	Jobs []JobReading
}

// Trouble is a reason, found by the agent or the caller, to keep a machine closed. Its seats stay.
type Trouble struct{ Machine, Reason string }

// Reading is what was measured on one machine.
type Reading struct {
	Machine string
	// Boot changes when the machine restarts. No two machines have the same.
	Boot string
	// Docker is the identity of the container service, if it was read. No two machines have the same.
	Docker string
	// Total and Used have a Commit only on a machine with CountCommit. A size with one for any other machine comes from the
	// agent of another machine, and is refused.
	Total, Used Level
	FreeDisk    int64 // bytes
	TempC       float64
}

// JobReading is what was measured of one job.
type JobReading struct {
	ID  string
	Use Amount
	// Work names what is running for the job: containers, units. Empty: nothing.
	Work []string
}
