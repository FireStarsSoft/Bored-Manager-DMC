package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

var ever = time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)

// texts returns the Text of the events between two moments.
func texts(t *testing.T, d *Dir, from, to time.Time) string {
	t.Helper()
	var got []string
	must(t, d.Each(Events, from, to, func(line []byte) error {
		var e Event
		must(t, json.Unmarshal(line, &e))
		got = append(got, e.Text)
		return nil
	}))
	return strings.Join(got, " ")
}

func event(at time.Time, text string) Event { return Event{Time: at, What: "start", Text: text} }

func files(t *testing.T, d *Dir) []string {
	t.Helper()
	all, err := filepath.Glob(filepath.Join(d.path, "*", "*"))
	must(t, err)
	for i := range all {
		all[i], _ = filepath.Rel(d.path, all[i])
		all[i] = filepath.ToSlash(all[i])
	}
	return all
}

func TestFilesAreNamedInUTC(t *testing.T) {
	d := open(t, t.TempDir())
	at := time.Date(2027, 1, 1, 3, 0, 0, 0, time.FixedZone("", 7*3600)) // still 2026 in UTC
	for k := range kinds {
		must(t, d.Add(k, at, Event{Time: at}))
	}
	must(t, d.Add(Events, noon)) // no lines, no file
	want := []string{"events/2026-12-31.jsonl", "jobs/2026-12.jsonl", "minute/2026-12-31.jsonl", "quarter/2026-12.jsonl"}
	if got := files(t, d); !slices.Equal(got, want) {
		t.Errorf("files %v, want %v", got, want)
	}
	n := 0
	must(t, d.Each(Events, at, at, func([]byte) error { n++; return nil }))
	if n != 1 {
		t.Errorf("%d lines at that moment", n)
	}
}

func TestEachBetweenTwoMoments(t *testing.T) {
	d := open(t, t.TempDir())
	if got := texts(t, d, time.Time{}, ever); got != "" {
		t.Errorf("without a folder: %q", got)
	}
	day := 24 * time.Hour
	must(t, d.Add(Events, noon.Add(day), event(noon.Add(day), "d")))
	must(t, d.Add(Events, noon, event(noon, "a"), event(noon.Add(time.Minute), "b")))
	must(t, d.Add(Events, noon, event(noon.Add(time.Hour), "c")))
	put(t, filepath.Join(d.path, "events", "notes.jsonl"), `{"text":"not ours"}`)
	for _, c := range []struct {
		from, to time.Time
		want     string
	}{
		{time.Time{}, ever, "a b c d"},
		{noon, noon.Add(time.Hour), "a b c"},
		{noon.Add(time.Second), noon.Add(time.Hour - time.Second), "b"},
		{noon.Add(2 * time.Hour), noon.Add(day), "d"},
		{noon.Add(day + 1), ever, ""},
		{time.Time{}, noon.Add(-1), ""},
	} {
		if got := texts(t, d, c.from, c.to); got != c.want {
			t.Errorf("from %v to %v: %q, want %q", c.from, c.to, got, c.want)
		}
	}
	stop, n := errors.New("stop"), 0
	if err := d.Each(Events, noon, ever, func([]byte) error { n++; return stop }); err != stop || n != 1 {
		t.Errorf("it ended with %v after %d", err, n)
	}
}

func TestEachWhileOthersWrite(t *testing.T) {
	d := open(t, t.TempDir())
	next := noon.AddDate(0, 0, 1)
	must(t, d.Add(Events, noon, event(noon, "a"), event(noon, "b")))
	must(t, d.Add(Events, next, event(next, "c")))
	n := 0
	must(t, d.Each(Events, noon, noon, func([]byte) error {
		if n++; n > 2 {
			return errors.New("it reads what is added meanwhile")
		}
		return d.Add(Events, noon, event(noon, "more"))
	}))
	if got := texts(t, d, noon, noon); got != "a b more more" {
		t.Errorf("lines %q", got)
	}
	n = 0
	must(t, d.Each(Events, noon, ever, func([]byte) error { // Prune takes the second file away meanwhile
		if n++; n == 1 {
			return os.Remove(filepath.Join(d.path, "events", "2026-12-28.jsonl"))
		}
		return nil
	}))
	if n != 4 {
		t.Errorf("%d lines, want 4", n)
	}
}

