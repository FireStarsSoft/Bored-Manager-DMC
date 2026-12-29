package setup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/hold"
	"github.com/FireStarsSoft/DevMachinesController/internal/host"
)

// Uninstall is dmc-agent uninstall. It takes away what is only for dmc-agent, and names the rest: that may be in use by others by now.
func Uninstall(ctx context.Context, o Options) int {
	s, code := beginWith(o, func(path string) (*conf.OwnAgent, error) {
		own, err := conf.WatchOwnAgent(path)
		if err != nil { // a slip in the file must not keep the agent here
			o.Say(fmt.Sprintf("%v. So nobody looks at a folder for jobs that only this file names.", err))
			own = &conf.OwnAgent{}
		}
		return own, nil
	})
	if s == nil {
		return code
	}
	names := s.services()
	var ours []string
	for _, name := range names {
		switch d, err := s.defined(ctx, name); {
		case err != nil: // the rest without it would leave something that starts a program which is gone
			s.say("Cannot see whether there is %s with the name %s: %v. Nothing was changed.", kindOfService, name, err)
			return Failed
		case d.other != "":
			s.say("%s has the name %s and is of another program: %s. It stays.", kindOfService, name, d.other)
		case d.there:
			ours = append(ours, name)
		}
	}
	files, others := s.belongings()
	files = slices.DeleteFunc(files, func(path string) bool { return !there(path) })
	if len(ours) == 0 && len(files) == 0 {
		s.say("dmc-agent is not installed for %s. Nothing was changed.", s.short())
		return OK
	}

	if s.throughServer() {
		s.say(cutOff, "An uninstall")
		return Wrong
	}
	if code := s.halt(ctx, ours); code != OK {
		return code
	}
	// From here on nothing new comes, and all that runs was named.
	mine := s.mine()
	end(func(p process) bool { return mine(p.path) })
	still := context.WithoutCancel(ctx) // half of it would be worse than all
	var stays []string
	for _, name := range ours {
		if err := s.define(still, name, ""); err != nil {
			stays = append(stays, fmt.Sprintf("%s: %v", name, err))
		}
	}
	paused := s.paused()
	folders, lost := s.folders() // before what says it goes
	for _, path := range files {
		if err := s.clear(path); err != nil {
			stays = append(stays, err.Error())
		}
	}
	left := slices.Concat(others, s.emptied(folders), lost)
	if len(stays) > 0 {
		s.say("Not all could be taken away: %s", strings.Join(stays, "; "))
	} else {
		s.say("dmc-agent was taken away: its program, its key, its settings%s.", map[bool]string{true: ", and " + strings.Join(ours, " and ") + " (" + kindOfService + ")"}[len(ours) > 0])
	}
	if paused != "" && !there(s.Files.Pause) {
		s.say("%s", paused)
	}
	left = append(left, s.leaves(still)...)
	if s.own.HasJoined() {
		left = append(left, fmt.Sprintf("its name at the controller. On your PC: dmc agent remove %s", s.own.Machine))
	}
	if len(left) > 0 {
		s.say("Left as it is, for you to decide:")
		for _, l := range left {
			s.say("  %s", l)
		}
	}
	if len(stays) > 0 {
		return Failed
	}
	return OK
}

// cutOff is for a session that comes through the agent of this computer. On Windows its programs end with it, and so in the middle of what
// stops the agent: then nobody starts that again, and nobody reaches the computer any more.
const cutOff = "This session comes through dmc-agent. %s stops that, and can be cut with the session before it is done. Type this at the computer or through Remote Desktop. Nothing was changed."

