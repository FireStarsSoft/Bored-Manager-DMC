package store

import (
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/golden"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

func TestTheStateStays(t *testing.T) {
	var s Saved
	golden.Trip(t, golden.File(t, "testdata/state.json"), &s)
	if s.Format != Format {
		t.Errorf("format %d, want %d", s.Format, Format)
	}
	golden.Full(t, s)
}

// testdata/lines.jsonl has a line of each type, with the kind in front of it.
func TestTheLinesStay(t *testing.T) {
	types := map[Kind]func() any{
		Jobs: func() any { return new(view.Job) }, Events: func() any { return new(Event) },
		Minutes: func() any { return new(Load) }, Quarters: func() any { return new(Load) },
	}
	seen := map[Kind]bool{}
	all := []any{Event{}, Load{}}
	for _, raw := range golden.Lines(t, "testdata/lines.jsonl") {
		kind, line := split(string(raw))
		if types[kind] == nil {
			t.Errorf("no type is known for %q", kind)
			continue
		}
		v := types[kind]()
		golden.Trip(t, []byte(line), v)
		seen[kind], all = true, append(all, v)
	}
	if len(seen) != len(types) {
		t.Errorf("only %v have a line", seen)
	}
	golden.Full(t, all...)
}

func split(raw string) (Kind, string) {
	for i, r := range raw {
		if r == ' ' {
			return Kind(raw[:i]), raw[i+1:]
		}
	}
	return "", raw
}
