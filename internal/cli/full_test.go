package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

const (
	aDigest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	anImage = "busybox@sha256:" + aDigest
)

var aMark = regexp.MustCompile(`dmc-test-[a-z0-9]{12}`)

// well is a hand that does the commands of --full as a good machine does.
func well(e errand) (outcome, error) {
	script := e.args[len(e.args)-1]
	mark := aMark.FindString(script)
	good := outcome{exit: quickExit}
	switch e.step {
	case "sdata":
		_, err := io.Copy(e.to, e.from)
		return good, err
	case "sload":
		good.out = []byte(mark + "\n")
	case "scut":
		good.out, good.lines = []byte(linesOf(mark, 10)), 1
		if e.cut > 0 {
			good.lines = 2
		}
	case "sstop":
		if good.exit = 137; e.stop == mark {
			good.took = time.Second
		}
	case "sbox":
		good.out = []byte(mark + " child 137 0 1\n")
	case "sclean":
		good.out = []byte(mark + " left\n")
	default:
		return perfect(e), nil
	}
	return good, nil
}

// inFullHouse is inHouse with less time, and with runners for containers. change is what a machine does wrong, in the step with this name.
func inFullHouse(t *testing.T) (h *house, change map[string]func(*outcome) error) {
	h = inHouse(t)
	change = map[string]func(*outcome) error{}
	for i, r := range h.a.Runners {
		if strings.HasSuffix(r.Name, "wsl") || r.Name == "r-linux" {
			h.a.Runners[i].Labels = []string{"linux", "docker"}
		}
	}
	h.full = func(j *view.Job) { j.Peak = &view.Amount{CPU: 2010, Mem: 540 << 20} }
	old, bytes := fullTimes, dataBytes
	t.Cleanup(func() { fullTimes, dataBytes = old, bytes })
	dataBytes = 100_000
	long := 5 * time.Second
	fullTimes = fullLimits{all: 20 * time.Second, seat: 100 * time.Millisecond, data: long, load: long, cut: long, stop: long, container: long, clean: 200 * time.Millisecond,
		ends: 2 * time.Second, seen: 200 * time.Millisecond}
	do := func(e errand) (outcome, error) {
		got, err := well(e)
		if f := change[e.step]; f != nil && err == nil {
			err = f(&got)
		}
		return got, err
	}
	hand.here = func(_ context.Context, e errand) (outcome, error) { return do(e) }
	hand.there = func(_ context.Context, e errand, _ *trial) (outcome, error) { return do(e) }
	hand.over = func(_ context.Context, e errand, _ string) (outcome, error) { return do(e) }
	return h, change
}

func stepResults(r Tested) string {
	var all []string
	for _, s := range r.Steps {
		all = append(all, s.Name+"="+s.Result)
	}
	return strings.Join(all, " ")
}

