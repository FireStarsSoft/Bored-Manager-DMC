package cli

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/hold"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// house is a controller with some machines, whose seats come and go as those of the real one. Every desk of a test has its own link to it.
type house struct {
	mu    sync.Mutex
	a     view.Answer
	jobs  []*view.Job
	busy  map[string]bool // runners without a free seat, or names of works that get none
	keeps bool            // a seat that is given back stays
	held  bool            // somebody works in the seats that were there before
	gone  bool            // no answer to a request for a seat
	ends  bool            // somebody cancels what waits
	slow  time.Duration   // how long the answer to the end of a work takes
	asked []string
	full  func(*view.Job) // what is measured of a job of --full
}

func (h *house) find(id string) *view.Job {
	for _, j := range h.jobs {
		if j.ID == id {
			return j
		}
	}
	return nil
}

func (h *house) answer(kind string, body []byte) (wire.Answer, error) {
	if kind == wire.KindDone {
		time.Sleep(h.slow)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.asked = append(h.asked, kind)
	var one struct{ ID, What, Runner, Project, Name string }
	json.Unmarshal(body, &one)
	j := h.find(one.ID)
	seat := func(j *view.Job) *wire.Seat {
		if j.Phase != view.PhaseRunning {
			return nil
		}
		s := &wire.Seat{ID: j.ID, Project: j.Project, Runner: j.Runner, Machine: j.Machine, Given: j.Asked}
		for _, r := range h.a.Runners {
			if s.SSH = "local"; r.Name == j.Runner && !strings.HasPrefix(r.Machine, "win-1") {
				s.SSH = r.SSH
				break
			}
		}
		return s
	}
	switch kind {
	case wire.KindRead:
		a := h.a
		a.Job, a.Running, a.Waiting = j, []view.Job{}, []view.Job{}
		for _, k := range h.jobs {
			switch k.Phase {
			case view.PhaseRunning, view.PhaseClosing:
				a.Running = append(a.Running, *k)
			case view.PhaseQueued, view.PhaseParked:
				a.Waiting = append(a.Waiting, *k)
			}
		}
		return pack(&a), nil
	case wire.KindSubmit:
		if h.gone {
			return wire.Answer{}, link.ErrBye
		}
		var s wire.Submit
		json.Unmarshal(body, &s)
		if s.Project != "dmc" || s.Asked != map[string]view.Amount{"test-quick": {CPU: 500, Mem: 128 << 20}, "test-full": {CPU: 2000, Mem: 1 << 30}}[s.Name] {
			return wire.Answer{Code: 2, Reason: "not what a test asks for: " + string(body)}, nil
		}
		j = &view.Job{ID: fmt.Sprint("j", len(h.jobs)+1), Project: s.Project, Name: s.Name, From: "win-1", Runner: s.Runner, Asked: s.Asked, Phase: view.PhaseRunning}
		for _, r := range h.a.Runners {
			if r.Name == s.Runner {
				j.Machine = r.Machine
			}
		}
		if s.Name == "test-full" && h.full != nil {
			h.full(j)
		}
		if h.busy[s.Runner] || h.busy[s.Name] {
			j.Phase = view.PhaseQueued
		}
		h.jobs = append(h.jobs, j)
	case wire.KindWait:
		if h.ends {
			j.Phase, j.Result = view.PhaseEnded, view.ResultCancelled
			return wire.Answer{Code: 4, Reason: j.ID + " has ended: cancelled"}, nil
		}
	case wire.KindDone:
		var d wire.Done
		json.Unmarshal(body, &d)
		if j.Exit, j.Phase, j.Result = d.Exit, view.PhaseEnded, view.ResultFinished; h.keeps {
			j.Phase, j.Parts = view.PhaseClosing, []view.Part{{Kind: "held", Name: "dmc-dmc-" + j.ID}}
		}
		return wire.Answer{}, nil
	case wire.KindRelease, wire.KindCancel:
		if h.held {
			return wire.Answer{Code: 5, Reason: "a command still works in " + one.ID}, nil
		}
		j.Phase, j.Result = view.PhaseEnded, view.ResultReleased
		return wire.Answer{}, nil
	}
	copied := *j
	return wire.Answer{Job: &copied, Seat: seat(j)}, nil
}

// perfect is a hand that does the test command as a good machine does. It takes only the command line that this machine needs.
func perfect(e errand) outcome {
	wsl, front := strings.Contains(value(e.env, "DMC_RUNNER"), "wsl") && !inWSL(), ""
	if wsl {
		front = "wsl.exe -d Ubuntu --exec sh -c "
	}
	if line := strings.Join(e.args, " "); wsl && line == "wsl.exe -l --running --quiet" && value(e.env, "WSL_UTF8") == "1" {
		return outcome{out: []byte("d\x00o\x00c\x00k\x00e\x00r\x00-\x00d\x00e\x00s\x00k\x00t\x00o\x00p\x00\r\x00\n\x00U\x00b\x00u\x00n\x00t\x00u\x00\r\x00\n\x00")}
	}
	script := e.args[len(e.args)-1]
	if before := strings.TrimSuffix(strings.Join(e.args, " "), script); wsl && before != front || !wsl && e.args[0] == "wsl.exe" {
		return outcome{errs: []byte("a wrong command: " + before), exit: 99}
	}
	at := strings.Index(script, "dmc-test-")
	mark := script[at : at+len("dmc-test-")+12]
	out := mark + "\n"
	for _, n := range quickNames {
		v := value(e.env, n)
		if n == "DMC_DIR" || n == "DMC_DRIVE" {
			v = "here"
		}
		out += n + "=" + v + "\n"
	}
	return outcome{out: append([]byte("Welcome\n"+out), e.in...), errs: []byte("a banner\n" + mark + "-stderr\n"), exit: quickExit}
}

func inHouse(t *testing.T) *house {
	outside(t)
	now := time.Now()
	drives := []view.Drive{{Name: "c"}}
	closed := func(kind, machine, why string) *view.Block {
		return &view.Block{Kind: kind, Machine: machine, Why: why}
	}
	win, wsl := view.KindWindows, view.KindWSL
	h := &house{busy: map[string]bool{}, a: view.Answer{Format: 1, Made: now,
		Machines: []view.Machine{
			{Name: "win-1", ID: "m1", Kind: win, Open: true, Read: now, Agent: "0.3.1"},
			{Name: "win-1/wsl", ID: "m2", Parent: "win-1", Kind: wsl, Open: true, Read: now},
			{Name: "win-2", ID: "m3", Kind: win, Open: true, Read: now, Agent: "0.3.0", Drives: drives},
			{Name: "win-2/wsl", ID: "m4", Parent: "win-2", Kind: wsl, Open: true, Read: now},
			{Name: "linux-1", ID: "m5", Kind: "linux", Open: true, Read: now, Agent: "0.3.1"},
			{Name: "paused", Kind: "linux", Read: now, Closed: closed("paused", "paused", "paused is paused")},
			{Name: "silent", Kind: "linux", Read: now, Lost: true, Closed: closed("silent", "silent", "no contact with silent")},
			{Name: "new", Kind: "linux", Read: now, Closed: closed("untested", "new", "new is not tested yet: dmc agent add new")},
			{Name: "win-3", Kind: win, Open: true, Read: now, Drives: drives},
			{Name: "win-3/wsl", Parent: "win-3", Kind: wsl, Closed: closed("off", "win-3/wsl", "win-3/wsl does not run")},
			{Name: "win-4", Kind: win, Open: true, Read: now, Drives: drives},
			{Name: "win-4/wsl", Parent: "win-4", Kind: wsl, Closed: closed("trouble", "win-4/wsl", "win-4/wsl: cannot be measured: Docker does not answer: Docker Desktop is not running")},
			{Name: "closed", Kind: "linux", Open: true, Read: now},
			{Name: "far", Kind: "linux", Open: true, Read: now},
			{Name: "bare", Kind: "linux", Open: true, Read: now},
		},
		Runners: []view.Runner{
			{Name: "r-win-1", Machine: "win-1"}, {Name: "r-wsl", Machine: "win-1/wsl"},
			{Name: "r-win-2", Machine: "win-2", SSH: "win-2", Exclusive: "lab", Allow: []view.Allow{{Project: "dmc"}}}, {Name: "r-win-2-wsl", Machine: "win-2/wsl", SSH: "win-2"},
			{Name: "r-linux", Machine: "linux-1", SSH: "linux-1"}, {Name: "r-paused", Machine: "paused", SSH: "paused"},
			{Name: "r-silent", Machine: "silent", SSH: "silent"}, {Name: "r-new", Machine: "new", SSH: "new"},
			{Name: "r-win-3-wsl", Machine: "win-3/wsl", SSH: "win-3"}, {Name: "r-win-4-wsl", Machine: "win-4/wsl", SSH: "win-4"},
			{Name: "r-closed", Machine: "closed", SSH: "closed", Exclusive: "lab", Allow: []view.Allow{{Project: "shop"}}}, {Name: "r-far", Machine: "far"},
		}}}
	oldDesk, oldHand, oldTimes, oldSignals, oldWSL := newDesk, hand, quickTimes, signals, inWSL
	t.Cleanup(func() { newDesk, hand, quickTimes, signals, inWSL = oldDesk, oldHand, oldTimes, oldSignals, oldWSL })
	inWSL = func() bool { return false } // these tests may run in it
	newDesk = func() (*desk, error) {
		return &desk{conf: &conf.Client{Machine: "win-1"}, within: time.Minute, connect: func(d *desk) link.Link {
			return &fake{answer: h.answer, state: link.State{Up: true, Welcome: wire.Welcome{Beat: 10}}}
		}}, nil
	}
	signals = func() <-chan os.Signal { return nil }
	quickTimes = quickLimits{all: 20 * time.Second, seat: 100 * time.Millisecond, way: 200 * time.Millisecond, command: 200 * time.Millisecond, back: 200 * time.Millisecond, look: 5 * time.Millisecond}
	hand = quickHands{
		signIn: func(context.Context, string) error { return nil },
		here:   func(_ context.Context, e errand) (outcome, error) { return perfect(e), nil },
		there:  func(_ context.Context, e errand, _ *trial) (outcome, error) { return perfect(e), nil },
		over: func(_ context.Context, e errand, _ string) (outcome, error) {
			if !strings.Contains(e.line, "DMC_JOB=j") {
				return outcome{}, errors.New("the line has no values: " + e.line)
			}
			return perfect(e), nil
		},
	}
	return h
}

// results is what dmc test --json says, by the name of the runner or else of the machine.
func results(t *testing.T, out string) map[string]Tested {
	t.Helper()
	return resultsOf(t, out, "quick")
}

func resultsOf(t *testing.T, out, test string) map[string]Tested {
	t.Helper()
	var all struct {
		Format  int
		Test    string
		Runners []Tested
	}
	if err := json.Unmarshal([]byte(out), &all); err != nil || all.Format != 1 || all.Test != test || strings.Count(out, "\n") != 1 {
		t.Fatalf("%v: %s", err, out)
	}
	by := map[string]Tested{}
	for _, r := range all.Runners {
		if r.Runner == "" {
			r.Runner = r.Machine
		}
		by[r.Runner] = r
	}
	return by
}

func stepNames(r Tested) string {
	var all []string
	for _, s := range r.Steps {
		all = append(all, s.Name)
	}
	return strings.Join(all, " ")
}

// Which runners are tested, what comes of a machine that takes no job, and the exit code.
func TestQuickChoosesAndCounts(t *testing.T) {
	for _, c := range []struct {
		args string
		code int
		want map[string]string // the result and a part of why
	}{
		{"win-1", 0, map[string]string{"r-win-1": "ok", "r-wsl": "ok"}}, // the runner in the machine inside it too
		{"m1 win-1 --quick", 0, map[string]string{"r-win-1": "ok", "r-wsl": "ok"}},
		{"win-1/wsl m5", 0, map[string]string{"r-wsl": "ok", "r-linux": "ok"}},
		{"win-2", 0, map[string]string{"r-win-2": "ok", "r-win-2-wsl": "ok"}},
		{"nobody", 3, map[string]string{"nobody": "not_tested there is no such machine"}},
		{"r-wsl", 3, map[string]string{"r-wsl": "not_tested its machine is win-1/wsl"}},
		{"bare", 3, map[string]string{"bare": "not_tested it has no runner"}},
		{"closed", 3, map[string]string{"r-closed": "not_tested dmc is not allowed on closed; ask the owner"}},
		{"far", 3, map[string]string{"r-far": "not_tested it cannot be reached from win-1"}},
		{"nobody win-1", 3, map[string]string{"nobody": "not_tested", "r-win-1": "ok", "r-wsl": "ok"}},
		{"paused", 75, map[string]string{"r-paused": "not_tested paused is paused"}},
		{"new", 75, map[string]string{"r-new": "not_tested dmc agent add new"}},
		{"win-3", 75, map[string]string{"r-win-3-wsl": "not_tested WSL does not run there"}},
		{"win-3/wsl", 75, map[string]string{"r-win-3-wsl": "not_tested WSL does not run there"}},
		{"win-4/wsl", 75, map[string]string{"r-win-4-wsl": "not_tested Docker"}},
		{"silent", 1, map[string]string{"r-silent": "failed no contact with silent"}}, // it was asked for, and gets no job
		{"silent nobody paused", 1, map[string]string{"r-silent": "failed", "nobody": "not_tested", "r-paused": "not_tested"}},
		{"nobody paused", 3, map[string]string{"nobody": "not_tested", "r-paused": "not_tested"}},
		{"", 75, map[string]string{"r-win-1": "ok", "r-wsl": "ok", "r-win-2": "ok", "r-win-2-wsl": "ok", "r-linux": "ok", "r-paused": "not_tested", "r-silent": "not_tested no contact",
			"r-new": "not_tested", "r-win-3-wsl": "not_tested", "r-win-4-wsl": "not_tested", "r-closed": "not_tested ask the owner"}},
	} {
		h := inHouse(t)
		out, errs, code := main(append([]string{"test", "--json"}, strings.Fields(c.args)...)...)
		got := results(t, out)
		if code != c.code || len(got) != len(c.want) {
			t.Errorf("test %s: code %d, want %d, %d runners\n%s%s", c.args, code, c.code, len(got), out, errs)
		}
		for runner, want := range c.want {
			result, why, _ := strings.Cut(want, " ")
			if r := got[runner]; r.Result != result || !strings.Contains(r.Why, why) {
				t.Errorf("test %s: %s is %s, %q, want %s", c.args, runner, r.Result, r.Why, want)
			}
		}
		for _, j := range h.jobs {
			if j.Phase != view.PhaseEnded || j.Exit == nil || *j.Exit != 0 {
				t.Errorf("test %s: %+v is left", c.args, j)
			}
		}
	}
}

// The steps of each sort of machine, and what a person reads.
func TestQuickSteps(t *testing.T) {
	inHouse(t)
	out, errs, _ := main("test", "--json")
	got := results(t, out)
	for runner, want := range map[string]string{"r-win-1": "controller seat command back", "r-win-2": "controller seat way command back", "r-linux": "controller seat way command back",
		"r-paused": "controller way", "r-silent": "controller"} {
		if s := stepNames(got[runner]); s != want {
			t.Errorf("%s: %s, want %s", runner, s, want)
		}
	}
	if !strings.Contains(errs, "dmc release "+got["r-win-1"].Job+" gives it back") || !strings.Contains(errs, "r-far is left out") || got["r-far"].Runner != "" {
		t.Error(errs)
	}
	out, _, _ = main("test")
	for _, want := range []string{"win-1      r-win-1      ok", "seat, way, command, back", "win-3/wsl  r-win-3-wsl  not tested  WSL does not run there", "\n5 ok, 6 not tested\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q is missing\n%s", want, out)
		}
	}
}

