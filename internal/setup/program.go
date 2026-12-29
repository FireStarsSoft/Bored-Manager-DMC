package setup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/host"
)

// agentName is that of the service or the task of the agent.
const agentName = "dmc-agent"

// SwapWord is what the new program is started with, in a unit of its own, to take the place of one that is at work. Nobody types it.
const SwapWord = "swap"

// defined is what the system knows about a service or a task.
type defined struct {
	text  string // its definition, fit to be given back to define
	there bool
	right bool   // it is as this program would write it
	off   bool   // somebody has turned it off, which only Windows tells from what is not right
	other string // what it starts, when that is another program
}

// errStopped is a Ctrl-C.
var errStopped = errors.New("it was stopped")

// errCutOff: see cutOff.
var errCutOff = errors.New("this session comes through dmc-agent")

// before is what there is of the agent. An error says why nothing may take its place: what cannot be seen could be of another program, or an
// agent at work.
func (s *setup) before(ctx context.Context) (was defined, err error) {
	was, err = s.defined(ctx, agentName)
	_, works := s.status()
	switch {
	case errors.Is(err, errStopped):
	case err != nil:
		err = fmt.Errorf("cannot see whether there is %s with the name %s: %w", kindOfService, agentName, err)
	case was.other != "":
		err = fmt.Errorf("%s has the name %s and is of another program: %s. Take that one away first", kindOfService, agentName, was.other)
	case works && !was.there:
		err = errors.New("one runs here that somebody has started by hand. End it first")
	}
	return was, err
}

// restore makes a service or a task what it was. One that was not there is removed only when it is of this program: then this run has made it.
func (s *setup) restore(ctx context.Context, name string, was defined) error {
	if was.there {
		if err := s.define(ctx, name, was.text); err != nil {
			return fmt.Errorf("%s with the name %s is not as it was: %w. Type the same line again, which puts it right", kindOfService, name, err)
		}
		return nil
	}
	now, err := s.defined(ctx, name)
	if err == nil && now.there && now.other == "" {
		err = s.define(ctx, name, "")
	}
	if err != nil {
		return fmt.Errorf("%s with the name %s may still be there: %w. To take it away: %s", kindOfService, name, err, s.removeByHand(name))
	}
	return nil
}

// steps take back what was done, the last one first. The error of one says what is left, and what somebody can do about that.
type steps []func() error

// take goes all steps, also when one of them does not work, and returns what is left.
func (b steps) take() (left []string) {
	for i := len(b) - 1; i >= 0; i-- {
		if err := b[i](); err != nil {
			left = append(left, err.Error())
		}
	}
	return left
}

// notUndone is the sentence about it.
func notUndone(left []string) string {
	return "Not all could be taken back: " + strings.Join(left, "; ")
}

// What put says of some of its ends.
const (
	installed = "Installed"      // there was none
	inPlace   = "In place"       // neither the program nor its task or service was touched
	leftAlone = "Left as it was" // somebody did not want the update
)

// put puts this program in its place and starts it. When all is right already, nothing is touched. undo takes back what was changed, and
// returns what is left. It is nil when nothing is to be taken back: nothing was changed, or, only on Linux, the program was changed in a unit
// of its own, and the door has let the new version in, which stays.
func (s *setup) put(ctx context.Context) (how string, undo func() (left []string), err error) {
	target := s.target()
	was, err := s.before(ctx)
	if err != nil {
		return "", nil, err
	}
	same := alike(s.Self, target)
	st, works := s.status()
	up := works && (st == nil && s.own.HasJoined() || st != nil && st.State == host.Up)
	off, err := s.off(ctx, was)
	if err != nil {
		return "", nil, err
	}
	if same && was.right && works {
		if len(off) == 0 {
			return inPlace, nil, nil
		}
		again, err := s.turnOn(ctx, off)
		if err != nil {
			return "", nil, fmt.Errorf("%w. The agent that is there goes on", err)
		}
		return inPlace, s.turned(ctx, off, steps{again}.take), nil
	}
	if s.agentWorks() && s.throughServer() {
		return "", nil, errCutOff
	}
	if works && s.own.SSHPort != nil {
		n := carried(*s.own.SSHPort)
		if n > 0 { // one can be the look of this run at the server, which closes just now
			time.Sleep(lookAgain)
			n = min(n, carried(*s.own.SSHPort))
		}
		if n > 0 {
			question := fmt.Sprintf("%s through this agent now, and the update cuts %s. Jobs of dmc run --there go on.%s Update it?",
				map[bool]string{true: "An SSH session goes", false: "SSH sessions go"}[n == 1], map[bool]string{true: "it", false: "them"}[n == 1],
				map[bool]string{true: " Start at Sign-In is off, and a yes turns it on again."}[len(off) > 0])
			if !s.Terminal {
				s.say("%s", question)
				s.say("Nobody can be asked here, so it was not updated. Type the same line in a terminal of this computer.")
				s.unasked = true
			}
			if !s.yes(ctx, question) {
				return leftAlone, nil, nil
			}
		}
	}
	how = installed
	if _, err := os.Lstat(target); err == nil {
		how = map[bool]string{true: "Repaired", false: "Updated"}[same]
	}
	staged := ""
	if !same {
		staged = stagedName(target)
		if err := copyFile(s.Self, staged); err != nil {
			os.Remove(staged)
			return "", nil, err
		}
	}
	if up && inOwnUnit {
		err := s.swapApart(ctx, staged)
		if err == nil && !alike(s.Self, target) { // it was done by another program, so its word is not enough
			err = fmt.Errorf("the update has ended, and %s is still another program. That one goes on", target)
		}
		return how, nil, err
	}
	undo, err = s.swap(ctx, staged, up, off)
	if err == nil && len(off) > 0 {
		undo = s.turned(ctx, off, undo)
	}
	return how, undo, err
}