// Each sort of machine has its own steps, and what it does not have is said and changes nothing.
func TestFullSteps(t *testing.T) {
	h, _ := inFullHouse(t)
	out, errs, code := main("test", "--full", "--json", "--image", anImage, "win-1", "win-2", "linux-1")
	got := resultsOf(t, out, "full")
	first := map[bool]string{false: "controller=ok seat=ok command=ok back=ok seat=ok ", true: "controller=ok seat=ok way=ok command=ok back=ok seat=ok "}
	for runner, want := range map[string]string{
		"r-win-1":     first[false] + "data=not_here load=not_here cut=not_here stop=not_here container=not_here clean=ok back=ok",
		"r-wsl":       first[false] + "data=not_here load=not_here cut=not_here stop=not_here container=ok clean=ok back=ok",
		"r-win-2":     first[true] + "data=ok load=ok cut=ok stop=ok container=not_here clean=ok back=ok",
		"r-win-2-wsl": first[true] + "data=ok load=not_here cut=ok stop=ok container=ok clean=ok back=ok",
		"r-linux":     first[true] + "data=not_here load=ok cut=not_here stop=not_here container=ok clean=ok back=ok",
	} {
		if s := stepResults(got[runner]); s != want || got[runner].Result != testOK {
			t.Errorf("%s: %s\n%s, want\n%s", runner, got[runner].Result, s, want)
		}
	}
	if code != 0 || len(got) != 5 || len(h.jobs) != 10 {
		t.Errorf("code %d, %d jobs\n%s%s", code, len(h.jobs), out, errs)
	}
	for _, j := range h.jobs {
		if j.Phase != view.PhaseEnded || j.Exit == nil || *j.Exit != 0 {
			t.Errorf("%+v is left", j)
		}
	}
	out, _, _ = main("test", "--full", "--image", anImage, "win-1", "win-2/wsl")
	for _, want := range []string{"win-1      r-win-1      ok  seat, command, back, clean ", "\n    Not on this machine: data, load, cut, stop, container\n",
		"r-win-2-wsl  ok  all its steps ",
		"\n    seat, way, command, back, data, cut, stop, container, clean. Not on this machine: load\n", "\n3 ok\n"} {
		if strings.Count(out, want) != 1 || strings.Count(out, "seat, way") != 1 { // a long list stands there once, and whole
			t.Errorf("%q is missing\n%s", want, out)
		}
	}
}

