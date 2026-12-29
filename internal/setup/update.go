package setup

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/far"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// An update that the agent makes by itself, when somebody at this computer has agreed to one file and nothing runs here:
//
//	the command   looks at the file beside the program, runs it with the word version, and writes the yes into update.json
//	the agent     waits, lets no new job come, and starts the program that it is itself under another name, see host.Updater
//	that program  stops the agent, puts the new file in its place with one rename and starts it. When the controller does not use a report of the
//	              new one in time, the one before comes back
//
// The one before does that work because it is known to run here. The new file is only looked at, until it is in place.

// trialMost is how long a new program may take to say its version.
const trialMost = 10 * time.Second

// shortSum is how much of a SHA-256 is said to people.
const shortSum = 12

var saysVersion = regexp.MustCompile(`^dmc-agent (\S+), protocol (\d+), ([a-z0-9]+)/([a-z0-9]+)$`)

// errNoFile is that there is no new program here.
var errNoFile = errors.New("there is no new program here")

// errConnected is why an update that has begun waits again.
var errConnected = errors.New("somebody has connected over SSH meanwhile")

// useless is why a new program can never take the place of this one, whatever changes on this computer. So nobody needs its file.
type useless struct{ error }

// fits looks at the new program that lies beside the one at work, and runs it: it has to be the one that is meant, newer than this one, and of
// a protocol that the controller speaks. Nothing is changed. remarks are for who wants it all the same.
func (s *setup) fits(ctx context.Context, want conf.Program, st *host.Status) (p conf.Program, remarks []string, err error) {
	staged := stagedName(s.target())
	if i, err := os.Lstat(staged); errors.Is(err, os.ErrNotExist) {
		return p, nil, fmt.Errorf("%w: no file %s", errNoFile, staged)
	} else if err != nil {
		return p, nil, err
	} else if !i.Mode().IsRegular() {
		return p, nil, fmt.Errorf("%s is no file", staged)
	}
	is, err := sumSoon(staged)
	if err != nil {
		return p, nil, fmt.Errorf("the new program cannot be read: %w", err)
	}
	p.SHA256 = hex.EncodeToString(is)
	if want.SHA256 != "" && p.SHA256 != want.SHA256 {
		return p, nil, fmt.Errorf("the file is another one than the one that is meant: its SHA-256 begins with %s, and not with %s", p.SHA256[:shortSum], want.SHA256[:shortSum])
	}
	os.Chmod(staged, 0o755) // whoever has brought it may have left that out; Windows does not know it
	trial, stop := context.WithTimeout(ctx, trialMost)
	defer stop()
	out, err := s.System.Run(trial, staged, "version")
	said := saysVersion.FindStringSubmatch(strings.TrimSpace(out))
	switch {
	case ctx.Err() != nil:
		return p, nil, errStopped
	case trial.Err() != nil:
		return p, nil, fmt.Errorf("the new program does not say its version within %s", view.Ago(trialMost))
	case err != nil:
		return p, nil, fmt.Errorf("the new program does not run here: %w", err)
	case said == nil:
		return p, nil, useless{fmt.Errorf("the new program is no dmc-agent: it says %q", view.Clean(strings.TrimSpace(out), 100))}
	case said[3] != runtime.GOOS || said[4] != runtime.GOARCH:
		return p, nil, useless{fmt.Errorf("the new program is for %s/%s, and this computer is %s/%s", said[3], said[4], runtime.GOOS, runtime.GOARCH)}
	}
	p.Version = said[1]
	if want.Version != "" && p.Version != want.Version {
		return p, nil, fmt.Errorf("the file is dmc-agent %s, and not %s", p.Version, want.Version)
	}
	if proto, _ := strconv.Atoi(said[2]); proto > st.ControllerProto {
		return p, nil, fmt.Errorf("dmc-agent %s speaks protocol %d, and the controller only %d: it would send this agent away. The controller has to be updated first", p.Version, proto, st.ControllerProto)
	}
	if view.Older(st.ControllerVersion, p.Version) {
		remarks = append(remarks, fmt.Sprintf("dmc-agent %s is newer than the controller, which is %s. That is no hindrance: they speak the same protocol.", p.Version, st.ControllerVersion))
	}
	return p, remarks, s.good(p)
}

