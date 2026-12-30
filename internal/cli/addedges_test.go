package cli

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/setup"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/site"
)

// onlyInside is a Windows that is only measured. The jobs go into its WSL.
const onlyInside = `[node.win-2]
id = "m5"
kind = "windows"
reserve = { cpu = 2, ram = 10, commit = 10 }
[node."win-2/wsl"]
id = "m6"
kind = "wsl-vm"
parent = "win-2"
reserve = { cpu = 1, ram = 1 }
[runner.wsl]
node = "win-2/wsl"
labels = ["linux", "docker", "remote"]
ssh = "win-2"
exclusive = "remote"
allow = ["shop"]
`

func TestOnlyTheOneInsideTakesJobs(t *testing.T) {
	y := newYard(t)
	y.write("machines.d/win-2.toml", onlyInside)
	y.Restart(context.Background())
	y.mu.Lock()
	y.join("win-2")
	y.mu.Unlock()
	out, errs, code := y.add("win-2", "y", "", "2")
	unseen(t, errs, "only measured", "takes no jobs", "Container jobs")
	if says := "Only win-2/wsl takes jobs. For jobs in Windows itself write a runner into ~/.config/dmc/machines.d/win-2.toml, then type dmc agent add win-2 again.\n"; strings.Count(errs, says) != 1 {
		t.Errorf("it is not said once how Windows itself gets jobs:\n%s", errs)
	}
	see(t, errs, "Make a new line for win-2? [y/N]", "win-2 takes no new job from now on, until it is tested.", "Joined", "win-2 is open for jobs", "--runner wsl --there")
	see(t, out, " --jobs ", " --wsl }", "Host win-2")
	if code != codeOK || y.happened() != "code, sign in, start" || len(y.marks()) > 0 || !y.isOpen("win-2/wsl") {
		t.Errorf("exit code %d, %s, marks %q", code, y.happened(), y.marks())
	}

	// Nobody uses the line: it is given back.
	y.onCode, y.left = nil, 0
	_, errs, code = y.add("win-2", "y", "")
	see(t, errs, "win-2 has not joined", "Nobody has used the line, so nothing is different from before it. win-2 is open for jobs.")
	if code != codeAway || len(y.marks()) > 0 {
		t.Errorf("exit code %d, marks %q", code, y.marks())
	}
}

// A line for a machine that is only measured closes it too, for the case that somebody writes a runner for it. The end takes that back.
func TestTheMarkOfAMeasuredMachine(t *testing.T) {
	y := newYard(t)
	y.measured("win-2")
	y.onCode, y.left = nil, 0
	_, errs, code := y.add("win-2", "2", "y")
	see(t, errs, "win-2 has not joined, and the line is no longer good.")
	unseen(t, errs, "open for jobs", "takes no new job")
	if code != codeAway || len(y.marks()) > 0 {
		t.Errorf("exit code %d, marks %q", code, y.marks())
	}

	// Somebody writes the runner while the line is there.
	y.left = 900
	y.onCode = func(y *yard) {
		if len(y.marks()) == 0 {
			t.Error("a line is good, and there is no mark")
		}
		y.write("machines.d/more.toml", "[runner.big]\nnode = \"win-2\"\nlabels = [\"windows\"]\nssh = \"win-2\"\n")
		y.join("win-2")
	}
	_, errs, code = y.add("win-2", "2", "y")
	see(t, errs, "it does not have the runner big of machines.d/more.toml yet. win-2 takes no new job until dmc agent add opens it. Restart the controller")
	if strings.Count(errs, "ype dmc agent add win-2 again") != 1 {
		t.Errorf("it says twice what to type:\n%s", errs)
	}
	if code != codeAway || len(y.marks()) == 0 {
		t.Errorf("exit code %d, marks %q", code, y.marks())
	}
}