// What can go wrong: that step has failed, the ones behind it are left out, clean is done all the same, and the seat goes back.
func TestFullFindsWhatIsWrong(t *testing.T) {
	mark := func(g *outcome) string { return aMark.FindString(string(g.out)) }
	says := func(text string, exit int64) func(*outcome) error {
		return func(g *outcome) error { g.out, g.exit = []byte(mark(g)+" "+text+"\n"), exit; return nil }
	}
	peak := func(cpu, mem int64) func(*house) {
		return func(h *house) { h.full = func(j *view.Job) { j.Peak = &view.Amount{CPU: cpu, Mem: mem << 20} } }
	}
	for name, c := range map[string]struct {
		runner string
		step   string
		wrong  func(*outcome) error
		with   func(*house)
		code   int
		why    string
		more   string
		exit   int64 // of the job
	}{
		"data is missing": {"r-win-2", "sdata", nil, func(*house) { loses(1) }, 1, "data: 99999 of 100000 bytes came back", "", 1},
		"data is changed": {"r-win-2", "sdata", nil, func(*house) { loses(0) }, 1, "data: its data came back changed", "", 1},
		"data and a code": {"r-win-2", "sdata", func(g *outcome) error { g.exit = 1; g.errs = []byte("no room.\n"); return nil }, nil, 1, "data: exit code 1, not 7", "It has said: no room. See dmc job", 1},
		"too little load": {"r-win-2", "", nil, peak(1000, 540), 1, "load: it has used 2 threads and 512 MiB, and the controller has measured at most 1.0 threads and 540 MiB", "", 1},
		"too much memory": {"r-linux", "", nil, peak(2000, 900), 1, "load: it has used 2 threads and 512 MiB, and the controller has measured at most 2.0 threads and 900 MiB", "", 1},
		"no numbers":      {"r-win-2", "", nil, func(h *house) { h.full = nil }, 1, "load: it has used 2 threads and 512 MiB, and the controller has measured nothing", "", 1},
		"no systemd":      {"r-linux", "sload", says("no-systemd", 0), nil, 75, "load: there is no systemd-run for this user", "", 75},
		"lines are lost": {"r-win-2", "scut", func(g *outcome) error {
			g.out = bytes.Replace(g.out, []byte(mark(g)+" 3 51\n"), nil, 1)
			return nil
		}, nil, 1, "cut: 999 of 1000 lines came", "", 1},
		"lines come twice":      {"r-win-2", "scut", func(g *outcome) error { g.out = append(g.out, []byte(mark(g)+" 10 100\n")...); return nil }, nil, 1, "cut: 1001 of 1000 lines came", "", 1},
		"it was not cut":        {"r-win-2", "scut", func(g *outcome) error { g.lines = 1; return nil }, nil, 1, "cut: its connection was not cut", "", 1},
		"it does not come back": {"r-win-2", "scut", func(*outcome) error { return errors.New("no contact") }, nil, 1, "cut: no contact", "", 1},
		"it ends late":          {"r-win-2", "sstop", func(g *outcome) error { g.took = 9 * time.Second; return nil }, nil, 1, "stop: it has ended only 9 s after it was told to, and not within 2 s", "", 1},
		"it ends by itself":     {"r-win-2", "sstop", func(g *outcome) error { g.took, g.exit = 0, 9; return nil }, nil, 1, "stop: it has ended by itself, with exit code 9", "", 1},
		"it stays":              {"r-win-2", "sstop", func(*outcome) error { return &staysError{errors.New("it stays")} }, nil, 1, "stop: it stays", "It may still run there: dmc stop j2", 1},
		"no image":              {"r-win-2-wsl", "sbox", says("no-image", 0), nil, 75, "container: its image is not there", "docker pull " + anImage, 75},
		"no limit":              {"r-win-2-wsl", "sbox", says("limit cpu max 100000, memory max", 90), nil, 1, "container: the limits of the seat did not come within 15 s", "They were cpu max 100000, memory max, so nothing has asked for memory", 1},
		"not killed":            {"r-win-2-wsl", "sbox", says("child 0 0 0", 7), nil, 1, "container: a process that asks for twice the memory was not killed: exit code 0", "", 1},
		"killed by another":     {"r-win-2-wsl", "sbox", says("child 137 2 2", 7), nil, 1, "container: a process that asks for twice the memory was killed, but not because of the limit", "oom_kill stays at 2", 1},
		"docker is broken": {"r-linux", "sbox", func(g *outcome) error {
			g.exit, g.out, g.errs = 89, nil, []byte("Cannot connect to the Docker daemon.\n")
			return nil
		}, nil, 1, "container: exit code 89, not 7", "It has said: Cannot connect to the Docker daemon. See", 1},
		"something is left": {"r-linux", "sclean", says("left dmc-j2-limit dmc-dmc-j2.service", 7), nil, 1, "clean: still there: dmc-j2-limit, dmc-dmc-j2.service", "dmc removes none of it", 1},
		"it is still seen": {"r-win-2", "", nil, func(h *house) {
			before := h.full
			h.full = func(j *view.Job) { before(j); j.Parts = []view.Part{{Kind: "held", Name: "dmc-dmc-j2-sstop"}} }
		}, 1, "clean: still there: held dmc-dmc-j2-sstop", "", 1},
		"no seat": {"r-win-2", "", nil, func(h *house) { h.busy["test-full"] = true }, 75, "seat: no seat within 0.1 s", "", -1},
		"nothing left of the time": {"r-win-2", "sload", func(*outcome) error { time.Sleep(700 * time.Millisecond); return context.DeadlineExceeded }, func(*house) { fullTimes.all = 600 * time.Millisecond }, 1,
			"load: not over when the 0.6 s for the whole test were", "", 1},
	} {
		h, change := inFullHouse(t)
		if c.wrong != nil {
			change[c.step] = c.wrong
		}
		if c.with != nil {
			c.with(h)
		}
		h.a.Runners = slices.DeleteFunc(h.a.Runners, func(r view.Runner) bool { return r.Name != c.runner })
		out, errs, code := main("test", "--full", "--json", "--image", anImage)
		r := resultsOf(t, out, "full")[c.runner]
		result, step := map[int]string{1: testFailed, 75: testNot}[c.code], strings.SplitN(c.why, ":", 2)[0]
		if name == "no seat" {
			result = testBusy
		}
		if code != c.code || r.Result != result || !strings.HasPrefix(r.Why, c.why) {
			t.Errorf("%s: code %d, %s, %q, want %d, %s, %q\n%s", name, code, r.Result, r.Why, c.code, result, c.why, errs)
		}
		for i, s := range r.Steps {
			if s.Result == testOK || s.Result == testNowhere {
				continue
			}
			if s.Name != step && c.code == 1 && name != "nothing left of the time" || s.Name == step && !strings.Contains(s.More, c.more) {
				t.Errorf("%s: %+v", name, s)
			}
			for _, after := range r.Steps[i+1:] {
				if c.code == 1 && after.Result == testOK && after.Name != "clean" && after.Name != "back" {
					t.Errorf("%s: %s was done after it", name, after.Name)
				}
			}
		}
		if c.exit >= 0 && r.Steps[len(r.Steps)-2].Name != "clean" {
			t.Errorf("%s: nobody has looked what is left: %s", name, stepResults(r))
		}
		for i, j := range h.jobs {
			exit := int64(-1)
			if j.Exit != nil {
				exit = *j.Exit
			}
			if i == 1 && exit != c.exit || i > 1 || j.Phase != view.PhaseEnded {
				t.Errorf("%s: %s is %s with %d, want %d", name, j.Name, j.Phase, exit, c.exit)
			}
		}
	}
}

