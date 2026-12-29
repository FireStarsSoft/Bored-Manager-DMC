package cli

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

func TestWhatALookAsks(t *testing.T) {
	_, a := example(t, "job.json")
	for args, want := range map[string]string{
		"queue --json":                               `read {"what":"queue"}`,
		"machines --project shop":                    `read {"what":"machines","project":"shop"}`,
		"job j142 --json --load":                     `read {"what":"job","id":"j142","load":true}`,
		"job --json j142":                            `read {"what":"job","id":"j142"}`,
		"mine --project shop --limit 5 --before j90": `read {"what":"mine","project":"shop","limit":5,"before":"j90"}`,
		"history --name e2e --from 2026-12-20T08:00:00+07:00 --json --load": `read {"what":"history","name":"e2e","load":true,"from":"2026-12-20T08:00:00+07:00"}`,
	} {
		l := with(t, says(pack(a)))
		if out, errs, code := main(strings.Fields(args)...); code != 0 || errs != "" || out == "" {
			t.Errorf("%s: code %d, %q", args, code, errs)
		}
		if !slices.Equal(l.asked, []string{want}) {
			t.Errorf("%s asked %q, want %q", args, l.asked, want)
		}
	}
}

func TestJSONIsGivenOnAsItCame(t *testing.T) {
	raw := `{"format":99,"new":[1.50],"x":"a` + "\u009b" + `b"}`
	with(t, says(wire.Answer{View: []byte(raw)}))
	if out, _, code := main("queue", "--json"); code != 0 || out != string(view.Escape([]byte(raw)))+"\n" || strings.Contains(out, "\u009b") {
		t.Errorf("code %d, %q", code, out)
	}
	if out, errs, code := main("queue"); code != 69 || out != "" || !strings.Contains(errs, "too old") {
		t.Errorf("a newer format as text: code %d, %q, %q", code, out, errs)
	}
}

func TestTheCodesOfALook(t *testing.T) {
	with(t, says(wire.Answer{Code: 4, Reason: "there is no job j9\x1b[2J"}))
	if out, errs, code := main("job", "j9"); code != 4 || out != "" || errs != "dmc: there is no job j9\n" {
		t.Errorf("no job: %d, %q, %q", code, out, errs)
	}
	_, a := example(t, "job.json")
	a.Job.Phase, a.Job.Result, a.Job.Overheated = view.PhaseEnded, view.ResultLost, true
	with(t, says(pack(a)))
	for _, args := range [][]string{{"job", "j142"}, {"job", "j142", "--json"}, {"job", "j142", "--watch", "5"}} {
		if _, _, code := main(args...); code != 76 {
			t.Errorf("%q of a job that is lost: %d", args, code)
		}
	}
	if out, _, _ := main("job", "j142"); !strings.HasPrefix(out, "warning=overheated\n") {
		t.Errorf("too hot:\n%s", out)
	}
	l := with(t, nil)
	l.answer = func(string, []byte) (wire.Answer, error) { return wire.Answer{}, link.ErrAway }
	l.state = link.State{Err: errors.New("no route"), Exit: 255}
	if _, errs, code := main("queue", "--watch", "5"); code != 255 || !strings.Contains(errs, "no route") {
		t.Errorf("the first look fails: %d, %q", code, errs)
	}
	with(t, func(string, []byte) (wire.Answer, error) { return wire.Answer{}, link.ErrLong })
	if _, errs, code := main("history"); code != 2 || !strings.Contains(errs, "ask for less") {
		t.Errorf("too long: %d, %q", code, errs)
	}
}

func TestWatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, a := example(t, "job.json")
		start, times := time.Now(), []int{}
		l := with(t, nil)
		l.answer = func(string, []byte) (wire.Answer, error) {
			times = append(times, int(time.Since(start).Seconds()))
			switch len(times) {
			case 2, 3:
				return wire.Answer{}, link.ErrAway
			case 5:
				a.Job.Phase = view.PhaseEnded
			}
			return pack(a), nil
		}
		out, errs, code := main("job", "j142", "--watch", "90")
		if code != 0 || fmt.Sprint(times) != "[0 90 180 270 360]" {
			t.Errorf("code %d, looks at %v", code, times)
		}
		if n := strings.Count(out, "--- 27/12 10:02:15 ---\n"); n != 3 {
			t.Errorf("%d answers:\n%s", n, out)
		}
		if strings.Count(errs, "\n") != 1 || !strings.Contains(errs, "Trying again") {
			t.Errorf("one word for one trouble: %q", errs)
		}
		if l.opened != 5 {
			t.Errorf("%d connections: one that is silent for longer than a minute has to be made again", l.opened)
		}

		l.opened, times = 0, nil
		l.answer = func(string, []byte) (wire.Answer, error) {
			if times = append(times, 0); len(times) == 3 {
				return wire.Answer{}, fmt.Errorf("%w: too old", link.ErrBye)
			}
			return pack(a), nil
		}
		if _, _, code := main("queue", "--watch", "5"); code != 69 || len(times) != 3 || l.opened != 1 {
			t.Errorf("a bye ends it: code %d after %d looks over %d connections", code, len(times), l.opened)
		}
	})
}

// full disk, or a pager that was closed.
type broken struct{}

func (broken) Write([]byte) (int, error) { return 0, errors.New("nobody reads") }

func TestStdoutThatIsGone(t *testing.T) {
	_, a := example(t, "job.json")
	with(t, says(pack(a)))
	var errs bytes.Buffer
	if code := Main([]string{"queue", "--watch", "1"}, nil, broken{}, &errs); code != 1 || !strings.Contains(errs.String(), "nobody reads") {
		t.Errorf("code %d, %q", code, errs.String())
	}
}

func TestSentAgainAfterACut(t *testing.T) {
	n := 0
	l := with(t, func(string, []byte) (wire.Answer, error) {
		if n++; n == 1 {
			return wire.Answer{}, link.ErrCut
		}
		return wire.Answer{Code: 4, Reason: "j7 has ended: released"}, nil
	})
	if _, errs, code := main("release", "j7"); code != 0 || len(l.asked) != 2 || !strings.Contains(errs, "j7 is over") {
		t.Errorf("the first line had arrived: code %d, %q, %q", code, errs, l.asked)
	}
	if _, _, code := main("release", "j7"); code != 4 {
		t.Errorf("without a cut that is an error: %d", code)
	}
	n = 0
	l.answer = func(string, []byte) (wire.Answer, error) {
		if n++; n == 1 {
			return wire.Answer{}, link.ErrCut
		}
		return wire.Answer{}, link.ErrAway
	}
	if _, errs, code := main("cancel", "j7"); code != 69 || !strings.Contains(errs, "cut before the answer") {
		t.Errorf("it may have arrived: code %d, %q", code, errs)
	}
}

func TestTheTextOfALook(t *testing.T) {
	_, a := example(t, "job.json")
	_, h := example(t, "history.json")
	a.Machines[0].Restarts, a.Machines[0].MaxTempC, a.Machines[0].TempC = 2, 85, 71
	mine := *h
	mine.Running, mine.Waiting, mine.Works = a.Running, a.Waiting, nil
	for name, c := range map[string]struct {
		text  func(*view.Answer, int) string
		a     *view.Answer
		wants []string
	}{
		"queue":    {overview, a, []string{"Running: 3 jobs", "On linux-1 after"}},
		"machines": {machinesText, a, []string{"restarted 2 times", "71 °C, limit 85", "only for demo,", "31/12/2026", "SSH Alias", "refresh every 1000 ms"}},
		"job":      {jobText, a, []string{"j143 preflight ", "Starts on linux-1 when j142 ends.", "Why Not Now", "Its command was back"}},
		"mine":     {mineText, &mine, []string{"Ended: 61 jobs", "Waiting: ", "Go on with a parked job", "lost job left behind", "--before j118"}},
		"history":  {historyText, h, []string{"Ended: 61 jobs", "exit code 3221225786", "win-1 restarted", "not started", "preflight", "12 min to 20 min"}},
	} {
		for _, width := range []int{0, 80, 100, 120, 160} {
			got := c.text(c.a, width)
			for _, want := range c.wants {
				// A cell that goes on below has other cells between its words.
				if !strings.Contains(got, want) && (width == 0 || width >= 120) {
					t.Errorf("%s, width %d: %q is missing:\n%s", name, width, want, got)
				}
			}
			for line := range strings.Lines(got) {
				if n := view.Cells(strings.TrimSuffix(line, "\n")); width > 0 && n > width {
					t.Errorf("%s, width %d: %d cells: %q", name, width, n, line)
				}
			}
		}
	}
}

