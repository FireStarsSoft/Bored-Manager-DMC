package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// talk is a conversation with the person at the keyboard. It is on stderr; stdout gets only what is to be pasted somewhere.
type talk struct {
	streams
	r *bufio.Reader
}

func newTalk(s streams) *talk { return &talk{s, bufio.NewReader(s.in)} }

var errNobody = errors.New("nobody answers here: type this in a terminal")

// tell prints a line. Part of it can come from another computer.
func (t *talk) tell(format string, args ...any) {
	fmt.Fprintln(t.errs, view.Clean(fmt.Sprintf(format, args...), 2000))
}

func (t *talk) blank() { fmt.Fprintln(t.errs) }

// step prints a line of the list of what works, in the form that dmc-agent has too.
func (t *talk) step(state, name, format string, args ...any) {
	t.tell("  %-5s %-14s %s", state, name, fmt.Sprintf(format, args...))
}

// ask waits for one line. ctx ends the waiting, and then the program ends: the reader is left where it is.
func (t *talk) ask(ctx context.Context, format string, args ...any) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	fmt.Fprint(t.errs, view.Clean(fmt.Sprintf(format, args...), 2000)+" ")
	type line struct {
		text string
		err  error
	}
	got := make(chan line, 1)
	go func() {
		text, err := t.r.ReadString('\n')
		got <- line{text, err}
	}()
	select {
	case <-ctx.Done():
		t.blank()
		return "", ctx.Err()
	case l := <-got:
		if l.err != nil && (l.text == "" || !errors.Is(l.err, io.EOF)) {
			t.blank()
			return "", errNobody
		}
		return strings.TrimSpace(l.text), nil
	}
}

// yes is false for everything but a clear yes.
func (t *talk) yes(ctx context.Context, format string, args ...any) (bool, error) {
	text, err := t.ask(ctx, format+" [y/N]", args...)
	return strings.EqualFold(text, "y") || strings.EqualFold(text, "yes"), err
}
