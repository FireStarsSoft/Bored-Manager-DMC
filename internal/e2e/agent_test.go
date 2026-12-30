package e2e

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// oneMachine is this computer alone, so that nothing else is measured.
func (d *desk) oneMachine(first string) {
	text := fmt.Sprintf("%s\n"+noSpeed+"\n[node.linux-1]\nkind = %q\nreserve = { cpu = 1, ram = 1", first, runtime.GOOS)
	if runtime.GOOS == "windows" {
		text += ", commit = 1"
	}
	d.write("cluster.toml", text+" }\n\n[runner.linux-1]\nnode = \"linux-1\"\nlabels = [\"x64\"]\n"+machines[strings.Index(machines, "[times]"):])
}

// placed ends the test where no agent may run: inside WSL, as administrator, or without a desktop. There the refusal is what counts.
func (d *desk) placed(p *process) {
	d.Helper()
	d.allowed(p.text())
	for _, why := range []string{"session of the desktop", "another agent runs"} {
		if strings.Contains(p.text(), why) {
			d.Skip(p.text())
		}
	}
}

// allowed is the same for what any agent has said, with only two of the reasons: inside WSL, and as administrator, as on the computers of GitHub
// with Windows.
func (d *desk) allowed(text string) {
	d.Helper()
	for _, why := range []string{"no agent runs inside WSL", "the agent must not run as administrator"} {
		if strings.Contains(text, why) {
			d.Skip(text)
		}
	}
}

func (d *desk) measured() {
	d.Helper()
	d.until("this computer is measured", func() string {
		m := d.queue().Machines[0]
		if m.Read.IsZero() || m.Total.CPU == 0 || m.Total.Mem == 0 {
			return fmt.Sprintf("%+v", m)
		}
		return ""
	})
}

// dmc agent and dmc probe with the real computer below them.
func TestAgent(t *testing.T) {
	for _, way := range []string{"gateway", "local"} {
		t.Run(way, func(t *testing.T) { testAgent(t, way) })
	}
}

func testAgent(t *testing.T, way string) {
	d := newDesk(t)
	agent := fmt.Sprintf("connect = [%q, \"gateway\", \"--role\", \"agent\", \"--machine\", \"linux-1\", \"--socket\", %q]", dmc, d.socket)
	if way == "local" { // as on the machine of the controller, with the usual socket: the agent itself says that it is one
		t.Setenv("XDG_RUNTIME_DIR", d.dir)
		t.Setenv("LocalAppData", d.dir)
		d.socket = filepath.Join(d.dir, "dmc", "control.sock")
		agent = `controller = "local"`
	}
	d.oneMachine("")
	d.controller()
	d.write("client.toml", fmt.Sprintf("machine = \"linux-1\"\nconnect = [%q, \"gateway\", \"--socket\", %q]\n\n[agent]\n%s\n", dmc, d.socket, agent))
	p := d.start("agent")
	d.until("the agent says something", func() string {
		if p.text() == "" {
			return "nothing"
		}
		return ""
	})
	d.placed(p)
	d.measured()
	if runtime.GOOS != "windows" || way == "local" {
		return
	}
	if _, errs, code := d.run("agent"); code != 2 || !strings.Contains(errs, "another agent runs on this computer already") {
		t.Errorf("a second agent: code %d, %q", code, errs)
	}
}

func TestTheControllerMeasuresItsOwnMachine(t *testing.T) {
	d := newDesk(t)
	d.oneMachine(`here = "linux-1"`)
	p := d.start("controller", "--config", d.dir+"/cluster.toml", "--dir", d.dir+"/state", "--socket", d.socket)
	d.until("the controller listens, or says why not", func() string {
		if p.text() == "" {
			return "nothing"
		}
		return ""
	})
	d.placed(p)
	d.measured()
}

func TestProbe(t *testing.T) {
	t.Parallel() // it measures for five seconds
	d := newDesk(t)
	cmd := exec.Command(dmc, "probe", "--json")
	cmd.Env = append(cmd.Environ(), "DMC_CONFIG="+d.dir+"/none.toml")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	a := decode(t, string(out))
	if m := a.Machines[0]; m.Name != "here" || !m.Open || m.Total.CPU == 0 || m.Total.Mem == 0 || m.Disk == nil || a.Format != view.Version {
		t.Errorf("%+v", m)
	}
	if a.Controller.Version != release {
		t.Errorf("it says that it is %q", a.Controller.Version)
	}
}
