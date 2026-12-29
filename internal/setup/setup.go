// Package setup puts dmc-agent on a computer, and takes it away: it looks first and changes nothing, installs the agent and connects it, then
// asks for each part that jobs need and that is not there, and at the end looks at all of it again.
//
// Nobody can say yes in advance, and a part of the system is never put over one that is there in part. When something fails, only what this
// run has changed is undone: a copy that worked before works afterwards.
//
// What it does to the system goes through [System], so that a test can stand in its place. Files are only written in the folders of the user.
package setup

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/far"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// The exit codes of what is done here.
const (
	OK      = 0
	Failed  = 1  // somebody has said no, or something that was agreed to did not work
	Wrong   = 2  // this account, agent.toml, or a session that would end with the agent
	Unasked = 10 // parts are missing, and there was no terminal to ask in
	Away    = 69 // the agent cannot be installed or connected here
)

// Options say what to install and with what.
type Options struct {
	Join        *pin.Join // nil: it is only installed
	Key         PublicKey // that jobs sign in with; empty: nothing about jobs changes
	Docker, WSL bool      // the computer is to take such jobs too

	Self  string // this program, which is what is installed
	Files host.Files
	Home  string
	Place func() (free func(), err error) // see host.Place
	Times host.Times
	Waits Waits
	Awake func() (free func(), err error) // see host.KeepAwake; nil: this system does not need that

	Terminal bool // somebody can be asked
	Say      func(line string)
	Ask      func(ctx context.Context, question string) (answer string) // in small letters
	Drives   func(own *conf.OwnAgent, program string) []string          // which drives jobs use, and how to choose others with that program, line by line
	System   System

	turn *turn
}

// Waits are how long something new may take before it counts as broken.
type Waits struct {
	Start  time.Duration // an agent, until it writes its status
	Door   time.Duration // a new version of an agent that was connected, until the door has let it in
	Server time.Duration // the SSH server for jobs, until it answers
}

// UsualWaits are those of the program.
func UsualWaits() Waits {
	return Waits{Start: 30 * time.Second, Door: 3 * time.Minute, Server: 20 * time.Second}
}

// System is what changes a computer outside the folders of the user, and what says who the user is.
type System struct {
	Refuse func() string // why nothing can be installed with these rights; empty: it can
	// Run runs a command of the system and returns what it has printed. An error has that text too.
	Run func(ctx context.Context, name string, args ...string) (string, error)
	// Show runs one in this terminal, where it can ask for a password. It is only called after a yes.
	Show func(ctx context.Context, name string, args ...string) error
	// Get opens a file in the internet. It is only called after a yes.
	Get func(ctx context.Context, url string) (io.ReadCloser, error)
	// Start starts a program that outlives this one and what this one belongs to. ended waits for its end. Only on Windows: Linux has units.
	Start func(program string, args ...string) (ended func() error, err error)
	Root  string // stands before the fixed paths of the system. Only for tests
}

// setup is one run.
type setup struct {
	Options
	user   string // as this system calls the account
	own    *conf.OwnAgent
	called string // as the new code calls this computer
	have   have

	failed  bool        // something that was agreed to
	unasked bool        // the update was not made, because nobody could be asked
	on      bool        // Start at Sign-In was off, and this run has turned it on again
	keyed   bool        // Windows: this run has written the file with the keys for jobs
	wasUp   bool        // the agent was connected before the update
	gone    func() bool // the window has closed, and the system ends this program within seconds; nil: nobody would tell
	apart   bool        // this is the update in its own unit: what it says is read only when it has ended
	lost    bool        // another install has the turn since the update in its own unit has ended

	runs    []byte                              // the hash of the program that runs as the agent; nil: it is that of Self
	next    *conf.Program                       // what the program of before puts in its place, see change; nil: this is the new one
	version string                              // of the only agent whose status counts; empty: of every one
	verdict string                              // see proves
	clock   func() (wall, steady time.Duration) // both since any time on; nil: that of this computer. Only a test changes it
}

// have is what the last look at the parts has found.
type have struct {
	server, key, always bool     // an SSH server that answers; the key for jobs; the agent runs while nobody is signed in
	port                int64    // of that server
	print               string   // the fingerprint of it
	inside              bool     // container jobs, or jobs in WSL
	why, later          string   // not inside: why, and what to do
	others              []string // the other keys that may sign in, see PublicKey.others; only when a key is named, and is in place
	keys                string   // the file with them
	lacks               string   // what is not as it has to be of an SSH server that answers all the same. Then server is false
	takes               bool     // and jobs go through that one, as before
}

