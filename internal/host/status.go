package host

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// Files are those that dmc-agent has on a computer. All are for the user who runs it, and for nobody else.
type Files struct {
	Config string // agent.toml
	Key    string
	Status string // status.json
	Pause  string // pause.json, see conf.Pause
	Update string // update.json, see conf.Update
}

// StatusFormat is the number of status.json. A new field does not change it.
const StatusFormat = 1

// The states of an agent.
const (
	New  = "new"  // it has not joined, and sends nothing
	Up   = "up"   // the controller has used a report over the connection that is there now
	Lost = "lost" // it has joined, and tries to get there
)

// Status is status.json: what an agent says about itself to whoever looks at this computer. It is written when something changes and every
// 10 seconds. Why and Wrong are fit for a terminal; whoever shows other text cleans it first, see [view.Clean].
type Status struct {
	Format  int       `json:"format"`
	At      time.Time `json:"at"`
	Version string    `json:"version"`
	PID     int       `json:"pid,omitempty"` // of the process that measures
	Machine string    `json:"machine,omitempty"`
	Address string    `json:"address,omitempty"` // of the door
	State   string    `json:"state"`
	Since   time.Time `json:"since"`             // of the state; of Up: when the first report was used
	Ping    int64     `json:"ping_us,omitempty"` // only when Up
	// Speed is that to the controller, as it was measured last. Absent: nothing was tried yet.
	Speed *view.Speed `json:"speed,omitempty"`
	Why   string      `json:"why,omitempty"` // the connection is not there; or it is, and the controller does not use the last report

	Total  *view.Level `json:"total,omitempty"` // of this computer itself, without the machines inside it; absent: not measured yet
	Used   *view.Level `json:"used,omitempty"`
	Disk   *int64      `json:"disk_free_bytes,omitempty"` // of the drive with the most
	Drives []Drive     `json:"drives,omitempty"`          // for jobs, the preferred ones first; absent: not looked at yet
	Docker *bool       `json:"docker,omitempty"`          // it answers; only on Linux

	Jobs    []Job       `json:"jobs"`           // that have a seat here, as the controller has said last
	Here    []wire.Here `json:"here,omitempty"` // likewise, of this computer and the machines inside it; absent: an older controller, or none has answered yet
	Carried int         `json:"carried"`        // connections of the owner to the ssh server here, through this agent: they end with it

	// Paused: the person here lets no new job come, see conf.Pause. One that the owner has begun on the controller is not known here.
	Paused      bool       `json:"paused,omitempty"`
	PausedUntil *time.Time `json:"paused_until,omitempty"` // absent: until somebody resumes
	WrongPause  string     `json:"wrong_pause,omitempty"`  // pause.json cannot be used, and that counts as a pause until somebody resumes

	// Offer is a newer dmc-agent at the door, for as long as the controller says so. Nothing is loaded before somebody here has said yes.
	Offer *Offer `json:"offer,omitempty"`
	Loads *Loads `json:"loads,omitempty"` // somebody here has said yes, and the program cannot take its place yet

	// The controller at the other end; only when Up.
	ControllerVersion string `json:"controller_version,omitempty"`
	ControllerProto   int    `json:"controller_protocol,omitempty"`

	Update  *Renewing   `json:"update,omitempty"`  // a new version of dmc-agent that somebody here has agreed to
	Updated *conf.Tried `json:"updated,omitempty"` // how the last one has ended
	Lacks   []string    `json:"lacks,omitempty"`   // what is not as this version would set it up. dmc-agent install puts it right

	Skipped []string `json:"skipped,omitempty"`    // in agent.toml, see conf.OwnAgent
	Wrong   string   `json:"wrong_file,omitempty"` // agent.toml cannot be used as it is: the one before counts, if there was one
}

// Drive is one for jobs. The file is for this computer only, so it says where the drive is.
type Drive struct {
	view.Drive
	Folder string `json:"folder"`
	Why    string `json:"why,omitempty"` // it is gone, and what to do
}

// Job is one that has a seat on this computer or on a machine inside it.
type Job struct {
	ID      string `json:"id"`
	Project string `json:"project"`
	Machine string `json:"machine"`
	// An older controller does not say these two.
	Name    string    `json:"name,omitempty"`
	Started time.Time `json:"started,omitzero"` // absent too for one that has not begun
	// Of dmc run --there, see view.Job. The times are only there while nobody is connected to it.
	Held      *view.Held `json:"held,omitempty"`
	Cut       time.Time  `json:"cut,omitzero"`
	Suspends  time.Time  `json:"suspends,omitzero"`
	Suspended time.Time  `json:"suspended,omitzero"`
	Ends      time.Time  `json:"ends,omitzero"`
}

// mostAge is how old a status may be. An agent at work writes a new one long before.
const mostAge = 30 * time.Second

// Old tells whether the agent that has written this would have written another one since.
func (s *Status) Old() bool {
	age := time.Since(s.At)
	return age > mostAge || age < -mostAge
}

// ErrNotRunning is what [ReadStatus] says when no agent writes the file.
var ErrNotRunning = errors.New("the agent does not run")

// ErrFormat is in its error for a file that this program cannot read.
var ErrFormat = errors.New("the agent that runs is of another version")

// ReadStatus returns what the agent of this user says, with the bytes as they are in the file.
func ReadStatus(path string) (*Status, []byte, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, ErrNotRunning
	}
	if err != nil {
		return nil, nil, err
	}
	s := &Status{}
	if err := json.Unmarshal(b, s); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	if !s.At.IsZero() && s.Old() { // whatever its format is. One without a time is judged by that
		return nil, nil, ErrNotRunning
	}
	if s.Format != StatusFormat {
		return nil, nil, fmt.Errorf("%s has format %d, and this program knows format %d: %w", path, s.Format, StatusFormat, ErrFormat)
	}
	if s.Old() {
		return nil, nil, ErrNotRunning
	}
	return s, b, nil
}

// write replaces the file. On Windows that fails while somebody reads it.
func (s *Status) write(path string) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	half := path + ".tmp"
	if err := os.WriteFile(half, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(half, path)
}