// A new file has to be found again after a power cut, and with it its folder.
func TestANewFileReachesTheDisk(t *testing.T) {
	d := open(t, t.TempDir())
	var steps []string
	d.sync = func(f *os.File) error { steps = append(steps, "file"); return f.Sync() }
	d.syncDir = func(path string) error { steps = append(steps, filepath.Base(path)); return syncDir(path) }
	top := filepath.Base(d.path)
	for _, k := range []Kind{Events, Jobs} {
		steps = nil
		must(t, d.Add(k, noon, event(noon, "a")))
		must(t, d.Add(k, noon, event(noon, "b")))
		if want := []string{string(k), top, "file", "file"}; !slices.Equal(steps, want) {
			t.Errorf("steps %v, want %v", steps, want)
		}
	}
	broken := errors.New("broken")
	d.syncDir = func(string) error { return broken }
	next := noon.AddDate(0, 0, 1)
	if err := d.Add(Events, next, event(next, "c")); !errors.Is(err, broken) {
		t.Errorf("the folder does not get to the disk: %v", err)
	}
	if got := texts(t, d, noon, ever); got != "a b" {
		t.Errorf("lines %q", got)
	}
}

func TestJobsByTheirEnd(t *testing.T) {
	d := open(t, t.TempDir())
	for i, id := range []string{"j1", "j2", "j1"} {
		must(t, d.Add(Jobs, noon, view.Job{ID: id, Ended: noon.Add(time.Duration(i) * time.Hour)}))
	}
	var got []string
	must(t, d.Each(Jobs, noon.Add(time.Minute), ever, func(line []byte) error {
		var j view.Job
		must(t, json.Unmarshal(line, &j))
		got = append(got, j.ID)
		return nil
	}))
	if !slices.Equal(got, []string{"j2", "j1"}) {
		t.Errorf("got %v", got)
	}
}

func TestALineWithoutATime(t *testing.T) {
	d := open(t, t.TempDir())
	must(t, d.Add(Events, noon, map[string]string{"text": "a"}))
	if got := texts(t, d, noon.Add(time.Hour), ever); got != "a" {
		t.Errorf("on its day: %q", got)
	}
	if got := texts(t, d, noon.AddDate(0, 0, 1), ever) + texts(t, d, time.Time{}, noon.AddDate(0, 0, -1)); got != "" {
		t.Errorf("on other days: %q", got)
	}
}

// The machine stops while a line is being written, at each of its bytes.
func TestHalfWrittenLine(t *testing.T) {
	d := open(t, t.TempDir())
	path := filepath.Join(d.path, "events", "2026-12-27.jsonl")
	must(t, d.Add(Events, noon, event(noon, "a"), event(noon, "b")))
	b, err := os.ReadFile(path)
	must(t, err)
	first := strings.Index(string(b), "\n") + 1
	for n := first; n <= len(b); n++ {
		put(t, path, string(b[:n]))
		half := "a"
		if n >= len(b)-1 { // only the line end is missing: that is all of it
			half = "a b"
		}
		if got := texts(t, d, noon, noon); got != half {
			t.Fatalf("%d bytes: %q, want %q", n, got, half)
		}
		must(t, d.Add(Events, noon, event(noon, "c")))
		if got := texts(t, d, noon, noon); got != half+" c" {
			t.Fatalf("%d bytes and one more line: %q", n, got)
		}
		if after, _ := os.ReadFile(path); strings.Contains(string(after), "\n\n") {
			t.Fatalf("an empty line: %q", after)
		}
	}
	put(t, path, string(b[:first])+strings.Repeat("\x00", 5000)) // what a power cut can leave
	must(t, d.Add(Events, noon, event(noon, "c")))
	if got := texts(t, d, noon, noon); got != "a c" {
		t.Errorf("after zeros: %q", got)
	}
}

func TestAddThatFails(t *testing.T) {
	d := open(t, t.TempDir())
	must(t, d.Add(Events, noon, event(noon, "a")))
	broken := errors.New("broken")
	d.sync = func(*os.File) error { return broken }
	for _, k := range []Kind{Events, Jobs} {
		if err := d.Add(k, noon, event(noon, "b")); !errors.Is(err, broken) {
			t.Errorf("%s: %v", k, err)
		}
	}
	must(t, d.Add(Minutes, noon, Load{Time: noon})) // not worth the wait
	d.sync = (*os.File).Sync
	if d.Add(Events, noon, event(noon, "b"), 7) == nil || d.Add(Events, noon, make(chan int)) == nil {
		t.Error("something that is not an object was written")
	}
	if d.Add("../x", noon, Event{}) == nil || d.Each("../x", noon, noon, nil) == nil {
		t.Error("there is no such kind")
	}
	if got := texts(t, d, noon, noon); got != "a" {
		t.Errorf("lines %q", got)
	}
}