// A controller that says nothing any more is no fault of the machine: also not when it has answered a moment before.
func TestFullWithoutItsController(t *testing.T) {
	for _, c := range []struct {
		after string // it is silent once this command has ended
		reads int    // and has answered so many questions
		step  string
	}{{"sload", 0, "load"}, {"sload", 3, "load"}, {"sstop", 0, "clean"}} {
		h, change := inFullHouse(t)
		h.full = nil
		if c.step == "clean" {
			h.full = func(j *view.Job) { j.Peak = &view.Amount{CPU: 2010, Mem: 540 << 20} }
		}
		fullTimes.seen, fullTimes.clean = 400*time.Millisecond, 400*time.Millisecond
		h.a.Runners = slices.DeleteFunc(h.a.Runners, func(r view.Runner) bool { return r.Name != "r-win-2" })
		var left atomic.Int64
		left.Store(-1)
		change[c.after] = func(*outcome) error { left.Store(int64(c.reads) + 1); return nil }
		usual := newDesk
		newDesk = func() (*desk, error) {
			d, err := usual()
			d.connect = func(*desk) link.Link {
				return &fake{state: link.State{Up: true, Welcome: wire.Welcome{Beat: 10}}, answer: func(kind string, body []byte) (wire.Answer, error) {
					if kind == wire.KindRead && left.Load() >= 0 {
						if left.Load() <= 1 {
							left.Store(1)
							return wire.Answer{}, errSilent
						}
						left.Add(-1)
					}
					return h.answer(kind, body)
				}}
			}
			return d, err
		}
		out, errs, code := main("test", "--full", "--json")
		r := resultsOf(t, out, "full")["r-win-2"]
		if want := c.step + ": the controller has not answered for "; code != 69 || !strings.HasPrefix(r.Why, want) {
			t.Errorf("silent after %s and %d answers: code %d, %q, want 69, %q\n%s", c.after, c.reads, code, r.Why, want, errs)
		}
	}
}

// loses makes a machine that gives back less, or something else.
func loses(less int64) {
	whole := hand.there
	hand.there = func(ctx context.Context, e errand, t *trial) (outcome, error) {
		if e.step != "sdata" {
			return whole(ctx, e, t)
		}
		all, err := io.ReadAll(e.from)
		all[5] ^= 1
		e.to.Write(all[less:])
		return outcome{exit: quickExit}, err
	}
}

