// Package store keeps files in one folder: the state, which is always written whole, and lines that are only added.
package store

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// Format is the number of the form of [Saved]. What is inside Sched and Side has its own.
const Format = 1

// Saved is the state: what package sched stores and what the controller keeps beside it, always from the same moment.
type Saved struct {
	Format  int             `json:"format"`
	Program string          `json:"program"` // version of the program that wrote it
	Time    time.Time       `json:"time"`
	Sched   json.RawMessage `json:"sched"`
	Side    json.RawMessage `json:"side"`
}

// Errors of opening and loading.
var (
	ErrBusy    = errors.New("another controller works in this folder")
	ErrDamaged = errors.New("the stored state is damaged or gone") // also: there are lines of jobs but no state
)

// Kind is a sort of line. Each has its own files and is kept for its own time.
type Kind string

// The kinds of a line, with its type.
const (
	Jobs     Kind = "jobs"    // view.Job, when it has ended; a file a month, 90 days. After a step back one ID can be there twice: the last counts
	Events   Kind = "events"  // Event; a file a day, 90 days
	Minutes  Kind = "minute"  // Load of one minute; a file a day, 14 days
	Quarters Kind = "quarter" // Load of 15 minutes; a file a month, 90 days
)

// Event is something that happened: a step in the life of a job, a command of the owner, a start or an end.
type Event struct {
	Time    time.Time `json:"time"`
	What    string    `json:"what"` // a word of view.Moment, or: start, stop, agent, agent-gone, pause, resume, allow, drop
	Job     string    `json:"job,omitempty"`
	Machine string    `json:"machine,omitempty"`
	Project string    `json:"project,omitempty"`
	From    string    `json:"from,omitempty"` // a command: the machine that it was typed on
	Role    string    `json:"role,omitempty"` // likewise: see wire.Role
	Text    string    `json:"text,omitempty"`
}

// Load is one step of the lines over time: of every machine by its name, and of every job with a seat by its ID.
type Load struct {
	Time     time.Time               `json:"time"` // its start; the Time of the rows is left empty
	Machines map[string]view.LoadRow `json:"machines"`
	Jobs     map[string]view.LoadRow `json:"jobs"`
	// Drives are those of each machine, with the lowest Free of that time, and without Kind: a drive that was gone all the time is not among them,
	// and one without a name is the disk of an agent that lists none. Absent: lines of an older controller, or no size was known.
	Drives map[string][]view.Drive `json:"drives,omitempty"`
}
