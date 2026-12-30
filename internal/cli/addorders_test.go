package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/door"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/site"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// Here one machine goes through every order of what can happen to it: runs of dmc agent add and remove with every sort of answer, a line that somebody
// uses or nobody does, an agent that comes and goes, a file that somebody changes, and a controller that restarts. Every step begins in a state that an
// order before it has led to, so this covers any number of runs, for as long as a new state appears.
//
// What is right is told from outside: from what the owner has read and answered, from who is at the door, and from what the controller shows. Nothing
// here asks what a mark means. Two things have to hold.
//
//   - No machine is open for a computer that has joined with a line without the owner having heard of it. The run that has printed that line has said that
//     it joined; or he has answered yes to a question that names it; or a test has passed for it in a run that has named it.
//   - Whatever has happened, he gets the machine open again. When it was open, the agent is there and nobody has joined since, he needs no new line.

const ordersNode = "[node.pc]\nid = \"m1\"\nkind = \"windows\"\nreserve = { cpu = 2, ram = 10, commit = 10 }\n"
const ordersInner = "[node.\"pc/wsl\"]\nid = \"m2\"\nkind = \"wsl-vm\"\nparent = \"pc\"\nreserve = { cpu = 2, ram = 2 }\n[runner.pc-wsl]\nnode = \"pc/wsl\"\nlabels = [\"linux\"]\n"
const ordersOwn = "[runner.pc]\nnode = \"pc\"\nlabels = [\"windows\"]\n"

// ordersFiles are what can stand in the file of the machine.
var ordersFiles = map[string]string{
	"gone":  "",
	"none":  ordersNode, // it is only measured
	"typed": ordersNode + ordersOwn,
	"ssh":   ordersNode + ordersOwn + "ssh = \"pc\"\n",
	"mixed": ordersNode + ordersInner + "ssh = \"pc-wsl\"\n" + ordersOwn,
	"local": ordersNode + ordersOwn + "ssh = \"local\"\n",
}

// fileOf is the name of a file that says the same. dmc writes it in another form.
func fileOf(text string) string {
	for name, one := range ordersFiles {
		if one == text {
			return name
		}
	}
	switch {
	case !strings.Contains(text, "[runner."):
		return "none"
	case strings.Contains(text, "ssh"):
		return "ssh"
	}
	return "typed"
}

// instant is all that counts for what can come next.
type instant struct {
	file, run string // names of ordersFiles: what stands there now, and what the controller has read
	mark      string // the text; empty: there is none
	same      bool   // the time in it is that of the computer at the door
	door      string // empty; "his": the owner knows of that computer; "new": he does not
	reports   bool
	line      bool   // one is good
	was       string // the file with which it was open for the computer that is still there, and nobody else has joined since
	over      bool   // another agent of it comes over ssh, all the time
}

func (s instant) String() string {
	return fmt.Sprintf("file %s, controller %s, mark %q (same %v), at the door %q reports %v, line %v, was open as %q, over ssh %v", s.file, s.run, s.mark, s.same, s.door, s.reports, s.line, s.was, s.over)
}

// manner is how the owner answers, and what happens after the line is there.
type manner struct {
	name             string
	well, line, that bool
	jobs             bool   // what a measured machine is for
	then             string // connected, silent: somebody joins like that; late: the line runs out; stop: Ctrl+C
	remove, seat     bool
	old              bool     // a dmc from before says open, and leaves out what it does not know: that nobody was told, or anything at all
	more             bool     // it leads to no state that the others do not lead to in some more steps
	asks             []string // it differs from the first one only when that one meets one of these; nil: always
}

