// Package wire is the language between a command or an agent and the controller: one JSON object on each line, in UTF-8, over a
// socket or over stdin and stdout of the gateway.
//
//	gateway     {"t":"gate","b":{"role":"agent","machine":"linux-1"}}
//	agent       {"t":"hello","b":{"proto":1,"version":"0.1.0","machine":"linux-1"}}
//	controller  {"t":"welcome","b":{"proto":1,"version":"0.1.0","beat_ms":30000, ...}}
//	command     {"t":"hold","n":7,"b":{"id":"j142"}}
//	controller  {"t":"answer","n":7,"b":{"code":0,"job":{...},"seat":{...}}}
//
// # What both sides can count on
//
//   - Every request has one answer with the same number, and can be sent again without harm. That is what a side does that does
//     not know whether the first one arrived.
//   - The answer carries the truth. What the controller says on its own ([KindQueue], [KindSeat], [KindEnded]) only makes a wait
//     shorter: it can be lost with a connection that is half dead, and the next answer to [Wait] or [Hold] says the same.
//   - Of several connections with one name, a command's Who or an agent's machine, the newest one counts. An older one gets [Bye]. A
//     name is taken over only with the same role and from the same machine; any other connection with it is refused.
//   - The controller ends a connection on which nothing has come for the time after which a command counts as gone, and one that does
//     not take its lines. More than 100 with one key that is not the owner's get an [Answer] with code 69 and a [Bye].
//   - A kind that is not known gets an answer with code 2, and so does a line that is no message. The connection goes on. A field
//     that is not known is skipped.
//   - Text that comes over a connection is not fit for a terminal, whoever sent it. The one who shows it cleans it.
package wire

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// Proto is the number of this language. A new field, message or answer does not change it. It goes up when the other side would
// do something wrong without knowing. The controller speaks with the same number and with the one before.
const Proto = 1

// The longest line that each side takes, in bytes, without its end. A longer one is never held in memory: the answer is code 2
// and the connection ends. The one who writes keeps to it: the controller gives a page instead of a longer answer.
const (
	MostCommand = 64 << 10  // from a command
	MostReport  = 256 << 10 // from an agent
	MostAnswer  = 4 << 20   // from the controller
)

// MostItems is how many elements all lists of one line may have together. A line with more counts as too long: three bytes on the
// line, "{},", can be a whole view.Job in memory, so the length alone would let a captured controller take gigabytes from a command.
// The densest sample of an answer has 68 bytes for each element, so a real one reaches its length first.
const MostItems = 64 << 10

// MostAddresses is how many of its addresses an agent says. The controller takes no more.
const MostAddresses = 8

// Line is one line. N is the number of a request, from 1 in each connection; its answer has the same. What the controller says
// on its own has none.
type Line struct {
	Kind string          `json:"t"`
	N    int64           `json:"n,omitempty"`
	Body json.RawMessage `json:"b,omitempty"`
}

// Errors of reading a line.
var (
	ErrLong = errors.New("the line is too long")      // nothing more can be read
	ErrForm = errors.New("the line is not a message") // the next one can be read
)

// The kinds of a line, with the type of the body.
const (
	KindGate    = "gate"    // Gate, first, from the gateway
	KindHello   = "hello"   // Hello, second
	KindWelcome = "welcome" // Welcome, the answer to Hello

	// From a command.
	KindSubmit  = "submit"  // Submit
	KindWait    = "wait"    // Wait
	KindLeave   = "leave"   // One
	KindHold    = "hold"    // Hold
	KindDone    = "done"    // Done
	KindRelease = "release" // One
	KindCancel  = "cancel"  // One
	KindRead    = "read"    // Read

	// From the owner only.
	KindDrop  = "drop"  // One
	KindPause = "pause" // Pause
	KindAllow = "allow" // Allow

	// From an agent.
	KindReport  = "report"  // Report
	KindSeen    = "seen"    // Seen
	KindLimited = "limited" // Limited

	// From the controller.
	KindAnswer = "answer" // Answer
	KindQueue  = "queue"  // Queue, to a command that waits
	KindSeat   = "seat"   // Granted, to a command that waits
	KindEnded  = "ended"  // Ended, to a command that waits or holds
	KindSeats  = "seats"  // Seats, to an agent
	KindBye    = "bye"    // Bye
)

// Role is what the other side may do. The controller looks at it for every line.
type Role string

// The roles, with the kinds that each may send.
const (
	Owner Role = "owner" // all from a command and from the owner
	CI    Role = "ci"    // all from a command, only under the machine of its key
	View  Role = "view"  // read
	Agent Role = "agent" // all from an agent, for the machine of its key and those inside it
)

