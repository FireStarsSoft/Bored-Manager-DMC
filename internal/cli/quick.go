package cli

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// dmc test sends a small job to each runner, on the ways of every other job, and says where it does not get through. This file has the command
// itself; quickseat.go what is done on one runner, quickwork.go what runs in the seat, full.go and fullwork.go what --full does more, and
// quicktext.go what is printed.

// The project and the name of the work of every such job. The seats that a test has left behind are found by them.
const (
	testProject = "dmc"
	quickName   = "test-quick"
	fullName    = "test-full"
)

// quickLimits are how long the parts of a test may take. all is for a runner with everything; then the end of what still runs begins.
type quickLimits struct{ all, seat, way, command, back, look time.Duration }

// Tests have less.
var quickTimes = quickLimits{all: 55 * time.Second, seat: 20 * time.Second, way: 15 * time.Second, command: 15 * time.Second, back: 20 * time.Second, look: 500 * time.Millisecond}

// quickTest is one dmc test.
type quickTest struct {
	a    *view.Answer // the machines as they were at the start
	here string       // the machine where it was typed
	conf *conf.Client // for the ways to another computer
	full bool

	image string            // for the step container; empty: none is known
	hold  map[string]string // the job of a dmc test before that still has a seat, by its machine
	mu    sync.Mutex        // for s: the machines are tested at the same time
	s     streams
}

func (q *quickTest) say(format string, args ...any) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.s.say(format, args...)
}

func testMachines(c command, args []string, s streams) int {
	f := newFlags(c.name)
	quick := f.Bool("quick", false, "the short test, about a minute at most for each runner. It is also what is done without this flag")
	full := f.Bool("full", false, "the short test, and then a longer one with 2 threads and 1 GiB, at most 10 minutes for each runner")
	image := f.String("image", "", "with --full: the `name` of an image with sh for the step container, with its digest, such as busybox@sha256:<digest>. It has to be in the Docker over there: dmc loads none")
	raw := f.Bool("json", false, "print the results for programs, one object on one line")
	names, err := manyWords(f, args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		c.help(f, s.out)
		return codeOK
	case err != nil:
		s.say("%s: %v", c.name, err)
		return codeWrong
	case *quick && *full:
		s.say("test: --quick and --full do not go together")
		return codeWrong
	case given(f, "image") != "" && !*full:
		s.say("test: --image is only for --full")
		return codeWrong
	case given(f, "image") != "" && !imageName.MatchString(*image):
		s.say("test: %q is no name of an image with its digest, such as busybox@sha256:<digest>, which has 64 digits. %s", *image, listImages)
		return codeWrong
	case slices.Contains(names, ""):
		s.say("test: the name of a machine is empty")
		return codeWrong
	case os.Getenv("DMC_JOB") != "":
		s.say("test: this runs inside %s, which has a seat already, and a test needs one of its own. Type it outside of a dmc run", os.Getenv("DMC_JOB"))
		return codeWrong
	}
	d, err := newDesk()
	if err != nil {
		return s.fail(err)
	}
	defer d.close()
	stop := signals()
	q := &quickTest{full: *full, image: cmp.Or(*image, usualImage), here: d.conf.Machine, conf: d.conf, s: s, hold: map[string]string{}}
	if untilSignal(stop, d, func() {
		if q.a, err = d.look(wire.Read{What: "machines"}); err == nil {
			err = q.tidy(d)
		}
	}) != nil {
		s.say("stopped before anything was tested")
		return codeStopped
	}
	if err != nil {
		if passes(err) {
			err = &failure{codeAway, err} // the code of ssh only stands in the sentence
		}
		return s.fail(err)
	}
	d.close() // nobody asks here for the next minute

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	over := make(chan struct{})
	defer close(over)
	go func() {
		for {
			select {
			case _, ok := <-stop:
				if !ok {
					return
				}
				q.say("stopping: the test commands are ended, and the seats given back")
				cancel()
			case <-over:
				return
			}
		}
	}()
	list := q.choose(names)
	q.run(ctx, list)

	code := quickCode(list, len(names) > 0, ctx.Err() != nil)
	if err := printTests(s.out, list, *full, *raw, columns(s.out)); err != nil {
		s.say("%v", err)
		if code != codeStopped && code != codeAway {
			code = codeWrite
		}
	}
	return code
}

// quickCode is the exit code for all of them. What says more about the test itself comes first.
func quickCode(list []*trial, named, stopped bool) int {
	some := func(is func(*trial) bool) bool { return slices.ContainsFunc(list, is) }
	switch {
	case stopped:
		return codeStopped
	case some(func(t *trial) bool { return t.away }):
		return codeAway
	case some(func(t *trial) bool { return t.Result == testFailed }):
		return codeWrite
	case named && some(func(t *trial) bool { return t.never }):
		return codeNever
	case len(list) == 0 || some(func(t *trial) bool { return t.Result != testOK }):
		return codeFull
	}
	return codeOK
}

