package site

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/door"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// folder is the one beside machines.toml. Names in it with a dot in front are not read by the controller.
const folder = "machines.d"

func (s *Site) path(name string) string { return filepath.Join(filepath.Dir(s.Config), folder, name) }

// inFolder returns the name of a file as conf writes it, machines.d/win-2.toml, without the folder; or nothing for machines.toml.
func inFolder(file string) string {
	name, ok := strings.CutPrefix(file, folder+"/")
	if !ok {
		return ""
	}
	return name
}

// look reads the files. a is what the running controller says when both agree, see agree; nil: it was not asked, so nothing is said that
// needs it, beside how ByHand ends.
func (s *Site) look(ctx context.Context, name string, a *view.Answer) (*Known, error) {
	m, err := conf.LoadMachines(s.Config)
	if err != nil {
		return nil, err
	}
	k := &Known{Machine: m.Named(name)}
	k.Next[0], k.Next[1] = m.NextIDs(s.lastID())
	if k.Tree = m.Tree(k.Machine); k.Tree != nil {
		i := slices.IndexFunc(m.Sched.Machines, func(c sched.MachineConfig) bool { return c.Name == k.Machine })
		k.There, k.Kind, k.ID, k.Inside = true, m.Kinds[i], m.Label(i).ID, m.Sched.Machines[i].Parent
		k.File, k.Here = file(m.Homes, k.Machine), m.Here == k.Machine
		for _, r := range m.Sched.Runners {
			if slices.Contains(k.Tree, r.Machine) {
				k.Runners = append(k.Runners, Runner{r.Name, r.Machine, r.Labels, r.SSH, file(m.Files, r.Name)})
			}
		}
		if _, err := s.own(m, k.Machine); err != nil {
			k.ByHand = s.byHand(ctx, m, a, err).Error()
		}
	}
	k.Typed = a != nil && len(Ways(a, k.Machine)) > 0 && !Afar(a, k.Machine) // also of one that cannot have a mark: it tells a PC that this half knows such machines
	if k.Door, err = s.who(ctx, k.Machine); err != nil || !canMark(k.Machine) {
		return k, err
	}
	// One can be left of a machine that is gone, or whose file is.
	n := s.marked(k.Machine)
	k.Marked, k.Opened = n != nil, n != nil && n.Jobs
	if a != nil {
		k.Joined = n.came(joined(k.Door))
		k.Ways = Ways(a, k.Machine)
		k.Well = n.unused(joined(k.Door), k.Ways)
	}
	return k, nil
}

// file is where something stands.
func file(files map[string]string, name string) string {
	if f := files[name]; f != "" {
		return f
	}
	return "machines.toml"
}

