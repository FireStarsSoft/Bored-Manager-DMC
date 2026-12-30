package cli

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/site"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// A run of dmc agent add asks many things of others, one after the other: a person, the other half, the controller, the door, ssh. Between two
// of them anybody can do anything. TestAnybodyInAnyGap lets each of those who can act do so in each of these gaps, and looks after every step
// whether what dmc promises still holds.

// gaps is a yard where somebody acts.
type gaps struct {
	*yard
	what string // for a message
	n    int    // steps so far
	at   int    // the step before which somebody acts; 0: nobody does
	name string // of that step
	acts func(g *gaps)
	turn chan struct{} // is full while somebody acts, or the test itself looks: that is no step
	line bool          // a new line is wanted for a machine that is well
	stop func()
	due  int // so many looks more, and the computer that this run waits for joins. Guarded by mu
	mine int // the number of the code that it has. Likewise

	fair  map[string]time.Time // a machine may be open for the computer that has joined then
	owner map[string]time.Time // the pauses of the owner, as he has set them last
	usual string               // the ssh with which it was open by right
	named bool                 // somebody has changed the file by hand

	said sync.Mutex // guards bad, and name while it changes
	bad  bool
}

const gapped = "win-2"

var everyGap = flag.Bool("gaps", false, "let everybody act in every gap of dmc agent add, which takes minutes. Without it one of 61 is tried, always the same")

