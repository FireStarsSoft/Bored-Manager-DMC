package conf

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

const desk = `
machine    = "win-1"
controller = "lab-1"
program    = "/usr/local/bin/dmc"

[agent]
controller = "lab-1-agent"
`

func root() string {
	if runtime.GOOS == "windows" {
		return `C:\`
	}
	return "/"
}

func TestClient(t *testing.T) {
	ssh := Link{Controller: "lab-1", Program: "/usr/local/bin/dmc"}
	for name, c := range map[string]struct {
		text string
		want Client
	}{
		"usual": {desk, Client{Machine: "win-1", Command: ssh,
			Agent: Agent{Link: Link{Controller: "lab-1-agent", Program: ssh.Program}, Disk: root(), Distro: "docker-desktop"}}},
		"all of the agent": {desk + "program = \"/opt/dmc\"\ndisk = 'D:\\'\ndistro = \"Debian\"", Client{Machine: "win-1", Command: ssh,
			Agent: Agent{Link: Link{Controller: "lab-1-agent", Program: "/opt/dmc"}, Disk: `D:\`, Distro: "Debian"}}},
		"no agent": {desk[:strings.Index(desk, "[agent]")], Client{Machine: "win-1", Command: ssh,
			Agent: Agent{Link: Link{Program: ssh.Program}, Disk: root(), Distro: "docker-desktop"}}},
		"local": {"machine = \"lab-1\"\ncontroller = \"local\"", Client{Machine: "lab-1", Command: Link{Controller: "local"},
			Agent: Agent{Disk: root(), Distro: "docker-desktop"}}},
		"connect": {"machine = \"win-1/wsl\"\nconnect = [\"dmc\", \"gateway\"]\n[agent]\nconnect = [\"other\"]", Client{Machine: "win-1/wsl",
			Command: Link{Connect: []string{"dmc", "gateway"}},
			Agent:   Agent{Link: Link{Connect: []string{"other"}}, Disk: root(), Distro: "docker-desktop"}}},
		"another ssh for jobs": {fmt.Sprintf("ssh_for_jobs = '%s'\n", whole("a b")) + desk, Client{Machine: "win-1", Command: ssh, JobSSH: whole("a b"),
			Agent: Agent{Link: Link{Controller: "lab-1-agent", Program: ssh.Program}, Disk: root(), Distro: "docker-desktop"}}},
	} {
		t.Setenv("DMC_CONFIG", write(t, c.text))
		got, err := LoadClient()
		if err != nil || !reflect.DeepEqual(*got, c.want) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}

func TestRefusedClient(t *testing.T) {
	for _, c := range []struct{ old, new, want string }{
		{`machine    = "win-1"`, ``, `machine: missing: the name of this computer in the configuration of the controller`},
		{`controller = "lab-1"`, ``, `controller: missing: the SSH alias of the controller, or "local" on the same machine`},
		{`controller = "lab-1"`, `connect = []`, `controller: missing: the SSH alias of the controller, or "local" on the same machine`},
		{`controller = "lab-1"`, `connect = [""]`, `connect: the first text must be a program`},
		{`program    = "/usr/local/bin/dmc"`, ``, `program: missing: the full path of dmc on the controller`},
		{`controller = "lab-1-agent"`, `disk = "/srv"`, `agent.controller: missing: the SSH alias of the controller, or "local" on the same machine`},
		{`controller = "lab-1-agent"`, `reader = "x"`, `agent.reader: unknown key`},
		{`controller = "lab-1-agent"`, `Distro = "x"`, `agent.Distro: unknown key; did you mean distro?`},
		{`program  `, `programm  `, `programm: unknown key; did you mean program?`},
		{`"/usr/local/bin/dmc"`, `["dmc"]`, `program: expected text in quotes, found a list`},
		{`controller = "lab-1"`, "controller = \"lab-1\"\nssh_for_jobs = \"ssh\"", `ssh_for_jobs: "ssh" is not the whole path of a program. ` + singleQuotes},
		{`controller = "lab-1"`, "controller = \"lab-1\"\nssh_for_jobs = \"\"", `ssh_for_jobs: "" is not the whole path of a program. ` + singleQuotes},
		{`controller = "lab-1"`, fmt.Sprintf("controller = \"lab-1\"\nssh_for_jobs = %q", root()+"a\nb"), fmt.Sprintf("ssh_for_jobs: %q is not the whole path of a program. ", root()+"a\nb") + singleQuotes},
	} {
		if !strings.Contains(desk, c.old) {
			t.Fatalf("%q is not in the file", c.old)
		}
		path := write(t, strings.Replace(desk, c.old, c.new, 1))
		t.Setenv("DMC_CONFIG", path)
		got, err := LoadClient()
		if got != nil || err == nil || err.Error() != path+": "+c.want {
			t.Errorf("%s -> %s\ngot  %v\nwant %s", c.old, c.new, err, c.want)
		}
	}
}

// Without DMC_CONFIG the file is in the folder of the user, which every system finds by a variable of its own.
func TestWhereTheClientIs(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"AppData", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(name, dir)
	}
	t.Setenv("DMC_CONFIG", "")
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "dmc", "client.toml")

	_, err = LoadClient()
	if !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), path) {
		t.Fatalf("no path: %v", err)
	}
	// The example in the error is a file that works.
	_, example, _ := strings.Cut(err.Error(), "for example:\n")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(example), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadClient()
	if err != nil || c.Machine != "win-1" || strings.Count(example, "\n") != 2 {
		t.Errorf("%+v, %v from\n%s", c, err, example)
	}

	other := filepath.Join(t.TempDir(), "other.toml")
	t.Setenv("DMC_CONFIG", other)
	if _, err := LoadClient(); !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), other) {
		t.Errorf("DMC_CONFIG is not used: %v", err)
	}
}
