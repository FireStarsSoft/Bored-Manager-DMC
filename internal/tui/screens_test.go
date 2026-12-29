package tui

import (
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

var write = flag.Bool("write", false, "write the expected pictures again: compare them with the drawings afterwards")

func answer(t testing.TB, name string) *view.Answer {
	t.Helper()
	b, err := os.ReadFile("../view/testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	a := &view.Answer{}
	if err := json.Unmarshal(b, a); err != nil {
		t.Fatal(err)
	}
	return a
}

// here is the clock of the computer with the screen. It is wrong by hours, which must not show.
var here = time.Date(2026, 12, 27, 19, 30, 0, 0, time.UTC)

// drawing is one of the approved pictures: its data, its size, and what was pressed before.
type drawing struct {
	name          string
	width, height int
	selected      string
	page          Page
	change        func(*Model)
	machine       string // the marked one, or that on the page
	hour, course  string // the files of the Curves: that of the last hour, and that of the page of a machine
	span          int
}

var drawings = []drawing{
	{"main", 120, 30, "j143", Overview, nil, "", "main", "", 0},
	{"narrow", 80, 30, "j143", Overview, nil, "", "main", "", 0},
	{"waitingjob", 120, 31, "j143", Detail, nil, "", "", "", 0},
	{"runningjob", 120, 32, "j142", Detail, nil, "", "", "", 0},
	{"busy", 120, 33, "j151", Overview, func(m *Model) { // that nobody is connected to two of the jobs is not in the file: a replay of the scene has no way to it
		at := func(hour, min int) time.Time { return time.Date(2026, 12, 27, hour-7, min, 0, 0, time.UTC) }
		none, soak, api := int64(0), &m.Data.Running[1], &m.Data.Running[2]
		soak.Used.CPU, soak.Cut, soak.Suspended, soak.Ends = none, at(9, 1), at(9, 31), at(9+24, 31)
		api.Command, api.Cut, api.Suspends = false, at(9, 50), at(10, 20)
	}, "", "busy", "", 0},
	{"trouble", 120, 33, "j143", Overview, nil, "", "trouble", "", 0},
	{"start", 120, 30, "", Overview, nil, "win-1", "start", "", 0},
	{"down", 120, 30, "", Overview, func(m *Model) {
		m.Away, m.Now, m.Next = errors.New("the connection was cut"), here.Add(35*time.Second), here.Add(40*time.Second)
	}, "", "main", "", 0},
	{"help", 120, 39, "j143", Help, nil, "", "", "", 0},
	{"held", 120, 30, "j151", Overview, nil, "", "busy", "", 0},
	{"heldjob", 120, 30, "j151", Detail, nil, "", "", "", 0},
	{"machine", 120, 30, "", Machine, nil, "linux-1", "main", "linux-1", 1},
	{"machinegap", 80, 30, "", Machine, nil, "win-1", "main", "win-1", 2},
	{"real", 130, 50, "", Overview, nil, "win-1", "real", "", 0},
	{"realnarrow", 80, 24, "", Overview, nil, "win-1", "real", "", 0},
}

// file is where its data stands: some pictures are of one scene.
func (d drawing) file() string {
	from := map[string]string{"machine": "main", "machinegap": "main", "realnarrow": "real"}[d.name]
	return "screen-" + cmp.Or(from, d.name)
}

func (d drawing) model(t testing.TB) Model {
	a := answer(t, d.file())
	m := Model{Page: d.page, Data: a, Detail: a, Got: here, Now: here, Focus: Waiting, Selected: d.selected, Every: time.Second}
	if d.selected != "" && find(a.Running, d.selected) >= 0 {
		m.Focus = Running
	}
	if m.Machine, m.Span = d.machine, d.span; d.machine != "" {
		m.Focus = Machines
	}
	if d.hour != "" {
		m.Hour = answer(t, "curves-"+d.hour)
	}
	if d.course != "" {
		m.Course = answer(t, "curves-"+d.course)
	}
	if d.change != nil {
		d.change(&m)
	}
	return m
}

// The expected pictures were compared with the drawings row by row.
func TestTheDrawings(t *testing.T) {
	for _, d := range drawings {
		t.Run(d.name, func(t *testing.T) {
			got := d.model(t).Draw(d.width, d.height).Text()
			path := "testdata/screen-" + d.name + ".txt"
			if *write {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			want := strings.Split(string(b), "\n")
			for i, row := range strings.Split(got, "\n") {
				if i >= len(want) || row != want[i] {
					t.Errorf("row %d\n got %q\nwant %q", i+1, row, append(want, "nothing")[min(i, len(want))])
				}
			}
			if n := strings.Count(got, "\n"); n != len(want)-1 {
				t.Errorf("%d rows, want %d", n, len(want)-1)
			}
		})
	}
}

// The files name the colours of the charts with two of them, cell by cell: o is other load, h what jobs hold, b other load in front of what
// jobs hold, and . the ground of the chart.
func TestTheColoursOfTheCharts(t *testing.T) {
	for _, d := range drawings {
		if d.page != Machine {
			continue
		}
		t.Run(d.name, func(t *testing.T) {
			b, err := os.ReadFile("testdata/tones-" + d.name + ".txt")
			if err != nil {
				t.Fatal(err)
			}
			screen := d.model(t).Draw(d.width, d.height)
			for y, want := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
				var got strings.Builder
				if y < len(screen) {
					for _, s := range screen[y] {
						for _, r := range s.Text {
							got.WriteByte(letter(s, r))
						}
					}
				}
				if row := strings.TrimRight(got.String(), " "); row != want {
					t.Errorf("row %d\n got %q\nwant %q", y+1, row, want)
				}
			}
		})
	}
}

func letter(s Span, r rune) byte {
	switch {
	case s.Under == 0:
		return ' '
	case r == ' ' && s.Under == Plot:
		return '.'
	case s.Tone == Chart && s.Under == Plot:
		return 'o'
	case s.Tone == Held && s.Under == Plot:
		return 'h'
	case s.Tone == Chart && s.Under == Held:
		return 'b'
	}
	return '?'
}
