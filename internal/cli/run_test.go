package cli

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// outside is a test that does not run in a seat itself.
func outside(t *testing.T) {
	for _, name := range []string{"DMC_JOB", "DMC_RUNNER"} {
		t.Setenv(name, "") // Setenv puts the old value back
		os.Unsetenv(name)
	}
}

const good = "--project shop --name e2e --desc Smoke --cpus 1.5 --mem 6g "

func TestWrongRuns(t *testing.T) {
	outside(t)
	l := with(t, says(wire.Answer{}))
	for args, want := range map[string]string{
		"run": "missing: --project, --name, --desc, --cpus and --mem (or --size)",
		"run --project shop --name a --desc b --cpus 2 -- x": "missing: --mem.",
		"run " + good + "--important -- x":                   "--reason, which --important needs",
		"run " + good + "--reason haste -- x":                "--reason goes with --important",
		"run " + good + "--size m -- x":                      "not both",
		"run " + good + "make test":                          "put the command behind --, as in dmc run ... -- make test",
		"run --projct shop --name x --desc a --cpus 2":       "there is no flag --projct; did you mean --project?",
		"run --cpus eight --mem 2g make":                     "write threads as",
		"run " + good + "--cpu 8 -- x":                       "there is no flag --cpu; did you mean --cpus?",
		"run " + good + "--cpus max -- x":                    "not in this version",
		"run " + good + "--mem max -- x":                     "not in this version",
		"run " + good + "--mem-soft 4g -- x":                 "not in this version",
		"run " + good + "--mem 6 -- x":                       "say the unit: 6g for GiB",
		"run " + good + "--mem 6t -- x":                      "write memory as",
		"run " + good + "--cpus 0 -- x":                      "above zero",
		"run " + good + "--cpus 0.0001 -- x":                 "write threads as",
		"run " + good + "--wait 9 -- x":                      "write a time as",
		"run --ticket j1 --lease j2 -- x":                    "do not go together",
		"run --ticket j1 --cpus 2 -- x":                      "--cpus does not go with --ticket",
		"run --ticket= -- x":                                 "--ticket needs the ID",
		"run " + good + "--":                                 "", // what package run says about a command that is not there
		"run " + good + "-- dmc-no-such-program-x":           "dmc-no-such-program-x",
	} {
		out, errs, code := main(strings.Fields(args)...)
		if code < 125 || code > 127 || out != "DMC_RESULT id=none started=no state=refused exit=none code=2\n" || !strings.Contains(errs, want) {
			t.Errorf("%s: code %d, %q, %q", args, code, out, errs)
		}
	}
	for args, want := range map[string]string{
		"lease":                          "missing: --project",
		"lease " + good + "--ticket j1":  "there is no flag --ticket",
		"lease " + good + "--mem-min 1g": "not in this version",
		"wait":                           "<id> is missing",
		"wait j1 --wait -1s":             "at least 0s",
	} {
		if out, errs, code := main(strings.Fields(args)...); code != 2 || out != "" || !strings.Contains(errs, want) {
			t.Errorf("%s: code %d, %q, %q", args, code, out, errs)
		}
	}
	if l.asked != nil {
		t.Errorf("the controller was asked: %q", l.asked)
	}
}

func TestSizes(t *testing.T) {
	for text, want := range map[string]int64{"8": 8000, "1.5": 1500, "0.125": 125} {
		if got, err := readCPUs(text); got != want || err != nil {
			t.Errorf("--cpus %s: %d, %v", text, got, err)
		}
	}
	for text, want := range map[string]int64{"6g": 6 << 30, "1.5G": 3 << 29, "1536m": 1536 << 20} {
		if got, err := readMem(text); got != want || err != nil {
			t.Errorf("--mem %s: %d, %v", text, got, err)
		}
	}
	for _, text := range []string{"", "-1", "1e3", "g", "999999999999g", "6gb", "0g"} {
		if got, err := readMem(text); err == nil {
			t.Errorf("--mem %s: %d", text, got)
		}
	}
}

func TestWhatIsSubmitted(t *testing.T) {
	outside(t)
	l := with(t, says(wire.Answer{Code: 3, Reason: "no runner has the label kvm"}))
	args := strings.Fields("lease " + good + "--need docker,kvm --need lab --runner auto --important --reason haste --container db --compose-project shop-ci --wait 0")
	if _, errs, code := main(args...); code != 3 || !strings.Contains(errs, "no runner has the label kvm") {
		t.Fatalf("code %d, %q", code, errs)
	}
	var got wire.Submit
	kind, body, _ := strings.Cut(l.asked[0], " ")
	if err := json.Unmarshal([]byte(body), &got); err != nil || kind != wire.KindSubmit || got.Key == "" {
		t.Fatalf("%v: %s", err, l.asked[0])
	}
	got.Key = ""
	is, _ := json.Marshal(got)
	want, _ := json.Marshal(wire.Submit{Project: "shop", Name: "e2e", Description: "Smoke", Important: true, Reason: "haste", Asked: view.Amount{CPU: 1500, Mem: 6 << 30},
		Need: []string{"docker", "kvm", "lab"}, Containers: []string{"db"}, Compose: "shop-ci"})
	if string(is) != string(want) {
		t.Errorf("got  %s\nwant %s", is, want)
	}
	if l.who == "" {
		t.Error("a command that waits needs a name, or its seat has no holder")
	}
}

