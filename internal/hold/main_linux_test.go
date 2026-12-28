package hold

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

// block makes a file unreadable, for root too.
func block(t *testing.T, path string) (release func()) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err == nil {
		err = os.WriteFile(path, []byte("no JSON"), 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	return func() { os.WriteFile(path, b, 0o600) }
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
	c.Stop()
	c.Stop()
	c.Wait()

	q = newRequest([]string{"sh", "-c", `i=0; while [ $i -lt 400 ]; do sh -c "sleep 2; :" & i=$((i+1)); done; wait`})
	q.Mem = 120 << 20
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
