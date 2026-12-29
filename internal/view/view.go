// Package view is the public form of what the controller knows: the JSON of the read commands and the words for people. The
// screen, the commands and other programs read nothing else.
//
// A field without a value is left out; it is never written as 0 when 0 would mean something else. Numbers are plain:
// thousandths of a thread, bytes, seconds, times of day in UTC.
package view

import (
	"fmt"
	"time"
)

// Version is the number of this format. New fields, and new words in a field with words, do not change it: a reader skips what
// it does not know. It goes up when a field changes its meaning or goes away.
const Version = 1

// Answer is what a read command prints with --json: one object on one line. A list that the command does not give is null; []
// means that there is nothing. Count ages from Made, not from the clock of the reader.
//
//	machines  Machines, Runners, Strays, Speeds; with --project also Runner.Use
//	queue     the same, and Running and Waiting: one call is enough for an overview
//	job       Job with Moments and Earlier; Running, Waiting, Machines, Runners and Speeds of the same moment
//	mine      Running and Waiting of the project, and Ended of the last 7 days
//	history   Ended and Works; with --load also Load
//
// The screen also asks for Curves, alone and more seldom than for the rest: see [Curve].
type Answer struct {
	Format     int        `json:"format"`
	Made       time.Time  `json:"made"`
	Controller Controller `json:"controller"`
	Machines   []Machine  `json:"machines"` // in the order of the configuration
	Runners    []Runner   `json:"runners"`  // likewise
	Strays     []Stray    `json:"strays"`   // work without a seat, counted as outside load
	Running    []Job      `json:"running"`  // with a seat, in the order they got it
	Waiting    []Job      `json:"waiting"`  // the queue in its order, parked ones too
	Ended      []Job      `json:"ended"`    // one page, the newest first
	EndedCount int        `json:"ended_count"`
	Next       string     `json:"next,omitempty"` // --before for the next page of Ended; absent: this is the last one
	Job        *Job       `json:"job,omitempty"`
	Works      []Work     `json:"works"`
	Load       []Load     `json:"load"`
	// Speeds are those to the controller in the order of Machines, then those between two computers. Absent: the command does not give
	// them, or a controller that does not know them. One that is not known stands here too, with its Why.
	Speeds []Speed `json:"speeds,omitzero"`
	// Curves are for charts, in the order of Machines. A machine of which nothing is known in that time is not among them. Absent: they were not
	// asked for.
	Curves []Curve `json:"curves,omitzero"`
}

// Controller is the program that answers.
type Controller struct {
	Version string           `json:"version"`
	Started time.Time        `json:"started"`
	Machine string           `json:"machine,omitempty"`    // the one it runs on, when that is one of Machines
	Trouble string           `json:"trouble,omitempty"`    // what is wrong with it, such as a full disk
	Offset  int              `json:"utc_offset_s"`         // show times of day with this offset
	Refresh int64            `json:"refresh_ms,omitempty"` // agents read and report this often; the screen begins with it
	Times   map[string]int64 `json:"times_s"`              // the limits of time in seconds, by the names in machines.toml
}

// Amount is what one job asks for or uses.
type Amount struct {
	CPU int64 `json:"cpu_milli"` // thousandths of a thread
	Mem int64 `json:"mem_bytes"`
}

// Level is an amount of every resource of a machine. Commit is only counted where Kind is windows; there an absent one is 0.
type Level struct {
	CPU    int64 `json:"cpu_milli"`
	Mem    int64 `json:"mem_bytes"`
	Commit int64 `json:"commit_bytes,omitempty"`
}

// The kinds of a machine.
const (
	KindLinux   = "linux"
	KindWindows = "windows"
	KindWSL     = "wsl-vm" // the virtual machine that all distributions of WSL share
)

// The kinds of a drive. An NVMe drive is an SSD too, only faster.
const (
	DriveNVMe = "nvme"
	DriveSSD  = "ssd"
	DriveHDD  = "hdd"
)

// Drive is one that a machine offers for jobs.
type Drive struct {
	Name string `json:"name"`
	Kind string `json:"kind,omitempty"` // see DriveNVMe; absent: not known
	Size int64  `json:"size_bytes,omitempty"`
	Free *int64 `json:"free_bytes,omitempty"`
	Gone bool   `json:"gone,omitempty"` // it is not there now, and then it has no sizes
}

