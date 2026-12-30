package site

import (
	"context"
	"fmt"
	"slices"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// What stands in the files and what the running controller has can differ for as long as nobody restarts it: somebody has changed a file by hand.
// The controller decides where jobs go now, and the files decide it after the next start. So nothing here calls a machine open, takes a mark away or
// names the way to it from one of the two alone.

// Tree returns a machine and those inside it, as the running controller has them; nil: it does not know the machine.
func Tree(a *view.Answer, name string) []string {
	if machine(a, name) == nil {
		return nil
	}
	tree := []string{name}
	for range a.Machines { // whatever their order is
		for _, m := range a.Machines {
			if slices.Contains(tree, m.Parent) && !slices.Contains(tree, m.Name) {
				tree = append(tree, m.Name)
			}
		}
	}
	return tree
}

// Ways names each runner of a machine and of those inside it, as the running controller has them, with the alias that jobs take. Without one no
// job goes there, and the controller shows no mark. Two lists that are the same mean that jobs take the same ways.
func Ways(a *view.Answer, name string) (ways []string) {
	tree := Tree(a, name)
	for _, r := range a.Runners {
		if slices.Contains(tree, r.Machine) {
			ways = append(ways, way(r.Name, r.Machine, r.SSH))
		}
	}
	slices.Sort(ways)
	return ways
}

// Goes tells whether the ssh of a runner leads there from another computer.
func Goes(ssh string) bool { return ssh != "" && ssh != "local" }

// Afar tells whether a job can come to a machine, or to one inside it, from another computer: the ssh of a runner there leads to it. Else jobs run there
// only when they are typed there, and there is no way that somebody could test.
func Afar(a *view.Answer, name string) bool {
	tree := Tree(a, name)
	return slices.ContainsFunc(a.Runners, func(r view.Runner) bool { return Goes(r.SSH) && slices.Contains(tree, r.Machine) })
}

func way(runner, machine, ssh string) string {
	return fmt.Sprintf("%s on %s through %s", runner, machine, ssh)
}

// waysOf returns those that the controller has after a restart with these files.
func waysOf(m *conf.Machines, name string) (ways []string) {
	tree := m.Tree(name)
	for _, r := range m.Sched.Runners {
		if slices.Contains(tree, r.Machine) {
			ways = append(ways, way(r.Name, r.Machine, r.SSH))
		}
	}
	slices.Sort(ways)
	return ways
}

// seated returns the first job with a seat on a machine that these files do not have; nil: there is none. With one the controller refuses to start,
// and then none runs at all, see sched.Restore. Running holds every seat, also one where nothing has begun yet or whose command is gone.
func seated(m *conf.Machines, a *view.Answer) *view.Job {
	if i := slices.IndexFunc(a.Running, func(j view.Job) bool { return m.Tree(j.Machine) == nil }); i >= 0 {
		return &a.Running[i]
	}
	return nil
}

// NoStart says why the controller must not restart now: the job has a seat on a machine that the files do not have.
func NoStart(j *view.Job) string {
	return fmt.Sprintf("%s has a seat on %s, which the files do not have, and without it the controller does not start. Put %s back into the files, or wait until %s is over (dmc drop %[1]s removes one that is stuck)", j.ID, j.Machine, j.Machine, j.ID)
}

// thenRestart ends a sentence that tells somebody what to change in the files by hand. a is what the controller says; nil: nobody knows of a job.
func thenRestart(m *conf.Machines, a *view.Answer) string {
	if a != nil {
		if job := seated(m, a); job != nil {
			return ". Do not restart the controller yet: " + NoStart(job)
		}
	}
	return ", and restart the controller: systemctl --user restart " + unitName
}

// differs says how the running controller has a machine in another way than its files; empty: it does not. Only that counts from which something
// about the machine is said or done here: the tree, the runners, their ssh and their labels.
func differs(m *conf.Machines, a *view.Answer, name string) string {
	files, has := m.Tree(name), Tree(a, name)
	for _, one := range files {
		if !slices.Contains(has, one) {
			return fmt.Sprintf("it does not have %s of %s yet", one, file(m.Homes, one))
		}
	}
	for _, one := range has {
		if !slices.Contains(files, one) {
			return fmt.Sprintf("it still has %s, and the files do not", one)
		}
	}
	var known []string
	for _, r := range m.Sched.Runners {
		if !slices.Contains(files, r.Machine) {
			continue
		}
		known = append(known, r.Name)
		in := file(m.Files, r.Name)
		i := slices.IndexFunc(a.Runners, func(v view.Runner) bool { return v.Name == r.Name })
		if i < 0 {
			return fmt.Sprintf("it does not have the runner %s of %s yet", r.Name, in)
		}
		switch v := a.Runners[i]; {
		case v.Machine != r.Machine:
			return fmt.Sprintf("it still has the runner %s on %s, and %s says %s", r.Name, v.Machine, in, r.Machine)
		case v.SSH != r.SSH:
			return fmt.Sprintf("it still has ssh = %q for the runner %s, and %s says %q", v.SSH, r.Name, in, r.SSH)
		case !slices.Equal(v.Labels, r.Labels):
			return fmt.Sprintf("it still has the labels %q for the runner %s, and %s says %q", v.Labels, r.Name, in, r.Labels)
		}
	}
	for _, r := range a.Runners {
		if slices.Contains(has, r.Machine) && !slices.Contains(known, r.Name) {
			return fmt.Sprintf("it still has the runner %s on %s, and the files do not", r.Name, r.Machine)
		}
	}
	return ""
}

// agree returns the files and the answer of the running controller when both say the same of a machine. When they do not, it is closed before
// somebody is told to restart the controller: with that restart a runner can come that nobody has tested. Not when jobs take the same ways after it.
func (s *Site) agree(ctx context.Context, name string) (*conf.Machines, *view.Answer, error) {
	m, err := conf.LoadMachines(s.Config)
	if err != nil {
		return nil, nil, err
	}
	if m.Tree(name) == nil {
		return nil, nil, meanwhile(name + " is not there any more")
	}
	a, err := s.lookAgain(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("the controller does not say what it has of %s: %w", name, err)
	}
	how := differs(m, a, name)
	if how == "" {
		return m, a, nil
	}
	how = fmt.Sprintf("the running controller has %s in another way than its files: %s", name, how)
	job, shut := seated(m, a), ""
	if !slices.Equal(waysOf(m, name), Ways(a, name)) {
		if _, err := s.close(ctx, m, a, name); err != nil {
			return nil, nil, &unsure{fmt.Errorf("%s. And %w. Do not restart the controller before that", how, err)}
		}
		shut = fmt.Sprintf(" %s takes no new job until dmc agent add opens it.", name)
		if machine(a, name) != nil {
			err = s.closed(ctx, name)
			if now, silent := s.Service.Look(ctx); silent == nil { // a is from before the wait
				job = seated(m, now)
			}
		}
	}
	switch {
	case err != nil && job != nil:
		return nil, nil, &unsure{fmt.Errorf("%s. And %w. Do not restart the controller yet: %s", how, err, NoStart(job))}
	case err != nil:
		return nil, nil, &unsure{fmt.Errorf("%s. And %w", how, older(err, nil))}
	case job != nil:
		return nil, nil, &unsure{fmt.Errorf("%s.%s Do not restart the controller yet: %s. Then type dmc agent add %s again", how, shut, NoStart(job), name)}
	}
	return nil, nil, &unsure{fmt.Errorf("%s.%s Restart the controller on its machine: systemctl --user restart %s. Then type dmc agent add %s again", how, shut, unitName, name)}
}
