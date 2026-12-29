package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/tui"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

func TestTheScreenGetsItsPace(t *testing.T) {
	with(t, says(wire.Answer{}))
	old := show
	t.Cleanup(func() { show = old })
	got := time.Duration(-1)
	show = func(_ context.Context, _ tui.Source, _, _ *os.File, refresh time.Duration) error {
		got = refresh
		return nil
	}
	for args, want := range map[string]time.Duration{"screen": 0, "screen --refresh 250": 250 * time.Millisecond, "screen --refresh 3600000": time.Hour} {
		// Any two files will do: only tui.Run looks whether they are a terminal.
		if code := Main(strings.Fields(args), os.Stdin, os.Stdout, os.Stderr); code != codeOK || got != want {
			t.Errorf("dmc %s: code %d, every %s, want %s", args, code, got, want)
		}
	}
}

// The screen has to know when no try will follow, and why.
func TestTheScreenHearsOfTheEnd(t *testing.T) {
	for _, c := range []struct {
		err   error
		final bool
	}{{fmt.Errorf("%w: update it", link.ErrBye), true}, {link.ErrAway, false}} {
		l := with(t, func(string, []byte) (wire.Answer, error) { return wire.Answer{}, c.err })
		_, err := source{l}.Overview(context.Background())
		var f interface{ Final() bool }
		if got := errors.As(err, &f) && f.Final(); got != c.final || !strings.Contains(err.Error(), c.err.Error()) {
			t.Errorf("%v: final %v, want %v; it says %v", c.err, got, c.final, err)
		}
	}
}

// A controller from before the charts answers the question for them with code 2. Only then the screen may give them up: whatever else goes wrong
// can go well the next time.
func TestTheScreenHearsThatThereAreNoCurves(t *testing.T) {
	refused := func(code int, reason string) func(string, []byte) (wire.Answer, error) {
		return says(wire.Answer{Code: code, Reason: reason})
	}
	for _, c := range []struct {
		answer  func(string, []byte) (wire.Answer, error)
		unknown bool
		say     string
	}{
		{refused(2, `there is nothing to read with the name "curves"`), true, "nothing to read"},
		{refused(4, `there is no machine "m9"`), false, "m9"},
		{refused(69, "cannot read the history: no disk"), false, "no disk"},
		{func(string, []byte) (wire.Answer, error) { return wire.Answer{}, link.ErrAway }, false, link.ErrAway.Error()},
		{says(wire.Answer{View: []byte(`{"format":99}`)}), false, "too old"},
	} {
		l := with(t, c.answer)
		_, err := source{l}.Curves(context.Background(), "linux-1", 3600)
		var u interface{ Unknown() bool }
		if got := errors.As(err, &u) && u.Unknown(); err == nil || got != c.unknown || !strings.Contains(err.Error(), c.say) {
			t.Errorf("%v: unknown %v, want %v and %q", err, got, c.unknown, c.say)
		}
		if want := `read {"what":"curves","machine":"linux-1","span_s":3600}`; len(l.asked) != 1 || l.asked[0] != want {
			t.Errorf("it asked %q, want %s", l.asked, want)
		}
	}
	// Of any other question the same code says something else.
	_, err := source{with(t, refused(2, "say which job"))}.Job(context.Background(), "")
	if u := interface{ Unknown() bool }(nil); err == nil || errors.As(err, &u) {
		t.Errorf("a wrong question for a job: %v", err)
	}
	raw, _ := example(t, "curves-main.json")
	a, err := source{with(t, says(wire.Answer{View: raw}))}.Curves(context.Background(), "", 3600)
	if err != nil || len(a.Curves) != 4 {
		t.Errorf("%v, %+v", err, a)
	}
}
