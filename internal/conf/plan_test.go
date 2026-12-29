package conf

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/sched"
)

func plan(change func(p *Plan)) Plan {
	p := Propose("win-2", "windows")
	p.ID, p.InnerID, p.Jobs, p.Projects = "m5", "m6", true, []string{"shop", "chat"}
	change(&p)
	return p
}

// The files that a plan becomes, read back with the whole configuration beside them.
func TestTheFileOfANewMachine(t *testing.T) {
	path := write(t, small)
	text, err := plan(func(p *Plan) { p.Projects = []string{"shop"} }).Text(false)
	if err != nil {
		t.Fatal(err)
	}
	if want := `[node.win-2]
id           = "m5"
kind         = "windows"
reserve      = { cpu = 2, ram = 10, commit = 10 }
min_disk_gib = 20

[runner.win-2]
node      = "win-2"
labels    = ["windows", "x64", "remote"]
ssh       = "win-2"
exclusive = "remote"
allow     = ["shop"]
`; string(text) != want {
		t.Errorf("got\n%s\nwant\n%s", text, want)
	}

	for _, c := range []struct {
		name   string
		plan   Plan
		labels [][]string // of the runners behind that of the first machine
		tree   []string
	}{
		{"jobs", plan(func(p *Plan) {}), [][]string{{"windows", "x64", "remote"}}, []string{"win-2"}},
		{"only measured", plan(func(p *Plan) { p.Jobs = false }), nil, []string{"win-2"}},
		{"with WSL", plan(func(p *Plan) { p.WSL = true }), [][]string{{"windows", "x64", "remote"}, {"linux", "x64", "docker", "wsl", "remote"}}, []string{"win-2", "win-2/wsl"}},
		{"linux", plan(func(p *Plan) { p.Kind = "linux" }), [][]string{{"linux", "x64", "remote"}}, []string{"win-2"}}, // no docker yet
	} {
		text, err := c.plan.Text(false)
		if err != nil {
			t.Fatal(err)
		}
		m, err := TryMachines(path, "win-2.toml", text)
		if err != nil {
			t.Errorf("%s: %v\n%s", c.name, err, text)
			continue
		}
		var labels [][]string
		for _, r := range m.Sched.Runners[1:] {
			labels = append(labels, r.Labels)
			if r.Exclusive != "remote" || r.SSH != "win-2" || !reflect.DeepEqual(r.Allow, []string{"shop", "chat"}) {
				t.Errorf("%s: a runner is %+v", c.name, r)
			}
		}
		if !reflect.DeepEqual(labels, c.labels) || !reflect.DeepEqual(m.Tree("win-2"), c.tree) || m.Homes["win-2"] != "machines.d/win-2.toml" {
			t.Errorf("%s: labels %q, tree %q, file %q", c.name, labels, m.Tree("win-2"), m.Homes["win-2"])
		}
		if want := (sched.Level{CPU: 2 * sched.Thread, Mem: int64(c.plan.RAM) * sched.GiB}); m.Sched.Machines[1].Reserve.CPU != want.CPU || m.Sched.Machines[1].Reserve.Mem != want.Mem {
			t.Errorf("%s: it keeps %+v", c.name, m.Sched.Machines[1].Reserve)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(path), "machines.d")); err == nil {
		t.Error("a trial has made the folder")
	}
}

func TestAPlanThatIsRefused(t *testing.T) {
	for want, change := range map[string]func(p *Plan){
		"cannot be the name of a new machine": func(p *Plan) { p.Machine = "../win-2" },
		"with a letter or a digit first":      func(p *Plan) { p.Machine = ".win-2" },
		"has another meaning in dmc":          func(p *Plan) { p.Machine = "local" },
		"is not a kind of machine":            func(p *Plan) { p.Kind = "wsl-vm" },
		"an ID is a small letter":             func(p *Plan) { p.ID = "m5\"" },
		"below zero":                          func(p *Plan) { p.RAM = -1 },
		"WSL is only for a Windows machine":   func(p *Plan) { p.Kind, p.WSL = "linux", true },
		"which projects":                      func(p *Plan) { p.Projects = nil },
		"is no name of a project":             func(p *Plan) { p.Projects = []string{"shop\"]"} },
		"with a letter first and no -":        func(p *Plan) { p.Projects = []string{"3d-shop"} },
	} {
		if text, err := plan(change).Text(false); err == nil || !strings.Contains(err.Error(), want) || text != nil {
			t.Errorf("%s: %v, %s", want, err, text)
		}
	}
}

