package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/read"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/run"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// seatWithin is how long a command that wants a seat tries for its first connection.
const seatWithin = time.Minute

// request is what the flags of dmc run and dmc lease say.
type request struct {
	wire.Submit
	ticket, lease string
	most          time.Duration // --wait; below 0: no end
	there         bool
	drive         string // these two only with there
	disk          int64
}

// submitNames are the flags about a new job, in the order in which people write them.
var submitNames = []string{"project", "name", "desc", "cpus", "mem", "size", "runner", "need", "important", "reason", "container", "compose-project"}

func (r *request) flags(f *flag.FlagSet) {
	r.most = -1
	f.StringVar(&r.Project, "project", "", "the `name` of the project: small letters, digits and -, at most 16")
	f.StringVar(&r.Name, "name", "", "the `name` of the work, the same each time: small letters, digits, . _ and -, at most 24")
	f.StringVar(&r.Description, "desc", "", "what the job does, one `line` of at most 200 characters for people; no secrets")
	f.Func("cpus", "the most `threads` it will need: 8 or 1.5", func(text string) (err error) {
		r.Asked.CPU, err = readCPUs(text)
		return err
	})
	f.Func("mem", "the most `memory` it will need: 6g (GiB) or 1536m (MiB)", func(text string) (err error) {
		r.Asked.Mem, err = readMem(text)
		return err
	})
	f.StringVar(&r.Size, "size", "", "in place of --cpus and --mem, a `size`: s is 2 threads and 2 GiB, m 8 and 6, l 12 and 12; auto goes by earlier runs")
	f.StringVar(&r.Runner, "runner", "", "only this runner, by `name`; here: the one on the machine where this is typed; auto or nothing: any that suits")
	list(f, "need", "`labels` that the runner must have, with commas: windows, docker, kvm; linux is added when neither linux nor windows nor a runner is named", &r.Need)
	f.BoolVar(&r.Important, "important", false, "queue it as if it had come 60 minutes earlier; needs --reason")
	f.StringVar(&r.Reason, "reason", "", "why it is important, one `line`")
	list(f, "container", "fixed `name` of a container of the work, when it does not carry the label", &r.Containers)
	f.StringVar(&r.Compose, "compose-project", "", "fixed `name` of its compose project, when it is not $DMC_PREFIX")
	waiting(f, &r.most)
	for _, name := range []string{"mem-soft", "mem-min", "cpus-min"} {
		f.Func(name, notYet, func(string) error { return errors.New(notYet) })
	}
}

func waiting(f *flag.FlagSet, most *time.Duration) {
	lasting(f, "wait", "wait at most this `time` for the seat, such as 9m; 0: answer at once; not given: no end", 0, most)
}

// check finds what is missing. Whether the values are right is for the controller to say.
func (r *request) check(f *flag.FlagSet) error {
	if r.Runner == "auto" {
		r.Runner = ""
	}
	var missing []string
	for _, n := range [][2]string{{"--project", r.Project}, {"--name", r.Name}, {"--desc", r.Description}} {
		if strings.TrimSpace(n[1]) == "" {
			missing = append(missing, n[0])
		}
	}
	switch {
	case r.Size != "" && r.Asked != view.Amount{}:
		return errors.New("give --size, or --cpus and --mem, not both")
	case r.Size != "":
	case r.Asked == view.Amount{}:
		missing = append(missing, "--cpus and --mem (or --size)")
	case r.Asked.CPU == 0:
		missing = append(missing, "--cpus")
	case r.Asked.Mem == 0:
		missing = append(missing, "--mem")
	}
	if r.Important && strings.TrimSpace(r.Reason) == "" {
		missing = append(missing, "--reason, which --important needs")
	}
	switch {
	case missing != nil:
		return fmt.Errorf("missing: %s. dmc %s --help shows an example of each", strings.Join(missing, ", "), f.Name())
	case r.Reason != "" && !r.Important:
		return errors.New("--reason goes with --important")
	}
	return nil
}

// runJob is dmc run. Whatever ends it before the work gives the last line too, so that a script finds it always.
func runJob(c command, args []string, s streams) int {
	refuse := func(err error) int { return run.Refuse(s.out, s.errs, err) }
	f := newFlags(c.name)
	var r request
	r.flags(f)
	f.StringVar(&r.ticket, "ticket", "", "go on with the job with this `id`, which waits or is parked, and run the command")
	f.StringVar(&r.lease, "lease", "", "run the command as one more step in the seat with this `id`")

	f.BoolVar(&r.there, "there", false, "run the command on the machine of the seat, over ssh; it goes on there when the line breaks. Needs --runner")
	r.drives(f)

	var work []string // everything behind the first --
	behind := slices.Index(args, "--")
	if behind >= 0 {
		args, work = args[:behind], args[behind+1:]
	}
	_, err := c.read(f, args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		c.help(f, s.out)
		return codeOK
	case errors.Is(err, errTooMany) && behind < 0:
		return refuse(fmt.Errorf("run: put the command behind --, as in dmc run ... -- %s", strings.Join(f.Args(), " ")))
	case err != nil:
		return refuse(err)
	}
	old := given(f, "ticket", "lease")
	switch {
	case given(f, "ticket") != "" && given(f, "lease") != "":
		return refuse(errors.New("run: --ticket and --lease do not go together"))
	case old != "" && r.ticket+r.lease == "":
		return refuse(fmt.Errorf("run: --%s needs the ID of a job", old))
	case old != "" && given(f, submitNames...) != "":
		return refuse(fmt.Errorf("run: --%s does not go with --%s: the job has it already", given(f, submitNames...), old))
	case old == "":
		if err := r.check(f); err != nil {
			return refuse(fmt.Errorf("run: %w", err))
		}
	}
	if r.there && old == "" && r.Runner == "" && os.Getenv("DMC_JOB") == "" { // in a seat the runner is known
		return refuse(errors.New("run: --there needs --runner: name the runner on the machine for which the command is written"))
	}
	if where := given(f, "drive", "disk"); where != "" && !r.there {
		return refuse(fmt.Errorf("run: --%s goes with --there: only then dmc knows on which drive the command works", where))
	}
	child, err := newChild(r, work)
	if err != nil {
		return refuse(err)
	}
	return seat(s, r, child, refuse)
}