var manners = []manner{
	{name: "no to all", then: "stop"},
	{name: "open it as it was", well: true, then: "stop", asks: []string{"as it was?"}},
	{name: "yes, that is pc", that: true, then: "stop", asks: []string{"Is that computer"}},
	{name: "a line, and Ctrl+C", line: true, then: "stop", asks: []string{"Make a new line"}},
	{name: "a line, and he sees who joins", line: true, then: "connected", asks: []string{"Make a new line", "Waiting for"}},
	{name: "a line, and nobody uses it", line: true, then: "late", asks: []string{"Make a new line", "Waiting for"}},
	{name: "a line, and who joins never reports", line: true, then: "silent", asks: []string{"Make a new line", "Waiting for"}, more: true},
	{name: "it shall take jobs, a line, and Ctrl+C", line: true, jobs: true, then: "stop", asks: []string{"What is pc for?"}},
	{name: "an older dmc says open", old: true},
	{name: "remove, while a job has a seat", remove: true, seat: true},
	{name: "remove", remove: true},
}

// typing is one run with what was said in it. It is the terminal too.
type typing struct {
	o     *orders
	how   manner
	stop  func()
	lined bool // the line was there, and what comes then has happened
	steps int
	at    int // what was read before the last answer
	text  strings.Builder
	taken []string // the computers for which he has said yes
}

type orders struct {
	*yard
	omu    sync.Mutex // guards all below, before mu of yard
	runs   []*typing
	open   []*typing         // those that are not over, the one that is at work last
	of     map[int]*typing   // the run that has printed the line with this number
	by     map[string]int    // the number of the line with which a computer has joined
	at     map[string]string // the same as in instant.door, for the one that was there at the beginning
	guests int
	wrong  string
	before string // the event comes before this step
	skip   int    // but not before the first ones of these
	event  func() string
	did    string
}

func (t *typing) Write(b []byte) (int, error) {
	t.o.omu.Lock()
	defer t.o.omu.Unlock()
	return t.text.Write(b)
}

func (t *typing) Read(b []byte) (int, error) {
	t.o.omu.Lock()
	defer t.o.omu.Unlock()
	all := t.text.String()
	part := all[t.at:]
	no := map[bool]string{true: "y", false: "n"}
	answer := "1"
	switch last := part[strings.LastIndex(part, "\n")+1:]; {
	case strings.Contains(last, "as it was?"):
		answer = no[t.how.well]
	case strings.Contains(last, "Make a new line"):
		answer = no[t.how.line]
	case strings.Contains(last, "Is that computer"):
		if answer = no[t.how.that]; t.how.that {
			name, place := "", -1
			for one := range t.o.by {
				if i := strings.LastIndex(all, one); i > place {
					name, place = one, i
				}
			}
			t.taken = append(t.taken, name)
		}
	case strings.Contains(last, "[y/N]"):
		answer = "y"
	case strings.Contains(part, "What is pc for?") && !t.how.jobs:
		answer = "2"
	case strings.Contains(last, "Projects"):
		answer = "shop"
	}
	t.text.WriteString("<" + answer + ">\n")
	t.at = t.text.Len()
	return copy(b, answer+"\n"), nil
}

// knows tells whether the owner knows of the computer that has joined with this name.
func (o *orders) knows(name string, since time.Time) bool {
	if o.at[name] == "his" {
		return true
	}
	for _, t := range o.runs {
		text := t.text.String()
		for line := range strings.Lines(text) {
			if o.of[o.by[name]] == t && strings.Contains(line, "Joined") && strings.Contains(line, name) {
				return true
			}
		}
		if slices.Contains(t.taken, name) || strings.Contains(text, name) && o.passed["pc"].Equal(since) {
			return true
		}
	}
	return false
}

// look finds a machine that is open for somebody of whom the owner does not know. The caller holds both locks.
func (o *orders) look(when string) {
	d := o.joined["pc"]
	if o.running == nil || o.wrong != "" || !o.running.Sched.TakesJobs("pc") || d == nil || o.knows(d.User, d.Since) {
		return
	}
	if m := machineOf(o.shown(), "pc"); m != nil && !m.Untested {
		o.wrong = fmt.Sprintf("open for %s, of whom the owner does not know, %s", d.User, when)
	}
}

// uses is somebody who joins with the line that is good. The caller holds both locks.
func (o *orders) uses(reports bool) string {
	if o.good != "pc" {
		return ""
	}
	o.guests++
	name := fmt.Sprintf("guest-%05d", o.guests)
	o.by[name] = o.codes
	o.user = name
	o.join("pc")
	if o.joined["pc"].Stands = false; !reports {
		o.joined["pc"].Reports = 0
	}
	return fmt.Sprintf("%s joins, reports %v", name, reports)
}

