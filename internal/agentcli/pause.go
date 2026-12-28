package agentcli

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/host"
)

// untilResumed is the pause without an end.
const untilResumed = "until-resumed"

const pauseHelp = `Usage: dmc-agent pause <time>
       dmc-agent pause until-resumed

No new job comes to this computer for that time. Then it opens by itself. Jobs
that run here go on, and the computer is still measured. A second pause takes
the place of the first, and a restart of the agent or the computer ends none.

  dmc-agent pause 1h
  dmc-agent pause 8h
  dmc-agent pause until-resumed

A time is a number with s, m or h, such as 90m or 1h30m, and at most 168h: that
is 7 days. It ends with a whole minute. To end it before: dmc-agent resume
`

const resumeHelp = `Usage: dmc-agent resume

Ends the pause that dmc-agent pause has begun on this computer. One that was
begun on the controller is ended there, with dmc resume.
`

// pause is dmc-agent pause. It only writes the file; the agent at work sees it with its next reading.
func pause(p *program, args []string) int {
	if len(args) == 0 {
		return p.fail(codeWrong, "pause: for how long? Such as dmc-agent pause 1h, dmc-agent pause 8h or dmc-agent pause %s", untilResumed)
	}
	words, ok := p.words(flag.NewFlagSet("pause", flag.ContinueOnError), args, 1)
	if !ok {
		return codeWrong
	}
	now := time.Now()
	next := conf.Pause{}
	if words[0] != untilResumed {
		d, err := time.ParseDuration(words[0])
		switch {
		case err != nil && conf.Near(words[0], []string{untilResumed}) != "":
			return p.fail(codeWrong, "pause: %q is no time; did you mean %s?", words[0], untilResumed)
		case err != nil:
			return p.fail(codeWrong, "pause: %q is no time. Write it as 1h, 8h or 90m, or write %s", words[0], untilResumed)
		case d <= 0:
			return p.fail(codeWrong, "pause: %s is no time to come. To end a pause: dmc-agent resume", words[0])
		case d > conf.LongestPause:
			return p.fail(codeWrong, "pause: %s is too long: at most %dh, that is %d days. For more: dmc-agent pause %s", words[0],
				conf.LongestPause/time.Hour, conf.LongestPause/(24*time.Hour), untilResumed)
		}
		next = conf.PauseFor(d, now)
	}
	files, _, err := places()
	if err != nil {
		return p.fail(codeWrong, "%v", err)
	}
	works := p.works(files)
	if !works && p.stranger(files) || os.Geteuid() == 0 && ofAnother(files) { // of root, the file could not be read by the agent of that user
		return p.fail(codeWrong, "this is root, and root has no agent here. Type the command as the user whose agent it is, without sudo. Nothing was changed")
	}
	switch err := next.Save(files.Pause); {
	case errors.Is(err, conf.ErrPauseWritten):
		p.fail(codeOK, "%v", err)
	case err != nil:
		return p.fail(codeWrong, "the pause cannot be written: %v. Nothing was changed", err)
	}
	if !joinedHere(files) { // another user may have an agent here, and that one goes on, also when one of this user is at work
		end := "until you type"
		if !next.Until.IsZero() {
			end = "until " + host.Until(next.Until, now) + ". To end it before"
		}
		p.say("This computer is not connected by this user, so this stops no job now. The pause counts once it is connected, %s: dmc-agent resume", end)
		return codeOK
	}
	if next.Until.IsZero() {
		p.say("This computer takes no new job until you type: dmc-agent resume")
	} else {
		p.say("This computer takes no new job until %s. Then it opens by itself. To open it before: dmc-agent resume", host.Until(next.Until, now))
	}
	if works {
		p.say("The agent sees that within seconds. A job that runs here goes on.")
	} else {
		p.say("The agent does not run now. The pause counts from its next start.")
	}
	return codeOK
}