func TestATrial(t *testing.T) {
	path := write(t, small)
	dir := beside(t, path, map[string]string{"win-2.toml": win2, "linux-2.toml": linux2})
	before, err := LoadMachines(path)
	if err != nil {
		t.Fatal(err)
	}
	// The same text again changes nothing, whatever its place among the others is.
	same, err := TryMachines(path, "linux-2.toml", []byte(linux2))
	if err != nil || !reflect.DeepEqual(before, same) {
		t.Errorf("the same file: %v\n%+v\n%+v", err, before, same)
	}
	without, err := TryMachines(path, "win-2.toml", nil)
	if err != nil || without.Tree("win-2") != nil || without.Tree("linux-2") == nil {
		t.Errorf("without a file: %v", err)
	}
	// A mistake names the file as it will be called.
	_, err = TryMachines(path, "x.toml", []byte(win2))
	if err == nil || !strings.HasPrefix(err.Error(), filepath.Join(dir, "x.toml")+": node.win-2: a node of this name is in "+filepath.Join(dir, "win-2.toml")) {
		t.Errorf("a name that is there twice: %v", err)
	}
	if _, err = TryMachines(path, "x.toml", []byte("[node.x]\nid = \"m1\"\nkind = \"linux\"\nreserve = { cpu = 1, ram = 1 }\n")); err == nil || !strings.Contains(err.Error(), "x.toml: node.x.id: \"m1\" is the ID of pc in "+path) {
		t.Errorf("an ID that is there twice: %v", err)
	}
	// The highest one that was ever given counts, and only an ID of this form.
	for last, want := range map[string][3]string{"": {"m6", "m7", "m5"}, "m3": {"m6", "m7", "m5"}, "m8": {"m9", "m10", "m8"}, "m07": {"m6", "m7", "m5"}, "m-9": {"m6", "m7", "m5"}, "x": {"m6", "m7", "m5"}} {
		a, b := before.NextIDs(last)
		if got := [3]string{a, b, before.LastID(last)}; got != want {
			t.Errorf("after %q: the next IDs and the last one are %q, want %q", last, got, want)
		}
	}
}

func TestAddLabel(t *testing.T) {
	const tail = "\n[runner.b]\nlabels = [\"y\"]\n"
	for _, c := range []struct{ name, text, want string }{
		{"usual", "[runner.a]\nlabels    = [\"linux\", \"x64\"] # two\n", "[runner.a]\nlabels    = [\"linux\", \"x64\", \"docker\"] # two\n"},
		{"after others", "[node.a]\n# labels = [\"no\"]\n[runner.b2]\nlabels = [\"y\"]\n[ runner . \"a\" ] # mine\r\nssh = \"a\"\r\nlabels = [\"x\",]\r\n", "[node.a]\n# labels = [\"no\"]\n[runner.b2]\nlabels = [\"y\"]\n[ runner . \"a\" ] # mine\r\nssh = \"a\"\r\nlabels = [\"x\", \"docker\"]\r\n"},
		{"empty", "[runner.a]\nlabels = [ ]\n", "[runner.a]\nlabels = [\"docker\"]\n"},
		{"several lines", "[runner.a]\nlabels = [\n\"x\" ]\n", ""},
		{"none", "[runner.a]\nssh = \"a\"\n", ""},
		{"no such runner", "[runner.aa]\nlabels = []\n", ""},
	} {
		got, err := AddLabel([]byte(c.text+tail), "a", "docker")
		if (err != nil) != (c.want == "") || err == nil && string(got) != c.want+tail {
			t.Errorf("%s: %v\n%s", c.name, err, got)
		}
	}
}

func TestOnlyALabel(t *testing.T) {
	path := write(t, small)
	beside(t, path, map[string]string{"win-2.toml": win2})
	m, err := LoadMachines(path)
	if err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]bool{
		strings.Replace(win2, `"remote"]`, `"remote", "docker"]`, 1): true,
		win2: false,
		strings.Replace(strings.Replace(win2, `"remote"]`, `"remote", "docker"]`, 1), "ram = 10", "ram = 1", 1): false,
	} {
		next, err := TryMachines(path, "win-2.toml", []byte(text))
		if err != nil {
			t.Fatal(err)
		}
		if got := m.OnlyLabel(next, "win-2", "docker"); got != want {
			t.Errorf("%v for\n%s", got, text)
		}
	}
}