// put writes the file of a new machine, or gives one that is there and has no runner its runners, beside what stands there. fresh is what the
// one who asks took it for: another one may have added a machine of this name meanwhile.
//
// With a runner the machine is untested, and its mark is there before the runner: its agent can be there already, from before or over ssh, and
// it would get a job at once. Whatever is cut from there on, it stays closed, and the next dmc agent add goes on with it. Who was accepted before stays
// in the mark. A new machine begins with nobody: a computer that has joined under its name since the PC has looked belongs to one from before.
func (s *Site) put(ctx context.Context, name string, p *conf.Plan, fresh bool) (err error) {
	if p == nil || p.Machine != name {
		return errors.New("the plan of the machine is missing")
	}
	m, err := conf.LoadMachines(s.Config)
	if err != nil {
		return err
	}
	known := m.Tree(name) != nil
	target := name + ".toml"
	if known && fresh {
		return meanwhile(name + " is there already")
	}
	if !known && !fresh {
		return meanwhile(name + " is not there any more")
	}
	if known {
		if m, _, err = s.agree(ctx, name); err != nil {
			return err
		}
		if home := inFolder(m.Homes[name]); home != "" {
			target = home
		}
		if !p.Jobs {
			return fmt.Errorf("%s is there already", name)
		}
		for _, r := range m.Sched.Runners {
			if r.Machine == name {
				return meanwhile(fmt.Sprintf("%s has the runner %s already", name, r.Name))
			}
		}
	}
	nobody := false // has a key of the new machine, and no code of it is good
	if fresh {
		_, silent := s.door(ctx, door.Ask{Want: door.AskEnd, Machine: name})
		var d *door.Machine
		if silent == nil {
			d, silent = s.who(ctx, name)
		}
		if d != nil {
			return meanwhile("a computer has joined as " + name)
		}
		nobody = silent == nil
	}
	text, err := p.Text(known)
	if err != nil {
		return err
	}
	before, err := s.read(target)
	switch {
	case err != nil:
		return err
	case before != nil && !known:
		return fmt.Errorf("the file %s is there already and has other machines", s.path(target))
	case before != nil:
		text = slices.Concat(before, []byte("\n"), text)
	}
	back := name + " was taken out again"
	if known {
		back = name + " is only measured, as before"
	}
	// A mark that is there already is from a machine that is gone, or says nothing any more: with this runner nobody has tested it. One that is
	// only measured has it too while it is new: then dmc agent remove takes it out also without a controller.
	had, err := s.read(conf.MarkName(name))
	if err != nil { // it is there, and stays
		return fmt.Errorf("%w; nothing was changed", err)
	}
	if had == nil && s.marked(name) != nil {
		had = []byte{}
	}
	var n note
	if was := s.marked(name); was != nil && known {
		n = note{Since: was.Since, Line: was.Line}
	} else if known {
		d, _ := s.who(ctx, name) // when the door is silent, nobody counts as accepted, and dmc agent add asks
		n.Since = joined(d)
	}
	if err := s.mark(name, n); err != nil {
		if s.restore(conf.MarkName(name), had) != nil { // it can stand there all the same
			return &unsure{fmt.Errorf("%w; nothing was changed, but %s has a mark now and can be closed. dmc agent add %s goes on with that", err, name, name)}
		}
		return fmt.Errorf("%w; nothing was changed", err)
	}
	err = s.change(ctx, target, text, unchanged, back, nil, func(a *view.Answer) error {
		switch m := machine(a, name); {
		case m == nil || p.Jobs && !slices.ContainsFunc(a.Runners, func(r view.Runner) bool { return r.Machine == name }):
			return errOther
		case p.Jobs && !m.Untested:
			// It was restarted just now, so once more does not help.
			return fmt.Errorf("%w. Then the dmc that %s starts has to be updated", errOlder, unitName)
		}
		return nil
	}, nil)
	var u *unsure
	switch {
	case err == nil && !p.Jobs && nobody:
		s.unmark(name)
	case err != nil && !errors.As(err, &u):
		if s.restore(conf.MarkName(name), had) != nil && known {
			err = fmt.Errorf("%w. And its mark could not be taken away, so it can be closed: dmc agent add %s goes on with that", err, name)
		}
	}
	if err == nil {
		if m, err := conf.LoadMachines(s.Config); err == nil {
			s.keepID(m) // an error does no harm yet: remove does it again
		}
	}
	return err
}

// machine finds one in an answer of the controller.
func machine(a *view.Answer, name string) *view.Machine {
	if i := slices.IndexFunc(a.Machines, func(m view.Machine) bool { return m.Name == name }); i >= 0 {
		return &a.Machines[i]
	}
	return nil
}

const label = "docker"