// resume is dmc-agent resume.
func resume(p *program, args []string) int {
	if _, ok := p.words(flag.NewFlagSet("resume", flag.ContinueOnError), args, 0); !ok {
		return codeWrong
	}
	files, _, err := places()
	if err != nil {
		return p.fail(codeWrong, "%v", err)
	}
	works := p.works(files)
	now := time.Now()
	was, wrong := conf.LoadPause(files.Pause, now)
	if was == nil && wrong == nil {
		if !works && p.stranger(files) {
			return p.fail(codeWrong, "this is root, and root has no agent here. Type the command as the user whose agent it is, without sudo")
		}
		p.say("This computer is not paused here. Nothing was changed. A pause of the controller is ended there, with dmc resume.")
		return codeOK
	}
	if err := conf.EndPause(files.Pause); err != nil {
		return p.fail(codeWrong, "the pause cannot be ended: %v. Nothing was changed", err)
	}
	switch {
	case was != nil && was.Over(now):
		p.say("The pause was over already.")
	case !joinedHere(files):
		p.say("The pause is over. This computer is not connected by this user, so it has stopped no job.")
	case works:
		p.say("The pause is over. Within seconds this computer takes new jobs again, unless something else keeps it closed, such as a pause on the controller.")
	default:
		p.say("The pause is over. The agent does not run now: this computer takes new jobs again after its next start.")
	}
	return codeOK
}

// works tells whether an agent of this user is at work.
func (p *program) works(files host.Files) bool {
	_, _, err := host.ReadStatus(files.Status)
	return !errors.Is(err, host.ErrNotRunning) // with another error the file is there: it may be written just now
}

// stranger tells whether this is root in the place of the user whose agent it is: its files are others, and no agent would ever look at them.
func (p *program) stranger(files host.Files) bool {
	if os.Geteuid() != 0 {
		return false
	}
	return !joinedHere(files)
}

// ofAnother tells whether these are the files of another user, as for root that has kept the HOME of the one who typed sudo.
func ofAnother(files host.Files) bool {
	return slices.ContainsFunc([]string{files.Config, filepath.Dir(files.Config), files.Status}, func(path string) bool {
		i, err := os.Stat(path)
		if err != nil {
			return false
		}
		_, mine, err := ownerOf(path, i)
		return err == nil && !mine
	})
}

// joinedHere tells whether this user has connected the computer. With a wrong agent.toml that is not known, and counts as yes.
func joinedHere(files host.Files) bool {
	c, err := conf.WatchOwnAgent(files.Config)
	return err != nil || c.HasJoined()
}

// waits says that a pause is there for an agent that does not run. Without one it is empty.
func waits(files host.Files, now time.Time) string {
	f, err := conf.LoadPause(files.Pause, now)
	switch {
	case err != nil:
		return fmt.Sprintf(". The file of its pause is wrong, so it is paused from the next start of the agent: %v. To end that: dmc-agent resume", err)
	case f == nil || f.Over(now):
		return ""
	case f.Until.IsZero():
		return ". It is paused from the next start of the agent, until you type: dmc-agent resume"
	}
	return ". It is paused from the next start of the agent, until " + host.Until(f.Until, now) + ". To end that before: dmc-agent resume"
}

// paused says that no new job comes, and what ends that.
func (p *program) paused(s *host.Status, now time.Time) {
	what := "Paused: no new job comes to this computer"
	if s.State == host.New {
		what += " once it is connected,"
	}
	switch {
	case !s.Paused:
	case s.WrongPause != "":
		p.say("%s, because the file of its pause is wrong: %s. To end that: dmc-agent resume", strings.TrimSuffix(what, ","), s.WrongPause)
	case s.PausedUntil == nil:
		p.say("%s until you type: dmc-agent resume", what)
	default:
		p.say("%s until %s. Then it opens by itself. To open it before: dmc-agent resume", what, host.Until(*s.PausedUntil, now))
	}
}
