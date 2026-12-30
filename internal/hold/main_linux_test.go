package hold

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// able skips where nobody is signed in with a systemd of its own, as in a container.
func able(t *testing.T) {
	if out, err := exec.Command("systemctl", "--user", "show", "--property=Version").CombinedOutput(); err != nil {
		t.Skipf("systemd does not run for this user: %v: %s", err, out)
	}
}

// growing is for Windows: here a process begins in its group.
func growing() int { return 94 }

func apart(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

func isHolder(pid int, base string) bool {
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	return strings.Contains(string(b), base)
}

// cannotSpawn makes systemd refuse, until mend.
func (p *place) cannotSpawn() (mend func()) {
	return p.systemd("echo no bus >&2; exit 1")
}

// systemd puts a script in the place of systemd-run.
func (p *place) systemd(script string) (mend func()) {
	p.t.Helper()
	if err := os.Mkdir(p.path("bin"), 0o700); err != nil {
		p.t.Fatal(err)
	}
	p.file("bin/systemd-run", "#!/bin/sh\n"+script+"\n")
	os.Chmod(p.path("bin/systemd-run"), 0o700)
	p.shell = []string{"sh", "-c", `PATH="` + p.path("bin") + `:$PATH"; exec "$0" "$@"`}
	return func() { os.Remove(p.path("bin/systemd-run")) }
}

// What the control groups say of the unit of a holder: only what is in its group for the command counts, and nothing is known without them.
func TestLivesByTheControlGroups(t *testing.T) {
	p := &place{t: t, base: t.TempDir()}
	const unit = "dmc-test-j1.service"
	top, slice := p.path("user@1000.service"), p.path("user@1000.service/app.slice/app-x.slice/")
	put := func(dir, text string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "cgroup.events"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(what string, works, known bool) {
		t.Helper()
		if w, k := livesIn(top, unit); w != works || k != known {
			t.Errorf("%s: %v, %v", what, w, k)
		}
	}
	check("no control groups", false, false)
	put(top, "populated 1\n")
	put(filepath.Join(slice, "dmc-test-j2.service", "job"), "populated 1\n")
	put(filepath.Join(top, "app.slice", "other.service", unit, "job"), "populated 1\n") // inside another unit it is not one of systemd
	check("no such unit", false, true)
	put(filepath.Join(slice, unit), "populated 1\n")
	put(filepath.Join(slice, unit, "hold"), "populated 1\n")
	check("before the command", false, true)
	put(filepath.Join(slice, unit, "job"), "populated 1\nfrozen 1\n")
	check("at work", true, true)
	put(filepath.Join(slice, unit, "job"), "populated 0\nfrozen 0\n")
	check("only the holder is left", false, true)
	os.Remove(filepath.Join(slice, unit, "job", "cgroup.events"))
	os.Mkdir(filepath.Join(slice, unit, "job", "cgroup.events"), 0o700)
	check("it cannot be read", false, false)
}

// The holder reads the agent.toml of the one who starts it, also when systemd has another folder for that than the session.
func TestHoldConfigFolder(t *testing.T) {
	p := newPlace(t, nil)
	p.systemd(`printf '%s\n' "$@" >'` + p.path("said") + "'")
	t.Setenv("PATH", p.path("bin")+":"+os.Getenv("PATH"))
	for _, folder := range []string{"/srv/some where", ""} {
		t.Setenv("XDG_CONFIG_HOME", folder)
		if err := options(p.base, p.s).spawn(t.Context(), newRequest(nil), p.base); err != nil {
			t.Fatal(err)
		}
		if said := p.read("said"); !strings.Contains(said, "\n--setenv=XDG_CONFIG_HOME="+folder+"\n") {
			t.Errorf("%q:\n%s", folder, said)
		}
	}
}

// systemd does not answer. The caller hears signs of life in the meantime, and then that nothing was started.
func TestHoldSystemdHangs(t *testing.T) {
	t.Parallel()
	p := newPlace(t, func(s *setup) { s.Times.Silence, s.Times.First = time.Second, 3*time.Second })
	p.systemd("exec sleep 20")
	q := newRequest(p.do("exit", "0", p.path("ran")))
	at := time.Now()
	if e := p.call(q, nil).ends(Refused, 0); !e.Never || e.Code != 69 || p.count() != 1 {
		t.Errorf("%+v after %d connections", e, p.count())
	}
	if took := time.Since(at); took < 2*time.Second || took > 10*time.Second {
		t.Errorf("it took %v", took)
	}
	if !p.gone(q) || p.read("ran") != "" {
		t.Error("the record is ", p.state(q))
	}
}

func isAlive(pid int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	return err == nil && !strings.Contains(string(b), ") Z ")
}

// usedCPU is the time on a processor of the whole tree, of which pid is one.
func usedCPU(t *testing.T, _ Request, pid int) time.Duration {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
	if err != nil {
		t.Fatal(err)
	}
	_, group, _ := strings.Cut(strings.TrimSpace(string(b)), "::")
	b, err = os.ReadFile(filepath.Join("/sys/fs/cgroup", group, "cpu.stat"))
	if err != nil {
		t.Fatal(err)
	}
	var us int64
	fmt.Sscanf(string(b), "usage_usec %d", &us)
	return time.Duration(us) * time.Microsecond
}

// The seat has said how much the command may use, and systemd sees to it.
func TestHoldAmounts(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	q := newRequest(p.do("tick", p.path("ticks")))
	q.CPU, q.Mem = 1500, 256<<20
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	out, err := exec.Command("systemctl", "--user", "show", q.unit(), "--property=MemoryMax,MemorySwapMax,CPUQuotaPerSecUSec,Delegate").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"MemoryMax=268435456\n", "MemorySwapMax=0\n", "CPUQuotaPerSecUSec=1.500000s\n", "Delegate=yes\n"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pidIn(t, p.read("ticks")))); !strings.HasSuffix(strings.TrimSpace(string(b)), "/"+q.unit()+".service/job") {
		t.Errorf("the command is in %s", b)
	}
	c.Stop()
	c.Stop()
	c.Wait()
}

