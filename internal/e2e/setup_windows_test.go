package e2e

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	win "golang.org/x/sys/windows"

	"github.com/FireStarsSoft/DevMachinesController/internal/host"
)

// launch starts a program as the task scheduler does: with no console and no handles. conhost ends at once when its stdin does.
func launch(program string, args []string, _ string) (pid int, err error) {
	line, err := win.UTF16PtrFromString(win.ComposeCommandLine(append([]string{program}, args...)))
	if err != nil {
		return 0, err
	}
	var p win.ProcessInformation
	if err := win.CreateProcess(nil, line, nil, nil, false, win.DETACHED_PROCESS, nil, nil, &win.StartupInfo{}, &p); err != nil {
		return 0, err
	}
	win.CloseHandle(p.Thread)
	win.CloseHandle(p.Process)
	return int(p.ProcessId), nil
}

// fall ends what start has started, with all below it.
func (y standSystem) fall(t *testing.T, name string) {
	b, _ := os.ReadFile(y.file(name + ".pids"))
	os.Remove(y.file(name + ".pids"))
	for _, text := range strings.Fields(string(b)) {
		var pid int
		var since uint64
		fmt.Sscanf(text, "%d-%d", &pid, &since)
		parts := below(t, pid, since) // before that one is gone, for what is below it is known by its number
		endTagged(text)
		for pid, o := range parts {
			endOne(pid, o.born)
		}
	}
}

// The real SSH server of Microsoft, as the installer writes it down and with the command of its task: the key for jobs signs in, and nothing
// else does.
func TestTheRealServerForJobs(t *testing.T) {
	t.Parallel()
	ssh := filepath.Join(os.Getenv("SystemRoot"), "System32", "OpenSSH", "ssh.exe")
	if _, err := os.Stat(ssh); err != nil || os.Getenv("DMC_TEST_OPENSSH") == "" {
		t.Skip("this needs ssh.exe, and DMC_TEST_OPENSSH has to name OpenSSH-Win64.zip")
	}
	d := newDesk(t)
	d.patient()
	w := d.way()
	d.controller()
	d.realDoor(w)
	c, _, _ := d.installs("new")
	c.more = append(c.more, "DMC_TEST_TERMINAL=1")
	word := sshKey(t, filepath.Join(c.dir, "key-for-jobs"))
	sshKey(t, filepath.Join(c.dir, "another-key"))
	onlyMine(t, filepath.Join(c.dir, "key-for-jobs"))
	onlyMine(t, filepath.Join(c.dir, "another-key"))
	out, errs, code := c.types("y\n", "install", "--join", d.invite("linux-1"), "--jobs", word)
	port := regexp.MustCompile(`answers on 127\.0\.0\.1:(\d+)|listens on 127\.0\.0\.1:(\d+)`).FindStringSubmatch(out)
	if code != 0 || port == nil || !strings.Contains(out, "SSH server answers, the key is in place.") || !strings.Contains(out, "Fingerprint of this SSH server: SHA256:") {
		t.Fatalf("code %d, %s%s", code, out, errs)
	}
	call := func(key string, args ...string) (string, error) {
		all := append([]string{"-F", "NUL", "-i", filepath.Join(c.dir, key), "-p", port[1] + port[2], "-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes",
			"-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=NUL", "-o", "ConnectTimeout=20"}, args...)
		ctx, stop := context.WithTimeout(t.Context(), 30*time.Second)
		defer stop()
		b, err := exec.CommandContext(ctx, ssh, all...).CombinedOutput()
		return string(b), err
	}
	if out, err := call("key-for-jobs", "127.0.0.1", "echo %OS% has said it"); err != nil || !strings.Contains(out, "Windows_NT has said it") {
		t.Errorf("a job cannot sign in: %v, %s", err, out)
	}
	keys := filepath.Join(c.dir, "dmc-agent", "openssh", "authorized_keys") // the server passes over a byte order mark, and the installer counts on that
	b, err := os.ReadFile(keys)
	if err := errors.Join(err, os.WriteFile(keys, append([]byte("\ufeff"), b...), 0o600)); err != nil {
		t.Fatal(err)
	}
	if out, err := call("key-for-jobs", "127.0.0.1", "echo in"); err != nil {
		t.Errorf("behind a byte order mark the key does not count: %v, %s", err, out)
	}
	if out, err := call("another-key", "127.0.0.1", "echo in"); err == nil {
		t.Errorf("another key signs in: %s", out)
	}

	// In a session of that server, what would stop the agent does not begin.
	agent := c.status()
	another := filepath.Join(c.dir, "down", "another.exe")
	d.copies(d.self(), another, "another")
	for text, args := range map[string][]string{"An uninstall": {"uninstall"}, "An update": {"install"}} {
		lines := []string{"@echo off"}
		for _, v := range append([]string{"LocalAppData=" + c.dir}, append(c.more, "DMC_TEST_SELF="+another)...) { // sshd gives a session none of these
			lines = append(lines, `set "`+v+`"`)
		}
		lines = append(lines, `if not "%LocalAppData%"=="`+c.dir+`" exit /b 99`, `if not "%DMC_TEST_SYSTEM%"=="`+filepath.Join(c.dir, "system")+`" exit /b 99`, // never the real one
			`"`+c.program[0]+`" `+strings.Join(append(c.program[1:len(c.program):len(c.program)], args...), " "))
		file := filepath.Join(c.dir, "down", "typed.cmd")
		if err := os.WriteFile(file, []byte(strings.Join(lines, "\r\n")+"\r\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := call("key-for-jobs", "127.0.0.1", `"`+file+`"`)
		var ended *exec.ExitError
		if !errors.As(err, &ended) || ended.ExitCode() != 2 || !strings.Contains(out, "This session comes through dmc-agent. "+text+" stops that") {
			t.Errorf("%s in a session: %v, %s", text, err, out)
		}
	}
	if s := c.status(); s.State != host.Up || !s.Since.Equal(agent.Since) {
		t.Errorf("the agent is another one, or does not run: %+v, before %+v", s, agent)
	}

	out, errs, code = c.types("", "install", "--jobs", word)
	if code != 0 || !strings.Contains(out, fmt.Sprintf("answers on 127.0.0.1:%s", port[1]+port[2])) || strings.Contains(out, "[y/N]") {
		t.Errorf("the same again: code %d, %s%s", code, out, errs)
	}
	out, errs, code = c.types("", "uninstall")
	if code != 0 {
		t.Errorf("uninstall: code %d, %s%s", code, out, errs)
	}
	if out, err := call("key-for-jobs", "127.0.0.1", "echo in"); err == nil {
		t.Errorf("after uninstall it still answers: %s", out)
	}
	if _, err := os.Stat(filepath.Join(c.dir, "dmc-agent")); err == nil {
		t.Error("the folder is still there")
	}
}
