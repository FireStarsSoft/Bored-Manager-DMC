package cli

import (
	"strings"
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// Every text about a job to which nobody is connected says it, with when it ends: somebody may still want to save it.
func TestAJobWithoutItsCaller(t *testing.T) {
	_, a := example(t, "screen-held.json")
	_, one := example(t, "screen-heldjob.json")
	mine := *a
	mine.Ended = []view.Job{}
	for name, text := range map[string]string{"queue": overview(a, 0), "mine": mineText(&mine, 0)} {
		for _, want := range []string{
			" suspended since 09:31, ends 09:31 tomorrow, nobody is connected to it\n",
			" cut off at 09:50, suspends 10:20\n",
			" cut off at 09:55, runs on\n",
			" 1 h 20\n",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("dmc %s: no %q in\n%s", name, want, text)
			}
		}
	}
	for _, width := range []int{80, 120} {
		if text := strings.Join(strings.Fields(overview(a, width)), " "); !strings.Contains(text, "tomorrow") || !strings.Contains(text, "suspends") {
			t.Errorf("width %d:\n%s", width, overview(a, width))
		}
	}
	for _, want := range []string{"Suspended on linux-1", "Suspended since 09:31: nobody has been connected to it since 09:01.", "dmc attach j151", "Otherwise it ends at 09:31 tomorrow."} {
		if text := jobText(one, 0); !strings.Contains(text, want) {
			t.Errorf("dmc job: no %q in\n%s", want, text)
		}
	}
	a.Running[1].Phase = view.PhaseClosing
	for _, want := range []string{" closing, suspended since 09:31, ends 09:31 tomorrow, nobody is connected to it\n"} {
		if text := overview(a, 0); a.Running[1].Suspended.IsZero() || !strings.Contains(text, want) {
			t.Errorf("closing: no %q in\n%s", want, text)
		}
	}
	a.Running[1].Overheated = true
	if text := overview(a, 0); !strings.Contains(text, "too hot: stop it") {
		t.Errorf("too hot:\n%s", text)
	}
}
