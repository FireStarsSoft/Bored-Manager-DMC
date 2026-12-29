package e2e

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// agentStop is dmc-agent stop, typed at the computer over there.
func (c *place) agentStop(args ...string) (text string, code int) {
	c.Helper()
	ctx, stop := context.WithTimeout(context.Background(), time.Minute)
	defer stop()
	cmd := c.command(ctx, append([]string{"stop"}, args...)...)
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil {
		c.Fatal(err)
	}
	return string(out), cmd.ProcessState.ExitCode()
}

// connected waits until somebody is connected to the only command there.
func (c *place) connected() {
	c.Helper()
	c.until("somebody to be connected", func() string {
		found, _ := filepath.Glob(filepath.Join(c.dir, "home", "dmc-jobs", ".dmc", "test-*", "job.json"))
		var r struct{ Cut time.Time }
		if text, err := os.ReadFile(found[0]); err != nil || json.Unmarshal(text, &r) != nil || !r.Cut.IsZero() {
			return "the record says that nobody is"
		}
		return ""
	})
}

func (p *process) says(parts ...string) {
	p.d.Helper()
	p.code()
	for _, part := range parts {
		if all := p.out.String() + p.text(); !strings.Contains(all, part) {
			p.d.Errorf("%q is missing in:\n%s", part, all)
		}
	}
}

// dmc run is killed. While the controller takes it for one that is still there nobody gets its place, and then somebody does: with all of the
// output, the true exit code, and the seat goes back.
func TestAttachThere(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	c := d.there()
	p := c.goes(append([]string{"--there"}, d.work("left")...)...)
	id := p.id()
	d.begins("left")
	other := c.dmc("attach", id)
	other.ends(125, "started=yes state=running exit=none code=5")
	other.says("dmc stop " + id)
	p.kill()
	b := c.dmc("attach", id)
	d.until("it to be there", func() string {
		if !strings.Contains(b.text(), "from its beginning") {
			return "it has said: " + b.text()
		}
		return ""
	})
	c.connected()
	c.cutThere()
	d.until("the line", func() string {
		if !strings.Contains(b.text(), "the line is up again") {
			return "it has said: " + b.text()
		}
		return ""
	})
	d.end("left", 7)
	b.ends(7, "id="+id+" started=yes state=released exit=7 code=0")
	b.says("the work is done")
	d.ended(id, view.ResultFailed)
	c.keeps("")

	b = c.dmc("attach", id)
	b.ends(125, "started=yes state=released exit=7 code=4")
	b.says("was fetched before")
}

// The session with the script is gone, with all that it had started. Its first step is done, and the second runs.
func TestAttachStepsThere(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	c := d.there()
	p := c.goes("--", d.self(), "stand-steps", dmc, d.self(), d.dir, c.project, "one", "two", "three")
	id := p.id()
	d.begins("one")
	d.end("one", 4)
	d.begins("two")
	killAll(t, p.cmd.Process.Pid)
	b := c.dmc("attach", id)
	time.Sleep(time.Second)
	d.end("two", 0)
	b.ends(76, "id="+id+" started=yes state=lost exit=none code=76")
	b.says("step 1 of 2 of "+id+" has ended with exit code 4", "step 2 of 2 of "+id+" has ended with exit code 0", "the work is done", "what comes after them was not done")
	d.until("the seat to be free", func() string {
		if j := d.find(id); j.Phase != view.PhaseEnded {
			return j.Phase
		}
		return ""
	})
	if _, yes := d.began("three"); yes {
		t.Error("something has started the third one")
	}
	c.keeps("")
}