// The controller step says how fast the line of the agent was when it was measured last. No speed, and none that is slow, makes it fail.
func TestQuickSaysTheKnownSpeed(t *testing.T) {
	h := inHouse(t)
	ping := 2.04
	h.a.Machines[2].Ping = &ping
	h.a.Speeds = []view.Speed{
		{From: "win-1", Bits: 100_000, At: h.a.Made.Add(-5 * time.Hour), Why: "the line was cut"},
		{From: "win-2", Bits: 220e6, Back: 930e6, At: h.a.Made.Add(-12 * time.Minute)},
		{From: "win-1", To: "linux-1", Bits: 1e9, Back: 1e9, At: h.a.Made},
		{From: "linux-1", Why: "its agent is 0.3.1"},
	}
	out, _, _ := main("test", "--json")
	got := results(t, out)
	for runner, want := range map[string]string{
		"r-win-1":     "agent 0.3.1, 0.1 Mbit/s, back not known, measured 5 h ago, last try failed",
		"r-win-2":     "agent 0.3.0, 2.0 ms, 220 Mbit/s, back 930, measured 12 min ago",
		"r-win-2-wsl": "agent 0.3.0, 2.0 ms, 220 Mbit/s, back 930, measured 12 min ago",
		"r-linux":     "agent 0.3.1",
	} {
		if r := got[runner]; r.Result != testOK || r.Steps[0].Name != "controller" || r.Steps[0].Result != testOK || r.Steps[0].Why != want {
			t.Errorf("%s: %+v, want %q", runner, r, want)
		}
	}

	// A person reads it below the row, and the row stays as it is.
	const line = "    Line to the controller: "
	out, _, _ = main("test")
	for _, want := range []string{line + "0.1 Mbit/s, back not known, measured 5 h ago, last try failed\n", line + "220 Mbit/s, back 930, measured 12 min ago\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q is missing in\n%s", want, out)
		}
	}
	if n := strings.Count(out, line); n != 4 {
		t.Errorf("%d speeds, want 4: linux-1 has none\n%s", n, out)
	}
}

