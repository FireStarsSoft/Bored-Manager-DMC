package cli

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/site"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// dmc agent update brings a newer dmc-agent to a machine that takes jobs, over the ssh that jobs take. This file has what happens in which order
// and what is said about it; updatefar.go what is typed over there, and updatefile.go where the program comes from.
//
// It gives nobody a new right: whoever has the key for jobs can do all of this by hand. The controller takes no part. It is only asked which
// machines there are and how they are, and what it says is not enough to copy anything: the agent over there has to say its name first.

// firstUpdating is the first version of dmc-agent that can put another one in its place when it is asked to.
const firstUpdating = "0.4.0-pre"

// roomForAgent is what the installer over there wants to be free too.
const roomForAgent = 200 << 20

const yesLasts = 24 * time.Hour // the agent over there forgets a yes after that

// How long the parts take. Tests have less.
var updateTimes = struct{ quiet, again, away, back, stale, server, settle time.Duration }{
	quiet:  time.Minute,      // without a job there; then it is asked over ssh what else it waits for
	again:  10 * time.Minute, // between two questions over ssh: such a session keeps the machine from being idle
	away:   8 * time.Minute,  // so long nothing may come from it: the new one has 3 minutes, and then the one before starts again
	back:   2 * time.Minute,  // so long the one before may take to write down why it is back
	stale:  30 * time.Second, // after which the controller has forgotten what the one before has reported
	server: time.Minute,      // for its ssh server, after the new one has connected
	settle: 5 * time.Second,  // between two tries to hear whether a yes has arrived
}

// updating is one machine in a dmc agent update.
type updating struct {
	*adding // for its questions to the controller and to a person, and for what it says about a machine
	files   programs
	alias   string
	at      words
	has     string // the version over there
	new     what
	prog    *digest

	copied  bool      // the new program may be over there, and nobody needs it yet
	agreed  bool      // the agent there may count on a yes
	theirs  bool      // that was there before this command, so somebody else may have said it
	until   time.Time // of the yes
	changes bool      // the agent there has begun: it ends for the new one, and nobody can take that back
	over    bool      // the new one is in its place, or never will be with this yes
	runs    bool      // it is in its place
}

func agentUpdate(c command, args []string, s streams) int {
	f := newFlags(c.name)
	from := f.String("from", "", "the `folder` with the files of a release: the dmc-agent for each system, and SHA256SUMS. Not given: ~/.config/dmc/agents")
	names, err := everyWord(f, args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		c.help(f, s.out)
		return codeOK
	case err != nil:
		s.say("%s: %v", c.name, err)
		return codeWrong
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return updateAll(ctx, s, *from, names)
}

// updateAll takes one machine after the other. The first one that does not get its new agent ends it: the next ones could go the same way.
func updateAll(ctx context.Context, s streams, from string, names []string) int {
	a, err := newAdding(ctx, s, "")
	if err != nil {
		return s.fail(err)
	}
	defer a.close()
	if len(names) == 0 {
		return a.older()
	}
	from = cmp.Or(from, filepath.Join(a.home, ".config", "dmc", "agents"))
	for i, name := range names {
		a.name = name
		u := &updating{adding: a, files: programs(from)}
		if code := u.ended(ctx, u.update(ctx)); code != codeOK {
			if rest := names[i+1:]; len(rest) > 0 {
				a.tell("Nothing was done with %s.", strings.Join(rest, ", "))
			}
			return code
		}
	}
	return codeOK
}

// everyWord reads flags before and behind any number of words.
func everyWord(f *flag.FlagSet, args []string) (words []string, err error) {
	for {
		if err := f.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, err
			}
			return nil, errors.New(wrongFlag(f, err))
		}
		if f.NArg() == 0 {
			return words, nil
		}
		if f.Arg(0) == "" {
			return nil, errors.New("the name of a machine is empty")
		}
		words, args = append(words, f.Arg(0)), f.Args()[1:]
	}
}

