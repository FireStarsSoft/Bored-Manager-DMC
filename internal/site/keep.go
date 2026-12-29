package site

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// Two files of the folder that belong to no machine. The controller does not read them.
const (
	lockName = ".lock"
	lastName = ".last-id" // the highest ID that a machine ever had here, such as m5
)

var errBusy = errors.New("another dmc agent add or remove is at work there; nothing was changed. Type this again in a minute")

// unsure is a refusal after which it is not as before the question, or nobody knows: the files may be others, the controller may run with others,
// or another change is at work.
type unsure struct{ error }

func (e *unsure) Unwrap() error { return e.error }

// meanwhile is the refusal of a question that no longer fits, because of what another dmc agent add or remove has done. It is unsure: the one
// who asked must take nothing back, for that would undo the work of the other one.
func meanwhile(is string) error {
	return &unsure{errors.New(is + ": somebody has changed that meanwhile. Nothing was changed now. Type this again, and it goes on from there")}
}

// alone keeps two steps apart, from the first look at the files to the end of the way back. Otherwise the second one would take what the
// first one is trying for the state from before, or make a line for a machine that the first one opens.
func (s *Site) alone(change func() error) error {
	if err := os.MkdirAll(s.path(""), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(s.path(lockName), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer f.Close() // it stays there: with a new one each time, two could have one each
	if err = lock(f); err == errBusy {
		return &unsure{err}
	} else if err != nil {
		return fmt.Errorf("%s cannot be locked: %w", s.path(lockName), err)
	}
	return change()
}

// lastID is empty when nothing is known.
func (s *Site) lastID() string {
	b, _ := s.read(lastName)
	return strings.TrimSpace(string(b))
}

// keepID writes down the highest ID, so that it does not come to mean another machine when this one is gone.
func (s *Site) keepID(m *conf.Machines) error {
	had := s.lastID()
	if last := m.LastID(had); last != had {
		return s.write(lastName, []byte(last+"\n"))
	}
	return nil
}

// restore puts a file back as it was; nil: there was none. What counts is what stands there at the end: write can also fail after its work.
func (s *Site) restore(name string, before []byte) error {
	same := func() bool {
		now, err := s.read(name)
		return err == nil && (now == nil) == (before == nil) && bytes.Equal(now, before)
	}
	if same() {
		return nil
	}
	if err := s.write(name, before); err != nil && !same() {
		return err
	}
	return nil
}

// byHand completes what own says about a machine that dmc does not take out. a is what the controller says; nil: it is asked now.
func (s *Site) byHand(ctx context.Context, m *conf.Machines, a *view.Answer, why error) error {
	if a == nil {
		a, _ = s.Service.Look(ctx)
	}
	return fmt.Errorf("%w%s", why, thenRestart(m, a))
}

// own returns the file in the folder that has a machine, with all that belongs to it and nothing else. When there is none, the error says
// what somebody has to do by hand to take the machine out, and byHand adds how that ends.
func (s *Site) own(m *conf.Machines, name string) (string, error) {
	tree, home := m.Tree(name), m.Homes[name]
	if inFolder(home) == "" {
		// Its runners can stand elsewhere: dmc agent add gives one that was only measured a file for them.
		more := ""
		for _, r := range m.Sched.Runners {
			if f := m.Files[r.Name]; f != "" && slices.Contains(tree, r.Machine) {
				more += ", with [runner." + r.Name + "] in " + f
			}
		}
		return "", fmt.Errorf("%s stands in machines.toml, which dmc does not change. When no job has a seat there, take it out yourself%s", name, more)
	}
	if !canMark(name) && m.Sched.TakesJobs(name) {
		return "", fmt.Errorf("%q cannot be a part of the name of a file, so dmc cannot close it before it takes it out. When no job has a seat there, take it out of %s yourself", name, home)
	}
	other := ""
	for _, c := range m.Sched.Machines {
		if m.Homes[c.Name] == home && !slices.Contains(tree, c.Name) {
			other = c.Name
		}
	}
	for _, r := range m.Sched.Runners {
		if other == "" && m.Files[r.Name] == home && !slices.Contains(tree, r.Machine) {
			other = "[runner." + r.Name + "] of " + r.Machine
		}
	}
	if other != "" {
		return "", fmt.Errorf("%s also has %s, so dmc does not remove it. When no job has a seat on %s, take that out there yourself", home, other, name)
	}
	if _, err := conf.TryMachines(s.Config, inFolder(home), nil); err != nil {
		return "", fmt.Errorf("without %s the configuration cannot be used: %w. When no job has a seat on %s, take it out yourself, with all that names it", home, err, name)
	}
	return inFolder(home), nil
}
