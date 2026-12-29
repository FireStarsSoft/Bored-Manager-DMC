package e2e

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/door"
)

func account(t *testing.T) string {
	t.Helper()
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	return u.Username
}

// onlyMine has nothing to do: the test has made the file for itself alone.
func onlyMine(*testing.T, string) {}

func processes(t *testing.T) map[int]one {
	t.Helper()
	found, err := filepath.Glob("/proc/[0-9]*/stat")
	if err != nil {
		t.Fatal(err)
	}
	list := map[int]one{}
	for _, path := range found {
		b, err := os.ReadFile(path)
		if err != nil {
			continue // it has ended meanwhile
		}
		text := string(b) // 12 (a name) S 1 ...
		from, to := strings.Index(text, "("), strings.LastIndex(text, ")")
		rest := strings.Fields(text[to+1:])
		if rest[0] == "Z" {
			continue
		}
		pid, _ := strconv.Atoi(strings.TrimSpace(text[:from]))
		parent, _ := strconv.Atoi(rest[1])
		since, _ := strconv.ParseUint(rest[19], 10, 64)
		list[pid] = one{parent, text[from+1 : to], since}
	}
	return list
}

// The way over ssh to the machine of the controller, with an ssh that only starts what it is told, as the one over there would. With a
// key for CI or for an agent it starts something else, and that has no way to the door.
func TestConnectFromAnotherMachine(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	c := d.computer("far")
	w := d.knows(c.key())
	d.controller()
	d.standDoor(w, "15m")
	c.takesJobs(w, w.address, d.echo("127.0.0.1:0").port)
	c.begin("run")
	d.standing()
	bin := filepath.Join(d.dir, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	d.write("client.toml", "machine = \"win-1\"\ncontroller = \"lab-1\"\nprogram = \"dmc-there\"\n")
	run := func(forced string) (string, string, int) {
		t.Helper()
		// What comes after the name of the machine is for the shell over there. Its dmc knows the socket by its own configuration.
		script := "#!/bin/sh\nwhile [ \"$1\" != lab-1 ]; do shift; done\nshift 2\n" + forced
		if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		cmd := d.command(t.Context(), "client.toml", "connect", "linux-1")
		cmd.Env = append(cmd.Env, "PATH="+bin+":"+os.Getenv("PATH"))
		var errs strings.Builder
		cmd.Stdin, cmd.Stderr = strings.NewReader("hello"), &errs
		out, _ := cmd.Output()
		return string(out), errs.String(), cmd.ProcessState.ExitCode()
	}
	if out, errs, code := run(fmt.Sprintf("eval exec %q \"$@\" --socket %q\n", dmc, d.socket)); code != 0 || out != greeting+"hello"+farewell || errs != "" {
		t.Errorf("the owner: code %d, %q, %s", code, out, errs)
	}
	if _, errs, code := run(fmt.Sprintf("eval exec %q \"$@\" --socket %q\n", dmc, d.dir+"/nowhere/control.sock")); code != 69 || !strings.Contains(errs, "on the machine of the controller: no door runs here") {
		t.Errorf("no door: code %d, %s", code, errs)
	}
	for _, role := range []string{"ci", "agent"} {
		out, errs, code := run(fmt.Sprintf("exec %q gateway --role %s --machine linux-1 --socket %q\n", dmc, role, d.socket))
		if code == 0 || out != "" || !strings.Contains(errs, "your own") {
			t.Errorf("a key of %s: code %d, %q, %s", role, code, out, errs)
		}
		if _, a := d.owner(door.Ask{Want: door.AskWho}); a.Machines[0].Carries != 0 {
			t.Errorf("a key of %s: %+v", role, a.Machines)
		}
	}
}

// born is when a process was started; 0: there is none.
func born(pid int) uint64 {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0
	}
	rest := strings.Fields(string(b[strings.LastIndex(string(b), ")")+1:]))
	if rest[0] == "Z" {
		return 0
	}
	since, _ := strconv.ParseUint(rest[19], 10, 64)
	return since
}

// endOne ends the process with this number that was started then.
func endOne(pid int, since uint64) bool {
	return born(pid) == since && syscall.Kill(pid, syscall.SIGKILL) == nil
}