func TestPrune(t *testing.T) {
	d := open(t, t.TempDir())
	must(t, d.Prune(noon))
	for _, name := range []string{
		"events/2026-09-27.jsonl", "events/2026-09-28.jsonl", // 28 September ends 90 days and 12 hours before noon
		"events/notes.jsonl", "events/2020-01-01.txt",
		"jobs/2026-08.jsonl", "jobs/2026-09.jsonl",
		"minute/2026-12-12.jsonl", "minute/2026-12-13.jsonl",
		"quarter/2026-08.jsonl", "quarter/2026-09.jsonl",
	} {
		put(t, filepath.Join(d.path, name), "{}\n")
	}
	must(t, d.Prune(noon))
	want := []string{"events/2020-01-01.txt", "events/2026-09-28.jsonl", "events/notes.jsonl", "jobs/2026-09.jsonl", "minute/2026-12-13.jsonl", "quarter/2026-09.jsonl"}
	if got := files(t, d); !slices.Equal(got, want) {
		t.Errorf("left: %v\nwant: %v", got, want)
	}
}

// A line of 0.4.0 has no drives. And that version reads the lines of this one after a step back, with these types: they are its own, and stay
// as they are. It skips the drives; this does not run the old program.
func TestLoadsOfAnotherVersion(t *testing.T) {
	type row struct {
		Time    time.Time  `json:"time,omitzero"`
		Open    float64    `json:"open"`
		Total   view.Level `json:"total,omitzero"`
		Outside view.Level `json:"outside,omitzero"`
		Held    view.Level `json:"held,omitzero"`
		Used    view.Level `json:"used"`
		Most    view.Level `json:"most"`
		TempC   float64    `json:"temp_c,omitempty"`
	}
	type load struct {
		Time     time.Time      `json:"time"`
		Machines map[string]row `json:"machines"`
		Jobs     map[string]row `json:"jobs"`
	}
	d := open(t, t.TempDir())
	at, free := time.Date(2026, 12, 27, 3, 1, 0, 0, time.UTC), int64(5)
	level := view.Level{CPU: 7, Mem: 9}
	was := load{Time: at, Machines: map[string]row{"linux-1": {Open: 1, Total: level, Used: level, Most: level}}, Jobs: map[string]row{"j1": {Used: level}}}
	is := Load{Time: at.Add(time.Minute), Machines: map[string]view.LoadRow{"linux-1": {Open: 1, Total: level, Used: level, Most: level}}, Jobs: map[string]view.LoadRow{"j1": {Used: level}}}
	is.Drives = map[string][]view.Drive{"linux-1": {{Name: "home", Size: 9, Free: &free}}}
	for _, l := range []struct {
		at   time.Time
		line any
	}{{was.Time, was}, {is.Time, is}} {
		if err := d.Add(Minutes, l.at, l.line); err != nil {
			t.Fatal(err)
		}
	}
	var older []load
	var newer []Load
	err := d.Each(Minutes, at, at.Add(time.Hour), func(line []byte) error {
		older, newer = append(older, load{}), append(newer, Load{})
		return errors.Join(json.Unmarshal(line, &older[len(older)-1]), json.Unmarshal(line, &newer[len(newer)-1]))
	})
	if err != nil || len(newer) != 2 {
		t.Fatalf("%v, %d lines", err, len(newer))
	}
	if newer[0].Drives != nil || !reflect.DeepEqual(newer[0].Machines, is.Machines) || !reflect.DeepEqual(newer[1], is) {
		t.Errorf("this version reads\n%+v, want\n%+v", newer, is)
	}
	older[1].Time = at
	if !reflect.DeepEqual(older[0], was) || !reflect.DeepEqual(older[1], was) {
		t.Errorf("the older one reads\n%+v, want twice\n%+v", older, was)
	}
}

// What a line begins with only saves work: where its time stands changes nothing.
func TestTheTimeOfALineAnywhere(t *testing.T) {
	d := open(t, t.TempDir())
	must(t, d.Add(Events, noon, event(noon, "a")))
	at := func(m int) string { return noon.Add(time.Duration(m) * time.Minute).Format(time.RFC3339Nano) }
	f, err := os.OpenFile(filepath.Join(d.path, files(t, d)[0]), os.O_APPEND|os.O_WRONLY, 0)
	must(t, err)
	for _, line := range []string{
		`{"text":"b","time":"` + at(1) + `"}`, `{"text":"-","time":"` + at(9) + `"}`, `{ "time" : "` + at(2) + `", "text":"c"}`, `{"time":"` + at(9) + `","text":"-"}`,
		`{"time":"` + at(9), `{"time":"` + at(3) + `","text":"half`, `{"time":"noon","text":"-"}`, `{"time":"0001-01-01T00:00:00Z","text":"d"}`, `{"text":"e"}`,
	} {
		_, err := f.WriteString(line + "\n")
		must(t, err)
	}
	must(t, f.Close())
	if got := texts(t, d, noon, noon.Add(5*time.Minute)); got != "a b c d e" {
		t.Errorf("lines %q", got)
	}
}