// Whatever closes an untested machine first, it is said that it is untested, and what ends that.
func TestAnUntestedMachine(t *testing.T) {
	_, a := example(t, "job.json")
	m := &a.Machines[0]
	m.Open, m.Untested, m.Paused = false, true, true
	m.Closed = &view.Block{Kind: "untested", Machine: m.Name, Why: "win-1 is not tested yet: dmc agent add win-1"}
	if got := machinesText(a, 0); strings.Count(got, "closed: win-1 is not tested yet: dmc agent add win-1") != 1 || strings.Count(got, "not tested") != 1 || !strings.Contains(got, "paused too") {
		t.Errorf("%s", got)
	}
	m.Closed = &view.Block{Kind: "off", Machine: m.Name, Why: "win-1 does not run"}
	if got := machinesText(a, 0); !strings.Contains(got, "closed: win-1 does not run") || !strings.Contains(got, "not tested yet: dmc agent add win-1") {
		t.Errorf("%s", got)
	}
}

func TestASilentMachine(t *testing.T) {
	_, a := example(t, "job.json")
	m := &a.Machines[0]
	m.Open, m.Read, m.Closed = false, a.Made.Add(-4*time.Minute), &view.Block{Kind: "silent", Machine: m.Name, Why: "no contact with " + m.Name}
	if got := overview(a, 0); !strings.Contains(got, "closed: "+m.Name+" has not reported for 4 min\n") {
		t.Errorf("since when is it silent?\n%s", got)
	}
	in := &a.Machines[1] // closed with the one around it, which is named with its own time
	in.Open, in.Read, in.Closed = false, a.Made.Add(-9*time.Minute), m.Closed
	if got := machinesText(a, 0); in.Parent != m.Name || strings.Count(got, "closed: "+m.Name+" has not reported for 4 min\n") != 2 {
		t.Errorf("the one inside %s:\n%s", m.Name, got)
	}
}

// The controller was off for ten hours: the job has waited less than the time since it came. The day of a time is still right.
func TestTheDayAfterTheControllerWasOff(t *testing.T) {
	_, a := example(t, "job.json")
	midnight := time.Date(2026, 12, 27, 0, 0, 0, 0, zone(a))
	a.Made = midnight.Add(9 * time.Hour).UTC()
	j := view.Job{ID: "j150", Name: "unit", Project: "shop", Phase: view.PhaseQueued, Position: 1, Arrived: a.Made.Add(-11 * time.Hour), Waited: 60 * 60,
		Choices: []view.Choice{{Runner: "linux-1", Machine: "linux-1", Blocks: []view.Block{{Kind: "paused", Machine: "linux-1", Ends: midnight.Add(12 * time.Hour).UTC()}}}}}
	a.Job, a.Waiting = &j, []view.Job{j}
	for name, text := range map[string]string{"queue": overview(a, 0), "job": jobText(a, 0)} {
		if !strings.Contains(text, "Not on linux-1: is paused until 12:00") || strings.Contains(text, "12:00 tomorrow") {
			t.Errorf("dmc %s:\n%s", name, text)
		}
	}
}

