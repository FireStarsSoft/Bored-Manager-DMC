package e2e

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// From a real holder to everybody who looks: the agent of that computer reads what it writes, the seat stays while the command is held, all
// say how it stands and what would become of it, and the seat goes back when the computer has ended the command. The command is on the second
// of two drives, and that leaves the list in the middle. Not parallel, and with a small seat: the computer itself is measured, and other tests
// would leave no room on one with few threads.
func TestAHeldJobIsSeen(t *testing.T) {
	d := newDesk(t)
	c := d.realThere("job_suspend_after = \"6s\"\njob_end_after = \"15s\"\n", "one", "two")
	first := c.goes(append([]string{"--cpus", "0.1", "--mem", "64m", "--there", "--drive", "two"}, d.work("held")...)...)
	id := first.id()
	t.Cleanup(func() {
		if t.Failed() { // it can be suspended, and has files open here
			c.agentStop(id)
		}
	})
	if env := d.begins("held"); env["DMC_DRIVE"] != "two" {
		t.Errorf("%v", env)
	}
	stands := func(what string, good func(view.Job) bool, status func(host.Job) bool, text ...string) {
		t.Helper()
		d.until(what, func() string {
			if j := d.find(id); !good(j) {
				return fmt.Sprintf("the controller: %+v", j)
			}
			if s := c.status(); len(s.Jobs) != 1 || !status(s.Jobs[0]) {
				return fmt.Sprintf("the computer: %+v", s.Jobs)
			}
			return ""
		})
		for _, args := range [][]string{{"queue"}, {"job", id}} {
			if len(text) == 0 {
				break
			}
			if out, errs, code := d.run(args...); code != 0 || !strings.Contains(out, text[0]) {
				t.Errorf("%s: dmc %s: code %d, no %q in\n%s%s", what, args[0], code, text[0], out, errs)
			}
			text = text[1:]
		}
	}
	times := func(h *view.Held) bool {
		return h != nil && h.Suspend != nil && *h.Suspend == 6 && h.End != nil && *h.End == 15
	}

	stands("somebody is connected", func(j view.Job) bool {
		return j.Phase == view.PhaseRunning && times(j.Held) && j.Cut.IsZero() && len(j.Parts) == 1
	}, func(j host.Job) bool { return times(j.Held) && j.Cut.IsZero() })
	if out, _, code := d.run("job", id); code != 0 || !strings.Contains(out, "It runs on for 6 s, then it is suspended. It ends 15 s after that if nobody comes back") || !strings.Contains(out, "To End It         dmc stop "+id) {
		t.Errorf("code %d\n%s", code, out)
	}
	if out, errs, code := c.types("", "drive", "remove", "two"); code != 1 || !strings.Contains(out+errs, "At work on two: "+id+" of "+c.project) {
		t.Errorf("drive remove: code %d, %s%s", code, out, errs)
	}
	text, err := os.ReadFile(c.file("agent.toml")) // somebody at the terminal says yes
	if err != nil {
		t.Fatal(err)
	}
	front, _, _ := strings.Cut(string(text), "[[drive]]")
	c.lists(front, "one")

	was := time.Now()
	near := func(at time.Time, after time.Duration) bool { return at.Sub(was.Add(after)).Abs() < 4*time.Second }
	first.kill() // the caller
	stands("cut off", func(j view.Job) bool {
		return j.Phase == view.PhaseRunning && near(j.Cut, 0) && j.Suspends.Equal(j.Cut.Add(6*time.Second)) && j.Suspended.IsZero()
	}, func(j host.Job) bool { return near(j.Cut, 0) && !j.Suspends.IsZero() })
	stands("suspended", func(j view.Job) bool {
		return j.Phase == view.PhaseRunning && near(j.Cut, 0) && j.Suspends.IsZero() && near(j.Suspended, 6*time.Second) && j.Ends.After(j.Suspended.Add(14*time.Second)) // later when the time in the file is new
	}, func(j host.Job) bool { return !j.Suspended.IsZero() && !j.Ends.IsZero() }, "nobody is connected to it", "Suspended since ")
	for d.find(id).Phase != view.PhaseEnded && time.Since(was) < time.Minute {
		time.Sleep(200 * time.Millisecond)
	}
	d.ended(id, view.ResultReleased)
	if took := time.Since(was); took < 20*time.Second {
		t.Errorf("the seat went back after %v", took)
	}

	// The output is still there for who comes later, on a drive that is in no list.
	b := c.dmc("attach", id)
	b.says(id + " was ended after 15 s suspended, because nobody came back to it")
	if !strings.Contains(b.out.String(), "started=yes state=released") {
		t.Errorf("%s\n%s", b.out.String(), b.text())
	}
}

// realThere is a computer whose own agent reports to the controller, with these drives. more is for the front of its agent.toml.
func (d *desk) realThere(more string, drives ...string) *place {
	d.Helper()
	d.sshThere()
	d.patient()
	return d.thereAt(more, d.realDoor, drives...)
}

// thereAt is that after its first half: the configuration of the controller is there. door starts one.
func (d *desk) thereAt(more string, door func(*way) *process, drives ...string) *place {
	d.Helper()
	b, err := os.ReadFile(filepath.Join(d.dir, "cluster.toml"))
	if err != nil {
		d.Fatal(err)
	}
	d.write("cluster.toml", strings.Replace(string(b), "[runner.linux-1]\n", "[runner.linux-1]\nssh = \"linux-1\"\n", 1))
	c := &place{d.computer("there"), "test-" + strings.ToLower(rand.Text()[:8]), nil}
	w := d.knows(c.key())
	d.controller()
	door(w)
	c.joined("linux-1", w.address, w.door)
	if b, err = os.ReadFile(c.file("agent.toml")); err != nil {
		d.Fatal(err)
	}
	for _, name := range drives {
		if err := os.MkdirAll(c.drive(name), 0o700); err != nil {
			d.Fatal(err)
		}
	}
	c.lists(more+string(b), drives...)
	c.agent = &process{d: d, ended: make(chan struct{}), cmd: c.command(context.Background(), "run")}
	c.watch(c.agent)
	c.is(host.Up)
	d.measured()
	return c
}

// lists writes agent.toml with this in front of the drives.
func (c *place) lists(front string, drives ...string) {
	c.Helper()
	for _, name := range drives {
		front += fmt.Sprintf("[[drive]]\nname = %q\nfolder = %q\n", name, c.drive(name))
	}
	half := c.file("agent.toml") + ".half"
	if err := os.WriteFile(half, []byte(front), 0o600); err != nil {
		c.Fatal(err)
	}
	c.until("agent.toml is written", func() string { // on Windows not while somebody reads it
		if err := os.Rename(half, c.file("agent.toml")); err != nil {
			return err.Error()
		}
		return ""
	})
}