// Machine is one kernel with its resources.
type Machine struct {
	Name string `json:"name"`         // win-1/wsl
	ID   string `json:"id,omitempty"` // m2: short, from the configuration; commands take it in place of the name
	// Host and Addresses are what the agent says of its computer while it is connected, so a machine inside another has none. An agent
	// may not say it: then both are absent.
	Host      string   `json:"host,omitempty"`
	Address   string   `json:"address,omitempty"`  // the one of the configuration, else the first of Addresses
	Addresses []string `json:"addresses,omitzero"` // at most 8, only IPv4

	// Lost: nothing comes from its agent. It is not connected, or has said nothing for the time after which a machine closes.
	Lost bool `json:"lost,omitempty"`
	// Ping is how long a line takes to its agent and back. Absent: Lost, an agent that does not say it, or a machine inside another.
	Ping *float64 `json:"ping_ms,omitempty"`
	// Direct: its agent says that direct connections are on there, so dmc run --there asks for one. Absent: they are off, nobody is connected,
	// an agent or a controller that does not say it, or a machine inside another.
	//
	// It gives nobody a right, and a controller that lies here gains nothing. With a false yes dmc only asks, as it did before this field: the
	// agent decides by its own agent.toml, and the ssh here takes no other server than the one whose key it knows. With a false no the data
	// goes through the controller, as it does without direct connections, and that one cannot read it.
	Direct bool `json:"direct,omitempty"`

	Parent   string    `json:"parent,omitempty"`
	Kind     string    `json:"kind"`
	Open     bool      `json:"open"`
	Closed   *Block    `json:"closed,omitempty"` // the first reason
	Since    time.Time `json:"since,omitzero"`   // closed since
	Read     time.Time `json:"read,omitzero"`    // last reading that was used; absent: none since the start, so the levels say nothing
	Total    Level     `json:"total"`
	Reserve  Level     `json:"reserve"`
	Outside  Level     `json:"outside"`
	Held     Level     `json:"held"`
	Free     Level     `json:"free"`                      // total - reserve - outside - held; below zero when overdrawn
	Disk     *int64    `json:"disk_free_bytes,omitempty"` // with Drives: of the one with the most free space
	DiskSize int64     `json:"disk_size_bytes,omitempty"` // only without Drives, which have their own; absent: its agent or the controller does not say it
	MinDisk  int64     `json:"min_disk_bytes,omitempty"`
	Drives   []Drive   `json:"drives,omitempty"` // in the order in which jobs shall take them; absent: its agent does not list them, or could not read the machine in the last round
	TempC    float64   `json:"temp_c,omitempty"`
	MaxTempC float64   `json:"max_temp_c,omitempty"`
	// Paused stands beside Closed, which gives only the first reason: of a paused machine that is silent, the silence.
	Paused      bool      `json:"paused,omitempty"`
	PausedUntil time.Time `json:"paused_until,omitzero"` // absent: until dmc resume
	// Untested likewise: dmc agent add has not seen yet that a job reaches the machine. dmc resume does not end that.
	Untested bool   `json:"untested,omitempty"`
	Restarts int    `json:"restarts"`
	Agent    string `json:"agent,omitempty"` // version of the agent that is connected
	// Update is the version that the agent should have: that of the controller. Absent: it is not older, or one of the two versions, such
	// as dev, says nothing about that; and for a machine inside another, whose agent is that of the one around it.
	Update string `json:"update,omitempty"`
	// Outdated stands only beside Update: the agent speaks a language that is too old, so the machine takes no job until it is updated.
	Outdated bool   `json:"outdated,omitempty"`
	Refused  string `json:"refused,omitempty"` // the agent is connected, but its last report was not used: why
}

// Runner is a place on one machine where jobs start.
type Runner struct {
	Name      string   `json:"name"`
	Machine   string   `json:"machine"`
	Labels    []string `json:"labels"`
	SSH       string   `json:"ssh,omitempty"`
	Exclusive string   `json:"exclusive,omitempty"`
	Allow     []Allow  `json:"allow,omitempty"`
	Use       *Use     `json:"use,omitempty"` // only with --project
}

// Allow is a project that may use an exclusive runner.
type Allow struct {
	Project string    `json:"project"`
	Until   time.Time `json:"until,omitzero"` // absent: written in the configuration
}

