package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/door"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/site"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// agentCommands are those behind dmc agent. Without one of them it runs the agent of this computer.
var agentCommands = []command{
	{"agent add", "<name>", "for the owner: let a machine in, or go on with one that is not finished", moreAdd, agentAdd},
	{"agent line", "<kind>", "for the owner: the line that only installs dmc-agent, for linux or windows", "", agentLine},
	{"agent update", "[<machine> ...]", "for the owner: bring a newer dmc-agent to machines that take jobs", moreUpdate, agentUpdate},
	{"agent remove", "<name>", "for the owner: cut a machine off and take it out", moreRemove, agentRemove},
	{"agent there", "", "the part of dmc agent add at the controller; dmc starts it by itself", "", siteMain},
}

// agentWord finds the command of dmc agent <word>.
func agentWord(args []string) (command, bool) {
	if len(args) > 0 {
		for _, c := range agentCommands {
			if c.name == "agent "+args[0] {
				return c, true
			}
		}
	}
	return command{}, false
}

const codeStopped = 130 // Ctrl+C

// The pauses between two looks at a machine that somebody is setting up, and the longest waiting for one that works to open. An ssh server
// may count the visits of the ones who do not sign in, so it is asked less often.
var (
	lookPause = 2 * time.Second
	sshdPause = 6 * time.Second
	openMost  = 4 * time.Minute  // a machine rests for a minute after its agent has connected
	tickMost  = 20 * time.Second // the controller reads the marks with each tick
)

// adding is one run of dmc agent add.
type adding struct {
	*talk
	d    *desk
	far  *distant
	home string
	self string // the path of this program

	name  string
	k     *site.Known
	kind  string
	alias string // of its runner for ssh
	job   string // that runner
	key   string // the .pub file

	makes  bool   // that one is not there yet: dmc makes it after the last yes
	keygen string // with this program

	jobs, containers bool // wanted
	labelled         bool // the runner of a Linux machine has the label docker
	invited          bool // a line was printed in this run
	told             bool // he has heard of the computer that has joined, and that is the one: it has used the line of this run, or he has said so
	again            bool // it is well, and joins once more all the same
	closes           bool // the other half closes the machine before it forgets the key
	short            bool // something was left out that was wanted: the exit code says it
	untold           bool // the other half may have closed the machine for a line, and nobody has been told

	named time.Time // when the computer had joined of which he has heard since the line was there
}