// comes is each step of everything that is asked of something here.
func (o *orders) comes(what string) {
	o.omu.Lock()
	o.mu.Lock()
	o.look("before " + what)
	var t *typing
	if len(o.open) > 0 {
		t = o.open[len(o.open)-1]
	}
	event := o.event
	if what != o.before {
		event = nil
	} else if event != nil && o.skip > 0 {
		o.skip--
		event = nil
	}
	if t != nil {
		if t.steps++; t.steps > 250 || t.lined && t.how.then == "silent" && t.steps > 60 {
			t.stop() // it waits for something that does not come
		}
		if what == "to the door: "+door.AskCode {
			o.of[o.codes+1] = t
		}
		if what == "to the other half: "+site.Who && o.of[o.codes] == t && !t.lined && event == nil {
			t.lined = true
			switch t.how.then {
			case "stop":
				t.stop()
			case "connected", "silent":
				o.uses(t.how.then == "connected")
			}
		}
	}
	if event != nil {
		o.event = nil
	}
	o.mu.Unlock()
	o.omu.Unlock()
	if event == nil {
		return
	}
	did := event() // it can be a whole run of a second terminal
	o.omu.Lock()
	defer o.omu.Unlock()
	if o.did = did + " before " + what; did == "" {
		o.did, o.event = "", event // it could not happen yet
	}
}

// begin brings everything into this state.
func (o *orders) begin(s instant) {
	for _, name := range []string{".pc.add", "pc.toml", ".last-id"} {
		os.RemoveAll(filepath.Join(o.dir, "machines.d", name))
	}
	put := func(name string) {
		if ordersFiles[name] == "" {
			os.Remove(filepath.Join(o.dir, "machines.d", "pc.toml"))
			return
		}
		o.write("machines.d/pc.toml", ordersFiles[name])
	}
	put(s.run)
	m, err := conf.LoadMachines(o.site.Config)
	if err != nil {
		o.Fatal(err)
	}
	put(s.file)
	since := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if s.mark != "" {
		before := since.Add(-time.Hour)
		if s.same {
			before = since
		}
		o.write("machines.d/.pc.add", strings.ReplaceAll(s.mark, "SINCE", before.Format(time.RFC3339Nano)))
	}
	o.omu.Lock()
	defer o.omu.Unlock()
	o.mu.Lock()
	defer o.mu.Unlock()
	o.running, o.closedT, o.asked.open = m, time.Time{}, false
	o.events, o.jobs, o.good, o.codes, o.left = nil, nil, "", 0, 900
	clear(o.joined)
	clear(o.passed)
	clear(o.read)
	o.overSSH["pc"], o.read["pc"] = s.over, s.over
	o.runs, o.open, o.of, o.by, o.at = nil, nil, map[int]*typing{}, map[string]int{}, map[string]string{}
	o.wrong, o.did, o.event = "", "", nil
	if s.line {
		o.good = "pc"
	}
	if s.door != "" {
		name := fmt.Sprintf("guest-%05d", o.guests)
		o.guests++
		o.joined["pc"] = &door.Machine{Machine: "pc", Since: since, User: name}
		o.at[name], o.by[name] = s.door, -1
		if s.reports {
			o.joined["pc"].Reports = 1
		}
	}
}

