package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

func (d *desk) state(name string) string { return filepath.Join(d.dir, "state", name) }

// The stored state is damaged in several ways. The controller does not go on by itself, because the seats in it are not known any more.
// With --new-state it does, with an empty queue, and never gives an ID a second time.
func TestADamagedState(t *testing.T) {
	t.Parallel()
	for name, spoil := range map[string]func(b []byte) []byte{
		"half of it": func(b []byte) []byte { return b[:len(b)/2] },
		"zeros":      func(b []byte) []byte { return make([]byte, len(b)) },
		"gone":       func([]byte) []byte { return nil },
		"the queue in it": func(b []byte) []byte {
			var s map[string]any
			if err := json.Unmarshal(b, &s); err != nil {
				t.Fatal(err)
			}
			s["sched"] = map[string]any{"Format": s["sched"].(map[string]any)["Format"], "Leases": []any{nil}}
			b, _ = json.Marshal(s)
			return b
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := newDesk(t)
			first := d.controller()
			d.fleet()
			const job = " --project shop --desc Smoke --cpus 2 --mem 2g"
			d.do("run --name works"+job+" -- "+dmc+" version", 0)
			d.ended("j1", view.ResultFinished)
			seat := d.do("lease --name seat"+job, 0)
			d.queue() // the lines of the history are written after the answer, and before the next connection is taken
			first.kill()
			b, err := os.ReadFile(d.state("state.json"))
			if err != nil {
				t.Fatal(err)
			}
			if b = spoil(b); b == nil {
				os.Remove(d.state("state.json"))
			} else if err := os.WriteFile(d.state("state.json"), b, 0o600); err != nil {
				t.Fatal(err)
			}

			if _, errs, code := d.run(d.serve()...); code != 69 || !strings.Contains(errs, "--new-state") {
				t.Fatalf("a damaged state: code %d, %q", code, errs)
			}
			p := d.start(d.serve("--new-state")...)
			d.until("it starts with an empty queue", func() string {
				if strings.Contains(p.text(), "listens on") {
					return ""
				}
				return "it has said: " + p.text()
			})
			if a := d.queue(); len(a.Running)+len(a.Waiting) != 0 {
				t.Errorf("not empty: %+v", a)
			}
			if kept, err := os.ReadFile(d.state("state-damaged.json")); b != nil && (err != nil || string(kept) != string(b)) {
				t.Errorf("what was left of the state is not kept: %v", err)
			}
			d.do("release "+seat, 4)
			d.allOpen()
			if next := d.do("lease --name seat"+job, 0); next == "j1" || next == seat || next == "" {
				t.Errorf("the next job is %q, after j1 and %s", next, seat)
			}
			d.do("history", 0, "works") // it was written before
		})
	}
}

// The state is damaged a second time. What is left of it then is kept too, in the place of what was left the first time.
func TestASecondDamage(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.controller().kill()
	var rests []string
	for _, name := range []string{"first", "second"} {
		p := d.start(d.serve("--new-state")...) // a state that is whole is used all the same
		d.until("it listens", func() string {
			if strings.Contains(p.text(), "listens on") {
				return ""
			}
			return "it has said: " + p.text()
		})
		d.do("lease --wait 0 --name "+name+" --project shop --desc Smoke --cpus 2 --mem 2g", 75)
		p.kill()
		b, err := os.ReadFile(d.state("state.json"))
		if err != nil || !strings.Contains(string(b), name) {
			t.Fatalf("the job %s is not stored: %v\n%s", name, err, b)
		}
		rests = append(rests, string(b[:len(b)-10]))
		if err := os.WriteFile(d.state("state.json"), b[:len(b)-10], 0o600); err != nil {
			t.Fatal(err)
		}
		if _, errs, code := d.run(d.serve()...); code != 69 || !strings.Contains(errs, "--new-state") {
			t.Fatalf("the %s damage: code %d, %q", name, code, errs)
		}
	}
	p := d.start(d.serve("--new-state")...)
	d.until("it listens again", func() string {
		if strings.Contains(p.text(), "listens on") {
			return ""
		}
		return "it has said: " + p.text()
	})
	if kept, err := os.ReadFile(d.state("state-damaged.json")); err != nil || string(kept) != rests[1] {
		t.Errorf("not what was left the second time: %v; the first one: %v", err, string(kept) == rests[0])
	}
}

// The state cannot be stored for a while. Nobody gets a seat meanwhile, everybody can look, the work goes on, and all is well again soon
// after the disk is.
func TestTheDiskFails(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.controller()
	d.fleet()
	works := d.job("works", "--cpus 2 --mem 2g")
	d.begins("works")

	// A folder where the new state is written, before it takes the place of the old one: neither system can put a file there.
	if err := os.MkdirAll(filepath.Join(d.state("state.tmp"), "in-the-way"), 0o700); err != nil {
		t.Fatal(err)
	}
	d.do("pause win-1", 69, "cannot store")
	d.do("queue", 0, "The controller has a problem: cannot store")
	waits := d.job("waits", "--cpus 2 --mem 2g")
	d.until("the one who asks hears why", func() string {
		if strings.Contains(waits.text(), "the controller cannot do it now: cannot store") {
			return ""
		}
		return "it has said: " + waits.text()
	})
	if a := d.queue(); a.Machines[0].Paused || len(a.Running) != 1 || len(a.Waiting) != 0 {
		t.Errorf("something has happened that is not stored: %+v", a)
	}

	if err := os.RemoveAll(d.state("state.tmp")); err != nil {
		t.Fatal(err)
	}
	d.begins("waits")
	if a := d.queue(); a.Controller.Trouble != "" {
		t.Errorf("the trouble stays: %s", a.Controller.Trouble)
	}
	for label, p := range map[string]*process{"works": works, "waits": waits} {
		d.end(label, 0)
		p.ends(0, "started=yes state=released exit=0 code=0")
		d.ended(p.id(), view.ResultFinished)
	}
}