func agentAdd(c command, args []string, s streams) int {
	name, code, ok := c.parse(newFlags(c.name), args, s)
	if !ok {
		return code
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	a, err := newAdding(ctx, s, name)
	if err != nil {
		return s.fail(err)
	}
	defer a.close()
	return a.end(ctx, a.run(ctx))
}

func newAdding(ctx context.Context, s streams, name string) (*adding, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	d, err := newDesk()
	if err != nil {
		return nil, err
	}
	d.stopped = ctx
	return &adding{talk: newTalk(s), d: d, far: &distant{to: d.conf.Command}, home: home, self: self, name: name}, nil
}

func (a *adding) close() {
	a.d.close()
	a.far.close()
}

// These end a run when all is said already.
var (
	errShut = errors.New("the machine is not open")
	errNo   = errors.New("nothing was changed")
)

// end turns the end of a run into an exit code.
func (a *adding) end(ctx context.Context, err error) int {
	switch {
	case ctx.Err() != nil:
		if news(err) {
			a.fail(err)
		}
		var l *lost
		if a.untold && !errors.As(err, &l) {
			still, stop := context.WithTimeout(context.WithoutCancel(ctx), siteWithin)
			defer stop()
			a.d.stopped = still
			if m, _, err := a.now(); err == nil && m != nil && m.Untested { // it was open a moment ago
				a.closed()
			} else {
				a.tell("%s", a.says())
			}
		}
		a.tell("Stopped. What is done stays; dmc agent add %s goes on from here.", a.name)
		return codeStopped
	case errors.Is(err, errNo):
		return codeWrite
	case err == nil && a.short, errors.Is(err, errShut):
		return codeAway
	case err == nil:
		return codeOK
	}
	return a.fail(err)
}

// there asks the other half about this machine.
func (a *adding) there(ctx context.Context, q site.Ask) (site.Answer, error) {
	if err := ctx.Err(); err != nil {
		return site.Answer{}, err // a change does not end with ctx, so it must not begin after it either
	}
	q.Machine = a.name
	if restarts(q.Want) {
		a.d.close() // this connection would be cut, and a new one may meet a controller that is just stopping
		a.tell("Waiting for the controller to come back. Ctrl+C takes effect after that.")
	}
	return a.far.ask(ctx, q)
}

// now is what the controller says of the machine. It can be nil.
func (a *adding) now() (*view.Machine, *view.Answer, error) {
	v, err := a.d.look(wire.Read{What: "machines"})
	if err != nil {
		return nil, nil, err
	}
	return machineOf(v, a.name), v, nil
}

// closed says that this command has closed the machine for its line.
func (a *adding) closed() {
	until := "it is tested"
	if !a.jobs {
		until = "its agent has connected"
	}
	a.tell("%s takes no new job from now on, until %s. Jobs that run there go on.", a.name, until)
}

// agree asks the other half what it knows, when its files and the running controller say the same of the machine. Otherwise that half closes it, says how
// they differ and that the controller has to be restarted, and this run ends with it. From here on job and alias are those that the controller has.
func (a *adding) agree(ctx context.Context) error {
	r, err := a.there(ctx, site.Ask{Want: site.Agree})
	if err != nil {
		return err
	}
	if r.Look == nil {
		return a.far.stranger()
	}
	a.k = r.Look
	if r := a.k.Runner(); r != nil {
		a.job, a.alias = r.Name, r.SSH
	}
	return nil
}

// unknown ends a run, also one that waits: the controller answers, but it does not know the machine.
func (a *adding) unknown(ctx context.Context) error {
	if err := a.agree(ctx); err != nil {
		return err
	}
	return &failure{codeAway, &said{text: fmt.Sprintf("the controller did not know %s a moment ago, and knows it now. Type dmc agent add %s again", a.name, a.name)}}
}

// settled looks until the controller has read the mark of the machine, or has seen that it is gone: that takes until its next tick. When it does
// not come, the last look counts.
func (a *adding) settled(ctx context.Context, untested bool) (m *view.Machine, v *view.Answer, err error) {
	until := time.Now().Add(tickMost)
	var last error
	err = a.wait(ctx, lookPause, func() (bool, error) {
		m, v, last = a.now()
		return time.Now().After(until) || last == nil && (m == nil || m.Untested == untested || untested && !a.takes(v)), last
	})
	return m, v, errors.Join(err, last)
}

// takes tells whether the controller has a runner for the machine or for one inside it. Without one no job goes there, and it shows no mark.
func (a *adding) takes(v *view.Answer) bool { return len(site.Ways(v, a.name)) > 0 }

// says is a sentence about what the controller says now. No text here calls a machine open, closed or paused because this command has asked for
// that before: somebody else can have changed it since.
func (a *adding) says() string {
	m, v, err := a.now()
	switch {
	case err != nil:
		return fmt.Sprintf("It is not known whether %s takes jobs now: %v. dmc machines shows it.", a.name, err)
	case m == nil:
		return fmt.Sprintf("The controller does not know %s now.", a.name)
	case !a.takes(v): // it shows such a machine as open, and shows no mark
		return fmt.Sprintf("The controller has no runner for %s, so no job goes there.", a.name)
	case m.Untested:
		return a.name + " stays closed."
	case m.Paused && !m.PausedUntil.IsZero():
		return fmt.Sprintf("%s is paused until %s.", a.name, clock(v, m.PausedUntil))
	case m.Paused:
		return a.name + " is paused."
	case m.Open:
		return a.name + " is open for jobs."
	case m.Closed != nil:
		return fmt.Sprintf("%s is not open: %s.", a.name, m.Closed.Why)
	}
	return a.name + " is not open."
}

var likeID = regexp.MustCompile(`^m[0-9]+$`)

func (a *adding) run(ctx context.Context) error {
	r, err := a.there(ctx, site.Ask{Want: site.Look})
	if err != nil {
		return err
	}
	k := r.Look
	if k == nil {
		return a.far.stranger()
	}
	a.k, a.name, a.kind = k, k.Machine, k.Kind
	wrong := func(format string, args ...any) error { return &failure{codeWrong, fmt.Errorf(format, args...)} }
	switch {
	case !k.There && likeID.MatchString(a.name):
		return wrong("there is no machine with the ID %s; a new one gets its ID by itself", a.name)
	case !k.There:
		if why := conf.WrongMachine(a.name); why != "" {
			return wrong("%s", why)
		}
	case k.Marked && (k.Inside != "" || k.Here):
		if err := a.lone(ctx); err != nil {
			return err
		}
	}
	switch {
	case !k.There:
	case k.Inside != "":
		return wrong("%s is inside %s and has no agent of its own: dmc agent add %s", a.name, k.Inside, k.Inside)
	case k.Here:
		return wrong("the controller runs on %s and measures it itself: it needs no agent", a.name)
	}
	if k.There {
		return a.known(ctx)
	}
	return a.create(ctx)
}

// lone ends what an earlier run has begun, before somebody has put the machine into another one, or the controller onto it: no agent of its own will come.
func (a *adding) lone(ctx context.Context) error {
	ok, err := a.yes(ctx, "%s is still closed for jobs, because dmc agent add has not come to its end. It has no agent of its own any more. Forget its key at the door, and keep it closed no longer?", a.name)
	if err != nil || !ok {
		return err
	}
	if _, err := a.there(ctx, site.Ask{Want: site.Unpin}); err != nil {
		return err
	}
	m, _, _ := a.settled(ctx, false) // without an answer the next line says so
	if ctx.Err() != nil {
		return ctx.Err()
	}
	a.tell("Its key is forgotten. %s", a.says())
	if m != nil && m.Untested {
		a.tell("The running controller still has it as it was before. Restart the controller, then type dmc agent add %s again. If it says this once more after that, update dmc on the controller.", a.name)
	}
	return nil
}

// line lets a computer in and brings it to its end.
func (a *adding) line(ctx context.Context) error {
	if err := a.invite(ctx); err != nil {
		return err
	}
	if !a.jobs && a.k.Joined {
		return a.newcomer(ctx)
	}
	return a.finish(ctx)
}

// create asks about a new machine and puts it into the configuration.
func (a *adding) create(ctx context.Context) error {
	if err := a.askKind(ctx); err != nil {
		return err
	}
	// Whether there is a program to give away is better known before anything is changed.
	if _, err := a.there(ctx, site.Ask{Want: site.File, Kind: a.kind}); err != nil {
		return err
	}
	if err := a.askUse(ctx); err != nil {
		return err
	}
	p := conf.Propose(a.name, a.kind)
	p.ID, p.InnerID = a.k.Next[0], a.k.Next[1]
	if a.jobs {
		if err := a.askJobs(ctx, &p, true); err != nil {
			return err
		}
	}
	if err := a.askReserve(ctx, &p); err != nil {
		return err
	}
	a.summary(&p, false)
	a.tell("%s becomes %s, in ~/.config/dmc/machines.d/%s.toml on the controller.", a.name, p.ID, a.name)
	if a.k.Door != nil {
		a.tell("A computer has joined as %s before, and still has a key at the door. That key is forgotten then, and its connections are cut.", a.name)
	}
	if ok, err := a.agreed(ctx, "Create it?"); err != nil || !ok {
		return err
	}
	if err := a.makeKey(ctx); err != nil {
		return err
	}
	if a.k.Door != nil {
		// Otherwise that computer would be the new machine, whoever has it now.
		if _, err := a.there(ctx, site.Ask{Want: site.Unpin, New: true}); err != nil {
			return err
		}
		a.k.Door = nil
	}
	// With a runner it is closed from its first moment on, until it is tested: the other half sees to that.
	if _, err := a.there(ctx, site.Ask{Want: site.Put, Plan: &p, New: true}); err != nil {
		return err
	}
	a.k.File = "machines.d/" + a.name + ".toml"
	return a.line(ctx)
}

// agreed asks before the controller restarts.
func (a *adding) agreed(ctx context.Context, question string) (bool, error) {
	a.tell("The controller restarts: for about a minute no new job starts. Jobs that run go on.")
	ok, err := a.yes(ctx, "%s", question)
	if err == nil && !ok {
		a.tell("Nothing was changed.")
		return false, errNo
	}
	return ok, err
}

// known goes on with a machine that is configured.
func (a *adding) known(ctx context.Context) error {
	if _, _, err := a.now(); err != nil {
		// The one who has written its file may have died before he could take that back.
		if ctx.Err() == nil && a.k.Marked && !a.k.Opened {
			return a.stuck(err)
		}
		return err
	}
	a.d.close() // what comes now waits for a person, and somebody else can restart the controller meanwhile
	if err := a.agree(ctx); err != nil {
		return err
	}
	r := a.k.Runner()
	if r == nil {
		return a.watched(ctx)
	}
	a.jobs = a.k.Afar()
	if a.k.Well { // before all that a test would need
		ok, err := a.yes(ctx, "%s was open before dmc closed it, and no other computer has joined since. Open it again as it was?", a.name)
		if err != nil {
			return err
		}
		if ok {
			if _, err := a.there(ctx, site.Ask{Want: site.Open}); err != nil {
				return err
			}
			return a.open(ctx)
		}
	}
	typed, err := a.typedThere(ctx)
	if err != nil {
		return err
	}
	if typed {
		return a.measure(ctx)
	}
	if err := a.reachable(); err != nil {
		return err
	}
	if r.Machine != a.name {
		in, own := a.name+" itself", slices.IndexFunc(a.k.Runners, func(r site.Runner) bool { return r.Machine == a.name })
		if a.kind == view.KindWindows {
			in = "Windows itself"
		}
		if own < 0 {
			a.tell("Only %s takes jobs. For jobs in %s write a runner into ~/.config/dmc/%s, then type dmc agent add %s again.", r.Machine, in, a.k.File, a.name)
		} else {
			own := a.k.Runners[own]
			a.tell("The runner %s in %s has no ssh, so jobs run in %s only when they are typed there. For jobs from another computer write ssh = %q there, then type dmc agent add %s again.", own.Name, own.File, in, a.name, a.name)
		}
	}
	if a.kind == view.KindWindows {
		a.containers = slices.ContainsFunc(a.k.Runners, func(r site.Runner) bool { return r.Machine != a.name })
	} else if a.labelled = slices.Contains(r.Labels, "docker"); a.labelled {
		a.containers = true
	} else if r.Machine == a.name { // only its own runner gets the label
		if err := a.askWhich(ctx); err != nil {
			return err
		}
	}
	if a.k.Door != nil {
		if a.k.Joined {
			a.tell("A computer joined as %s %s. No test has passed for it yet. When ssh asks about a fingerprint in the test, compare it with the one on the screen of %s. If that computer is not %s, make a new line.", a.name, when(a.k.Door), a.name, a.name)
		}
		if _, err := a.there(ctx, site.Ask{Want: site.SSHD}); err == nil {
			switch a.again, err = a.yes(ctx, "Make a new line for %s?", a.name); {
			case err != nil:
				return err
			case !a.again:
				return a.finish(ctx)
			}
		} else if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return a.line(ctx)
}

// reachable tells whether the runner that is tested has an alias at all.
func (a *adding) reachable() error {
	r := a.k.Runner()
	if r == nil {
		return &failure{codeAway, fmt.Errorf("somebody has taken away the runners of %s meanwhile. Type dmc agent add %s again", a.name, a.name)}
	}
	if !site.Goes(r.SSH) {
		return &failure{codeWrong, fmt.Errorf("the runner %s in %s has no ssh, so no other computer can send jobs there. Write ssh = %q there, then type dmc agent add %s again: it says when to restart the controller", r.Name, r.File, a.name, a.name)}
	}
	return nil
}

// typedThere tells whether jobs run on the machine only when they are typed there, and are meant to: no runner of it has an ssh. Then there is no way to
// test, and only its agent has to connect.
func (a *adding) typedThere(ctx context.Context) (bool, error) {
	if a.k.Afar() {
		return false, nil
	}
	if !a.k.Typed { // it would close the machine for a line, and never open it again
		a.tell("The runners of %s have no ssh. Update dmc on the controller if jobs shall run there only when they are typed there: the one there cannot open such a machine.", a.name)
		return false, nil
	}
	ok, err := a.yes(ctx, "The runners of %s have no ssh, so jobs run there only when they are typed there. Shall it stay like that, and only its agent connect?", a.name)
	if ctx.Err() == nil {
		err = nil // without an answer he hears how the other way goes
	}
	return ok, err
}

// watched is a machine that is only measured, and may take jobs from now on.
func (a *adding) watched(ctx context.Context) (err error) {
	a.tell("%s is only measured.", a.name)
	if err := a.askUse(ctx); err != nil {
		return err
	}
	if !a.jobs {
		return a.measure(ctx)
	}
	p := conf.Propose(a.name, a.kind)
	p.ID, p.InnerID = a.k.ID, a.k.Next[0]
	if err := a.askJobs(ctx, &p, len(a.k.Tree) == 1); err != nil {
		return err
	}
	a.summary(&p, true)
	a.tell("%s gets a runner, in ~/.config/dmc/machines.d on the controller.", a.name)
	if ok, err := a.agreed(ctx, "Write it?"); err != nil || !ok {
		return err
	}
	if err := a.makeKey(ctx); err != nil {
		return err
	}
	// It has an agent that works, and could get a job at once: the other half closes it before that.
	if _, err := a.there(ctx, site.Ask{Want: site.Put, Plan: &p}); err != nil {
		return err
	}
	return a.line(ctx)
}

// typed: jobs run on the machine, and only those that are typed there. See typedThere.
func (a *adding) typed() bool { return !a.jobs && len(a.k.Runners) > 0 }

// measure connects the agent of a machine, and nothing for jobs.
func (a *adding) measure(ctx context.Context) (err error) {
	if a.k.Joined {
		return a.newcomer(ctx)
	}
	works := a.k.Door != nil && a.k.Door.Reports > 0
	if !works && a.k.Marked && len(a.k.Runners) > 0 { // the agent from before its line can be back, and that one is enough to open it
		m, _, err := a.now()
		works = err == nil && m != nil && !m.Gone()
		a.d.close()
	}
	if works {
		switch a.again, err = a.yes(ctx, "Make a new line for %s?", a.name); {
		case err != nil:
			return err
		case !a.again:
			return a.finish(ctx)
		}
	}
	return a.line(ctx)
}

// newcomer is a machine that nobody can test, and as which a computer has joined that nobody has taken for it yet: the run that has printed the line was
// ended too early, or it was refused. That can be another computer that has used the line. An agent that comes another way says nothing about it. It is
// asked for a machine without a runner too: somebody can write one at any time, and then it would be open for that computer.
func (a *adding) newcomer(ctx context.Context) error {
	d := a.k.Door
	m, _, err := a.now()
	a.d.close() // a question comes next
	if err != nil {
		return err
	}
	text := fmt.Sprintf("A computer joined as %s %s. Nobody has said yet that it is the right one.", a.name, when(d))
	if d.Reports == 0 {
		a.tell("%s It is not connected now. A new line lets %s join again, and after that the key of that computer is no longer good.", text, a.name)
		a.again, err = a.yes(ctx, "Make a new line for %s?", a.name)
		if err != nil {
			return err
		}
		if !a.again {
			a.tell("%s When that computer is connected, dmc agent add %s asks whether it is %s.", a.says(), a.name, a.name)
			return errShut
		}
		return a.line(ctx)
	}
	a.tell("%s It is connected now.", text)
	if m != nil && !m.Gone() && !m.Read.IsZero() {
		says := level(m)
		if m.Address != "" {
			says = "the address " + site.Quoted(m.Address) + ", " + says
		}
		if m.Host != "" {
			says = "the name " + site.Quoted(m.Host) + ", " + says
		}
		a.tell("An agent reports to the controller as %s, and says of its computer: %s. When another agent of %s comes over ssh, this can be from that one.", a.name, says, a.name)
	}
	a.tell("To see whether the agent on %s itself is connected, type on %s:", a.name, a.typedOn())
	a.tell("  %s status", a.agent())
	if a.told, err = a.yes(ctx, "Is that computer %s?", a.name); err != nil {
		return err
	}
	if a.told {
		return a.finish(ctx)
	}
	a.tell("Then %s has to join again with a new line, and after that the key of that computer is no longer good.", a.name)
	a.again = true
	return a.line(ctx)
}

// when goes on after "joined": the time, and what the computer has said of itself.
func when(d *door.Machine) string {
	return "on " + d.Since.Local().Format("2006-01-02 at 15:04") + ", " + site.Account(d)
}

// level says how much a machine has.
func level(m *view.Machine) string {
	text := round(view.Threads(m.Total.CPU)) + " threads, " + round(view.GiB(m.Total.Mem)) + " GiB of RAM"
	if m.Disk != nil {
		text += ", " + round(view.GiB(*m.Disk)) + " GiB of disk free"
	}
	return text
}

// file is the one that was written last for this machine.
func (a *adding) file() string {
	if r := a.k.Runner(); r != nil {
		return "~/.config/dmc/" + r.File
	}
	return "~/.config/dmc/" + a.k.File
}

// stuck says the way out for a machine that is not finished while the controller does not answer.
func (a *adding) stuck(err error) error {
	out := "dmc agent remove " + a.name + " takes it out again"
	if a.k.ByHand != "" {
		out = a.k.ByHand
	}
	return fmt.Errorf("%w. If the controller does not start, %s can be the reason: journalctl --user -u dmc-controller.service on its machine says it. %s", err, a.file(), out)
}

// invite prints the line for the new machine and waits until that has joined.
func (a *adding) invite(ctx context.Context) error {
	if a.jobs {
		if err := a.askKey(ctx, keyForLine); err != nil {
			return err
		}
		if err := a.makeKey(ctx); err != nil {
			return err
		}
	}
	v := invitation{kind: a.kind}
	if a.jobs {
		var err error
		if v.key, err = publicKey(a.key); err != nil {
			return err
		}
		if a.containers {
			v.more = map[string]string{view.KindLinux: "--docker", view.KindWindows: "--wsl"}[a.kind]
		}
	}
	runs := false // an agent that comes another way. It is looked for before the code is there, whose time runs
	if a.k.Door == nil && a.k.There {
		m, _, err := a.now()
		runs = err == nil && m != nil && !m.Gone()
	}
	// Whoever has the line can use it for another computer than the one from before, also after this command has ended. So the other half closes a
	// machine for jobs before there is a code, whatever works there today.
	a.untold = !a.k.Marked && len(a.k.Runners) > 0
	r, err := a.there(ctx, site.Ask{Want: site.Invite, Kind: a.kind})
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return err
	}
	v.address, v.hash, v.code = r.Address, r.Hash, r.Code
	ends := time.Now().Add(time.Duration(r.LeftS) * time.Second)
	text, err := v.line()
	if err == nil && v.code == "" {
		err = errors.New("the door has made no code")
	}
	if err != nil {
		return err
	}
	a.invited = true
	a.blank()
	if a.untold {
		a.closed()
		a.untold = false
	}
	if a.kind == view.KindWindows {
		a.tell("If Smart App Control is on there, Windows blocks this program, because it is not signed.")
		a.tell("On %s, as the person who uses it, in an ordinary window of PowerShell or cmd, not as administrator.", a.name)
	} else {
		a.tell("On %s, as the account that jobs shall use, without sudo:", a.name)
	}
	if runs {
		a.tell("An agent that somebody has started by hand there has to be ended first.")
	}
	a.tell("It works once, until %s, and it is a secret until then:", ends.Format("15:04"))
	if _, err := fmt.Fprintln(a.out, "  "+text); err != nil {
		return &failure{codeWrite, err}
	}
	if a.kind == view.KindLinux { // the line for Windows says it itself
		a.tell("If it says FAILED there, the controller has another file now: Ctrl+C, then dmc agent add %s for a new line.", a.name)
	}
	a.blank()
	a.tell("Waiting for %s. Ctrl+C only ends the waiting; dmc agent add %s goes on from here.", a.name, a.name)

	// A new key at the door is a machine that has joined. The key from before is enough when its agent is there again, but not for one that
	// was well: it has to join once more. Where nothing is tested after this, it has to report: one that only stands there says nothing yet.
	had, line := r.Door, r.Line
	here := func(d *door.Machine) bool {
		return d != nil && (had == nil || !d.Since.Equal(had.Since) || !a.again && (d.Reports > 0 || d.Stands && !a.typed()))
	}
	joined := false
	err = a.wait(ctx, lookPause, func() (bool, error) {
		r, err := a.there(ctx, site.Ask{Want: site.Who})
		if err != nil {
			return false, err
		}
		if !here(r.Door) {
			if time.Now().After(ends) {
				a.tell("%s has not joined, and the line is no longer good. Type dmc agent add %s for a new one.", a.name, a.name)
				return false, a.unused(ctx)
			}
			return false, nil
		}
		// The code of another run can have ended this one, and then the computer has used that. Who was accepted before stays that.
		joined = true
		fresh := had == nil || !r.Door.Since.Equal(had.Since)
		a.told = fresh && r.Line.Equal(line) // an older half names none, neither before nor now
		a.k.Joined = !a.told && (a.k.Joined || a.k.Door == nil || !r.Door.Since.Equal(a.k.Door.Since))
		a.k.Door, a.named = r.Door, r.Door.Since
		switch {
		case a.told:
			a.step("ok", "Joined", "%s", site.Account(r.Door))
		case fresh:
			a.step("ok", "Joined", "%s. It is not known whether it used this line", when(r.Door))
		default:
			a.step("ok", "Connected", "with the key from before: it joined %s", when(r.Door))
		}
		return true, nil
	})
	if err != nil || !joined {
		return err
	}
	return nil
}

// unused gives a machine back that was open before its line, when nobody has used that: it is the computer from before. The other half has
// marked every machine for its line, so it is always asked.
func (a *adding) unused(ctx context.Context) error {
	_, err := a.there(ctx, site.Ask{Want: site.Open})
	var no *said
	switch {
	case errors.As(err, &no): // it was not open before, or somebody has joined in the last moment
		a.tell("%v.", err)
		return errShut
	case err != nil:
		return err
	case len(a.k.Runners) == 0:
		return errShut
	}
	if _, _, err := a.settled(ctx, false); err != nil {
		return err
	}
	a.tell("Nobody has used the line, so nothing is different from before it. %s", a.says())
	return errShut
}

// wait looks again and again. A look that gets no answer is said once: the network or the controller may come back. What the other half
// refuses ends it.
func (a *adding) wait(ctx context.Context, pause time.Duration, look func() (bool, error)) error {
	silent := false
	for {
		done, err := look()
		var no *said
		var f *failure
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case done:
			return nil
		case err == nil:
			silent = false
		case errors.As(err, &no) || !errors.As(err, &f) || f.code != codeAway && f.code != 255 || errors.Is(err, errShut):
			return err
		case !silent:
			silent = true
			a.tell("No answer: %v. Trying again.", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
	}
}

// finish waits for the parts of a machine, tests the way for jobs, and opens it.
func (a *adding) finish(ctx context.Context) error {
	refused, trouble := "", ""
	typed := a.typed()
	err := a.wait(ctx, lookPause, func() (bool, error) {
		if !a.jobs && a.told {
			// The agent from before can still be there, and that one says nothing about the computer that has joined. No test follows that would see it.
			r, err := a.there(ctx, site.Ask{Want: site.Who})
			switch {
			case err != nil:
				return false, err
			case r.Door == nil || !r.Door.Since.Equal(a.k.Door.Since):
				return true, nil // it is another one by now: the other half does not open the machine, and says why
			case r.Door.Reports == 0:
				return false, nil
			}
		}
		m, _, err := a.now()
		if err != nil {
			return false, err
		}
		if m == nil {
			return false, a.unknown(ctx)
		}
		if m.Refused != "" && m.Refused != refused {
			refused = m.Refused
			a.tell("The controller does not use what %s reports: %s", a.name, refused)
		}
		// An agent that has a trouble sends no reading. It goes on by itself when somebody has mended that.
		if c := m.Closed; !m.Gone() && m.Read.IsZero() && c != nil && c.Kind == "trouble" && c.Why != trouble {
			trouble = c.Why
			a.tell("%s is connected, but it reports a trouble in place of its readings: %s", a.name, trouble)
			a.aboutDocker(trouble)
		}
		if m.Gone() || m.Read.IsZero() || m.Refused != "" {
			return false, nil
		}
		a.step("ok", "First report", "%s", level(m))
		return true, nil
	})
	if err != nil {
		return err
	}
	again := func(err error) error {
		var no *said
		if errors.As(err, &no) && !strings.Contains(no.text, "ype dmc agent add") {
			return fmt.Errorf("%w. Type dmc agent add %s again", err, a.name)
		}
		return err
	}
	if !a.jobs {
		// Its mark has kept it closed for the case that somebody writes a runner for it meanwhile.
		q := site.Ask{Want: site.Open, Typed: typed, Told: a.told}
		if a.k.Door != nil {
			q.Since = a.k.Door.Since
		}
		r, err := a.there(ctx, q)
		if err != nil {
			return again(err)
		}
		if typed {
			return a.open(ctx)
		}
		a.tell("%s is measured, and takes no jobs. dmc machines shows it.", a.name)
		if r.Door != nil && !(a.told && r.Door.Since.Equal(q.Since)) { // somebody can have joined just now, and an older half never says that somebody has
			a.tell("The computer that has the key of %s now joined %s.", a.name, when(r.Door))
		}
		return nil
	}

	why := ""
	if err := a.wait(ctx, sshdPause, func() (bool, error) {
		_, err := a.there(ctx, site.Ask{Want: site.SSHD})
		var no *said
		if errors.As(err, &no) {
			if no.text != why {
				why = no.text
				a.step("wait", "SSH server", "%s", strings.TrimPrefix(why, "the door says: "))
			}
			return false, nil
		}
		return err == nil, err
	}); err != nil {
		return err
	}
	a.step("ok", "SSH server", "answers on %s", a.name)

	// Who is there now is the one that is tested. When somebody else joins from here on, the other half does not open the machine.
	r, err := a.there(ctx, site.Ask{Want: site.Who})
	if err != nil {
		return err
	}
	if r.Door == nil {
		a.tell("%s has no key at the door any more: somebody has removed it meanwhile. %s", a.name, a.says())
		return errShut
	}
	if !r.Door.Since.Equal(a.named) { // as late as it can be: somebody can have joined since anything was said of that
		a.tell("The computer that is tested now joined as %s %s.", a.name, when(r.Door))
	}
	a.k.Door = r.Door
	ways, err := a.test(ctx)
	if err != nil {
		return err
	}
	if err := a.docker(ctx); err != nil {
		return err
	}
	if _, err := a.there(ctx, site.Ask{Want: site.Open, Tested: true, Since: r.Door.Since, Ways: ways}); err != nil {
		return again(err)
	}
	return a.open(ctx)
}

// aboutDocker says what helps when that is the trouble.
func (a *adding) aboutDocker(why string) {
	if a.kind == view.KindLinux && strings.Contains(strings.ToLower(why), "docker") {
		a.tell("On %s: start Docker, or restart dmc-agent if Docker was removed.", a.name)
	}
}

// part returns what belongs into the configuration of ssh for a runner. Which key it is was only asked when there was a line to make.
func (a *adding) part(ctx context.Context, r site.Runner) (string, error) {
	if err := a.askKey(ctx, keyOfLine); err != nil {
		return "", err
	}
	user := ""
	if a.k.Door != nil {
		user = a.k.Door.User
	}
	e := entry{alias: r.SSH, machine: a.name, user: user, program: a.self, key: a.key, home: a.home,
		aliasIn: "ssh of [runner." + r.Name + "] in ~/.config/dmc/" + r.File, machineIn: "~/.config/dmc/" + a.k.File}
	if r.SSH != a.alias && plainName.MatchString(a.alias) {
		e.known = a.alias // the sign-in is with that one, and a job cannot answer a question about the other
	}
	return e.text()
}

// test signs in from here and starts a command in the way of dmc run --there. It returns the ways that it has found good. A machine opens with all
// its runners, and jobs take the alias of their own one, so each of these has to lead there.
func (a *adding) test(ctx context.Context) (ways []string, err error) {
	// dmc run takes the alias that the controller has read at its start. All that is tried here has to go to that one, and not to another computer.
	if err := a.agree(ctx); err != nil {
		return nil, err
	}
	if err := a.reachable(); err != nil {
		return nil, err
	}
	_, v, err := a.now()
	if err != nil {
		return nil, err
	}
	dial, around, err := wayTo(v, a.job, a.d.onward(streams{errs: a.errs}, false))
	if err != nil {
		return nil, err
	}
	runner := *a.k.Runner()
	entered, err := a.leads(ctx, runner)
	if err != nil {
		return nil, err
	}
	tried := []string{a.alias}
	for _, r := range a.k.Runners {
		if site.Goes(r.SSH) && !slices.Contains(tried, r.SSH) {
			tried = append(tried, r.SSH)
			if _, err := a.leads(ctx, r); err != nil {
				return nil, err
			}
		}
	}
	a.tell("If ssh asks about a fingerprint, it must be the one on the screen of %s.", a.name)
	user, err := way.signIn(ctx, a.alias, a.errs)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		what := "does not work yet"
		if !refusedBySSH(err) {
			what += ": " + err.Error()
		}
		a.step("fail", "ssh "+a.alias, "%s", what)
		if !entered {
			if _, err := a.show(ctx, runner, "%s has an entry for %s already. The usual one is:", a.configFile(), a.alias); err != nil && ctx.Err() == nil {
				a.tell("%v", err)
			}
		}
		a.tell("ssh %s does not work yet. %s Type dmc agent add %s to go on.", a.alias, a.says(), a.name)
		return nil, errShut
	}
	a.tell("Starting a test command on %s. This can take up to %d minutes.", a.name, startWithin/time.Minute)
	why := way.silent(ctx, a.alias)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if advice := a.advice(why); advice != "" {
		a.step("fail", "ssh "+a.alias, "signs in, as %s, but only when it can ask you something", user)
		a.tell("Jobs cannot answer a question. Without one ssh %s says: %v", a.alias, why)
		a.tell("%s %s Then type dmc agent add %s to go on.", advice, a.says(), a.name)
		return nil, errShut
	}
	if errors.Is(why, errSlow) { // that one has more time, and tries again when the connection was cut
		a.tell("Without a question ssh %s %v. The test command tells whether jobs get there.", a.alias, why)
	}
	drive, err := way.start(ctx, dial, around, a.project(v), func(text string) { // it tries again by itself when the connection was only cut
		for line := range strings.Lines(text) {
			a.tell("%s", line)
		}
	})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		a.step("fail", "ssh "+a.alias, "signs in, as %s", user)
		a.tell("ssh %s signs in, but the test command did not start. %s said: %v", a.alias, a.name, err)
		a.tell("%s To see how the agent is, on %s:", a.says(), a.typedOn())
		a.tell("  %s status", a.agent())
		a.tell("Then type dmc agent add %s to go on.", a.name)
		return nil, errShut
	}
	where := ""
	if drive != "" {
		where = "; jobs start on the drive " + drive
	}
	a.step("ok", "ssh "+a.alias, "works, as %s%s", user, where)
	return a.k.Ways, nil
}