// older lists the machines whose agent is older than the controller, and changes nothing.
func (a *adding) older() int {
	_, v, err := a.now()
	if err != nil {
		return a.fail(err)
	}
	has := v.Controller.Version
	t := table{{"Machine", "Agent", "To Update It"}}
	var away []string
	for i := range v.Machines {
		m := &v.Machines[i]
		switch {
		case m.Parent != "":
		case m.Agent == "":
			away = append(away, m.Name)
		case !view.Older(m.Agent, has):
		default:
			t = append(t, []string{m.Name, m.Agent, cmp.Or(byHandOnly(v, m), "dmc agent update "+m.Name)})
		}
	}
	if len(t) > 1 {
		if _, err := fmt.Fprint(a.out, t.fit(0)); err != nil {
			return a.fail(&failure{codeWrite, err})
		}
		a.tell("The controller has %s.", has)
	} else {
		a.tell("No agent is known to be older than the controller, which has %s.", has)
	}
	if len(away) > 0 {
		a.tell("Not connected, so nobody knows what they have: %s.", strings.Join(away, ", "))
	}
	return codeOK
}

// byHandOnly is what somebody has to do for a machine whose agent is older than the controller, when dmc agent update cannot do it. Empty: it can.
func byHandOnly(v *view.Answer, m *view.Machine) string {
	switch {
	case withoutAgent(m):
		return "it runs dmc agent: replace dmc there by hand"
	case view.Older(m.Agent, firstUpdating) && aliasOf(v, m.Name) != "": // without an alias the update prints that line itself
		return "by hand, once: dmc agent line " + m.Kind
	}
	return ""
}

// errHand ends a machine that has to be updated by hand, and all is said about that.
var errHand = errors.New("it cannot be updated from here")

