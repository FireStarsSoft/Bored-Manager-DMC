package view

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func sample(t *testing.T, name string) Answer {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var a Answer
	if err := json.Unmarshal(b, &a); err != nil {
		t.Fatal(err)
	}
	return a
}

// These are the sentences of the drawings.
func TestStartsOfTheSamples(t *testing.T) {
	want := map[string][]string{
		"job.json j143": {"On linux-1 after j142 ends", "Not on wsl: other load on win-1 leaves only 20.0 GiB of commit"},
		"job.json j138": {"Parked: nobody waits for it, kept until 09:22 tomorrow"},
		"job.json j144": {"On wsl after j140 or j141 ends", "Fits on linux-1 now, but would delay j143"},
		// j147 fits on linux-1, but there is more to say: the end of j142 is enough.
		"closed.json j146": {"On linux-1 after j142 or j145 ends", "Not on wsl: win-1 is paused until 12:00"},
		"closed.json j147": {"On linux-1 after j142 or j146 ends", "Not on wsl: win-1 is paused until 12:00"},
	}
	for _, name := range []string{"job.json", "closed.json"} {
		a := sample(t, name)
		zone := time.FixedZone("", a.Controller.Offset)
		for _, j := range a.Waiting {
			j.Expires = j.Expires.In(zone)
			for _, c := range j.Choices {
				for i := range c.Blocks {
					c.Blocks[i].Ends = c.Blocks[i].Ends.In(zone)
				}
			}
			key := name + " " + j.ID
			if got := Starts(j, false); !slices.Equal(got, want[key]) {
				t.Errorf("%s:\n got %q\nwant %q", key, got, want[key])
			}
			delete(want, key)
		}
		for _, j := range a.Running {
			if got := Starts(j, false); got != nil {
				t.Errorf("%s runs already: %q", j.ID, got)
			}
		}
	}
	for key := range want {
		t.Errorf("%s is not in the file", key)
	}
	first := sample(t, "job.json")
	if got := Starts(*first.Job, true)[1]; got != "Not on wsl: other load on win-1 is too high" {
		t.Errorf("narrow: %q", got)
	}
	if got := Starts(first.Waiting[1], false)[0]; got != "Parked: nobody waits for it, kept until 02:22 UTC tomorrow" {
		t.Errorf("without a zone: %q", got)
	}
}

var now = time.Date(2026, 12, 27, 10, 2, 15, 0, time.FixedZone("", 7*3600))

func waits(choices ...Choice) Job {
	return Job{ID: "j9", Phase: PhaseQueued, Arrived: now.Add(-time.Minute), Waited: 60, Choices: choices}
}

func on(runner string, b Block, after ...[]string) Choice {
	c := Choice{Runner: runner, Machine: runner, After: after}
	if b.Kind != "" {
		c.Blocks = []Block{b}
	}
	return c
}

func TestWhatHasToEnd(t *testing.T) {
	full := Block{Kind: "full", Machine: "m", Resource: "threads"}
	delays := Block{Kind: "delays", Machine: "m", Job: "j5"}
	for _, c := range []struct {
		block Block
		after [][]string
		want  string
	}{
		{full, [][]string{{"j1"}}, "On r after j1 ends"},
		{full, [][]string{{"j1"}, {"j2"}, {"j3"}}, "On r after j1, j2 or j3 ends"},
		{full, [][]string{{"j1", "j2"}}, "On r after j1 and j2 end"},
		{full, [][]string{{"j1", "j2", "j3"}}, "On r after j1, j2 and j3 end"},
		{full, [][]string{{"j150", "j151", "j152", "j161"}}, "On r after 4 jobs end, j150 among them"},
		{full, [][]string{{"j1"}, {"j2", "j3"}}, "On r after j1 ends"},
		{full, [][]string{{"j1", "j2"}, {"j1", "j3"}}, "On r after j1 and j2 end"},
		{delays, [][]string{{"j5"}}, "Fits on r now, but would delay j5"},
		{delays, nil, "Fits on r now, but would delay j5"},
		{delays, [][]string{{"j1"}, {"j5"}}, "On r after j1 or j5 ends"},
		{delays, [][]string{{"j5", "j1"}}, "On r after j5 and j1 end"},
		{Block{Kind: "crowd", Job: "j5"}, nil, "Fits on r now, but might delay j5"},
		{Block{}, nil, "Fits on r now"},
		{full, [][]string{{}}, "Not on r: jobs on m leave too little"},
	} {
		if got := Starts(waits(on("r", c.block, c.after...)), true); !slices.Equal(got, []string{c.want}) {
			t.Errorf("%s %v: %q, want %q", c.block.Kind, c.after, got, c.want)
		}
	}
}