// Use says whether a job of a project, typed on the machine that asked, can come to a runner without asking for it by a label or by
// name. If not, Why says what is in the way, or how to ask for it; then How has the flags for that.
type Use struct {
	OK  bool   `json:"ok"`
	How string `json:"how,omitempty"` // only without OK: it comes there with these flags
	Why string `json:"why,omitempty"`
}

// Stray is work without a seat: a compose project, a container or a unit.
type Stray struct {
	Machine    string `json:"machine"`
	Name       string `json:"name"`
	Job        string `json:"job,omitempty"` // it carries the label of this job, which has no seat on this machine
	Containers int    `json:"containers"`
	Use        Amount `json:"use"`
}

// Block is one thing that stands between a ticket and a runner, or that keeps a machine closed. Why says it in a sentence; the
// other fields say it as data. The words of Kind:
//
//	duplicate off trouble silent paused resting disk no-temperature hot     why a machine is closed
//	full outside delays crowd                                               why a ticket gets no seat on an open machine
//	label exclusive approval reach size gone                                why a runner can never take it, as things are
type Block struct {
	Kind     string    `json:"kind"`
	Machine  string    `json:"machine,omitempty"`  // the one that it is about, which may be one around that of the runner
	Resource string    `json:"resource,omitempty"` // full, outside, size: threads, memory or commit; label, exclusive: the label
	Need     int64     `json:"need,omitempty"`     // full, outside, size: thousandths of a thread, or bytes
	Free     *int64    `json:"free,omitempty"`     // likewise; outside: what there is without any job
	Job      string    `json:"job,omitempty"`      // delays, crowd: the ticket ahead
	Left     []string  `json:"left,omitempty"`     // delays: the jobs that are left when that ticket fits
	Ends     time.Time `json:"ends,omitzero"`      // paused, resting: it is over then by itself
	Why      string    `json:"why"`
}

// Choice is what one runner means for a job that waits.
type Choice struct {
	Runner  string  `json:"runner"`
	Machine string  `json:"machine,omitempty"`
	Never   bool    `json:"never,omitempty"` // as things are it can never take the job
	Blocks  []Block `json:"blocks"`
	// After: when all jobs of one of these sets have ended, the job has its seat at the latest, unless the load outside grows or
	// another job gets a place first: a new one ahead of it or, while it waits for one that has run for hours, one behind it. At most
	// three sets, the smallest first. null: the end of no job helps.
	After [][]string `json:"after"`
}

// The words of Job.Phase, those of package sched.
const (
	PhaseQueued  = "queued"
	PhaseParked  = "parked" // no command waits for it: it keeps its place and lets others pass
	PhaseGranted = "granted"
	PhaseRunning = "running"
	PhaseClosing = "closing"
	PhaseEnded   = "ended"
)

// The words of Job.Result.
const (
	ResultFinished     = "finished" // exit code 0
	ResultFailed       = "failed"   // another exit code
	ResultReleased     = "released" // given back; the exit code is not known
	ResultIdle         = "idle"
	ResultNeverStarted = "never-started"
	ResultLost         = "lost"
	ResultExpired      = "expired"
	ResultCancelled    = "cancelled"
	ResultDropped      = "dropped"
)