// advice says what helps when ssh has failed because it could ask nobody; empty: that was not the reason.
func (a *adding) advice(why error) string {
	switch {
	case why == nil:
	case strings.Contains(why.Error(), noKey):
		agent := ""
		if runtime.GOOS == "windows" {
			agent = " For that the service ssh-agent has to run, and Windows does not start it by itself."
		}
		return fmt.Sprintf("When the key needs its passphrase, add it with ssh-add, or let %s use a key without one.%s", a.alias, agent)
	case strings.Contains(why.Error(), noHost):
		return fmt.Sprintf("ssh has not kept the key of the server. Look whether it can write to the file known_hosts beside %s, then answer its question about the fingerprint with yes.", a.configFile())
	}
	return ""
}

// configFile is the one of ssh on this computer.
func (a *adding) configFile() string { return filepath.Join(a.home, ".ssh", "config") }

// show prints the part for the configuration of ssh under a sentence, and returns it.
func (a *adding) show(ctx context.Context, r site.Runner, format string, args ...any) (part string, err error) {
	part, err = a.part(ctx, r)
	if err != nil {
		return "", err
	}
	a.tell(format, args...)
	var b strings.Builder
	for line := range strings.Lines(part) {
		b.WriteString("  " + line)
	}
	if _, err := fmt.Fprintln(a.out, b.String()); err != nil {
		return "", &failure{codeWrite, err}
	}
	return part, nil
}