// Every kind of block has a sentence, wide and narrow.
func TestWhyNot(t *testing.T) {
	free := func(n int64) *int64 { return &n }
	for _, c := range []struct {
		block        Block
		wide, narrow string // "": the same
	}{
		{Block{Kind: "duplicate", Machine: "m", Why: "duplicate kernel: m and n report the same identity"}, "duplicate kernel: m and n report the same identity", ""},
		{Block{Kind: "off", Machine: "m", Why: "m does not run"}, "m does not run", ""},
		{Block{Kind: "trouble", Machine: "m", Why: "m: Docker does not answer"}, "m: Docker does not answer", ""},
		{Block{Kind: "silent", Machine: "m", Why: "no contact with m"}, "no contact with m", ""},
		{Block{Kind: "paused", Machine: "m", Why: "m is paused"}, "m is paused", ""},
		{Block{Kind: "paused", Machine: "m", Ends: now.Add(2 * time.Hour), Why: "m is paused for another 2h0m0s"}, "m is paused until 12:02", ""},
		{Block{Kind: "paused", Machine: "m", Ends: now.Add(48 * time.Hour)}, "m is paused until 10:02 on 29/12", ""},
		{Block{Kind: "resting", Machine: "m", Ends: now.Add(time.Minute), Why: "m rests for 1m0s"}, "m rests until 10:03", ""},
		{Block{Kind: "resting", Machine: "m", Why: "m rests"}, "m rests", ""},
		{Block{Kind: "untested", Machine: "m", Why: "m is not tested yet: dmc agent add m"}, "m is not tested yet: dmc agent add m", ""},
		{Block{Kind: "disk", Machine: "m", Why: "m has 3 GiB of free disk, less than 5 GiB"}, "m has 3 GiB of free disk, less than 5 GiB", "m has too little free disk"},
		{Block{Kind: "no-temperature", Machine: "m", Why: "the temperature of m is not known"}, "the temperature of m is not known", ""},
		{Block{Kind: "hot", Machine: "m", Why: "m is at 78.0 degrees, above 75.0"}, "m is at 78.0 degrees, above 75.0", "m is too hot"},
		{Block{Kind: "full", Machine: "m", Resource: "memory", Need: 24 << 30, Free: free(33 << 29)}, "m has 16.5 GiB of memory free, 24.0 needed", "jobs on m leave too little"},
		{Block{Kind: "full", Machine: "m", Resource: "threads", Need: 8000, Free: free(-500)}, "m has 0.0 threads free, 8.0 needed", "jobs on m leave too little"},
		{Block{Kind: "outside", Machine: "m", Resource: "threads", Need: 8000, Free: free(3500)}, "other load on m leaves only 3.5 threads", "other load on m is too high"},
		{Block{Kind: "outside", Machine: "m", Resource: "memory", Need: 8000, Free: free(-1)}, "other load on m leaves no memory", "other load on m is too high"},
		{Block{Kind: "outside", Machine: "m", Resource: "memory", Need: 8000}, "other load on m is too high", ""},
		{Block{Kind: "gone", Why: "it is no longer configured"}, "it is no longer configured", ""},
		{Block{Kind: "a new kind", Why: "the moon is wrong"}, "the moon is wrong", ""},
		{Block{Kind: "a new kind"}, "the controller gives no reason", ""},
	} {
		if c.narrow == "" {
			c.narrow = c.wide
		}
		for narrow, want := range map[bool]string{false: c.wide, true: c.narrow} {
			if got := Starts(waits(on("r", c.block)), narrow); !slices.Equal(got, []string{"Not on r: " + want}) {
				t.Errorf("%s, narrow %v: %q, want %q", c.block.Kind, narrow, got, want)
			}
		}
	}
}

func TestTheMostUsefulComesFirst(t *testing.T) {
	never := on("never", Block{Kind: "label", Why: "it lacks the label kvm"})
	never.Never = true
	big := on("big", Block{Kind: "size", Machine: "m", Resource: "memory", Why: "m has 62 GiB of memory for jobs, 90 GiB are asked for"})
	big.Never = true
	full := Block{Kind: "full", Machine: "m"}
	order := []Choice{
		on("one", full, []string{"j99"}),
		on("younger", full, []string{"j100"}),
		on("either", full, []string{"j101"}, []string{"j102"}),
		on("two", full, []string{"j1", "j2"}),
		on("closed", Block{Kind: "silent", Machine: "m", Why: "no contact with m"}),
		on("delays", Block{Kind: "delays", Job: "j5"}, []string{"j5"}),
		on("outside", Block{Kind: "outside", Machine: "m"}),
	}
	var want []string
	for _, c := range order {
		want = append(want, Starts(waits(c), false)[0])
	}
	mixed := slices.Clone(order)
	slices.Reverse(mixed)
	j := waits(append(mixed, never)...)
	if got := Starts(j, false); !slices.Equal(got, want) {
		t.Errorf("\n got %q\nwant %q", got, want)
	}
	if j.Choices[0].Runner != "outside" || j.Choices[7].Runner != "never" {
		t.Error("the job itself was changed")
	}
	untested := on("new", Block{Kind: "untested", Machine: "n", Why: "n is not tested yet"})
	if got := Starts(waits(order[6], order[5], untested), false); got[0] != "Not on new: n is not tested yet" {
		t.Errorf("a machine that somebody can open: %q", got)
	}
	if got := Starts(waits(never, big), false); !slices.Equal(got, []string{"Never on never: it lacks the label kvm", "Never on big: m has 62 GiB of memory for jobs, 90 GiB are asked for"}) {
		t.Errorf("no runner is left: %q", got)
	}
	if got := Starts(waits(big), true); !slices.Equal(got, []string{"Never on big: m has too little memory for it"}) {
		t.Errorf("no runner is left, narrow: %q", got)
	}
}

