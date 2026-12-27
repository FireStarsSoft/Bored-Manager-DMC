package read

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// wslTest is a vm with the stand-in for wsl.exe.
type wslTest struct {
	*vm
	tree
	docker *fakeDocker
	clock  *clock
	up     bool // the virtual machine
}

func newWSL(t *testing.T) *wslTest {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	w := &wslTest{tree: newTree(t), docker: newFakeDocker(t), clock: newClock(), up: true}
	t.Setenv(standIn, w.root)
	w.vm, err = newVM(Options{Distro: "docker-desktop", Disk: "/some $(where)"}, vm{
		exe: exe, hide: func(*exec.Cmd) {}, alive: func() (bool, error) { return w.up, nil }, now: w.clock.now, docker: newDocker(w.docker.dial),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.vm.Close() })
	w.put("running", "demo\r\ndocker-desktop\r\n")
	w.round(1)
	return w
}

// round makes the answer of the loop. n says how far the counts are.
func (w *wslTest) round(n int64) {
	c := id("a")
	lines := []string{"disk 10 4096", "/proc/stat:cpu  " + strconv.FormatInt(n*100, 10) + " 0 0 " + strconv.FormatInt(n*300, 10) + " 0 0 0 0 0 0",
		"/proc/stat:cpu0 1", "/proc/stat:cpu1 1", "/proc/meminfo:MemTotal:  1000 kB", "/proc/meminfo:MemAvailable:  400 kB",
		"/proc/sys/kernel/random/boot_id:" + strings.TrimSpace(bootID),
		c + "/cpu.stat:usage_usec " + strconv.FormatInt(n*500000, 10), c + "/cpu.max:150000 100000", c + "/memory.current:1000",
		c + "/memory.stat:inactive_file 100", c + "/memory.stat:active_file 200", c + "/memory.events:max 9", c + "/memory.events:oom_kill 2",
		c + "/memory.max:max", "buildkit/cpu.stat:usage_usec 5", "end", ""}
	w.put("round", strings.Join(lines, "\n"))
}

// calls returns how wsl.exe was called since the last time.
func (w *wslTest) calls() []string {
	b, _ := os.ReadFile(filepath.Join(w.root, "calls"))
	w.remove("calls")
	return strings.FieldsFunc(string(b), func(r rune) bool { return r == '\n' })
}

const list = `["1","-l","--running","--quiet"]`

