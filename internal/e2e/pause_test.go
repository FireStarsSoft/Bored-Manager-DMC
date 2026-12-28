package e2e

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/host"
)

// The person at a computer pauses it: a job waits, one that runs goes on, and the computer is still measured. A restart of the agent, an ssh
// server that is silent and a file that is wrong do not open it. Only resume does.
func TestPauseAtTheComputer(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.patient()
	d.client("client.toml", "linux-1")
	c := d.computer("far")
	w := d.knows(c.key())
	d.controller()
	d.standDoor(w, "15m")
	ssh := d.echo("127.0.0.1:0")
	address := ssh.l.Addr().String()
	c.takesJobs(w, w.address, ssh.port)

	// Before the agent runs, the command says from when it counts.
	if out, errs, code := c.types("", "pause", "1h"); code != 0 || !strings.Contains(out, "The pause counts from its next start.") {
		t.Fatalf("pause without an agent: code %d, %s%s", code, out, errs)
	}
	p := c.begin("run")
	closed := func(what string, want ...string) {
		t.Helper()
		d.until(what, func() string {
			m := d.queue().Machines[0]
			if m.Refused != "" {
				t.Fatalf("%s: the controller refuses: %s", what, m.Refused)
			}
			why := ""
			if m.Closed != nil {
				why = m.Closed.Why
			}
			for _, part := range want {
				if !strings.Contains(why, part) {
					return "closed: " + why
				}
			}
			if len(want) == 0 && !m.Open {
				return "closed: " + why
			}
			return ""
		})
	}
	const paused, silent = "linux-1: paused at this computer until ", "the SSH server for jobs does not answer"
	closed("a pause from before the start", paused)
	d.again()
	if err := (conf.Pause{Until: time.Now().Add(3 * time.Second)}).Save(c.file("pause.json")); err != nil { // the command knows no such end
		t.Fatal(err)
	}
	closed("the time is over, and it opens by itself")
	if s := p.text(); !strings.Contains(s, "the time of the pause is over") {
		t.Error(s)
	}

	const small = "--runner linux-1 --cpus 0.1 --mem 64m"
	first := d.job("first", small)
	d.begins("first")
	for _, long := range []string{"1h", "8h"} { // the second one takes the place of the first
		if out, errs, code := c.types("", "pause", long); code != 0 || !strings.Contains(out, "The agent sees that within seconds.") {
			t.Fatalf("pause %s: code %d, %s%s", long, code, out, errs)
		}
	}
	f, err := conf.LoadPause(c.file("pause.json"), time.Now())
	if err != nil || f == nil || time.Until(f.Until) < 7*time.Hour {
		t.Fatalf("%+v, %v", f, err)
	}
	closed("it is paused", paused+host.Until(f.Until, time.Now()))
	second := d.job("second", small)
	d.until("the one who waits hears why", func() string {
		if s := second.text(); !strings.Contains(s, "paused at this computer until") {
			return "it has said: " + s
		}
		return ""
	})
	d.again()
	d.phase("j1", "running")
	if out, _, code := c.types("", "status"); code != 0 || !strings.Contains(out, "Jobs here: j1 of shop") || !strings.Contains(out, "Paused: no new job comes to this computer until "+host.Until(f.Until, time.Now())) {
		t.Errorf("status: code %d, %s", code, out)
	}
	if s := c.status(); !s.Paused || s.PausedUntil == nil || !s.PausedUntil.Equal(f.Until) || s.State != host.Up || s.Why != "" {
		t.Errorf("%+v", s)
	}

	ssh.l.Close()
	closed("both are said, in one trouble", paused, "; "+silent)
	d.again()
	d.echo(address)

	p.kill()
	p = c.begin("run")
	d.again()
	closed("after a restart of the agent", paused)

	if err := os.WriteFile(c.file("pause.json"), []byte(`{"until":"20`), 0o600); err != nil {
		t.Fatal(err)
	}
	closed("the file is wrong", "linux-1: paused at this computer, and the file of the pause is wrong")
	if s := p.text(); !strings.Contains(s, "cannot be used, so this computer counts as paused: "+c.file("pause.json")) {
		t.Error(s)
	}
	d.again()
	d.phase("j1", "running")
	if _, yes := d.began("second"); yes {
		t.Fatal("the second job has begun on a paused computer")
	}

	if out, errs, code := c.types("", "resume"); code != 0 || !strings.Contains(out, "The pause is over.") {
		t.Fatalf("resume: code %d, %s%s", code, out, errs)
	}
	d.begins("second")
	d.end("first", 0)
	d.end("second", 0)
	first.ends(0, "started=yes state=released exit=0 code=0")
	second.ends(0, "started=yes state=released exit=0 code=0")
}
