package tui

import (
	"encoding/json"
	"errors"
	"flag"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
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
}

var drawings = []drawing{
	{"main", 120, 30, "j143", Overview, nil},
	{"narrow", 80, 30, "j143", Overview, nil},
	{"waitingjob", 120, 31, "j143", Detail, nil},
	{"runningjob", 120, 30, "j142", Detail, nil},
	{"busy", 120, 31, "j161", Overview, nil},
	{"trouble", 120, 30, "j143", Overview, nil},
	{"start", 120, 30, "", Overview, nil},
	{"down", 120, 30, "", Overview, func(m *Model) {
		m.Away, m.Now, m.Next = errors.New("the connection was cut"), here.Add(35*time.Second), here.Add(40*time.Second)
	}},
	{"help", 120, 30, "j143", Help, nil},
	{"held", 120, 30, "j151", Overview, nil},
	{"heldjob", 120, 30, "j151", Detail, nil},
}

func (d drawing) model(t testing.TB) Model {
	a := answer(t, "screen-"+d.name)
	m := Model{Page: d.page, Data: a, Detail: a, Got: here, Now: here, Focus: Waiting, Selected: d.selected, Every: time.Second}
	if d.selected != "" && find(a.Running, d.selected) >= 0 {
		m.Focus = Running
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