// unlike names what an entry that leads to the machine sets in another way than the one of dmc. Whether it does all the same, the sign-in tells.
func (a *adding) unlike(alias, says string) (what []string) {
	config := a.configFile()
	if a.key != "" && !a.uses(says) { // the entry is older than the line
		key := filepath.ToSlash(a.atHome(private(a.key)))
		if quoted, err := quote("the path of the key", key); err == nil {
			key = quoted
		}
		what = append(what, fmt.Sprintf("ssh %s is not set to use the key that is in the line. In %s, set IdentityFile %s for %s.", alias, config, key, alias))
	}
	return append(what, a.otherAccount(alias, says)...)
}

// otherAccount says that ssh signs in with another account than the one that the agent runs as, when both are known.
func (a *adding) otherAccount(alias, says string) []string {
	user := first(says, "user")
	if a.k.Door == nil || a.k.Door.User == "" || user == "" || sameAccount(a.kind, user, a.k.Door.User) {
		return nil
	}
	right := a.k.Door.User
	if quoted, err := quote("the account", right); err == nil {
		right = quoted
	}
	return []string{fmt.Sprintf("ssh %s signs in as %s, and dmc-agent there runs as %s. In %s, set User %s for %s: ssh takes the first User that it finds.", alias, user, a.k.Door.User, a.configFile(), right, alias)}
}

