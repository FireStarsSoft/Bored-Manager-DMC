package conf

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"
)

// Pause is pause.json: the person at a computer lets no new job come to it. The command writes it, and an agent looks at it with each
// reading. As a file it outlives a restart of the agent.
//
//	{"until":"2026-12-28T04:30:00Z"}
//	{"until":null}                    until somebody resumes
type Pause struct {
	Until time.Time // in UTC; zero: until somebody resumes
}

// LongestPause is the longest one with an end. Whoever wants more pauses until resumed: an end so far away is forgotten by then.
const LongestPause = 7 * 24 * time.Hour

// pauseSlack is how far beyond the longest pause an end may lie. The clock may have been set back since the pause was written.
const pauseSlack = 24 * time.Hour

// PauseFor is a pause that begins now. It ends with a whole minute, never too early: people are told no seconds.
func PauseFor(d time.Duration, now time.Time) Pause {
	end := now.Add(d).UTC()
	until := end.Truncate(time.Minute)
	if until.Before(end) {
		until = until.Add(time.Minute)
	}
	return Pause{until}
}

// Over tells whether it has ended by itself. The clock on the wall counts, because that is what people were told.
func (p Pause) Over(now time.Time) bool { return !p.Until.IsZero() && !now.Before(p.Until) }

const (
	pauseTries = 5
	pauseAgain = 20 * time.Millisecond
)

// LoadPause reads the file at path; nil: there is none. After an error nobody knows what was wanted, so the computer counts as paused.
func LoadPause(path string, now time.Time) (*Pause, error) {
	var b []byte
	err := error(nil)
	for n := range pauseTries { // Windows does not let anybody read a file at the moment in which another one takes its place
		if n > 0 {
			time.Sleep(pauseAgain)
		}
		if b, err = os.ReadFile(path); err == nil || errors.Is(err, fs.ErrNotExist) {
			break
		}
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err // it names the path
	}
	var in map[string]json.RawMessage
	if err := json.Unmarshal(b, &in); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	until, ok := in["until"]
	if !ok {
		return nil, fmt.Errorf(`%s: "until" is missing`, path)
	}
	p := &Pause{}
	if err := json.Unmarshal(until, &p.Until); err != nil {
		return nil, fmt.Errorf("%s: until: %w", path, err)
	}
	p.Until = p.Until.UTC()
	if p.Until.After(now.Add(LongestPause + pauseSlack)) { // with a clock that was wrong, or by hand
		return nil, fmt.Errorf("%s: its end, %s, is too far away: a pause lasts at most %d days", path, p.Until.Format("2006-01-02 15:04 MST"), LongestPause/(24*time.Hour))
	}
	return p, nil
}

// ErrPauseWritten is in the error of [Pause.Save] when the pause counts all the same.
var ErrPauseWritten = errors.New("the pause is written, but a power cut could undo it")

// Save writes the file in the place of the one before. An agent that reads it at the same moment gets one of the two, never a part.
func (p Pause) Save(path string) error {
	text := []byte(`{"until":null}` + "\n")
	if !p.Until.IsZero() {
		text = fmt.Appendf(nil, `{"until":"%s"}`+"\n", p.Until.UTC().Format(time.RFC3339))
	}
	lasts, err := put(path, text)
	if err == nil && lasts != nil {
		err = fmt.Errorf("%w: %w", ErrPauseWritten, lasts)
	}
	return err
}

// EndPause takes the file away, whatever is in it. Without one there is nothing to do.
func EndPause(path string) (err error) {
	for range 100 { // Windows does not take away a file that somebody reads
		if err = os.Remove(path); err == nil || errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		time.Sleep(pauseAgain)
	}
	return err
}