// part is something that jobs need beside the agent.
type part struct {
	host.Step
	jobs  bool // it is only for jobs
	first bool // it is asked for before those that stand above it
	ask   *question
	do    func(ctx context.Context) error // after a yes
}

func begin(o Options) (*setup, int) { return beginWith(o, conf.LoadOwnAgent) }

func beginWith(o Options, load func(path string) (*conf.OwnAgent, error)) (*setup, int) {
	s := &setup{Options: o}
	if why := o.System.Refuse(); why != "" {
		s.say("%s Nothing was changed.", why)
		return nil, Wrong
	}
	u, err := user.Current()
	if err != nil {
		s.say("Cannot tell the name of this account: %v. Nothing was changed.", err)
		return nil, Wrong
	}
	s.user = u.Username
	if s.own, err = load(o.Files.Config); err != nil {
		s.say("%v. Nothing was changed.", err)
		return nil, Wrong
	}
	return s, OK
}

// Install is dmc-agent install.
func Install(ctx context.Context, o Options) int {
	if o.turn = new(turn); !o.take(0) {
		o.Say(takenNow)
		return Failed
	}
	defer o.turn.give()
	s, code := begin(o)
	if s == nil {
		return code
	}
	good := s.look(ctx)
	if ctx.Err() == nil && !good {
		return Away
	}
	parts := s.parts(ctx)
	if ctx.Err() != nil { // then the look says nothing about this computer
		s.say("Stopped. Nothing was changed.")
		return Failed
	}
	for _, p := range parts {
		s.step(p.Step)
	}
	if code := s.agent(ctx); code != OK {
		return code
	}
	if s.on { // the SSH server for jobs was off with it
		parts = s.parts(ctx)
	}
	unasked := s.questions(ctx, parts)
	stopped := ctx.Err() != nil
	if stopped {
		s.say("Stopped. What was not done until now is not done. The same line again goes on with it.")
	}
	code = s.finish(context.WithoutCancel(ctx)) // what it says about this computer has to be true, also after a Ctrl-C
	switch {
	case code != OK:
		return code
	case stopped:
		return Failed
	case unasked || s.unasked:
		return Unasked
	case s.failed:
		return Failed
	}
	return OK
}

func (s *setup) say(format string, args ...any) { s.Say(fmt.Sprintf(format, args...)) }

func (s *setup) step(p host.Step) {
	s.say("  %-5s %-14s %s", cmp.Or(map[string]string{host.StepNone: "--"}[p.State], p.State), p.Name, p.Text)
}

// yes asks a question to which Enter and every other word than yes is a no.
func (s *setup) yes(ctx context.Context, question string) bool {
	if !s.Terminal {
		return false
	}
	answer := s.Ask(ctx, question+" [y/N] ")
	return answer == "y" || answer == "yes"
}

// typed is a command of the installed dmc-agent as somebody types it here.
func (s *setup) typed(words string) string { return Typed(s.target()) + " " + words }

// jobs says whether the computer is to take jobs, or does so already: an option that is missing takes nothing away.
func (s *setup) jobs() bool { return s.Key.text != "" || s.own.SSHPort != nil }

// again says that this computer has joined with this code before, so this is a repair.
func (s *setup) again() bool {
	return s.Join != nil && s.own.HasJoined() && s.own.Joined == s.Join.Secret.Hash()
}

// name is this computer in a sentence.
func (s *setup) name() string { return cmp.Or(s.called, s.own.Machine, "this computer") }

// ---- 1. look, and change nothing ----

// room is what the programs need, with some to spare.
const room = 200 << 20

// look tells whether the agent can be installed and connected. When it cannot, it has said why.
func (s *setup) look(ctx context.Context) bool {
	var door, more []host.Step
	head := "dmc-agent " + host.Version
	used := ""
	switch {
	case s.Join == nil:
	case s.again():
		door = []host.Step{{Name: "Code", State: host.StepOK, Text: "used here before, for " + s.own.Machine + ": this is a repair"}}
		head += " for " + s.own.Machine + ", from " + s.Join.Address
	default:
		var machine string
		if door, machine, used = s.door(ctx); machine != "" {
			head += " for " + machine
			s.called = machine
		}
		head += ", from " + s.Join.Address
	}
	s.say("%s", head)
	s.say("Looking at this computer. Nothing is changed yet.")
	steps := s.here(ctx)
	if free, err := space(existing(filepath.Dir(s.target()))); err != nil {
		more = append(more, host.Step{Name: "Disk", State: host.StepFail, Text: err.Error()})
	} else if free < room {
		more = append(more, host.Step{Name: "Disk", State: host.StepFail, Text: fmt.Sprintf("%d MB are free in %s, and %d are needed", free>>20, filepath.Dir(s.target()), room>>20)})
	}
	if _, err := s.before(ctx); err != nil {
		more = append(more, host.Step{Name: "Agent", State: host.StepFail, Text: err.Error()})
	}
	if ctx.Err() != nil {
		return false
	}
	good := true
	for _, p := range slices.Concat(steps, more, door) {
		s.step(p)
		good = good && p.State != host.StepFail
	}
	switch {
	case used != "":
		s.say("This code was used. Another computer may have joined as %s.", used)
		s.say("On your PC: dmc agent remove %s, then dmc agent add %s", used, used)
	case !good:
		s.say("dmc-agent cannot be installed like this. Nothing was changed.")
	}
	return good
}