func TestASeatForALease(t *testing.T) {
	outside(t)
	j := view.Job{ID: "j7", Project: "shop", Name: "e2e", Phase: view.PhaseGranted}
	with(t, says(wire.Answer{Job: &j, Seat: &wire.Seat{ID: "j7", Project: "shop", Runner: "linux-1", Machine: "linux-1", SSH: "linux-1", Given: view.Amount{CPU: 1500, Mem: 6 << 30}, Why: "linux-1 fits"}}))
	for _, args := range []string{"lease " + good, "wait j7 --wait 9m"} {
		out, errs, code := main(strings.Fields(args)...)
		if code != 0 || !strings.HasPrefix(out, "JOB=j7\n") || !strings.Contains(out, "MACHINE=linux-1\n") {
			t.Errorf("%s: code %d, %q, %q", args, code, out, errs)
		}
	}
}

func TestRunnerHere(t *testing.T) {
	outside(t)
	_, a := example(t, "job.json")
	find := func(machine string, inWSL bool) (string, error) {
		with(t, says(pack(a)))
		d, _ := newDesk()
		d.conf.Machine = machine
		return here(d, inWSL)
	}
	for _, c := range []struct {
		machine string
		inWSL   bool
		want    string
	}{{"win-1", false, "win-1"}, {"win-1", true, "wsl"}, {"win-1/wsl", true, "wsl"}, {"linux-1", false, "linux-1"}} {
		if got, err := find(c.machine, c.inWSL); got != c.want || err != nil {
			t.Errorf("%s, in WSL %v: %q, %v", c.machine, c.inWSL, got, err)
		}
	}
	fails := func(machine string, code int, want string) {
		t.Helper()
		_, err := find(machine, false)
		var f *failure
		if !errors.As(err, &f) || f.code != code || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %d and %q", machine, err, code, want)
		}
	}
	fails("laptop", 3, "knows no machine \"laptop\"")
	a.Runners = append(a.Runners[1:], view.Runner{Name: "linux-2", Machine: "linux-1"})
	fails("win-1", 3, "there is no runner on win-1")
	fails("linux-1", 2, "name one of linux-1, linux-2")

	// The code of what went wrong is in the last line, not always 2.
	program, err := exec.LookPath("go")
	if err != nil {
		if program, err = exec.LookPath("sh"); err != nil {
			t.Skip("no program to run")
		}
	}
	args := append(strings.Fields("run "+good+"--runner here --"), program)
	a.Runners = nil // in WSL another one than that of win-1 would be meant
	with(t, says(pack(a)))
	if out, _, code := main(args...); code != 125 || !strings.HasSuffix(out, "started=no state=refused exit=none code=3\n") {
		t.Errorf("no runner here: code %d, %q", code, out)
	}
	l := with(t, func(string, []byte) (wire.Answer, error) { return wire.Answer{}, link.ErrAway })
	l.state = link.State{Exit: 255}
	if out, _, code := main(args...); code != 125 || !strings.HasSuffix(out, "exit=none code=69\n") {
		t.Errorf("no controller: code %d, %q", code, out)
	}
}

// A signal while --runner here still asks: the last line comes all the same.
func TestStoppedWhileAskingForHere(t *testing.T) {
	outside(t)
	program, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	old := signals
	defer func() { signals = old }()
	synctest.Test(t, func(t *testing.T) {
		stop := make(chan os.Signal, 1)
		signals = func() <-chan os.Signal { return stop }
		l := with(t, func(string, []byte) (wire.Answer, error) {
			time.AfterFunc(3*time.Second, func() { stop <- os.Interrupt })
			return wire.Answer{}, errSilent
		})
		start := time.Now()
		out, errs, code := main(append(strings.Fields("run "+good+"--runner here --"), program)...)
		if code != 125 || out != "DMC_RESULT id=none started=no state=refused exit=none code=69\n" || !strings.Contains(errs, "stopped before") {
			t.Errorf("code %d, %q, %q", code, out, errs)
		}
		if took := time.Since(start); took != 3*time.Second || len(l.asked) != 1 {
			t.Errorf("after %v, asked %q", took, l.asked)
		}
	})
}