// Somebody has corrected ssh in the file, and has not restarted the controller. dmc run would go the old way.
func TestTheControllerHasAnotherAlias(t *testing.T) {
	y := newYard(t)
	runner := func(ssh string) {
		y.write("machines.d/jobs.toml", "[runner.big]\nnode = \"win-2\"\nlabels = [\"windows\"]\nssh = \""+ssh+"\"\n")
	}
	y.measured("win-2")
	runner("old-box")
	y.write("machines.d/.win-2.add", "{}\n")
	y.Restart(context.Background())
	runner("win-2")
	_, errs, code := y.add("win-2", "n", "", "2")
	see(t, errs, `the running controller has win-2 in another way than its files: it still has ssh = "old-box" for the runner big, and machines.d/jobs.toml says "win-2". win-2 takes no new job until dmc agent add opens it.`,
		"Restart the controller on its machine: systemctl --user restart dmc-controller.service. Then type dmc agent add win-2 again\n")
	if code != codeAway || y.happened() != "" || len(y.tried) > 0 {
		t.Errorf("exit code %d, %s, ssh was asked for %q", code, y.happened(), y.tried)
	}
	y.shut("win-2")

	y.Restart(context.Background())
	_, errs, code = y.add("win-2", "n", "", "2")
	if code != codeOK || slices.ContainsFunc(y.tried, func(alias string) bool { return alias != "win-2" }) {
		t.Errorf("exit code %d, ssh was asked for %q\n%s", code, y.tried, errs)
	}

	// A runner that the controller has not read at all.
	y = newYard(t)
	y.measured("win-2")
	runner("win-2")
	_, errs, code = y.add("win-2", "n", "", "2")
	see(t, errs, "it does not have the runner big of machines.d/jobs.toml yet. win-2 takes no new job until dmc agent add opens it. Restart the controller")
	unseen(t, errs, "is open")
	if code != codeAway || len(y.tried) > 0 || len(y.marks()) != 1 {
		t.Errorf("exit code %d, ssh was asked for %q, marks %q", code, y.tried, y.marks())
	}
	y.Restart(context.Background()) // as he was told
	y.shut("win-2")
	_, errs, code = y.add("win-2", "n", "", "2")
	unseen(t, errs, "Open it again as it was?")
	if code != codeOK || y.happened() != "sign in, start" || !y.isOpen("win-2") {
		t.Errorf("exit code %d, %s\n%s", code, y.happened(), errs)
	}
}

// What is asked here is what the controller takes. A machine can have other names from before, and then the test needs one that is good.
func TestAProjectThatNoJobCanHave(t *testing.T) {
	y := newYard(t)
	_, errs, code := y.add("win-2", "windows", "1", "", "3d-shop", "shop-", "shop", "1", "", "y", "2")
	see(t, errs, `"3d-shop"`, "with a letter first and no - at the end", `"shop-"`, "win-2 is open for jobs")
	if code != codeOK || y.project != "shop" {
		t.Errorf("exit code %d, tested for %q", code, y.project)
	}
	y.write("machines.d/win-2.toml", strings.ReplaceAll(y.file("win-2.toml"), `["shop"]`, `["3d-shop", "chat"]`))
	y.Restart(context.Background())
	if _, errs, code = y.add("win-2", "n", "", "2"); code != codeOK || y.project != "chat" {
		t.Errorf("exit code %d, tested for %q\n%s", code, y.project, errs)
	}
}

func TestAKeyThatAsksForItsPassphrase(t *testing.T) {
	y := newYard(t)
	y.silent = errors.New("anna@win-2: Permission denied (publickey).")
	_, errs, code := y.add("win-2", windowsJobs...)
	see(t, errs, "  fail  ssh win-2      signs in, as anna, but only when it can ask you something", "Without one ssh win-2 says: anna@win-2: Permission denied (publickey).",
		"When the key needs its passphrase, add it with ssh-add, or let win-2 use a key without one.", " win-2 stays closed. Then type dmc agent add win-2 to go on.")
	if strings.Contains(errs, " For that the service ssh-agent has to run, and Windows does not start it by itself. win-2") != (runtime.GOOS == "windows") {
		t.Errorf("the service of Windows:\n%s", errs)
	}
	unseen(t, errs, "status")
	see(t, errs, "Starting a test command", "  fail  ssh win-2") // it takes up to 40 seconds, so something is said before it
	if code != codeAway || y.happened() != "restart, code, sign in" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
	y.shut("win-2")
}