// docker gives the runner of a machine the label docker. Before an agent has seen Docker answer, that would close the machine for all jobs.
func (s *Site) docker(ctx context.Context, name string) error {
	m, v, err := s.agree(ctx, name)
	if err != nil {
		return err
	}
	var runner, target string
	reached := false
	for _, r := range m.Sched.Runners {
		if r.Machine != name {
			continue
		}
		if slices.Contains(r.Labels, label) {
			return nil // it was typed again
		}
		if runner == "" || !reached && Goes(r.SSH) { // the one that is tested, see Known.Runner
			runner, target, reached = r.Name, m.Files[r.Name], Goes(r.SSH)
		}
	}
	byHand := func(why string) error {
		return fmt.Errorf("%s. Write %q into the labels of [runner.%s] in %s on the controller yourself%s", why, label, runner, file(m.Files, runner), thenRestart(m, v))
	}
	switch {
	case runner == "":
		return fmt.Errorf("%s has no runner", name)
	case target == "":
		return byHand("dmc does not change machines.toml")
	}
	target = inFolder(target)
	before, err := s.read(target)
	if err != nil {
		return err
	}
	text, err := conf.AddLabel(before, runner, label)
	if err != nil {
		return byHand(err.Error())
	}
	return s.change(ctx, target, text, unchanged, "the file of "+name+" from before is back", func(next *conf.Machines) error {
		if !m.OnlyLabel(next, runner, label) {
			return byHand("the file has a form that dmc cannot change safely")
		}
		return nil
	}, func(a *view.Answer) error {
		if !slices.ContainsFunc(a.Runners, func(r view.Runner) bool { return r.Name == runner && slices.Contains(r.Labels, label) }) {
			return errOther
		}
		return nil
	}, nil)
}