// before is called before each step.
func (g *gaps) before(step string) {
	select {
	case g.turn <- struct{}{}:
	default:
		return
	}
	defer func() { <-g.turn }()
	g.holds("before " + step)
	if g.n++; g.n == g.at {
		g.said.Lock()
		g.name = step
		g.said.Unlock()
		g.acts(g)
		g.holds("after somebody has acted before " + step)
	}
	if g.n > g.at+100 { // nothing goes on, and nobody waits for that for ever
		g.stop()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if step != "to the other half: "+site.Who || g.due == 0 {
		return
	}
	if g.due--; g.due == 0 {
		if g.good == gapped && g.codes == g.mine {
			g.join(gapped)
		} else {
			g.stop() // the line is not good any more, so he gives up
		}
	}
}

// pastes is what a run does with its line: somebody pastes it a little later.
func (g *gaps) pastes(*yard) { g.due, g.mine = 3, g.codes }

// let changes how the yard works from now on.
func (g *gaps) let(change func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	change()
}

func (g *gaps) wrong(format string, args ...any) {
	g.said.Lock()
	defer g.said.Unlock()
	if !g.bad {
		g.bad = true
		g.Errorf("%s, in step %d (%s): %s", g.what, g.at, g.name, fmt.Sprintf(format, args...))
	}
}

// now is the machine as the controller shows it. nil: there is none, or it takes no jobs.
func (g *gaps) now() *view.Machine {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.running == nil {
		return nil
	}
	if !g.running.Sched.TakesJobs(gapped) {
		return nil
	}
	return machineOf(g.shown(), gapped)
}

// holds checks what dmc promises.
func (g *gaps) holds(when string) {
	m, key := g.now(), g.key(gapped)
	g.mu.Lock()
	defer g.mu.Unlock()
	fair, ok := g.fair[gapped]
	if passed, tested := g.passed[gapped]; tested && passed.Equal(key) {
		fair, ok = passed, true
	}
	if m != nil && !m.Untested && (!ok || !fair.Equal(key)) {
		g.wrong("%s: jobs can go to a computer that nobody has tested", when)
	}
	if m != nil && !m.Untested && g.ssh(g.running) != g.usual && g.ssh(g.running) != g.through[gapped] {
		g.wrong("%s: jobs take the way %q, which nobody has tested: it was %q, and tested was %q", when, g.ssh(g.running), g.usual, g.through[gapped])
	}
	if m != nil && !m.Untested && g.good == gapped {
		g.wrong("%s: jobs can go there while a line is good", when)
	}
	if m == nil && g.running != nil && g.running.Tree(gapped) == nil {
		delete(g.owner, gapped) // the next one of this name is a new machine
		delete(g.fair, gapped)
		delete(g.passed, gapped)
	}
}

// ssh is the alias of the machine in a configuration; empty: it has no runner.
func (g *gaps) ssh(m *conf.Machines) string {
	for _, r := range m.Sched.Runners {
		if slices.Contains(m.Tree(gapped), r.Machine) {
			return r.SSH
		}
	}
	return ""
}

// edits is somebody who changes a file by hand: another ssh for the runner, or a first runner. restarts: he restarts the controller too. What he opens
// with that himself is open by right.
func (g *gaps) edits(restarts bool) {
	m, err := conf.LoadMachines(g.site.Config)
	if err != nil || m.Tree(gapped) == nil {
		return
	}
	if g.named = true; g.ssh(m) != "" {
		g.write("machines.d/"+gapped+".toml", regexp.MustCompile(`(?m)^ssh( *)= .*$`).ReplaceAllString(g.file(gapped+".toml"), `ssh$1= "box-2"`))
	} else {
		g.write("machines.d/"+gapped+".toml", g.file(gapped+".toml")+"[runner."+gapped+"]\nnode = \""+gapped+"\"\nlabels = [\"windows\"]\nssh = \"box-2\"\n")
	}
	if restarts {
		g.reads()
	}
}

// reads restarts the controller after a change by hand.
func (g *gaps) reads() {
	if m, err := conf.LoadMachines(g.site.Config); err == nil && len(g.marks()) == 0 {
		g.mu.Lock()
		if g.usual = g.ssh(m); g.usual != "" {
			g.fair[gapped] = time.Time{}
			if d := g.joined[gapped]; d != nil {
				g.fair[gapped] = d.Since
			}
		}
		g.mu.Unlock()
	}
	g.restarts()
}

// Each of these texts says something about the controller, which has to be so at that moment.
var claims = []struct {
	text *regexp.Regexp
	so   func(m *view.Machine) bool
}{
	{regexp.MustCompile(`stays closed|takes no new job from now on|is closed again|in the configuration, closed`), func(m *view.Machine) bool { return m.Untested }},
	{regexp.MustCompile(`is open for jobs`), func(m *view.Machine) bool { return m.Open }},
	{regexp.MustCompile(`stays paused|is paused`), func(m *view.Machine) bool { return m.Paused && !m.Untested }},
}

// restart is what tells him to restart the controller, wherever it stands in a sentence. "The controller restarts" is not: dmc does that itself.
var restart = regexp.MustCompile(`(?i)\brestart\b`)

// told is the screen of a person, who reads each line at once.
type told struct {
	bytes.Buffer
	g *gaps
}

func (w *told) Write(b []byte) (int, error) {
	g := w.g
	if restart.Match(b) && len(g.marks()) == 0 && g.file(gapped+".toml") != "" {
		g.wrong("it says %q, and there is no mark: with that restart a runner can come that nobody has tested", strings.TrimSpace(string(b)))
	}
	for _, c := range claims {
		if !c.text.Match(b) {
			continue
		}
		g.mu.Lock()
		if until := g.owner[gapped]; !until.IsZero() && time.Until(until) < 100*time.Millisecond {
			g.mu.Unlock()
			continue // his pause has just run out, perhaps between the look and this line
		}
		var m *view.Machine
		if g.running != nil {
			m = machineOf(g.shown(), gapped)
		}
		g.mu.Unlock()
		if m == nil || !c.so(m) {
			g.wrong("it says %q, and the machine is %+v", strings.TrimSpace(string(b)), m)
		}
	}
	return w.Buffer.Write(b)
}

// person answers what is asked last.
type person struct {
	g   *gaps
	saw *told
}

func (p *person) Read(b []byte) (int, error) {
	text := p.saw.String() // the answers are not on this screen
	at, says := -1, ""
	for _, c := range []struct {
		asked string
		says  string
	}{
		{"What system", "windows"}, {"What is win-2 for?", "1"}, {"Which SSH key", ""}, {"Which key did", ""}, {"Projects that may", "shop"}, {"Which projects may", "shop"}, {"Which jobs?", "1"}, {"What stays free", ""},
		{"Create it?", "y"}, {"Write it?", "y"}, {"Make a new line", map[bool]string{true: "y", false: "n"}[p.g.line]}, {"Open it again as it was?", "n"}, {"press Enter", ""}, {"Do the rest now", "y"}, {"I have added it myself", "2"},
	} {
		if i := strings.LastIndex(text, c.asked); i > at { // the one that was asked last
			at, says = i, c.says
		}
	}
	if at < 0 {
		p.g.Errorf("nobody knows an answer to %q", text)
		return 0, io.EOF
	}
	question, _, _ := strings.Cut(text[at:], "\n")
	p.g.before("the answer to " + question)
	return copy(b, says+"\n"), nil
}

// types is one run of a command by somebody. stopped is called with what ends it.
func (g *gaps) types(remove bool, stopped func(stop func())) (text string, code int) {
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	if stopped != nil {
		stopped(stop)
	}
	g.mu.Lock()
	g.looked = false
	g.mu.Unlock()
	saw := &told{g: g}
	a, err := newAdding(ctx, streams{&person{g, saw}, io.Discard, saw}, gapped)
	if err != nil {
		g.Fatal(err)
	}
	a.self = "/opt/dmc"
	if remove {
		code = a.removed(ctx, a.remove(ctx))
	} else {
		code = a.end(ctx, a.run(ctx))
	}
	a.close()
	return saw.String(), code
}

// second is a run of somebody else, over connections of his own.
func (g *gaps) second(remove bool, stopped func(stop func())) {
	first := g.asked.opens(false)
	defer func() { g.asked.opens(first) }()
	g.mu.Lock()
	asked, line, code := g.looked, g.line, g.onCode
	g.line = true
	g.mu.Unlock()
	defer g.let(func() { g.looked, g.line, g.onCode = asked, line, code })
	if stopped != nil { // he ends it as soon as he has his line
		stopped(func() {})
	}
	g.types(remove, func(stop func()) {
		g.let(func() {
			if stopped != nil {
				g.onCode = func(*yard) { stop() }
			} else {
				g.onCode = func(y *yard) { y.join(gapped) }
			}
		})
	})
}

// joins is another computer that uses a line, when one is good.
func (g *gaps) joins() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.good == gapped {
		g.join(gapped)
	}
}

