package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// The words for the result of a runner, and of a step. A step has no testNot, and a runner no testSkipped.
const (
	testOK      = "ok"
	testFailed  = "failed"
	testBusy    = "busy"       // no seat in time
	testNot     = "not_tested" // it takes no job now, or a step that it needs was left out
	testSkipped = "skipped"    // a step that could not be done
	testNowhere = "not_here"   // a step that this sort of machine does not have. It changes nothing
)

// testFormat is the number of the form of dmc test --json, as view.Version is of the read commands.
const testFormat = 1

// Tested is what came of one runner.
type Tested struct {
	Machine string     `json:"machine"`
	Runner  string     `json:"runner"` // empty: the machine has none, or there is no such machine
	Result  string     `json:"result"`
	Why     string     `json:"why,omitempty"`
	Job     string     `json:"job,omitempty"` // the last one
	Seconds float64    `json:"seconds"`
	Steps   []TestStep `json:"steps"`
}

// TestStep is one step of it, in the order in which they were done.
type TestStep struct {
	Name    string  `json:"name"` // controller, seat, way, command, back; and then with --full seat, data, load, cut, stop, container, clean, back
	Result  string  `json:"result"`
	Seconds float64 `json:"seconds"`
	Why     string  `json:"why,omitempty"`
	More    string  `json:"more,omitempty"` // what was seen, what to do now, and which faster way there did not work
}

func tenth(d time.Duration) float64 { return math.Round(d.Seconds()*10) / 10 }

// mostWhy is how much of a reason stands in the table. All of it is below the row then.
const mostWhy = 46

func printTests(w io.Writer, list []*trial, full, raw bool, width int) error {
	if raw {
		all := struct {
			Format int      `json:"format"`
			Test   string   `json:"test"`
			Tests  []Tested `json:"runners"`
		}{testFormat, map[bool]string{false: "quick", true: "full"}[full], []Tested{}}
		for _, t := range list {
			one := t.Tested
			if one.Steps == nil {
				one.Steps = []TestStep{}
			}
			all.Tests = append(all.Tests, one)
		}
		b, err := json.Marshal(all)
		if err == nil {
			_, err = fmt.Fprintf(w, "%s\n", view.Escape(b))
		}
		return err
	}
	var rows table
	var below []string
	count := map[string]int{}
	for _, t := range list {
		count[t.Result]++
		what := t.Why
		var nowhere []string
		if t.Result == testOK {
			var names []string
			for _, s := range t.Steps {
				switch {
				case s.Result == testNowhere:
					nowhere = append(nowhere, s.Name)
				case s.Name != "controller" && !slices.Contains(names, s.Name):
					names = append(names, s.Name)
				}
			}
			what = strings.Join(names, ", ")
		}
		what = view.Clean(what, 1000)
		short := view.Cut(what, mostWhy)
		word := map[string]string{testFailed: "FAILED", testNot: "not tested"}[t.Result]
		if word == "" {
			word = t.Result
		}
		more := ""
		if len(nowhere) > 0 {
			more = "Not on this machine: " + strings.Join(nowhere, ", ")
		}
		if t.Result != testOK {
			for _, s := range t.Steps {
				if s.Result != testOK && s.Result != testNowhere {
					more = s.More
					break
				}
			}
		}
		for _, s := range t.Steps {
			if s.Result == testOK {
				more = sentences(more, s.More)
			}
		}
		if t.speed != "" { // the table has no step controller
			more = sentences(more, "Line to the controller: "+t.speed)
		}
		if short != what {
			if t.Result == testOK {
				short = "all its steps"
			}
			more = strings.TrimSpace(strings.TrimSuffix(what, ".") + ". " + more)
		}
		below = append(below, view.Clean(more, 1000))
		rows = append(rows, []string{t.Machine, t.Runner, word, short, fmt.Sprintf("%.0f s", t.Seconds), t.Job})
	}
	var b strings.Builder
	lines := strings.Split(rows.fit(width), "\n") // the last cell is one short word, so each row is one line
	for i := range rows {
		b.WriteString(lines[i] + "\n")
		if below[i] != "" {
			most := 100
			if width > 0 {
				most = max(width-4, leastLast)
			}
			for _, line := range wrap(below[i], most) {
				b.WriteString("    " + line + "\n")
			}
		}
	}
	var sum []string
	for _, c := range [][2]string{{testOK, "ok"}, {testFailed, "failed"}, {testBusy, "busy"}, {testNot, "not tested"}} {
		if n := count[c[0]]; n > 0 {
			sum = append(sum, fmt.Sprintf("%d %s", n, c[1]))
		}
	}
	if sum == nil {
		sum = []string{"no runner can be reached from here"}
	}
	_, err := io.WriteString(w, b.String()+strings.Join(sum, ", ")+"\n")
	return err
}