// end is the state of now. before is the one in which it began.
func (o *orders) end(before instant) instant {
	text, _ := os.ReadFile(filepath.Join(o.dir, "machines.d", "pc.toml"))
	mark, err := os.ReadFile(filepath.Join(o.dir, "machines.d", ".pc.add"))
	o.omu.Lock()
	defer o.omu.Unlock()
	o.mu.Lock()
	defer o.mu.Unlock()
	o.look("at the end")
	s := instant{file: "gone", run: before.run, line: o.good == "pc", over: before.over, was: before.was}
	if len(text) > 0 {
		s.file = fileOf(string(text))
	}
	d := o.joined["pc"]
	if d != nil {
		if s.door, s.reports = "new", d.Reports > 0; o.knows(d.User, d.Since) {
			s.door = "his"
		}
	}
	if err == nil {
		var n map[string]any
		if json.Unmarshal(mark, &n) != nil {
			n = map[string]any{}
		}
		if text, ok := n["since"].(string); ok {
			at, _ := time.Parse(time.RFC3339Nano, text)
			s.same, n["since"] = d != nil && at.Equal(d.Since), "SINCE"
		}
		delete(n, "line") // no other run waits any more
		b, _ := json.Marshal(n)
		s.mark = string(b)
	}
	if d == nil || o.at[d.User] == "" { // another one, or none
		s.was = ""
	}
	return s
}

// settle writes down with which file it is open for a computer that he knows.
func (s instant) settle() instant {
	if s.mark == "" && s.file == s.run && s.door == "his" && s.reports && s.run != "none" && s.run != "gone" {
		s.was = s.run
	}
	return s
}

// types is one run of the command.
func (o *orders) types(how manner) *typing {
	ctx, stop := context.WithCancel(o.Context())
	defer stop()
	t := &typing{o: o, how: how, stop: stop}
	o.omu.Lock()
	o.mu.Lock()
	o.runs, o.open = append(o.runs, t), append(o.open, t)
	inner := len(o.open) > 1
	open := o.asked.open
	o.asked.open, o.looked, o.left = false, false, 900
	if how.then == "late" {
		o.left = 0
	}
	if how.seat {
		o.jobs = []view.Job{{ID: "j1", Machine: "pc", Project: "shop"}}
	}
	o.mu.Unlock()
	o.omu.Unlock()
	if how.old {
		q := site.Ask{Want: site.Open, Machine: "pc"}
		o.site.Answer(ctx, q)
		if d := o.site.Answer(ctx, site.Ask{Want: site.Who, Machine: "pc"}).Door; d != nil {
			q.Typed, q.Since = true, d.Since
			o.site.Answer(ctx, q)
		}
	} else {
		a, err := newAdding(ctx, streams{t, io.Discard, t}, "pc")
		if err != nil {
			o.Fatal(err)
		}
		a.self = filepath.Join(o.home, ".local", "bin", "dmc.exe")
		if how.remove {
			a.removed(ctx, a.remove(ctx))
		} else {
			a.end(ctx, a.run(ctx))
		}
		a.close()
	}
	if !inner {
		o.halves.Wait()
	}
	o.omu.Lock()
	o.mu.Lock()
	o.jobs, o.asked.open = nil, open && inner
	o.open = slices.DeleteFunc(o.open, func(one *typing) bool { return one == t })
	o.mu.Unlock()
	o.omu.Unlock()
	return t
}

func (o *orders) restarted() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Contains(o.events, "restart")
}

func (o *orders) said() (text string) {
	o.omu.Lock()
	defer o.omu.Unlock()
	for _, t := range o.runs {
		text += "--- " + t.how.name + "\n" + t.text.String()
	}
	return text
}

type walk struct {
	*orders
	files []string
	brief bool // without what is only another way to a state
	seen  map[instant]bool
	todo  []walked
	steps int
	found map[string]int
}

type walked struct {
	s    instant
	path []string
}

func newWalk(t *testing.T, files ...string) *walk {
	y := newYard(t)
	y.write("machines.toml", "[node.lab]\nid = \"m9\"\nkind = \"linux\"\nreserve = { cpu = 1, ram = 1 }\n")
	lookPause, sshdPause, openMost, tickMost, y.tick = 0, 0, time.Millisecond, time.Millisecond, 0
	y.known, y.onCode, y.leads["pc-wsl"] = true, nil, "pc"
	o := &orders{yard: y}
	there := func() bool { d := y.joined["pc"]; return d != nil && d.Reports > 0 }
	y.sshd = func() string {
		if !there() {
			return "pc is not connected"
		}
		return ""
	}
	y.start = func() (string, error) {
		y.mu.Lock()
		defer y.mu.Unlock()
		if !there() {
			return "", errors.New("pc is not connected")
		}
		return "C:", nil
	}
	y.step = o.comes
	return &walk{orders: o, files: files, seen: map[instant]bool{}, found: map[string]int{}}
}