func TestCtrlCWhileTheLineIsMade(t *testing.T) {
	y := newYard(t)
	y.add("win-2", windowsJobs...)
	ctx, stop := context.WithCancel(context.Background())
	y.eachStep(func(what string) {
		if what == "to the other half: "+site.Invite {
			stop()
		}
	})
	_, errs, code := y.addWith(ctx, "win-2", strings.NewReader("y\n\n\n"))
	see(t, errs, "Make a new line for win-2?", "win-2 takes no new job from now on, until it is tested. Jobs that run there go on.", "Stopped. What is done stays; dmc agent add win-2 goes on from here.")
	if code != codeStopped {
		t.Errorf("exit code %d", code)
	}
	y.shut("win-2")
}

// Its file has a runner, and the controller has not read that: no job can go there, so nothing has to be waited for.
func TestRemovingBeforeTheControllerKnowsTheRunner(t *testing.T) {
	y := newYard(t)
	y.write("machines.d/win-2.toml", "[node.win-2]\nid = \"m5\"\nkind = \"windows\"\nreserve = { cpu = 2, ram = 10, commit = 10 }\n")
	y.Restart(context.Background())
	y.write("machines.d/win-2.toml", y.file("win-2.toml")+"[runner.win-2]\nnode = \"win-2\"\nlabels = [\"windows\"]\nssh = \"win-2\"\n")
	tickMost = 10 * time.Second
	begun := time.Now()
	errs, code := y.remove("win-2")
	see(t, errs, "win-2 is removed.")
	if code != codeOK || time.Since(begun) > 5*time.Second {
		t.Errorf("exit code %d after %v", code, time.Since(begun))
	}
}

// dmc-agent install reads the key again. What it does not take has to be refused here, before anybody carries the line to another computer.
func TestTheInstallerTakesTheSameKeys(t *testing.T) {
	blob := func(parts ...string) string {
		var b []byte
		for _, part := range parts {
			b = append(binary.BigEndian.AppendUint32(b, uint32(len(part))), part...)
		}
		return base64.StdEncoding.EncodeToString(b)
	}
	long := strings.Repeat("k", 32)
	good := blob("ssh-ed25519", long)
	raw, _ := base64.StdEncoding.DecodeString(good)
	const at = "@" + "openssh.com"
	const secure, cert = "sk-ssh-ed25519" + at, "ssh-ed25519-cert-v01" + at
	loose := blob("ssh-rsa", "abc", long+"x")
	texts := map[string]bool{
		"ssh-ed25519 " + good:                                                  true,
		"ssh-rsa " + blob("ssh-rsa", "abc", long):                              true,
		"ecdsa-sha2-nistp521 " + blob("ecdsa-sha2-nistp521", "nistp521", long): true,
		secure + " " + blob(secure, long, "ssh:"):                              true,
		"ssh-dss " + blob("ssh-dss", long, long):                               false,
		cert + " " + blob(cert, long):                                          false,
		"ssh-ed25519 " + base64.StdEncoding.EncodeToString(raw[:len(raw)-9]):   false, // it has lost its end
		"ssh-rsa" + at + " " + blob("ssh-rsa"+at, "abc", long):                 false,
		"ssh-ed25519 " + blob("ssh-ed25519"):                                   false,
		"ssh-rsa " + strings.TrimRight(loose, "=")[:len(strings.TrimRight(loose, "="))-1] + "/" + strings.Repeat("=", strings.Count(loose, "=")): false, // bits that belong to nothing
	}
	for text, want := range texts {
		path := filepath.Join(t.TempDir(), "key.pub")
		if err := os.WriteFile(path, []byte(text+" anna@pc\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		key, err := publicKey(path)
		_, over := setup.ReadKey(strings.Fields(text)[1])
		if (err == nil) != want || (over == nil) != want {
			t.Errorf("%s: here %q, %v; the installer says %v", text, key, err, over)
		}
	}
}