// good says why this program may not take the place of the one at work. It is asked at the last moment too.
func (s *setup) good(p conf.Program) error {
	staged := stagedName(s.target())
	is, err := sumSoon(staged)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return errors.New("the new program is not there any more: something has taken the file away, for example a program against viruses")
	case err != nil:
		return fmt.Errorf("the new program cannot be read: %w", err)
	case hex.EncodeToString(is) != p.SHA256:
		return errors.New("the new program is another file now than the one that somebody has agreed to")
	case !view.Older(host.Version, p.Version):
		return useless{fmt.Errorf("dmc-agent %s is not newer than %s, which runs here. To go back, somebody at this computer runs that program with the word install", p.Version, host.Version)}
	case s.runs == nil && !sameFile(s.Self, s.target()) && !alike(s.Self, s.target()), s.runs != nil && !has(s.target(), s.runs):
		return fmt.Errorf("%s is another program now than the one that runs", s.target())
	}
	if free, err := space(filepath.Dir(s.target())); err != nil {
		return err
	} else if free < room {
		return fmt.Errorf("%d MB are free in %s, and %d are needed", free>>20, filepath.Dir(s.target()), room>>20)
	}
	return nil
}

// Update is dmc-agent update. want is what is meant: nothing, a version, or a version and the SHA-256 of its file. look: nobody has agreed yet, and
// somebody only wants to know whether it can be. Without a version a person is asked.
func Update(ctx context.Context, o Options, want conf.Program, look bool) int {
	if o.turn = new(turn); !o.take(0) { // the file that lies there is of the other one
		o.Say(takenNow)
		return Failed
	}
	defer o.turn.give()
	s, code := begin(o)
	if s == nil {
		return code
	}
	st, works := s.status()
	was, err := s.defined(ctx, agentName)
	u, _ := conf.LoadUpdate(s.Files.Update) // one that is wrong is written anew
	switch {
	case err != nil:
		s.say("Cannot see whether there is %s with the name %s: %v. Nothing was changed.", kindOfService, agentName, err)
		return Failed
	case !was.there || was.other != "":
		s.say("dmc-agent is not installed here by dmc-agent install, so nothing could start it again. Nothing was changed.")
		return Wrong
	case !s.own.HasJoined():
		s.say("This computer is not connected to a controller, so nobody could tell whether a new version works. To update it, run the new program here with the word install. Nothing was changed.")
		return Wrong
	case !works || st == nil:
		s.say("The agent does not run. It makes the update itself, so it has to. Nothing was changed.")
		return Away
	case st.Version != host.Version:
		s.say("The agent that runs is dmc-agent %s, and this is %s. Nothing was changed. After a new start of the agent they are the same.", st.Version, host.Version)
		return Wrong
	case u.Agreed != nil && !u.Agreed.Begun.IsZero():
		s.say("dmc-agent %s is put in place just now. dmc-agent status says how it stands.", u.Agreed.Version)
		return Failed
	case st.State != host.Up:
		s.say("This computer is not connected to its controller now, so nobody can tell whether the two would understand each other. Nothing was changed. Try again when it is.")
		return Away
	}
	if s.atDoor(st, u, want) {
		return s.offered(ctx, st, u, want, look)
	}
	p, remarks, err := s.fits(ctx, want, st)
	switch {
	case errors.Is(err, errStopped):
		s.say("Stopped. Nothing was changed.")
		return Failed
	case errors.Is(err, errNoFile) && want.Version == "":
		s.say("dmc-agent %s runs here, and there is no new version beside it. At this moment the door has no newer one.", host.Version)
		return OK
	case errors.Is(err, errNoFile):
		s.say("%s. %s. Nothing was changed.", capital(err.Error()), notAtDoor(st, want))
		return Wrong
	case err != nil:
		s.say("%s. The agent stays as it is.", capital(err.Error()))
		// Every other file may still be of use: it is copied just now, or the word was wrong. When it is not the one to which somebody has agreed, the
		// agent sees that by itself.
		loads := u.Agreed != nil && u.Agreed.Load != 0 // the one that was agreed to still has to come from the door
		if no := (useless{}); !look && !loads && errors.As(err, &no) {
			if is, err := hex.DecodeString(p.SHA256); err == nil && has(stagedName(s.target()), is) {
				if _, late, err := s.discard("its file was replaced by one that is of no use: " + no.Error()); err == nil && !late {
					s.say("The new file is gone.")
				}
			}
		}
		return Wrong
	}
	for _, text := range remarks {
		s.say("%s", text)
	}
	if slices.Contains(u.Broken, p) {
		why := ""
		if u.Last != nil && u.Last.Program == p && u.Last.Why != "" {
			why = ": " + view.Clean(u.Last.Why, 500)
		}
		s.say("dmc-agent %s was tried here before and did not work%s", p.Version, why)
	}
	if look {
		s.say("dmc-agent %s runs here and can take the place of %s.", p.Version, host.Version)
		return OK
	}
	if want.Version == "" {
		if u.Agreed != nil && u.Agreed.Program == p {
			s.say("dmc-agent %s waits already until no job runs here. How it stands: %s", p.Version, s.typed("status"))
			return OK
		}
		if !s.Terminal {
			s.say("dmc-agent %s runs here and can take the place of %s. To agree to that: %s", p.Version, host.Version, s.typed("update "+p.Version))
			return OK
		}
		if !s.yes(ctx, fmt.Sprintf("dmc-agent %s runs here. Put %s in its place when no job runs here?", host.Version, p.Version)) {
			s.say("Nothing was changed. To take the new file away: %s", s.typed("update cancel"))
			return Failed
		}
	}
	a := conf.Agreed{Program: p, At: time.Now().UTC()}
	late := false
	_, err = conf.ChangeUpdate(ctx, s.Files.Update, func(u *conf.Update) bool {
		if late = u.Agreed != nil && !u.Agreed.Begun.IsZero(); !late {
			u.Agreed = &a
		}
		return !late
	})
	switch {
	case err != nil:
		s.say("The yes cannot be written: %v. Nothing was changed.", err)
		return Failed
	case late:
		s.say("Another update has begun just now. Nothing was changed.")
		return Failed
	}
	s.say("dmc-agent %s takes the place of %s as soon as no job runs here and nobody works here over SSH, until %s. When it does not work, %s comes back.",
		p.Version, host.Version, host.Until(a.At.Add(conf.LongestWait), a.At), host.Version)
	s.say("How it stands: %s. To stop it: %s", s.typed("status"), s.typed("update cancel"))
	return OK
}