// account is the row of the account, and says whether an agent has a place here.
func (s *setup) account(good string) host.Step {
	if _, works := s.status(); !works { // else it is there already
		free, err := s.Place()
		if err != nil {
			return host.Step{Name: "Account", State: host.StepFail, Text: err.Error()}
		}
		free()
	}
	return host.Step{Name: "Account", State: host.StepOK, Text: s.short() + ", " + good}
}

// short is the name of the account without that of the computer.
func (s *setup) short() string { return s.user[strings.LastIndexByte(s.user, '\\')+1:] }

// apart is how far the clocks may be from each other without a word.
const apart = time.Minute

// door asks whether the code is good, and does not use it up. machine is empty when it is not; used names the machine when that is why.
func (s *setup) door(ctx context.Context) (steps []host.Step, machine, used string) {
	code := host.Step{Name: "Code", State: host.StepNone, Text: "not checked"}
	address := s.Join.Address
	port, open := host.Port(ctx, address)
	last := port[len(port)-1]
	if !open {
		for _, p := range port {
			if p.State == host.StepFail {
				last = p
			}
		}
		if last.Name == "Port" {
			last.Text = address[:strings.LastIndexByte(address, ':')+1] + last.Text
		}
		return []host.Step{{Name: "Controller", State: host.StepFail, Text: last.Text + ". Does dmc-door run there, and does the firewall there let this network in?"}, code}, "", ""
	}
	who := host.Step{Name: "Controller", State: host.StepOK, Text: address[:strings.LastIndexByte(address, ':')+1] + last.Text + ", the controller of this code"}
	key, err := s.shown()
	if err != nil {
		return []host.Step{{Name: "Key", State: host.StepFail, Text: err.Error()}}, "", ""
	}
	a, err := far.Way{Machine: s.own.Machine, Address: address, Doors: []pin.Fingerprint{s.Join.Door}, Key: key, Times: s.Times.Door}.Check(ctx, s.Join.Secret)
	var t *far.Trouble
	switch {
	case errors.As(err, &t) && t.Stage == far.AtAnswer: // the door has proven who it is, and says no
		code.State, code.Text = host.StepFail, err.Error()
		return []host.Step{who, code}, "", view.Clean(a.Used, 100)
	case err != nil:
		who.State, who.Text = host.StepFail, err.Error()
		return []host.Step{who, code}, "", ""
	case !a.Controller:
		who.State, who.Text = host.StepFail, address+" answers, and the controller behind it does not run. Start it, then paste this line again"
	}
	machine = view.Clean(a.Machine, 100)
	code.State, code.Text = host.StepOK, fmt.Sprintf("for %s, %s left", machine, view.Ago(time.Duration(a.LeftS)*time.Second))
	clock := host.Step{Name: "Clock", State: host.StepOK}
	skew := time.Since(a.Now)
	clock.Text = view.Ago(max(skew, -skew)) + " apart"
	if max(skew, -skew) > apart {
		clock.State, clock.Text = host.StepNone, clock.Text+". Nothing here depends on it, but the times of jobs will look wrong"
	}
	return []host.Step{who, code, clock}, machine, ""
}

// shown is the key that the door sees while nothing may change: that of this computer, or one that nobody keeps.
func (s *setup) shown() (pin.Key, error) {
	if _, err := os.Lstat(s.Files.Key); err != nil {
		return pin.NewKey()
	}
	return pin.OpenKey(s.Files.Key)
}

// ---- 3. the agent ----

// jobsFolder is where jobs work, in the home folder, for as long as nobody has chosen drives.
const jobsFolder = conf.JobsFolder