// What can go wrong in a step: it is that step that has failed, the seat is given back, and the job has the code for it.
func TestQuickFindsWhatIsWrong(t *testing.T) {
	change := func(f func(*outcome)) func(context.Context, errand) (outcome, error) {
		return func(_ context.Context, e errand) (outcome, error) {
			g := perfect(e)
			if e.in != nil {
				f(&g)
			}
			return g, nil
		}
	}
	swap := func(old, new string) func(*outcome) {
		return func(g *outcome) { g.out = []byte(strings.Replace(string(g.out), old, new, 1)) }
	}
	wait := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	for name, c := range map[string]struct {
		machine string
		here    func(context.Context, errand) (outcome, error)
		signIn  func(context.Context, string) error
		with    func(*house)
		code    int
		result  string
		why     string
		exit    int64 // of the job; -1: it has none
	}{
		"another exit code":    {here: change(func(g *outcome) { g.exit = 0 }), code: 1, result: "failed", why: "command: exit code 0, not 7", exit: 1},
		"data that is changed": {here: change(func(g *outcome) { g.out[len(g.out)-9] ^= 1 }), code: 1, result: "failed", why: "command: its data came back changed", exit: 1},
		"data that is missing": {here: change(func(g *outcome) { g.out = g.out[:len(g.out)-9] }), code: 1, result: "failed", why: "command: 262135 of 262144 bytes came back", exit: 1},
		"a variable is gone":   {here: change(swap("DMC_LABEL=dmc.job=", "DMC_LABEL=\nx=")), code: 1, result: "failed", why: "command: DMC_LABEL is not there", exit: 1},
		"a variable is wrong":  {here: change(swap("DMC_CPUS=0.5", "DMC_CPUS=8")), code: 1, result: "failed", why: "command: DMC_CPUS is wrong", exit: 1},
		"stderr is lost":       {here: change(func(g *outcome) { g.errs = nil }), code: 1, result: "failed", why: "command: its stderr did not come", exit: 1},
		"both in one":          {here: change(func(g *outcome) { g.out = append(slices.Clone(g.errs), g.out...) }), code: 1, result: "failed", why: "command: its stderr came on stdout", exit: 1},
		"nothing":              {here: change(func(g *outcome) { g.out = nil }), code: 1, result: "failed", why: "command: nothing of it came on stdout", exit: 1},
		"it cannot start": {here: func(context.Context, errand) (outcome, error) {
			return outcome{}, errors.New("there is no such command")
		}, code: 1, result: "failed",
			why: "command: there is no such command", exit: 1},
		"it hangs":           {here: func(ctx context.Context, _ errand) (outcome, error) { return outcome{}, wait(ctx) }, code: 1, result: "failed", why: "command: not over within 0.2 s", exit: 1},
		"all takes too long": {here: func(ctx context.Context, _ errand) (outcome, error) { return outcome{}, wait(ctx) }, with: func(*house) { quickTimes.all = 100 * time.Millisecond }, code: 1, result: "failed", why: "command: not over when the 0.1 s for the whole test were", exit: 1},
		"no distribution": {machine: "win-1/wsl", here: func(context.Context, errand) (outcome, error) {
			return outcome{out: []byte("There are no running distributions.\r\n"), exit: 1}, nil
		}, code: 75, result: "not_tested", why: "command: no distribution runs", exit: 75},
		"wsl.exe is broken": {machine: "win-1/wsl", here: func(context.Context, errand) (outcome, error) {
			return outcome{out: []byte("Something is wrong.\r\nCode: Wsl/Service/E_FAIL\r\n"), exit: 1}, nil
		}, code: 1, result: "failed", why: "command: wsl.exe says: Something is wrong. Code: Wsl/Service/E_FAIL", exit: 1},
		"wsl.exe is broken, and old": {machine: "win-1/wsl", here: func(context.Context, errand) (outcome, error) {
			return outcome{errs: []byte("W\x00s\x00l\x00/\x00E\x00_\x00F\x00A\x00I\x00L\x00\r\x00\n\x00"), exit: 1}, nil
		}, code: 1, result: "failed", why: "command: wsl.exe says: Wsl/E_FAIL", exit: 1},
		"nobody has seen the seat go back": {with: func(h *house) { h.slow, quickTimes.all = 600*time.Millisecond, 300*time.Millisecond }, code: 75, result: "not_tested",
			why: "back: the time was over before the seat was seen to be free", exit: 0},
		"cancelled while it waits": {with: func(h *house) { h.busy["r-win-1"], h.ends, quickTimes.seat = true, true, 10*time.Second }, code: 75, result: "not_tested",
			why: "seat: j1 has ended: cancelled", exit: -1},
		"no sign-in": {machine: "linux-1", signIn: func(context.Context, string) error { return errors.New("Permission denied (publickey).") }, code: 1, result: "failed",
			why: "way: Permission denied", exit: 1},
		"a sign-in that hangs":       {machine: "linux-1", signIn: func(ctx context.Context, _ string) error { return wait(ctx) }, code: 1, result: "failed", why: "way: not over within 0.2 s", exit: 1},
		"no sign-in to a paused one": {machine: "paused", signIn: func(context.Context, string) error { return errors.New("Permission denied") }, code: 1, result: "failed", why: "way: Permission denied", exit: -1},
		"the seat stays":             {with: func(h *house) { h.keeps = true }, code: 1, result: "failed", why: "back: the seat is not free after", exit: 0},
		"no seat":                    {with: func(h *house) { h.busy["r-win-1"] = true }, code: 75, result: "busy", why: "seat: no seat within 0.1 s", exit: -1},
		"no controller any more":     {with: func(h *house) { h.gone = true }, code: 69, result: "not_tested", why: "seat: the controller does not want this program", exit: -1},
	} {
		h := inHouse(t)
		if c.here != nil {
			hand.here = c.here
		}
		if c.signIn != nil {
			hand.signIn = c.signIn
		}
		if c.with != nil {
			c.with(h)
		}
		machine := c.machine
		if machine == "" { // only the runner on Windows itself
			machine = "win-1"
			h.a.Runners = slices.Delete(h.a.Runners, 1, 2)
		}
		out, errs, code := main("test", "--json", machine)
		got := results(t, out)
		if len(got) != 1 {
			t.Fatalf("%s: %s", name, out)
		}
		for _, r := range got {
			if code != c.code || r.Result != c.result || !strings.HasPrefix(r.Why, c.why) {
				t.Errorf("%s: code %d, %s, %q, want %d, %s, %q\n%s", name, code, r.Result, r.Why, c.code, c.result, c.why, errs)
			}
		}
		for _, j := range h.jobs {
			exit := int64(-1)
			if j.Exit != nil {
				exit = *j.Exit
			}
			if exit != c.exit || j.Phase != view.PhaseEnded && !h.keeps {
				t.Errorf("%s: the job is %s with %d, want %d", name, j.Phase, exit, c.exit)
			}
		}
		if len(h.jobs) == 0 && c.exit >= 0 {
			t.Errorf("%s: there was no job", name)
		}
	}
}