// block makes a file unreadable, for root too, and its holder cannot write it anew.
func block(t *testing.T, path string) (release func()) {
	t.Helper()
	until(t, "a moment without a write", func() bool { return !errors.Is(os.Mkdir(path+".tmp", 0o700), os.ErrExist) })
	b, err := os.ReadFile(path) // now nobody writes it
	if err == nil {
		err = os.WriteFile(path, []byte("no JSON"), 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	release = sync.OnceFunc(func() { os.WriteFile(path, b, 0o600); os.Remove(path + ".tmp") })
	t.Cleanup(release) // the test can end before it
	return release
}

func closed(t *testing.T, path string, _ bool) {
	t.Helper()
	i, err := os.Lstat(path)
	if err != nil {
		t.Error(err)
	} else if i.Mode().Perm()&0o077 != 0 {
		t.Errorf("%s has %v", path, i.Mode())
	}
}

// What the command makes is as open as what the same command would make in a shell there.
func TestHoldUmask(t *testing.T) {
	t.Parallel()
	for _, mask := range []string{"0022", "0002"} {
		p := newPlace(t, nil)
		p.shell = []string{"sh", "-c", "umask " + mask + `; exec "$0" "$@"`}
		c := p.call(newRequest([]string{"sh", "-c", "umask"}), nil)
		c.ends(Ended, 0)
		if got := strings.TrimSpace(c.out.String()); got != mask {
			t.Errorf("the command has the umask %s, and the connection %s", got, mask)
		}
	}
}

// Many small processes use up the memory of the seat. The kernel ends some of them, and not the holder, which counts to the same limit.
func TestHoldOutOfMemory(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	q := newRequest(p.do("tick", p.path("ticks")))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	score := func(pid int) (n int) {
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/oom_score_adj", pid))
		if err != nil {
			t.Error(err)
		}
		fmt.Sscan(string(b), &n)
		return n
	}
	if own, its := score(p.pid(q)), score(pidIn(t, p.read("ticks"))); its != min(own+300, 1000) {
		t.Errorf("the holder has %d, and the command %d", own, its)
	}
	// With -race the holder is three times as large. The seat is always so many times larger than it that the score decides, and not its own size.
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", p.pid(q)))
	_, size, _ := strings.Cut(string(b), "VmRSS:")
	var kib int64
	if fmt.Sscan(size, &kib); kib == 0 {
		t.Fatalf("nobody knows how large the holder is: %s", b)
	}
	const usual = 120 << 20
	mem := max(usual, 10*kib<<10)
	c.Stop()
	c.Stop()
	c.Wait()

	q = newRequest([]string{"sh", "-c", fmt.Sprintf(`i=0; while [ $i -lt %d ]; do sh -c "sleep 2; :" & i=$((i+1)); done; wait`, 400*mem/usual)})
	q.Mem = mem
	if e := p.call(q, nil).Wait(); e.What != Ended {
		t.Errorf("%+v", e)
	}
}

func link(t *testing.T, at, to string) {
	t.Helper()
	if err := os.Symlink(to, at); err != nil {
		t.Fatal(err)
	}
}

func TestMountIn(t *testing.T) {
	const info = "36 35 98:0 / /data rw,noatime master:1 - ext4 /dev/sdb rw\n40 36 0:41 / /data/my\\040jobs/tmp/net rw - nfs 192.0.2.7:/x rw\n"
	for folder, want := range map[string]string{
		"/data/my jobs/tmp": "/data/my jobs/tmp/net", "/data/my jobs/tmp/net": "/data/my jobs/tmp/net",
		"/data/my jobs/tm": "", "/data/my jobs/tmp/net/x": "", "/data/jobs": "",
	} {
		if got := mountIn(info, folder); got != want {
			t.Errorf("%s: %q, want %q", folder, got, want)
		}
	}
}
