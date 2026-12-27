package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

var noon = time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

// state has mark in both of its parts, to see that they come from one Save.
func state(program, mark string) Saved {
	part := json.RawMessage(`{"mark":"` + mark + `"}`)
	return Saved{Program: program, Time: noon, Sched: part, Side: part}
}

func wantState(t *testing.T, d *Dir, mark string) {
	t.Helper()
	s, err := d.Load()
	if err != nil || s == nil {
		t.Fatalf("state %v, %v; want %s", s, err, mark)
	}
	want := `{"mark":"` + mark + `"}`
	if string(s.Sched) != want || string(s.Side) != want || s.Format != Format || !s.Time.Equal(noon) {
		t.Errorf("got %s and %s, format %d, %v; want %s", s.Sched, s.Side, s.Format, s.Time, want)
	}
}

func names(t *testing.T, d *Dir) []string {
	t.Helper()
	all, err := os.ReadDir(d.path)
	must(t, err)
	var n []string
	for _, e := range all {
		n = append(n, e.Name())
	}
	return n
}

func TestSaveAndLoad(t *testing.T) {
	d := open(t, t.TempDir())
	if s, err := d.Load(); s != nil || err != nil {
		t.Fatalf("the first start: %v, %v", s, err)
	}
	must(t, d.Save(state("0.1.0", "a longer one")))
	must(t, d.Save(state("0.1.0", "2")))
	wantState(t, d, "2")
	if n := names(t, d); !slices.Equal(n, []string{lockName, stateName}) {
		t.Errorf("files: %v", n)
	}
	for _, s := range []Saved{{}, {Sched: json.RawMessage(`{}`)}, {Side: json.RawMessage(`{}`)}, {Sched: json.RawMessage(`null`), Side: json.RawMessage(`{}`)}, {Sched: json.RawMessage(`{`), Side: json.RawMessage(`{}`)}} {
		if d.Save(s) == nil {
			t.Errorf("%s, %s was stored", s.Sched, s.Side)
		}
	}
	wantState(t, d, "2")
}

// The process or the machine stops while a state is being written: wherever that was, the one before it counts.
func TestHalfWrittenState(t *testing.T) {
	path := t.TempDir()
	d := open(t, path)
	must(t, d.Save(state("0.1.0", "2")))
	next, err := os.ReadFile(d.file(stateName))
	must(t, err)
	must(t, d.Save(state("0.1.0", "1")))
	for n := range len(next) + 1 {
		must(t, d.Close())
		put(t, d.file(halfName), string(next[:n]))
		d = open(t, path)
		wantState(t, d, "1")
		if n := names(t, d); slices.Contains(n, halfName) {
			t.Fatalf("files: %v", n)
		}
	}
}

// The order in which it gets to the disk is what counts after a power cut.
func TestTheDiskFirst(t *testing.T) {
	d := open(t, t.TempDir())
	must(t, d.Save(state("0.1.0", "1")))
	var steps []string
	d.sync = func(f *os.File) error {
		b, _ := os.ReadFile(f.Name())
		steps = append(steps, fmt.Sprintf("file %v", bytes.Contains(b, []byte(`"2"`)) && json.Valid(b)))
		wantState(t, d, "1")
		return f.Sync()
	}
	d.syncDir = func(path string) error {
		steps = append(steps, fmt.Sprintf("folder %v", path == d.path))
		wantState(t, d, "2")
		return syncDir(path)
	}
	must(t, d.Save(state("0.1.0", "2")))
	if want := []string{"file true", "folder true"}; !slices.Equal(steps, want) {
		t.Errorf("steps %v, want %v", steps, want)
	}
}

func TestSaveThatFails(t *testing.T) {
	broken := errors.New("broken")
	d := open(t, t.TempDir())
	must(t, d.Save(state("0.1.0", "1")))

	d.sync = func(*os.File) error { return broken }
	if err := d.Save(state("0.1.0", "2")); !errors.Is(err, broken) {
		t.Errorf("the file does not get to the disk: %v", err)
	}
	wantState(t, d, "1")
	if n := names(t, d); slices.Contains(n, halfName) {
		t.Errorf("files: %v", n)
	}
	d.sync = (*os.File).Sync

	d.syncDir = func(string) error { return broken }
	if err := d.Save(state("0.1.0", "3")); !errors.Is(err, broken) {
		t.Errorf("the folder does not get to the disk: %v", err)
	}
	d.syncDir = syncDir

	must(t, os.Mkdir(d.file(halfName), 0o700)) // so that nothing can be written there
	put(t, d.file(halfName)+"/x", "")
	synctest.Test(t, func(t *testing.T) {
		if d.Save(state("0.1.0", "4")) == nil {
			t.Error("a state was stored without a file")
		}
	})
	wantState(t, d, "3")
}