// What a dmc test that was killed has left behind.
func TestQuickTidies(t *testing.T) {
	before := func(h *house) {
		h.jobs = []*view.Job{
			{ID: "j1", Project: "dmc", Name: "test-quick", From: "win-1/wsl", Phase: view.PhaseRunning, Machine: "win-1", Runner: "r-win-1"},
			{ID: "j2", Project: "dmc", Name: "test-full", From: "win-1", Phase: view.PhaseParked},
			{ID: "j3", Project: "dmc", Name: "test-quick", From: "linux-1", Phase: view.PhaseRunning, Machine: "linux-1"},
			{ID: "j4", Project: "dmc", Name: "build", From: "win-1", Phase: view.PhaseRunning, Machine: "win-1"},
			{ID: "j5", Project: "dmc", Name: "test-quick", From: "win-1", Phase: view.PhaseQueued, Command: true},
		}
	}
	h := inHouse(t)
	before(h)
	out, errs, code := main("test", "--json", "win-1")
	if code != 0 || !strings.Contains(errs, "j1, which a dmc test had left behind") {
		t.Errorf("code %d\n%s%s", code, out, errs)
	}
	for id, want := range map[string]string{"j1": view.PhaseEnded, "j2": view.PhaseEnded, "j3": view.PhaseRunning, "j4": view.PhaseRunning, "j5": view.PhaseQueued} {
		if got := h.find(id).Phase; got != want {
			t.Errorf("%s is %s, want %s", id, got, want)
		}
	}

	h = inHouse(t)
	before(h)
	h.held = true
	out, _, code = main("test", "--json", "win-1")
	if r := results(t, out); code != 75 || r["r-win-1"].Result != "busy" || !strings.Contains(r["r-win-1"].Why, "j1") || r["r-wsl"].Result != "ok" {
		t.Errorf("code %d\n%s", code, out)
	}
}