// Job is a ticket, a seat or an ended job.
type Job struct {
	ID          string   `json:"id"`
	Project     string   `json:"project"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	From        string   `json:"from"` // the machine it was typed on
	Important   bool     `json:"important"`
	Reason      string   `json:"reason,omitempty"`
	Need        []string `json:"need,omitempty"`   // labels, with the one that was added
	Only        string   `json:"only,omitempty"`   // the runner that it named
	Phase       string   `json:"phase"`            // see PhaseQueued
	Result      string   `json:"result,omitempty"` // ended: see ResultFinished
	Exit        *int64   `json:"exit,omitempty"`   // of its command, whole also where a shell cuts it; absent: not known
	Lost        string   `json:"lost_with,omitempty"`
	Why         string   `json:"why"` // why it waits, or why it got this runner

	Asked    Amount    `json:"asked"`
	Given    *Amount   `json:"given,omitempty"`
	Used     *Amount   `json:"used,omitempty"` // absent: not measured
	Peak     *Amount   `json:"peak,omitempty"`
	Runner   string    `json:"runner,omitempty"`
	Machine  string    `json:"machine,omitempty"`
	Drive    *Drive    `json:"drive,omitempty"`     // of a job of dmc run --there that works: where it has its place, with Name and Kind alone; absent: not known
	Parts    []Part    `json:"parts"`               // what is seen of it now
	OOM      int64     `json:"oom_kills,omitempty"` // how often something in its containers was seen to be killed for memory, also in those that are gone
	Command  bool      `json:"command"`             // a command waits for it or works in it
	Sign     time.Time `json:"sign,omitzero"`       // the last one of that command
	Position int       `json:"position,omitempty"`  // in the queue, from 1

	// These four are of a job of dmc run --there to which nobody is connected. Absent: somebody is, or the time does not come.
	Cut       time.Time `json:"cut,omitzero"`       // when its caller was heard last
	Suspends  time.Time `json:"suspends,omitzero"`  // when it will be suspended if nobody comes back
	Suspended time.Time `json:"suspended,omitzero"` // since when it is
	Ends      time.Time `json:"ends,omitzero"`      // when it will be ended then
	Held      *Held     `json:"held,omitempty"`     // only of a job of dmc run --there whose command works, also while somebody is connected

	Choices    []Choice `json:"choices"`              // while it waits; in a list only of the first 100, so null does not mean that there is none
	HoldsUp    []HeldUp `json:"holds_up"`             // likewise, and among these 100; only in what a read command prints
	Notices    []string `json:"notices"`              // what the job should know, such as a request far above the use of earlier runs
	Overheated bool     `json:"overheated,omitempty"` // its machine is far too hot: stop the work
	Earlier    *Work    `json:"earlier,omitempty"`    // only as Answer.Job

	Arrived time.Time `json:"arrived"`
	Granted time.Time `json:"granted,omitzero"`
	Started time.Time `json:"started,omitzero"`
	Ended   time.Time `json:"ended,omitzero"`
	Expires time.Time `json:"expires,omitzero"` // parked: it ends then at the latest
	Waited  int64     `json:"waited_s"`         // by the count of the controller, which stands still while it is off
	Ran     int64     `json:"ran_s"`
	Moments []Moment  `json:"moments"` // the last steps, 20 with the first queued, granted and running; only as Answer.Job
}

// HeldUp is a job further back that would fit on the runner now but would delay this one.
type HeldUp struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Runner string `json:"runner"`
}

// Held says what becomes of a job of dmc run --there when nobody is connected to it, in seconds.
type Held struct {
	Suspend *int64 `json:"suspend_s,omitempty"` // it goes on for so long, and is then suspended; absent: it goes on to its end
	End     *int64 `json:"end_s,omitempty"`     // after so long suspended it is ended; absent: never
	Stays   bool   `json:"stays,omitempty"`     // without Suspend: that is because of its work, and not because of the settings of its computer
}

// PartHeld is the Kind of a command of dmc run --there that is known to work, and whose use nobody has measured, as in WSL.
const PartHeld = "held"

// Part is a container or a unit of a job.
type Part struct {
	Kind    string  `json:"kind"` // container, unit, or see PartHeld
	Name    string  `json:"name"`
	Use     Amount  `json:"use"`                 // 0 for PartHeld: not known
	Limit   *Amount `json:"limit,omitempty"`     // 0: none for that resource; absent: not known
	LimitBy string  `json:"limit_by,omitempty"`  // job, dmc; the controller fills it in, because an agent forgets it with a restart
	OOM     int64   `json:"oom_kills,omitempty"` // how often something in it was killed for memory
}

// Moment is one step in the life of a job.
type Moment struct {
	Time time.Time `json:"time"`
	What string    `json:"what"` // a phase, or: command-gone, command-back, replaced, step, step-ended
	Text string    `json:"text,omitempty"`
}

// Work sums up the earlier runs of one work: those of the last 90 days that were started.
type Work struct {
	Project string `json:"project"`
	Name    string `json:"name"`
	Runs    int    `json:"runs"`
	Failed  int    `json:"failed"`
	Lost    int    `json:"lost"`
	Asked   Amount `json:"asked"`         // the last time
	Peak    Amount `json:"peak,omitzero"` // the highest of the last five that were measured; absent: none was
	// Of the last five that ended by themselves; absent: none did.
	Shortest int64 `json:"shortest_s,omitempty"`
	Median   int64 `json:"median_s,omitempty"`
	Longest  int64 `json:"longest_s,omitempty"`
}

// Load is a line over time for one machine or one job, of at most 1,500 rows: over a long time the steps are longer.
type Load struct {
	Machine string    `json:"machine,omitempty"`
	Job     string    `json:"job,omitempty"`
	Step    int64     `json:"step_s"` // 60, 900 or a multiple of 900
	Rows    []LoadRow `json:"rows"`
}

// LoadRow is one step. Of a job there is only Used and Most.
type LoadRow struct {
	Time    time.Time `json:"time,omitzero"` // its start
	Open    float64   `json:"open"`          // part of the time that the machine was open, up to 1
	Total   Level     `json:"total,omitzero"`
	Outside Level     `json:"outside,omitzero"` // mean
	Held    Level     `json:"held,omitzero"`    // mean
	Used    Level     `json:"used"`             // by jobs with a seat, mean
	Most    Level     `json:"most"`             // highest use of all together, or of the job
	TempC   float64   `json:"temp_c,omitempty"`
}

// Curve is how a machine was used in a time that is over, for a chart: in steps of one length without a hole between them, as [Spans] says. Each
// list has one number for every step, the oldest first; -1: nothing is known of that step. It is small where [Load] has everything.
type Curve struct {
	Machine string    `json:"machine"`
	From    time.Time `json:"from"` // start of the first step. The last one ends with the last whole minute, or quarter of an hour, that is stored
	Step    int64     `json:"step_s"`
	CPU     *Taken    `json:"cpu_milli,omitempty"`
	Mem     *Taken    `json:"mem_bytes,omitempty"` // absent: only the CPU was asked for
	// Drives are those of Machine, in the same order, with those that were there in that time and are not there now behind them. The only one
	// without a name is the disk of an agent that lists no drives. Absent: as Mem, or the controller kept nothing of them then.
	Drives []DriveCurve `json:"drives,omitempty"`
}

// Taken is how much of a resource was not free. What is reserved is not counted.
type Taken struct {
	Total   int64   `json:"total"`   // the newest
	Outside []int64 `json:"outside"` // mean
	Held    []int64 `json:"held"`    // mean; -1 in the same steps as Outside
}

// DriveCurve is the free space of one drive. When it had another size before, Free is what would have been free with as much used, so that
// Size less Free is always what was used, as far as there is room for it.
type DriveCurve struct {
	Name string  `json:"name,omitempty"`
	Size int64   `json:"size_bytes"` // the newest
	Free []int64 `json:"free_bytes"` // the lowest of each step: a drive that was full for a moment is what somebody looks for
}

// Span is a time that a [Curve] can go back, and the length of its steps, in seconds.
type Span struct{ Long, Step int64 }

// Spans are all of them. The first is the one of the Overview.
var Spans = [...]Span{{3600, 60}, {6 * 3600, 180}, {24 * 3600, 900}, {7 * 24 * 3600, 3600}}

// Agents counts the computers that need an agent, and those whose agent is connected and heard. A machine inside another has none of its own.
func (a *Answer) Agents() (connected, all int) {
	for _, m := range a.Machines {
		if m.Parent != "" {
			continue
		}
		if all++; !m.Gone() {
			connected++
		}
	}
	return connected, all
}

// Gone tells whether nothing comes from the agent of the machine. A controller of 0.1.0 does not say Lost.
func (m *Machine) Gone() bool { return m.Lost || m.Agent == "" }

// Reach says in at most 6 characters how the controller reaches a machine: how long the way to its agent and back takes, "Lost", or
// "Here" for the one that the controller runs on. It is empty when that is not known, and for a machine inside another.
func (a *Answer) Reach(m *Machine) string {
	switch {
	case m.Parent != "":
		return ""
	case m.Gone():
		return "Lost"
	case m.Name == a.Controller.Machine:
		return "Here"
	case m.Ping == nil:
		return ""
	case *m.Ping < 9.95:
		return fmt.Sprintf("%.1f ms", max(*m.Ping, 0.1))
	case *m.Ping < 999.5:
		return fmt.Sprintf("%.0f ms", *m.Ping)
	}
	return fmt.Sprintf("%.0f s", min(*m.Ping/1000, 9999))
}
