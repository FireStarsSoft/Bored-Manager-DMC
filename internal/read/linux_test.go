package read

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

const (
	bootID  = "11111111-2222-3333-4444-555555555555\n"
	meminfo = "MemTotal:       1000 kB\nMemFree:         100 kB\nMemAvailable:    400 kB\n"
	system  = "sys/fs/cgroup/system.slice/"
	user    = "sys/fs/cgroup/user.slice/user-1000.slice/user@1000.service/"
)

// stat has four threads. The first line is what the tests change.
func stat(sum string) string {
	return "cpu  " + sum + "\ncpu0 1 1 1 1 1 1 1 1 1 1\ncpu1 1 1 1 1 1 1 1 1 1 1\ncpu2 1 1 1 1 1 1 1 1 1 1\ncpu3 1 1 1 1 1 1 1 1 1 1\nintr 5 5\nctxt 9\n"
}

func (f tree) machine() {
	f.put("proc/stat", stat("100 0 100 1000 100 0 0 0 50 0"))
	f.put("proc/meminfo", meminfo)
	f.put("proc/sys/kernel/random/boot_id", bootID)
}

func (f tree) group(path, usec, current string) {
	f.put(path+"/cpu.stat", "usage_usec "+usec+"\nuser_usec 1\n")
	f.put(path+"/memory.current", current+"\n")
	f.put(path+"/memory.stat", "anon 5\nfile 9\ninactive_anon 7\nactive_anon 8\ninactive_file 100\nactive_file 200\nslab_reclaimable 50\n")
	f.put(path+"/memory.events", "low 0\nmax 7\noom 3\noom_kill 2\noom_group_kill 0\n")
	f.put(path+"/memory.max", "max\n")
	f.put(path+"/cpu.max", "max 100000\n")
	f.put(path+"/cgroup.events", "populated 1\nfrozen 0\n")
}

func newLinux(t *testing.T, f tree, d *fakeDocker) (*linux, *clock) {
	c := newClock()
	return &linux{o: Options{Disk: "/data", Temp: true}, root: f.root, disk: disk{path: "/data", room: someRoom}, now: c.now, docker: newDocker(d.dial)}, c
}

func first(t *testing.T, r Reader) {
	t.Helper()
	if _, err := r.Read(t.Context(), false); !errors.Is(err, ErrFirst) {
		t.Fatalf("the first round gives %v", err)
	}
}