// Gate is the first line of every connection. The gateway writes it, not the program behind it: a key with a forced command
// fixes it.
type Gate struct {
	Role    Role   `json:"role"`
	Machine string `json:"machine,omitempty"` // of an agent and of CI: no other name is taken in Hello
	Door    bool   `json:"door,omitempty"`    // the door writes it: the agent is a dmc-agent
}

// Hello is the second line, from the program itself.
type Hello struct {
	Proto   int    `json:"proto"`
	Version string `json:"version"`
	Machine string `json:"machine"`       // where it runs
	Who     string `json:"who,omitempty"` // a random name that a command keeps for its whole life, also over new connections
}

// Welcome is the answer to Hello. A program that is too old or too new gets an Answer with code 69 and a Bye instead, except an
// agent that is too old: it stays, but its machines take no new job.
//
// Agents of 0.1.0 know only Round. They read that often, and no reader may take longer, nor all limits of a round longer than half of
// it. So an agent never gets less than 5 seconds there.
type Welcome struct {
	Proto   int       `json:"proto"`
	Version string    `json:"version"`
	Beat    int64     `json:"beat_ms"`                // send Wait or Hold this often
	Answer  int64     `json:"answer_ms"`              // without an answer for this long the connection counts as cut
	Round   int64     `json:"round_ms"`               // a command: how long a look takes; an agent: see Refresh
	Refresh int64     `json:"refresh_ms,omitempty"`   // only to an agent: read and report this often. An old controller says it as Round
	Offset  int       `json:"utc_offset_s,omitempty"` // show times of day with this offset, as view.Controller
	Watch   []Watched `json:"watch,omitempty"`
}

