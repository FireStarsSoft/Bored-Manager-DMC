package e2e

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// What the key of a CI and a key that may only look can do with the real commands, and what they may not. The role stands in the line
// of the key, so nothing in the configuration of those who use it changes it.
func TestKeys(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.client("ci.toml", "linux-1", "--role", "ci", "--machine", "linux-1")
	d.client("false.toml", "win-1", "--role", "ci", "--machine", "linux-1") // it gives another name than its key
	d.client("view.toml", "linux-1", "--role", "view")
	d.client("agent.toml", "linux-1", "--role", "agent", "--machine", "linux-1")
	d.controller()
	d.fleet()
	const job = " --project shop --desc Smoke --cpus 2 --mem 2g "
	mine := d.do("lease --name mine"+job, 0)

	// CI asks for its own machine, holds a seat there and gives it back.
	p := d.jobAs("ci.toml", "build", "--cpus 2 --mem 2g")
	if env := d.begins("build"); env["DMC_RUNNER"] != "linux-1" || env["DMC_MACHINE"] != "local" {
		t.Errorf("a job that is typed on its own machine has %v", env)
	}
	d.end("build", 0)
	p.ends(0, "started=yes state=released exit=0 code=0")
	own := d.doAs("ci.toml", "lease --name own"+job, 0, "MACHINE=local")
	d.doAs("ci.toml", "release "+own, 0)
	for _, line := range []string{"queue", "machines", "job " + mine, "mine --project shop", "history"} {
		d.doAs("ci.toml", line, 0)
		d.doAs("view.toml", line, 0)
	}
	// It may not touch the jobs of others,
	for _, line := range []string{"release " + mine, "cancel " + mine, "wait " + mine} {
		d.doAs("ci.toml", line, 3, "this key speaks only for linux-1")
	}
	d.doAs("ci.toml", "run --lease "+mine+" -- "+dmc+" version", 125, "started=no state=refused exit=none code=3")
	// nor what is for the owner,
	owner := []string{"drop " + mine, "pause linux-1", "resume linux-1", "allow linux-1 --project shop --until 2099-01-01"}
	for _, line := range owner {
		d.doAs("ci.toml", line, 2, "the role ci may not send")
	}
	// nor speak for another machine.
	d.doAs("false.toml", "queue", 69, `this key is for the machine "linux-1"`)
	d.doAs("false.toml", "run --name x"+job+"-- "+dmc+" version", 125, "id=none started=no state=refused exit=none code=69", `this key is for the machine "linux-1"`)

	// A key that may look can do nothing else.
	for _, line := range append(owner, "release "+mine, "cancel "+mine, "wait "+mine, "lease --name x"+job) {
		d.doAs("view.toml", line, 2, "the role view may not send")
	}
	d.doAs("view.toml", "run --name x"+job+"-- "+dmc+" version", 125, "id=none started=no state=refused exit=none code=2")

	// The key of an agent is no way in for commands.
	d.doAs("agent.toml", "queue", 2, "the role agent may not send")
	d.doAs("agent.toml", "drop "+mine, 2, "the role agent may not send")

	a := d.queue()
	if a.Machines[2].Paused || len(a.Waiting) != 0 {
		t.Errorf("something was changed: %+v", a)
	}
	if j := d.find(mine); j.Phase != view.PhaseGranted {
		t.Errorf("the job of somebody else is %+v", j)
	}
}

// The example lines for authorized_keys, with the program and the socket of this test. Commands get what each line promises.
func TestTheExampleKeys(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join("..", "..", "packaging", "authorized_keys.example"))
	if err != nil {
		t.Fatal(err)
	}
	d := newDesk(t)
	d.controller()
	d.fleet()
	const job = "lease --project shop --name smoke --desc Smoke --cpus 2 --mem 2g"
	roles := map[string]int{}
	lines := regexp.MustCompile(`(?m)^restrict,command="~/\.local/bin/dmc (gateway [^"]*)" ssh-ed25519 KEY `).FindAllStringSubmatch(string(b), -1)
	slices.Reverse(lines) // the agents come last: each takes the place of the one that reports here
	for _, m := range lines {
		flags := strings.Fields(m[1])
		role, machine := flags[2], "linux-1"
		if len(flags) == 5 {
			machine = flags[4]
		}
		roles[role]++
		d.client("example.toml", machine, flags[1:]...)
		switch role {
		case "agent":
			d.doAs("example.toml", job, 2, "the role agent may not send")
		case "ci":
			d.doAs("example.toml", job, 0, "MACHINE=")
			d.doAs("example.toml", "pause linux-1", 2, "the role ci may not send")
		case "view":
			d.doAs("example.toml", "queue", 0)
			d.doAs("example.toml", job, 2, "the role view may not send")
		}
	}
	if roles["agent"] != 2 || roles["ci"] != 1 || roles["view"] != 1 || strings.Count(string(b), "\nrestrict,") != 4 {
		t.Errorf("the lines have the roles %v", roles)
	}
}