// manyWords reads flags before, between and behind any number of words.
func manyWords(f *flag.FlagSet, args []string) (words []string, err error) {
	for {
		if err := f.Parse(args); errors.Is(err, flag.ErrHelp) {
			return nil, err
		} else if err != nil {
			return nil, errors.New(wrongFlag(f, err))
		}
		if f.NArg() == 0 {
			return words, nil
		}
		words, args = append(words, f.Arg(0)), f.Args()[1:]
	}
}

// choose makes a trial for each runner that is meant: those on the named machines and on the ones inside these, or without a name all to which
// there is a way from here. A name without a runner gets one too, so that it is not passed over in silence.
func (q *quickTest) choose(names []string) (list []*trial) {
	named := map[string]bool{} // by the real name of the machine
	for _, n := range names {
		if i := slices.IndexFunc(q.a.Machines, func(m view.Machine) bool { return m.Name == n || m.ID == n }); i >= 0 {
			named[q.a.Machines[i].Name] = true
		}
	}
	for i := range q.a.Machines {
		m := &q.a.Machines[i]
		if len(names) > 0 && !within(q.a, m, named) {
			continue
		}
		some := false
		for _, r := range q.a.Runners {
			if r.Machine != m.Name {
				continue
			}
			some = true
			t := &trial{q: q, m: m, outer: outermost(q.a, m.Name), r: r, named: named, Tested: Tested{Machine: m.Name, Runner: r.Name}}
			if t.outer == nil {
				t.outer = m
			}
			t.far = t.outer.Name != computer(q.a, q.here)
			switch {
			case t.far && r.SSH == "" && len(names) == 0:
				q.say("%s is left out: it cannot be reached from %s", r.Name, q.here)
				continue
			case t.far && r.SSH == "":
				t.no("it cannot be reached from " + q.here)
			case r.Exclusive != "" && !slices.ContainsFunc(r.Allow, func(a view.Allow) bool { return a.Project == testProject }):
				t.no(testProject + " is not allowed on " + m.Name + "; ask the owner")
			}
			list = append(list, t)
		}
		if !some && named[m.Name] && !slices.ContainsFunc(q.a.Runners, func(r view.Runner) bool { return within(q.a, machineOf(q.a, r.Machine), map[string]bool{m.Name: true}) }) {
			t := &trial{Tested: Tested{Machine: m.Name}}
			t.no("it has no runner")
			list = append(list, t)
		}
	}
	for i, n := range names {
		if slices.ContainsFunc(q.a.Machines, func(m view.Machine) bool { return m.Name == n || m.ID == n }) || slices.Contains(names[:i], n) {
			continue
		}
		t := &trial{Tested: Tested{Machine: n}}
		why := "there is no such machine; dmc machines lists them"
		if k := slices.IndexFunc(q.a.Runners, func(r view.Runner) bool { return r.Name == n }); k >= 0 {
			why = "that is a runner; its machine is " + q.a.Runners[k].Machine
		}
		t.no(why)
		list = append(list, t)
	}
	return list
}

// within tells whether a machine is one of these, or inside one.
func within(a *view.Answer, m *view.Machine, names map[string]bool) bool {
	for range a.Machines { // a machine inside itself would have no end
		if m == nil {
			return false
		}
		if names[m.Name] {
			return true
		}
		m = machineOf(a, m.Parent)
	}
	return false
}

// run tests the computers at the same time, and the runners on one computer one after the other: they share it.
func (q *quickTest) run(ctx context.Context, list []*trial) {
	on := map[string][]*trial{}
	for _, t := range list {
		if t.Result == "" {
			on[t.outer.Name] = append(on[t.outer.Name], t)
		}
	}
	var all sync.WaitGroup
	for _, some := range on {
		all.Go(func() {
			for _, t := range some {
				t.test(ctx)
			}
		})
	}
	all.Wait()
}

// tidy gives back what a dmc test on this computer has left when it was killed. A seat in which a command still works stays, and its machine is
// busy: the controller takes a command that has just died for one that is there, and another dmc test may really be.
func (q *quickTest) tidy(d *desk) error {
	a, err := d.look(wire.Read{What: "mine", Project: testProject})
	if err != nil {
		return err
	}
	ours := func(j view.Job) bool {
		return (j.Name == quickName || j.Name == fullName) && computer(q.a, j.From) == computer(q.a, q.here)
	}
	for _, j := range a.Running {
		if !ours(j) || j.Phase == view.PhaseClosing {
			continue
		}
		_, err := d.ask(wire.KindRelease, wire.One{ID: j.ID})
		switch {
		case err == nil:
			q.say("%s, which a dmc test had left behind, gives its seat back", j.ID)
		case passes(err):
			return err
		case exitCode(err) != codeGone:
			q.hold[j.Machine] = j.ID
		}
	}
	for _, j := range a.Waiting {
		if !ours(j) || j.Phase != view.PhaseParked {
			continue
		}
		_, err := d.ask(wire.KindCancel, wire.One{ID: j.ID})
		switch {
		case err == nil:
			q.say("%s, which a dmc test had left behind, is out of the queue", j.ID)
		case passes(err):
			return err
		}
	}
	return nil
}

func inSeconds(d time.Duration) string { return fmt.Sprintf("%g s", d.Seconds()) }

// lastLine is the last one of a text that says something.
func lastLine(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