func TestQuickIsStopped(t *testing.T) {
	h := inHouse(t)
	stop := make(chan os.Signal, 1)
	signals = func() <-chan os.Signal { return stop }
	hand.here = func(ctx context.Context, _ errand) (outcome, error) {
		stop <- os.Interrupt
		<-ctx.Done()
		return outcome{}, ctx.Err()
	}
	quickTimes.command = 20 * time.Second
	out, errs, code := main("test", "--json", "win-1")
	r := results(t, out)
	if code != 130 || r["r-win-1"].Why != "stopped" || r["r-wsl"].Why != "stopped" || r["r-wsl"].Job != "" {
		t.Errorf("code %d\n%s%s", code, out, errs)
	}
	for _, s := range r["r-win-1"].Steps { // the machine is not to blame
		if s.Result == testFailed || s.Name == "command" && (s.Result != testSkipped || s.Why != "stopped") {
			t.Errorf("%+v", s)
		}
	}
	if len(h.jobs) != 1 || h.jobs[0].Phase != view.PhaseEnded || h.jobs[0].Exit == nil || *h.jobs[0].Exit != 75 {
		t.Errorf("%+v", h.jobs)
	}

	// While it waits for a seat, and on the way to a machine that is paused.
	for machine, step := range map[string]string{"win-1": "seat", "paused": "way"} {
		h = inHouse(t)
		signals = func() <-chan os.Signal { return stop }
		h.busy["r-win-1"] = true
		quickTimes.seat, quickTimes.way = 20*time.Second, 20*time.Second
		hand.signIn = func(ctx context.Context, _ string) error { stop <- os.Interrupt; <-ctx.Done(); return ctx.Err() }
		if machine == "win-1" {
			go func() { time.Sleep(200 * time.Millisecond); stop <- os.Interrupt }()
		}
		out, errs, code = main("test", "--json", machine)
		got := results(t, out)["r-"+machine]
		if last := got.Steps[len(got.Steps)-1]; code != 130 || got.Result != testNot || got.Why != "stopped" || last.Name != step || last.Result != testSkipped || last.Why != "stopped" {
			t.Errorf("%s: code %d\n%s%s", machine, code, out, errs)
		}
		for _, j := range h.jobs {
			if j.Phase != view.PhaseEnded {
				t.Errorf("%s: %+v is left", machine, j)
			}
		}
	}
}

// What is only off is not wrong. What is broken is, when somebody has named the machine.
func TestQuickOffOrBroken(t *testing.T) {
	for why, want := range map[string]string{
		"cannot be read: Docker does not answer: Docker Desktop is not running":                          testNot,
		"cannot be read: the distribution docker-desktop is not running, only Ubuntu":                    testNot,
		"cannot be read: no distribution of WSL is running, but its virtual machine still is":            testNot,
		"Docker does not answer: Docker says: a driver is not running":                                   testFailed,
		"cannot be read: wsl.exe says: Code: Wsl/Service/E_FAIL":                                         testFailed,
		"cannot be read: Docker does not answer: cannot understand Docker: unexpected end of JSON input": testFailed,
	} {
		h := inHouse(t)
		h.a.Machines[slices.IndexFunc(h.a.Machines, func(m view.Machine) bool { return m.Name == "win-4/wsl" })].Closed.Why = "win-4/wsl: " + why
		out, _, code := main("test", "--json", "win-4/wsl")
		if r := results(t, out)["r-win-4-wsl"]; r.Result != want || code != map[string]int{testNot: 75, testFailed: 1}[want] || !strings.Contains(r.Why, why) {
			t.Errorf("%s: code %d, %s", why, code, out)
		}
	}
}