func (g *gaps) pauses(until time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.running != nil && g.running.Tree(gapped) != nil {
		g.paused[gapped], g.owner[gapped] = until, until
	}
}

func TestAnybodyInAnyGap(t *testing.T) {
	upToHisLine := func(func()) {}
	actors := []struct {
		name string
		does func(g *gaps)
	}{
		{"dmc resume", func(g *gaps) {
			g.mu.Lock()
			defer g.mu.Unlock()
			delete(g.paused, gapped)
			delete(g.owner, gapped)
		}},
		{"dmc pause", func(g *gaps) { g.pauses(time.Time{}) }},
		{"dmc pause --for 1h", func(g *gaps) { g.pauses(time.Now().Add(time.Hour)) }},
		{"dmc pause that is over at once", func(g *gaps) { g.pauses(time.Now().Add(time.Millisecond)) }},
		{"a second dmc agent add up to its line", func(g *gaps) { g.second(false, upToHisLine) }},
		{"a second dmc agent add up to its line, which another computer uses", func(g *gaps) { g.second(false, upToHisLine); g.joins() }},
		{"a whole second dmc agent add", func(g *gaps) { g.second(false, nil) }},
		{"another computer uses the line", func(g *gaps) { g.joins() }},
		{"dmc agent remove", func(g *gaps) { g.second(true, nil) }},
		{"dmc agent remove that fails", func(g *gaps) {
			g.let(func() { g.refuses = func(m *conf.Machines) bool { return m.Tree(gapped) == nil } })
			g.second(true, nil)
			g.let(func() { g.refuses = nil })
		}},
		{"dmc agent remove that fails after the controller has forgotten the machine", func(g *gaps) {
			g.let(func() { g.slow = func(m *conf.Machines) bool { return m.Tree(gapped) == nil } })
			g.second(true, nil)
			g.let(func() { g.slow = nil })
		}},
		{"the controller restarts", func(g *gaps) { g.restarts() }},
		{"the controller starts without the machine, and then with it", func(g *gaps) {
			g.mu.Lock()
			delete(g.paused, gapped)
			delete(g.owner, gapped)
			g.mu.Unlock()
			g.restarts()
		}},
		{"somebody changes the file by hand", func(g *gaps) { g.edits(false) }},
		{"somebody changes the file by hand and restarts the controller", func(g *gaps) { g.edits(true) }},
		{"the controller does not answer", func(g *gaps) { g.let(func() { g.away = 3 }) }},
		{"the door does not answer the other half", func(g *gaps) {
			g.mu.Lock()
			defer g.mu.Unlock()
			g.deaf = 1
		}},
		{"the restart reports an error", func(g *gaps) {
			g.mu.Lock()
			defer g.mu.Unlock()
			g.broken = 1
		}},
		{"the connection to the other half is cut", func(g *gaps) { g.let(func() { g.cut = "any" }) }},
		{"Ctrl+C", func(g *gaps) { g.stop() }},
		{"nobody uses the line", func(g *gaps) {
			g.mu.Lock()
			defer g.mu.Unlock()
			if g.left, g.onCode = 0, nil; g.due > 0 {
				g.due = 0
				g.stop()
			}
		}},
	}
	starts := []struct {
		name string
		line bool // a new line is wanted
		is   func(g *gaps)
	}{
		{"a new machine", false, func(*gaps) {}},
		{"one that was only measured", false, func(g *gaps) { g.measured(gapped) }},
		{"one that works", false, (*gaps).works},
		{"one that works and gets a new line", true, (*gaps).works},
		{"one that works over ssh", false, func(g *gaps) {
			g.works()
			delete(g.joined, gapped)
			g.fair[gapped] = time.Time{}
			g.overSSH[gapped] = true
		}},
		{"one where only the one inside has a runner", true, func(g *gaps) {
			g.write("machines.d/"+gapped+".toml", onlyInside)
			g.restarts()
			g.mu.Lock()
			g.join(gapped)
			g.fair[gapped] = g.joined[gapped].Since
			g.mu.Unlock()
		}},
		{"one that is not finished", false, func(g *gaps) { g.works(); delete(g.fair, gapped); g.write("machines.d/."+gapped+".add", "{}\n") }},
		{"one that the owner has paused", true, func(g *gaps) { g.works(); g.pauses(time.Time{}) }},
		{"one that the owner has paused for an hour", true, func(g *gaps) { g.works(); g.pauses(time.Now().Add(time.Hour)) }},
	}
	run := func(t *testing.T, what string, line, passes bool, is, acts func(g *gaps), at int) *gaps {
		g := &gaps{yard: newYard(t), what: what, at: at, acts: acts, line: line, stop: func() {}, turn: make(chan struct{}, 1), fair: map[string]time.Time{}, owner: map[string]time.Time{}}
		g.turn <- struct{}{}
		lookPause, sshdPause, openMost, tickMost = time.Millisecond, time.Millisecond, 20*time.Millisecond, 20*time.Millisecond
		g.tick, g.site.Back = 0, 50*time.Millisecond
		g.onCode, g.usual, g.leads["box-2"] = g.pastes, gapped, gapped
		if !passes {
			g.start = func() (string, error) { return "", errors.New("no") }
		}
		is(g)
		g.eachStep(g.before)
		<-g.turn
		text, code := g.types(false, func(stop func()) { g.stop = stop })
		g.turn <- struct{}{} // whoever acts goes on for a while after a run that was stopped, and then the other half does
		<-g.turn
		g.halves.Wait()
		g.turn <- struct{}{}
		g.holds("at the end")
		for name, until := range g.owner {
			if got, ok := g.pausedUntil(name); !ok && (until.IsZero() || time.Until(until) > 0) || ok && got.Sub(until).Abs() > 2*time.Second {
				g.wrong("the pause of the owner until %v is until %v now, or gone: %v", until, got, !ok)
			}
		}
		if m := g.now(); m != nil && m.Paused {
			if _, his := g.owner[gapped]; !his {
				g.wrong("it is paused, and the owner has not done that")
			}
		}
		if m := g.now(); code == codeOK && (m == nil || m.Untested) {
			g.wrong("the exit code is 0, and the machine is %+v", m)
		}
		if g.bad {
			t.Logf("what was said:\n%s", text)
			return g
		}
		// Whatever has happened, the same command once more brings it to its end.
		g.let(func() {
			g.away, g.deaf, g.broken, g.cut, g.left = 0, 0, 0, "", 900
			g.onCode, g.start = func(y *yard) { y.join(gapped) }, func() (string, error) { return "C:", nil }
		})
		if g.named { // as he was told, or by himself
			g.reads()
			g.holds("after the controller has read the files")
		}
		again, code := g.types(false, nil)
		g.holds("after the next run")
		if m := g.now(); code != codeOK || m == nil || !m.Open && !m.Paused || len(g.marks()) > 0 {
			g.wrong("the next dmc agent add ends with %d, and the machine is %+v\n%s\n--- and before that:\n%s", code, m, again, text)
		}
		return g
	}
	n := 0
	for _, s := range starts {
		for _, passes := range []bool{true, false} {
			name := s.name + map[bool]string{true: "", false: ", and the test fails"}[passes]
			t.Run(name, func(t *testing.T) {
				var steps int
				t.Run("nobody", func(t *testing.T) { steps = run(t, name, s.line, passes, s.is, nil, 0).n })
				if steps < 15 || steps > 60 {
					t.Fatalf("%d steps: they are no longer counted as they should be", steps)
				}
				for _, a := range actors {
					t.Run(a.name, func(t *testing.T) {
						for at := 1; at <= steps && !t.Failed(); at++ {
							if n++; !*everyGap && n%61 != 0 {
								continue
							}
							t.Run(fmt.Sprint(at), func(t *testing.T) { run(t, name+": "+a.name, s.line, passes, s.is, a.does, at) })
						}
					})
				}
			})
		}
	}
}

// works is a machine that has passed its test before.
func (g *gaps) works() {
	p := conf.Propose(gapped, view.KindWindows)
	p.ID, p.Jobs, p.Projects = "m5", true, []string{"shop"}
	if a := g.site.Answer(context.Background(), site.Ask{Want: site.Put, Machine: gapped, New: true, Plan: &p}); !a.OK {
		g.Fatal(a.Why)
	}
	g.mu.Lock()
	g.join(gapped)
	g.fair[gapped] = g.joined[gapped].Since
	g.mu.Unlock()
	k := g.site.Answer(context.Background(), site.Ask{Want: site.Agree, Machine: gapped}).Look
	if a := g.site.Answer(context.Background(), site.Ask{Want: site.Open, Machine: gapped, Tested: true, Since: g.key(gapped), Ways: k.Ways}); !a.OK {
		g.Fatal(a.Why)
	}
}

func (g *gaps) restarts() {
	first := g.asked.opens(false)
	g.Restart(context.Background())
	g.asked.opens(first)
}
