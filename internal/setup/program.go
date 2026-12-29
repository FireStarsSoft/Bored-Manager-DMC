package setup

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/far"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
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

// ErrGone is the cause of a context that has ended because the window or the session of this program did, and not by a Ctrl-C. What was changed
// here is taken back all the same. Only an update in a unit of its own goes on: nobody wanted that to stop.
var ErrGone = errors.New("the window or the session has ended")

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
	_, works := s.status()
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
	runs := s.agentWorks() // also without a status: a session can go through it all the same
	if runs && s.throughServer() {
		return "", nil, errCutOff
	}
	if runs && s.own.SSHPort != nil {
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
	mine, err := sum(s.Self) // its file can have another content at the end: aside gives the name of one that goes back to the version after it
	if err != nil {
		return "", nil, err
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
	s.wasUp = s.trial(staged, false).up
	if runs && inOwnUnit { // whatever its connection is: a session goes through it without the controller too
		err := s.swapApart(ctx, staged, mine)
		if err == nil && !has(target, mine) { // it was done by another program, so its word is not enough
			err = fmt.Errorf("the update has ended, and %s is still another program. That one goes on", target)
		}
		return how, nil, err
	}
	undo, err = s.swap(ctx, staged, off)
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

// trial is what the agent that is started has to show before it may stay, beside that it runs.
type trial struct {
	up   bool   // the one before was connected, so this one has to be let in by the door too
	door bool   // the one before was not. This one has to be let in, unless something keeps every version out: see tried
	why  string // why the one before was not connected, as far as it has said that
}

// trial looks at the agent before it ends. staged is empty when the program stays the same: then only a connection that is lost can be a reason
// to go back. moves: a new code follows, and with it another connection, maybe to another door.
func (s *setup) trial(staged string, moves bool) trial {
	st, works := s.status()
	switch {
	case !s.own.HasJoined():
		return trial{}
	case works && (st == nil || st.State == host.Up):
		return trial{up: true}
	case staged == "" || moves:
		return trial{}
	case st == nil || st.Why == host.First: // it was about to be connected, so nothing kept it out
		return trial{door: true}
	}
	return trial{door: true, why: st.Why}
}

// awaits says what is waited for, and for how long; empty: nobody has to wait for the door. staged is as in swap.
func (s *setup) awaits(t trial, staged string) string {
	if !t.up && !t.door {
		return ""
	}
	return fmt.Sprintf("Waiting until the door lets %s in, for %s at most. When it does not, the one before comes back.",
		map[bool]string{true: "the repaired agent", false: "the new version"}[staged == ""], view.Ago(s.Waits.Door))
}

// swap puts staged in the place of the program, writes the definition of its service, and starts it; without staged only the last two. When it
// does not show what it has to, see trial, the one before comes back. off are the tasks that are turned on with it. undo does what an error does
// here by itself: it brings back all that was before.
func (s *setup) swap(ctx context.Context, staged string, off []string) (undo func() (left []string), err error) {
	still := context.WithoutCancel(ctx) // what is undone after a Ctrl-C has to work
	target := s.target()
	var icon func() error // starts the icon again; nil: none was shown
	was, err := s.before(ctx)
	if err != nil {
		os.Remove(staged)
		return nil, err
	}
	if s.next != nil { // the agent looked too, some seconds ago. It counts them itself, and it is not stopped yet
		if st, _ := s.status(); st != nil && st.Carried > 0 {
			return nil, errConnected
		}
	}
	var back steps
	defer func() {
		if err != nil && s.next != nil {
			why := s.comesBack(still)
			if os.Remove(staged); icon != nil {
				icon()
			}
			if ctx.Err() != nil {
				err = errStopped
			}
			if why != "" {
				err = fmt.Errorf("%w. The one before could not be brought back within %s: %s", err, view.Ago(backMost), why)
				return
			}
			err = fmt.Errorf("%w. The one before is back, and runs", err)
			return
		}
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
	s.gone = func() bool { return errors.Is(context.Cause(ctx), ErrGone) }
	t := s.trial(staged, s.Join != nil && !s.again())
	s.stop(still, agentName)
	icon = s.endIcon()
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
		if _, err := os.Lstat(target); err == nil && s.next == nil { // else it is this program, see comesBack
			if before, err = aside(target); err != nil {
				return nil, fmt.Errorf("the program that is there cannot be kept: %w", err)
			}
		}
		back = append(back, func() error {
			if before == "" {
				if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
					return fmt.Errorf("the new program is still there: %w. Delete %s", err, target)
				}
				return nil
			}
			if err := bringBack(before, target); err != nil {
				return fmt.Errorf("the program of before cannot go back to its place: %w. Give the file %s the name %s", err, before, target)
			}
			os.Remove(before)
			return nil
		})
		if err := over(staged, target); err != nil {
			return nil, err
		}
	}
	if !was.right && s.next == nil { // an agent that is at work was started by what is there. The new one says what it would write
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
	if text := s.awaits(t, staged); text != "" && !s.apart {
		s.say("%s Keep this window open.", text)
	}
	if s.next != nil {
		s.version = s.next.Version
		err = s.proves(ctx)
	} else {
		err = s.shows(ctx, t)
	}
	if err != nil {
		return nil, err
	}
	if icon != nil {
		if err := icon(); err != nil {
			s.say("%v", err)
		}
	}
	return back.take, nil
}

// shows waits until the agent that was started has shown what it has to.
func (s *setup) shows(ctx context.Context, t trial) error {
	why, unsure := "", ""
	if t.up {
		why = s.wait(ctx, true, s.Waits.Door)
	} else if why = s.wait(ctx, false, s.Waits.Start); why != "" {
		return errors.New(why)
	} else if t.door {
		why, unsure = s.tried(ctx, t.why)
	}
	if why != "" {
		return fmt.Errorf("the door has not let the new version in within %s: %s", view.Lasts(s.Waits.Door), why)
	}
	if unsure != "" {
		s.say("The new version runs. Nobody can tell yet whether it gets a connection: %s. The one before had none either, so the new one stays.", strings.TrimRight(unsure, "."))
	}
	return nil
}

// ofNoVersion are the beginnings of what an agent says when something keeps it out that has nothing to do with its version. To hear them it has
// come to the door, and was understood there: the controller behind it does not run, or the key of this computer was removed.
var ofNoVersion = []string{"the door says: the controller does not answer", "the door does not know the key of this computer"}

const (
	reachMost  = 3 * time.Second  // for a port to answer
	reachAgain = 10 * time.Second // between two looks at it: the door has only so many places
)

// tried waits until the door lets the new version in, when the one before was not connected, for the reason before. why is why the new one has to
// go. unsure is why nobody can tell, and then it stays: the door cannot be reached, or it has said no to both.
func (s *setup) tried(ctx context.Context, before string) (why, unsure string) {
	began, looked := time.Now(), time.Time{}
	for {
		if why = s.wait(ctx, true, 0); why == "" || ctx.Err() != nil {
			return why, ""
		}
		over := time.Since(began) > s.Waits.Door
		if st, _ := s.status(); st != nil && (over || st.Why != "") { // one that has just begun says nothing
			if slices.ContainsFunc(ofNoVersion, func(text string) bool { return strings.HasPrefix(st.Why, text) }) ||
				st.Why == before && before != "" && (over || time.Since(began) > s.Waits.Start) {
				return "", st.Why
			}
			if over || time.Since(looked) > reachAgain {
				looked = time.Now()
				if _, err := far.Reach(ctx, st.Address, reachMost); err != nil && ctx.Err() == nil {
					return "", cmp.Or(st.Why, err.Error())
				}
			}
		}
		if over {
			return why, ""
		}
		select {
		case <-time.After(lookAgain):
		case <-ctx.Done():
		}
	}
}

// wordsName is the file in which an update in a unit of its own leaves its last words for the program that has asked for it.
func wordsName(target string) string { return stagedName(target) + ".said" }

// swapped is the first line of that file when the update is done. Without it, the line is empty.
const swapped = "done"

// Swap changes the program apart from who has asked for it, whose session may be gone by then. There are two ways. Without p this is the new
// program: it takes the place of the one at work, and gives it back when the door does not let the new one in. With p this is the one before,
// under another name, and p is what takes its place: see change.
func Swap(ctx context.Context, o Options, p conf.Program) int {
	if p != (conf.Program{}) {
		return change(ctx, o, p)
	}
	if o.turn = new(turn); !o.take(unitMost) { // the file with its words would be in the way of the other one
		o.Say(takenNow)
		return Failed
	}
	defer o.turn.give()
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
	s.apart = true
	staged := stagedName(s.target())
	if !sameFile(staged, s.Self) { // the paths can differ: the system says its own without the links on the way
		staged = ""
	}
	if _, err := s.swap(ctx, staged, nil); err != nil {
		s.say("%v", err)
		return Failed
	}
	done = swapped
	say(fmt.Sprintf("dmc-agent %s is in place%s", host.Version, map[bool]string{true: " and connected"}[s.wait(ctx, true, 0) == ""]))
	return OK
}

// Wake starts the agent when it is installed and does not run, and waits until it does. When it is not installed, nothing happens, nor while an
// install, an update or an uninstall is at work: that one starts what has to run.
func Wake(ctx context.Context, o Options) {
	s := &setup{Options: o}
	if _, err := os.Lstat(s.target()); err != nil {
		return
	}
	if _, works := s.status(); works {
		return
	}
	quiet := o
	quiet.turn, quiet.Say = new(turn), func(string) {}
	if !quiet.take(0) {
		return
	}
	defer quiet.turn.give()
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
		case err == nil && s.version != "" && st.Version != s.version:
			why = "it does not run"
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

// aside gives the program that is there one more name, so that it is still there when another one has taken its place. Those from earlier that
// nobody uses any more are removed; Windows refuses that for the others.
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
	return before, twice(target, before)
}

// twice makes the program at a place be at another one too: with a second name, or as a copy where the drive knows no second names.
func twice(from, to string) error {
	if os.Link(from, to) == nil {
		return nil
	}
	err := copyFile(from, to)
	if err != nil {
		os.Remove(to)
	}
	return err
}

// over puts a file into the place of a program with one rename. So there is a program at that place at every moment, and one that can be
// started: whoever is ended in the middle, or a power cut, leaves either the one before or the new one.
func over(from, target string) (err error) {
	for n := range 5 { // something may read a file that is new, for a moment
		if n > 0 {
			time.Sleep(lookAgain)
		}
		if err = os.Rename(from, target); err == nil {
			syncFolder(filepath.Dir(target))
			return nil
		}
		if !there(from) || !there(target) {
			continue
		}
		// Windows does not replace a program at work that has no other name: a job that has begun since then may use it, and goes on with it.
		for n := range mostBefore {
			name := beforeName(target, n)
			if there(name) {
				continue
			}
			if os.Link(target, name) == nil {
				if err = os.Rename(from, target); err != nil {
					os.Remove(name)
				}
			} else if os.Rename(target, name) == nil { // this drive knows no second names, so for a moment nothing is at that place
				if err = os.Rename(from, target); err != nil {
					os.Rename(name, target)
				}
			}
			break
		}
		if err == nil {
			syncFolder(filepath.Dir(target))
			return nil
		}
	}
	return err
}

// bringBack puts the program of before into its place again. Its other name stays.
func bringBack(before, target string) error {
	again := backName(target)
	os.Remove(again)
	if twice(before, again) != nil { // no second names, and no room for a copy
		return over(before, target)
	}
	err := over(again, target)
	if err != nil {
		os.Remove(again)
	}
	return err
}

// backName is what the one before is called on its way back.
func backName(target string) string { return target + ".back" }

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

// has tells whether a file has the content with this hash.
func has(path string, hash []byte) bool {
	is, err := sum(path)
	return err == nil && bytes.Equal(is, hash)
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