func TestWSLIsRead(t *testing.T) {
	w := newWSL(t)
	c := id("a")
	w.docker.list = "[" + container(c, "running", `"/one"`, `"dmc.job":"j1"`) + "]"
	first(t, w)
	w.clock.pass(time.Second)
	w.round(2)
	got := good(t, w)
	want := Round{Boot: strings.TrimSpace(bootID), Docker: "docker-1", Total: view.Level{CPU: 2000, Mem: 1000 << 10},
		Used: view.Level{CPU: 500, Mem: 600 << 10}, Disk: 40960, Containers: []Container{{ID: c, Name: "one", Job: "j1", Running: true, Measured: true,
			Use: view.Amount{CPU: 500, Mem: 700}, Limit: view.Amount{CPU: 1500}, OOM: 2}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	// One list, one start, and only the constant in the command.
	calls := w.calls()
	if len(calls) != 2 || calls[0] != list || !strings.HasPrefix(calls[1], `["1","-d","docker-desktop","--exec","sh","-c","IFS= read`) ||
		strings.Contains(calls[1], "where") {
		t.Errorf("calls: %q", calls)
	}
	in, _ := os.ReadFile(filepath.Join(w.root, "stdin"))
	if string(in) != "/some $(where)\ngo\ngo\n" {
		t.Errorf("stdin: %q", in)
	}
	w.docker.took()
	if err := w.Limit(t.Context(), c, view.Amount{CPU: 1000}); err != nil || len(w.docker.took()) != 2 {
		t.Errorf("limit: %v", err)
	}
	// The end of the input is enough for it to end.
	w.vm.Close()
	if calls := w.calls(); len(calls) != 1 || calls[0] != "ended" {
		t.Errorf("after Close: %q", calls)
	}
	if err := w.Limit(t.Context(), c, view.Amount{CPU: 1000}); err == nil || len(w.docker.took()) != 0 {
		t.Errorf("limit after Close: %v", err)
	}
	w.clock.pass(time.Second)
	w.round(3)
	first(t, w)
}

// Nothing here may start WSL: the only call is the list.
func TestWSLIsNeverStarted(t *testing.T) {
	for name, x := range map[string]struct {
		running string
		up      bool
		broken  bool
		off     bool
		say     string
	}{
		"nothing runs":           {running: "There is no distribution that runs.\r\n", off: true},
		"nothing, in no words":   {running: "", off: true},
		"it is only going down":  {running: "There is no distribution that runs.\r\n", up: true, say: "still is"},
		"wsl.exe is broken":      {running: "Some words.\r\nCode: Wsl/Service/E_FAIL\r\n", say: "E_FAIL"},
		"another one runs":       {running: "demo\r\n", up: true, say: "docker-desktop is not running, only demo"},
		"two in UTF-16":          {running: "d\x00e\x00m\x00o\x00\r\x00\n\x00", say: "cannot understand"},
		"one with a longer name": {running: "docker-desktop-data\r\n", up: true, say: "is not running"},
		"Docker does not answer": {running: "docker-desktop\r\n", up: true, broken: true, say: "Docker does not answer"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWSL(t)
			w.put("running", x.running)
			w.up, w.docker.broken = x.up, x.broken
			for range 2 {
				_, err := w.Read(t.Context(), true)
				if err == nil || errors.Is(err, ErrFirst) || errors.Is(err, ErrOff) != x.off || !strings.Contains(err.Error(), x.say) {
					t.Errorf("got %v", err)
				}
				if calls := w.calls(); len(calls) != 1 || calls[0] != list {
					t.Errorf("calls: %q", calls)
				}
			}
		})
	}
	t.Run("off for a long time", func(t *testing.T) {
		w := newWSL(t)
		w.put("running", "")
		w.up = false
		off := func(what string, asked bool) {
			t.Helper()
			w.clock.pass(5 * time.Second)
			if _, err := w.Read(t.Context(), false); !errors.Is(err, ErrOff) {
				t.Errorf("%s: %v", what, err)
			}
			if calls := w.calls(); len(calls) > 0 != asked {
				t.Errorf("%s: calls %q", what, calls)
			}
		}
		off("the first time", true)
		off("to be sure", true)
		for range 5 {
			off("still", false)
		}
		off("after half a minute", true)
		off("still", false)
		w.put("running", "docker-desktop\r\n")
		w.up = true
		first(t, w) // at once
	})
	t.Run("nobody knows", func(t *testing.T) {
		w := newWSL(t)
		w.put("running", "")
		w.alive = func() (bool, error) { return false, errors.New("no rights") }
		if _, err := w.Read(t.Context(), false); err == nil || errors.Is(err, ErrOff) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("no wsl.exe", func(t *testing.T) {
		w := newWSL(t)
		w.exe, w.up = filepath.Join(w.root, "none"), false
		if _, err := w.Read(t.Context(), false); err == nil || errors.Is(err, ErrOff) {
			t.Errorf("got %v", err)
		}
	})
}

// Two rounds without Docker, and the program inside ends. It comes back only with Docker.
func TestWSLIsLeftWhenDockerIsSilent(t *testing.T) {
	w := newWSL(t)
	first(t, w)
	silent := func(n int64) Round {
		w.round(n)
		w.clock.pass(time.Minute)
		w.docker.set(func() { w.docker.broken = true })
		return good(t, w)
	}
	if r := silent(2); r.NoDocker == nil || r.Used.CPU != 500 || w.inside == nil {
		t.Fatalf("the first silent round: %+v", r)
	}
	w.docker.set(func() { w.docker.broken = false })
	w.round(3)
	w.clock.pass(time.Second)
	good(t, w)
	if silent(4); w.inside == nil {
		t.Fatal("rounds that do not follow each other were counted together")
	}
	if r := silent(5); r.NoDocker == nil || w.inside != nil {
		t.Fatalf("the second silent round: %+v", r)
	}
	if calls := w.calls(); len(calls) != 3 || calls[2] != "ended" {
		t.Errorf("calls: %q", calls)
	}
	if _, err := w.Read(t.Context(), false); err == nil || errors.Is(err, ErrFirst) {
		t.Errorf("got %v", err)
	}
	if calls := w.calls(); len(calls) != 1 || calls[0] != list {
		t.Errorf("calls: %q", calls)
	}
	w.docker.set(func() { w.docker.broken = false })
	first(t, w)
}

func TestTheProgramInsideFails(t *testing.T) {
	for _, x := range []struct{ round, say string }{
		{"die", "it broke"},
		{"endless", "has ended"},
		{"hang", "deadline"},
		{"end\n", "cannot read"},
	} {
		t.Run(x.round, func(t *testing.T) {
			w := newWSL(t)
			first(t, w)
			w.put("round", x.round)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			if x.round == "hang" {
				cancel()
				ctx, cancel = context.WithTimeout(t.Context(), 300*time.Millisecond)
			}
			defer cancel()
			if _, err := w.Read(ctx, false); err == nil || !strings.Contains(err.Error(), x.say) {
				t.Errorf("got %v", err)
			}
			// It looks again whether WSL runs before it starts another one.
			w.calls()
			w.round(9)
			first(t, w)
			if calls := w.calls(); len(calls) != 2 || calls[0] != list {
				t.Errorf("calls: %q", calls)
			}
		})
	}
	t.Run("no disk", func(t *testing.T) {
		w := newWSL(t)
		text, _ := os.ReadFile(filepath.Join(w.root, "round"))
		w.put("round", strings.Replace(string(text), "disk 10 4096\n", "", 1))
		if _, err := w.Read(t.Context(), false); err == nil || !strings.Contains(err.Error(), "where") {
			t.Errorf("got %v", err)
		}
	})
}

func TestOptionsOfWSL(t *testing.T) {
	for _, o := range []Options{{}, {Distro: "a b"}, {Distro: "x\ny"}, {Distro: "demo", Disk: `C:\`}, {Distro: "demo", Disk: "/a\nb"}} {
		if _, err := newVM(o, vm{}); err == nil {
			t.Errorf("%+v is taken", o)
		}
	}
}

// The loop itself, in the shell and with the grep and stat of this system, over a folder in place of the cgroups.
func TestLoop(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs /proc")
	}
	const real = "/sys/fs/cgroup/docker"
	f := newTree(t)
	c := id("a")
	run := func(disk string) *inside {
		if strings.Count(loop, real) != 1 {
			t.Fatal("the folder is not there once")
		}
		in, err := enter(exec.Command("sh", "-c", strings.Replace(loop, real, "'"+f.root+"/groups'", 1)), disk)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(in.close)
		return in
	}
	look := func(in *inside) (kernel, error) {
		t.Helper()
		lines, err := in.ask(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return vmKernel(Options{Disk: "/x"}, lines)
	}
	disk := f.root + "/a $(touch bad) 'b' %s"
	if err := os.Mkdir(disk, 0o700); err != nil {
		t.Fatal(err)
	}
	in := run(disk)
	k, err := look(in)
	if err != nil || k.disk <= 0 || k.total.CPU < 1000 || k.total.Mem == 0 || k.used.Mem == 0 || k.all == 0 || len(k.boot) != 36 || len(k.containers) != 0 {
		t.Fatalf("%v: %+v", err, k)
	}
	// The folder is made with the first container, long after the loop has begun.
	f.group("groups/"+c, "5", "1000")
	f.group("groups/buildkit", "5", "1000")
	f.put("groups/"+c+"/memory.max", "4096\n")
	f.put("groups/"+c+"/cpu.max", "50000 100000\n")
	k, err = look(in)
	want := map[string]group{c: {cpu: 5, mem: 700, limit: view.Amount{CPU: 500, Mem: 4096}, oom: 2, whole: true}}
	if err != nil || !reflect.DeepEqual(k.containers, want) {
		t.Errorf("%v: got %+v", err, k.containers)
	}
	f.remove("groups/" + c)
	if k, err = look(in); err != nil || len(k.containers) != 0 {
		t.Errorf("%v: got %+v", err, k.containers)
	}
	if _, err := look(run(f.root + "/none")); err == nil {
		t.Error("a disk that is not there has room")
	}
	if k, err := look(run("")); err != nil || k.disk <= 0 {
		t.Errorf("without a disk: %v, %d", err, k.disk)
	}
}