// dmc probe asks no controller, so it cannot say that a job has no seat.
func TestProbeKnowsNoSeats(t *testing.T) {
	_, a := example(t, "job.json")
	a.Strays = []view.Stray{{Machine: "wsl", Name: "e2e", Job: "j142", Containers: 1}}
	got := probeText(a, 0)
	if !strings.Contains(got, "e2e (label of j142)\n") || strings.Contains(got, "no seat") || strings.Contains(got, "Without a seat") {
		t.Errorf("dmc probe:\n%s", got)
	}
	if got := overview(a, 0); !strings.Contains(got, "e2e (label of j142, which has no seat here)\n") {
		t.Errorf("dmc queue:\n%s", got)
	}
}

func TestWatchFasterThanEachSecond(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, a := example(t, "job.json")
		for text, want := range map[string]string{"500ms": "[0 500 1500 2000]", "100ms": "[0 100 1100 1200]", "1500ms": "[0 1500 3000 4500]", "2s": "[0 2000 4000 6000]", "2": "[0 2000 4000 6000]"} {
			start, times := time.Now(), []int64{}
			with(t, func(string, []byte) (wire.Answer, error) {
				switch times = append(times, time.Since(start).Milliseconds()); len(times) {
				case 2:
					return wire.Answer{}, link.ErrAway // without a controller there is no hurry
				case 4:
					return wire.Answer{}, link.ErrBye
				}
				return pack(a), nil
			})
			if main("queue", "--watch", text); fmt.Sprint(times) != want {
				t.Errorf("--watch %s: looks at %v, want %s", text, times, want)
			}
		}
	})
}

func TestTheComputersOfDmcMachines(t *testing.T) {
	_, a := example(t, "job.json")
	begins := func(what, want string) {
		t.Helper()
		if got := machinesText(a, 0); !strings.HasPrefix(got, want) {
			t.Errorf("%s: got\n%s\nwant\n%s", what, got, want)
		}
	}
	begins("all is known", `Controller: lab-1 (m4, 192.0.2.14), dmc 0.1.0, refresh every 1000 ms, 3 of 3 agents connected

ID  Machine    Host Name  IP Address  Ping    Agent
m1  win-1      WIN-1      192.0.2.11  0.6 ms  0.1.0, connected
m2  win-1/wsl                                 inside m1
m3  linux-1    linux-1    192.0.2.13  0.4 ms  0.1.0, connected
m4  lab-1      lab-1      192.0.2.14  Here    0.1.0, connected

Machine    Resource `)
	a.Machines[2].Lost = true
	if got := machinesText(a, 0); !strings.Contains(got, "192.0.2.13  Lost    0.1.0, silent\n") || !strings.Contains(got, "2 of 3 agents connected") {
		t.Errorf("half dead:\n%s", got)
	}
	m := &a.Machines[2]
	m.Agent, m.Host, m.Addresses = "", "", nil
	a.Machines[3].ID, a.Machines[3].Host, a.Machines[3].Address, a.Machines[3].Addresses = "", "", "", nil // an old agent
	begins("less is known", `Controller: lab-1, dmc 0.1.0, refresh every 1000 ms, 2 of 3 agents connected

ID  Machine    Host Name  IP Address  Ping    Agent
m1  win-1      WIN-1      192.0.2.11  0.6 ms  0.1.0, connected
m2  win-1/wsl                                 inside m1
m3  linux-1    -          192.0.2.13  Lost    not connected
-   lab-1      -          -           Here    0.1.0, connected
`)
	for i := range a.Machines {
		a.Machines[i].ID, a.Machines[i].Host, a.Machines[i].Address, a.Machines[i].Addresses = "", "", "", nil
	}
	a.Machines[3].Ping = nil
	a.Controller.Refresh, a.Controller.Machine = 0, ""
	begins("an old controller", `Controller: dmc 0.1.0, 2 of 3 agents connected

Machine    Host Name  IP Address  Ping    Agent
win-1      -          -           0.6 ms  0.1.0, connected
win-1/wsl                                 inside win-1
linux-1    -          -           Lost    not connected
lab-1      -          -           -       0.1.0, connected
`)
}