func (s *setup) agent(ctx context.Context) int {
	joined := s.own.HasJoined()
	unmake := func() {}
	var starts []string // the files that this run has written for the icon at the sign-in
	if s.jobs() && s.own.Drives == nil {
		folder := filepath.Join(s.Home, jobsFolder)
		switch err := os.Mkdir(folder, 0o700); {
		case err == nil:
			unmake = func() { os.Remove(folder) }
		case !errors.Is(err, os.ErrExist):
			s.say("Cannot make the folder for jobs: %v. Nothing was changed.", err)
			return Away
		}
	}
	how, take, err := s.put(ctx)
	undo := func() string {
		defer unmake()
		switch {
		case take != nil:
			off := map[bool]string{true: " Start at Sign-In is off again."}[s.on]
			if left := take(); len(left) > 0 {
				if len(starts) > 0 && there(s.target()) {
					left = append(left, fmt.Sprintf("with the new program stays what starts its icon at the sign-in. Delete %s too", strings.Join(starts, " and ")))
				}
				return notUndone(left)
			}
			if how == inPlace {
				return "The agent stays as it was." + off
			}
			return "What this line had installed was taken away again." + off
		case how == "Updated" || how == "Repaired":
			stays := map[bool]string{true: "The new version stays", false: "What was repaired stays"}[how == "Updated"]
			if s.wasUp {
				return stays + ", and the connection that was there before goes on."
			}
			return stays + "."
		}
		return "The agent stays as it was."
	}
	if err != nil {
		unmake()
		if errors.Is(err, errCutOff) {
			s.say(cutOff, map[bool]string{true: "A repair", false: "An update"}[alike(s.Self, s.target())])
			return Wrong
		}
		s.say("The agent was not installed: %v", err)
		return Away
	}
	if s.lost {
		s.say("%s: %s. This ends here, because %s.", how, s.target(), takenThen)
		return Failed
	}
	icon := ""
	if how == installed { // later its file is missing only when somebody has removed it
		folder, away := unmake, func() {}
		starts, away, icon = s.signIn()
		unmake = func() {
			if !there(s.target()) { // while the program is still there, the next run finds it and does not write the file again
				away()
			}
			folder()
		}
	}
	again := map[bool]string{true: " Start at Sign-In was off. It is on again."}[s.on]
	if s.Join == nil && !joined {
		s.say("dmc-agent %s is installed%s. It is not connected and sends nothing yet.%s", host.Version, s.asService(), again)
	} else {
		s.say("%s: %s, and %s.%s", how, s.target(), s.service(), again)
	}
	if icon != "" {
		s.say("%s", icon)
	}
	if s.Join == nil && !joined {
		return OK
	}
	if s.Join == nil || s.again() {
		s.settle(ctx)
		s.drives()
		return OK
	}
	return s.connect(ctx, undo)
}

// connect uses the code. When that does nothing, undo takes back what was installed, and says what is left.
func (s *setup) connect(ctx context.Context, undo func() string) int {
	_, missing := os.Lstat(s.Files.Key)
	key, err := pin.OpenKey(s.Files.Key)
	own, loaded := conf.LoadOwnAgent(s.Files.Config)
	if err = errors.Join(err, loaded); err != nil {
		s.say("%v. %s", err, undo())
		return Away
	}
	if own.HasJoined() {
		s.say("Until now this computer is %s at %s. The new connection takes the place of that one.", own.Machine, own.Address)
	}
	j := host.Joining{Files: s.Files, Home: s.Home, Place: s.Place, Times: s.Times, Code: *s.Join, Key: key, Conf: own, Typed: Typed(s.target())}
	machine, since, err := j.Connect(ctx)
	if machine == "" { // the code did nothing
		left := undo()
		var t *far.Trouble
		if unsure := errors.As(err, &t) && t.Stage == far.AtAnswer && !strings.HasPrefix(t.Error(), "the door says: "); missing != nil && !unsure {
			os.Remove(s.Files.Key)
			os.Remove(filepath.Dir(s.Files.Key))
		}
		s.say("It could not connect: %v", err)
		s.say("%s", left)
		return Away
	}
	if now, e := conf.LoadOwnAgent(s.Files.Config); e == nil {
		s.own = now
	}
	s.called = machine
	s.drives()
	if err != nil {
		s.say("%v", err) // it has joined, and the rest goes on without the controller
		return OK
	}
	s.say("Connected: the controller took the first report of %s at %s. The code is used up.", machine, since.Local().Format("15:04:05"))
	return OK
}

// drives says where jobs work now.
func (s *setup) drives() {
	if st, _ := s.status(); !s.jobs() || st == nil || s.Drives == nil {
		return
	}
	for _, l := range s.Drives(s.own, s.target()) {
		s.say("%s", l)
	}
}

// settle waits until the agent is connected, but not for long: it goes on trying by itself.
func (s *setup) settle(ctx context.Context) (why string) {
	return s.wait(ctx, true, s.Waits.Start)
}