// lends says that ssh takes the keys of this computer along to the machine, although the part of dmc says no: a line above that part counts.
func (a *adding) lends(alias, says string) {
	if value := first(says, "forwardagent"); value != "" && value != "no" {
		a.tell("ssh %s lets %s use your ssh-agent while you are signed in, because ForwardAgent is %s. A line above its part in %s, or an included file, can have set that. dmc run --there never does it, but a job that calls ssh %s by itself does. To end it, put the part at the top of the file, with the line Host * under it.", alias, a.name, value, a.configFile(), alias)
	}
}

// leads looks whether the alias of a runner goes to the machine through its agent, and says what belongs into the configuration of ssh when it does
// not. entered: it did not at first.
func (a *adding) leads(ctx context.Context, r site.Runner) (entered bool, err error) {
	config := a.configFile()
	last := ""
	ssh := func() (says string, right bool, err error) {
		says, err = way.config(ctx, r.SSH)
		last = says
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		if err != nil {
			return "", false, fmt.Errorf("the configuration of ssh cannot be read: %w", err)
		}
		return says, leads(r.SSH, a.name, a.self, says), nil
	}
	// change lets the person put right what is said, and looks once more: ssh can lead to another computer after that.
	change := func(what []string) (says string, right bool, err error) {
		for _, text := range what {
			a.tell("%s", text)
		}
		if _, err := a.ask(ctx, "Then press Enter:"); err != nil {
			return "", false, err
		}
		return ssh()
	}
	says, right, err := ssh()
	if err == nil && right {
		if what := a.unlike(r.SSH, says); len(what) > 0 {
			says, right, err = change(what)
		}
	}
	if err != nil {
		return false, err
	}
	if right {
		a.lends(r.SSH, says)
		return false, nil
	}
	// Behind an entry of another sort there can be another computer than the one that has joined, and the test would say nothing about that one.
	text, other := fmt.Sprintf("Add this to %s:", config), hasEntry(r.SSH, says)
	if other {
		text = fmt.Sprintf("ssh %s does not go through dmc connect %s now, so it can lead to another computer than the one that has joined. In %s, put this in the place of what is there for %s:", r.SSH, a.name, config, r.SSH)
	}
	if r.SSH != a.alias {
		text = fmt.Sprintf("Jobs for the runner %s go through ssh %s, as ~/.config/dmc/%s says. Write ssh = %q there and type dmc agent add %s again, or let %s lead to %s too. %s", r.Name, r.SSH, r.File, a.alias, a.name, r.SSH, a.name, text)
	}
	part, err := a.show(ctx, r, "%s", text)
	if err != nil {
		return true, err
	}
	byHand := true
	if !other && r.SSH == a.alias && r.SSH == a.name {
		var added bool
		if added, byHand, err = a.offer(ctx, part, ssh); err != nil || added {
			if added {
				a.lends(r.SSH, last)
			}
			return true, err
		}
	}
	if byHand {
		if _, err := a.ask(ctx, "Then press Enter:"); err != nil {
			return true, err
		}
	}
	if says, right, err = ssh(); err == nil && right {
		if what := a.otherAccount(r.SSH, says); len(what) > 0 { // the part is there, and another line counts
			says, right, err = change(what)
		}
	}
	if err != nil {
		return true, err
	}
	if !right {
		a.tell("ssh %s still does not go through dmc connect %s, so %s is not tested. %s Change %s as it is shown above, then type dmc agent add %s again.", r.SSH, a.name, a.name, a.says(), config, a.name)
		return true, errShut
	}
	a.lends(r.SSH, says)
	return true, nil
}