// Watched is a machine that the agent reads. How it does that, such as the distribution of WSL that it reads from or the path of
// the disk, stands in its own configuration: nothing from the controller becomes part of a command there.
type Watched struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`             // see view.KindLinux
	Temp   bool   `json:"temp,omitempty"`   // the temperature is needed
	Docker bool   `json:"docker,omitempty"` // a runner here has the label docker: without an answer from Docker the machine is closed
}

// From a command.
type (
	// Submit asks for a seat. The answer has the job, with a notice when it asks for far more than earlier runs used. Code 2 is also for
	// too many names (20 in a list), for a name of more than 128 bytes, and for too many jobs that have not ended: 500 in all, and for
	// CI 50 from its machine.
	Submit struct {
		Key         string      `json:"key"`  // random, one for each request
		Runs        bool        `json:"runs"` // the command does the work itself: dmc run
		Project     string      `json:"project"`
		Name        string      `json:"name"`
		Description string      `json:"description"`
		Important   bool        `json:"important,omitempty"`
		Reason      string      `json:"reason,omitempty"`
		Size        string      `json:"size,omitempty"` // s, m, l, auto; or Asked
		Asked       view.Amount `json:"asked,omitzero"`
		Runner      string      `json:"runner,omitempty"`
		Need        []string    `json:"need,omitempty"`
		Containers  []string    `json:"containers,omitempty"` // fixed names that the work uses
		Compose     string      `json:"compose_project,omitempty"`
	}

	// Wait says that the command still waits, once every beat. The answer has a Seat as soon as the work may start. While it has
	// none, the command goes on waiting, also when the job is granted already: the controller then waits for Seen.
	Wait struct {
		ID   string `json:"id"`
		Runs bool   `json:"runs"`
	}

	// Hold says that the command works in the seat: once before the work starts, which it may do after code 0, then every beat. Code 75:
	// a newer command has taken its place while the ticket waited, and may have worked already.
	Hold struct {
		ID   string `json:"id"`
		Step string `json:"step,omitempty"` // a random name for a further command in the seat; empty: the one of the ticket
	}

	// Done says that the work of the command has ended. Code 4 after a Done that may have arrived means that it had.
	Done struct {
		ID   string `json:"id"`
		Step string `json:"step,omitempty"`
		Exit *int64 `json:"exit,omitempty"` // absent: not known
	}

	// One names a job: leave, release, cancel, drop. A leave for a seat that was given while it was on its way is taken as a Done.
	One struct {
		ID string `json:"id"`
	}

	// Read asks for a view.Answer.
	Read struct {
		What    string    `json:"what"` // machines, queue, job, mine, history, curves
		ID      string    `json:"id,omitempty"`
		Project string    `json:"project,omitempty"`
		Name    string    `json:"name,omitempty"`
		Limit   int       `json:"limit,omitempty"`  // of Answer.Ended: 50 when absent, at most 200
		Before  string    `json:"before,omitempty"` // Answer.Next of the page before
		Load    bool      `json:"load,omitempty"`   // history, job: lines over time too
		From    time.Time `json:"from,omitzero"`
		To      time.Time `json:"to,omitzero"`
		// These two only for curves. Without a machine the answer has the CPU of all of them, and only for the first of view.Spans. An older
		// controller answers curves with code 2.
		Machine string `json:"machine,omitempty"` // its name or its ID
		Span    int64  `json:"span_s,omitempty"`  // Long of one of view.Spans
	}

	Pause struct {
		Machine string `json:"machine"` // its name or its ID, as in Allow
		Paused  bool   `json:"paused"`
		For     int64  `json:"for_s,omitempty"` // absent: until it is opened again
	}

	// Allow lets a project use the exclusive runners of a machine. Until is a day that a person named, so here the time of day
	// decides.
	Allow struct {
		Machine string    `json:"machine"`
		Project string    `json:"project"`
		Until   time.Time `json:"until,omitzero"` // in the past: no longer allowed
	}
)

// Answer answers every request but Hello, those of an agent too: that is how it sees that the connection is alive.
type Answer struct {
	Code        int             `json:"code"`              // the exit code that the command gives for it
	Took        int64           `json:"took_us,omitempty"` // to a report: how long the controller had it, at least 1. Without this time the rest is the way
	Reason      string          `json:"reason,omitempty"`
	Job         *view.Job       `json:"job,omitempty"`
	QueueLength int             `json:"queue_length,omitempty"` // of all jobs that wait; the place is Job.Position
	Seat        *Seat           `json:"seat,omitempty"`         // the work may start, or goes on
	Choices     []view.Choice   `json:"choices,omitempty"`      // a submit that no runner could ever take: why, for each
	Left        []view.Job      `json:"left,omitempty"`         // pause: the jobs still there
	View        json.RawMessage `json:"view,omitempty"`         // read: a view.Answer, given on by --json as it came
	Key         string          `json:"key,omitempty"`          // to a gauge of an agent
	There       string          `json:"there,omitempty"`        // to a gauge of a command: see ThereDmc
	To          string          `json:"to,omitempty"`           // likewise: the outermost machine at the other end. Absent: the controller
	Here        []Here          `json:"here,omitempty"`         // to a report: all machines of the agent, with the first one of a connection and whenever this changes
	Offer       *Offer          `json:"offer,omitempty"`        // to a report, each time for as long as there is one
}

// Offer says that the door has a newer dmc-agent for the system of that computer, and which file it is. It says nothing of where that lies or
// what to do with it: the agent knows its door, and loads nothing before a person there has said yes.
type Offer struct {
	Version string `json:"version"`
	Size    int64  `json:"size"`   // in bytes, at most MostProgram
	Sum     string `json:"sha256"` // 64 digits, with small letters
}

// MostProgram is how large a dmc-agent may be that is offered. A real one has some 15 MB.
const MostProgram = 64 << 20

// Right tells whether an offer can be one. Whether its version is newer, only the agent knows.
func (o *Offer) Right() bool {
	return o.Size > 0 && o.Size <= MostProgram && len(o.Sum) == 64 && strings.Trim(o.Sum, "0123456789abcdef") == ""
}

// Here is what the controller thinks of a machine, for whoever looks at that computer. The agent itself does nothing with it.
type Here struct {
	Machine string    `json:"machine"`
	ID      string    `json:"id,omitempty"`
	Closed  string    `json:"closed,omitempty"` // it takes no new job: the kind of the reason, as Kind of a view.Block
	Until   time.Time `json:"until,omitzero"`   // when a pause ends, if that is known
}

// Seat is what the work needs to know.
type Seat struct {
	ID      string      `json:"id"`
	Project string      `json:"project"`
	Runner  string      `json:"runner"`
	Machine string      `json:"machine"` // in the tree
	SSH     string      `json:"ssh"`     // alias to work there, or "local"
	Given   view.Amount `json:"given"`
	Why     string      `json:"why"`
}

// From the controller on its own.
type (
	// Queue: the place or the reasons changed, at most every 5 seconds.
	Queue struct {
		Job         view.Job `json:"job"`
		QueueLength int      `json:"queue_length"`
	}

	// Granted: the work may start.
	Granted struct {
		Seat Seat `json:"seat"`
	}

	// Ended: the job has ended without the command, or another one took its place.
	Ended struct {
		ID     string `json:"id"`
		Code   int    `json:"code"` // 4, 75 (replaced) or 76 (lost)
		Reason string `json:"reason"`
	}

	// Seats are all seats on the machines of the agent, in the order in which they were given: after Welcome, and whenever one of
	// them changed.
	Seats struct {
		Seats []Watch `json:"seats"`
	}

	// Bye: the controller ends the connection.
	Bye struct {
		Again  bool   `json:"again"` // it is worth trying again; not so for a connection that a newer one has replaced
		Reason string `json:"reason"`
	}
)

// Watch is a seat as the agent needs it.
type Watch struct {
	ID         string      `json:"id"`
	Project    string      `json:"project"`
	Machine    string      `json:"machine"`
	Given      view.Amount `json:"given"`
	Containers []string    `json:"containers,omitempty"`
	Compose    string      `json:"compose_project,omitempty"`
	// Look: nobody has stored yet which containers had one of these names before the seat. Say it with Seen. Until then nothing
	// belongs to the job by such a name.
	Look bool     `json:"look,omitempty"`
	Old  []string `json:"old,omitempty"` // IDs of those: they are never of this job
	// Gauge: the job waits until the line to the controller is measured. An agent asks for that at once, unless it has done it lately.
	Gauge bool `json:"gauge,omitempty"`
	// These two are only for whoever looks at that computer. An older controller does not say them.
	Name    string    `json:"name,omitempty"`   // of the job
	Started time.Time `json:"started,omitzero"` // absent: it has the seat and has not begun
}

// From an agent. The controller keeps no more of it than a real one says: see bound.go in package controller.
type (
	// Report is one round over all machines of the agent, read together.
	Report struct {
		Computer   *Computer    `json:"computer,omitempty"` // absent: an agent that does not say it
		Ping       int64        `json:"ping_us,omitempty"`  // the way of the last report and its answer, without Answer.Took; absent: not known
		Readings   []Reading    `json:"readings"`
		Troubles   []Trouble    `json:"troubles,omitempty"`    // at most one for a machine, and none for one that does not run
		NotRunning []string     `json:"not_running,omitempty"` // seen to be off, not guessed
		Works      []Work       `json:"works"`
		Strays     []view.Stray `json:"strays"`
		// Direct: direct connections are on there now, so it is worth asking for one. It is said anew each time. Absent: they are off, or an
		// agent that does not say it. It opens nothing: see view.Machine.
		Direct bool `json:"direct,omitempty"`
	}

	// Computer is the one that the agent runs on, by which people know it. It is looked up about once a minute.
	Computer struct {
		Host      string   `json:"host,omitempty"`
		Addresses []string `json:"addresses"` // IPv4, at most MostAddresses; not those that only this computer itself can reach
	}

	Reading struct {
		Machine string     `json:"machine"`
		Boot    string     `json:"boot"`
		Docker  string     `json:"docker,omitempty"` // identity of its Docker; never for a machine of the kind windows: it is that of WSL
		Total   view.Level `json:"total"`
		Used    view.Level `json:"used"`
		Disk    int64      `json:"disk_free_bytes"` // with Drives: of the one with the most free space
		// DiskSize is how large the one of Disk is, only without Drives. Absent: an older agent, or it is not known.
		DiskSize int64   `json:"disk_size_bytes,omitempty"`
		TempC    float64 `json:"temp_c,omitempty"`
		// Drives are those for jobs, the preferred ones first. Where they are on the computer is not said. Absent: an agent that has only Disk.
		Drives []view.Drive `json:"drives,omitempty"`
	}

	Trouble struct {
		Machine string `json:"machine"`
		Reason  string `json:"reason"`
	}

	// Work is what is seen of one job. LimitBy of its parts is empty.
	Work struct {
		ID    string      `json:"id"`
		Use   view.Amount `json:"use"`
		Parts []view.Part `json:"parts"`

		// Held is of a job of dmc run --there whose command works on that computer. It is about the job as it is now: one that cannot be
		// suspended has no times. An older controller skips it.
		Held *view.Held `json:"held,omitempty"`
		// Drive is likewise: the one on which its folder is, with Name and Kind alone. Absent: an older agent, or its commands work on several.
		Drive *view.Drive `json:"drive,omitempty"`
		// The rest is only of a job of dmc run --there to which nobody is connected, by the clock of its computer. A time is absent when it
		// does not come.
		Heard     time.Time `json:"heard,omitzero"`     // when its caller was heard last
		Suspends  time.Time `json:"suspends,omitzero"`  // when it will be suspended if nobody comes back
		Suspended time.Time `json:"suspended,omitzero"` // since when it is
		Ends      time.Time `json:"ends,omitzero"`      // when it will be ended then
		// Over: it was ended because nobody came back, and nothing else works in its seat. Then there are no Parts, and the seat can go. It is
		// said until the seat is gone. An older controller takes it for a job of which nothing is seen.
		Over bool `json:"over,omitempty"`
	}

	// Seen answers Look, with an empty list when there is none.
	Seen struct {
		ID         string   `json:"id"`
		Containers []string `json:"containers"` // IDs, also of stopped ones
	}

	// Limited: a limit was set on a container of the job, or could not be.
	Limited struct {
		ID        string      `json:"id"`
		Container string      `json:"container"` // its ID
		Name      string      `json:"name"`
		Limit     view.Amount `json:"limit"`
		Error     string      `json:"error,omitempty"`
	}
)