// Without an image that is known the step is left out, which is never a good end. And a quick part that has failed has nothing behind it.
func TestFullWithoutItsParts(t *testing.T) {
	inFullHouse(t)
	out, _, code := main("test", "--full", "--json", "win-1/wsl")
	if r := resultsOf(t, out, "full")["r-wsl"]; code != 75 || r.Result != testNot || r.Why != "container: no image is named" || !strings.Contains(stepResults(r), "container=skipped clean=ok back=ok") {
		t.Errorf("code %d\n%s", code, out)
	}
	if out, _, _ = main("test", "--full", "win-1/wsl"); !strings.Contains(strings.Join(strings.Fields(out), " "), " Name one that is in the Docker over there: dmc test --full --image busybox@sha256:<digest>. docker images --digests lists them there ") {
		t.Error(out)
	}
	h, _ := inFullHouse(t)
	hand.signIn = func(context.Context, string) error { return errors.New("Permission denied") }
	out, _, code = main("test", "--full", "--json", "win-2")
	if r := resultsOf(t, out, "full")["r-win-2"]; code != 1 || len(h.jobs) != 2 || strings.Contains(stepResults(r), "data") {
		t.Errorf("code %d, %d jobs\n%s", code, len(h.jobs), out)
	}
}

// A distribution that ends between the two parts: nothing is started then, not even to look what is left.
func TestFullStartsNoWSL(t *testing.T) {
	_, change := inFullHouse(t)
	lists := 0
	change["slist"] = func(g *outcome) error {
		if lists++; lists > 1 {
			g.out = []byte("There are no running distributions.\r\n")
		}
		return nil
	}
	change["sclean"] = func(*outcome) error { t.Error("clean has started something"); return nil }
	out, _, code := main("test", "--full", "--json", "--image", anImage, "win-1/wsl")
	if r := resultsOf(t, out, "full")["r-wsl"]; code != 75 || r.Why != "container: no distribution runs" || !strings.HasSuffix(stepResults(r), "container=skipped clean=ok back=ok") {
		t.Errorf("code %d\n%s", code, out)
	}
}

// A wsl.exe that hangs is named, and does not hold the seat for all of the time.
func TestFullWithoutAnAnswerOfWSL(t *testing.T) {
	inFullHouse(t)
	whole, lists := hand.here, 0
	hand.here = func(ctx context.Context, e errand) (outcome, error) {
		if e.step == "slist" {
			if lists++; lists > 1 {
				<-ctx.Done()
				return outcome{}, ctx.Err()
			}
		}
		return whole(ctx, e)
	}
	begin := time.Now()
	out, _, code := main("test", "--full", "--json", "--image", anImage, "win-1/wsl")
	r := resultsOf(t, out, "full")["r-wsl"]
	if code != 1 || r.Why != "container: wsl.exe -l --running was not over within 0.2 s" || !strings.HasSuffix(stepResults(r), "container=failed clean=ok back=ok") || time.Since(begin) > 10*time.Second {
		t.Errorf("code %d after %v\n%s", code, time.Since(begin), out)
	}
}

func TestFullIsStopped(t *testing.T) {
	h, _ := inFullHouse(t)
	stop := make(chan os.Signal, 1)
	signals = func() <-chan os.Signal { return stop }
	whole := hand.there
	hand.there = func(ctx context.Context, e errand, one *trial) (outcome, error) {
		if e.step != "sbox" {
			return whole(ctx, e, one)
		}
		stop <- os.Interrupt
		<-ctx.Done()
		return outcome{}, ctx.Err()
	}
	out, _, code := main("test", "--full", "--json", "--image", anImage, "win-2/wsl")
	r := resultsOf(t, out, "full")["r-win-2-wsl"]
	if code != 130 || r.Result != testNot || r.Why != whyStopped || !strings.HasSuffix(stepResults(r), "container=skipped clean=skipped back=skipped") {
		t.Errorf("code %d\n%s", code, out)
	}
	for _, j := range h.jobs {
		if j.Phase != view.PhaseEnded {
			t.Errorf("%+v is left", j)
		}
	}
}

