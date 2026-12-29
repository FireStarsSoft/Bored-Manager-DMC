package conf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"time"
)

// Program is one version of dmc-agent for this system: exactly one file, and not every file that calls itself so.
type Program struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"` // in small letters
}

// Update is update.json, beside pause.json: which new dmc-agent somebody at this computer has agreed to, and how the last one ended. The
// command, the agent and the program that changes the file write it, each with [ChangeUpdate].
type Update struct {
	Agreed *Agreed `json:"agreed,omitempty"` // nil: nobody waits for anything
	Last   *Tried  `json:"last,omitempty"`   // nil: none was tried yet
	// Broken are the programs that did not work here, the last one at the end. They are not offered again. Somebody can still name one.
	Broken []Program `json:"broken,omitempty"`
}

// Agreed is a yes to one file. It ends when it was used once, after [LongestWait], when the agent starts again, and with a cancel.
type Agreed struct {
	Program
	At time.Time `json:"at"`
	// Load is how large its file at the door is, from where the agent loads it. 0: it lies here already.
	Load int64 `json:"load,omitempty"`
	// Begun is when the agent has started what changes the file. From then on that one ends it; zero: it waits.
	Begun time.Time `json:"begun,omitzero"`
}

// Tried is how one ended.
type Tried struct {
	Program
	At     time.Time `json:"at"`
	Done   bool      `json:"done,omitempty"` // it is in place
	Why    string    `json:"why,omitempty"`  // it is not
	Broken bool      `json:"broken,omitempty"`
}

// LongestWait is how long an agent waits with a new program until nothing runs on its computer.
const LongestWait = 24 * time.Hour

// clockSlack is how far in the future a yes may lie before the clock counts as set back. Then nobody can tell how old it is.
const clockSlack = time.Minute

// Over tells whether it does not count any more. The clock on the wall counts, because that is what people were told.
func (a Agreed) Over(now time.Time) bool {
	age := now.Sub(a.At)
	return age >= LongestWait || age < -clockSlack
}

// mostBroken is how many programs that did not work are remembered.
const mostBroken = 20

// End writes down how the program ended to which somebody had agreed. Without such a yes nothing happens.
func (u *Update) End(now time.Time, why string, broken bool) {
	if u.Agreed == nil {
		return
	}
	p := u.Agreed.Program
	u.Last = &Tried{Program: p, At: now.UTC().Truncate(time.Second), Done: why == "", Why: why, Broken: broken && why != ""}
	u.Agreed = nil
	if !u.Last.Broken && !u.Last.Done {
		return
	}
	u.Broken = slices.DeleteFunc(u.Broken, func(b Program) bool { return b == p })
	if u.Last.Broken {
		u.Broken = append(u.Broken, p)
		u.Broken = u.Broken[max(0, len(u.Broken)-mostBroken):]
	}
}

// LoadUpdate reads the file at path. Without one there is an empty Update. After an error nobody knows what was agreed to, so nothing was.
func LoadUpdate(path string) (Update, error) {
	var b []byte
	var err error
	for n := range pauseTries { // as LoadPause
		if n > 0 {
			time.Sleep(pauseAgain)
		}
		if b, err = os.ReadFile(path); err == nil || errors.Is(err, fs.ErrNotExist) {
			break
		}
	}
	if errors.Is(err, fs.ErrNotExist) {
		return Update{}, nil
	}
	if err != nil {
		return Update{}, err // it names the path
	}
	var u Update
	if err := json.Unmarshal(b, &u); err != nil {
		return Update{}, fmt.Errorf("%s: %w", path, err)
	}
	return u, nil
}

// ChangeUpdate lets change work on what is in the file and writes it back, while nobody else does so. When change says no, the file stays as
// it is. A file that cannot be understood begins anew.
func ChangeUpdate(ctx context.Context, path string, change func(*Update) bool) (Update, error) {
	unlock, err := LockOwnAgent(ctx, path)
	if err != nil {
		return Update{}, err
	}
	defer unlock()
	u, err := LoadUpdate(path)
	var wrong *fs.PathError
	if errors.As(err, &wrong) {
		return Update{}, err
	}
	if !change(&u) {
		return u, nil
	}
	b, err := json.Marshal(u)
	if err != nil {
		return Update{}, err
	}
	_, err = put(path, append(b, '\n')) // a power cut that brings the file before back ends a yes all the same: the agent starts again then
	return u, err
}
