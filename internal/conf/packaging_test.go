package conf

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// program is where every example expects dmc.
const program = "~/.local/bin/dmc"

// The examples that people copy are read as they stand, and they fit together.
func TestTheExamples(t *testing.T) {
	dir := filepath.Join("..", "..", "packaging")
	text := func(name string) string {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	first := func(re, in string) (found []string) {
		for _, m := range regexp.MustCompile(re).FindAllStringSubmatch(in, -1) {
			found = append(found, m[1])
		}
		return found
	}
	aliases := first(`(?m)^Host (\S+)$`, text("ssh_config.example"))
	keys := text("authorized_keys.example")
	places := first(`(?m)^restrict,command="(\S+) gateway `, keys)
	if len(places) != strings.Count(keys, "\nrestrict,") {
		t.Errorf("not every key has a command: %q", places)
	}
	for _, unit := range []string{"dmc-controller.service", "dmc-door.service", "dmc-agent.service"} { // %h is the home of the user
		places = append(places, strings.ReplaceAll(strings.Join(first(`(?m)^ExecStart=(\S+) `, text(unit)), " "), "%h", "~"))
	}
	m, err := LoadMachines(filepath.Join(dir, "machines.example.toml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"linux", "windows"} {
		t.Setenv("DMC_CONFIG", filepath.Join(dir, "client."+name+".example.toml"))
		c, err := LoadClient()
		if err != nil {
			t.Error(err)
			continue
		}
		places = append(places, c.Command.Program, c.Agent.Link.Program)
		for _, alias := range []string{c.Command.Controller, c.Agent.Link.Controller} {
			if !slices.Contains(aliases, alias) {
				t.Errorf("%s: the alias %q is not in the example for ssh: %q", name, alias, aliases)
			}
		}
		if i := m.node(c.Machine); i < 0 || m.Kinds[i] != name {
			t.Errorf("%s: %q is not a %s machine of the other example", name, c.Machine, name)
		}
		if c.Agent.Link.Controller == "" || c.Agent.Link.Controller == c.Command.Controller {
			t.Errorf("%s: the agent has no way of its own: %+v", name, c.Agent)
		}
	}
	for _, p := range places {
		if p != program {
			t.Errorf("one example has the program at %q, others at %s", p, program)
		}
	}
	for _, machine := range first(`--machine ([^"\s]+)`, keys) {
		if m.node(machine) < 0 {
			t.Errorf("a key is for the machine %q, which the other example does not have", machine)
		}
	}
	if !slices.Contains(aliases, "lab-1-ci") || !strings.Contains(keys, "--role ci ") {
		t.Errorf("CI has a key or an alias, but not both: %q", aliases)
	}
	t.Setenv("DMC_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
	if _, err := LoadClient(); err == nil || !strings.Contains(err.Error(), `"`+program+`"`) {
		t.Errorf("the example in the error has another place: %v", err)
	}
}