// ---- 5. look again ----

func (s *setup) finish(ctx context.Context) int {
	s.parts(ctx)
	if s.jobs() && s.have.server && s.have.key {
		if err := s.open(s.have.port); err != nil {
			s.say("Cannot write the port of the SSH server into agent.toml: %v", err)
			s.failed = true
		}
	}
	joined := s.own.HasJoined()
	good := []string{"agent runs"}
	var bad []string
	if why := s.wait(ctx, joined, s.Waits.Start); why != "" {
		if _, works := s.status(); !works {
			good = nil
		}
		bad = append(bad, "the agent: "+why)
	} else if joined {
		good = append(good, "controller takes its reports")
	}
	if !joined {
		for _, b := range bad {
			s.say("Not right yet: %s", b)
		}
		s.say("Next: %s", s.typed("connect"))
		return map[bool]int{true: OK, false: Away}[len(bad) == 0]
	}
	if s.jobs() {
		if s.have.server {
			good = append(good, "SSH server answers")
		}
		if s.have.key && s.Key.text != "" {
			good = append(good, "the key is in place")
		}
	}
	if len(good) > 0 {
		s.say("Checked again: %s.", strings.Join(good, ", "))
	}
	for _, b := range bad {
		s.say("Not right yet: %s", b)
	}
	if s.jobs() && s.have.server && s.have.print != "" {
		s.say("Fingerprint of this SSH server: %s", s.have.print)
	}
	if s.jobs() && s.have.key && len(s.have.others) > 0 {
		s.say("%s in %s may sign in here too:", count(s.have.others), s.have.keys)
		for _, line := range shown(s.have.others, mostOthers) {
			s.say("%s", line)
		}
		s.say("To take one away, delete its line there.")
	}
	if where, free := s.dockerData(); (s.Docker || s.WSL) && s.have.inside && where != "" && !slices.ContainsFunc(s.own.Reads(s.Home).Drives, func(d conf.Drive) bool { return driveOf(d.Folder) == where }) {
		text := fmt.Sprintf("Docker keeps its data on %s, %d GiB free. Container jobs write there, and dmc does not watch %s.", where, free>>30, where)
		if where != "/" { // jobs get no folder of their own there
			text += fmt.Sprintf(" To let jobs use %s too, type %s", where, s.typed("drive add "+where))
		}
		s.say("%s", text)
	}
	s.able()
	if len(bad) > 0 {
		return Away
	}
	return OK
}

// open writes down where the agent finds the SSH server. Without that line it carries no session.
func (s *setup) open(port int64) error {
	unlock, err := conf.LockOwnAgent(context.Background(), s.Files.Config)
	if err != nil {
		return err
	}
	defer unlock()
	own, err := conf.LoadOwnAgent(s.Files.Config)
	if err != nil {
		return err
	}
	if own.SSHPort == nil || *own.SSHPort != port {
		own.SSHPort = &port
		if err := own.Save(s.Files.Config); err != nil {
			return err
		}
	}
	s.own = own
	return nil
}

// able says what this computer can do now, what it cannot, and how to change that.
func (s *setup) able() {
	h := s.have
	if !s.jobs() {
		s.say("%s is measured, and takes no job.", s.name())
		return
	}
	if h.takes {
		again := "install"
		if s.Key.text != "" {
			again += " --jobs " + s.Key.text
		}
		s.say("The SSH server for jobs answers, and is not as it has to be: %s. Jobs go through it as before. To put that right: %s", h.lacks, s.typed(again))
	} else if !h.server || !h.key {
		why := "there is no SSH server for jobs that answers"
		switch {
		case h.lacks != "":
			why = "the SSH server for jobs answers, and is not as it has to be: " + h.lacks
		case h.server:
			why = "the key for jobs is missing"
		}
		s.say("%s is measured but takes no job: %s.", s.name(), why)
		if s.Key.text != "" {
			s.say("To change that later: %s", s.typed("install --jobs "+s.Key.text))
			s.say("After that, on your PC: dmc agent add %s", s.name())
		}
		return
	}
	text := s.readyFor()
	inside := s.Docker || s.WSL
	if inside && !h.inside {
		text += fmt.Sprintf(" No %s: %s.", insideJobs, h.why)
	}
	s.say("%s", text)
	if s.Join != nil || s.Key.text != "" { // else it is only an update, and nobody waits for it there
		s.say("Your PC tests the sign-in now, then opens %s.", s.name())
	}
	if inside && !h.inside {
		s.say("%s", h.later)
		s.say("  dmc agent add %s", s.name())
	}
}