// realShells are those of this computer that a script can be tried with: the first is the one that a machine of this system has.
func realShells(t *testing.T) (all map[string]func(sh, power string, open bool) outcome) {
	all = map[string]func(string, string, bool) outcome{}
	run := func(kind string) func(string, string, bool) outcome {
		return func(sh, power string, open bool) outcome {
			t.Helper()
			ctx, stop := context.WithTimeout(context.Background(), time.Minute)
			defer stop()
			script := sh
			if kind == view.KindWindows {
				script = power
			}
			e := inShell(kind, "", nil, script, []byte("some\x00data\r\n\xff"))
			e.open = open
			got, err := runHere(ctx, e)
			if err != nil {
				t.Fatal(err)
			}
			return got
		}
	}
	if os.PathSeparator == '\\' {
		all["PowerShell"] = run(view.KindWindows)
	}
	if sh, err := exec.LookPath("sh"); err == nil {
		has := func(dir string) bool {
			_, err := os.Stat(filepath.Join(dir, "timeout.exe"))
			return err == nil
		}
		// Windows has a program of that name too, which is another one. That of the shell comes before it, but behind the stand-ins of a test.
		path := filepath.SplitList(os.Getenv("PATH"))
		if i := slices.IndexFunc(path, has); i >= 0 {
			for _, dir := range []string{filepath.Dir(sh), filepath.Join(filepath.Dir(sh), "..", "usr", "bin")} {
				if has(dir) {
					t.Setenv("PATH", strings.Join(slices.Insert(path, i, dir), string(os.PathListSeparator)))
					break
				}
			}
		}
		all["sh"] = run(view.KindLinux)
	}
	return all
}

