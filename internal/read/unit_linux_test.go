package read

import (
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// A unit of dmc run --there that stands still keeps its memory, uses no CPU, and is seen as before.
func TestAFrozenUnit(t *testing.T) {
	t.Parallel()
	if out, err := exec.Command("systemctl", "--user", "show", "--property=Version").CombinedOutput(); err != nil {
		t.Skipf("systemd does not run for this user: %v: %s", err, out)
	}
	name := fmt.Sprintf("dmc-test-%x.service", rand.Uint64())
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%q: %v: %s", args, err, out)
		}
	}
	run("systemd-run", "--user", "--quiet", "--collect", "--unit="+name, "--property=RuntimeMaxSec=2min", "--", "sh", "-c", "while :; do :; done")
	defer run("systemctl", "--user", "stop", name)
	group, err := exec.Command("systemctl", "--user", "show", "--property=ControlGroup", "--value", name).Output()
	if err != nil {
		t.Fatal(err)
	}
	freezes := func(on string) error {
		return os.WriteFile("/sys/fs/cgroup"+strings.TrimSpace(string(group))+"/cgroup.freeze", []byte(on), 0)
	}
	r, err := Here(Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	unit := func(good func(cpu int64) bool) {
		t.Helper()
		var got Round
		for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(time.Second) {
			if got, err = r.Read(t.Context(), false); err != nil {
				continue // the first round has nothing to compare with
			}
			for _, u := range got.Units {
				if u.Name == name && u.Use.Mem > 0 && good(u.Use.CPU) {
					return
				}
			}
		}
		t.Fatalf("%+v, %v", got.Units, err)
	}
	unit(func(cpu int64) bool { return cpu > 500 })
	if err := freezes("1"); err != nil {
		t.Fatal(err)
	}
	defer freezes("0") // before it is stopped
	unit(func(cpu int64) bool { return cpu < 20 })
}
