package sched

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestConfigIsChecked(t *testing.T) {
	good := func() Config { return desktop().cfg }
	if _, err := New(good()); err != nil {
		t.Fatal(err)
	}
	for want, change := range map[string]func(*Config){
		"DefaultTimes":             func(c *Config) { c.Times = Times{} },
		"above zero":               func(c *Config) { c.Times.Idle = 0 },
		"no name":                  func(c *Config) { c.Machines[0].Name = "" },
		"machine win-1 is there":   func(c *Config) { c.Machines[1].Name = "win-1" },
		"lies in nowhere":          func(c *Config) { c.Machines[1].Parent = "nowhere" },
		"lies inside itself":       func(c *Config) { c.Machines[0].Parent = "win-1/wsl" },
		"negative limit":           func(c *Config) { c.Machines[0].Reserve.Mem = -1 },
		"runner win is there":      func(c *Config) { c.Runners[1].Name = "win" },
		"runner win is on nowhere": func(c *Config) { c.Runners[0].Machine = "nowhere" },
		"does not have it":         func(c *Config) { c.Runners[0].Exclusive = "lab" },
	} {
		c := good()
		change(&c)
		if _, err := New(c); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want an error with %q, got %v", want, err)
		}
	}
}

func TestTheOldStateStays(t *testing.T) {
	c := one(10, 10)
	c.cfg.Times.LoadWindow = 5 * time.Minute
	d := newDesk(c)
	d.run("a", 1, 4, ask{use: 3, work: true})
	d.hold("a", "s1")
	d.sub("b", 1, 8, ask{key: "K"})
	again := d.submit("b", 1, 8, ask{key: "K"})
	again.Who = "b-again"
	d.at(3)
	d.cut("a", "s1")
	d.at(6)
	old, whole := d.s, dump(d.s)
	for _, ev := range []Event{Hold{ID: d.tasks["a"].id, Who: "s", Step: "s", From: "m"}, Done{ID: d.tasks["a"].id, Who: "a"}, Drop{ID: d.tasks["a"].id},
		Cancel{ID: d.tasks["b"].id}, Leave{ID: d.tasks["b"].id, Who: "b"}, Pause{Machine: "m", Paused: true}, again, Hold{ID: d.tasks["a"].id, Who: "s1", Step: "s1", From: "m"},
		Report{Machine: "m", Readings: []Reading{{Machine: "m", Boot: "another", Total: d.sites["m"].total}}}} {
		next, _ := old.Apply(d.clock(), ev)
		if dump(next) == whole {
			t.Errorf("%T did nothing", ev)
		}
		if dump(old) != whole {
			t.Fatalf("%T changed the old state:\n%s\n%s", ev, whole, dump(old))
		}
	}
	other := d.cfg
	other.Runners = nil
	if next, _, err := old.Reconfigure(d.clock(), other); err != nil || dump(next) == whole {
		t.Errorf("the new configuration did nothing: %v", err)
	}
	if dump(old) != whole {
		t.Error("Reconfigure changed the old state")
	}
}

// TestTheOldStateStaysWithManyReplaced: the list of replaced commands is full, so that one more pushes the oldest out.
func TestTheOldStateStaysWithManyReplaced(t *testing.T) {
	d := newDesk(one(10, 10))
	d.run("J", 1, 10, ask{})
	d.sub("b", 1, 10, ask{})
	wait := func(who string) (*State, Result) {
		return d.s.Apply(d.clock(), Wait{ID: d.tasks["b"].id, Who: who, From: "m", Runs: true})
	}
	worker := "b"
	for i := range maxReplaced + 5 {
		old, whole := d.s, dump(d.s)
		wait("thrown away") // as when storing it fails
		if dump(old) != whole {
			t.Fatalf("after %d replaced commands: the old state has changed:\n%s\n%s", i, whole, dump(old))
		}
		if _, r := wait(worker); r.Code != CodeOK {
			t.Fatalf("after %d replaced commands: %s asks again and gets %d: %s", i, worker, r.Code, r.Reason)
		}
		worker = fmt.Sprintf("b%d", i)
		d.s, _ = wait(worker)
	}
}