// Somebody at the computer has paused it, or said yes to an update: its agent reports both as trouble, and it is not broken.
func TestQuickClosedAtTheComputer(t *testing.T) {
	const paused, update = view.PausedThere + " until 15:04 (+00:00)", "it puts dmc-agent 0.4.1 in its place"
	for why, want := range map[string]struct{ result, steps string }{
		paused: {testNot, "controller=skipped way=ok"},
		view.PausedThere + ", and the file of the pause is wrong: only dmc-agent resume there ends it": {testNot, "controller=skipped way=ok"},
		update:                 {testNot, "controller=skipped"},
		paused + "; " + update: {testNot, "controller=skipped way=ok"},
		paused + "; the SSH server for jobs does not answer": {testFailed, "controller=failed"},
		"cannot be read: no memory; " + update:               {testFailed, "controller=failed"},
	} {
		h := inHouse(t)
		for i := range h.a.Machines {
			if m := &h.a.Machines[i]; strings.HasPrefix(m.Name, "win-2") { // the one inside is closed with it
				m.Open, m.Closed = false, &view.Block{Kind: "trouble", Machine: "win-2", Why: "win-2: " + why}
			}
		}
		out, _, code := main("test", "--json", "win-2")
		got := results(t, out)
		for _, runner := range []string{"r-win-2", "r-win-2-wsl"} {
			if r := got[runner]; r.Result != want.result || code != map[string]int{testNot: 75, testFailed: 1}[want.result] || stepResults(r) != want.steps || !strings.Contains(r.Why, why) {
				t.Errorf("%s: %s: code %d, %s, want %+v", why, runner, code, stepResults(r), want)
			}
		}
	}
}

// The controller says nothing any more while the seat goes back: that is no fault of the machine.
func TestQuickSilentWhileTheSeatGoesBack(t *testing.T) {
	for _, reads := range []int{0, 3} { // it has answered so many questions before
		h := inHouse(t)
		h.keeps = true
		h.a.Runners = h.a.Runners[:1]
		quickTimes.back = 400 * time.Millisecond
		usual, left := newDesk, reads
		newDesk = func() (*desk, error) {
			d, err := usual()
			d.connect = func(*desk) link.Link {
				return &fake{state: link.State{Up: true, Welcome: wire.Welcome{Beat: 10}}, answer: func(kind string, body []byte) (wire.Answer, error) {
					if kind == wire.KindRead && len(h.jobs) > 0 {
						if left--; left < 0 {
							return wire.Answer{}, errSilent
						}
					}
					return h.answer(kind, body)
				}}
			}
			return d, err
		}
		out, errs, code := main("test", "--json", "win-1")
		if r := results(t, out)["r-win-1"]; code != 69 || !strings.HasPrefix(r.Why, "back: the controller has not answered for ") {
			t.Errorf("silent after %d answers: code %d, %q\n%s", reads, code, r.Why, errs)
		}
	}
}

// The controller answers all the time, and the test is over soon after the seat was given back: that is no silence, and no fault of the machine.
func TestQuickEndsWhileTheSeatGoesBack(t *testing.T) {
	old := quickTimes
	defer func() { quickTimes = old }()
	synctest.Test(t, func(t *testing.T) {
		for _, left := range []time.Duration{0, 100 * time.Millisecond, 400 * time.Millisecond, 700 * time.Millisecond, 3 * time.Second, time.Minute} {
			quickTimes = quickLimits{back: 20 * time.Second, look: 500 * time.Millisecond}
			d := &desk{l: &fake{open: true, state: link.State{Up: true}, answer: func(string, []byte) (wire.Answer, error) {
				return pack(&view.Answer{Job: &view.Job{ID: "j7", Phase: view.PhaseClosing}}), nil
			}}}
			ctx, stop := context.WithTimeout(t.Context(), left)
			q := &trial{Tested: Tested{Job: "j7"}}
			q.back(ctx, d, "released")
			stop()
			result, why := testSkipped, "the time was over before the seat was seen to be free"
			if left > quickTimes.back {
				result, why = testFailed, "the seat is not free after 20 s"
			}
			if s := q.Steps[0]; q.away || s.Result != result || s.Why != why {
				t.Errorf("%v before the end: %+v, away %v", left, s, q.away)
			}
		}
	})
}