// capital makes a sentence of the words of an error.
func capital(text string) string { return strings.ToUpper(text[:1]) + text[1:] }

// discard ends a yes that is there, and takes the new file away. The turn has to be that of this program.
func (s *setup) discard(why string) (had *conf.Agreed, late bool, err error) {
	_, err = conf.ChangeUpdate(context.Background(), s.Files.Update, func(u *conf.Update) bool {
		if u.Agreed == nil {
			return false
		}
		a := *u.Agreed
		if had, late = &a, !a.Begun.IsZero(); late {
			return false
		}
		u.End(time.Now(), why, false)
		return true
	})
	if err == nil && !late {
		if e := os.Remove(stagedName(s.target())); e != nil && !errors.Is(e, os.ErrNotExist) {
			err = e
		}
	}
	return had, late, err
}

// Cancel is dmc-agent update cancel.
func Cancel(ctx context.Context, o Options) int {
	o.turn = new(turn)
	if !o.take(unitMost) { // an update that has begun has the turn, and so has an install, whose file it is then
		o.Say("An install, an update or an uninstall of dmc-agent works here just now, and that is not stopped here. dmc-agent status says how an update stands.")
		return Failed
	}
	defer o.turn.give()
	s, code := beginWith(o, conf.WatchOwnAgent)
	if s == nil {
		return code
	}
	new := there(stagedName(s.target()))
	had, late, err := s.discard("somebody at this computer has stopped it")
	switch {
	case err != nil:
		s.say("The update cannot be stopped: %v", err)
		return Failed
	case late:
		s.say("It is too late for that: dmc-agent %s is put in place just now. dmc-agent status says how it stands.", had.Version)
		return Failed
	case had != nil:
		s.say("dmc-agent %s is not put in place, and its file is gone.", had.Version)
	case new:
		s.say("Nobody had agreed to an update. The new file is gone.")
	default:
		s.say("There is no update to stop.")
	}
	return OK
}