func TestDamagedState(t *testing.T) {
	d := open(t, t.TempDir())
	must(t, d.Save(state("0.1.0", "1")))
	whole, err := os.ReadFile(d.file(stateName))
	must(t, err)
	bad := []string{strings.Repeat("\x00", len(whole)), string(whole) + "}", "null", "{}", "[]",
		`{"format":1,"program":5,"sched":{},"side":{}}`,
		`{"format":1,"sched":{}}`, `{"format":1,"side":{}}`, `{"format":0,"sched":{},"side":{}}`, `{"format":1,"sched":null,"side":{}}`}
	for n := range whole {
		bad = append(bad, string(whole[:n]))
	}
	for _, text := range bad {
		put(t, d.file(stateName), text)
		if s, err := d.Load(); !errors.Is(err, ErrDamaged) || s != nil {
			t.Errorf("%.60q: %v, %v", text, s, err)
		}
	}
	// This one is whole, so nobody may be told to begin again without it.
	put(t, d.file(stateName), `{"format":2,"program":"9.0","other":1}`)
	if _, err := d.Load(); err == nil || errors.Is(err, ErrDamaged) || !strings.Contains(err.Error(), "9.0") {
		t.Errorf("a newer form: %v", err)
	}
}

func TestMissingState(t *testing.T) {
	for name, c := range map[string]struct {
		file, text string
		damaged    bool
	}{
		"nothing":                 {},
		"a job":                   {"jobs/2026-12.jsonl", `{"id":"j1"}` + "\n", true},
		"half a job":              {"jobs/2026-12.jsonl", `{"id`, true},
		"no job in the file":      {"jobs/2026-12.jsonl", "", false},
		"a job that has a seat":   {"events/2026-12-27.jsonl", `{"time":"2026-12-27T01:00:00Z","what":"start"}` + "\n" + `{"time":"2026-12-27T02:00:00Z","what":"granted","job":"j1"}` + "\n", true},
		"only a start":            {"events/2026-12-27.jsonl", `{"time":"2026-12-27T01:00:00Z","what":"start"}` + "\n", false},
		"only a pause":            {"events/2026-12-27.jsonl", `{"time":"2026-12-27T01:00:00Z","what":"start"}` + "\n" + `{"time":"2026-12-27T02:00:00Z","what":"pause"}` + "\n", true},
		"only zeros":              {"events/2026-12-27.jsonl", "\x00\x00\x00", true},
		"no event in the file":    {"events/2026-12-27.jsonl", "", false},
		"the load of a job":       {"minute/2026-12-27.jsonl", `{"time":"2026-12-27T01:00:00Z","machines":{},"jobs":{"j1":{}}}` + "\n", true},
		"older load of a job":     {"quarter/2026-12.jsonl", `{"time":"2026-12-27T01:00:00Z","machines":{},"jobs":{"j1":{}}}` + "\n", true},
		"only load of machines":   {"minute/2026-12-27.jsonl", `{"time":"2026-12-27T01:00:00Z","machines":{"m":{}},"jobs":{}}` + "\n", false},
		"a copy":                  {"state-0.1.0.json", "{}", true},
		"the first one was begun": {halfName, `{"form`, false},
	} {
		t.Run(name, func(t *testing.T) {
			path := t.TempDir()
			if c.file != "" {
				put(t, path+"/"+c.file, c.text)
			}
			d := open(t, path)
			s, err := d.Load()
			if s != nil || errors.Is(err, ErrDamaged) != c.damaged || !c.damaged && err != nil {
				t.Errorf("got %v, %v", s, err)
			}
			must(t, d.Save(state("0.1.0", "1"))) // the owner may go on
			wantState(t, d, "1")
		})
	}
}

func TestKeep(t *testing.T) {
	d := open(t, t.TempDir())
	if d.Keep("0.1.0") == nil {
		t.Error("a copy of nothing")
	}
	read := func(name string) string {
		b, err := os.ReadFile(d.file(name))
		must(t, err)
		return string(b)
	}
	keep := func(state, want string) {
		t.Helper()
		put(t, d.file(stateName), state)
		must(t, d.Keep("0.1.0"))
		if got := read("state-0.1.0.json"); got != want {
			t.Errorf("the copy is %q, want %q", got, want)
		}
	}
	first, second := `{"format":1,"sched":{},"side":{}}`, `{"format":1,"sched":{"count":9},"side":{}}`
	newer := `{"format":2,"other":1}` // whole too, for the program that wrote it
	keep("damaged", "damaged")
	keep("later", "later") // neither is a state, and what was worth keeping is the one of now
	keep(first, first)
	keep(second, second) // after a way back and a second upgrade
	keep("damaged", second)
	keep(newer, newer)
	// The clock was wrong when the first one was made. The one that is new stays all the same.
	must(t, os.Chtimes(d.file("state-0.1.0.json"), noon, noon.AddDate(80, 0, 0)))
	for i, name := range []string{"0.2.0", "0.3.0-rc.1+x", "(devel)"} {
		must(t, d.Keep(name))
		at := noon.AddDate(70, 0, i)
		must(t, os.Chtimes(d.file("state-"+name+".json"), at, at))
	}
	want := []string{lockName, "state-(devel).json", "state-0.1.0.json", "state-0.3.0-rc.1+x.json", stateName}
	if n := names(t, d); !slices.Equal(n, want) {
		t.Errorf("files %v, want %v", n, want)
	}
	must(t, d.Keep("0.4.0"))
	want = []string{lockName, "state-(devel).json", "state-0.1.0.json", "state-0.4.0.json", stateName}
	if n := names(t, d); !slices.Equal(n, want) {
		t.Errorf("files %v, want %v", n, want)
	}
	for _, name := range []string{"", "../x", `a\b`, "a:b", "a/b", "a b", "a\x00"} {
		if d.Keep(name) == nil {
			t.Errorf("a copy named %q", name)
		}
	}
}