// turned is for when Start at Sign-In was turned on again: the SSH server for jobs may not run since it was off. It returns undo with that.
func (s *setup) turned(ctx context.Context, off []string, undo func() (left []string)) func() (left []string) {
	s.on = true
	end := s.serveAgain(ctx, off)
	return func() (left []string) {
		if end != nil {
			end()
		}
		s.on = false
		return undo()
	}
}

// swap puts staged in the place of the program, writes the definition of its service, and starts it; without staged only the last two. up says
// that the agent before was connected: then this one has to be let in by the door too, else that one comes back. off are the tasks that are
// turned on with it. undo does what an error does here by itself: it brings back all that was before.
func (s *setup) swap(ctx context.Context, staged string, up bool, off []string) (undo func() (left []string), err error) {
	still := context.WithoutCancel(ctx) // what is undone after a Ctrl-C has to work
	target := s.target()
	was, err := s.before(ctx)
	if err != nil {
		os.Remove(staged)
		return nil, err
	}
	var back steps
	defer func() {
		if err != nil {
			left := back.take()
			os.Remove(staged)
			if ctx.Err() != nil {
				err = errStopped
			}
			if len(left) > 0 {
				err = fmt.Errorf("%w. %s", err, notUndone(left))
				return
			}
			if !was.there {
				return
			}
			if why := s.wait(still, false, s.Waits.Start); why != "" {
				err = fmt.Errorf("%w. The one before is in its place again, but %s", err, why)
			} else {
				err = fmt.Errorf("%w. The one before is back, and runs", err)
			}
		}
	}()
	s.stop(still, agentName)
	icon := s.endIcon()
	if was.there {
		back = append(back, func() error {
			if err := s.start(still, agentName); err != nil {
				return fmt.Errorf("the agent of before was not started again: %w. To start it: %s", err, startByHand(agentName))
			}
			return nil
		})
	}
	if icon != nil {
		back = append(back, icon)
	}
	if staged != "" {
		before := ""
		if _, err := os.Lstat(target); err == nil {
			if before, err = aside(target); err != nil {
				return nil, fmt.Errorf("the program that is there cannot be moved: %w", err)
			}
		}
		back = append(back, func() error {
			err := os.Remove(target)
			if before != "" {
				if err != nil && !errors.Is(err, os.ErrNotExist) { // a job that has begun since then uses it, and goes on with it under another name
					moveAway(target)
				}
				if err := os.Rename(before, target); err != nil {
					return fmt.Errorf("the program of before cannot go back to its place: %w. Give the file %s the name %s", err, before, target)
				}
			} else if err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("the new program is still there: %w. Delete %s", err, target)
			}
			return nil
		})
		if err := os.Rename(staged, target); err != nil {
			return nil, err
		}
	}
	if !was.right {
		back = append(back, func() error { return s.restore(still, agentName, was) })
		if err := s.define(ctx, agentName, s.wanted(agentName)); err != nil {
			return nil, err
		}
	}
	if len(off) > 0 {
		again, err := s.turnOn(ctx, off)
		if err != nil {
			return nil, err
		}
		back = append(back, again)
	}
	os.Remove(s.Files.Status) // that of the one before says nothing about this one
	back = append(back, func() error {
		err := s.stop(still, agentName)
		s.endIcon()
		os.Remove(s.Files.Status)
		if err != nil {
			return fmt.Errorf("the new agent may still run: %w. Restart this computer", err)
		}
		return nil
	})
	if err := s.start(ctx, agentName); err != nil {
		return nil, err
	}
	most := s.Waits.Start
	if up {
		most = s.Waits.Door
	}
	if why := s.wait(ctx, up, most); why != "" {
		if up {
			return nil, fmt.Errorf("the door has not let the new version in within %s: %s", most, why)
		}
		return nil, errors.New(why)
	}
	if icon != nil {
		if err := icon(); err != nil {
			s.say("%v", err)
		}
	}
	return back.take, nil
}

