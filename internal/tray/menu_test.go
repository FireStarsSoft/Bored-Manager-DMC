package tray

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/far"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// now is the moment of the drawings.
var now = time.Date(2027, 1, 12, 10, 2, 0, 0, time.Local)

func at(hour, minute int) time.Time { return time.Date(2027, 1, 12, hour, minute, 0, 0, time.Local) }

func drive(name string, free, size int64) host.Drive {
	free <<= 30
	return host.Drive{Drive: view.Drive{Name: name, Size: size << 30, Free: &free}}
}

func gone(name string) host.Drive { return host.Drive{Drive: view.Drive{Name: name, Gone: true}} }

// computer is win-2 as it is connected, with this much in use.
func computer(cpu int64, mem float64, drives ...host.Drive) *Status {
	return &Status{Status: host.Status{
		Format: host.StatusFormat, Machine: "win-2", State: host.Up, Since: now.Add(-3 * time.Hour), Ping: 2400,
		Total: &view.Level{CPU: 16000, Mem: 64 << 30}, Used: &view.Level{CPU: cpu, Mem: int64(mem * (1 << 30))},
		Drives: drives, Here: []wire.Here{{Machine: "win-2", ID: "m5"}, {Machine: "win-2/wsl", ID: "m7", Closed: "off"}},
	}}
}

// noAnswer is what an agent says of a port where nobody answers. Its context is over from the start, so nothing goes out.
func noAnswer(t *testing.T) string {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	stop()
	_, err := far.Way{Address: "192.0.2.10:7443", Times: far.DefaultTimes()}.Report(false)(ctx)
	if err == nil || err.Error() != "192.0.2.10:7443 gave no answer in 10 s" {
		t.Fatalf("the agent says %v", err)
	}
	return err.Error()
}

func job() Job {
	return Job{Job: host.Job{ID: "j171", Project: "chat", Machine: "win-2/wsl", Name: "win-build", Started: now.Add(-12*time.Minute - 20*time.Second)}}
}

// seen is a computer where everything is set up.
func seen(st *Status, change ...func(*Status)) Seen {
	yes := true
	for _, c := range change {
		c(st)
	}
	return Seen{Status: st, Joined: true, SignIn: &yes, Log: true, Overview: true, Page: true}
}

func written(list []Line) string {
	var b strings.Builder
	for _, l := range list {
		switch {
		case l.Rule:
			b.WriteString("-\n")
			continue
		case l.Head:
			b.WriteString("head ")
		case l.Info:
			b.WriteString("info ")
		case l.More != nil:
			b.WriteString("more ")
		case l.Tick:
			b.WriteString("tick ")
		default:
			b.WriteString("line ")
		}
		b.WriteString(l.Text)
		if l.Right != "" {
			b.WriteString(" | " + l.Right)
		}
		b.WriteString("\n")
	}
	return strings.ReplaceAll(b.String(), "\u2026", `\u2026`)
}

// The usual reasons have few words, and each is in the list under what the agent or the system really says.
func TestShortReasons(t *testing.T) {
	const to = "192.0.2.10:7443"
	for why, want := range map[string]string{
		noAnswer(t): "no answer from the port",
		"cannot connect to " + to + ": connectex: No connection could be made because the target machine actively refused it.":        "the port is closed",
		"cannot connect to " + to + ": connectex: A socket operation was attempted to an unreachable network.":                        "its network cannot be reached",
		"cannot connect to " + to + ": connect: no route to host":                                                                     "its network cannot be reached",
		"there is no computer with the name in lab-1:7443":                                                                            "no computer has its name",
		"the name in lab-1:7443 cannot be looked up: server misbehaving":                                                              "its name cannot be looked up",
		"what answers at " + to + " is no dmc door: EOF":                                                                              "no dmc door at this port",
		"the door at " + to + " has another key than the one that this computer knows. If the controller was set up anew":             "the door has another key",
		"the door at " + to + " speaks another version of the language: dmc on the controller or dmc-agent here is too old":           "the door has another version",
		to + " takes connections, and then says nothing. That is no dmc door, or it hangs":                                            "no answer from the door",
		"the door at " + to + " did not answer in 10 s":                                                                               "no answer from the door",
		to + " has closed the connection at once. That is no dmc door, or it is busy or stops just now":                               "the door ends the connection",
		"the door has closed the connection without a word. When that happens again: the door does not know the key of this computer": "the door ends the connection",
		"the door does not know the key of this computer. Its machine was removed there":                                              "the door does not know this computer",
		"the door has ended the connection":                                                                                           "the door has ended the connection",
	} {
		st := computer(1, 1)
		st.Address, st.Why = to, why
		if got := reason(st); got != want {
			t.Errorf("%s: %q, want %q", why, got, want)
		}
	}
}