func TestTheVersionsOfTheAgents(t *testing.T) {
	for _, c := range []struct {
		name, controller, agent, update string
		outdated, lost                  bool
		says, below                     string
	}{
		{"the same", "0.4.0", "0.4.0", "", false, false, "0.4.0, connected", ""},
		{"older", "0.4.0", "0.3.1", "0.4.0", false, false, "0.3.1, connected, update to 0.4.0", "Agents to update: linux-1 (0.3.1). By hand, once: dmc agent line linux"},
		{"with a language that is too old", "0.4.0", "0.2.0", "0.4.0", true, false, "0.2.0, connected, needs 0.4.0", "Agents to update: linux-1 (0.2.0). By hand, once: dmc agent line linux"},
		{"one that can be updated from here", "0.4.1", "0.4.0", "0.4.1", false, false, "0.4.0, connected, update to 0.4.1", "Agents to update: linux-1 (0.4.0). Type: dmc agent update linux-1"},
		{"newer", "0.4.0", "0.4.1", "", false, false, "0.4.1, connected, newer than the controller", ""},
		{"not connected", "0.4.0", "", "", false, true, "not connected", ""},
		{"before a release", "0.4.0-pre", "0.4.0", "", false, false, "0.4.0, connected, newer than the controller", ""},
		{"to one before a release", "0.4.0-pre", "0.3.1", "0.4.0-pre", false, false, "0.3.1, connected, update to 0.4.0-pre", "Agents to update: linux-1 (0.3.1). By hand, once: dmc agent line linux"},
		{"built by hand", "0.4.0", "dev", "", false, false, "dev, connected", ""},
		{"a controller built by hand", "dev", "0.3.1", "", false, false, "0.3.1, connected", ""},
		{"silent", "0.4.0", "0.3.1", "0.4.0", false, true, "0.3.1, silent, update to 0.4.0", "Agents to update: linux-1 (0.3.1). By hand, once: dmc agent line linux"},
		{"what a terminal would obey", "0.4.0", "0.3.1", "0.4.0\x1b[2J", false, false, "0.3.1, connected, update to 0.4.0", "Agents to update: linux-1 (0.3.1). By hand, once: dmc agent line linux"},
	} {
		_, a := example(t, "job.json")
		a.Controller.Version, a.Machines[0].Agent, a.Machines[3].Agent = c.controller, c.controller, c.controller
		m := &a.Machines[2]
		m.Agent, m.Update, m.Outdated, m.Lost, m.Drives = c.agent, c.update, c.outdated, c.lost, []view.Drive{{Name: "d"}}
		got := machinesText(a, 0)
		row := "\nm3  linux-1 "
		_, rest, _ := strings.Cut(got, row)
		line, _, _ := strings.Cut(rest, "\n")
		if !strings.HasSuffix(line, "  "+c.says) {
			t.Errorf("%s: %q, want %q", c.name, line, c.says)
		}
		// The line stands right below the table of the computers.
		_, below, _ := strings.Cut(got, "\nm4  lab-1 ")
		_, below, _ = strings.Cut(below, "\n")
		below, _, _ = strings.Cut(below, "\nMachine ")
		if strings.TrimSuffix(below, "\n") != c.below {
			t.Errorf("%s: below the table %q, want %q\n%s", c.name, below, c.below, got)
		}
		if strings.Contains(got, "\x1b") {
			t.Errorf("%s: %q", c.name, got)
		}
	}
	_, a := example(t, "job.json")
	a.Controller.Version = "0.4.1"
	for i, agent := range map[int]string{0: "0.4.0", 2: "0.3.1", 3: "0.4.0-pre"} {
		a.Machines[i].Agent, a.Machines[i].Update, a.Machines[i].Drives = agent, "0.4.1", []view.Drive{{Name: "d"}}
	}
	// One command takes several machines. Those that it cannot update have a line of their own.
	const both = "\nAgents to update: win-1 (0.4.0), lab-1 (0.4.0-pre). Type: dmc agent update win-1 lab-1\n"
	if got := machinesText(a, 0); !strings.Contains(got, both+"Agents to update: linux-1 (0.3.1). By hand, once: dmc agent line linux\n\nMachine ") {
		t.Errorf("three of them:\n%s", got)
	}
	a.Machines[2].Drives = nil // that is dmc agent
	if got := machinesText(a, 0); !strings.Contains(got, both+"Agents to update: linux-1 (0.3.1). It runs dmc agent: replace dmc there by hand\n\nMachine ") {
		t.Errorf("one of them is dmc agent:\n%s", got)
	}
}

