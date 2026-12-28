package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/store"
)

var jobID = regexp.MustCompile(`(?m)^JOB=(\S+)$`)

// do runs a command and looks for its code and for parts of what it prints. It returns the ID of a job that it has made.
func (d *desk) do(line string, code int, parts ...string) string {
	d.Helper()
	return d.doAs("client.toml", line, code, parts...)
}

func (d *desk) doAs(config, line string, code int, parts ...string) string {
	d.Helper()
	out, errs, got := d.runAs(config, strings.Fields(line)...)
	if got != code {
		d.Errorf("dmc %s: code %d, want %d\n%s%s", line, got, code, out, errs)
	}
	for _, p := range parts {
		if !strings.Contains(out+errs, p) {
			d.Errorf("dmc %s: %q is missing\n%s%s", line, p, out, errs)
		}
	}
	if m := jobID.FindStringSubmatch(out); m != nil {
		return m[1]
	}
	return ""
}

// Every command with a real controller behind it.
func TestCommands(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.controller()
	d.fleet()
	do := d.do
	const job = " --project shop --desc Smoke --cpus 2 --mem 2g "

	do("run --name works"+job+"-- "+dmc+" version", 0, "protocol 1", "DMC_RESULT id=j1 started=yes state=released exit=0 code=0")
	do("version", 0, "dmc "+release+", protocol 1")
	if c := d.queue().Controller; c.Version != release {
		t.Errorf("the controller says that it is %q", c.Version)
	}
	do("run --name fails"+job+"-- "+dmc+" nonsense", 2, "started=yes state=released exit=2 code=0")
	do("run --runner here --name here"+job+"-- "+dmc+" version", 0, "started=yes")
	do("run --name huge --project shop --desc Smoke --cpus 500 --mem 2g -- "+dmc+" version", 125, "started=no state=refused exit=none code=3")

	seat := do("lease --name seat"+job, 0, "RUNNER=", "PREFIX=")
	do("job "+seat, 0, seat+" seat")
	do("queue", 0, "\n"+seat+"  seat ") // an earlier job can still be closing
	do("wait "+seat, 0, "RUNNER=")
	do("cancel "+seat, 2, "release it")
	do("release "+seat, 0, seat)

	do("pause win-1 --for 2h", 0, "win-1 takes no new job")
	do("pause linux-1", 0, "linux-1 takes no new job")
	waits := do("lease --wait 0 --name waits"+job, 75)
	do("queue", 0, "Waiting: 1 job\n", waits, "paused")
	do("mine --project shop", 0, "Waiting: 1 job\n", waits)
	do("cancel "+waits, 0, waits+" is out of the queue")
	do("resume win-1", 0, "win-1 is no longer paused")
	do("resume linux-1", 0)
	do("cancel "+waits, 4)
	do("job j999", 4, "j999")

	stuck := do("lease --runner linux-1 --name stuck"+job, 0)
	do("drop "+stuck, 0, stuck+" is removed. linux-1 takes no new job")
	d.until("the first two have closed", func() string {
		if out, _, _ := d.runAs("client.toml", "history", "--project", "shop"); !strings.Contains(out, "works") || !strings.Contains(out, "fails") {
			return out
		}
		return ""
	})
	do("history --project shop", 0, "Ended: ", "works", "failed, exit code 2", "Earlier runs")
	do("machines --project shop", 0, "Can Be Used", "SSH Alias")
	do("allow linux-1 --project shop --until 2000-01-01", 2) // it has no exclusive runner

	// What the owner did has left its trace.
	var events []string
	files, _ := filepath.Glob(d.state(filepath.Join("events", "*.jsonl")))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for l := range strings.Lines(string(b)) {
			var e store.Event
			if err := json.Unmarshal([]byte(l), &e); err != nil {
				t.Fatal(err)
			}
			if e.Role == "owner" && slices.Contains([]string{"pause", "resume", "drop"}, e.What) {
				events = append(events, strings.TrimSpace(e.What+" "+e.Machine+" "+e.Job))
			}
		}
	}
	if want := []string{"pause win-1", "pause linux-1", "resume win-1", "resume linux-1", "drop linux-1 " + stuck}; !slices.Equal(events, want) {
		t.Errorf("the owner has done %q, want %q", events, want)
	}
}
