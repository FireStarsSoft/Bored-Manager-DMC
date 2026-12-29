package conf

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
)

const small = `
utc_offset = "+07:00"

[node.pc]
id      = "m1"
kind    = "windows"
reserve = { cpu = 2, ram = 10, commit = 10 }

[runner.pc]
node   = "pc"
labels = ["windows"]
`

const win2 = `
[node.win-2]
id      = "m5"
kind    = "windows"
reserve = { cpu = 2, ram = 10, commit = 10 }

[runner.win-2]
node      = "win-2"
labels    = ["windows", "remote"]
ssh       = "win-2"
exclusive = "remote"
allow     = ["shop"]
`

const linux2 = `
[runner.linux-2]
node   = "linux-2"
labels = ["linux"]

[node.linux-2]
id      = "m4"
kind    = "linux"
reserve = { cpu = 2, ram = 2 }
`

// beside writes the files of machines.d for a main file, and returns the path of the folder.
func beside(t *testing.T, path string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(filepath.Dir(path), "machines.d")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func names(m *Machines) (nodes, runners []string) {
	for _, c := range m.Sched.Machines {
		nodes = append(nodes, c.Name)
	}
	for _, r := range m.Sched.Runners {
		runners = append(runners, r.Name)
	}
	return nodes, runners
}

func TestTheFolder(t *testing.T) {
	path := write(t, small)
	dir := beside(t, path, map[string]string{
		"win-2.toml":       win2,
		"linux-2.toml":     linux2,
		"win-2.toml.old":   "no [TOML",
		"README":           "no [TOML",
		"win-2.toml~":      win2,
		"linux-2.toml.tmp": linux2,
		"z.TOML":           "[runner.last]\nnode = \"pc\"",
		".win-2.toml":      "no [TOML", // what editors and other systems leave: .#win-2.toml, ._win-2.toml
	})
	if err := os.Mkdir(filepath.Join(dir, "old.toml"), 0o700); err != nil {
		t.Fatal(err)
	}
	m, err := LoadMachines(path)
	if err != nil {
		t.Fatal(err)
	}
	nodes, runners := names(m)
	if !slices.Equal(nodes, []string{"pc", "linux-2", "win-2"}) || !slices.Equal(runners, []string{"pc", "linux-2", "win-2", "last"}) {
		t.Errorf("nodes %v, runners %v", nodes, runners)
	}
	if want := []Label{{ID: "m1"}, {ID: "m4"}, {ID: "m5"}}; !slices.Equal(m.Labels, want) {
		t.Errorf("labels %v", m.Labels)
	}
	if want := []string{kindWindows, kindLinux, kindWindows}; !slices.Equal(m.Kinds, want) {
		t.Errorf("kinds %v", m.Kinds)
	}
	if want := map[string]string{"linux-2": "machines.d/linux-2.toml", "win-2": "machines.d/win-2.toml", "last": "machines.d/z.TOML"}; !reflect.DeepEqual(m.Files, want) {
		t.Errorf("files %v", m.Files)
	}
	if m.Named("m5") != "win-2" || m.Offset != 7*3600 {
		t.Errorf("m5 is %s, the offset %d", m.Named("m5"), m.Offset)
	}
	if want := (sched.Level{CPU: 2000, Mem: 10 * sched.GiB, Commit: 10 * sched.GiB}); m.Sched.Machines[2].Reserve != want {
		t.Errorf("reserve %+v", m.Sched.Machines[2].Reserve)
	}
}

// Without a file in the folder nothing is different, in what is read and in every error.
func TestAnEmptyFolder(t *testing.T) {
	for _, text := range []string{small, "", strings.Replace(small, `node   = "pc"`, `node = "win-2"`, 1), "here = \"pc\"", "no [TOML"} {
		path := write(t, text)
		want, wantErr := LoadMachines(path)
		beside(t, path, map[string]string{"note.txt": "no [TOML"})
		got, err := LoadMachines(path)
		if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(err, wantErr) {
			t.Errorf("%q\ngot  %+v, %v\nwant %+v, %v", text, got, err, want, wantErr)
		}
	}
}

// What one file says may be about the machine of another one.
func TestFilesThatNeedEachOther(t *testing.T) {
	path := write(t, "here = \"linux-2\"\n"+small+"\n[runner.second]\nnode = \"win-2\"")
	beside(t, path, map[string]string{
		"a.toml":       "[node.\"win-2/wsl\"]\nkind = \"wsl-vm\"\nparent = \"win-2\"\nreserve = { cpu = 1, ram = 1 }\n[runner.pc-remote]\nnode = \"pc\"",
		"linux-2.toml": linux2,
		"win-2.toml":   win2,
	})
	m, err := LoadMachines(path)
	if err != nil {
		t.Fatal(err)
	}
	if nodes, runners := names(m); m.Here != "linux-2" || !slices.Equal(nodes, []string{"pc", "win-2/wsl", "linux-2", "win-2"}) ||
		!slices.Equal(runners, []string{"pc", "second", "pc-remote", "linux-2", "win-2"}) {
		t.Errorf("here %s, nodes %v, runners %v", m.Here, nodes, runners)
	}
}

// Each case changes the files. MAIN, WIN and LINUX stand for their paths: the error begins with the file that is wrong.
func TestRefusedFolders(t *testing.T) {
	const node = "\nkind = \"linux\"\nreserve = { cpu = 1, ram = 1 }\n"
	for name, c := range map[string]struct{ main, win, linux, want string }{
		"a name twice":                   {small, win2 + "[node.pc]" + node, linux2, `WIN: node.pc: a node of this name is in MAIN already`},
		"a name twice in the folder":     {small, win2 + "[node.linux-2]" + node, linux2, `WIN: node.linux-2: a node of this name is in LINUX already`},
		"a runner twice":                 {small, win2 + "[runner.pc]\nnode = \"win-2\"", linux2, `WIN: runner.pc: a runner of this name is in MAIN already`},
		"an ID twice":                    {small, strings.Replace(win2, "m5", "m1", 1), linux2, `WIN: node.win-2.id: "m1" is the ID of pc in MAIN already`},
		"an ID twice in the folder":      {small, strings.Replace(win2, "m5", "m4", 1), linux2, `WIN: node.win-2.id: "m4" is the ID of linux-2 in LINUX already`},
		"an ID twice in one file":        {small, win2 + "[node.x]\nid = \"m5\"" + node, linux2, `WIN: node.x.id: "m5" is the ID of win-2 already`},
		"an ID that is a name":           {small, strings.Replace(win2, "m5", "pc", 1), linux2, `WIN: node.win-2.id: "pc" is the name of a node in MAIN: a command could mean either`},
		"the other way":                  {strings.Replace(small, "m1", "win-2", 1), win2, linux2, `MAIN: node.pc.id: "win-2" is the name of a node in WIN: a command could mean either`},
		"an unknown key":                 {small, strings.Replace(win2, "ssh ", "shh ", 1), linux2, `WIN: runner.win-2.shh: unknown key; did you mean ssh?`},
		"an unknown table":               {small, win2 + "[nodes.x]", linux2, `WIN: nodes: unknown key; did you mean node?`},
		"what is for all machines":       {small, win2 + "[times]\nidle = \"1h\"", linux2, `WIN: times: this belongs in MAIN: here are only node and runner`},
		"the same for measure_speed":     {small, "measure_speed = false\n" + win2, linux2, `WIN: measure_speed: this belongs in MAIN: here are only node and runner`},
		"the same for here":              {small, "here = \"win-2\"\n" + win2, linux2, `WIN: here: this belongs in MAIN: here are only node and runner`},
		"nothing in it":                  {small, "# win-2 comes later\n", linux2, `WIN: the file has no node and no runner`},
		"a wrong value":                  {small, strings.Replace(win2, `"windows"`, `"win"`, 1), linux2, `WIN: node.win-2.kind: "win" is not a kind of machine: "linux", "windows" or "wsl-vm"`},
		"a runner without its node":      {small, strings.Replace(win2, `= "win-2"`, `= "win-3"`, 1), linux2, `WIN: runner.win-2.node: there is no node "win-3": the files have pc, linux-2, win-2`},
		"the same in the main file":      {strings.Replace(small, `= "pc"`, `= "win-3"`, 1), win2, linux2, `MAIN: runner.pc.node: there is no node "win-3": the files have pc, linux-2, win-2`},
		"a parent that is not there":     {small, strings.Replace(win2, `"m5"`, "\"m5\"\nparent = \"win-3\"", 1), linux2, `WIN: node.win-2.parent: there is no node "win-3": the files have pc, linux-2, win-2`},
		"here is not there":              {"here = \"win-3\"\n" + small, win2, linux2, `MAIN: here: there is no node "win-3": the files have pc, linux-2, win-2`},
		"what only sched looks at":       {small, strings.Replace(win2, `"remote"]`, `"far"]`, 1), linux2, `WIN: runner win-2 is exclusive to the label remote but does not have it`},
		"the same in the last main line": {strings.Replace(small, `labels = `, "exclusive = \"gpu\"\nlabels = ", 1), win2, linux2, `MAIN: runner pc is exclusive to the label gpu but does not have it`},
		"a node without a name":          {small, win2 + "[node.\"\"]" + node, linux2, `WIN: node."".parent: the node lies inside itself`},
		// The first mistake is told, not what follows from it in another file.
		"a mistake with a consequence": {small + "[node.\"win-2/wsl\"]\nkind = \"wsl-vm\"\nparent = \"win-2\"\nreserve = { cpu = 1, ram = 1 }",
			strings.Replace(win2, `"windows"`, `"win"`, 1), linux2, `WIN: node.win-2.kind: "win" is not a kind of machine: "linux", "windows" or "wsl-vm"`},
	} {
		path := write(t, c.main)
		dir := beside(t, path, map[string]string{"win-2.toml": c.win, "linux-2.toml": c.linux})
		want := strings.NewReplacer("MAIN", path, "WIN", filepath.Join(dir, "win-2.toml"), "LINUX", filepath.Join(dir, "linux-2.toml")).Replace(c.want)
		if m, err := LoadMachines(path); m != nil || err == nil || err.Error() != want {
			t.Errorf("%s:\ngot  %v\nwant %s", name, err, want)
		}
	}
}

func TestADamagedFileInTheFolder(t *testing.T) {
	path := write(t, small)
	dir := beside(t, path, map[string]string{"win-2.toml": "[node.win-2]\nkind = windows\n"})
	if _, err := LoadMachines(path); err == nil || !strings.HasPrefix(err.Error(), filepath.Join(dir, "win-2.toml")+": ") || !strings.Contains(err.Error(), "line 2") {
		t.Errorf("no file and line: %v", err)
	}
}

// A folder that cannot be read may hold machines: to go on without them would close them without a word.
func TestAFolderThatIsNone(t *testing.T) {
	path := write(t, small)
	dir := filepath.Join(filepath.Dir(path), "machines.d")
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadMachines(path); err == nil || !strings.Contains(err.Error(), dir) {
		t.Errorf("got %v", err)
	}
}