func TestAnAddressThatAMachineNoLongerHas(t *testing.T) {
	for _, c := range []struct {
		address, agent string
		has            []string
		says           string
	}{
		{"192.0.2.13", "0.1.0", []string{"192.0.2.13"}, ""},
		{"192.0.2.13", "0.1.0", []string{"198.51.100.7", "192.0.2.13"}, ""},
		{"192.0.2.13", "0.1.0", []string{"192.0.2.50"}, "its address in machines.toml is 192.0.2.13, but it has 192.0.2.50 now"},
		{"192.0.2.13", "0.1.0", []string{"192.0.2.50", "198.51.100.7"}, "its address in machines.toml is 192.0.2.13, but it has 192.0.2.50, 198.51.100.7 now"},
		{"192.0.2.13", "0.1.0", []string{}, "its address in machines.toml is 192.0.2.13, but it has no address now"},
		{"192.0.2.13", "0.1.0", nil, ""},                                     // an old agent does not say
		{"192.0.2.13", "", []string{"192.0.2.50"}, ""},                       // not connected
		{"2001:db8::13", "0.1.0", []string{"192.0.2.50"}, ""},                // agents say only IPv4
		{"192.0.2.13", "0.1.0", strings.Fields(strings.Repeat("a ", 8)), ""}, // there may be more
	} {
		got := strings.Join(facts(view.Machine{Name: "linux-1", Address: c.address, Agent: c.agent, Addresses: c.has}), "\n")
		if got != c.says {
			t.Errorf("%+v: %q", c, got)
		}
	}
}

// Only a machine that lists its drives has rows for them. Everything else stays as it is without that table.
func TestTheDrivesOfDmcMachines(t *testing.T) {
	_, a := example(t, "job.json")
	for i := range a.Machines {
		a.Machines[i].Drives = nil
	}
	before := machinesText(a, 0)
	if strings.Contains(before, "Drive") {
		t.Errorf("no machine lists drives:\n%s", before)
	}
	free := func(n int64) *int64 { n <<= 30; return &n }
	a.Machines[0].Drives = []view.Drive{{Name: "d", Kind: "nvme", Size: 930 << 30, Free: free(590)}, {Name: "e", Kind: "hdd", Gone: true}, {Name: "f", Size: 465 << 30, Free: free(0)}}
	a.Machines[2].Drives = []view.Drive{{Name: "home", Kind: "ssd", Size: 320 << 30, Free: free(173)}}
	const want = `Machine  Drive  Kind            Free (GiB)  Total (GiB)
win-1    d      NVMe            590         930
         e      HDD             not there
         f      kind not known  0           465
linux-1  home   SSD             173         320

`
	got := machinesText(a, 0)
	if !strings.Contains(got, "\n\n"+want+"Runner ") || strings.Replace(got, want, "", 1) != before {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	a.Machines[0].Drives[0].Name, a.Machines[0].Drives[0].Kind = "d\x1b[2J\u202e", "\x1b[31m" // from a controller that was taken over
	for _, width := range []int{0, 80} {
		if got := machinesText(a, width); strings.ContainsAny(got, "\x1b\u202e") {
			t.Errorf("%q", got)
		}
	}
	if got := overview(a, 0); strings.Contains(got, "Drive") {
		t.Errorf("dmc queue has them too:\n%s", got)
	}
}