func good(t *testing.T, r Reader) Round {
	t.Helper()
	got, err := r.Read(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestMachineOfLinux(t *testing.T) {
	f := newTree(t)
	f.machine()
	l, c := newLinux(t, f, newFakeDocker(t))
	first(t, l)
	c.pass(5 * time.Second)
	// Of 200 more, 90 are used: user 30, system 20, irq 10, softirq 10, steal 20. idle 100 and iowait 10 are not. guest is in user.
	f.put("proc/stat", stat("130 0 120 1100 110 10 10 20 80 0"))
	got := good(t, l)
	want := Round{Boot: strings.TrimSpace(bootID), Docker: "docker-1", Total: view.Level{CPU: 4000, Mem: 1000 << 10},
		Used: view.Level{CPU: 1800, Mem: 600 << 10}, Disk: 5 << 30, DiskSize: 10 << 30}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	// Without time there is no mean, whether the kernel or this program saw none pass.
	c.pass(time.Second)
	if _, err := l.Read(t.Context(), false); !errors.Is(err, ErrFirst) {
		t.Errorf("without a tick: %v", err)
	}
	f.put("proc/stat", stat("130 0 120 1200 110 10 10 20 80 0"))
	if _, err := l.Read(t.Context(), false); !errors.Is(err, ErrFirst) {
		t.Errorf("without time: %v", err)
	}
	// Counts that go down a little.
	f.put("proc/stat", stat("120 0 120 1300 110 10 10 20 80 0"))
	c.pass(5 * time.Second)
	if got := good(t, l); got.Used.CPU != 0 {
		t.Errorf("CPU %d", got.Used.CPU)
	}
	f.put("proc/sys/kernel/random/boot_id", "another\n")
	f.put("proc/stat", stat("200 0 200 2300 110 10 10 20 80 0"))
	c.pass(time.Second)
	if _, err := l.Read(t.Context(), false); !errors.Is(err, ErrFirst) {
		t.Errorf("after a restart: %v", err)
	}
}

func TestNumbersAndIDs(t *testing.T) {
	for text, want := range map[string]int64{"7": 7, "-7": 0, "max": 0, "": 0, "99999999999999999999": 0} {
		if got := number(text); got != want {
			t.Errorf("%q gives %d", text, got)
		}
	}
	for text, want := range map[string]bool{id("a"): true, id("a")[1:]: false, id("a") + "0": false, id("g"): false, id("A"): false, id("/"): false} {
		if isID(text) != want {
			t.Errorf("%q: %v", text, !want)
		}
	}
}

func TestWhatCannotBeRead(t *testing.T) {
	for name, broken := range map[string]func(tree, *linux){
		"boot":         func(f tree, _ *linux) { f.remove("proc/sys/kernel/random/boot_id") },
		"stat":         func(f tree, _ *linux) { f.remove("proc/stat") },
		"short stat":   func(f tree, _ *linux) { f.put("proc/stat", "cpu 1 2\ncpu0 1 2\n") },
		"meminfo":      func(f tree, _ *linux) { f.remove("proc/meminfo") },
		"no available": func(f tree, _ *linux) { f.put("proc/meminfo", "MemTotal: 1000 kB\n") },
		"no total":     func(f tree, _ *linux) { f.put("proc/meminfo", "MemAvailable: 400 kB\n") },
		"disk":         func(_ tree, l *linux) { l.disk.room = noRoom },
	} {
		t.Run(name, func(t *testing.T) {
			f := newTree(t)
			f.machine()
			l, c := newLinux(t, f, newFakeDocker(t))
			first(t, l)
			c.pass(time.Second)
			room := l.disk.room
			broken(f, l)
			if _, err := l.Read(t.Context(), false); err == nil || errors.Is(err, ErrFirst) {
				t.Fatalf("got %v", err)
			}
			// It begins anew, so the time without numbers is in no mean.
			f.machine()
			l.disk.room = room
			f.put("proc/stat", stat("900 0 100 1000 100 0 0 0 50 0"))
			first(t, l)
		})
	}
}

func TestContainersOfLinux(t *testing.T) {
	a, b, stopped := id("a"), id("b"), id("c")
	f, d := newTree(t), newFakeDocker(t)
	f.machine()
	d.list = "[" + strings.Join([]string{
		container(a, "running", `"/web/db","/shop-j1-db-1"`, `"dmc.job":"j1","com.docker.compose.project":"shop-j1"`),
		container(b, "paused", `"/other"`, ``),
		container(stopped, "exited", `"/old"`, `"com.docker.compose.project":"shop"`),
		container("not-an-id", "running", `"/x"`, ``),
	}, ",") + "]"
	f.group(system+"docker-"+a+".scope", "1000000", "1000")
	f.group(system+"docker.service", "77", "1000")
	f.group("sys/fs/cgroup/docker/buildkit", "77", "1000")
	l, c := newLinux(t, f, d)
	first(t, l)
	c.pass(5 * time.Second)
	f.put("proc/stat", stat("200 0 200 1100 100 0 0 0 50 0"))
	f.group(system+"docker-"+a+".scope", "4000000", "1000")
	f.put(system+"docker-"+a+".scope/memory.max", "4096\n")
	f.put(system+"docker-"+a+".scope/cpu.max", "150000 100000\n")
	f.group("sys/fs/cgroup/docker/"+b, "500000", "250") // new, and less memory than its files
	got := good(t, l)
	want := []Container{
		{ID: a, Name: "shop-j1-db-1", Job: "j1", Compose: "shop-j1", Running: true, Measured: true, Use: view.Amount{CPU: 600, Mem: 650},
			Limit: view.Amount{CPU: 1500, Mem: 4096}, OOM: 2},
		{ID: b, Name: "other", Running: true, New: true, Measured: true, Use: view.Amount{CPU: 100}, OOM: 2},
		{ID: stopped, Name: "old", Compose: "shop"},
	}
	if !reflect.DeepEqual(got.Containers, want) {
		t.Errorf("got  %+v\nwant %+v", got.Containers, want)
	}

	// Started again under the same ID, and one that cannot have used so much.
	c.pass(5 * time.Second)
	f.put("proc/stat", stat("300 0 300 1200 100 0 0 0 50 0"))
	f.group(system+"docker-"+a+".scope", "1000000", "1000")
	f.group("sys/fs/cgroup/docker/"+b, "900500000", "250")
	got = good(t, l)
	if a, b := got.Containers[0].Use.CPU, got.Containers[1].Use.CPU; a != 200 || b != 4000 {
		t.Errorf("CPU %d and %d", a, b)
	}
}

// The cgroup of a container is there a moment before Docker says that it runs, and goes a moment before Docker says that it ended.
// A container is work as soon as one of them knows it, and Docker is asked again until they agree.
func TestKernelAndDockerDisagree(t *testing.T) {
	a := id("a")
	f, d := newTree(t), newFakeDocker(t)
	f.machine()
	l, c := newLinux(t, f, d)
	first(t, l)
	n := int64(0)
	round := func() (Container, bool) {
		t.Helper()
		n++
		f.put("proc/stat", stat(strconv.FormatInt(100+100*n, 10)+" 0 100 1000 100 0 0 0 0 0"))
		c.pass(5 * time.Second)
		d.took()
		r := good(t, l)
		if len(r.Containers) != 1 {
			t.Fatalf("%+v", r.Containers)
		}
		return r.Containers[0], len(d.took()) > 0
	}
	docker := func(state string) {
		d.set(func() { d.list = "[" + container(a, state, `"/x"`, "") + "]" })
	}
	check := func(what string, asked, running, measured bool) {
		t.Helper()
		got, did := round()
		if did != asked || got.Running != running || got.Measured != measured || (got.Use.Mem > 0) != measured {
			t.Errorf("%s: asked %v, %+v", what, did, got)
		}
	}

	f.group(system+"docker-"+a+".scope", "1000000", "1000")
	docker("created")
	check("it starts", true, true, true)
	if err := l.Limit(t.Context(), a, view.Amount{CPU: 1000}); err != nil {
		t.Errorf("it runs, so it can have a limit: %v", err)
	}
	docker("running")
	check("Docker is asked again", true, true, true)
	check("they agree", false, true, true)

	f.remove(system + "docker-" + a + ".scope")
	check("it ends", true, true, false)
	if err := l.Limit(t.Context(), a, view.Amount{CPU: 1000}); err == nil {
		t.Error("a limit on a container of which nobody knows the limits")
	}
	docker("exited")
	check("Docker is asked again", true, false, false)
	check("they agree again", false, false, false)

	docker("running") // its cgroup is in a place where nobody looks
	late := 0
	for got, did := round(); !got.Running; got, did = round() {
		if late++; did || late > 12 {
			t.Fatalf("after %d rounds: asked %v, %+v", late, did, got)
		}
	}
	for range 24 { // two minutes
		check("the kernel would not show its end", true, true, false)
	}
	docker("exited")
	check("so its end is seen at once", true, false, false)
	check("they agree once more", false, false, false)

	docker("created") // Docker never comes to know it
	f.group(system+"docker-"+a+".scope", "1000000", "1000")
	asked := 0
	for range 11 {
		if _, did := round(); did {
			asked++
		}
	}
	if asked != 3 { // at once, and twice more
		t.Errorf("asked %d times", asked)
	}
}

func TestPartOfACgroup(t *testing.T) {
	for _, name := range []string{"", "memory.max", "cpu.max", "memory.current"} {
		files := map[string]string{"cpu.stat": "usage_usec 5\n", "memory.max": "max\n", "cpu.max": "max 100000\n", "memory.current": "7\n"}
		delete(files, name)
		if g, ok := linuxGroup(func(file string) string { return files[file] }); !ok || g.whole != (name == "") {
			t.Errorf("without %q: %+v", name, g)
		}
	}
}

// A disk that hangs costs its machine the round, and not the program.
func TestDiskThatHangs(t *testing.T) {
	hang, asked := make(chan struct{}), 0
	d := disk{path: "/data", room: func(string) (int64, int64, error) { asked++; <-hang; return 7, 9, nil }}
	for range 3 {
		begin := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		if _, _, err := d.look(ctx); err == nil || !strings.Contains(err.Error(), "does not answer") || !strings.Contains(err.Error(), "/data") {
			t.Errorf("got %v", err)
		}
		if took := time.Since(begin); took >= diskWait {
			t.Errorf("it took %v", took)
		}
		cancel()
	}
	close(hang)
	if n, all, err := d.look(t.Context()); n != 7 || all != 9 || err != nil || asked != 1 {
		t.Errorf("%d of %d, %v, asked %d times", n, all, err, asked)
	}
	if n, all, err := d.look(t.Context()); n != 7 || all != 9 || err != nil || asked != 2 {
		t.Errorf("%d of %d, %v, asked %d times", n, all, err, asked)
	}
	t.Run("in a round", func(t *testing.T) {
		f := newTree(t)
		f.machine()
		l, _ := newLinux(t, f, newFakeDocker(t))
		hang := make(chan struct{})
		defer close(hang)
		l.disk.room = func(string) (int64, int64, error) { <-hang; return 1, 2, nil }
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		if _, err := l.Read(ctx, false); err == nil || errors.Is(err, ErrFirst) {
			t.Errorf("got %v", err)
		}
	})
}

func TestUnits(t *testing.T) {
	f := newTree(t)
	f.machine()
	inside := []string{
		user + "app.slice/dmc-chat-j2.service",
		user + "app.slice/app-x.slice/dmc-chat-j1.scope",
		user + "dmc-chat-j3.scope",
		system + "dmc-chat-j2.service",
		user + "app.slice/dmc-chat-j10.service", // of dmc run --there
	}
	for _, p := range append([]string{
		user + "app.slice/other.service",
		user + "app.slice/other.service/dmc-chat-j8.service", // made by the program of another unit, and counted there
		user + "app.slice/dmc-chat-j9.timer",
		system + "dmc-chat-j7.service",
		user + "app.slice/dmc-chat-j11.service", // of that only its holder is left
	}, inside...) {
		f.group(p, "50000", "1000")
	}
	f.put(system+"dmc-chat-j7.service/cgroup.events", "populated 0\n")
	for name, job := range map[string]string{"j10": "populated 1\n", "j11": "populated 0\n"} {
		f.put(user+"app.slice/dmc-chat-"+name+".service/hold/cgroup.events", "populated 1\n")
		f.put(user+"app.slice/dmc-chat-"+name+".service/job/cgroup.events", job)
	}
	l, c := newLinux(t, f, newFakeDocker(t))
	first(t, l)
	c.pass(5 * time.Second)
	f.put("proc/stat", stat("200 0 200 1100 100 0 0 0 50 0"))
	for i, p := range inside {
		f.put(p+"/cpu.stat", "usage_usec "+[]string{"150000", "250000", "350000", "450000", "550000"}[i]+"\n")
	}
	got := good(t, l).Units
	// Two may have one name. Which of them comes first does not matter.
	slices.SortFunc(got, func(a, b Unit) int { return int(a.Use.CPU - b.Use.CPU) })
	want := []Unit{
		{"dmc-chat-j2.service", view.Amount{CPU: 20, Mem: 650}},
		{"dmc-chat-j1.scope", view.Amount{CPU: 40, Mem: 650}},
		{"dmc-chat-j3.scope", view.Amount{CPU: 60, Mem: 650}},
		{"dmc-chat-j2.service", view.Amount{CPU: 80, Mem: 650}},
		{"dmc-chat-j10.service", view.Amount{CPU: 100, Mem: 650}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestTemperature(t *testing.T) {
	f := newTree(t)
	l := &linux{root: f.root}
	check := func(want float64) {
		t.Helper()
		if got := l.temp(); got != want {
			t.Errorf("got %v, want %v", got, want)
		}
	}
	check(0)
	f.put("sys/class/thermal/thermal_zone0/temp", "45000\n")
	f.put("sys/class/thermal/thermal_zone1/temp", "48500\n")
	check(48.5)
	f.put("sys/class/hwmon/hwmon0/name", "nvme\n")
	f.put("sys/class/hwmon/hwmon0/temp1_input", "90000\n")
	check(48.5)
	for i, chip := range []string{"coretemp", "k10temp", "cpu_thermal", "zenpower"} {
		dir := "sys/class/hwmon/hwmon" + string(rune('1'+i))
		f.put(dir+"/name", chip+"\n")
		f.put(dir+"/temp1_input", []string{"30000", "31000", "32000", "33000"}[i])
		f.put(dir+"/temp2_input", "-128000")
		f.put(dir+"/temp3_input", "255000")
		f.put(dir+"/temp1_max", "100000")
		check(float64(30 + i))
	}
	f.machine()
	d := newFakeDocker(t)
	for _, asked := range []bool{true, false} {
		l, c := newLinux(t, f, d)
		l.o.Temp = asked
		f.machine()
		first(t, l)
		c.pass(5 * time.Second)
		f.put("proc/stat", stat("200 0 200 1100 100 0 0 0 50 0"))
		if got := good(t, l).TempC; (got == 33) != asked || (got == 0) == asked {
			t.Errorf("asked %v: %v", asked, got)
		}
	}
}