func TestLeft(t *testing.T) {
	for d, want := range map[time.Duration]string{
		time.Nanosecond: "1 s", 400 * time.Millisecond: "1 s", 40 * time.Second: "40 s", 59*time.Second + 1: "1 min", time.Minute: "1 min",
		61 * time.Second: "2 min", time.Hour - 1: "1 h 00", time.Hour: "1 h 00", 2*time.Hour + 5*time.Minute: "2 h 05", 50 * time.Hour: "50 h 00",
	} {
		if got := left(d); got != want {
			t.Errorf("%s is left as %q, want %q", d, got, want)
		}
	}
}

// TestNamesInARequest: what stays in the state for days has a limit in number and in length.
func TestNamesInARequest(t *testing.T) {
	d := newDesk(one(10, 10))
	long, list := strings.Repeat("n", LongestName), func(n int, name string) []string { return slices.Repeat([]string{name}, n) }
	for what, c := range map[string]struct {
		change func(ev *Submit)
		reason string // empty: it is taken
	}{
		"the most": {func(ev *Submit) {
			ev.Key, ev.Who, ev.ComposeProject, ev.Containers, ev.Need = long, long, long, list(mostNames, long), list(mostNames, "linux")
		}, ""},
		"key":             {func(ev *Submit) { ev.Key = long + "n" }, "names of at most 128 bytes"},
		"command":         {func(ev *Submit) { ev.Who = long + "n" }, "names of at most 128 bytes"},
		"machine":         {func(ev *Submit) { ev.From = long + "n" }, "names of at most 128 bytes"},
		"compose project": {func(ev *Submit) { ev.ComposeProject = long + "n" }, "a name of more than 128 bytes"},
		"container":       {func(ev *Submit) { ev.Containers = []string{"a", long + "n"} }, "a name of more than 128 bytes"},
		"label":           {func(ev *Submit) { ev.Need = []string{long + "n"} }, "a name of more than 128 bytes"},
		"many containers": {func(ev *Submit) { ev.Containers = list(mostNames+1, "a") }, "it names 21 containers, at most 20 are allowed"},
		"many labels":     {func(ev *Submit) { ev.Need = list(mostNames+1, "linux") }, "it names 21 labels, at most 20 are allowed"},
	} {
		ev := d.submit("a", 1, 1, ask{})
		c.change(&ev)
		_, r := d.s.Apply(d.clock(), ev)
		if (r.Code == CodeOK) != (c.reason == "") || c.reason != "" && (r.Code != CodeInvalid || !strings.Contains(r.Reason, c.reason)) {
			t.Errorf("%s: %d, %q", what, r.Code, r.Reason)
		}
	}
}

func TestTimeDoesNotGoBack(t *testing.T) {
	d := newDesk(one(10, 10))
	d.run("a", 1, 10, ask{})
	d.at(5)
	next, r := d.s.Apply(epoch, d.submit("b", 1, 1, ask{}))
	if r.Code != CodeOK || r.Job.Arrived != d.clock() {
		t.Errorf("an earlier time must count as the last one: %+v", r)
	}
	if m := next.Machines()[0]; !m.Open {
		t.Errorf("closed: %s", m.Why)
	}
}

func TestEndedJobsAreForgotten(t *testing.T) {
	d := newDesk(one(10, 10))
	d.sub("a", 1, 1, ask{key: "K"})
	d.finish("a")
	d.ended("a", CauseReleased, 0)
	id, week := d.tasks["a"].id, DefaultTimes().KeepFinished
	s, r := d.s.Apply(epoch.Add(week-time.Second), d.submit("b", 1, 1, ask{key: "K"}))
	if !r.Repeated || r.Job.ID != id || r.Job.Phase != PhaseEnded {
		t.Errorf("within the week the key gives the ended job: %+v", r)
	}
	s, r = s.Apply(epoch.Add(week), d.submit("b", 1, 1, ask{key: "K"}))
	if r.Repeated || r.Job.ID == id {
		t.Errorf("after the week it is a new request: %+v", r)
	}
	if _, known := s.Job(id); known {
		t.Error("the old job is still known")
	}
	for _, f := range d.fails {
		t.Error(f)
	}
}

