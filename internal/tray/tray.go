// Package tray is the icon of the agent in the notification area, with its menu.
//
// It is a process of its own that knows nothing by itself: it reads status.json, which the agent writes, and calls the commands of dmc-agent
// that a person could type too. When it breaks, the agent does not notice.
//
// tray.go reads, menu.go turns what was read into lines, model.go does what a line is for. What follows is different on each system.
package tray

import (
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/host"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// Status is status.json for the menu. A field that the agent does not write yet is absent, and then the menu does not speak of it.
type Status struct {
	host.Status
	Jobs []Job `json:"jobs"`
	// PausedUntil is absent when nobody has paused this computer at this computer, and null when that has no end.
	PausedUntil json.RawMessage `json:"paused_until"`
}

// Job is one with a seat here.
type Job struct {
	host.Job
	Suspended time.Time `json:"suspended,omitzero"` // since when
	Ends      time.Time `json:"ends,omitzero"`      // it is ended then, when its caller does not come back
}

// paused tells whether somebody at this computer has paused it, and until when; the zero time: there is no end.
func (s *Status) paused(now time.Time) (until time.Time, yes bool) {
	switch string(s.PausedUntil) {
	case "":
		return until, false
	case "null":
		return until, true
	}
	if json.Unmarshal(s.PausedUntil, &until) != nil {
		return time.Time{}, false
	}
	return until, now.Before(until)
}

// Seen is all that the menu speaks of.
type Seen struct {
	Status *Status // nil: no agent writes it
	Joined bool    // agent.toml names a controller. It counts only without a Status
	Newer  bool    // the status is of another format: this program is not the one that belongs to the agent

	SignIn   *bool  // it starts when this user signs in; nil: not known, and then there is no line for it
	Log      bool   // there is a log to open
	Overview bool   // dmc is set up for this user
	Page     bool   // this program has the page that connects a computer
	Self     string // what to type for dmc-agent
	Failed   string // what the last command has said, when it did not work
}

// look reads the files anew. What cannot be read just now, because somebody writes it, stays as it was, but not for longer than a status
// counts.
func (s *Seen) look(files host.Files) {
	_, b, err := host.ReadStatus(files.Status)
	n := &Status{}
	if err == nil {
		err = json.Unmarshal(b, n)
	}
	switch {
	case err == nil:
		s.Status, s.Newer = n, false
	case errors.Is(err, host.ErrFormat):
		s.Status, s.Newer = nil, true
	case errors.Is(err, host.ErrNotRunning), s.Status != nil && s.Status.Old():
		s.Status, s.Newer = nil, false
		if c, err := conf.WatchOwnAgent(files.Config); err == nil {
			s.Joined = c.HasJoined()
		} else { // it is there, and wrong. Somebody has wanted to connect
			s.Joined = true
		}
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return path != "" && err == nil
}

// clean is what the menu shows of a text from somewhere else.
func clean(text string) string { return view.Clean(text, 60) }