// single is the menu as Linux shows it: one text in each line, and none of them bold.
func single(list []Line) []Line {
	list = slices.Clone(list)
	for i := range list {
		l := &list[i]
		l.Text, l.Right, l.Head = l.One(), "", false
	}
	return list
}

// menus.txt has the menus as they were drawn, word for word.
func TestMenusAsDrawn(t *testing.T) {
	version := host.Version
	host.Version = "0.3.0"
	defer func() { host.Version = version }()
	b, err := os.ReadFile("testdata/menus.txt")
	if err != nil {
		t.Fatal(err)
	}
	drawn := map[string]string{}
	for _, part := range strings.Split(strings.TrimPrefix(string(b), "== "), "\n== ") {
		title, lines, _ := strings.Cut(part, "\n")
		drawn[title] = strings.TrimSpace(lines) + "\n"
	}
	d, e := drive("d", 208, 930), drive("e", 1214, 1863)
	linux := computer(1800, 6, drive("home", 412, 480))
	linux.Machine, linux.Total.CPU, linux.Here = "linux-2", 32000, []wire.Here{{Machine: "linux-2", ID: "m6", Closed: "trouble"}}
	half := at(11, 30)
	linux.Paused, linux.PausedUntil = true, &half
	for title, c := range map[string]struct {
		seen    Seen
		picture string
		tip     string
	}{
		"windows, a job": {seen(computer(10200, 42.6, d, e), func(s *Status) { s.Jobs = []Job{job()} }), Busy, "win-2: connected, 2 ms, 1 job"},
		"windows, idle":  {seen(computer(2200, 25, d, e)), Idle, "win-2: connected, 2 ms, no job"},
		"windows, paused on the controller": {seen(computer(2200, 25, d, gone("e")), func(s *Status) {
			s.Here[0].Closed, s.Here[0].Until = "paused", at(11, 30)
		}), Paused, "win-2: paused, 2 ms, no job"},
		"windows, lost": {seen(computer(2200, 25, d, e), func(s *Status) {
			j := job()
			j.Suspended, j.Ends = now.Add(-17*time.Minute), now.Add(-17*time.Minute+24*time.Hour)
			s.State, s.Since, s.Why, s.Ping, s.Jobs = host.Lost, now.Add(-47*time.Minute), noAnswer(t), 0, []Job{j}
		}), Lost, "win-2: lost for 47 min, 1 job"},
		"windows, new":       {seen(computer(2200, 25, drive("c", 96, 475)), func(s *Status) { s.State, s.Machine, s.Here, s.Ping = host.New, "", nil, 0 }), Lost, "This computer: not connected"},
		"linux, paused here": {seen(linux), Paused, "linux-2: paused, 2 ms, no job"},
	} {
		system, _, _ := strings.Cut(title, ",")
		got := Lines(c.seen, system, now)
		if system == Linux {
			got = single(got)
		}
		if drawn[title] == "" {
			t.Errorf("%s was not drawn", title)
		} else if text := written(got); text != drawn[title] {
			t.Errorf("%s:\n%s\nwant\n%s", title, text, drawn[title])
		}
		if got := Picture(c.seen, now); got != c.picture {
			t.Errorf("%s has the picture %s, want %s", title, got, c.picture)
		}
		if got := Tip(c.seen, now); got != c.tip {
			t.Errorf("%s: %q, want %q", title, got, c.tip)
		}
		delete(drawn, title)
	}
	if len(drawn) > 0 {
		t.Errorf("not tried: %v", drawn)
	}
	for _, l := range Lines(seen(computer(1, 1)), Windows, now) {
		if l.More != nil {
			if text := written(l.More); text != "line For 1 Hour\nline For 8 Hours\nline Until I Resume\n" {
				t.Errorf("behind %s:\n%s", l.Text, text)
			}
		}
	}
}