// halt stops the services or tasks, and returns OK when somebody has agreed to the end of each job that runs then. A job can begin while a
// question is open, or while they are stopped, and nobody has agreed to its end. So the last look comes when nothing new can come through
// them. When it finds one, they are started again before the question: a no leaves all as it was.
func (s *setup) halt(ctx context.Context, ours []string) int {
	still := context.WithoutCancel(ctx)
	var known []string
	look := func() []string {
		return slices.DeleteFunc(s.running(), func(job string) bool { return slices.Contains(known, job) })
	}
	done := "changed"
	news := look()
	for {
		for ; len(news) > 0; news = look() {
			known = append(known, news...)
			s.say("Jobs run here: %s. They end when dmc-agent is taken away.", strings.Join(news, ", "))
			if !s.Terminal {
				s.say("Nobody can be asked here, so nothing was %s.", done)
				return Unasked
			}
			if !s.yes(ctx, "Take it away?") {
				s.say("Nothing was %s.", done)
				return Failed
			}
		}
		worked := slices.DeleteFunc(slices.Clone(ours), func(name string) bool { return !s.atWork(name) })
		for _, name := range ours {
			s.stop(still, name)
		}
		s.connectionsEnd()
		if news = look(); len(news) == 0 {
			return OK
		}
		if len(worked) > 0 {
			done = "taken away"
			s.comeBack(still, worked)
		}
	}
}

// comeBack starts what halt has stopped, and says so: the sessions through it were cut.
func (s *setup) comeBack(ctx context.Context, names []string) {
	var wrong []string
	for _, name := range names {
		if name == agentName {
			os.Remove(s.Files.Status) // an agent that was ended by force leaves it, and it would count as the new one for a while
		}
		err := s.start(ctx, name)
		if err == nil {
			why := ""
			if name == agentName {
				why = s.wait(ctx, false, s.Waits.Start)
			} else if !s.serverAnswers(ctx) {
				why = "it does not answer"
			}
			if why != "" {
				err = errors.New(why)
			}
		}
		if err != nil {
			wrong = append(wrong, fmt.Sprintf("%s was not started again: %v. To start it: %s", name, err, startByHand(name)))
		}
	}
	if len(wrong) > 0 {
		s.say("A job has begun while dmc-agent was being stopped. %s", strings.Join(wrong, "; "))
		return
	}
	s.say("A job has begun while dmc-agent was being stopped, so it was started again. SSH sessions through it were cut.")
}

// jobsMost is how long a dmc-agent job may take to see that its connection has ended with the agent. Only a test changes it.
var jobsMost = 5 * time.Second

// connectionsEnd waits for that. One that was about to start the holder of its job has done so then, or does not do it any more.
func (s *setup) connectionsEnd() {
	mine := s.mine()
	brings := func(p process) bool { return p.is(wordJob) && mine(p.path) }
	for until := time.Now().Add(jobsMost); slices.ContainsFunc(processes(), brings) && time.Now().Before(until); {
		time.Sleep(lookAgain)
	}
}

// agentWorks tells whether an agent runs, also when it has not written its status yet.
func (s *setup) agentWorks() bool {
	mine := s.mine()
	_, works := s.status()
	return works || slices.ContainsFunc(processes(), func(p process) bool { return p.is(wordRun) && mine(p.path) })
}

// paused says that a pause goes with the settings; empty: there is none that counts.
func (s *setup) paused() string {
	now := time.Now()
	p, err := conf.LoadPause(s.Files.Pause, now)
	switch {
	case err != nil: // then the agent has let no job come
		return "This computer was paused, because the file of its pause was wrong. That pause is gone too."
	case p == nil || p.Over(now):
		return ""
	case p.Until.IsZero():
		return "This computer was paused until somebody resumes it. That pause is gone too."
	}
	return "This computer was paused until " + host.Until(p.Until, now) + ". That pause is gone too."
}

// folders are those for jobs: that in the home folder, those of agent.toml, and those that a job has had before their drive left the list.
// lost says of which jobs nobody can tell where they have worked.
func (s *setup) folders() (list []conf.Drive, lost []string) {
	used, unread := hold.Used(hold.Options{Config: s.Files.Config})
	for _, path := range unread {
		lost = append(lost, "what jobs may have left where nobody can tell: "+path+" does not say it. Look for folders with the name "+jobsFolder)
	}
	list = []conf.Drive{{Folder: filepath.Join(s.Home, jobsFolder)}}
	for _, d := range slices.Concat(s.own.Drives, used) {
		if !slices.ContainsFunc(list, func(o conf.Drive) bool { rel, err := filepath.Rel(o.Folder, d.Folder); return err == nil && rel == "." }) {
			list = append(list, d)
		}
	}
	return list, lost
}

