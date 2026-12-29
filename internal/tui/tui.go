// Package tui is the screen. Everything but the part that owns the terminal is plain: a model, what happens to it, and the
// picture that follows from it.
package tui

import (
	"context"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// Source gives what the screen shows. Overview and Job wait at most a few seconds; an error keeps the old numbers on the screen.
// An error with a method Final that gives true says that no try will follow: the screen has to be started again.
type Source interface {
	Overview(ctx context.Context) (*view.Answer, error)       // dmc queue
	Job(ctx context.Context, id string) (*view.Answer, error) // dmc job
	Next() time.Time                                          // of the next try to connect; zero: connected
	// Curves gives what is behind a time; long is that of one of view.Spans, in seconds. Without a machine it is the CPU of all of them. An error
	// with a method Unknown that gives true says that this controller does not know the question.
	Curves(ctx context.Context, machine string, long int64) (*view.Answer, error)
}

// Page is one of the pages.
type Page int

// The pages.
const (
	Overview Page = iota
	Detail        // of the job Selected
	Help
	Machine // the one with the name Model.Machine
)

// List is one of the lists of the Overview.
type List int

// The lists. On the screen and for the tab key Machines comes first.
const (
	Running List = iota
	Waiting
	Machines
)

// Model is all that the picture depends on, beside its size.
type Model struct {
	Page     Page
	Data     *view.Answer // nil: none yet
	Detail   *view.Answer
	Got      time.Time // when Data came, by the clock of this computer
	Away     error     // why there is nothing newer
	Next     time.Time // of the next try to connect
	Now      time.Time
	Focus    List
	Selected string // ID of a job in the list Focus; by ID, so the mark goes with it when the order changes
	Top      [3]int // for each List: the first entry that is shown when not all fit
	Every    time.Duration
	Chosen   bool // Every was set by hand: that of the controller does not count

	Machine  string       // the name of the one with the mark in the list Machines, and of the one on its page
	Span     int          // on that page: which of view.Spans
	Hour     *view.Answer // the Curves of the Overview; nil: none yet
	Course   *view.Answer // the Curves of Machine over Span; nil: none yet
	NoCourse error        // why there is no newer Course, although the controller answers
	NoCurves bool         // the controller does not know what Curves are
	Mono     bool         // no colours: a chart with two of them has whole characters, each part its own
	Whole    bool         // no block elements: every chart has whole characters

	// The rest is about the size of the window: fit sets it, so that a key can move by what is on the screen.
	Rows    [3]int // for each List: the entries that are shown
	Skip    int    // the other pages: the first row that is shown when not all fit
	Room    int    // the other pages: the rows that are shown
	Missing error  // why there are no details of the job, although the controller answers
}

// Paces are the values that Every goes through with + and -.
var Paces = []time.Duration{100 * time.Millisecond, 250 * time.Millisecond, 500 * time.Millisecond, time.Second, 2 * time.Second, 5 * time.Second,
	10 * time.Second, 30 * time.Second}

// usual is Every until the controller has said how often its agents report. Fastest is the least that Run takes.
const (
	usual   = time.Second
	Fastest = 100 * time.Millisecond
)

// Do is what has to be done after a key.
type Do int

// The things to do.
const (
	Nothing Do = iota
	Ask        // get new data now
	Quit
)

// Key is a key that the screen knows.
type Key string

// The keys.
const (
	KeyUp     Key = "up"
	KeyDown   Key = "down"
	KeyPgUp   Key = "pgup"
	KeyPgDn   Key = "pgdn"
	KeyEnter  Key = "enter"
	KeyEsc    Key = "esc"
	KeyLeft   Key = "left"
	KeyRight  Key = "right"
	KeyTab    Key = "tab"
	KeyBack   Key = "back" // Shift and Tab
	KeyFaster Key = "+"
	KeySlower Key = "-"
	KeyHelp   Key = "?"
	KeyQuit   Key = "q"
	KeyCtrlC  Key = "ctrl-c"
)

// Tone is one of the colours of the design.
type Tone uint8

// The tones, with their colours where the terminal can show them.
const (
	Text     Tone = iota // E6ECF1, on 1A2530
	Rule                 // 435566: lines beside a title
	Dim                  // A9B7C3
	Held                 // 6CB6F0; also keys and the mark of the selected row
	Outside              // 8896A3
	Reserve              // 5C6E7E
	Warn                 // F5B25E
	Bad                  // FFA08F
	Selected             // 2F4458: only behind text
	Chart                // 6A7B8A: other load in a chart that also shows what jobs hold
	Plot                 // 22303C: only behind such a chart
)

// Span is a piece of a row.
type Span struct {
	Text string
	Tone Tone
	Bold bool
	Back bool // on the ground of a selected row
	// Under is the ground in a chart with two colours: Plot, or Held where the other load ends inside a cell and the rest of it is held. Text: none.
	Under Tone
}

// Screen is the picture: rows of spans.
type Screen [][]Span

// Colours is how many of them the terminal shows.
type Colours uint8

// The numbers of colours.
const (
	None Colours = iota
	Sixteen
	Many // 256
	True
)
