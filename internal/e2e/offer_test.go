package e2e

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/door"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
)

// The whole way of a newer dmc-agent: the controller finds it in the folder of the door and offers it, the older agent says so, somebody there says
// yes, the file comes and is tried, and it takes the place of the older one, which nobody has to stop.
func TestANewerAgentComesFromTheDoor(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("the door has nothing for this computer")
	}
	t.Parallel()
	d := newDesk(t)
	d.patient()
	shelf := filepath.Join(d.dir, "door", door.AgentsFolder)
	if err := os.MkdirAll(shelf, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{door.AgentLinux, door.AgentWindows} { // a controller offers its own version, and no other
		d.copies(d.self(), filepath.Join(shelf, name), marked(release, works2))
	}
	file, err := os.ReadFile(filepath.Join(shelf, door.AgentLinux))
	if err != nil {
		t.Fatal(err)
	}
	w := d.way()
	d.controller("--agents", shelf)
	d.realDoor(w)
	c, _, down := d.installs("new") // only the program that is installed gets another one, and its system is a folder
	d.copies(d.self(), down, marked("0.0.1", works2))
	if out, errs, code := c.types("", "install", "--join", d.invite("linux-1")); code != 0 {
		t.Fatalf("install: code %d, %s%s", code, out, errs)
	}
	c.program[0] = down // as in runsOne
	c.more = append(c.more, "DMC_TEST_SELF="+c.installed())
	d.Cleanup(func() { c.program[0] = d.self() })
	c.until("the newer one is offered", func() string {
		if s := c.status(); s.State != host.Up || s.Offer == nil {
			return fmt.Sprintf("%+v", s)
		}
		return ""
	})
	if s := c.status(); s.Version != "0.0.1" || s.Offer == nil || s.Offer.Version != release || s.Offer.Size != int64(len(file)) || s.Offer.Agreed || s.Loads != nil || s.Update != nil {
		t.Errorf("%+v, %+v", s, s.Offer)
	}
	if out, errs, code := c.types("", "update"); code != 0 || !strings.Contains(out, "The door has dmc-agent "+release+", and 0.0.1 runs here.") {
		t.Errorf("update without a terminal: code %d, %s%s", code, out, errs)
	}
	if _, err := os.Stat(c.beside("new")); err == nil {
		t.Error("it was loaded before a yes")
	}
	if out, errs, code := c.types("", "update", release); code != 0 || !strings.Contains(out, "The agent loads dmc-agent "+release+" from the door now.") {
		t.Fatalf("the yes: code %d, %s%s", code, out, errs)
	}
	s := c.becomes(release)
	if !s.Updated.Done || s.Updated.Version != release || s.Offer != nil || s.Loads != nil || len(s.Lacks) > 0 {
		t.Errorf("%+v, %+v", s, s.Updated)
	}
	if is, err := os.ReadFile(c.installed()); err != nil || !bytes.Equal(is, file) {
		t.Errorf("what runs is not the file of the door: %d bytes, %v", len(is), err)
	}
	if b, err := os.ReadFile(c.beside("before")); err != nil || !bytes.HasSuffix(b, []byte(marked("0.0.1", works2))) {
		t.Errorf("the one before is not kept: %v", err)
	}
	for _, path := range []string{c.beside("new"), host.PartName(c.beside("new"))} {
		if _, err := os.Lstat(path); err == nil {
			t.Errorf("%s is still there", path)
		}
	}
	d.until("the machine is open again", func() string { return closedBy(d) })
}
