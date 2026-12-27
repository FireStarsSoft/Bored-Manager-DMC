package conf

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/sched"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// The names are not in the order of the alphabet, and one runner stands before the nodes.
const office = `
here       = "lab-1"
utc_offset = "+07:00"

[runner.wsl]
node   = "win-1/wsl"
labels = ["linux", "x64", "docker", "wsl"]

[node.win-1]
kind    = "windows"
reserve = { cpu = 2, ram = 10, commit = 9.5 }

[node."win-1/wsl"]
kind    = "wsl-vm"
parent  = "win-1"
reserve = { cpu = 1.5, ram = 2 }

[node.linux-1]
kind         = "linux"
reserve      = { cpu = 2, ram = 2.25 }
min_disk_gib = 15

[node.lab-1]
kind       = "linux"
reserve    = { cpu = 2, ram = 2 }
max_temp_c = 75

[runner.linux-1]
node   = "linux-1"
labels = ["linux", "x64", "docker", "kvm"]
ssh    = "linux-1"

[runner.lab]
node      = "lab-1"
labels    = ["linux", "lab"]
ssh       = "lab-1"
exclusive = "lab"
allow     = ["demo"]

[runner.desk]
node   = "win-1"
labels = ["windows", "x64"]

[times]
warm_agent = "90s"
`

