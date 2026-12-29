package cli

import (
	"encoding/json"
	"os"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// What dmc stop may say and give back when somebody is, or was, connected to what it ends, and when it may not end it or cannot.
func TestStopAndTheSeat(t *testing.T) {
	const (
		one   = `f{"project":"shop","job":"j1","state":"running"}`
		stepA = `f{"project":"shop","job":"j1","step":"sa","state":"running"}`
		held  = `s{"what":"running","asked":1,"held":true}`
	)
	outside(t)
	for name, c := range map[string]struct {
		list     string
		stop     []string
		right    wire.Answer   // to the question whether it may
		busy     bool          // somebody works in the seat
		within   time.Duration // for the end
		code     int
		words    string
		releases int // -1: many
		text     string
		not      string
	}{
		"the caller goes in the meantime": {list: one, stop: []string{held, `s{"what":"ended","exit":137}`}, words: "stop", releases: 1, text: "kept for 7 days: dmc attach j1", not: "has its output"},
		"the caller was faster":           {list: one, stop: []string{held, `s{"what":"lost","past":true,"exit":3}`}, words: "stop", text: "has its output, and gives the seat back", not: "7 days"},
		// The script that sends them goes on: it has the seat, and nothing here ends it.
		"a step of a script that lives": {list: stepA, stop: []string{held, `s{"what":"ended","exit":137,"held":true}`}, busy: true, code: 5, words: "stopsa", releases: -1,
			text: "End it where it was typed", not: "gives the seat back"},
		"it does not end":        {list: one, stop: []string{`s{"what":"running","asked":1}`}, within: 300 * time.Millisecond, code: 75, words: "stop", text: "has not ended yet\ndmc: j1 keeps its seat", not: "7 days"},
		"a key of another one":   {list: one, right: wire.Answer{Code: 3, Reason: "this key speaks only for win-1"}, code: 3, text: "nothing was ended: this key speaks only for win-1"},
		"a key that may look":    {list: one, right: wire.Answer{Code: 2, Reason: "the role view may not send"}, code: 3, text: "nothing was ended: the role view may not send"},
		"the seat has gone":      {list: one, stop: []string{`s{"what":"ended","exit":3}`}, right: wire.Answer{Code: 4, Reason: "j1 has ended"}, words: "stop", releases: 1, text: "ended with exit code 3"},
		"the controller is lazy": {list: one, right: wire.Answer{Code: 69, Reason: "cannot store"}, code: 69, text: "cannot store"},
	} {
		t.Run(name, func(t *testing.T) {
			j := &view.Job{ID: "j1", Project: "shop", Phase: view.PhaseRunning, Runner: "win-2", Machine: "win-2", From: "linux-1"}
			releases, look := 0, farAway(map[string]*view.Job{"j1": j})
			l := with(t, func(kind string, body []byte) (wire.Answer, error) {
				switch kind {
				case wire.KindDone:
					var d wire.Done
					if json.Unmarshal(body, &d); d.ID != "j1" || d.Step == "" || d.Exit != nil {
						t.Errorf("this can change something: %s", body)
					}
					return c.right, nil
				case wire.KindRelease:
					if releases++; c.busy {
						return wire.Answer{Code: 5, Reason: "a command still works in j1"}, nil
					}
					return wire.Answer{Job: &view.Job{ID: "j1", Phase: view.PhaseEnded}}, nil
				}
				a, err := look(kind, body)
				var v view.Answer
				json.Unmarshal(a.View, &v)
				v.Controller.Times = map[string]int64{"holder_lost": 1}
				return pack(&v), err
			})
			far := onWin2(t, map[string][]string{"list": {c.list, listed}, c.words: c.stop})
			if c.within > 0 {
				usual := stopTime
				stopTime = c.within
				defer func() { stopTime = usual }()
			}
			out, errs, code := main("stop", "j1")
			if code != c.code || out != "" || !strings.Contains(errs, c.text) || c.not != "" && strings.Contains(errs, c.not) {
				t.Errorf("code %d, %q\n%s", code, out, errs)
			}
			if words := strings.Fields(far.words() + " -"); words[0] != c.words && !(c.words == "" && words[0] == "-") {
				t.Errorf("over there came %q", words)
			}
			if c.releases >= 0 && releases != c.releases || c.releases < 0 && releases < 3 {
				t.Errorf("%d times a release", releases)
			}
			if l.who == "" {
				t.Error("the controller refuses a command without a name")
			}
		})
	}
}

// Windows and the WSL in it are one computer: what one has sent the other can come back to.
func TestAttachFromTheSameComputer(t *testing.T) {
	outside(t)
	for from, says := range map[string]string{"win-1/wsl": "win-2 has nothing of j1", "win-1": "win-2 has nothing of j1", "win-2/wsl": "was sent from win-2/wsl: type this there"} {
		look := farAway(map[string]*view.Job{"j1": {ID: "j1", Project: "shop", Phase: view.PhaseRunning, Runner: "win-2", Machine: "win-2", From: from}})
		with(t, func(kind string, body []byte) (wire.Answer, error) {
			a, err := look(kind, body)
			var v view.Answer
			json.Unmarshal(a.View, &v)
			v.Machines = append(v.Machines, view.Machine{Name: "win-1/wsl", Kind: view.KindWSL, Parent: "win-1"})
			return pack(&v), err
		})
		onWin2(t, map[string][]string{"list": {listed}})
		out, errs, code := main("attach", "j1")
		if code != 125 || !strings.Contains(out, " code=3") || !strings.Contains(errs, says) {
			t.Errorf("from %s: code %d, %q, %q", from, code, out, errs)
		}
		if strings.Contains(says, "nothing of") && !strings.Contains(errs, "it has not started there yet: then type this again") {
			t.Errorf("%q", errs)
		}
	}
}

// A signal while the controller is still asked. The job goes on, and the person hears how to end it.
func TestAttachStoppedWhileAsking(t *testing.T) {
	outside(t)
	old := signals
	defer func() { signals = old }()
	for sig, want := range map[os.Signal]int{os.Interrupt: 130, syscall.SIGTERM: 143} {
		synctest.Test(t, func(t *testing.T) {
			stop := make(chan os.Signal, 1)
			signals = func() <-chan os.Signal { return stop }
			with(t, func(string, []byte) (wire.Answer, error) {
				time.AfterFunc(3*time.Second, func() { stop <- sig })
				return wire.Answer{}, errSilent
			})
			out, errs, code := main("attach", "j1")
			if code != want || out != "DMC_RESULT id=j1 started=yes state=running exit=none code=69\n" || !strings.Contains(errs, "To end it: dmc stop j1") {
				t.Errorf("code %d, %q, %q", code, out, errs)
			}
		})
	}
}