// wordsName is the file in which an update in a unit of its own leaves its last words for the program that has asked for it.
func wordsName(target string) string { return stagedName(target) + ".said" }

// swapped is the first line of that file when the update is done. Without it, the line is empty.
const swapped = "done"

// Swap is what the new program does in a unit of its own: it takes the place of the one at work, and gives it back when the door does not let
// the new one in. The session that has asked for the update may be gone by then.
func Swap(ctx context.Context, o Options) int {
	var words []string // what else goes only to the journal. The first line says whether it is done
	done := ""
	say := o.Say
	o.Say = func(line string) { words = append(words, line); say(line) }
	defer func() {
		os.WriteFile(wordsName((&setup{Options: o}).target()), []byte(done+"\n"+strings.Join(words, "\n")), 0o600)
	}()
	s, code := begin(o)
	if s == nil {
		return code
	}
	staged := stagedName(s.target())
	if !sameFile(staged, s.Self) { // the paths can differ: the system says its own without the links on the way
		staged = ""
	}
	if _, err := s.swap(ctx, staged, true, nil); err != nil {
		s.say("%v", err)
		return Failed
	}
	done = swapped
	say(fmt.Sprintf("dmc-agent %s is in place and connected", host.Version))
	return OK
}

// Wake starts the agent when it is installed and does not run, and waits until it does. When it is not installed, nothing happens.
func Wake(ctx context.Context, o Options) {
	s := &setup{Options: o}
	if _, err := os.Lstat(s.target()); err != nil {
		return
	}
	if _, works := s.status(); works {
		return
	}
	if d, err := s.defined(ctx, agentName); err == nil && d.there && d.other == "" && s.start(ctx, agentName) == nil {
		s.wait(ctx, false, o.Waits.Start)
	}
}

// status is what the agent at work says; works is false when there is none. A file that cannot be read may be written just now, and an agent
// that works must not be taken for one that does not: it would be started again, and its sessions would end. st is nil when it stays so.
func (s *setup) status() (st *host.Status, works bool) {
	for range 10 {
		st, _, err := host.ReadStatus(s.Files.Status)
		if err == nil || errors.Is(err, host.ErrNotRunning) {
			return st, err == nil
		}
		time.Sleep(lookAgain)
	}
	return nil, true
}

// lookAgain is between two looks at something that is on its way.
const lookAgain = 200 * time.Millisecond

// wait waits for the status of an agent at work, or with up for one that is connected. It returns why there is none in the end.
func (s *setup) wait(ctx context.Context, up bool, most time.Duration) (why string) {
	why = "it does not run"
	for end := time.Now().Add(most); ; {
		st, _, err := host.ReadStatus(s.Files.Status)
		switch {
		case err == nil && (!up || st.State == host.Up):
			return ""
		case err == nil && st.Why != "":
			why = "it is not connected: " + st.Why
		case err == nil:
			why = "it is not connected yet"
		case errors.Is(err, host.ErrNotRunning):
			why = "it does not run"
		} // else it is written just now
		if time.Now().After(end) || ctx.Err() != nil {
			return why
		}
		select {
		case <-time.After(lookAgain):
		case <-ctx.Done():
		}
	}
}

// mostBefore is how many former programs can still be in use: a job goes on with the one that has started it.
const mostBefore = 20

// aside renames the program that is there. Those from earlier that nobody uses any more are removed; Windows refuses that for the others.
func aside(target string) (before string, err error) {
	for n := range mostBefore {
		name := beforeName(target, n)
		if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			continue
		}
		if before == "" {
			before = name
		}
	}
	if before == "" {
		return "", fmt.Errorf("%d former programs are in use beside it", mostBefore)
	}
	return before, os.Rename(target, before)
}

// moveAway gives the program that is there the first of those names that is free. Windows does that also while it is at work.
func moveAway(target string) {
	for n := range mostBefore {
		if name := beforeName(target, n); !there(name) {
			os.Rename(target, name)
			return
		}
	}
}

// there tells whether something has this name.
func there(path string) bool { _, err := os.Lstat(path); return err == nil }

func sameFile(a, b string) bool {
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}

// alike tells whether two files have the same content.
func alike(a, b string) bool {
	x, err := sum(a)
	if err != nil {
		return false
	}
	y, err := sum(b)
	return err == nil && bytes.Equal(x, y)
}

func sum(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return h.Sum(nil), err
}

// copyFile makes a program out of another one, whole and on the disk.
func copyFile(from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	os.Remove(to) // half of one from before
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	return errors.Join(err, out.Close())
}

// existing is the folder, or the first one above it that is there.
func existing(dir string) string {
	for {
		if i, err := os.Stat(dir); err == nil && i.IsDir() || filepath.Dir(dir) == dir {
			return dir
		}
		dir = filepath.Dir(dir)
	}
}
