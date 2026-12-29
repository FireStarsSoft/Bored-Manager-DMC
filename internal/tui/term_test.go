package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

const helper = "DMC_TUI_TEST"

// TestMain also is the program that the tests start in a terminal of their own: it shows the screen and says how it left the terminal.
func TestMain(m *testing.M) {
	mode := os.Getenv(helper)
	if mode == "" {
		os.Exit(m.Run())
	}
	before := modes()
	func() {
		defer func() {
			if p := recover(); p != nil {
				fmt.Printf("PANIC %.20v\r\n", p)
			}
		}()
		err := Run(context.Background(), &helperSource{broken: mode == "panic"}, os.Stdin, os.Stdout, 0)
		fmt.Printf("RUN %v\r\n", err)
	}()
	fmt.Printf("SAME %v\r\nEND\r\n", modes() == before)
	os.Exit(0)
}

// helperSource answers once. When it is broken, the second question is its end.
type helperSource struct{ broken, asked bool }

func (s *helperSource) Overview(context.Context) (*view.Answer, error) {
	if s.broken && s.asked {
		panic("broken source")
	}
	s.asked = true
	return &view.Answer{Made: time.Now(), Running: []view.Job{{ID: "j1", Name: "one"}, {ID: "j2", Name: "two"}}}, nil
}
func (s *helperSource) Job(context.Context, string) (*view.Answer, error) {
	return &view.Answer{Job: &view.Job{ID: "j2", Name: "two", Description: "THE SECOND"}}, nil
}
func (*helperSource) Curves(context.Context, string, int64) (*view.Answer, error) {
	return nil, errors.New("this source has no curves")
}

func (s *helperSource) Next() time.Time { return time.Time{} }

// child is that program in its terminal.
type child interface {
	send(keys string)
	output() string // all so far
	resize(width, height int)
	terminate() bool // false: this system has no such signal for another program
}

func until(t *testing.T, c child, what string) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if strings.Contains(c.output(), what) {
			return
		}
	}
	t.Fatalf("no %q in %q", what, c.output())
}

func TestRealTerminal(t *testing.T) {
	for _, mode := range []string{"q", "ctrl-c", "panic", "SIGTERM"} {
		t.Run(mode, func(t *testing.T) {
			c := begin(t, mode)
			until(t, c, "No job waits.")
			want := "RUN <nil>"
			switch mode {
			case "q":
				c.send("\x1b[B") // an arrow
				c.send("\r")
				until(t, c, "THE SECOND")
				c.send("\x1b")
				time.Sleep(4 * escapeTime)
				c.resize(70, 25)
				until(t, c, "70 x 25")
				c.send("q")
			case "ctrl-c":
				c.send("\x03")
			case "panic":
				want = "PANIC broken source"
				c.send("+") // sooner
			case "SIGTERM":
				if !c.terminate() {
					t.Skip("not on this system")
				}
			}
			until(t, c, "END")
			out := c.output()
			for _, w := range []string{want, "SAME true", "\x1b[?1049l"} {
				if !strings.Contains(out, w) {
					t.Errorf("no %q in %q", w, out[max(0, len(out)-300):])
				}
			}
		})
	}
}

func TestNoTerminal(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if err := Run(t.Context(), &helperSource{}, r, w, 0); err == nil || !strings.Contains(err.Error(), "needs a terminal") || !strings.HasSuffix(err.Error(), "; dmc queue and dmc machines write what is there now as text") {
		t.Errorf("%v", err)
	}
}
