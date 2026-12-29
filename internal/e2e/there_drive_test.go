package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// withDrives is a computer with two drives. They are folders in its home folder, and the controller hears of sizes that no real one has.
func (d *desk) withDrives() *place {
	d.Helper()
	free := int64(1 << 49)
	c := d.thereWith(view.Drive{Name: "one", Kind: "nvme", Size: 1 << 50, Free: &free}, view.Drive{Name: "two", Kind: "hdd", Size: 1 << 50, Free: &free})
	list := ""
	for _, x := range [][2]string{{"one", "nvme"}, {"two", "hdd"}} {
		if err := os.MkdirAll(c.drive(x[0]), 0o700); err != nil {
			d.Fatal(err)
		}
		list += fmt.Sprintf("[[drive]]\nname = %q\nfolder = %q\nkind = %q\n", x[0], c.drive(x[0]), x[1])
	}
	file := c.file("agent.toml")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		d.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(list), 0o600); err != nil {
		d.Fatal(err)
	}
	return c
}

func (c *place) drive(name string) string { return filepath.Join(c.dir, "home", "drive-"+name) }

// A command on the drive that it has asked for, what dmc-agent drive says about it, and another job beside it.
func TestThereOnADrive(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	c := d.withDrives()
	p := c.goes(append([]string{"--there", "--drive", "hdd", "--disk", "1m"}, d.work("first")...)...)
	id := p.id()
	if env := d.begins("first"); env["DMC_DIR"] != filepath.Join(c.drive("two"), c.project) || env["DMC_DRIVE"] != "two" {
		t.Errorf("%v\n%s", env, p.text())
	}
	out, errs, code := c.types("", "drive", "remove", "two")
	if code != 1 || !strings.Contains(out+errs, "At work on two: "+id+" of "+c.project+". Without a terminal nobody can be asked") {
		t.Errorf("drive remove two: code %d, %s%s", code, out, errs)
	}
	if out, errs, code = c.types("", "drive", "remove", "one"); code != 0 {
		t.Errorf("drive remove one: code %d, %s%s", code, out, errs)
	}
	second := c.sends(append([]string{"--project", c.project, "--name", "beside", "--desc", "In the same folder", "--cpus", "1", "--mem", "1g", "--runner", "linux-1", "--there"}, d.work("second")...)...)
	if env := d.begins("second"); env["DMC_DRIVE"] != "two" {
		t.Errorf("%v\n%s", env, second.text())
	}
	d.end("second", 0)
	second.ends(0, "started=yes state=released exit=0 code=0")
	if want := id + " of " + c.project + " works in this folder too: " + filepath.Join(c.drive("two"), c.project); !strings.Contains(second.text(), want) {
		t.Errorf("%q is missing in\n%s", want, second.text())
	}
	d.end("first", 0)
	p.ends(0, "started=yes state=released exit=0 code=0")
}

// No drive is right at the moment of the start, or can ever be.
func TestThereNoDrive(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.write("cluster.toml", strings.Replace(machines, "[node.linux-1]\n", "[node.linux-1]\nmin_disk_gib = 7\n", 1))
	c := d.withDrives()
	p := c.goes(append([]string{"--there", "--disk", "500000g"}, d.work("big")...)...)
	id := p.id()
	p.ends(125, "started=no state=released exit=none code=4")
	if text := p.text(); !strings.Contains(text, "no drive there is right for the command now") || !strings.Contains(text, "one: ") || !strings.Contains(text, " GiB free, and 500007 needed: 500000 for the command, and 7 that have to stay free\n") || !strings.Contains(text, "two: ") {
		t.Error(text)
	}
	if _, yes := d.began("big"); yes {
		t.Error("it was started")
	}
	d.ended(id, view.ResultReleased)

	p = c.goes(append([]string{"--there", "--drive", "three"}, d.work("nowhere")...)...)
	p.ends(125, "started=no state=refused exit=none code=3")
	if text := p.text(); !strings.Contains(text, "linux-1 has no drive three for jobs. It has: one NVMe, two HDD") {
		t.Error(text)
	}
	if strings.Contains(p.out.String(), "JOB=") {
		t.Error("it was queued: ", p.out.String())
	}
}

// Steps in one seat are on one drive, and each has its own record.
func TestStepsOnOneDrive(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	c := d.withDrives()
	p := c.goes("--", d.self(), "stand-steps", dmc, d.self(), d.dir, c.project, "one=two", "two")
	for _, label := range []string{"one", "two"} {
		if env := d.begins(label); env["DMC_DRIVE"] != "two" || env["DMC_DIR"] != filepath.Join(c.drive("two"), c.project) {
			t.Errorf("%s: %v\n%s", label, env, p.text())
		}
		d.end(label, 0)
	}
	p.ends(0, "started=yes state=released exit=0 code=0")
	if found, _ := filepath.Glob(filepath.Join(c.drive("two"), ".dmc", c.project+"-j*-s*")); len(found) != 2 {
		t.Errorf("%q", found)
	}
}

// The job has ended alone, and then its drive goes. Nobody says that the job is unknown or lost, nothing is started, and its seat stays. When
// the drive is back, somebody else can fetch the output and the exit code from it, also when it has left the list.
func TestAttachWhileTheDriveIsAway(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	c := d.withDrives()
	p := c.goes(append([]string{"--there", "--drive", "two"}, d.work("first")...)...)
	id := p.id()
	d.begins("first")
	p.kill()
	d.end("first", 7)
	move := func(from, to string) {
		t.Helper()
		d.until("the drive is moved", func() string { // on Windows when the holder has gone
			if err := os.Rename(from, to); err != nil {
				return err.Error()
			}
			return ""
		})
	}
	d.until("the end over there", func() string {
		b, err := os.ReadFile(filepath.Join(c.drive("two"), ".dmc", c.project+"-"+id, "job.json"))
		if err != nil || !strings.Contains(string(b), `"state":"ended"`) {
			return fmt.Sprintf("%s, %v", b, err)
		}
		return ""
	})
	move(c.drive("two"), c.drive("pulled"))

	away := id + " has its place on the drive two, and that is not there"
	b := c.dmc("attach", id)
	b.ends(125, "started=yes state=running exit=none code=69")
	b.says(away)
	s := c.dmc("stop", id)
	if s.code() != 69 {
		t.Errorf("dmc stop: code %d", s.code())
	}
	s.says(away)
	if text, code := c.agentStop(id); code != 69 || !strings.Contains(text, away) {
		t.Errorf("dmc-agent stop: code %d, %s", code, text)
	}
	if out, errs, code := c.types("", "drive", "remove", "two"); code != 1 || !strings.Contains(out+errs, "nobody can tell whether these jobs have ended on it: "+id+" of "+c.project) {
		t.Errorf("drive remove two: code %d, %s%s", code, out, errs)
	}
	if j := d.find(id); j.Phase != view.PhaseRunning {
		t.Errorf("its seat has gone: %s %s", j.Phase, j.Result)
	}
	file := c.file("agent.toml")
	text, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, text[:strings.LastIndex(string(text), "[[drive]]")], 0o600); err != nil {
		t.Fatal(err)
	}
	move(c.drive("pulled"), c.drive("two"))
	b = c.dmc("attach", id)
	b.ends(7, "id="+id+" started=yes state=released exit=7 code=0")
	b.says("the work is done")
	d.ended(id, view.ResultFailed)
}