// The lines that no drawing has, and those that are left out when nobody says what would stand there.
func TestMenusOtherwise(t *testing.T) {
	version := host.Version
	host.Version = "9.9.9"
	defer func() { host.Version = version }()
	d := drive("d", 208, 930)
	up := func(change ...func(*Status)) Seen { return seen(computer(2200, 25, d), change...) }
	why := func(kind string) func(*Status) { return func(s *Status) { s.Here[0].Closed = kind } }
	lost := func(why string) Seen {
		return up(func(s *Status) { s.State, s.Address, s.Why = host.Lost, "192.0.2.10:7443", why })
	}
	paused := func(text string) func(*Status) { // as the agent writes it
		return func(s *Status) {
			if err := json.Unmarshal([]byte(`{"paused":true,"paused_until":`+text+`}`), s); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range []struct {
		title   string
		seen    Seen
		system  string
		picture string
		has     string   // these lines, one after the other
		without []string // no line begins so
	}{
		{"an older controller", up(func(s *Status) {
			s.Here = nil
			s.Jobs = []Job{{Job: host.Job{ID: "j171", Project: "chat"}}}
		}), Windows, Busy, "head win-2 | Connected, 2 ms\n", []string{"info m5"}},
		{"its job", up(func(s *Status) { s.Jobs = []Job{{Job: host.Job{ID: "j171", Project: "chat"}}} }), Windows, Busy, "info Jobs Here | 1\ninfo j171, chat\n-\n", nil},
		{"not measured yet", up(func(s *Status) { s.Used, s.Drives, s.Ping = nil, nil, 0 }), Windows, Idle, "head m5 win-2 | Connected\n-\ninfo Jobs Here | None\n", nil},
		{"near", up(func(s *Status) { s.Ping = 400 }), Windows, Idle, "head m5 win-2 | Connected, less than 1 ms\n", nil},
		{"a disk alone", up(func(s *Status) { free := int64(96 << 30); s.Drives, s.Disk = nil, &free }), Windows, Idle, "info Disk Free | 96 GiB\n-\n", nil},
		{"many drives", up(func(s *Status) { s.Drives = []host.Drive{d, drive("fast", 1, 2), gone("f"), drive("g", 1, 2)} }), Windows, Idle, "info Disk D Free | 208 of 930 GiB\ninfo Disk fast Free | 1 of 2 GiB\ninfo Disk F is not there\n-\n", nil},
		{"full", up(why("disk")), Windows, Paused, "info Jobs Here | None\ninfo Takes no new job: disk is full\n-\nmore Pause New Jobs\n", nil},
		{"full on Linux", up(why("disk")), Linux, Paused, "info Takes no new job: disk is full\n", []string{"line Open Log", "line Open Overview", "line Quit"}},
		{"untested", up(why("untested")), Windows, Paused, "info Takes no new job: it is not tested yet by dmc agent add\n", nil},
		{"resting", up(why("resting")), Windows, Idle, "info Takes no new job: it waits some minutes after a start\n", nil},
		{"a reason of tomorrow", up(why("lunch")), Windows, Paused, "info Takes no new job\n-\nmore Pause New Jobs\n", nil},
		{"a trouble", up(why("trouble")), Windows, Paused, "info Takes no new job\n", nil},
		{"a pause here is over, and the controller has not heard of it", up(paused(`"2027-01-01T12:00:00Z"`), why("trouble")), Windows, Paused, "info Takes no new job\n-\nmore Pause New Jobs\n", []string{"info Paused"}},
		{"nobody answers there", lost("cannot connect to 192.0.2.10:7443: connectex: A connection attempt failed because the connected party did not properly respond after a period of time, or established connection failed because connected host has failed to respond."), Windows, Lost,
			"info Reason | no answer from the port\n", nil},
		{"no controller there", lost("dial tcp 192.0.2.10:7443: connect: connection refused"), Linux, Lost, "info Reason | the port is closed\n", nil},
		{"another reason", lost("cannot connect to 192.0.2.10:7443: too many open files"), Windows, Lost, "info Reason | too many open files\n", nil},
		{"a reason of the door", lost("the door says: the controller gave no answer in time"), Windows, Lost, "info Reason | the door says: the controller gave no answer in time\n", nil},
		{"a long reason", lost(strings.Repeat("x", 130)), Windows, Lost, "info Reason | " + strings.Repeat("x", 119) + "\\u2026\n", nil},
		{"paused there without an end", up(why("paused")), Windows, Paused, "head m5 win-2 | Paused, 2 ms\n", []string{"more Pause", "line Resume"}},
		{"its line", up(why("paused")), Windows, Paused, "info Paused on the controller\n-\nline Open Overview\n", nil},
		{"paused here without an end", up(paused("null"), why("trouble")), Windows, Paused, "info Jobs Here | None\ninfo Paused Until | I Resume\n-\nline Resume New Jobs\n-\n", []string{"info Takes", "more Pause"}},
		{"both", up(paused(`"2027-01-20T12:00:00Z"`), why("paused")), Windows, Paused, "info Paused on the controller\n-\nline Resume New Jobs\n", []string{"more Pause"}},
		{"it was over", up(paused(`"2027-01-01T12:00:00Z"`)), Windows, Idle, "more Pause New Jobs\n", []string{"info Paused", "line Resume"}},
		{"lost and paused here", up(paused("null"), why("disk"), func(s *Status) { s.State, s.Since = host.Lost, now.Add(-8*time.Second) }), Windows, Lost,
			"head m5 win-2 | Lost for 8 s\ninfo Tries Again | by itself\n-\ninfo Jobs Here | None\ninfo Paused Until | I Resume\n-\nline Resume New Jobs\n", []string{"info CPU", "info Reason", "info Takes"}},
		{"suspended for good", up(func(s *Status) { j := job(); j.Suspended = now; s.Jobs = []Job{j} }), Windows, Busy, "info j171 win-build, chat | suspended\n-\n", []string{"info Ends"}},
		{"cut off", up(func(s *Status) { j := job(); j.Cut, j.Suspends = now, now.Add(time.Hour); s.Jobs = []Job{j} }), Windows, Busy, "info j171 win-build, chat | cut off\n-\n", []string{"info Ends"}},
		{"no agent", Seen{Joined: true}, Windows, Lost, "head The agent does not run\n-\ninfo dmc-agent 9.9.9\nline Quit\n", []string{"more", "line Resume"}},
		{"no agent, and never connected", Seen{Self: `D:\apps\dmc-agent.exe`}, Windows, Lost, "head This computer | Not connected\n-\ninfo Use: D:\\apps\\dmc-agent.exe connect\n-\ninfo dmc-agent 9.9.9\nline Quit\n", nil},
		{"another format", Seen{Newer: true, Page: true, Log: true}, Linux, Lost, "info Sign out and in again to update this icon\n", []string{"line", "-"}},
		{"nothing is set up", Seen{Status: computer(1, 1)}, Windows, Idle, "more Pause New Jobs\n-\ninfo dmc-agent 9.9.9\nline Quit\n", []string{"line Open", "line Connection", "tick"}},
		{"not at sign-in", Seen{Status: computer(1, 1), SignIn: new(bool)}, Windows, Idle, "line Start at Sign-In\n", nil},
		{"a command has failed", Seen{Status: computer(1, 1), Failed: "no\x1b[31m such thing"}, Windows, Idle, "more Pause New Jobs\n-\ninfo no such thing\n-\n", nil},
		{"a newer program", up(func(s *Status) { s.Offer = &host.Offer{Offer: wire.Offer{Version: "9.10.0"}} }), Windows, Idle, "tick Start at Sign-In\n-\ninfo dmc-agent 9.9.9\nmore Update to 9.10.0\nline Quit\n", nil},
		{"a newer program, on Linux", up(func(s *Status) { s.Offer = &host.Offer{Offer: wire.Offer{Version: "9.10.0"}} }), Linux, Idle, "info dmc-agent 9.9.9\nmore Update to 9.10.0\nline Hide This Icon\n", nil},
		{"a newer program that somebody waits for", up(func(s *Status) { s.Offer = &host.Offer{Offer: wire.Offer{Version: "9.10.0"}, Agreed: true} }), Windows, Idle, "info dmc-agent 9.9.9\ninfo Updates to 9.10.0 When No Job Runs\nline Quit\n", []string{"more Update"}},
		{"a newer program that did not work", up(func(s *Status) { s.Offer = &host.Offer{Offer: wire.Offer{Version: "9.10.0"}, Broken: true} }), Windows, Idle, "info dmc-agent 9.9.9\nline Quit\n", []string{"more Update", "9.10.0"}},
		{"a newer program that does not come", up(func(s *Status) {
			s.Offer, s.Loads = &host.Offer{Offer: wire.Offer{Version: "9.10.0"}, Agreed: true}, &host.Loads{Version: "9.10.0", Why: "the line\x1b[31m was cut"}
		}), Windows, Idle, "info dmc-agent 9.9.9\ninfo Updates to 9.10.0 When No Job Runs\ninfo 9.10.0 does not come yet: the line was cut\nline Quit\n", nil},
		{"a newer program on its way", up(func(s *Status) {
			s.Offer, s.Loads = &host.Offer{Offer: wire.Offer{Version: "9.10.0"}, Agreed: true}, &host.Loads{Version: "9.10.0"}
		}), Windows, Idle, "info Updates to 9.10.0 When No Job Runs\nline Quit\n", nil},
		{"a newer program that has not worked", up(func(s *Status) {
			s.Offer = &host.Offer{Offer: wire.Offer{Version: "9.10.0"}, Broken: true}
			s.Updated = &conf.Tried{Program: conf.Program{Version: "9.10.0"}, Why: "it has said\x1b[31m nothing", Broken: true}
		}), Windows, Idle, "info dmc-agent 9.9.9\ninfo 9.10.0 was not put in place: it has said nothing\nline Quit\n", []string{"more Update"}},
		{"another yes after that", up(func(s *Status) {
			s.Offer = &host.Offer{Offer: wire.Offer{Version: "9.10.0"}, Agreed: true}
			s.Updated, s.Update = &conf.Tried{Program: conf.Program{Version: "9.10.0"}, Why: "it has said nothing"}, &host.Renewing{Version: "9.10.0", Step: host.Waits}
		}), Windows, Idle, "info dmc-agent 9.9.9\ninfo Updates to 9.10.0 When No Job Runs\nline Quit\n", nil},
		{"another one waits, brought by hand", up(func(s *Status) {
			s.Offer, s.Update = &host.Offer{Offer: wire.Offer{Version: "9.10.0"}}, &host.Renewing{Version: "9.9.10\x1b[31m", Step: host.Waits}
		}), Windows, Idle, "info dmc-agent 9.9.9\ninfo Updates to 9.9.10 When No Job Runs\nline Quit\n", []string{"more Update"}},
		{"it waits, and the door has none", up(func(s *Status) { s.Update = &host.Renewing{Version: "9.10.0", Step: host.Closes} }), Linux, Idle, "info dmc-agent 9.9.9\ninfo Updates to 9.10.0 When No Job Runs\nline Hide This Icon\n", nil},
		{"it begins", up(func(s *Status) {
			s.Offer, s.Update = &host.Offer{Offer: wire.Offer{Version: "9.10.0"}}, &host.Renewing{Version: "9.10.0", Step: host.Changes}
		}), Windows, Idle, "info dmc-agent 9.9.9\ninfo Updates to 9.10.0 Now\nline Quit\n", []string{"more Update"}},
		{"this one is new here", up(func(s *Status) {
			s.Offer, s.Update = &host.Offer{Offer: wire.Offer{Version: "9.10.0"}}, &host.Renewing{Version: "9.9.9", Step: host.Changes}
		}), Windows, Idle, "info dmc-agent 9.9.9\nline Quit\n", []string{"more Update", "info Update"}},
		{"after an update", up(func(s *Status) { s.Updated = &conf.Tried{Program: conf.Program{Version: "9.9.9"}, Done: true} }), Windows, Idle, "info dmc-agent 9.9.9\nline Quit\n", nil},
		{"no newer program", up(), Windows, Idle, "info dmc-agent 9.9.9\nline Quit\n", []string{"more Update", "info Update"}},
		{"text of others", up(func(s *Status) {
			s.Jobs = []Job{{Job: host.Job{ID: "j1", Name: "a\tb\u202e", Project: strings.Repeat("x", 100)}}}
		}), Windows, Busy, "info j1 a b, " + strings.Repeat("x", 59) + "\\u2026\n", nil},
		{"the ID of a job", up(func(s *Status) { s.Jobs = []Job{{Job: host.Job{ID: "j\x1b[31m1", Project: "shop"}}} }), Windows, Busy, "info j1, shop\n", nil},
		{"that of one with a name", up(func(s *Status) { s.Jobs = []Job{{Job: host.Job{ID: "j\x1b[31m1", Name: "a", Project: "shop"}}} }), Windows, Busy, "info j1 a, shop\n", nil},
		{"the name of the computer", up(func(s *Status) { s.Here, s.Machine = nil, "win\x1b[31m-2\u202e" }), Windows, Idle, "head win-2 | Connected, 2 ms\n", nil},
		{"its ID", up(func(s *Status) { s.Here[0].ID = "m\x1b[31m5" }), Windows, Idle, "head m5 win-2 | Connected, 2 ms\n", nil},
		{"the name of a drive", up(func(s *Status) { s.Drives = []host.Drive{d, drive("fa\x1b[31mst", 1, 2), gone("sl\now")} }), Windows, Idle, "info Disk fast Free | 1 of 2 GiB\ninfo Disk sl ow is not there\n", nil},
	} {
		got := written(Lines(c.seen, c.system, now))
		if !strings.Contains("\n"+got, "\n"+c.has) {
			t.Errorf("%s:\n%s\nwant in it\n%s", c.title, got, c.has)
		}
		for _, no := range c.without {
			if strings.Contains("\n"+got, "\n"+no) {
				t.Errorf("%s: there is a line %q:\n%s", c.title, no, got)
			}
		}
		if got := Picture(c.seen, now); got != c.picture {
			t.Errorf("%s has the picture %s, want %s", c.title, got, c.picture)
		}
	}
	for _, l := range Lines(up(func(s *Status) { s.Offer = &host.Offer{Offer: wire.Offer{Version: "9.10.0"}} }), Windows, now) {
		if strings.HasPrefix(l.Text, "Update") && written(l.More) != "line Update When No Job Runs\n" {
			t.Errorf("behind %s:\n%s", l.Text, written(l.More))
		}
	}
	many := up(func(s *Status) {
		for i := range 25 {
			s.Jobs = append(s.Jobs, Job{Job: host.Job{ID: fmt.Sprintf("j%d", i), Project: "shop"}})
		}
	})
	if got := written(Lines(many, Windows, now)); !strings.Contains(got, "info Jobs Here | 25\n") || !strings.Contains(got, "info j9, shop\ninfo and 15 more\n-\n") {
		t.Errorf("many jobs:\n%s", got)
	}
	if got := Tip(many, now); got != "win-2: connected, 2 ms, 25 jobs" {
		t.Error(got)
	}
}

func TestTheTipIsClean(t *testing.T) {
	if got := Tip(seen(computer(1, 1), func(s *Status) { s.Machine = "win\x1b[31m-2\n" + strings.Repeat("x", 100) }), now); got != "win-2 "+strings.Repeat("x", 53)+"\u2026: connected, 2 ms, no job" {
		t.Errorf("%q", got)
	}
}

func TestClock(t *testing.T) {
	for want, at := range map[string]time.Time{
		"11:30": at(11, 30), "00:05": at(0, 5), "00:05 tomorrow": at(24, 5), "09:45 tomorrow": now.Add(24*time.Hour - 17*time.Minute), "10:02 on 14 Jan": now.Add(48 * time.Hour),
	} {
		if got := clock(at, now); got != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
}

// What the agent writes comes to the menu, also with fields that this version of the agent does not write yet.
func TestLook(t *testing.T) {
	dir := t.TempDir()
	files := host.Files{Config: filepath.Join(dir, "agent.toml"), Status: filepath.Join(dir, "status.json")}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var s Seen
	s.look(files)
	if s.Status != nil || s.Joined || s.Newer {
		t.Errorf("without a file: %+v", s)
	}
	at := time.Now().UTC().Format(time.RFC3339)
	write(files.Status, `{"format":1,"at":"`+at+`","version":"0.3.0","machine":"win-2","state":"up","since":"`+at+`","ping_us":2000,"carried":2,"paused":true,
		"jobs":[{"id":"j1","project":"shop","machine":"win-2","name":"test","started":"`+at+`","suspended":"`+at+`","ends":"`+at+`"}],"here":[{"machine":"win-2","id":"m5"}],"lunch":{}}`)
	s.look(files)
	st := s.Status
	if st == nil || st.Machine != "win-2" || st.Carried != 2 || !st.Paused || st.PausedUntil != nil || len(st.Jobs) != 1 || st.Jobs[0].ID != "j1" || st.Jobs[0].Suspended.IsZero() || st.Jobs[0].Ends.IsZero() || here(st).ID != "m5" {
		t.Fatalf("%+v", st)
	}
	write(files.Status, `{"format":1,"at"`) // it is being written
	if s.look(files); s.Status != st {
		t.Errorf("half a file: %+v", s.Status)
	}
	// It cannot be read for longer than a status counts: the last one must not stand there for good.
	for _, text := range []string{`{"format":1,"at"`, `{"format":1,"at":"` + at + `","state":"up","machine":"win-2","jobs":[{"id":"j1","ends":""}]}`} {
		old := &Status{Status: host.Status{State: host.Up, At: time.Now().Add(-20 * time.Second)}}
		s.Status = old
		write(files.Status, text)
		if s.look(files); s.Status != old {
			t.Errorf("%s: after 20 seconds: %+v", text, s.Status)
		}
		old.At = time.Now().Add(-31 * time.Second)
		if s.look(files); s.Status != nil || s.Newer {
			t.Errorf("%s: after 31 seconds: %+v", text, s.Status)
		}
	}
	write(files.Status, `{"format":2,"at":"2020-01-01T00:00:00Z"}`)
	if s.look(files); s.Status != nil || s.Newer {
		t.Errorf("an old one of another format: %+v", s)
	}
	write(files.Status, `{"format":2}`)
	if s.look(files); s.Status != nil || !s.Newer {
		t.Errorf("another format: %+v", s)
	}
	write(files.Status, `{"format":1,"at":"2020-01-01T00:00:00Z"}`)
	write(files.Config, "machine = ")
	if s.look(files); s.Status != nil || s.Newer || !s.Joined {
		t.Errorf("an old one, and a wrong agent.toml: %+v", s)
	}
}
