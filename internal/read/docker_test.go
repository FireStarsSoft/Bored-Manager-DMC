package read

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

var all = []string{"GET /_ping", "GET /v1.51/info", "GET /v1.51/containers/json?all=1"}

// named asks for a round in which the kernel has these containers.
func named(d *docker, now time.Time, fresh bool, running ...string) Round {
	var r Round
	for _, id := range running {
		r.Containers = append(r.Containers, Container{ID: id, Running: true, Measured: true, OOM: 1})
	}
	d.name(context.Background(), &r, now, fresh)
	return r
}

func TestWhenDockerIsAsked(t *testing.T) {
	f, c := newFakeDocker(t), newClock()
	d := newDocker(f.dial)
	// Docker and the kernel have the same containers.
	ask := func(why string, want, fresh bool, running ...string) {
		t.Helper()
		var list []string
		for _, id := range running {
			list = append(list, container(id, "running", `"/one"`, ""))
		}
		f.set(func() { f.list = "[" + strings.Join(list, ",") + "]" })
		r := named(d, c.now(), fresh, running...)
		if r.NoDocker != nil || r.Docker != "docker-1" || len(r.Containers) != len(running) || r.Containers[0].Name != "one" {
			t.Errorf("%s: %+v", why, r)
		}
		if got := f.took(); want && !slices.Equal(got, all) || !want && got != nil {
			t.Errorf("%s: asked %q", why, got)
		}
	}
	a, b := id("a"), id("b")
	ask("the first time", true, false, a)
	c.pass(59 * time.Second)
	ask("nothing new", false, false, a)
	ask("fresh", true, true, a)
	c.pass(59 * time.Second)
	ask("nothing new since then", false, false, a)
	c.pass(time.Second)
	ask("after a minute", true, false, a)
	ask("one more", true, false, a, b)
	ask("another order", false, false, b, a)
	ask("one less", true, false, a)
	ask("another one", true, false, b)
}

// Rounds come every second, but nothing asks Docker more often than it has to be.
func TestDockerInFastRounds(t *testing.T) {
	a := id("a")
	for _, x := range []struct {
		what    string
		list    string
		running []string
		every   time.Duration
		rounds  int
		want    int
	}{
		// Docker knows nothing of a container for 10 seconds: a new one may be so slow to come. After that there is no reason to ask on.
		{"the kernel has one more", "[]", []string{a}, time.Second, 40, 11},
		{"the same, ten times as fast", "[]", []string{a}, 100 * time.Millisecond, 400, 12},
		{"the same, as slow as before", "[]", []string{a}, 5 * time.Second, 8, 3},
		// It runs, says Docker, but its cgroup is somewhere else: this goes on for as long as it runs.
		{"Docker has one more", "[" + container(a, "restarting", `"/x"`, "") + "]", nil, time.Second, 40, 16},
		{"the same, as slow as before", "[" + container(a, "restarting", `"/x"`, "") + "]", nil, 5 * time.Second, 8, 8},
	} {
		f, c := newFakeDocker(t), newClock()
		f.list = x.list
		d := newDocker(f.dial)
		asked := 0
		for range x.rounds {
			named(d, c.now(), false, x.running...)
			asked += len(f.took()) / len(all)
			c.pass(x.every)
		}
		if asked != x.want {
			t.Errorf("%s: asked %d times, want %d", x.what, asked, x.want)
		}
	}
}

func TestDockerThatDoesNotAnswer(t *testing.T) {
	f, c := newFakeDocker(t), newClock()
	d := newDocker(f.dial)
	named(d, c.now(), false)
	for name, x := range map[string]struct {
		change func()
		say    string
	}{
		"error":   {func() { f.broken = true }, "not ready"},
		"windows": {func() { f.info = `{"ID":"docker-1","OSType":"windows"}` }, "windows"},
		"no ID":   {func() { f.info = `{"OSType":"linux"}` }, "ID"},
		"version": {func() { f.version = "../x" }, "not ready"},
		"no JSON": {func() { f.list = "<html>" }, "understand"},
		"long":    {func() { f.list = strings.Repeat(" ", dockerMost) + "[]" }, "too long"},
	} {
		info, version, list := f.info, f.version, f.list
		f.set(x.change)
		r := named(d, c.now(), true, id("a"))
		if r.NoDocker == nil || !strings.Contains(r.NoDocker.Error(), x.say) || r.Containers != nil || r.Docker != "" {
			t.Errorf("%s: %+v", name, r)
		}
		f.set(func() { f.broken, f.info, f.version, f.list = false, info, version, list })
		f.took()
		// It is asked again at once, although nothing has changed.
		if r := named(d, c.now(), false); r.NoDocker != nil || len(f.took()) != 3 {
			t.Errorf("%s: not asked again: %v", name, r.NoDocker)
		}
	}
}