// The real shells of this computer do what the scripts want of them.
func TestFullScripts(t *testing.T) {
	for shell, do := range realShells(t) {
		if got := do(echoScript(time.Minute), echoPower(time.Minute), false); got.exit != quickExit || string(got.out) != "some\x00data\r\n\xff" {
			t.Errorf("%s: data: %d, %q, %q", shell, got.exit, got.out, got.errs)
		}
		begin := time.Now()
		if got := do(loadScript("MARK", 8<<20, time.Second), loadPower("MARK", 8<<20, time.Second), true); got.exit != quickExit || string(got.out) != "MARK\n" || time.Since(begin) < time.Second {
			t.Errorf("%s: load: %d, %q, %q after %v", shell, got.exit, got.out, got.errs, time.Since(begin))
		}
		if got := do(linesScript("MARK", 2, "0"), linesPower("MARK", 2, 0), true); got.exit != quickExit || string(got.out) != linesOf("MARK", 2) {
			t.Errorf("%s: cut: %d, %.300q, %q", shell, got.exit, got.out, got.errs)
		}
		if shell == "sh" { // the other one sleeps
			if got := do(waitScript("MARK"), "", false); got.exit != 9 || string(got.out) != "MARK\n" {
				t.Errorf("%s: stop: %d, %q, %q", shell, got.exit, got.out, got.errs)
			}
		}
	}
	// These go through more shells in quotes.
	small := view.Amount{CPU: 2000, Mem: 1 << 30}
	for _, s := range []string{loadScript("m", 1, time.Second), limitScript("m", "/sys/fs/cgroup", small, 15, 60)} {
		if strings.ContainsAny(s, `'\`) {
			t.Errorf("it cannot stand in quotes: %s", s)
		}
	}
}

// standIns are programs of a Linux machine, as scripts in a folder that comes first in PATH.
func standIns(t *testing.T, programs map[string]string) (dir string) {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("there is no sh on this computer")
	}
	dir = t.TempDir()
	for name, text := range programs {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\necho \""+name+" $*\" >>\"$STANDS/asked\"\n"+text+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("STANDS", filepath.ToSlash(dir))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

// The script of the step container, with a docker that runs it here, and files in the place of those of the kernel.
func TestFullContainerScript(t *testing.T) {
	size := view.Amount{CPU: 2000, Mem: 8 << 20}
	for name, c := range map[string]struct {
		image, max, killed string // whether the image is there, what the kernel has in the end, and how the process ends
		result, why        string
		tail               bool // something has asked for memory
	}{
		"good":               {"exit 0", "8388608", "echo oom_kill 1 >\"$STANDS/memory.events\"; kill -9 $$", "", "", true},
		"killed by somebody": {"exit 0", "8388608", "kill -9 $$", testFailed, "a process that asks for twice the memory was killed, but not", true},
		"no limit":           {"exit 0", "max", "exit 0", testFailed, "the limits of the seat did not come within 2 s", false},
		"it is not killed":   {"exit 0", "8388608", "cat >/dev/null", testFailed, "a process that asks for twice the memory was not killed: exit code 0", true},
		"no image":           {"echo Error response from daemon: No such image: x >&2; exit 1", "", "", testSkipped, "its image is not there", false},
		"docker is away":     {"echo Cannot connect to the Docker daemon >&2; exit 1", "", "", testFailed, "exit code 89, not 7", false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := standIns(t, map[string]string{
				"docker": "if [ $1 = image ]; then " + c.image + "; fi\nwhile [ \"$1\" != -c ]; do shift; done; exec sh -c \"$2\"",
				"tail":   c.killed,
			})
			write := func(name, text string) {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(text+"\n"), 0o600); err != nil {
					t.Error(err)
				}
			}
			write("memory.events", "low 0\noom_kill 0")
			write("cpu.max", "max 100000")
			write("memory.max", "max")
			late := time.AfterFunc(300*time.Millisecond, func() { // the agent needs a moment
				write("memory.max", c.max)
				write("cpu.max", "200000 100000")
			})
			defer late.Stop()
			script := boxScript("MARK", "j7", "dmc-j7-limit", anImage, limitScript("MARK", filepath.ToSlash(dir), size, 2, 6))
			got := realShells(t)["sh"](script, "", true)
			v := judgeBox("MARK", anImage, 2, got, "")
			if v.result != c.result || !strings.HasPrefix(v.why, c.why) {
				t.Errorf("%+v: %d, %s, %s", v, got.exit, got.out, got.errs)
			}
			b, _ := os.ReadFile(filepath.Join(dir, "asked"))
			asked := string(b)
			if strings.Contains("\n"+asked, "\ntail ") != c.tail || strings.Contains(asked, "docker pull") || strings.Contains(asked, "prune") {
				t.Errorf("asked: %s", asked)
			}
			run := "docker run --rm -i --pull never --network none --label dmc.job=j7 --label dmc.test=j7 --name dmc-j7-limit " + anImage + " sh -c "
			if (c.max != "") != strings.Contains(asked, run) || strings.Contains(asked, "--memory") || strings.Contains(asked, "--cpus") {
				t.Errorf("asked: %s", asked)
			}
		})
	}

	// Whoever has sent it is gone: it ends at once, and not only after its own time.
	dir := standIns(t, map[string]string{"docker": "[ $1 = image ] && exit 0\nwhile [ \"$1\" != -c ]; do shift; done; exec sh -c \"$2\""})
	begin := time.Now()
	got := realShells(t)["sh"](boxScript("MARK", "j7", "n", anImage, limitScript("MARK", filepath.ToSlash(dir), size, 20, 6)), "", false)
	if got.exit != 92 || time.Since(begin) > 5*time.Second {
		t.Errorf("%d after %v: %s", got.exit, time.Since(begin), got.errs)
	}
}

// What is left is named. The unit in which the question runs is not, and neither is a job whose number only begins like this one.
func TestFullCleanScript(t *testing.T) {
	for name, c := range map[string]struct{ docker, units, want string }{
		"nothing":   {"", "echo dmc-dmc-j7-sclean.service loaded active running dmc: a command", ""},
		"both":      {"echo dmc-j7-limit; echo other", "echo dmc-dmc-j7.service loaded active; echo dmc-dmc-j7-sclean.service loaded", "dmc-j7-limit other dmc-dmc-j7.service"},
		"it goes":   {"[ -e \"$STANDS/gone\" ] || echo dmc-j7-limit; echo >\"$STANDS/gone\"", "", ""},
		"slowly":    {"sleep 3; echo dmc-j7-limit", "", "dmc-j7-limit"}, // it is named before nobody waits any more
		"no units":  {"", "echo Failed to connect to bus >&2; exit 1", "88"},
		"no docker": {"exit 1", "", "89"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := standIns(t, map[string]string{"docker": c.docker, "systemctl": c.units})
			begin := time.Now()
			got := realShells(t)["sh"](leftScript("MARK", "j7", "dmc-dmc-j7", "dmc-dmc-j7-sclean.service", true, true, 3*time.Second), "", false)
			if long := time.Since(begin); long > 8*time.Second {
				t.Errorf("it took %v", long)
			}
			said := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(got.out)), "MARK left"))
			if got.exit != quickExit {
				said = fmt.Sprint(got.exit)
			}
			b, _ := os.ReadFile(filepath.Join(dir, "asked"))
			if said != c.want || !strings.Contains(string(b), "docker ps -a --filter label=dmc.job=j7 --format {{.Names}}\n") || strings.Contains(string(b), "docker rm") {
				t.Errorf("%q, %s\n%s", said, got.errs, b)
			}
			if got.exit == quickExit && !strings.Contains(string(b), "systemctl --user list-units --all --plain --no-legend dmc-dmc-j7.* dmc-dmc-j7-*\n") {
				t.Errorf("%s", b)
			}
		})
	}
}

// The unit in which the load works where there is no dmc-agent.
func TestFullUnitScript(t *testing.T) {
	// systemd makes one $ of two in the words of a service.
	const run = "while [ \"$1\" != -- ]; do shift; done; exec \"$2\" \"$3\" \"$(printf %s \"$4\" | sed \"s/[$][$]/$/g\")\""
	unit := func() string {
		return inUnit("MARK", "dmc-dmc-j7", loadScript("MARK", 1<<20, time.Second), fullSize, 50*time.Second)
	}
	dir := standIns(t, map[string]string{"systemd-run": run})
	got := realShells(t)["sh"](unit(), "", true)
	b, _ := os.ReadFile(filepath.Join(dir, "asked"))
	want := "systemd-run --user --quiet --wait --pipe --collect --unit=dmc-dmc-j7 -p RuntimeMaxSec=50 -p TimeoutStopSec=5 -p CPUQuota=200% -p MemoryMax=1073741824 -p MemorySwapMax=0 -- /bin/sh -c "
	if got.exit != quickExit || string(got.out) != "MARK\n" || !strings.HasPrefix(string(b), want) {
		t.Errorf("%d, %q, %s\n%s", got.exit, got.out, got.errs, b)
	}

	// Whoever has sent it is gone.
	begin := time.Now()
	if got = realShells(t)["sh"](inUnit("MARK", "u", "sleep 6; exit 7", fullSize, 50*time.Second), "", false); got.exit == quickExit || len(got.errs) > 0 || time.Since(begin) > 5*time.Second {
		t.Errorf("%d after %v: %s", got.exit, time.Since(begin), got.errs)
	}

	standIns(t, map[string]string{"systemd-run": run})
	if got = realShells(t)["sh"](strings.Replace(unit(), "command -v systemd-run", "command -v no-such-program", 1), "", true); got.exit != 0 || string(got.out) != "MARK no-systemd\n" {
		t.Errorf("%d, %q", got.exit, got.out)
	}
}

// The lines of the README are what this dmc understands.
func TestFullInTheReadme(t *testing.T) {
	text, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	some := 0
	for line := range strings.Lines(string(text)) {
		if !strings.HasPrefix(line, "dmc test") {
			continue
		}
		some++
		line, _, _ = strings.Cut(strings.Replace(line, "<digest>", aDigest, 1), "#")
		inFullHouse(t)
		if out, errs, code := main(strings.Fields(line)[1:]...); code != 0 && code != 75 {
			t.Errorf("%s: code %d\n%s%s", line, code, out, errs)
		}
	}
	if some != 3 {
		t.Errorf("%d lines", some)
	}
}
