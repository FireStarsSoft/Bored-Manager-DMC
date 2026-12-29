package setup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/hold"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// Uninstall is dmc-agent uninstall. It takes away what is only for dmc-agent, and names the rest: that may be in use by others by now.
func Uninstall(ctx context.Context, o Options) int {
	if o.turn = new(turn); !o.take(0) {
		o.Say(takenNow)
		return Failed
	}
	defer o.turn.give()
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
	var behind []string
	for _, path := range files {
		more, err := s.clear(path)
		if err != nil {
			stays = append(stays, err.Error())
		}
		behind = append(behind, more...)
	}
	left := slices.Concat(others, behind, s.emptied(folders), lost)
	if len(stays) > 0 {
		s.say("Not all could be taken away: %s", strings.Join(stays, "; "))
	} else {
		s.say("dmc-agent was taken away%s: its program, its key, its settings%s.",
			map[bool]string{true: " as far as it could be found"}[slices.ContainsFunc(behind, func(text string) bool { return strings.HasPrefix(text, unseen) })],
			map[bool]string{true: ", and " + strings.Join(ours, " and ") + " (" + kindOfService + ")"}[len(ours) > 0])
	}
	if paused != "" && !there(s.Files.Pause) {
		s.say("%s", paused)
	}
	left = append(left, s.leaves(still)...)
	if s.own.Direct != nil {
		left = append(left, fmt.Sprintf("TCP port %d in the firewall, if it was opened for direct connections. To close it, an administrator types: %s", *s.own.Direct, closesDirect(*s.own.Direct)))
	}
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

// ownFiles are the names of all that this program writes into its folders, in small letters. They count only where a folder of it is a link:
// what lies beside them there may be of anybody. <seat> and <release> are the folders that only this program names so, see known.
var ownFiles = append([]string{
	"agent.toml", "agent.toml.lock", "agent.toml.[0-9]*.tmp", "key", "key." + anyText + ".tmp", "pause.json", "pause.json.[0-9]*.tmp",
	"update.json", "update.json.lock", "update.json.[0-9]*.tmp",
	"status.json", "status.json.tmp", "speed.json", "speed.json.tmp", "speed.json.lock", "agent.log", "agent.log.old",
	"dmc-agent.exe", "dmc-agent.new.exe", "dmc-agent.before.exe", "dmc-agent.before-[0-9]*.exe", "dmc-agent-removed-[0-9]*.exe", "dmc-agent.exe.back", "dmc-agent.task.xml", "dmc-ssh.task.xml",
	"jobs/<seat>/where.json", "jobs/<seat>/where.json.tmp", "jobs/<seat>/where-s*.json", "jobs/<seat>/where-s*.json.tmp",
	"jobs/<seat>/works", "jobs/<seat>/works-s*", "jobs/<seat>/lock", "jobs/<seat>/old",
	"dmc-agent.new.exe.part",
	"openssh/sshd_config", "openssh/host_key", "openssh/host_key.pub", "openssh/authorized_keys", "openssh/authorized_keys.tmp", "openssh/sshd.log",
}, releaseFiles...)

// anyText is what rand.Text makes, in small letters.
var anyText = strings.Repeat("[a-z2-7]", 26)

// ownFolders are the folders in them.
var ownFolders = []string{"jobs", "jobs/<seat>", "openssh", "openssh/<release>", "openssh/<release>/_manifest", "openssh/<release>/_manifest/spdx_[0-9]*"}

func isOne(patterns []string, name string) bool {
	name = strings.ToLower(known(name))
	return slices.ContainsFunc(patterns, func(p string) bool { ok, _ := path.Match(p, name); return ok })
}

// known writes <seat> for the folder of a job, and <release> for that of a version of OpenSSH. A folder of somebody else keeps its name.
func known(name string) string {
	words := strings.Split(name, "/")
	if len(words) < 2 {
		return name
	}
	switch {
	case words[0] == "jobs":
		if n, ok := hold.NameOf(words[1]); ok && n.Step == "" {
			words[1] = "<seat>"
		}
	case words[0] == "openssh" && releaseFolder.MatchString(words[1]):
		words[1] = "<release>"
	}
	return strings.Join(words, "/")
}

// isLink tells whether a folder is a link, or a junction of Windows. To remove it removes nothing of what is behind it.
func isLink(dir string) bool {
	i, err := os.Lstat(dir)
	return err == nil && i.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0
}

// clearLinks is for a folder of dmc-agent that is a link, or has one in it: what this program has written behind it is removed by its name, and
// then the link. left names the real folder, and what is still there. keep is a file that stays for now.
func clearLinks(dir, keep string) (left []string, err error) {
	if isLink(dir) {
		return clearLink(dir, "", keep)
	}
	for _, name := range []string{"jobs", "openssh"} {
		if in := filepath.Join(dir, name); isLink(in) {
			more, wrong := clearLink(in, name, keep)
			left, err = append(left, more...), errors.Join(err, wrong)
		}
	}
	return left, err
}

func clearLink(link, name, keep string) (left []string, err error) {
	i, err := os.Stat(link)
	if err == nil && !i.IsDir() {
		return nil, os.Remove(link) // to a file, and that is no folder of dmc-agent
	}
	to := behindLinks(link)
	if err != nil {
		if text, wrong := os.Readlink(link); wrong == nil {
			to = text
		}
		return []string{fmt.Sprintf(unseen+"%s, which cannot be looked at. %s was a link to it", to, link)}, os.Remove(link)
	}
	strange, _, err := clearOwn(to, name, keep)
	if err != nil {
		return nil, err // the link stays too: the next uninstall needs it
	}
	text := "the folder " + to + ", which is empty now"
	if keep != "" && sameFile(filepath.Dir(keep), to) {
		text = "the folder " + to + ", in which there is only this program now"
	}
	if len(strange) > 0 {
		text = "the folder " + to + " with what is not of dmc-agent: " + strings.Join(strange[:min(len(strange), mostNamed)], ", ")
		if n := len(strange) - mostNamed; n > 0 {
			text += fmt.Sprintf(" and %d more", n)
		}
	}
	return []string{text + ". " + link + " was a link to it"}, os.Remove(link)
}

// unseen begins what is said of a folder that is behind a link and is not there, such as that of a drive that is away: its key is there too.
const unseen = "what may be in the folder "

// mostNamed is how many files of others are named.
const mostNamed = 5

// clearOwn removes the files of this program in a folder, and the folders in it that are empty after that. name is that of the folder, from the
// folder of dmc-agent on, or empty. strange is what else is in it.
func clearOwn(dir, name, keep string) (strange []string, some bool, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, false, err
	}
	for _, e := range entries {
		file, as := filepath.Join(dir, e.Name()), path.Join(name, e.Name())
		i, wrong := os.Stat(file)
		switch {
		case wrong == nil && sameFile(file, keep):
		case isLink(file) || wrong != nil: // whoever has made it knows what is behind it
			strange = append(strange, view.Clean(as, 200))
		case i.IsDir() && isOne(ownFolders, as):
			more, any, wrong := clearOwn(file, as, keep)
			strange, some, err = append(strange, more...), some || any, errors.Join(err, wrong)
			if len(more) == 0 && wrong == nil {
				if !any && as != "jobs" && as != "openssh" || os.Remove(file) != nil { // never more than an empty folder
					strange = append(strange, view.Clean(as, 200))
				}
			}
		case !i.IsDir() && isOne(ownFiles, as):
			some = true
			err = errors.Join(err, remove(file))
		default:
			strange = append(strange, view.Clean(as, 200))
		}
	}
	return strange, some, err
}

// remove removes a file or a folder with programs that have just ended: they may keep their files for a moment.
func remove(path string) (err error) {
	for range 10 {
		if err = os.RemoveAll(path); err == nil {
			return nil
		}
		time.Sleep(lookAgain)
	}
	return err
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