// updater: see host.Updater.
type updater struct {
	o    Options
	runs []byte      // see setup
	left os.FileInfo // see Mark; nil: there was none
}

// NewUpdater is for the agent that is installed here. It is nil for a program at another place, which is started by hand.
func NewUpdater(o Options) host.Updater {
	if !sameFile(o.Self, (&setup{Options: o}).target()) {
		return nil
	}
	runs, err := sum(o.Self) // now: later another program can have its place, and then the path says nothing
	if err != nil {
		runs = []byte{} // no program has this one
	}
	return &updater{o: o, runs: runs}
}

func (u *updater) setup() *setup {
	o := u.o
	o.turn, o.Say = new(turn), func(string) {}
	return &setup{Options: o, own: &conf.OwnAgent{}, runs: u.runs}
}

func (u *updater) Good(p conf.Program) error { return u.setup().good(p) }

func (u *updater) Mark() {
	u.left, _ = os.Stat(stagedName(u.setup().target()))
	if u.left != nil {
		os.SameFile(u.left, u.left) // Windows asks for the number of a file only with this, and later the name may be that of another file
	}
}

func (u *updater) Clear() bool {
	s := u.setup()
	if !s.take(0) {
		return false
	}
	defer s.turn.give()
	staged := stagedName(s.target())
	if is, err := os.Stat(staged); err == nil && u.left != nil && os.SameFile(is, u.left) && is.Size() == u.left.Size() && is.ModTime().Equal(u.left.ModTime()) {
		os.Remove(staged)
	}
	os.Remove(backName(s.target()))
	return true
}

func (u *updater) Begin(ctx context.Context, p conf.Program) error {
	s := u.setup()
	if !s.take(unitMost) {
		return errors.New(otherWorks)
	}
	err := s.good(p) // the program that is there becomes the way back
	before := ""
	if err == nil {
		if before, err = aside(s.target()); err != nil {
			err = fmt.Errorf("the program that is there cannot be kept: %w", err)
		}
	}
	s.turn.give()
	if err != nil {
		return err
	}
	return s.beginApart(ctx, before, SwapWord, p.Version, p.SHA256)
}

func (u *updater) Lacks(ctx context.Context) (list []string) {
	s := u.setup()
	if own, err := conf.WatchOwnAgent(s.Files.Config); err == nil {
		s.own = own
	}
	if was, err := s.defined(ctx, agentName); err == nil && was.there && was.other == "" && !was.right {
		list = append(list, strings.ToUpper(kindOfService[:1])+kindOfService[1:]+", "+agentName+", is not as this version sets it up")
	}
	return append(list, s.serverLacks(ctx)...)
}

// ---- the program of before ----