func write(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "office.toml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func load(t *testing.T, text string) *Machines {
	t.Helper()
	m, err := LoadMachines(write(t, text))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestMachines(t *testing.T) {
	got := load(t, office)
	times := sched.DefaultTimes()
	times.WarmAgent = 90 * time.Second
	want := &Machines{
		Sched: sched.Config{
			Machines: []sched.MachineConfig{
				{Name: "win-1", Reserve: sched.Level{CPU: 2000, Mem: 10 * sched.GiB, Commit: 19 * sched.GiB / 2}, CountCommit: true},
				{Name: "win-1/wsl", Parent: "win-1", Reserve: sched.Level{CPU: 1500, Mem: 2 * sched.GiB}},
				{Name: "linux-1", Reserve: sched.Level{CPU: 2000, Mem: 9 * sched.GiB / 4}, MinDisk: 15 * sched.GiB},
				{Name: "lab-1", Reserve: sched.Level{CPU: 2000, Mem: 2 * sched.GiB}, MaxTempC: 75},
			},
			Runners: []sched.RunnerConfig{
				{Name: "wsl", Machine: "win-1/wsl", Labels: []string{"linux", "x64", "docker", "wsl"}},
				{Name: "linux-1", Machine: "linux-1", Labels: []string{"linux", "x64", "docker", "kvm"}, SSH: "linux-1"},
				{Name: "lab", Machine: "lab-1", Labels: []string{"linux", "lab"}, SSH: "lab-1", Exclusive: "lab", Allow: []string{"demo"}},
				{Name: "desk", Machine: "win-1", Labels: []string{"windows", "x64"}},
			},
			Times: times,
		},
		Kinds:  []string{view.KindWindows, view.KindWSL, view.KindLinux, view.KindLinux},
		Here:   "lab-1",
		Offset: 7 * 3600,
		Timing: DefaultTiming(),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got\n%+v\nwant\n%+v", got, want)
	}
}

// Tables can also be written inside a line or with dots. The order is still that of the file.
func TestOrderInOtherForms(t *testing.T) {
	for name, text := range map[string]string{
		"inline": `
node = { m = { kind = "linux", reserve = { cpu = 0, ram = 0 } }, b = { kind = "linux", reserve = { cpu = 0, ram = 0 } } }
runner = { z = { node = "b" }, k = { node = "m" }, a = { node = "b" } }`,
		"dots": `
node.m.reserve.cpu = 0
node.b.reserve.cpu = 0
node.b.kind = "linux"
node.b.reserve.ram = 0
node.m.kind = "linux"
node.m.reserve.ram = 0
runner.z.node = "b"
runner.k.node = "m"
runner.a.node = "b"`,
	} {
		var nodes, runners []string
		m := load(t, text)
		for _, c := range m.Sched.Machines {
			nodes = append(nodes, c.Name)
		}
		for _, r := range m.Sched.Runners {
			runners = append(runners, r.Name)
		}
		if !slices.Equal(nodes, []string{"m", "b"}) || !slices.Equal(runners, []string{"z", "k", "a"}) {
			t.Errorf("%s: nodes %v, runners %v", name, nodes, runners)
		}
	}
}

// Each case changes one place of the file. The error names the file, the key, and what is wrong.
func TestRefusedMachines(t *testing.T) {
	for _, c := range []struct{ old, new, want string }{
		// unknown keys
		{`here  `, `heer  `, `heer: unknown key; did you mean here?`},
		{`[node.win-1]`, "[nodes.x]\n[node.win-1]", `nodes: unknown key; did you mean node?`},
		{`parent  =`, `Parent  =`, `node."win-1/wsl".Parent: unknown key; did you mean parent?`},
		{`min_disk_gib`, `min_disk`, `node.linux-1.min_disk: unknown key; did you mean min_disk_gib?`},
		{`commit = 9.5`, `comit = 9.5`, `node.win-1.reserve.comit: unknown key; did you mean commit?`},
		{`allow  `, `alow  `, `runner.lab.alow: unknown key; did you mean allow?`},
		{`warm_agent`, `warm-agent`, `times.warm-agent: unknown key; did you mean warm_agent?`},
		{`max_temp_c = 75`, `colour = 1`, "node.lab-1.colour: unknown key"},
		// wrong types
		{`here       = "lab-1"`, `here = 1`, `here: expected text in quotes, found the number 1`},
		{`[runner.wsl]`, "[[runner]]\n[other]", `other: unknown key`},
		{`max_temp_c = 75`, `max_temp_c = "75"`, `node.lab-1.max_temp_c: expected a number, found the text "75"`},
		{`{ cpu = 1.5, ram = 2 }`, `2`, `node."win-1/wsl".reserve: expected a table, found the number 2`},
		{`["windows", "x64"]`, `"windows"`, `runner.desk.labels: expected a list of texts, found the text "windows"`},
		{`["windows", "x64"]`, `["windows", 64]`, `runner.desk.labels: expected only texts in the list, found the number 64`},
		{`"90s"`, `90`, `times.warm_agent: expected a time such as "90s", "5m" or "24h", found the number 90`},
		{`"90s"`, `"90"`, `times.warm_agent: expected a time such as "90s", "5m" or "24h", found the text "90"`},
		// nodes
		{`kind    = "windows"`, ``, `node.win-1.kind: missing: "linux", "windows" or "wsl-vm"`},
		{`"windows"`, `"win"`, `node.win-1.kind: "win" is not a kind of machine: "linux", "windows" or "wsl-vm"`},
		{`parent  = "win-1"`, `parent = "win-2"`, `node."win-1/wsl".parent: there is no node "win-2": the file has win-1, win-1/wsl, linux-1, lab-1`},
		{`parent  = "win-1"`, ``, `node."win-1/wsl".parent: a machine of kind "wsl-vm" needs the node of its Windows here`},
		{`parent  = "win-1"`, `parent = "linux-1"`, `node."win-1/wsl".parent: a machine of kind "wsl-vm" needs the node of its Windows here`},
		{`kind    = "windows"`, "kind = \"windows\"\nparent = \"win-1/wsl\"", `node.win-1.parent: the node lies inside itself`},
		{`max_temp_c = 75`, `parent = "lab-1"`, `node.lab-1.parent: the node lies inside itself`},
		{`{ cpu = 1.5, ram = 2 }`, `{ ram = 2 }`, `node."win-1/wsl".reserve.cpu: missing: the threads that are never given to jobs`},
		{`{ cpu = 1.5, ram = 2 }`, `{ cpu = 2 }`, `node."win-1/wsl".reserve.ram: missing: the GiB of memory that are never given to jobs`},
		{`, commit = 9.5`, ``, `node.win-1.reserve.commit: missing: the GiB of the commit limit that are never given to jobs`},
		{`ram = 2.25`, `ram = 2, commit = 2`, `node.linux-1.reserve.commit: only a machine of kind "windows" has a commit limit`},
		{`cpu = 1.5`, `cpu = -1`, `node."win-1/wsl".reserve.cpu: expected a number from 0 to a million, found -1`},
		{`cpu = 1.5`, `cpu = nan`, `node."win-1/wsl".reserve.cpu: expected a number from 0 to a million, found NaN`},
		{`= 15`, `= 1e300`, `node.linux-1.min_disk_gib: expected a number from 0 to a million, found 1e+300`},
		// runners
		{`node   = "linux-1"`, `node = "linux-2"`, `runner.linux-1.node: there is no node "linux-2": the file has win-1, win-1/wsl, linux-1, lab-1`},
		{`node   = "linux-1"`, ``, `runner.linux-1.node: missing: the node on which jobs of this runner start`},
		{`exclusive = "lab"`, ``, `runner.lab.allow: without exclusive the runner is open to every project`},
		// here and utc_offset
		{`here       = "lab-1"`, `here = "lab-2"`, `here: there is no node "lab-2": the file has win-1, win-1/wsl, linux-1, lab-1`},
		{`here       = "lab-1"`, `here = "win-1/wsl"`, `here: win-1/wsl lies in win-1, but only the outermost machine reports for all of them`},
		{`"+07:00"`, `"7"`, `utc_offset: expected an offset such as "+07:00", found "7"`},
		{`"+07:00"`, `"+20:00"`, `utc_offset: expected an offset such as "+07:00", found "+20:00"`},
		// times
		{`"90s"`, `"0s"`, `times.warm_agent: 0s is not above zero`},
		{`warm_agent = "90s"`, `end_readings = 0`, `times.end_readings: expected a whole number from 1 on, found 0`},
		{`warm_agent = "90s"`, `end_readings = 1.5`, `times.end_readings: expected a whole number from 1 on, found 1.5`},
		{`warm_agent = "90s"`, `end_readings = "2"`, `times.end_readings: expected a number, found the text "2"`},
		{`warm_agent = "90s"`, `late = "40s"`, `times.late: beat 30s, answer 20s and late 40s together must stay below holder_lost 1m30s, or commands that are still there count as gone`},
		{`warm_agent = "90s"`, `holder_lost = "85s"`, `times.late: beat 30s, answer 20s and late 35s together must stay below holder_lost 1m25s, or commands that are still there count as gone`},
		{`warm_agent = "90s"`, "beat = \"2000000h\"\nanswer = \"2000000h\"", `times.late: beat 2000000h0m0s, answer 2000000h0m0s and late 35s together must stay below holder_lost 1m30s, or commands that are still there count as gone`},
		{`warm_agent = "90s"`, `round = "15s"`, `times.round: stale 15s must be more than two times round 15s, or a machine closes when one report is late`},
		{`warm_agent = "90s"`, `round = "7500ms"`, `times.round: stale 15s must be more than two times round 7.5s, or a machine closes when one report is late`},
		{`warm_agent = "90s"`, `stale = "10s"`, `times.round: stale 10s must be more than two times round 5s, or a machine closes when one report is late`},
		{`warm_agent = "90s"`, `round = "2562047h"`, `times.round: stale 15s must be more than two times round 2562047h0m0s, or a machine closes when one report is late`},
		{`warm_agent = "90s"`, `tick = "17500ms"`, `times.tick: late 35s must be more than two times tick 17.5s, or the controller goes on as after a restart again and again`},
		{`warm_agent = "90s"`, `late = "10s"`, `times.tick: late 10s must be more than two times tick 5s, or the controller goes on as after a restart again and again`},
		{`warm_agent = "90s"`, "round = \"45s\"\nstale = \"5m\"", `times.round: holder_lost 1m30s must be more than two times round 45s, or the controller ends the connection of an agent between two reports`},
		{`warm_agent = "90s"`, "round = \"2m\"\nstale = \"5m\"", `times.round: holder_lost 1m30s must be more than two times round 2m0s, or the controller ends the connection of an agent between two reports`},
		{`warm_agent = "90s"`, `tick = "99ms"`, `times.tick: 99ms is below 100ms`},
		{`warm_agent = "90s"`, `idle = "1ns"`, `times.idle: 1ns is below 100ms`},
		// what only package sched looks at
		{`exclusive = "lab"`, `exclusive = "gpu"`, `runner lab is exclusive to the label gpu but does not have it`},
	} {
		if strings.Count(office, c.old) == 0 {
			t.Fatalf("%q is not in the file", c.old)
		}
		path := write(t, strings.Replace(office, c.old, c.new, 1))
		m, err := LoadMachines(path)
		if m != nil || err == nil || err.Error() != path+": "+c.want {
			t.Errorf("%s -> %s\ngot  %v\nwant %s", c.old, c.new, err, c.want)
		}
	}
}

func TestListOfTables(t *testing.T) {
	_, err := LoadMachines(write(t, "[[runner]]\nnode = \"win-1\""))
	if err == nil || !strings.HasSuffix(err.Error(), ": runner: expected a table, found a list of tables") {
		t.Error(err)
	}
}

func TestUnreadableMachines(t *testing.T) {
	path := write(t, "here = \"lab-1\"\nutc_offset = +07:00\n")
	if _, err := LoadMachines(path); err == nil || !strings.HasPrefix(err.Error(), path+": ") || !strings.Contains(err.Error(), "line 2") {
		t.Errorf("no file and line: %v", err)
	}
	path = filepath.Join(t.TempDir(), "gone.toml")
	if _, err := LoadMachines(path); !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), path) {
		t.Errorf("no path: %v", err)
	}
}