// project is one that may use the runner that is tested, as the controller has read it; empty: there is none that could.
func (a *adding) project(v *view.Answer) string {
	for _, r := range v.Runners {
		for _, one := range r.Allow {
			// Somebody can have written another one, and no job can have that.
			if r.Name == a.job && conf.WrongProject(one.Project) == "" && !a.noFolder(one.Project) {
				return one.Project
			}
		}
	}
	return ""
}

// docker gives a Linux machine its label for containers, once Docker was seen to answer there. With the label and without Docker the
// machine would be closed for every job.
func (a *adding) docker(ctx context.Context) error {
	if a.kind != view.KindLinux || !a.containers || a.labelled {
		return nil
	}
	s, err := way.status(ctx, a.alias, a.kind)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		a.tell("%s takes no container jobs: dmc-agent there does not say whether Docker answers (%v). Type dmc agent add %s again.", a.name, err, a.name)
		a.short = true
		return nil
	case s.Docker == nil || !*s.Docker:
		a.tell("%s takes no container jobs: Docker does not answer there. When it does, type dmc agent add %s again.", a.name, a.name)
		if !a.invited { // the line would have had it
			a.tell("If Docker is not installed, on %s:", a.name)
			a.tell("  %s install --docker", a.agent())
		}
		return nil
	}
	a.step("ok", "Docker", "answers on %s", a.name)
	a.tell("The controller restarts once more, for the label docker.")
	if _, err := a.there(ctx, site.Ask{Want: site.Docker}); err != nil {
		if !undone(err) {
			return err
		}
		a.tell("%s takes no container jobs: %v", a.name, err)
		a.short = true
		return nil
	}
	a.labelled = true
	return nil
}

