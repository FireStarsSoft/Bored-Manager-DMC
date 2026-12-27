// Package sched holds the rules that decide which heavy job may start on which machine, and the life of a request from
// the queue to the end of its seat.
//
// The package is pure. It reads no clock, opens nothing and starts no goroutine. A caller keeps one [*State], and gives
// each thing that happened, with the moment it happened, to [State.Apply]. The answer is a new State and a [Result] that
// says what was decided and why. The old State is never changed, so a caller can store the new one first and drop it
// when storing fails:
//
//	next, res := state.Apply(clock.At(time.Now()), event)
//	if res.Save {
//		if err := store(next.Snapshot()); err != nil {
//			return err // state is still the truth
//		}
//	}
//	state = next
//
// # Words
//
// A machine has resources. A machine can lie inside another one, such as a virtual machine in its host; a job in the
// inner machine then counts in both. A runner is a place on one machine where jobs start; it has labels and no resources
// of its own.
//
// A request that waits is a ticket. When it is let in, it becomes a seat (a lease) with the same ID. The package gives the ID:
// "j" and a number from one count for all projects, never used twice. A seat ends when the work is seen to have ended, never
// because time ran out. No event stops, pauses or squeezes a running job.
//
// # The rules in short
//
//   - One queue. An important ticket is placed as if it had come one hour earlier.
//   - A ticket is let in when its machine and every machine around it are open, when it fits on all of them, and when it
//     cannot delay a ticket ahead of it, whatever order the running jobs end in. A parked ticket, and one whose machine has been
//     closed for [Times.ClosedDoor], holds up nobody.
//   - A job that has run for hours is expected to stay, so nobody keeps places free behind it, until the ticket that waits
//     for it has waited for days.
//
// # Time
//
// Order, ages and limits count on one line that belongs to the caller. A moment on it is a [Point], not a time of day. The line
// goes on with the monotonic clock while the caller runs and stands still while it does not, so nobody can change an age by
// setting the wall clock. Its last moment is part of the [State.Snapshot]. A caller makes its points like this:
//
//	state, err := sched.Restore(config, stored) // or New
//	clock := sched.StartClock(state.Now(), time.Now())
//	...
//	state.Apply(clock.At(time.Now()), event)
//
// To show a point to people, use clock.Wall(job.Arrived, time.Now()). A point from before the last start of the caller is shown
// too late by the time that the caller was off, so store the time of day beside it where the exact one matters. Nothing here
// decides by a time of day. The end of a [Pause] is a point too: clock.At(time.Now()).Add(2*time.Hour).
//
// A restart takes the line back to the last Snapshot that was stored. [Result.Save] comes at least every 5 minutes, also when
// there is no ticket and no seat, so that is the most that an age or a [Pause] with an end can lose.
//
// Limits are looked at only inside Apply, so send a [Tick] every few seconds when nothing else happens. A moment earlier than
// the last one counts as the last one.
//
// A State is safe for reading from several goroutines. Apply reads it too, so only the choice of the next State has to be
// made by one goroutine at a time.
//
// # Left to the caller, for now
//
//   - Which containers belong to a job. The caller lists its work in [JobReading], and leaves out containers that are older
//     than the seat, also when they have the name of the job.
//   - Telling the command that got the seat ([Job.Holder]) and the one that was replaced ([Result.Replaced]).
//   - Two connections of one agent. Use only the newest one, and drop what the older one still sends.
//   - Its own pauses. Before each event, look at the age of the State: clock.At(time.Now()).Sub(state.Now()). It grows while the
//     caller stands still, and while nothing can be stored. Above a limit of the caller, such as 35 seconds, go on as after a
//     restart: [Restore] from the [State.Snapshot], and a new clock from its [State.Now]. Otherwise the first event counts every
//     command as gone whose last sign is older than [Times.HolderLost], before a sign that already waits can be read. The limit, the
//     time between two signs and the longest time that one is under way must together be less than HolderLost. On Linux the monotonic
//     clock stands still while the computer sleeps, and the age does not grow: there only the wall clock shows it.
//
// # What always holds
//
// Each line names the tests that hold it. A change that breaks one of them is wrong, whatever else it improves.
//
//   - No place is given away twice: when a job gets its seat, the real use of all jobs, the highest outside memory and the mean of
//     the outside threads in the last minutes leave the reserve free, also after gaps in the readings, drops and restarts
//     (TestTruth). The same holds after wrong names, but only of machines that have their own agent, and only when two say the same
//     at one time or the name is corrected (TestTruth, TestSequences). A machine inside is read by the agent of the outer one, under
//     one key. Two outermost machines whose agents swap names are not detected. After a gap longer than [Times.LoadWindow] or a
//     restart of the caller the older readings are gone: then only those since count, at least [Times.WarmAgent] of them, and a load
//     that stays low for longer than that is believed.
//   - A mistake with names is over when it is corrected: a machine whose agent speaks under its own name is open some minutes
//     later, whatever was said before (TestNames).
//   - A restart of the caller never allows a command what was refused before it (TestRestart).
//   - The wall clock changes no decision (TestClock, TestTheTimeOffDoesNotCount).
//   - A ticket gets a seat only on an open machine where it fits, there and on every machine around, and only when it delays no
//     ticket ahead of it in any order in which the jobs can end (TestDoorAgainstEveryOrder, TestRandomStories). By intention this
//     leaves out tickets that are parked or whose machine has been closed for [Times.ClosedDoor], and the end of jobs older than
//     [Times.LongRun] until the ticket ahead has waited for [Times.LongWait].
//   - A ticket that could have a seat by these rules does not wait (TestRandomStories). By intention there is one more reason to
//     wait: more than 16 jobs and tickets would have to be tried in every order for a ticket ahead of it.
//   - Silence ends no seat: a job ends only after readings without work on a machine that is heard, by a restart or stop of the
//     machine, or by [Drop] (TestRandomStories).
//   - At most one command does the work of a ticket, and at most one works in each step. One that was replaced while the ticket waited,
//     or that had the seat and was followed by another one, never does (TestRandomStories).
//   - A request ends no job of others: only a parked ticket that came with a share, as described at Most in [Submit], and only when the
//     new one is taken (TestRandomStories, TestSequences).
//   - What [Choice] gives as After is enough: when the jobs of one set have all ended before the next event, and nothing else has
//     changed, the ticket has its seat at that event. When they end one by one, a ticket behind it can get in first, as long as a job
//     older than [Times.LongRun] is in the way. A set can hold a job that was not needed (TestRandomStories, TestSequences).
//   - What must outlive a restart is announced by [Result.Save] (TestRandomStories, TestSequences).
//   - Apply and Reconfigure leave the old State as it was (TestTheOldStateStays, TestRandomStories), and so does
//     [State.Choices] (TestChoicesChangeNothing, TestRandomStories).
//   - A report that cannot be true changes nothing (TestSequences).
//   - A damaged Snapshot is refused, or gives a State that works (TestDamagedSnapshot).
//   - The list of ended jobs has a limit in time and in number (TestEndedJobsAreForgotten, TestOnlySoManyEndedJobs).
//
// # What can happen
//
// These are the events that a caller, an agent, a command or a person can really cause, and where the answer is. Something that
// is not here is either impossible or missing here; add it before writing a rule for it.
//
// The caller:
//
//   - It stops, also without warning, and starts again from a Snapshot that is minutes old: [Restore].
//   - It goes on from an older Snapshot, or from none, and jobs were given IDs since: [State.SkipTo].
//   - It cannot store a Snapshot: it goes on from the old State, as shown at the top. That one gets older meanwhile; see above.
//   - The wall clock is set, or was wrong at the start: [Clock].
//   - It starts with other machines, reserves, limits or runners: [Restore]. While it runs, only the runners can change:
//     [State.Reconfigure].
//   - It sends nothing for a while, or stands still: all limits that have passed meanwhile count at the next event; see
//     above for how it keeps the seats.
//
// An agent, and its machines:
//
//   - It says nothing, or cannot read one of its machines: a machine without a usable reading for longer than [Times.Stale] takes
//     no job, and rests for [Times.WarmAgent] when one comes, whatever the reason was. The first reading ever, and the first one
//     after a restart of the caller, count as such too. Its seats stay.
//   - It connects again: without such a gap that brings no rest. It has two connections: see above.
//   - It is too old, or finds another reason against a machine that it can read: [Trouble]. The seats stay.
//   - A machine restarts, or another one speaks under its name: [Report].
//   - Two machines are one, or say so: [Report].
//   - A machine inside is off: after two such readings in a row its jobs are lost. One that is up but cannot be read keeps them:
//     [Report].
//   - It sends what cannot be true, or a name that nobody knows: [Report].
//   - The size of a machine changes, with a restart or without one: the newest reading counts. When it is smaller, its seats stay,
//     and a ticket that can never fit stays too and says why.
//   - A machine has too little disk, is too hot, or its temperature is not known: it takes no job, and its jobs go on; see
//     [MachineConfig]. Jobs on one that is far too hot are told in [Job.Notices].
//   - Outside load grows after a job was let in, or a job uses more than it asked for: nobody is stopped. The larger one of request
//     and use counts, and nobody new is let in where [Machine] has less than nothing free.
//
// A command:
//
//   - It is killed, sleeps or loses its connection: after [Times.HolderLost] it counts as gone. Its ticket is parked after
//     [Times.Grace]; its seat stays while work is seen, and for [Times.Idle] after that.
//   - It comes back late, and another one has its place: [Wait] for a ticket, [Hold] for a seat.
//   - It asks for job after job and leaves them all behind, such as cancelled runs of CI: Most in [Submit].
//   - It ends without having worked, or twice: [Done].
//   - It asks again with the same Key, or from another machine: [Submit], [Wait].
//   - It asks for a seat that no command holds, and perhaps never uses it: the seat ends when there was neither a step nor visible
//     work for [Times.Idle]; see Runs in [Submit].
//   - It, or a person, gives a seat back, takes a ticket out of the queue, or stops waiting: [Release], [Cancel], [Leave].
//   - The first one ends while a step still works or was cut off: the seat closes when the step has ended, or did not come back
//     within [Times.Idle].
//
// The person who runs the machines:
//
//   - They close a machine, with or without an end: [Pause].
//   - They end a job by hand although its work goes on: [Drop].
//   - They approve a project, or take that back, while a ticket waits: [State.Reconfigure]. The ticket stays and says why it waits.
package sched
