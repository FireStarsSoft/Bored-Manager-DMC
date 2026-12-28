package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/tui"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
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