// open says that the machine is open, but only when the controller says so.
func (a *adding) open(ctx context.Context) error {
	m, v, err := a.settled(ctx, false)
	if err != nil {
		return err
	}
	last, until := "", time.Now().Add(openMost)
	err = a.wait(ctx, lookPause, func() (bool, error) {
		var err error
		if m, v, err = a.now(); err != nil {
			return false, err
		}
		if m == nil {
			return false, a.unknown(ctx)
		}
		if m.Open || m.Paused || m.Closed == nil || time.Now().After(until) {
			return true, nil
		}
		switch m.Closed.Kind {
		case "off", "silent", "resting": // it passes by itself, and the controller has just started or the agent has just connected
			if m.Closed.Kind != last {
				last = m.Closed.Kind
				a.tell("%s opens soon: %s", a.name, m.Closed.Why)
			}
			return false, nil
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	switch {
	case m.Open:
	case m.Untested:
		a.tell("%s works, but it is closed again: somebody can have made a new line for it meanwhile. dmc agent add %s goes on with it.", a.name, a.name)
		return errShut
	case m.Paused:
		until := ""
		if !m.PausedUntil.IsZero() {
			until = " until " + clock(v, m.PausedUntil)
		}
		a.tell("%s works, but it stays paused%s: you have done that yourself. Open it with dmc resume %s", a.name, until, a.name)
		if m.Closed != nil && m.Closed.Kind != "paused" {
			a.tell("Without the pause it would not be open either: %s", m.Closed.Why)
			a.aboutDocker(m.Closed.Why)
			return errShut
		}
		return nil
	default:
		why := "it does not say why"
		if m.Closed != nil {
			why = m.Closed.Why
		}
		a.tell("%s works, but it is not open: %s", a.name, why)
		a.aboutDocker(why)
		return errShut
	}
	project := a.project(v)
	if project == "" {
		project = "<project>"
	}
	if a.jobs {
		a.tell("%s is open for jobs. dmc run gets the seat and starts the command there:", a.name)
		a.tell(`  dmc run --project %s --name build --desc "Build" --size m --runner %s --there -- <command>`, project, a.job)
	} else {
		a.tell("%s is open for jobs. dmc run gets the seat and starts the command, typed on %s:", a.name, a.k.Runner().Machine)
		a.tell(`  dmc run --project %s --name build --desc "Build" --size m --runner %s -- <command>`, project, a.job)
	}
	for i := range v.Machines {
		if in := &v.Machines[i]; in.Parent == a.name && !in.Open && in.Closed != nil {
			a.tell("Jobs for %s wait until that is open too: %s", in.Name, in.Closed.Why)
		}
	}
	var used []string
	for _, d := range m.Drives {
		if a.jobs && !d.Gone { // dmc chooses a drive only for --there
			used = append(used, driveText(d))
		}
	}
	if len(used) > 0 {
		a.tell("Jobs use %s. To see the other drives there, or to use them instead, on %s:", strings.Join(used, ", then "), a.typedOn())
		a.tell("  %s drive", a.agent())
	}
	return nil
}

// agent is how somebody types dmc-agent on the machine, and typedOn is where. The installer puts it into no PATH, and on Windows the word for its
// folder is one of cmd.
func (a *adding) agent() string {
	if a.k.Kind == view.KindWindows || a.kind == view.KindWindows {
		return link.Agent(true)
	}
	return link.Agent(false)
}

func (a *adding) typedOn() string {
	if a.agent() == link.Agent(true) {
		return a.name + ", in cmd"
	}
	return a.name
}

// round leaves out a part that says nothing: 16 for 16.0.
func round(number string) string { return strings.TrimSuffix(number, ".0") }

func driveText(d view.Drive) string {
	var in []string
	if d.Kind != "" {
		in = append(in, view.DriveKind(d.Kind))
	}
	if d.Free != nil && d.Size > 0 {
		in = append(in, round(view.GiB(*d.Free))+" of "+round(view.GiB(d.Size))+" GiB free")
	}
	if len(in) == 0 {
		return d.Name
	}
	return d.Name + " (" + strings.Join(in, ", ") + ")"
}

// agentLine is dmc agent line: only the program and its service, without a code. It changes nothing at the controller.
func agentLine(c command, args []string, s streams) int {
	kind, code, ok := c.parse(newFlags(c.name), args, s)
	if !ok {
		return code
	}
	if kind != view.KindLinux && kind != view.KindWindows {
		s.say("agent line: %q is not a kind of computer: linux or windows", kind)
		return codeWrong
	}
	client, err := conf.LoadClient()
	if err != nil {
		return s.fail(err)
	}
	far := &distant{to: client.Command}
	defer far.close()
	r, err := far.ask(context.Background(), site.Ask{Want: site.File, Kind: kind})
	if err != nil {
		return s.fail(err)
	}
	text, err := invitation{kind: kind, address: r.Address, hash: r.Hash}.line()
	if err != nil {
		return s.fail(err)
	}
	t := newTalk(s)
	if kind == view.KindWindows {
		t.tell("If Smart App Control is on there, Windows blocks this program, because it is not signed.")
		t.tell("In an ordinary window of PowerShell or cmd, not as administrator. It only installs dmc-agent, or updates the one that is there:")
	} else {
		t.tell("As the account that dmc-agent shall run as, without sudo. It only installs dmc-agent, or updates the one that is there:")
	}
	if _, err := fmt.Fprintln(s.out, text); err != nil {
		return s.fail(&failure{codeWrite, err})
	}
	t.tell("If it is not connected yet: dmc agent add <name> here, and its line there. After an update there is nothing more to do.")
	return codeOK
}

// agentRemove is dmc agent remove.
func agentRemove(c command, args []string, s streams) int {
	name, code, ok := c.parse(newFlags(c.name), args, s)
	if !ok {
		return code
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	a, err := newAdding(ctx, s, name)
	if err != nil {
		return s.fail(err)
	}
	defer a.close()
	return a.removed(ctx, a.remove(ctx))
}

// removed turns the end of dmc agent remove into an exit code. It never leaves a machine closed, or open again, without a word.
func (a *adding) removed(ctx context.Context, err error) int {
	code := codeOK
	switch {
	case err == nil:
		return codeOK
	case errors.Is(err, errNo):
		return codeWrite
	case errors.Is(err, errShut):
		return codeAway
	case ctx.Err() == nil || news(err):
		code = a.fail(err)
	}
	var l *lost
	if a.closes && !errors.As(err, &l) {
		still, stop := context.WithTimeout(context.WithoutCancel(ctx), siteWithin)
		defer stop()
		a.d.stopped = still
		text := ""
		if r, err := a.there(still, site.Ask{Want: site.Look}); err == nil && r.Look != nil && r.Look.Marked {
			if m, _, err := a.settled(still, true); err == nil && m != nil && m.Untested {
				text = fmt.Sprintf(" dmc agent add %s opens it again.", a.name)
			}
		}
		a.tell("%s%s", a.says(), text)
	}
	if ctx.Err() != nil {
		a.tell("Stopped. dmc agent remove %s goes on from here.", a.name)
		return codeStopped
	}
	return code
}

func (a *adding) remove(ctx context.Context) error {
	r, err := a.there(ctx, site.Ask{Want: site.Look})
	if err != nil {
		return err
	}
	k := r.Look
	if k == nil {
		return a.far.stranger()
	}
	a.k, a.name = k, k.Machine
	// The controller can still run with a machine whose file is gone: somebody has taken that away, or a change had no good end. And it can still have
	// a runner that is no longer in the file.
	has, v, silent := a.now()
	a.d.close() // a question can come next
	if silent == nil && has != nil {
		for _, one := range site.Tree(v, a.name) {
			if !slices.Contains(k.Tree, one) {
				k.Tree = append(k.Tree, one)
			}
		}
		if !k.There {
			k.Kind, k.Inside = has.Kind, has.Parent
			for _, r := range v.Runners {
				if slices.Contains(k.Tree, r.Machine) {
					k.Runners = append(k.Runners, site.Runner{Name: r.Name, Machine: r.Machine, SSH: r.SSH})
				}
			}
		}
	}
	joined, gone := k.Door != nil, !k.There && has == nil
	switch {
	case gone && !joined && k.Marked && silent != nil: // nobody knows whether that is all that is left of it
		return silent
	case gone && !joined && !k.Marked:
		return &failure{codeWrong, fmt.Errorf("there is no machine %q; dmc machines lists them", a.name)}
	case k.Inside != "":
		return &failure{codeWrong, fmt.Errorf("%s is inside %s: dmc agent remove %s takes out both", a.name, k.Inside, k.Inside)}
	case k.Here:
		return &failure{codeWrong, fmt.Errorf("the controller runs on %s and measures it itself: it has no agent to remove", a.name)}
	}
	a.closes = k.ByHand == "" && (len(k.Runners) > 0 || silent == nil && a.takes(v))
	if k.ByHand != "" {
		// Nothing is changed before he knows that: a name that he did not mean would be closed, and stay in the configuration.
		a.tell("dmc cannot take %s out: %s", a.name, k.ByHand)
		what := "take back what dmc allow has given there"
		if joined {
			what = "forget its key, cut its connections, and " + what
		}
		ok, err := a.yes(ctx, "Do the rest now: %s?", what)
		if err != nil {
			return err
		}
		if !ok {
			a.tell("Nothing was changed.")
			return errNo
		}
	}
	// The key first: whatever comes after it, that computer has no way in any more. A code that is still open goes with it. With that no new job
	// comes to a machine that dmc can take out, while those that are there end.
	if _, err := a.there(ctx, site.Ask{Want: site.Unpin}); err != nil {
		return err
	}
	switch {
	case joined:
		a.tell("The key of %s is forgotten, and all its connections are cut.", a.name)
	case gone:
		a.tell("%s is removed already. Only its mark was left on the controller, and that is gone now.", a.name)
		return nil
	default:
		a.tell("%s has no key at the door, so nothing was cut. An agent that comes in over ssh has a line in ~/.ssh/authorized_keys on the controller.", a.name)
	}
	if gone {
		a.tell("What is left, for you to clean up:")
		a.lines()
		return nil
	}
	m, v, err := a.now()
	if err != nil {
		if !k.There || !k.Marked || k.Opened || ctx.Err() != nil { // it can have jobs
			return err
		}
		if k.ByHand != "" {
			return a.stuck(err)
		}
		// Its file may be why the controller does not start. The other half puts it back when that does not come without it either.
		a.tell("The controller does not answer: %v. The file of %s is taken out all the same. What dmc allow has given there cannot be taken back now.", err, a.name)
		return a.takeOut(ctx)
	}
	if !k.There { // before anything here can name a restart
		if left, err := a.seats(); err != nil {
			return err
		} else if left {
			return errShut
		}
	}
	if a.closes && m != nil {
		if m, v, err = a.settled(ctx, true); err != nil {
			return err
		}
		if m != nil && !m.Untested && a.takes(v) {
			job, err := a.homeless(ctx)
			if err != nil {
				return &failure{codeAway, fmt.Errorf("the controller has not closed %s, so a new job can still go there. How to go on is not known now: %w. Type dmc agent remove %s again", a.name, err, a.name)}
			}
			if job != nil {
				return &failure{codeAway, fmt.Errorf("the controller has not closed %s, so a new job can still go there. Its dmc can be older than this one, but do not restart the controller yet: %s. Then type this again", a.name, site.NoStart(job))}
			}
			return &failure{codeAway, fmt.Errorf("the controller has not closed %s, so a new job can still go there. Its dmc can be older than this one; on its machine: systemctl --user restart dmc-controller.service. Then type this again", a.name)}
		}
	}
	// What dmc allow has given is kept without the machine, and would count again for another one of this name.
	var back []string
	for _, r := range v.Runners {
		for _, one := range r.Allow {
			right := one.Project + " " + r.Machine
			if !slices.Contains(k.Tree, r.Machine) || one.Until.IsZero() || slices.Contains(back, right) {
				continue
			}
			back = append(back, right)
			if _, err := a.d.ask(wire.KindAllow, wire.Allow{Machine: r.Machine, Project: one.Project, Until: time.Unix(0, 0).UTC()}); err != nil {
				return err
			}
			a.tell("%s may no longer use %s.", one.Project, r.Machine)
		}
	}
	if k.ByHand != "" {
		a.tell("%s still stands in the configuration. What is left, for you: what is said above, then", a.name)
		a.leftovers()
		return errShut
	}
	if left, err := a.seats(); err != nil {
		return err
	} else if left {
		return errShut
	}
	if !k.There {
		job, err := a.homeless(ctx)
		if err != nil {
			return &failure{codeAway, fmt.Errorf("the file of %s is gone already, but the controller still runs with it, closed. How to go on is not known now: %w. Type dmc agent remove %s again", a.name, err, a.name)}
		}
		if job != nil {
			a.tell("The file of %s is gone already, but the controller still runs with it, closed. Do not restart the controller yet: %s. Then type dmc agent remove %s again.", a.name, site.NoStart(job), a.name)
			return errShut
		}
		a.tell("The file of %s is gone already, but the controller still runs with it, closed. On its machine: systemctl --user restart dmc-controller.service. Then type dmc agent remove %s again. What is left after that, for you to clean up:", a.name, a.name)
		a.leftovers()
		return errShut
	}
	return a.takeOut(ctx)
}

// seats names the jobs that have one on the machine: without it the controller would not start.
func (a *adding) seats() (left bool, err error) {
	q, err := a.d.look(site.Seats)
	if err != nil {
		return false, err
	}
	for _, j := range q.Running {
		if !slices.Contains(a.k.Tree, j.Machine) {
			continue
		}
		if !left {
			if left = true; a.k.There {
				a.tell("%s stays in the configuration, closed, because jobs have a seat there:", a.name)
			} else {
				a.tell("The file of %s is gone already, but do not restart the controller: jobs have a seat there, and it would not start.", a.name)
			}
		}
		a.tell("  %s %s of %s on %s, %s", j.ID, j.Name, j.Project, j.Machine, lasted(j))
	}
	if left {
		a.tell("When they are over, type dmc agent remove %s again. dmc drop <id> removes one that is stuck.", a.name)
	}
	return left, nil
}

// homeless returns the first job with a seat on a machine that the files do not have, whichever that is; nil: there is none. With one the controller
// would not start again.
func (a *adding) homeless(ctx context.Context) (*view.Job, error) {
	q, err := a.d.look(site.Seats)
	if err != nil {
		return nil, err
	}
	for i, j := range q.Running {
		r, err := a.far.ask(ctx, site.Ask{Want: site.Look, Machine: j.Machine})
		if err != nil {
			return nil, err
		}
		if r.Look == nil {
			return nil, a.far.stranger()
		}
		if !r.Look.There || r.Look.Machine != j.Machine { // it also takes an ID, and that can be the name of a machine from before
			return &q.Running[i], nil
		}
	}
	return nil, nil
}

// takeOut takes the file of the machine away.
func (a *adding) takeOut(ctx context.Context) error {
	a.tell("The controller restarts: for about a minute no new job starts. Jobs that run go on.")
	if _, err := a.there(ctx, site.Ask{Want: site.Remove}); err != nil {
		return err
	}
	a.tell("%s is removed. What is left, for you to clean up:", a.name)
	a.leftovers()
	return nil
}

func (a *adding) leftovers() {
	a.tell("  on %s: %s uninstall", a.typedOn(), a.agent())
	a.lines()
	if len(a.k.Runners) == 0 {
		return
	}
	alias := a.name
	for _, r := range a.k.Runners {
		if r.SSH != "" && r.SSH != "local" {
			alias = r.SSH
			break
		}
	}
	config := "~/.ssh/config"
	if runtime.GOOS == "windows" {
		config = `%UserProfile%\.ssh\config`
	}
	a.tell("  here: the part Host %s in %s, and ssh-keygen -R %s", alias, config, alias)
}

// lines names what dmc never touches. A key for CI there is let in without its machine too.
func (a *adding) lines() {
	a.tell("  on the controller: the lines for %s in ~/.ssh/authorized_keys, when there are any", a.name)
}