// goodAlias is what stands before the : of scp and has no other meaning for it or for ssh.
var goodAlias = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@-]*$`)

func never(format string, args ...any) error {
	return &failure{codeNever, fmt.Errorf(format, args...)}
}

// shut is an end that waiting longer does not change, see adding.wait.
func shut(format string, args ...any) error {
	return &failure{codeAway, &said{text: fmt.Sprintf(format, args...)}}
}

func (u *updating) tick(state, format string, args ...any) {
	u.tell("  %-4s %s", state, fmt.Sprintf(format, args...))
}

func (u *updating) update(ctx context.Context) error {
	m, v, err := u.which()
	if err != nil {
		return err
	}
	if u.alias == "" {
		return u.byHand(ctx, m, v)
	}
	u.d.close() // what comes now waits for a person
	if _, err := u.files.sums(); err != nil {
		return &failure{codeWrong, err} // before anything is asked over there
	}
	st, err := u.look(ctx)
	if err != nil {
		return err
	}
	if u.prog, err = u.files.find(u.new.system, u.new.arch); err != nil {
		return &failure{codeWrong, err}
	}
	if st.Update != nil {
		return u.goOn(ctx, st.Update)
	}
	defer func() {
		if u.copied && !u.agreed {
			u.clean(ctx)
		}
	}()
	if older, err := u.bring(ctx); err != nil || !older {
		return err
	}
	if err := u.may(ctx); err != nil {
		return err
	}
	ok, err := u.yes(ctx, "%s has %s. Put %s in its place when no job runs there?", u.name, u.has, u.new.version)
	if err != nil {
		return err
	}
	if !ok {
		u.tell("Nothing was changed.")
		return errNo
	}
	if err := u.agree(ctx); err != nil {
		return err
	}
	return u.follow(ctx)
}

// goOn is for a machine where somebody has said yes already, such as this command before its terminal was closed.
func (u *updating) goOn(ctx context.Context, is *farUpdate) error {
	u.new.version, u.until = is.Version, is.Until
	if u.changes = is.Step == farChanges; !u.changes {
		if !goodVersion.MatchString(is.Version) {
			return shut("another update waits on %s already, and what the agent there says about it cannot be read. Nothing was copied", u.name)
		}
		// Only a look, which goes well when the file that waits there is the one that is here. The yes is not said again: that would make it longer.
		text, err := reach.says(ctx, u.alias, u.at.may(is.Version, u.prog.sum))
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil:
			return shut("another update waits on %s already, to %s, %s, and dmc cannot go on with it: %s. Nothing was copied. To take that one back, on %s: %s", u.name, is.Version, till(is.Until), whyNot(text, err), u.name, u.at.withdraw())
		}
	}
	u.agreed, u.theirs = true, true
	u.tell("%s waits with %s already, %s. dmc goes on from there.", u.name, u.new.version, till(u.until))
	return u.follow(ctx)
}

// which finds the machine, and the alias that jobs take to it. Without an alias it is only measured.
func (u *updating) which() (*view.Machine, *view.Answer, error) {
	_, v, err := u.now()
	if err != nil {
		return nil, nil, err
	}
	i := slices.IndexFunc(v.Machines, func(m view.Machine) bool { return m.Name == u.name || m.ID == u.name && m.ID != "" })
	if i < 0 {
		return nil, nil, never("there is no machine %q; dmc machines lists them", u.name)
	}
	m := &v.Machines[i]
	u.name = m.Name
	switch around := outermost(v, m.Name); {
	case m.Parent != "" && around != nil:
		return nil, nil, never("%s is inside %s and has no agent of its own: dmc agent update %s", m.Name, around.Name, around.Name)
	case m.Name == v.Controller.Machine:
		return nil, nil, never("the controller runs on %s and measures it itself: it has no agent. A newer dmc there is for both", m.Name)
	case !m.Gone() && withoutAgent(m):
		return nil, nil, never("%s runs dmc agent and not dmc-agent. That is another program, and cannot be updated from here: put the newer dmc there by hand, and start its agent again", m.Name)
	}
	u.at = words{m.Kind == view.KindWindows}
	if u.alias = aliasOf(v, m.Name); u.alias != "" && !goodAlias.MatchString(u.alias) {
		return nil, nil, &failure{codeWrong, fmt.Errorf("%q, the ssh of a runner on %s in the configuration of the controller, cannot be used here: only letters, digits, dot, -, _ and @ can", u.alias, m.Name)}
	}
	return m, v, nil
}

// aliasOf is the ssh that jobs take to a machine, or else to one inside it. Empty: there is none.
func aliasOf(v *view.Answer, name string) (alias string) {
	tree := site.Tree(v, name)
	for _, r := range v.Runners {
		if site.Goes(r.SSH) && slices.Contains(tree, r.Machine) {
			if r.Machine == name {
				return r.SSH
			}
			alias = cmp.Or(alias, r.SSH)
		}
	}
	return alias
}

// byHand is for a machine without a way of ssh: somebody pastes the line there. The controller names the file and its hash, and nobody has to
// believe it: the file has to be the one that is on this computer too.
func (u *updating) byHand(ctx context.Context, m *view.Machine, v *view.Answer) error {
	if has := v.Controller.Version; m.Agent != "" && (m.Agent == has || view.Older(has, m.Agent)) {
		u.tell("%s has %s, which is not older than the controller. Nothing was changed.", u.name, m.Agent)
		return nil
	}
	u.d.close()
	u.tell("%s takes no jobs over ssh, so dmc cannot get there. Somebody has to type a line at that computer.", u.name)
	mine, err := u.files.find(m.Kind, "amd64") // the door has no other one
	if err != nil {
		return &failure{codeWrong, fmt.Errorf("the line is not printed: without the file here nobody can tell whether the one of the controller is the right one: %w", err)}
	}
	r, err := u.far.ask(ctx, site.Ask{Want: site.File, Kind: m.Kind})
	if err != nil {
		return err
	}
	if !strings.EqualFold(r.Hash, mine.sum) {
		return shut("the line is not printed: the controller gives away another file than %s. Put the same release in both places. When you have just done that, somebody else may have changed the one on the controller", mine.path)
	}
	text, err := invitation{kind: m.Kind, address: r.Address, hash: mine.sum}.line()
	if err != nil {
		return err
	}
	where := "as the account that dmc-agent runs as, without sudo"
	if u.at.windows {
		where = "in an ordinary window of PowerShell or cmd, not as administrator"
	}
	u.tell("On %s, %s:", u.name, where)
	if _, err := fmt.Fprintln(u.out, text); err != nil {
		return &failure{codeWrite, err}
	}
	return errHand
}

// look asks the agent over there who it is, and whether it can be updated. Until it has said its name, nothing is sent.
func (u *updating) look(ctx context.Context) (*farStatus, error) {
	text, err := reach.says(ctx, u.alias, u.at.version())
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil && !answered(err) {
		return nil, u.noWay(err)
	}
	is, ok := programSays(text)
	if err != nil || !ok {
		return nil, never("%s has no dmc-agent where it should be, %s, for the account of ssh %s. When it runs dmc agent, that is another program: put the newer dmc there by hand", u.name, u.at.agent(), u.alias)
	}
	if view.Older(is.version, firstUpdating) {
		kind := view.KindLinux
		if u.at.windows {
			kind = view.KindWindows
		}
		return nil, never("%s has dmc-agent %s, and that cannot do this yet. Bring it a newer one once by hand: dmc agent line %s prints what to type there", u.name, is.version, kind)
	}
	st, err := u.status(ctx)
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case err != nil && !answered(err):
		return nil, u.noWay(err)
	case err != nil:
		return nil, shut("the agent on %s has to run for this, and it does not say how it is: %v", u.name, err)
	case st.Machine != u.name:
		who := fmt.Sprintf("says that it is %s", st.Machine)
		if st.Machine == "" {
			who = "does not belong to a controller"
		}
		return nil, shut("ssh %s leads to another computer than %s: the agent there %s. Nothing was copied. Look at the part Host %s in %s", u.alias, u.name, who, u.alias, u.configFile())
	}
	u.has, u.new = cmp.Or(st.Version, is.version), what{system: is.system, arch: is.arch}
	return st, nil
}

func (u *updating) status(ctx context.Context) (*farStatus, error) {
	text, err := reach.says(ctx, u.alias, u.at.status())
	if st, wrong := readStatus(text); wrong == nil {
		return st, nil // its exit code says how the agent is, which is no reason not to read it
	} else if err == nil {
		err = &unwell{0, "", wrong}
	}
	return nil, err
}

// noWay says what helps when ssh does not get there.
func (u *updating) noWay(err error) error {
	text := fmt.Sprintf("ssh %s does not work from here: %v.", u.alias, err)
	switch said := err.Error(); {
	case strings.Contains(said, otherKey):
		text = fmt.Sprintf("the ssh server that answers for %s has another key than the one that is known here, so it can be another computer. When you know why, ssh-keygen -R %s forgets the old one.", u.alias, u.alias)
	case strings.Contains(said, noHost):
		text += fmt.Sprintf(" The key of its server is not known here. Type ssh %s once, and say yes only when the fingerprint is the one on the screen of %s.", u.alias, u.name)
	case strings.Contains(said, noKey):
		text += fmt.Sprintf(" When the key needs its passphrase, add it with ssh-add. dmc agent add %s tests the way for jobs, and says what is missing.", u.name)
	}
	return shut("%s Nothing was changed on %s", text, u.name)
}

// bring copies the new program and starts it over there, where it says what it is. older is false when there is no reason to go on.
func (u *updating) bring(ctx context.Context) (older bool, err error) {
	if text, err := reach.says(ctx, u.alias, u.at.room()); err == nil {
		if free, ok := freeOf(u.at.windows, text); ok && free < roomForAgent {
			return false, shut("only %d MB are free on %s where dmc-agent is, and %d are needed. Nothing was copied", free>>20, u.name, roomForAgent>>20)
		}
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	u.tick("..", "Copying %s to %s", filepath.Base(u.prog.path), u.name)
	u.copied = true
	if err := reach.send(ctx, u.alias, u.prog.path, u.at.freshPath()); err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, shut("the program could not be copied to %s: %v. The agent there was not touched", u.name, err)
	}
	text, err := reach.says(ctx, u.alias, u.at.try())
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	is, ok := programSays(text)
	switch {
	case err != nil && !answered(err):
		return false, shut("ssh %s was cut before the new program had said what it is: %v. The agent there was not touched", u.alias, err)
	case err != nil:
		return false, shut("the new program does not start on %s: %v. The agent there was not touched", u.name, err)
	case !ok || is.system != u.new.system || is.arch != u.new.arch:
		return false, shut("the new program does not say on %s what it is. The agent there was not touched", u.name)
	}
	u.new.version = is.version
	switch {
	case u.new.version == u.has:
		u.tell("%s has %s already. Nothing was changed.", u.name, u.has)
		return false, nil
	case view.Older(u.new.version, u.has):
		return false, never("%s has %s, and the one here is %s. An agent never goes back to an older version from afar: that is for somebody at that computer", u.name, u.has, u.new.version)
	}
	u.tick("ok", "dmc-agent %s is on %s, and starts there", u.new.version, u.name)
	return true, nil
}

// clean takes the new program away again, unless somebody else has said yes to it since the first look. It does nothing where it lies, so it is no
// harm when that does not work.
func (u *updating) clean(ctx context.Context) {
	ctx = context.WithoutCancel(ctx)
	u.copied = false
	st, err := u.status(ctx)
	if err == nil && st.Update != nil {
		u.tell("But somebody else has said yes to %s on %s meanwhile, %s.", st.Update.Version, u.name, till(st.Update.Until))
		return
	}
	if err == nil {
		_, err = reach.says(ctx, u.alias, u.at.drop())
	}
	if err != nil {
		u.tell("The new program could not be deleted on %s: %v. It is not used there, and the next dmc agent update puts its own in its place.", u.name, err)
	}
}

// may asks the agent over there before the person here is asked: it knows what it would refuse, and what is worth knowing about this version.
func (u *updating) may(ctx context.Context) error {
	text, err := reach.says(ctx, u.alias, u.at.may(u.new.version, u.prog.sum))
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case answered(err):
		return u.refused(text, err)
	case err != nil:
		return shut("ssh %s was cut before the agent there had looked at the new program: %v. It goes on as before", u.alias, err)
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	for _, line := range lines[:len(lines)-1] { // the last one says that it can be, and that is the question
		u.tell("%s", strings.TrimSpace(line))
	}
	return nil
}

func (u *updating) refused(text string, err error) error {
	return shut("the agent on %s does not take it: %s. It goes on as before", u.name, whyNot(text, err))
}

// agree says yes to the agent over there. The session ends with that: a session keeps the machine from being idle. A Ctrl-C does not end it in the
// middle.
func (u *updating) agree(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	still := context.WithoutCancel(ctx)
	u.until = time.Now().Add(yesLasts)
	text, err := reach.says(still, u.alias, u.at.agree(u.new.version, u.prog.sum))
	if err == nil {
		u.agreed = true
		return nil
	}
	if answered(err) {
		return u.refused(text, err)
	}
	// The line was cut. The yes can have arrived all the same. It is said once more, which changes nothing then.
	u.agreed = true
	var wrong error
	for range 3 {
		select {
		case <-ctx.Done():
			return ctx.Err() // ended takes it back, or says until when it counts
		case <-time.After(updateTimes.settle):
		}
		text, again := reach.says(still, u.alias, u.at.agree(u.new.version, u.prog.sum))
		if again == nil {
			return nil
		}
		var st *farStatus
		if st, wrong = u.status(still); wrong != nil {
			continue
		}
		if st.waitsFor(u.new.version) || st.Version == u.new.version {
			return nil
		}
		if answered(again) {
			u.agreed = false
			return u.refused(text, again)
		}
	}
	if wrong == nil {
		u.agreed = false
		return shut("ssh %s was cut before the agent there had heard the yes: %v. It goes on as before", u.alias, err)
	}
	u.over = true
	return shut("nobody knows whether the agent on %s has heard the yes, because ssh %s was cut: %v. %s Type the same command again: it finds out, and goes on from there", u.name, u.alias, err, u.stillCounts("If it has, that"))
}

// stillCounts says until when a yes counts that cannot be taken back from here now.
func (u *updating) stillCounts(yes string) string {
	return fmt.Sprintf("%s counts %s: until then the agent puts %s in its place when no job runs there. To take it back, on %s: %s.", yes, till(u.until), u.new.version, u.name, u.at.withdraw())
}

func till(t time.Time) string {
	if t.IsZero() {
		return "for a day at most"
	}
	return "until " + host.Until(t, time.Now())
}

// follow looks at the machine until the new one is in its place. It looks at what the controller says, and seldom asks over there.
func (u *updating) follow(ctx context.Context) error {
	before := ""        // what was said last about what it waits for
	trouble := ""       // what the agent before has reported last in place of a reading
	closes := false     // that was that it ends for the new one
	var gone time.Time  // since when nothing comes from it; zero: it is connected
	var fresh time.Time // since when the new one is connected; zero: it is not
	var last time.Time  // the last reading that the controller had then
	var hurry time.Time // until then it is asked every few seconds: how it has ended is written down in a moment
	start, silent := time.Now(), false
	quiet, asked := start, start
	once := func(text string) {
		if text != "" && text != before {
			before = text
			u.tick("..", "%s", text)
		}
	}
	if u.theirs {
		u.tell("The agent there does it by itself. Ctrl+C only ends this command: the yes was there before it.")
	} else {
		u.tell("The agent there does it by itself now. Until then Ctrl+C takes the yes back.")
	}
	err := u.wait(ctx, lookPause, func() (bool, error) {
		v, err := u.d.look(wire.Read{What: "queue"})
		if err != nil {
			return false, err
		}
		m := machineOf(v, u.name)
		if m == nil {
			return false, shut("the controller does not know %s any more", u.name)
		}
		now := time.Now()
		if m.Gone() {
			if gone.IsZero() {
				gone = now
				if u.changes = u.changes || closes; u.changes {
					once(u.name + " is away: its agent ends, and the new one has 3 minutes to connect. Otherwise the one before comes back")
				} else {
					once(u.name + " is away. The yes waits there until it is back and no job runs")
				}
			}
			switch {
			case now.Sub(gone) <= updateTimes.away:
			case !u.changes: // it sleeps, or its network is gone
				return false, shut("nothing has come from %s for %s. Its agent had not begun with the update by then, as far as dmc knows. Type the same command again when it is back: it goes on from there", u.name, view.Ago(now.Sub(gone)))
			default:
				u.over = true
				return false, shut("nothing has come from %s for %s, so the agent there may not run. Somebody has to look at that computer. This starts it, or says why it does not: %s install", u.name, view.Ago(now.Sub(gone)), u.at.agent())
			}
			return false, nil
		}
		troubled := m.Closed != nil && m.Closed.Kind == "trouble"
		if m.Agent == u.new.version {
			if gone, u.changes = (time.Time{}), true; fresh.IsZero() {
				fresh, last = now, m.Read
			}
			switch {
			case m.Refused != "":
				once("The controller does not use what the new one reports: " + m.Refused)
				return false, nil
			case troubled: // it sends no reading then, and says this in its place. But for some seconds the controller still has what the one before has said
				return trouble != "" && m.Closed.Why != trouble || now.Sub(fresh) > updateTimes.stale, nil
			}
			return m.Read.After(last), nil
		}
		if !gone.IsZero() || !fresh.IsZero() {
			gone, fresh, hurry = time.Time{}, time.Time{}, now.Add(updateTimes.back)
		}
		if trouble = ""; troubled {
			trouble = m.Closed.Why
		}
		closes = strings.Contains(trouble, "dmc-agent "+u.new.version+" in its place")
		if jobs := seatsIn(v, u.name); len(jobs) > 0 {
			quiet = now
			once("Waits: " + strings.Join(jobs, ", ") + map[bool]string{true: " runs there", false: " run there"}[len(jobs) == 1])
		} else if troubled {
			once(m.Closed.Why)
		}
		due := now.Sub(asked) >= updateTimes.again || now.Sub(quiet) >= updateTimes.quiet && !asked.After(quiet)
		if !due && (now.After(hurry) || now.Sub(asked) < updateTimes.settle) {
			return false, nil
		}
		asked = now
		st, err := u.status(ctx)
		switch {
		case ctx.Err() != nil:
			return false, ctx.Err()
		case err != nil:
			if !silent {
				silent = true
				u.tell("The agent on %s cannot be asked over ssh now: %v. dmc goes on looking at what the controller says.", u.name, err)
			}
			return false, nil
		case st.Version == u.new.version:
			return false, nil // the controller says so in a moment
		case st.waitsFor(u.new.version):
			if u.changes = st.Update.Step == farChanges; !u.changes {
				hurry = time.Time{}
			} else if hurry.IsZero() {
				hurry = now.Add(updateTimes.back)
			}
			if why := st.Update.Why; why != "" {
				once("Waits: " + why)
			}
			return false, nil
		}
		u.over = true
		why := "the agent does not say why"
		if st.Updated != nil && st.Updated.Version == u.new.version && st.Updated.Why != "" {
			why = strings.TrimRight(st.Updated.Why, ".")
		}
		return false, shut("%s keeps %s: %s", u.name, st.Version, why)
	})
	if err != nil {
		return err
	}
	u.over, u.runs = true, true
	u.tick("ok", "%s is in place, and connected", u.new.version)
	return u.after(ctx)
}

// seatsIn names the jobs with a seat on a machine or on one inside it.
func seatsIn(v *view.Answer, name string) (jobs []string) {
	tree := site.Tree(v, name)
	for _, j := range v.Running {
		if slices.Contains(tree, j.Machine) {
			jobs = append(jobs, j.ID+" of "+j.Project)
		}
	}
	return jobs
}

// after waits until jobs can come, and says what an update does not bring by itself.
func (u *updating) after(ctx context.Context) error {
	var m *view.Machine
	last, until := "", time.Now().Add(openMost)
	if err := u.wait(ctx, lookPause, func() (bool, error) {
		var err error
		if m, _, err = u.now(); err != nil {
			return false, err
		}
		if m == nil || m.Open || m.Paused || m.Closed == nil || time.Now().After(until) {
			return true, nil
		}
		switch m.Closed.Kind {
		case "off", "silent", "resting":
			if m.Closed.Kind != last {
				last = m.Closed.Kind
				u.tell("%s opens soon: %s", u.name, m.Closed.Why)
			}
			return false, nil
		}
		return true, nil
	}); err != nil {
		return err
	}
	var st *farStatus
	var err error
	for until := time.Now().Add(updateTimes.server); ; {
		if st, err = u.status(ctx); err == nil || ctx.Err() != nil || time.Now().After(until) {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(updateTimes.settle):
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	well := err == nil && m != nil && (m.Open || m.Paused || st.Paused || m.Closed == nil || !slices.Contains([]string{"off", "silent", "resting", "trouble"}, m.Closed.Kind))
	switch {
	case err != nil:
		u.tell("But ssh %s does not get to it now, and jobs take the same way: %v", u.alias, err)
	case len(st.Lacks) > 0: // the new one has to ask before it changes these, and here nobody sits
		u.tell("On %s this is not yet as %s would have it:", u.name, u.new.version)
		for _, text := range st.Lacks {
			u.tell("  %s", text)
		}
		u.tell("To put it right, somebody types there: %s install", u.at.agent())
	}
	u.tell("%s", u.says())
	if !well {
		return errShut
	}
	return nil
}

// ended turns the end of one machine into an exit code. What was begun over there is taken back when somebody has pressed Ctrl+C, or it is said
// that it still counts.
func (u *updating) ended(ctx context.Context, err error) int {
	switch {
	case ctx.Err() != nil && u.runs:
		u.tell("Stopped. %s is in place on %s all the same.", u.new.version, u.name)
		return codeStopped
	case ctx.Err() != nil && u.agreed && !u.over:
		u.takeBack(ctx)
		return codeStopped
	case ctx.Err() != nil:
		if news(err) {
			u.fail(err)
		} else {
			u.tell("Stopped. Nothing was changed on %s.", u.name)
		}
		return codeStopped
	case err == nil:
		return codeOK
	case errors.Is(err, errNo):
		return codeWrite
	case errors.Is(err, errHand):
		return codeNever
	case errors.Is(err, errShut):
		return codeAway
	}
	code := u.fail(err)
	if u.agreed && !u.over {
		u.tell("%s", u.stillCounts("The yes"))
	}
	return code
}

func (u *updating) takeBack(ctx context.Context) {
	const goesOn = "Stopped, but %s changes to %s just now, and that cannot be taken back from here. When the new one does not connect, the one before comes back. dmc machines shows what %s has."
	switch {
	case u.theirs && u.changes:
		u.tell(goesOn, u.name, u.new.version, u.name)
		return
	case u.theirs:
		u.tell("Stopped. %s", u.stillCounts("The yes"))
		return
	}
	ctx = context.WithoutCancel(ctx)
	u.tell("Taking the yes back.")
	text, err := reach.says(ctx, u.alias, u.at.withdraw())
	switch {
	case err == nil:
		u.tell("Stopped. %s keeps %s.", u.name, u.has)
	case answered(err):
		u.tell("Stopped, but the yes could not be taken back: %s. dmc machines shows what %s has.", whyNot(text, err), u.name)
	case u.changes:
		u.tell(goesOn, u.name, u.new.version, u.name)
	default:
		u.tell("Stopped, but %s cannot be told: %v. %s", u.name, err, u.stillCounts("The yes"))
	}
}