func (w *walk) push(s instant, path []string) {
	if s = s.settle(); !w.seen[s] {
		w.seen[s] = true
		w.todo = append(w.todo, walked{s, path})
	}
}

func (w *walk) bad(what string, path []string, more string) {
	if w.found[what]++; w.found[what] == 1 {
		w.Errorf("%s\n    %s\n%s", what, strings.Join(path, "\n    "), more)
	}
}

// does lets one thing happen in a state, and goes on from where that leads.
func (w *walk) does(f walked, name string, act func(s *instant)) {
	w.steps++
	w.begin(f.s)
	s := f.s
	act(&s)
	s = w.end(s)
	if w.omu.Lock(); w.did != "" {
		name += ", and " + w.did
	}
	wrong := w.wrong
	w.omu.Unlock()
	path := append(slices.Clone(f.path), name)
	if wrong != "" {
		w.bad("It is open for a computer of which the owner does not know, as "+s.run, path, wrong+"\n"+w.said())
		return // everything after that follows from it
	}
	w.push(s, path)
}

// fits leaves out what says nothing new in this state.
func (w *walk) fits(how manner, s instant) bool {
	switch {
	case how.remove && !how.seat:
		return slices.Contains(w.files, "gone")
	case s.file == "gone":
		return !how.old
	case how.jobs:
		return s.file == "none"
	}
	return true
}

func (w *walk) run(how manner) func(s *instant) {
	return func(s *instant) {
		w.types(how)
		if w.restarted() {
			b, _ := os.ReadFile(filepath.Join(w.dir, "machines.d", "pc.toml"))
			if s.run = "gone"; len(b) > 0 {
				s.run = fileOf(string(b))
			}
		}
	}
}

// now does something with both locks.
func (w *walk) now(act func()) {
	w.omu.Lock()
	defer w.omu.Unlock()
	w.mu.Lock()
	defer w.mu.Unlock()
	act()
}

// from does all that can happen in this state.
func (w *walk) from(f walked) {
	if f.s.line {
		for _, reports := range []bool{true, false}[:map[bool]int{true: 1, false: 2}[w.brief]] {
			w.does(f, fmt.Sprintf("somebody uses the line, reports %v", reports), func(*instant) { w.now(func() { w.uses(reports) }) })
		}
		w.does(f, "the line runs out", func(*instant) { w.now(func() { w.good = "" }) })
	}
	if f.s.door != "" {
		w.does(f, "the agent at the door comes or goes", func(*instant) { w.now(func() { w.joined["pc"].Reports ^= 1 }) })
	}
	for _, file := range w.files {
		if file != f.s.file {
			w.does(f, "somebody makes the file "+file, func(s *instant) {
				if file == "gone" {
					os.Remove(filepath.Join(w.dir, "machines.d", "pc.toml"))
				} else {
					w.write("machines.d/pc.toml", ordersFiles[file])
				}
				if w.brief {
					w.Restart(w.Context())
					s.run = file
				}
			})
		}
	}
	if f.s.file != f.s.run {
		w.does(f, "the controller restarts", func(s *instant) { w.Restart(w.Context()); s.run = s.file })
	}
	first := ""
	for i, how := range manners {
		meets := how.asks == nil || slices.ContainsFunc(how.asks, func(text string) bool { return strings.Contains(first, text) })
		if meets && w.fits(how, f.s) && !(w.brief && how.more) {
			if w.does(f, "he types: "+how.name, w.run(how)); i == 0 {
				first = w.said()
			}
		}
	}
	w.leadsBack(f)
}