func TestOffsets(t *testing.T) {
	for text, want := range map[string]int{"": 0, `utc_offset = "+00:00"`: 0, `utc_offset = "-03:30"`: -12600, `utc_offset = "+14:00"`: 50400} {
		if got := load(t, text).Offset; got != want {
			t.Errorf("%s: %d, not %d", text, got, want)
		}
	}
}

// underscored writes HolderLost as holder_lost.
func underscored(field string) string {
	var b strings.Builder
	for i, r := range field {
		if i > 0 && r >= 'A' && r <= 'Z' {
			b.WriteByte('_')
		}
		b.WriteRune(r)
	}
	return strings.ToLower(b.String())
}

// Every field has its key, also one that is added later. A key changes its own field and leaves the usual times in the others.
func TestTimes(t *testing.T) {
	fields := func(m *Machines) map[string]int64 {
		all := map[string]int64{}
		for _, v := range []reflect.Value{reflect.ValueOf(m.Sched.Times), reflect.ValueOf(m.Timing)} {
			for i := range v.NumField() {
				all[underscored(v.Type().Field(i).Name)] = v.Field(i).Int()
			}
		}
		return all
	}
	usual := fields(&Machines{Sched: sched.Config{Times: sched.DefaultTimes()}, Timing: DefaultTiming()})
	if len(usual) != 21 {
		t.Errorf("%d times", len(usual))
	}
	if got := fields(load(t, "")); !reflect.DeepEqual(got, usual) {
		t.Errorf("without [times]: %v", got)
	}
	for name, before := range usual {
		value, want := `"`+(time.Duration(before)+time.Millisecond).String()+`"`, before+int64(time.Millisecond)
		if name == "end_readings" {
			value, want = "7", 7
		}
		got := fields(load(t, "[times]\n"+name+" = "+value))
		if got[name] != want {
			t.Errorf("%s = %s gives %d", name, value, got[name])
		}
		got[name] = before
		if !reflect.DeepEqual(got, usual) {
			t.Errorf("%s changes another time: %v", name, got)
		}
	}
}