// A Docker that hangs costs a part of the round, not the round.
func TestDockerThatHangs(t *testing.T) {
	f := newFakeDocker(t)
	f.hangs = make(chan struct{})
	defer close(f.hangs)
	d := newDocker(f.dial)
	ctx, cancel := context.WithTimeout(t.Context(), 600*time.Millisecond)
	defer cancel()
	var r Round
	d.name(ctx, &r, time.Now(), false)
	if !errors.Is(r.NoDocker, context.DeadlineExceeded) || ctx.Err() != nil {
		t.Errorf("Docker: %v, the round: %v", r.NoDocker, ctx.Err())
	}
	if strings.Contains(r.NoDocker.Error(), "http://") {
		t.Errorf("the address in %q means nothing to anybody", r.NoDocker)
	}
}

func TestLimit(t *testing.T) {
	f := newFakeDocker(t)
	a, stopped := id("a"), id("b")
	f.list = "[" + container(a, "running", `"/one"`, "") + "," + container(stopped, "exited", `"/two"`, "") + "]"
	d := newDocker(f.dial)
	named(d, time.Now(), false, a)
	f.took()
	limit := func(id string, cpu, mem int64) (string, error) {
		err := d.limit(t.Context(), id, view.Amount{CPU: cpu, Mem: mem})
		asked := slices.DeleteFunc(f.took(), func(s string) bool { return s == "GET /_ping" })
		return strings.Join(asked, "; "), err
	}
	for _, x := range []struct {
		cpu, mem int64
		body     string
	}{
		{1500, 4 << 30, `{"Memory":4294967296,"MemorySwap":4294967296,"NanoCpus":1500000000}`},
		{1500, 0, `{"NanoCpus":1500000000}`},
		{0, 4 << 30, `{"Memory":4294967296,"MemorySwap":4294967296}`},
	} {
		asked, err := limit(a, x.cpu, x.mem)
		if want := "POST /v1.51/containers/" + a + "/update " + x.body; err != nil || asked != want {
			t.Errorf("%v\ngot  %s\nwant %s", err, asked, want)
		}
	}
	for name, x := range map[string]struct {
		id       string
		cpu, mem int64
	}{
		"stopped": {stopped, 1000, 0}, "unknown": {id("c"), 1000, 0}, "a path": {a + "/../" + a, 1000, 0}, "nothing": {a, 0, 0},
		"below 0": {a, -1, 1 << 30}, "memory below 0": {a, 1000, -1},
	} {
		if asked, err := limit(x.id, x.cpu, x.mem); err == nil || asked != "" {
			t.Errorf("%s: %v, asked %q", name, err, asked)
		}
	}
	f.set(func() { f.update = `{"Warnings":["Memory limited without swap."]}` })
	if _, err := limit(a, 0, 1<<30); err != nil {
		t.Errorf("the limit is set, but: %v", err)
	}
	f.set(func() { f.update = `{"Warnings":["No support for memory limits. Limitation discarded."]}` })
	if _, err := limit(a, 0, 1<<30); err == nil {
		t.Error("the limit was not set, and nobody says so")
	}
	f.set(func() { f.status, f.update = 409, `{"message":"Conflicting\u001b[31m options"}` })
	if _, err := limit(a, 1000, 0); err == nil || err.Error() != "Docker says: Conflicting options" {
		t.Errorf("got %v", err)
	}
}

func TestKilled(t *testing.T) {
	f := newFakeDocker(t)
	a := id("a")
	f.list = "[" + container(a, "exited", `"/one"`, "") + "]"
	d := newDocker(f.dial)
	if d.killed(t.Context(), a) || len(f.took()) != 0 {
		t.Error("Docker has not named this container yet")
	}
	named(d, time.Now(), false)
	f.took()
	for state, want := range map[string]bool{
		`{"Status":"exited","OOMKilled":true,"ExitCode":137}`: true, `{"Status":"exited","OOMKilled":false,"ExitCode":137}`: false, `[]`: false, "": false,
	} {
		f.set(func() { f.state = state })
		if got := d.killed(t.Context(), a); got != want {
			t.Errorf("%s: %v", state, got)
		}
		if got := f.took(); !slices.Equal(got, []string{"GET /_ping", "GET /v1.51/containers/" + a + "/json"}) {
			t.Errorf("asked %q", got)
		}
	}
	f.set(func() { f.state = `{"OOMKilled":true}` })
	for _, other := range []string{id("b"), a + "/../" + a, ""} {
		if d.killed(t.Context(), other) || len(f.took()) != 0 {
			t.Errorf("%q is none that Docker gave", other)
		}
	}
}
