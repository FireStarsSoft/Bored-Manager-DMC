package wire

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/golden"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// bodies has the type of the body for each kind.
var bodies = map[string]func() any{
	KindGate: func() any { return new(Gate) }, KindHello: func() any { return new(Hello) }, KindWelcome: func() any { return new(Welcome) },
	KindSubmit: func() any { return new(Submit) }, KindWait: func() any { return new(Wait) }, KindLeave: func() any { return new(One) },
	KindHold: func() any { return new(Hold) }, KindDone: func() any { return new(Done) }, KindRelease: func() any { return new(One) },
	KindCancel: func() any { return new(One) }, KindRead: func() any { return new(Read) }, KindDrop: func() any { return new(One) },
	KindPause: func() any { return new(Pause) }, KindAllow: func() any { return new(Allow) }, KindReport: func() any { return new(Report) },
	KindSeen: func() any { return new(Seen) }, KindLimited: func() any { return new(Limited) }, KindAnswer: func() any { return new(Answer) },
	KindQueue: func() any { return new(Queue) }, KindSeat: func() any { return new(Granted) }, KindEnded: func() any { return new(Ended) },
	KindSeats: func() any { return new(Seats) }, KindBye: func() any { return new(Bye) },
}

// testdata/lines.jsonl has every kind of line. A change that makes this test fail breaks the programs that are installed: give the
// field another name, or raise Proto.
func TestTheLanguageStays(t *testing.T) {
	seen := map[string]bool{}
	var all []any
	for _, raw := range golden.Lines(t, "testdata/lines.jsonl") {
		var l Line
		golden.Trip(t, raw, &l)
		body := bodies[l.Kind]
		if body == nil {
			t.Errorf("no body is known for %q", l.Kind)
			continue
		}
		seen[l.Kind] = true
		b := body()
		golden.Trip(t, l.Body, b)
		if a, ok := b.(*Answer); ok && a.View != nil {
			golden.Trip(t, a.View, new(view.Answer))
		}
		all = append(all, b)
	}
	for kind := range bodies {
		if !seen[kind] {
			t.Errorf("no line has the kind %q", kind)
		}
	}
	golden.Full(t, all...)
}

// A controller of 0.2.0 reads a report with these types: they are those of that version, and stay as they are. It uses all that it knows and
// skips the drives. This shows that the field is no other one's and that a line with it is read as before; it does not run the old program.
func TestAReportForAnOldController(t *testing.T) {
	type level struct {
		CPU    int64 `json:"cpu_milli"`
		Mem    int64 `json:"mem_bytes"`
		Commit int64 `json:"commit_bytes,omitempty"`
	}
	type reading struct {
		Machine string  `json:"machine"`
		Boot    string  `json:"boot"`
		Docker  string  `json:"docker,omitempty"`
		Total   level   `json:"total"`
		Used    level   `json:"used"`
		Disk    int64   `json:"disk_free_bytes"`
		TempC   float64 `json:"temp_c,omitempty"`
	}
	type report struct {
		Computer *struct {
			Host      string   `json:"host,omitempty"`
			Addresses []string `json:"addresses"`
		} `json:"computer,omitempty"`
		Ping     int64     `json:"ping_us,omitempty"`
		Readings []reading `json:"readings"`
		Troubles []struct {
			Machine string `json:"machine"`
			Reason  string `json:"reason"`
		} `json:"troubles,omitempty"`
		NotRunning []string          `json:"not_running,omitempty"`
		Works      []json.RawMessage `json:"works"`
		Strays     []json.RawMessage `json:"strays"`
	}
	free := int64(590 << 30)
	r := Report{Ping: 630, Works: []Work{}, Strays: []view.Stray{}, Computer: &Computer{Host: "win-2", Addresses: []string{"192.0.2.12"}},
		Readings: []Reading{{Machine: "win-2", Boot: "b", Total: view.Level{CPU: 16000, Mem: 64 << 30, Commit: 1}, Used: view.Level{CPU: 5, Mem: 7}, Disk: free, TempC: 50}}}
	old := func() (got report) {
		t.Helper()
		var line bytes.Buffer
		if err := Write(&line, KindReport, 14, r); err != nil {
			t.Fatal(err)
		}
		l, err := NewReader(&line, MostReport).Next()
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(l.Body, &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	without := old()
	for range 8 { // two each: as many as an agent says
		r.Readings[0].Drives = append(r.Readings[0].Drives, view.Drive{Name: "d", Kind: view.DriveNVMe, Size: 930 << 30, Free: &free}, view.Drive{Name: "e", Gone: true})
	}
	if with := old(); !reflect.DeepEqual(with, without) || with.Readings[0].Disk != free || with.Readings[0].Total.CPU != 16000 {
		t.Errorf("with drives %+v\nwithout %+v", with, without)
	}
}
