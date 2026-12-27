package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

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