// folderMost is how long a drive may take. A disk that sleeps needs some seconds to turn, and one that is broken never answers.
var folderMost = 15 * time.Second

// emptied removes the folders for jobs in which nothing is left, and names the others. Each drive is asked for itself, so one that hangs costs
// the others nothing.
func (s *setup) emptied(folders []conf.Drive) (left []string) {
	over, stop := context.WithTimeout(context.Background(), folderMost)
	defer stop()
	var all []chan string
	for _, d := range folders {
		said := make(chan string, 1)
		all = append(all, said)
		go func() { said <- s.empty(d) }()
	}
	for i, said := range all {
		why := "which cannot be looked at: its drive does not answer"
		select {
		case why = <-said:
		case <-over.Done():
			select { // it may have answered while another one was waited for
			case why = <-said:
			default:
			}
		}
		if why != "" {
			left = append(left, "the folder for jobs "+folders[i].Folder+", "+why)
		}
	}
	return left
}

// empty removes one of them when nothing is left in it, and else says what is wrong with it.
func (s *setup) empty(d conf.Drive) string {
	i, err := lstat(d.Folder)
	if d.MountedAt != "" || errors.Is(err, fs.ErrNotExist) { // what is there while the drive is not is the folder in which it is mounted
		if why := s.away(d.Folder, d.MountedAt); why != "" {
			return "which cannot be looked at: " + why
		}
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil: // such as a drive that is locked
		if of := (*fs.PathError)(nil); errors.As(err, &of) {
			err = of.Err // the path stands before it
		}
		return fmt.Sprintf("which cannot be looked at: %v", err)
	case !i.IsDir(): // somebody has made it, and it would go without a word about what is behind it
		return "which is a link or a file"
	default:
		os.Remove(filepath.Join(d.Folder, hold.Records)) // only when no record is left in it
		if err := os.Remove(d.Folder); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "which is not empty"
		}
	}
	return ""
}

// lstat is another one in the test of a drive that does not answer.
var lstat = os.Lstat

// running names the jobs that end with dmc-agent: those that the agent sees, and each that is held here. Those are found by the process that
// holds them, which is what ends: it is there also when nobody is connected to it, the agent does not run, or its drive has left the list.
// A dmc-agent job without one is just starting its own. Which one that is nobody can see, but each holder has at most one, and the last ones
// are the newest.
func (s *setup) running() (jobs []string) {
	add := func(job string) {
		if !slices.Contains(jobs, job) {
			jobs = append(jobs, job)
		}
	}
	if st, _ := s.status(); st != nil {
		for _, j := range st.Jobs {
			add(j.ID + " of " + j.Project)
		}
	}
	mine := s.mine()
	held, brings := 0, []process(nil)
	for _, p := range processes() {
		if p.is(wordJob) && mine(p.path) {
			brings = append(brings, p)
		}
		if !p.is(wordHold) || !mine(p.path) {
			continue
		}
		held++
		if n, ok := hold.NameOf(p.args[len(p.args)-1]); ok {
			add(n.Job + " of " + n.Project)
		} else {
			add(fmt.Sprintf("one of dmc run --there, process %d", p.id))
		}
	}
	for _, p := range brings[min(held, len(brings)):] {
		add(fmt.Sprintf("one that is just starting, process %d", p.id))
	}
	return jobs
}

// What an installed dmc-agent is told to be.
const (
	wordRun  = "run"
	wordHold = "hold" // it keeps a command
	wordJob  = "job"  // it brings the bytes of one
	wordIcon = "tray"
)

// is tells whether this part of dmc-agent was started with this word.
func (p process) is(word string) bool { return len(p.args) > 0 && p.args[0] == word }

// job tells whether this is the part of dmc-agent that keeps a job or brings its bytes. It goes on while the agent is changed.
func (p process) job() bool {
	return p.is(wordHold) || p.is(wordJob)
}

// process is one at work here.
type process struct {
	id   int
	path string
	args []string // without the program
}
