package board

import (
	"reflect"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// tried is what the controller keeps when these are known. nil stays nil.
func tried(list []view.Speed) map[Way]Speed {
	if list == nil {
		return nil
	}
	lines := map[Way]Speed{}
	for _, s := range list {
		lines[Way{From: s.From, To: s.To}] = Speed{Speed: s}
	}
	return lines
}

func TestSpeeds(t *testing.T) {
	d := opened(t)
	ask := func(what string) []view.Speed {
		return d.build(past{}, wire.Read{What: what, Project: "shop"}).Speeds
	}
	for _, what := range []string{"machines", "queue"} {
		equal(t, "nobody measures: "+what, ask(what) == nil, true)
	}
	d.Live.Speeds = map[Way]Speed{}
	delete(d.Live.Agents, "linux-1")
	d.Live.Agents["win-1"] = Heard{Version: "0.4.0", At: d.Made}
	none := []view.Speed{{From: "win-1", Why: "not measured yet"}, {From: "linux-1", Why: "its agent is not there"}} // lab-1 has the controller
	for _, what := range []string{"machines", "queue"} {
		equal(t, "none yet: "+what, ask(what), none)
	}
	for _, what := range []string{"mine", "history"} {
		equal(t, what, ask(what) == nil, true)
	}

	at := d.Made.Add(-time.Hour).Add(300 * time.Millisecond)
	pair := func(from, to string) view.Speed {
		return view.Speed{From: from, To: to, Bits: 1e8, Back: 2e8, At: at, Job: "j1"}
	}
	d.Live.Speeds = tried([]view.Speed{pair("win-1", "linux-1"), pair("linux-1", "win-1"), {From: "linux-1", Why: "its agent is 0.3.1"}, pair("gone", ""), pair("win-1", "gone"), pair("", "win-1"),
		pair("laptop", "win-1"), pair("book", "linux-1"), pair("book", "win-1"),
		pair("win-1/wsl", "linux-1"), {From: "win-1", Bits: 3e8, Back: 4e8, At: d.Made.Add(-25 * time.Hour)}})
	given := d.Live.Speeds[Way{"win-1", "linux-1"}]
	whole := func(s view.Speed) view.Speed { s.At = at.UTC().Truncate(time.Second); return s }
	equal(t, "in the order of the machines", ask("machines"), []view.Speed{{From: "win-1", Why: "not measured for 24 hours"}, {From: "linux-1", Why: "its agent is 0.3.1"},
		whole(pair("win-1", "linux-1")), whole(pair("win-1/wsl", "linux-1")), whole(pair("linux-1", "win-1")),
		whole(pair("book", "win-1")), whole(pair("book", "linux-1")), whole(pair("laptop", "win-1"))}) // typed on computers that only type
	equal(t, "what was given stays", d.Live.Speeds[Way{"win-1", "linux-1"}], given)
}

// Without a speed to the controller, and without a reason that came with it, the first that is true says why.
func TestWhyThereIsNoSpeed(t *testing.T) {
	const gone = "gone"
	for _, c := range []struct {
		name, agent string
		ago         time.Duration // of the speed. 0: there is none
		why         string
		busy        bool
		want        string
		known       bool
	}{
		{name: "new", agent: "0.4.0", want: "not measured yet"},
		{name: "before the release", agent: "0.4.0-pre", want: "not measured yet"},
		{name: "a version that nobody can read", agent: "dev", want: "not measured yet"},
		{name: "a newer one than the controller", agent: "0.4.1", want: "not measured yet"},
		{name: "it cannot measure", agent: "0.3.1", want: "its agent is 0.3.1"},
		{name: "it cannot measure, and has jobs", agent: "0.3.1", busy: true, want: "its agent is 0.3.1"},
		{name: "it is off", agent: gone, want: "its agent is not there"},
		{name: "off, and measured", agent: gone, ago: time.Hour, known: true},
		{name: "off for two days", agent: gone, ago: 48 * time.Hour, want: "its agent is not there"},
		{name: "an older one since two days", agent: "0.3.1", ago: 48 * time.Hour, want: "its agent is 0.3.1"},
		{name: "too old", agent: "0.4.0", ago: 25 * time.Hour, want: "not measured for 24 hours"},
		{name: "too old, and the controller knows why", agent: "0.4.0", ago: 25 * time.Hour, busy: true, want: "always busy with jobs"},
		{name: "busy is no failed try", agent: "0.4.0", ago: 6 * time.Hour, busy: true, known: true},
		{name: "a later try failed", agent: "0.4.0", ago: 6 * time.Hour, why: "the line stood still", want: "the line stood still", known: true},
	} {
		d := opened(t)
		s := Speed{Speed: view.Speed{From: "win-1", Why: c.why}, Busy: c.busy}
		if c.ago != 0 {
			s.Bits, s.Back, s.At = 3e8, 4e8, d.Made.Add(-c.ago)
		}
		d.Live.Speeds = map[Way]Speed{{From: "win-1"}: s}
		if delete(d.Live.Agents, "win-1"); c.agent != gone {
			d.Live.Agents["win-1"] = Heard{Version: c.agent, At: d.Made}
		}
		a := d.build(past{}, wire.Read{What: "machines"})
		if s := a.Speed("win-1", ""); s == nil || s.Why != c.want || s.Known() != c.known {
			t.Errorf("%s: %+v, want %q", c.name, s, c.want)
		}
		if got := d.Live.Speeds[Way{From: "win-1"}]; got != s {
			t.Errorf("%s: what was given has changed: %+v", c.name, got)
		}
	}
}

// What the controller knows of the lines, in the form in which it is shown: one for each agent, and then the ones between two computers.
func TestSpeedsThatTheControllerKnows(t *testing.T) {
	d := opened(t)
	d.Made = d.Made.UTC().Truncate(time.Second)
	now := d.Made
	c := *d.Conf
	c.Here = ""
	d.Conf = &c
	d.Version = "0.4.0"
	d.Live.Speeds, d.Live.Gauges = map[Way]Speed{}, map[string]bool{}
	d.Live.Agents = map[string]Heard{"win-1": {Version: "0.4.0"}, "linux-1": {Version: "0.3.1"}}
	why := func(what, machine, want string) {
		t.Helper()
		for _, s := range speeds(&d.Now) {
			if s.From == machine && s.To == "" {
				if s.Why != want || s.Bits != 0 {
					t.Errorf("%s: %+v, want %q", what, s, want)
				}
				if n := utf8.RuneCountInString(s.Why); n > MostWhy {
					t.Errorf("%q has %d characters", s.Why, n)
				}
				return
			}
		}
		t.Errorf("%s: nothing about %s", what, machine)
	}
	why("it has just come", "win-1", "not measured yet")
	why("of an older version", "linux-1", "its agent is 0.3.1")
	why("nobody is there", "lab-1", "its agent is not there")
	d.Live.Agents["linux-1"] = Heard{Version: "0.3.1-with-a-very-long-end"}
	why("the version is long", "linux-1", "its agent is too old")
	d.Live.Gauges["linux-1"] = true
	why("it measures, whatever its version is", "linux-1", "not measured yet")
	delete(d.Live.Gauges, "linux-1")

	line := Way{From: "win-1"}
	d.Live.Gauges["win-1"] = true
	d.Live.Speeds[line] = Speed{Busy: true}
	why("it could never measure", "win-1", "always busy with jobs")
	d.Live.Speeds[line] = Speed{Speed: view.Speed{Why: "the line stood still"}}
	why("it gave nothing", "win-1", "the line stood still")

	is := func(what string, want ...view.Speed) {
		t.Helper()
		if got := speeds(&d.Now); !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n %+v, want\n %+v", what, got, want)
		}
	}
	lab, linux := view.Speed{From: "lab-1", Why: "its agent is not there"}, view.Speed{From: "linux-1", Why: "its agent is too old"}
	own := view.Speed{From: "win-1", Bits: 5, Back: 6, At: now.Add(-24 * time.Hour), Why: "the line stood still"}
	a := view.Speed{From: "win-1", To: "linux-1", Bits: 9, Back: 8, At: now.Add(-time.Hour), Job: "j8"}
	b := view.Speed{From: "win-1/wsl", To: "linux-1", Bits: 7, Back: 8, At: now.Add(-time.Hour), Job: "j7"}
	d.Live.Speeds = tried([]view.Speed{b, own, a})
	is("with what was measured", own, linux, lab, a, b)

	// After a day nobody shall count on it any more.
	d.Made = d.Made.Add(time.Second)
	is("a day later", view.Speed{From: "win-1", Why: "the line stood still"}, linux, lab, a, b)
	d.Live.Speeds[line] = Speed{Speed: view.Speed{Bits: 5, Back: 6, At: now.Add(-25 * time.Hour)}, Busy: true}
	why("jobs all day", "win-1", "always busy with jobs")
	d.Made = d.Made.Add(24 * time.Hour)
	is("a pair without a number and without a reason", view.Speed{From: "win-1", Why: "always busy with jobs"}, linux, lab)

	off := *d.Conf
	off.SpeedOff, off.Here = true, "lab-1"
	d.Conf = &off
	d.Live.Speeds[Way{From: "lab-1"}] = Speed{Speed: view.Speed{Why: "the same computer"}} // its agent says so
	is("measure_speed is false, and the machine of the controller has no line to it", view.Speed{From: "win-1", Why: "measure_speed is false"}, view.Speed{From: "linux-1", Why: "measure_speed is false"})
}