// leadsBack looks whether he gets the machine open from here.
func (w *walk) leadsBack(f walked) {
	if s := f.s; s.file != s.run || s.mark == "" || s.run == "none" || s.run == "gone" {
		return
	}
	for _, how := range []manner{{name: "he wants it as it was", well: true, that: true, then: "stop"}, {name: "he wants it with a new line", well: true, line: true, then: "connected"}} {
		if !how.line && (f.s.was != f.s.run || !f.s.reports) {
			continue
		}
		w.steps++
		w.begin(f.s)
		for i := 0; i < 3 && len(w.marks()) > 0; i++ {
			w.types(how)
		}
		if len(w.marks()) > 0 || !how.line && w.codes > 0 {
			w.bad("It cannot be opened any more as "+f.s.run+": "+how.name, f.path, f.s.String()+"\n"+w.said())
		}
	}
}

// amid lets something happen in the middle of a run, also a whole run of a second terminal: so many times, in one of the states that are known by now.
// The dice fall the same way each time.
func (w *walk) amid(times int) {
	dice := rand.New(rand.NewPCG(1, 2))
	states := len(w.todo)
	steps := []string{"to the controller", "to the door: " + door.AskEnd, "to the door: " + door.AskCode, "to the door: " + door.AskWho, "to the door: " + door.AskRemove}
	for _, want := range []string{site.Agree, site.Invite, site.Who, site.SSHD, site.Open, site.Put, site.Unpin, site.Remove} {
		steps = append(steps, "to the other half: "+want)
	}
	for range times {
		f := w.todo[dice.IntN(states)]
		how, second := manners[dice.IntN(len(manners))], manners[dice.IntN(len(manners))]
		if !w.fits(how, f.s) || !w.fits(second, f.s) {
			continue
		}
		what, uses := dice.IntN(6), dice.IntN(4) > 0
		if what > 3 && uses {
			second = manner{name: "a line, and Ctrl+C", line: true, then: "stop"}
		}
		before, skip := steps[dice.IntN(len(steps))], dice.IntN(4)/3
		event := func() (did string) {
			if what > 3 {
				if w.types(second); uses {
					w.now(func() { did = w.uses(true) })
				}
				return "in a second terminal: " + second.name + ", then " + did
			}
			w.now(func() {
				switch {
				case what < 2:
					did = w.uses(uses)
				case what == 2 && w.joined["pc"] != nil:
					w.joined["pc"].Reports ^= 1
					did = "the agent comes or goes"
				case what == 3 && w.good != "":
					w.good, did = "", "the line runs out"
				}
			})
			return did
		}
		w.does(f, "he types: "+how.name, func(s *instant) {
			w.now(func() { w.before, w.skip, w.event = before, skip, event })
			w.run(how)(s)
		})
	}
}

// Each time only a part of it runs, without what is another way to a state that is there anyway. DMC_TEST_ORDERS=none,typed,gone runs all of it for these
// files, which takes minutes: do that after a change of what a mark means, or of who takes it away, with -count=1, or go test looks for as long again whether
// it can remember the result.
func TestEveryOrder(t *testing.T) {
	type part struct {
		files string
		brief bool
		over  []bool
		amid  int
	}
	parts := []part{{"none,typed", true, []bool{false}, 150}, {"mixed", true, []bool{false}, 30}, {"local", true, []bool{false}, 30}, {"ssh", true, []bool{false}, 100}}
	if all := os.Getenv("DMC_TEST_ORDERS"); all != "" {
		parts = []part{{all, false, []bool{false, true}, 6000}}
	}
	for _, p := range parts {
		t.Run(p.files, func(t *testing.T) {
			w := newWalk(t, strings.Split(p.files, ",")...)
			w.brief = p.brief
			for _, over := range p.over {
				for _, file := range w.files {
					w.push(instant{file: file, run: file, over: over}, []string{"at first " + file + ", and nobody at the door"})
					if file != "gone" {
						w.push(instant{file: file, run: file, over: over, door: "his", reports: true}, []string{"at first " + file + ", and his computer at the door"})
					}
				}
			}
			at := 0
			all := func() {
				for ; at < len(w.todo); at++ {
					w.from(w.todo[at])
				}
			}
			all()
			states, steps := len(w.todo), w.steps
			if w.amid(p.amid); !p.brief {
				all()
			}
			t.Logf("%d states, %d steps; then with something amid them %d more and %d more", states, steps, len(w.todo)-states, w.steps-steps)
		})
	}
}