// The sentence names the runner. A machine of the same name is not named again; another one is.
func TestTheNameStandsOnce(t *testing.T) {
	for _, c := range []struct {
		block Block
		want  string
	}{
		{Block{Kind: "disk", Machine: "linux-2", Why: "linux-2 has 9.0 GiB of free disk, less than 20.0 GiB"}, "has 9.0 GiB of free disk, less than 20.0 GiB"},
		{Block{Kind: "trouble", Machine: "linux-2", Why: "linux-2: its drive data is not there: /mnt/data"}, "its drive data is not there: /mnt/data"},
		{Block{Kind: "paused", Machine: "linux-2"}, "is paused"},
		{Block{Kind: "silent", Machine: "linux-2", Why: "no contact with linux-2"}, "no contact with linux-2"},
		{Block{Kind: "disk", Machine: "linux-20", Why: "linux-20 has 9.0 GiB of free disk"}, "linux-20 has 9.0 GiB of free disk"},
	} {
		if got := Starts(waits(on("linux-2", c.block)), false); !slices.Equal(got, []string{"Not on linux-2: " + c.want}) {
			t.Errorf("%s: %q, want %q", c.block.Kind, got, c.want)
		}
	}
}

// The controller was off for a day, and Waited stood still: only the moment of the answer tells which day it is.
func TestStartsAt(t *testing.T) {
	j := waits(on("r", Block{Kind: "paused", Machine: "m", Ends: now.Add(time.Hour)}))
	j.Arrived = now.Add(-24 * time.Hour)
	if got := StartsAt(j, now, false); !slices.Equal(got, []string{"Not on r: m is paused until 11:02"}) {
		t.Errorf("paused: %q", got)
	}
	j = Job{Phase: PhaseParked, Arrived: j.Arrived, Waited: 60, Expires: now.Add(24 * time.Hour)}
	if got := StartsAt(j, now.UTC(), false); !slices.Equal(got, []string{"Parked: nobody waits for it, kept until 10:02 tomorrow"}) {
		t.Errorf("parked: %q", got)
	}
}

func TestStartsAtTheEdges(t *testing.T) {
	parked := Job{Phase: PhaseParked, Arrived: now, Choices: []Choice{on("r", Block{})}}
	if got := Starts(parked, false); !slices.Equal(got, []string{"Parked: nobody waits for it"}) {
		t.Errorf("parked without an end: %q", got)
	}
	parked.Expires = now.Add(time.Hour)
	if got := Starts(parked, false); !slices.Equal(got, []string{"Parked: nobody waits for it, kept until 11:02"}) {
		t.Errorf("parked until later today: %q", got)
	}
	early := time.Date(2026, 12, 27, 6, 0, 0, 0, now.Location()) // in UTC it is still the day before
	parked.Arrived, parked.Expires = early.UTC(), early.Add(2*time.Hour)
	if got := Starts(parked, false); !slices.Equal(got, []string{"Parked: nobody waits for it, kept until 08:00"}) {
		t.Errorf("early in the morning: %q", got)
	}
	j := waits()
	if got := Starts(j, false); !slices.Equal(got, []string{"Not now: the controller gives no reason"}) {
		t.Errorf("without choices: %q", got)
	}
	if j.Why = "no runner is left that could take it"; !slices.Equal(Starts(j, false), []string{"Not now: " + j.Why}) {
		t.Errorf("without choices: %q", Starts(j, false))
	}
	for _, phase := range []string{PhaseGranted, PhaseRunning, PhaseClosing, PhaseEnded, ""} {
		if j.Phase = phase; Starts(j, false) != nil {
			t.Errorf("%q does not wait", phase)
		}
	}
	bad := on("r\x1b[2J", Block{Kind: "trouble", Why: "evil\u202e\n" + strings.Repeat("x", 1000)})
	if got := Starts(waits(bad), false)[0]; !strings.HasPrefix(got, "Not on r: evil x") || got != Clean(got, longestSentence) {
		t.Errorf("not clean: %q", got)
	}
}