// The real ways of a test: they are those of dmc run --there, also the direct one, and one that has failed is not tried again.
func TestTheWaysOfATest(t *testing.T) {
	old := thereBy
	defer func() { thereBy = old }()
	usual := 0
	thereBy = func(string, bool) link.Dialer {
		return func(context.Context) (io.ReadWriteCloser, error) { usual++; return nil, nil }
	}
	t.Setenv("DMC_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
	for direct, want := range map[bool]int{true: 1, false: 0} {
		usual = 0
		q := &trial{q: &quickTest{conf: &conf.Client{Command: conf.Link{Controller: "lab-1", Program: "dmc"}}},
			r: view.Runner{SSH: "-win-2"}, outer: &view.Machine{Name: "win-2", Kind: view.KindWindows, Agent: "0.4.0", Direct: direct}} // no ssh takes this alias
		q.dial()(t.Context())
		q.dial()(t.Context())
		if said := q.said.take(); usual != 2 || strings.Count(strings.ToLower(said), "no direct connection to -win-2") != want {
			t.Errorf("direct %v: %d times the usual one, and it says %q", direct, usual, said)
		}
	}
}

// overThere puts the ways of w in the place of the real ones. What is over there does the commands as a good machine does.
func overThere(t *testing.T, w *tries) {
	hand.there = runThere
	old := jobWays
	t.Cleanup(func() { jobWays = old })
	jobWays = func(_ *conf.Client, s streams) onto {
		w.say = func(text string) { s.say("%s", text) }
		return func(alias string, m *view.Machine) link.Dialer {
			if alias != "win-2" || m.Name != "win-2" {
				t.Errorf("the way to %s, %s", alias, m.Name)
			}
			return w.dial
		}
	}
	serves := func(name string) (io.ReadWriteCloser, error) {
		conn, err := w.connect(name)
		if err == nil && !w.silent[name] && !w.ends[name] {
			go standHolder(t, w.conns[len(w.conns)-1])
		}
		return conn, err
	}
	if !w.silent["usual"] {
		w.usual = func(context.Context) (io.ReadWriteCloser, error) { return serves("usual") }
	}
	w.open = func(_ context.Context, with link.With) (io.ReadWriteCloser, error) { return serves(w.name(with)) }
}

// standHolder is dmc-agent job behind its greeting: it takes one command and all of its stdin.
func standHolder(t *testing.T, conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	var q hold.Request
	first, err := r.ReadBytes('\n')
	if err != nil {
		return
	}
	if err := json.Unmarshal(first, &q); err != nil {
		t.Error(err)
	}
	frame := func(kind byte, b []byte) {
		conn.Write(append(binary.BigEndian.AppendUint32([]byte{kind}, uint32(len(b))), b...))
	}
	frame('s', []byte(`{"what":"running"}`))
	e := errand{args: q.Args, env: q.Env}
	for {
		var head [5]byte
		if _, err := io.ReadFull(r, head[:]); err != nil {
			return
		}
		b := make([]byte, binary.BigEndian.Uint32(head[1:]))
		if _, err := io.ReadFull(r, b); err != nil {
			return
		}
		if head[0] == 'i' {
			e.in = append(e.in, b...)
		} else if head[0] == 'z' {
			break
		}
	}
	go io.Copy(io.Discard, r)
	got := perfect(e)
	frame('o', got.out)
	frame('e', got.errs)
	frame('s', fmt.Appendf(nil, `{"what":"ended","exit":%d}`, got.exit))
}

// A test goes the ways of a job, and says which of them did not work. That is no fault of the machine, and the next command does not try it again.
func TestQuickGoesTheWaysOfAJob(t *testing.T) {
	const looked = "ask win-2, look 192.0.2.7:7444, "
	const noFast, noDirect = "The ssh for jobs in client.toml does not get to win-2, and the usual one takes its place: ", "No direct connection to win-2, so the data goes through the controller: "
	for name, c := range map[string]struct {
		direct, fast bool
		change       func(*tries)
		tried        string
		more         string // of the step command
		took         time.Duration
		never        bool // no way leads there
		why, steps   string
	}{
		"without the settings": {tried: "usual"},
		"direct":               {direct: true, fast: true, tried: looked + "fast direct"},
		"the ssh is broken":    {fast: true, change: func(w *tries) { w.wrong["fast past dmc"] = errors.New("no memory.") }, tried: "fast past dmc, usual", more: noFast + "no memory."},
		"the port is broken":   {direct: true, change: func(w *tries) { w.no = errors.New("the port is taken") }, tried: "ask win-2, usual", more: noDirect + "the port is taken"},
		"both are broken": {direct: true, fast: true, change: func(w *tries) {
			w.no, w.wrong["fast past dmc"] = errors.New("the port is taken"), errors.New("no memory")
		},
			tried: "ask win-2, fast past dmc, usual", more: noDirect + "the port is taken. " + noFast + "no memory"},
		"the ssh hangs": {fast: true, change: func(w *tries) { w.silent["fast past dmc"] = true }, tried: "fast past dmc, usual", more: noFast + "nothing has answered in 20 s", took: greetWithin},
		"a way hangs, and the usual one too": {fast: true, change: func(w *tries) {
			w.silent["fast past dmc"], w.silent["usual"] = true, true
			w.usual = func(ctx context.Context) (io.ReadWriteCloser, error) { <-ctx.Done(); return nil, ctx.Err() }
		}, tried: "fast past dmc", never: true, why: "command: not over within 35 s", steps: "controller=ok seat=ok way=ok command=failed back=ok", more: noFast + "nothing has answered in 20 s. Until then no way there had answered."},
		"every way hangs": {direct: true, fast: true, change: func(w *tries) {
			w.silent["fast direct"], w.silent["usual ssh direct"], w.silent["fast past dmc"] = true, true, true
		}, tried: looked + "fast direct, look 192.0.2.7:7444, usual ssh direct, fast past dmc", never: true, why: "command: not over when the 54 s for the whole test were",
			steps: "controller=ok seat=ok way=ok command=failed back=skipped", more: noDirect + "nothing has answered in 20 s. Until then no way there had answered."},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := inHouse(t)
				h.a.Runners = h.a.Runners[2:3]
				h.a.Machines[2].Direct = c.direct
				client := &conf.Client{Machine: "win-1", Command: conf.Link{Controller: "lab-1", Program: "~/dmc"}}
				if c.fast {
					client.JobSSH = "/opt/ssh"
				}
				usual := newDesk
				newDesk = func() (*desk, error) { d, err := usual(); d.conf = client; return d, err }
				// With 55 s the time of the command, for three ways, would be over in the same moment as that of the whole test.
				quickTimes = quickLimits{all: 54 * time.Second, seat: 20 * time.Second, way: 15 * time.Second, command: 15 * time.Second, back: 20 * time.Second, look: 500 * time.Millisecond}
				w := newTries(t, c.direct, c.fast)
				if c.change != nil {
					c.change(w)
				}
				overThere(t, w)
				begin := time.Now()
				out, errs, code := main("test", "--json", "win-2")
				r := results(t, out)["r-win-2"]
				if c.never {
					if code != 1 || r.Why != c.why || !strings.Contains(r.Steps[3].More, c.more) || stepResults(r) != c.steps || strings.Join(w.all, ", ") != c.tried || time.Since(begin) > 66*time.Second {
						t.Errorf("code %d after %v, it has tried %q\n%s%s", code, time.Since(begin), w.all, out, errs)
					}
					return
				}
				if code != 0 || stepResults(r) != "controller=ok seat=ok way=ok command=ok back=ok" || r.Steps[3].More != c.more || strings.Join(w.all, ", ") != c.tried {
					t.Errorf("code %d, it has tried %q\n%s%s", code, w.all, out, errs)
				}
				if took := time.Since(begin); took < c.took || took > c.took+5*time.Second {
					t.Errorf("it took %v", took)
				}
				w = newTries(t, c.direct, c.fast)
				if c.change != nil {
					c.change(w)
				}
				overThere(t, w)
				out, _, _ = main("test", "win-2")
				for line := range strings.Lines(out) {
					if view.Cells(line) > 105 {
						t.Errorf("too wide: %s", line)
					}
				}
				if text := strings.Join(strings.Fields(out), " "); !strings.Contains(text, "ok seat, way, command, back ") || !strings.Contains(text, c.more) {
					t.Errorf("%s", out)
				}
			})
		})
	}
}

// Inside WSL a command for that machine needs no wsl.exe.
func TestQuickInsideWSL(t *testing.T) {
	inHouse(t)
	inWSL = func() bool { return true }
	var first []string
	hand.here = func(_ context.Context, e errand) (outcome, error) {
		first = append(first, e.args[0])
		return perfect(e), nil
	}
	if out, _, code := main("test", "--json", "win-1/wsl"); code != 0 || strings.Join(first, " ") != "sh" {
		t.Errorf("code %d, %q\n%s", code, first, out)
	}
}