// change puts p in the place of the agent that is this program too, under another name. How it ends stands in update.json afterwards, for the
// agent that runs then. It has not touched anything when it ends without stopping the agent, and that one goes on.
func change(ctx context.Context, o Options, p conf.Program) int {
	o.turn = new(turn)
	defer o.turn.give() // last of all: as long as somebody has it, no agent takes the update for one that was ended on its way
	why, broken, code := exchange(ctx, o, p)
	if why == unwanted {
		o.Say(why)
		return Failed
	}
	if why == errConnected.Error() { // the yes still counts, and the agent waits as before
		_, err := conf.ChangeUpdate(context.WithoutCancel(ctx), o.Files.Update, func(u *conf.Update) bool {
			if u.Agreed == nil || u.Agreed.Program != p {
				return false
			}
			u.Agreed.Begun = time.Time{}
			return true
		})
		if err == nil {
			o.Say("Nothing was changed: " + why)
			return Failed
		} // else the agent ends the yes
	}
	_, err := conf.ChangeUpdate(context.WithoutCancel(ctx), o.Files.Update, func(u *conf.Update) bool {
		if u.Agreed == nil || u.Agreed.Program != p {
			return false
		}
		u.End(time.Now(), why, broken)
		return true
	})
	if err != nil {
		o.Say("cannot write how the update has ended: " + err.Error())
	}
	if why != "" {
		o.Say(fmt.Sprintf("dmc-agent %s was not put in place: %s", p.Version, why))
		return code
	}
	o.Say(fmt.Sprintf("dmc-agent %s is in place and connected", p.Version))
	return OK
}

// unwanted is why a program ends that has begun too late: the agent does not wait for it any more, or somebody has started it by hand.
const unwanted = "nobody waits for this update any more. Nothing was changed"

// otherWorks is why nothing begins.
const otherWorks = "another install, update or uninstall of dmc-agent works here"

// exchange does it. why is empty when the new one stays. When it does not, broken says that it is to blame, and code is Away when no agent runs
// now: on Linux that lets the system start it, see afterUpdate.
func exchange(ctx context.Context, o Options, p conf.Program) (why string, broken bool, code int) {
	code = Failed
	if !o.take(unitMost) {
		return otherWorks, false, code
	}
	var words []string
	looks := o
	looks.Say = func(line string) { words = append(words, line) }
	s, _ := begin(looks)
	if s == nil {
		return strings.Join(words, " "), false, code
	}
	s.Say = o.Say
	u, err := conf.LoadUpdate(s.Files.Update)
	if err != nil || u.Agreed == nil || u.Agreed.Program != p || u.Agreed.Begun.IsZero() {
		return unwanted, false, code
	}
	if err := s.good(p); err != nil {
		return err.Error(), false, code
	}
	if err := settle(stagedName(s.target())); err != nil {
		return "the new program cannot be written to the disk: " + err.Error(), false, code
	}
	s.next, s.apart = &p, true
	if s.Awake != nil { // a computer that sleeps meanwhile would count as one that does not connect
		if free, err := s.Awake(); err == nil {
			defer free()
		} else {
			s.say("this computer may go to sleep during the update: %v", err)
		}
	}
	if _, err = s.swap(ctx, stagedName(s.target()), nil); err == nil {
		return "", false, OK
	}
	if errors.Is(err, errConnected) {
		return errConnected.Error(), false, code
	}
	if _, works := s.status(); !works {
		code = Away
	}
	switch s.verdict {
	case broke:
		broken = true
	case silent:
		// It could have had a connection, and that the one before gets one shows that nothing else was wrong.
		s.version = ""
		broken = s.wait(context.WithoutCancel(ctx), true, 2*s.Waits.Start) == ""
	}
	if why = err.Error(); !broken && s.verdict != "" {
		why += ". Nobody could tell whether that is because of the new version"
	}
	return why, broken, code
}

// settle waits until a file that somebody has brought is on the disk and not only on its way: a power cut after the change would leave half of
// it, or nothing, as the program of the agent.
func settle(path string) error {
	return soon(func() error {
		f, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		return errors.Join(f.Sync(), f.Close())
	})
}

// sumSoon is sum for a file that somebody has just brought.
func sumSoon(path string) (is []byte, err error) {
	err = soon(func() (err error) { is, err = sum(path); return err })
	return is, err
}