func newChild(r request, work []string) (run.Child, error) {
	if !r.there {
		return run.NewChild(work)
	}
	t, err := run.NewThere(work)
	if err != nil {
		return nil, err
	}
	t.Drive, t.Disk = r.drive, r.disk
	return t, nil
}

func lease(c command, args []string, s streams) int {
	f := newFlags(c.name)
	var r request
	r.flags(f)
	if _, code, ok := c.parse(f, args, s); !ok {
		return code
	}
	if err := r.check(f); err != nil {
		s.say("lease: %v", err)
		return codeWrong
	}
	return seat(s, r, nil, s.fail)
}

func wait(c command, args []string, s streams) int {
	f := newFlags(c.name)
	r := request{most: -1}
	waiting(f, &r.most)
	id, code, ok := c.parse(f, args, s)
	if !ok {
		return code
	}
	r.ticket = id
	return seat(s, r, nil, s.fail)
}

// seat connects and leaves the rest to package run. refuse ends the command when it does not come so far.
func seat(s streams, r request, child run.Child, refuse func(error) int) int {
	d, err := newDesk()
	if err != nil {
		return refuse(err)
	}
	d.who, d.within = rand.Text(), seatWithin
	defer d.close()
	stop := signals() // before the first question: a signal that ends the program would leave out the last line
	if r.Runner == "here" {
		if r.Runner, err = hereUntil(stop, d); passes(err) {
			err = &failure{codeAway, err} // as package run says it: the code of ssh only stands in the sentence
		}
		if err != nil {
			return refuse(err)
		}
	}
	t, there := child.(*run.There)
	out := d.outward(s, there)
	if there {
		if err := thereUntil(stop, d, r, t, out.to); err != nil {
			if passes(err) {
				err = &failure{codeAway, err}
			}
			return refuse(err)
		}
	}
	o := run.Options{Link: d.link(), Submit: r.Submit, Ticket: r.ticket, Lease: r.lease, Child: child, Most: r.most, Stop: stop, Out: s.out, Err: s.errs}
	if child != nil && d.conf.Command.Controller != "local" { // the computer of the controller has no way to another one
		o.From, o.Gauge = d.conf.Machine, out.before
	}
	return run.Run(context.Background(), o)
}

// signals is run.Signals. Tests put another one in its place.
var signals = run.Signals

// hereUntil is here, until a signal comes.
func hereUntil(stop <-chan os.Signal, d *desk) (name string, err error) {
	if !untilStopped(stop, d, func() { name, err = here(d, read.InWSL()) }) {
		return "", &failure{codeAway, errors.New("stopped before the controller had said which runner is here")}
	}
	return name, err
}

// untilStopped lets f ask the controller. false: a signal has come before the answer.
func untilStopped(stop <-chan os.Signal, d *desk, f func()) bool {
	return untilSignal(stop, d, f) == nil
}

// untilSignal is untilStopped for one who wants to know which signal it was.
func untilSignal(stop <-chan os.Signal, d *desk, f func()) os.Signal {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.stopped = ctx
	done := make(chan struct{})
	go func() { f(); close(done) }()
	select {
	case <-done:
		return nil
	case sig := <-stop:
		cancel()
		<-done
		return sig
	}
}

// here finds the runner on the machine where the command is typed. In WSL that is the one of the virtual machine, also when the
// configuration names the Windows around it.
func here(d *desk, inWSL bool) (string, error) {
	a, err := d.look(wire.Read{What: "machines"})
	if err != nil {
		return "", err
	}
	at := d.conf.Machine
	i := slices.IndexFunc(a.Machines, func(m view.Machine) bool { return m.Name == at })
	if i < 0 {
		return "", &failure{codeNever, fmt.Errorf("--runner here: the controller knows no machine %q; correct machine in client.toml", at)}
	}
	if inWSL && a.Machines[i].Kind == view.KindWindows {
		for _, m := range a.Machines {
			if m.Parent == at && m.Kind == view.KindWSL {
				at = m.Name
			}
		}
	}
	var names []string
	for _, r := range a.Runners {
		if r.Machine == at {
			names = append(names, r.Name)
		}
	}
	switch len(names) {
	case 0:
		return "", &failure{codeNever, fmt.Errorf("--runner here: there is no runner on %s; dmc machines lists them", at)}
	case 1:
		return names[0], nil
	}
	return "", &failure{codeWrong, fmt.Errorf("--runner here: there is more than one runner on %s: name one of %s", at, strings.Join(names, ", "))}
}