func TestQuickIsTypedWrong(t *testing.T) {
	inHouse(t)
	for args, want := range map[string]string{
		"--quick --full":                     "do not go together",
		"--image x":                          "test: --image is only for --full",
		"--full --image -v":                  `test: "-v" is no name of an image`,
		"--full --image=":                    `test: "" is no name of an image`,
		"--full --image busybox":             "docker images --digests",
		"--full --image busybox@sha256:...":  "docker images --digests",
		"--full --image busybox@sha256:0123": "docker images --digests",
		"win-1 --ful win-2":                  "did you mean --full?",
	} {
		if out, errs, code := main(append([]string{"test"}, strings.Fields(args)...)...); code != 2 || out != "" || !strings.Contains(errs, want) {
			t.Errorf("%s: code %d, %q, %q", args, code, out, errs)
		}
	}
	if _, _, code := main("test", ""); code != 2 {
		t.Errorf("an empty name: code %d", code)
	}
	if out, _, _ := main("test", "--help"); !strings.Contains(strings.Join(strings.Fields(out), " "), "the short test, about a minute at most for each runner.") || !strings.Contains(out, "Usage: dmc test [flags] [machine ...]") || !strings.Contains(out, "  --full  ") || !strings.Contains(out, "  --image name  ") || !strings.Contains(out, "container needs --image") {
		t.Error(out)
	}
	t.Setenv("DMC_JOB", "j9")
	if _, errs, code := main("test"); code != 2 || !strings.Contains(errs, "this runs inside j9") {
		t.Errorf("code %d, %q", code, errs)
	}
}

func TestQuickWithoutAController(t *testing.T) {
	outside(t)
	with(t, func(string, []byte) (wire.Answer, error) { return wire.Answer{}, errSilent }).state = link.State{Exit: 255, Err: errors.New("ssh ended with code 255")}
	old := newDesk
	newDesk = func() (*desk, error) { d, err := old(); d.within = 10 * time.Millisecond; return d, err }
	if out, errs, code := main("test"); code != 69 || out != "" || !strings.Contains(errs, "255") {
		t.Errorf("code %d, %q, %q", code, out, errs)
	}
}

type noSpace struct{}

func (noSpace) Write([]byte) (int, error) { return 0, errors.New("no space left") }

// 1 is never a good end: also when nobody can read the result.
func TestQuickCannotPrint(t *testing.T) {
	inHouse(t)
	var errs strings.Builder
	if code := Main([]string{"test", "win-1"}, strings.NewReader(""), noSpace{}, &errs); code != 1 || !strings.Contains(errs.String(), "no space left") {
		t.Errorf("code %d, %s", code, errs.String())
	}
}

// The real programs of this computer do what the test command wants of them, on both systems.
func TestQuickCommandHere(t *testing.T) {
	env := []string{"DMC_JOB=j7", "DMC_RUNNER=it's one", "DMC_MACHINE=local"}
	kind := map[bool]string{true: view.KindWindows, false: view.KindLinux}[os.PathSeparator == '\\']
	in := quickText()
	ctx, stop := context.WithTimeout(context.Background(), time.Minute)
	defer stop()
	got, err := runHere(ctx, order("dmc-test-abc", kind, "", env, in))
	if err != nil {
		t.Fatal(err)
	}
	if v := judge("dmc-test-abc", env, false, in, got); v.result != "" {
		t.Errorf("%+v: %.500s, %.500s", v, got.out, got.errs)
	}
	short, stop2 := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer stop2()
	begin := time.Now()
	args := []string{"sh", "-c", "sleep 30"}
	if kind == view.KindWindows {
		args = []string{"powershell.exe", "-NoProfile", "-Command", "Start-Sleep 30"}
	}
	if _, err := runHere(short, errand{args: args}); !errors.Is(err, context.DeadlineExceeded) || time.Since(begin) > 10*time.Second {
		t.Errorf("%v after %v", err, time.Since(begin))
	}
}

// A command over there that hangs is told to end, then ended by force, and in the end left alone, which is said.
func TestQuickEndsWhatHangsThere(t *testing.T) {
	oldBy, oldAgain, oldLeave := thereBy, endAgain, endLeave
	t.Cleanup(func() { thereBy, endAgain, endLeave = oldBy, oldAgain, oldLeave })
	endAgain, endLeave = 100*time.Millisecond, 300*time.Millisecond
	for after, stays := range map[uint32]bool{1: false, 2: false, 9: true} { // it ends after so many wishes
		thereBy = func(string, bool) link.Dialer {
			return func(context.Context) (io.ReadWriteCloser, error) {
				fromR, fromW := io.Pipe()
				toR, toW := io.Pipe()
				go func() {
					defer fromW.Close()
					say := func(state string) {
						fromW.Write(append(binary.BigEndian.AppendUint32([]byte{'s'}, uint32(len(state))), state...))
					}
					io.WriteString(fromW, `{"hold":1,"version":"0.3.0"}`+"\n")
					r := bufio.NewReader(toR)
					r.ReadBytes('\n')
					say(`{"what":"running"}`)
					for stops := uint32(0); ; {
						var head [5]byte
						if _, err := io.ReadFull(r, head[:]); err != nil {
							return
						}
						io.CopyN(io.Discard, r, int64(binary.BigEndian.Uint32(head[1:])))
						if head[0] != 'k' {
							continue
						}
						if stops++; stops == after {
							say(`{"what":"ended","exit":137,"stops":1}`)
							return
						}
					}
				}()
				return struct {
					io.Reader
					io.WriteCloser
				}{fromR, toW}, nil
			}
		}
		m := &view.Machine{Name: "win-2", Kind: view.KindWindows}
		one := &trial{q: &quickTest{conf: &conf.Client{}}, m: m, outer: m, r: view.Runner{Name: "r", SSH: "win-2"}, Tested: Tested{Job: "j7"}}
		ctx, stop := context.WithTimeout(context.Background(), 200*time.Millisecond)
		begin := time.Now()
		_, err := runThere(ctx, errand{args: []string{"x"}}, one)
		stop()
		var left *staysError
		if errors.As(err, &left) != stays || !stays && !errors.Is(err, context.DeadlineExceeded) || time.Since(begin) > 5*time.Second {
			t.Errorf("%d: %v after %v", after, err, time.Since(begin))
		}
	}
}