func TestStopThere(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	c := d.there()
	// Somebody is connected, and stays that: once with dmc stop, once with the word of the person over there.
	for label, stop := range map[string]func(id string) (string, int){
		"first":  func(id string) (string, int) { s := c.dmc("stop", id); s.code(); return s.text(), s.code() },
		"second": func(id string) (string, int) { return c.agentStop(id) },
	} {
		p := c.goes(append([]string{"--there"}, d.work(label)...)...)
		id := p.id()
		d.begins(label)
		text, code := stop(id)
		if code != 0 || !strings.Contains(text, id+" has ended with exit code ") {
			t.Errorf("%s: code %d, %s", label, code, text)
		}
		if code := p.code(); code == 0 || code == 125 || !strings.Contains(p.out.String(), "started=yes state=released exit=") || !strings.Contains(p.out.String(), " code=0") {
			t.Errorf("%s: code %d: %s\n%s", label, code, p.out.String(), p.text())
		}
		p.says("somebody has typed dmc stop")
		d.ended(id, view.ResultFailed)
		c.keeps("")
	}

	// Nobody is: the seat goes back as soon as the controller lets it, and the output waits for who wants it.
	p := c.goes(append([]string{"--there"}, d.work("alone")...)...)
	id := p.id()
	d.begins("alone")
	p.kill()
	s := c.dmc("stop", id)
	if s.code() != 0 {
		t.Error("code ", s.code())
	}
	s.says(id+" has ended with exit code ", "dmc attach "+id)
	d.ended(id, view.ResultReleased)
	c.keeps("ended")
	b := c.dmc("attach", id)
	if code := b.code(); code == 0 || code == 125 || !strings.Contains(b.out.String(), "started=yes state=released exit=") {
		t.Errorf("code %d: %s\n%s", code, b.out.String(), b.text())
	}
	c.keeps("")
	if text, code := c.agentStop("j99"); code != 4 {
		t.Errorf("code %d, %s", code, text)
	}
}

// The way to the computer of a job is open to more keys than its seat. Who may not give that back ends nothing.
func TestStopThereWithoutTheRight(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.client("ci.toml", "linux-1", "--role", "ci", "--machine", "linux-1")
	d.client("view.toml", "win-1", "--role", "view")
	c := d.there()
	p := c.goes(append([]string{"--there"}, d.work("mine")...)...)
	id := p.id()
	d.begins("mine")
	for config, why := range map[string]string{"ci.toml": "this key speaks only for linux-1", "view.toml": "the role view may not send"} {
		s := c.dmcAs(config, "stop", id)
		if s.code() != 3 {
			t.Errorf("%s: code %d", config, s.code())
		}
		s.says("nothing was ended", why)
	}
	c.keeps("running")
	d.end("mine", 7)
	p.ends(7, "started=yes state=released exit=7 code=0")
	if strings.Contains(p.text(), "has to end") {
		t.Error(p.text())
	}
	c.keeps("") // its holder still writes for a moment
}

func TestAttachCtrlC(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	c := d.there()
	p := c.goes(append([]string{"--there"}, d.work("stays")...)...)
	id := p.id()
	d.begins("stays")
	p.kill()
	comes := func() *process {
		b := c.dmc("attach", id)
		d.until("it to be there", func() string {
			if !strings.Contains(b.text(), "from its beginning") {
				return "it has said: " + b.text()
			}
			return ""
		})
		c.connected()
		return b
	}
	b := comes()
	c.desk.write(filepath.Join("there", shut), "")
	c.cutThere()
	d.until("the note about the line", func() string {
		if !strings.Contains(b.text(), "goes on over there") {
			return "it has said: " + b.text()
		}
		return ""
	})
	if err := ctrlC(b.cmd); err != nil {
		d.end("stays", 0)
		t.Skip("there is no console: ", err)
	}
	b.ends(130, "started=yes state=running exit=none code=69")
	b.says("the line is down: " + id + " goes on and keeps its seat. To end it: dmc stop " + id)
	c.keeps("running")

	os.Remove(filepath.Join(c.dir, shut))
	b = comes()
	if err := ctrlC(b.cmd); err != nil {
		t.Fatal(err)
	}
	if code := b.code(); code == 0 || code == 125 || code == 130 && !strings.Contains(b.out.String(), "exit=130 code=0") || !strings.Contains(b.out.String(), "started=yes state=released exit=") {
		t.Errorf("code %d: %s\n%s", code, b.out.String(), b.text())
	}
	d.ended(id, view.ResultFailed)
	c.keeps("")
}