func TestRestore(t *testing.T) {
	d := newDesk(office("demo"))
	d.run("a", 1, 4, ask{runner: "linux", use: 6, work: true})
	d.hold("a", "s1")
	d.sub("b", 1, 18, ask{runner: "linux"})
	d.pause("win-1", true)
	snapshot := d.s.Snapshot()

	s, err := Restore(d.cfg, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if again := s.Snapshot(); !bytes.Equal(again, snapshot) {
		t.Errorf("stored again it differs:\n%s\n%s", snapshot, again)
	}
	if a, _ := s.Job(d.tasks["a"].id); !a.Held || a.Holder != "a" || a.Used.Mem != gb(6) || a.Phase != PhaseRunning || a.Granted.IsZero() {
		t.Errorf("the seat: %+v", a)
	}
	for _, m := range s.Machines() {
		if m.Open {
			t.Errorf("%s is open before its agent has reported", m.Name)
		}
		if m.Name == "win-1" {
			next, _ := s.Apply(d.clock(), Report{Machine: "win-1", Readings: []Reading{{Machine: "win-1", Boot: "boot-win-1", Total: m.Total}}})
			if why := next.Machines()[1].Why; why != "win-1 is paused" {
				t.Errorf("the pause is forgotten: %q", why)
			}
		}
	}

	// A machine that restarted while the controller was away has lost its jobs.
	s, r := s.Apply(d.clock(), Report{Machine: "linux-1", Readings: []Reading{{Machine: "linux-1", Boot: "another", Total: d.sites["linux-1"].total}}})
	if j, _ := s.Job(d.tasks["a"].id); j.Cause != CauseLost || r.Code != CodeOK {
		t.Errorf("a should be lost: %+v", j)
	}

	less := d.cfg
	less.Machines, less.Runners = less.Machines[1:], less.Runners[1:]
	if _, err := Restore(less, snapshot); err == nil || !strings.Contains(err.Error(), "linux-1") {
		t.Errorf("a seat on a machine that is gone must be named, got %v", err)
	}
	for _, bad := range []string{"", "{", `{"Format":99}`} {
		if _, err := Restore(d.cfg, []byte(bad)); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// TestOnlySoManyEndedJobs: a script that asks and cancels in a loop does not make the State grow without end.
func TestOnlySoManyEndedJobs(t *testing.T) {
	d := newDesk(one(10, 10))
	d.run("J", 1, 10, ask{})
	var ids []string
	for range 2100 {
		ids = append(ids, d.apply(d.submit("a", 1, 1, ask{})).Job.ID)
		d.apply(Cancel{ID: ids[len(ids)-1]})
	}
	d.apply(Tick{})
	if n := len(d.s.Jobs()); n != 2001 {
		t.Errorf("%d jobs are known, expected the running one and 2000", n)
	}
	for i, id := range ids {
		if _, known := d.s.Job(id); known != (i >= 100) {
			t.Fatalf("job %d of %d is known: %v", i, len(ids), known)
		}
	}
}

// TestDamagedSnapshot: what is not whole is refused, and nothing in it makes the package panic.
func TestDamagedSnapshot(t *testing.T) {
	d := newDesk(one(10, 10))
	d.run("a", 1, 4, ask{})
	d.hold("a", "s1")
	d.sub("b", 1, 8, ask{key: "K"})
	d.sub("c", 1, 1, ask{})
	d.finish("c")
	good := string(d.s.Snapshot())
	if _, err := Restore(d.cfg, []byte(good)); err != nil {
		t.Fatal(err)
	}
	part := func(name string) string { // the entry of the list
		_, s, ok := strings.Cut(good, `"`+name+`":[`)
		if !ok {
			t.Fatalf("no %s in %s", name, good)
		}
		depth := 0
		for i, r := range s {
			if r == '{' {
				depth++
			} else if r == '}' {
				if depth--; depth == 0 {
					return s[:i+1]
				}
			}
		}
		t.Fatalf("%s has no end", name)
		return ""
	}
	for _, name := range []string{"Tickets", "Leases", "Finished"} {
		entry := part(name)
		for what, by := range map[string]string{"null": "null", "null besides": entry + ",null", "twice": entry + "," + entry, "empty": "{}"} {
			bad := strings.Replace(good, entry, by, 1)
			if _, err := Restore(d.cfg, []byte(bad)); err == nil {
				t.Errorf("%s: %s was accepted", name, what)
			}
		}
	}
	count := fmt.Sprintf(`"Count":%d`, d.s.count)
	for what, bad := range map[string]string{
		"a count below the tickets": strings.Replace(good, count, `"Count":1`, 1),
		"nothing but a format":      fmt.Sprintf(`{"Format":%d}`, format),
		"an older format":           strings.Replace(good, fmt.Sprintf(`"Format":%d`, format), fmt.Sprintf(`"Format":%d`, format-1), 1),
		"a newer format":            strings.Replace(good, fmt.Sprintf(`"Format":%d`, format), fmt.Sprintf(`"Format":%d`, format+1), 1),
		"an ID of another number":   strings.Replace(good, `"ID":"j2"`, `"ID":"j4"`, 1),
		"no moment":                 strings.Replace(good, `"Now":`, `"Other":`, 1),
		"no machines":               strings.Replace(good, `"Machines":{`, `"Other":{`, 1),
		"no format":                 strings.Replace(good, `"Format":`, `"Other":`, 1),
		"a format of 0":             strings.Replace(good, fmt.Sprintf(`"Format":%d`, format), `"Format":0`, 1),
		"a seat without a machine":  strings.Replace(good, `"Runner":"r-m","Machine":"m"`, `"Runner":"r-m","Machine":""`, 1),
		"a newer format, in which a field has another type": strings.Replace(strings.Replace(good, fmt.Sprintf(`"Format":%d`, format), fmt.Sprintf(`"Format":%d`, format+1), 1),
			count, `"Count":"3"`, 1),
	} {
		if bad == good {
			t.Fatalf("%s: nothing was changed", what)
		}
		_, err := Restore(d.cfg, []byte(bad))
		if err == nil {
			t.Errorf("%s was accepted", what)
			continue
		}
		// One of another version is whole: starting with an empty queue would throw it away.
		whole := strings.HasPrefix(what, "an older") || strings.HasPrefix(what, "a newer")
		if errors.Is(err, ErrDamaged) == whole || strings.Contains(err.Error(), "start the version that wrote it") != whole {
			t.Errorf("%s: %v", what, err)
		}
	}
	for i := range good {
		if _, err := Restore(d.cfg, []byte(good[:i])); err == nil {
			t.Errorf("the first %d bytes were accepted", i)
		}
	}

	// Every value in turn is null. That may be refused or not, but the State that comes out of it must work.
	var tree any
	if err := json.Unmarshal([]byte(good), &tree); err != nil {
		t.Fatal(err)
	}
	accepted := 0
	try := func() {
		b, err := json.Marshal(tree)
		if err != nil {
			t.Fatal(err)
		}
		s, err := Restore(d.cfg, b)
		if err != nil {
			return
		}
		accepted++
		for _, ev := range []Event{Tick{}, Report{Machine: "m", Readings: []Reading{{Machine: "m", Boot: "b", Total: d.sites["m"].total}}}, d.submit("z", 1, 1, ask{key: "K"})} {
			s, _ = s.Apply(d.clock(), ev)
			s.Jobs()
			s.Machines()
			s.Snapshot()
		}
	}
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			for k, old := range v {
				v[k] = nil
				try()
				v[k] = old
				walk(old)
			}
		case []any:
			for i, old := range v {
				v[i] = nil
				try()
				v[i] = old
				walk(old)
			}
		}
	}
	walk(tree)
	if accepted == 0 {
		t.Error("no state was tried")
	}
}

// TestNothingKnownYet: a request before the first reading waits, because nobody knows that the machine is too small.
func TestNothingKnownYet(t *testing.T) {
	c := one(10, 10)
	s, err := New(c.cfg)
	if err != nil {
		t.Fatal(err)
	}
	s, r := s.Apply(epoch, Submit{Who: "w", From: "m", Runs: true, Project: "demo", Name: "test", Description: "a test", CPU: Thread, Mem: 500 * GiB})
	if r.Code != CodeOK || r.Job.Phase != PhaseQueued || !strings.Contains(r.Job.Why, "no contact with m") {
		t.Errorf("%+v", r)
	}
	s, _ = s.Apply(epoch, Report{Machine: "m", Readings: []Reading{{Machine: "m", Boot: "b", Total: c.sites["m"].total}}})
	s, r = s.Apply(epoch, Submit{Who: "w", From: "m", Runs: true, Project: "demo", Name: "test", Description: "a test", CPU: Thread, Mem: 500 * GiB})
	if r.Code != CodeImpossible {
		t.Errorf("now it is known: %+v", r)
	}
	if len(s.Jobs()) != 1 {
		t.Errorf("%d jobs", len(s.Jobs()))
	}
}