// soon does something with a file until it works, for a moment: something may look at a new one just now. One that is not there does not come.
func soon(do func() error) (err error) {
	for n := range 5 {
		if n > 0 {
			time.Sleep(lookAgain)
		}
		if err = do(); err == nil || errors.Is(err, os.ErrNotExist) {
			break
		}
	}
	return err
}

// backMost is how long the one before tries to get back into its place. Only a test changes it.
var backMost = 10 * time.Minute

// longestPause is between two tries.
const longestPause = 30 * time.Second

// comesBack puts this program, the one before, into its place again and starts it. Nobody is here who could do by hand what does not work, so all
// of it is done again until an agent of this version runs, and for backMost at most. why is what has not worked at last.
func (s *setup) comesBack(ctx context.Context) (why string) {
	s.version = host.Version
	target := s.target()
	pause := time.Second
	for end := time.Now().Add(backMost); ; pause = min(2*pause, longestPause) {
		s.stop(ctx, agentName) // the new one, or one of this version that has said nothing
		os.Remove(s.Files.Status)
		moved := error(nil)
		if !alike(s.Self, target) {
			moved = bringBack(s.Self, target)
		}
		started := s.start(ctx, agentName) // whatever is there: also the new one is better than none
		switch {
		case moved != nil:
			why = fmt.Sprintf("its file cannot go back to its place: %v. Give the file %s the name %s", moved, s.Self, target)
		case started != nil:
			why = fmt.Sprintf("it was not started: %v. To start it: %s", started, startByHand(agentName))
			if s.wait(ctx, false, min(s.Waits.Start, 5*time.Second)) == "" { // an answer that came too late is an error too
				return ""
			}
		default:
			if why = s.wait(ctx, false, s.Waits.Start); why == "" {
				return ""
			}
		}
		if time.Now().After(end) {
			return why
		}
		time.Sleep(pause)
	}
}

// What proves can say about a new version that does not stay.
const (
	broke   = "broken"  // it does not even run
	silent  = "silent"  // it runs, or did, and has not come to the controller, although the door answers
	nobody  = "unknown" // something else may have kept it out
	mostGap = 5 * time.Second
)

// proves waits until the controller has used a report of the new version. Every other end is an error, and verdict says what that shows.
func (s *setup) proves(ctx context.Context) error {
	clock := s.clock
	if began := time.Now(); clock == nil {
		clock = func() (wall, steady time.Duration) {
			now := time.Now()
			return now.Round(0).Sub(began.Round(0)), now.Sub(began)
		}
	}
	var last, since time.Duration
	spoke, again, gap, why := false, false, false, ""
	for {
		if why = s.wait(ctx, true, 0); why == "" {
			return nil
		}
		if ctx.Err() != nil {
			return errStopped
		}
		if st, _, err := host.ReadStatus(s.Files.Status); err == nil && st.Version == s.version {
			spoke = true
		}
		// The computer has slept, or somebody has set its clock: a status counts as old then, and the waits were none.
		wall, steady := clock()
		if step := steady - since; step > mostGap || (wall-last-step).Abs() > mostGap {
			gap = true
		}
		last, since = wall, steady
		if !spoke && !again && since > s.Waits.Start/2 { // Windows forgets a start that comes while the one before is about to end
			again = true
			s.start(ctx, agentName)
		}
		if !spoke && !gap && since > s.Waits.Start {
			s.verdict = broke
			return fmt.Errorf("it has said nothing within %s of its start", view.Ago(s.Waits.Start))
		}
		if since > s.Waits.Door {
			break
		}
		select {
		case <-time.After(lookAgain):
		case <-ctx.Done():
		}
	}
	s.verdict = silent
	st, _ := s.status()
	if gap || st != nil && slices.ContainsFunc(ofNoVersion, func(text string) bool { return strings.HasPrefix(st.Why, text) }) {
		s.verdict = nobody
	} else if _, err := far.Reach(ctx, s.own.Address, reachMost); err != nil {
		s.verdict = nobody
	}
	return fmt.Errorf("the controller has not used a report of it within %s: %s", view.Ago(s.Waits.Door), why)
}