// remove takes the file of a machine away. No job may have a seat there: without the machine the controller would not start. Its mark comes
// first and goes last, so when this fails the machine is closed, and dmc agent add goes on from there.
func (s *Site) remove(ctx context.Context, name string) error {
	m, err := conf.LoadMachines(s.Config)
	if err != nil {
		return err
	}
	tree := m.Tree(name)
	if tree == nil {
		// It was typed again. The controller can still run with the machine, and then the mark has to stay.
		a, err := s.lookAgain(ctx)
		if err == nil && machine(a, name) != nil {
			err = errOther
		}
		if err != nil {
			return &unsure{fmt.Errorf("the file of %s is gone already, but nobody knows that of the controller: %w. Type this again", name, err)}
		}
		s.forget(ctx, name)
		return nil
	}
	target, err := s.own(m, name)
	if err != nil {
		return s.byHand(ctx, m, nil, err)
	}
	// The pauses are the owner's, and a controller that starts without the machine forgets them.
	paused := map[string]time.Time{}
	a, unknown := s.lookAgain(ctx)
	switch {
	case unknown == nil:
		inside := slices.Concat(tree, Tree(a, name))
		for _, one := range a.Machines {
			if one.Paused && slices.Contains(inside, one.Name) {
				paused[one.Name] = one.PausedUntil
			}
		}
	case s.Service.Runs(ctx) == nil:
		return fmt.Errorf("the controller does not say whether %s is paused: %w; its file was not changed. Type this again in a minute. When it stays like that: systemctl --user restart %s", name, unknown, unitName)
	}
	if unknown == nil {
		inside := slices.Concat(tree, Tree(a, name))
		if i := slices.IndexFunc(a.Running, func(j view.Job) bool { return slices.Contains(inside, j.Machine) }); i >= 0 {
			j := a.Running[i]
			return fmt.Errorf("%s has a seat on %s, and without it the controller does not start. Type this again when %s is over (dmc drop %[1]s removes one that is stuck); the file of %[4]s was not changed", j.ID, j.Machine, j.ID, name)
		}
	}
	if err := s.keepID(m); err != nil {
		return err
	}
	if _, err := s.close(ctx, m, a, name); err != nil {
		return err
	}
	nothing := "the file of " + name + " was not changed"
	if canMark(name) {
		nothing += ", and its mark stays"
	}
	err = s.change(ctx, target, nil, nothing, "the file of "+name+" is back", nil, func(a *view.Answer) error {
		if machine(a, name) != nil {
			return errOther
		}
		return nil
	}, func(ctx context.Context) error {
		if unknown != nil {
			return fmt.Errorf("whether %s was paused is not known; dmc pause %s sets it again", name, name)
		}
		ctx, stop := context.WithTimeout(ctx, s.Back/2)
		defer stop()
		for one, until := range paused {
			if err := s.giveBack(ctx, one, until); err != nil {
				return fmt.Errorf("your pause of %s is lost: %w. dmc pause %s sets it again", one, err, one)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.forget(ctx, name)
	return nil
}

// forget takes the mark of a machine away that is gone. Another dmc agent add can have made a line for it since its key was forgotten, so that comes
// first once more. When the door does not say that it has done that, the mark stays: it says nothing without the machine, and a new one gets it.
func (s *Site) forget(ctx context.Context, name string) {
	if _, err := s.door(ctx, door.Ask{Want: door.AskRemove, Machine: name}); err == nil {
		s.unmark(name)
	}
}

// unchanged is what [Site.change] says when it has begun nothing. remove says something else: it has closed the machine before that.
const unchanged = "nothing was changed"

// change puts a text in place of a file of the folder, or takes the file away when it is nil, and restarts the controller. The whole
// configuration is read with it before that. When a job has a seat on a machine that it does not have, nothing is begun: with it no controller
// starts. nothing says that in words. When the controller does not come back with it, everything is as before again: back says that in words.
// right looks at the configuration that was read, and good at what the controller says. after comes at the end of the way back; what it could
// not do is said beside the reason. right and after can be nil.
func (s *Site) change(ctx context.Context, name string, text []byte, nothing, back string, right func(*conf.Machines) error, good func(*view.Answer) error, after func(context.Context) error) error {
	next, err := conf.TryMachines(s.Config, name, text)
	if err == nil && right != nil {
		err = right(next)
	}
	if err != nil {
		return fmt.Errorf("%w; %s", err, nothing)
	}
	// A file can be why no controller runs, after a power cut in the middle of a change. It is taken away all the same.
	if err := s.Service.Runs(ctx); err != nil && (text != nil || s.answers(ctx)) {
		return fmt.Errorf("%w; %s", err, nothing)
	}
	if a, err := s.Service.Look(ctx); err == nil { // one that does not answer is no reason to leave it like that
		if job := seated(next, a); job != nil {
			return fmt.Errorf("%s; %s", NoStart(job), nothing)
		}
	}
	before, err := s.read(name)
	if err != nil {
		return err
	}
	if err := s.write(name, text); err != nil {
		// The new file can stand there all the same, and would be used at the next start.
		if again := s.restore(name, before); again != nil {
			return &unsure{fmt.Errorf("%w. And %s cannot be put back: %w. Look at it before the controller restarts", err, s.path(name), again)}
		}
		return fmt.Errorf("%w; %s", err, nothing)
	}
	// From here on it does not end with ctx: a file without the controller that fits it is worse than a late answer.
	ctx = context.WithoutCancel(ctx)
	const what = "the controller did not come back"
	why := s.restart(ctx, good)
	if why == nil {
		return nil
	}
	end := func(err error) error {
		if after != nil {
			if open := after(ctx); open != nil {
				return fmt.Errorf("%w. And %w", err, open)
			}
		}
		return err
	}
	if err := s.restore(name, before); err != nil {
		return &unsure{end(fmt.Errorf("%s: %w. And %s cannot be put back: %w. On its machine see: journalctl --user -u %s", what, why, s.path(name), err, unitName))}
	}
	if again := s.restart(ctx, func(*view.Answer) error { return nil }); again != nil {
		// The first restart can have worked all the same, so the one that runs may be the one with the new file.
		return &unsure{end(fmt.Errorf("%s, and with the files from before it does not answer either: %w. On its machine see: journalctl --user -u %s", what, again, unitName))}
	}
	return end(fmt.Errorf("%s. %s and the controller runs as before. The reason: %w", what, back, why))
}

// giveBack pauses a machine again as its owner had done it. When he has set another pause since, that one counts.
func (s *Site) giveBack(ctx context.Context, name string, until time.Time) error {
	var said error
	for {
		a, err := s.Service.Look(ctx)
		if err != nil {
			err = reason(ctx, said, err)
		} else {
			left := time.Until(until)
			m := machine(a, name)
			switch {
			case m == nil:
				err = errOther
			case m.Paused || !until.IsZero() && left <= 0:
				return nil
			case until.IsZero():
				left = 0
				fallthrough
			default:
				if err = s.Service.Pause(ctx, name, left); err == nil {
					return nil
				}
				err = reason(ctx, said, err)
			}
		}
		said = err
		select {
		case <-ctx.Done():
			return err
		case <-time.After(lookEvery):
		}
	}
}

// lookAgain looks for some seconds: one look can fail while the controller works.
func (s *Site) lookAgain(ctx context.Context) (*view.Answer, error) {
	until := time.Now().Add(s.Back / 4)
	for {
		a, err := s.Service.Look(ctx)
		if err == nil || time.Now().After(until) {
			return a, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(lookEvery):
		}
	}
}

// answers tells whether a controller runs here, whoever has started it.
func (s *Site) answers(ctx context.Context) bool {
	_, err := s.Service.Look(ctx)
	return err == nil
}

// lookEvery is the pause between two questions to a controller that starts.
const lookEvery = 200 * time.Millisecond

// What a controller says that runs, and not as it was meant.
var (
	errOther = errors.New("it runs, but not with this file: does its service name another --config")
	errOlder = errors.New("it runs, but it does not say that the machine is untested, so it would leave it open. Its dmc can be older than this one")
)

// older completes errOlder with how the controller is restarted, or with why it must not be now: job is what [seated] has found. Any other error
// stays as it is.
func older(err error, job *view.Job) error {
	switch {
	case !errors.Is(err, errOlder):
		return err
	case job != nil:
		return fmt.Errorf("%w. Do not restart the controller yet: %s", err, NoStart(job))
	}
	return fmt.Errorf("%w; this restarts it: systemctl --user restart %s", err, unitName)
}

func (s *Site) restart(ctx context.Context, good func(*view.Answer) error) error {
	if err := s.Service.Restart(ctx); err != nil {
		return err
	}
	ctx, stop := context.WithTimeout(ctx, s.Back)
	defer stop()
	var said error
	for {
		a, err := s.Service.Look(ctx)
		if err == nil {
			err = good(a)
		} else {
			err = reason(ctx, said, err)
		}
		said = err
		// One that knows the marks has read them before it answers, so an older one gets no more time: the machine has its runner meanwhile.
		if err == nil || errors.Is(err, errOlder) {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("no right answer within %s: %w", s.Back, err)
		case <-time.After(lookEvery):
		}
	}
}

// reason is the error of a question to the controller. When the end of the time has cut the question off, that says nothing, and it is what the
// one before has given.
func reason(ctx context.Context, said, err error) error {
	if said != nil && ctx.Err() != nil {
		return said
	}
	return err
}

// read returns nil when there is no such file.
func (s *Site) read(name string) ([]byte, error) {
	b, err := os.ReadFile(s.path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if b == nil && err == nil {
		b = []byte{}
	}
	return b, err
}

// write replaces a file, so that after a power cut there is the new one or the one before; nil takes it away. The half-written one has a
// dot in front, so a controller that starts meanwhile does not read it.
func (s *Site) write(name string, text []byte) error {
	path := s.path(name)
	if text == nil {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return settle(s.path(""))
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	mode := fs.FileMode(0o600)
	if i, err := os.Stat(path); err == nil {
		mode = i.Mode().Perm()
	}
	half := s.path(halfName(name))
	f, err := os.OpenFile(half, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(text)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(half, path)
	}
	if err != nil {
		os.Remove(half)
		return err
	}
	return settle(s.path(""))
}

// halfName is that of a file which is still being written.
func halfName(name string) string { return "." + name + ".new" }

// settle brings the names in a folder to the disk. Tests put one that fails in its place.
var settle = func(folder string) error {
	if runtime.GOOS == "windows" { // it has no such step
		return nil
	}
	dir, err := os.Open(folder)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
