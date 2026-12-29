package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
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

// yes is false for everything but a clear yes. What is no answer at all, such as the number of a menu, is asked again.
func (t *talk) yes(ctx context.Context, format string, args ...any) (bool, error) {
	for {
		text, err := t.ask(ctx, format+" [y/N]", args...)
		if err != nil {
			return false, err
		}
		switch strings.ToLower(text) {
		case "y", "yes":
			return true, nil
		case "n", "no", "":
			return false, nil
		}
		t.tell("Type y or n.")
	}
}

// option is one line of a menu. word is another way to choose it; empty: there is only its number.
type option struct{ word, text string }

// menu is a question with numbers for its answers.
type menu struct {
	ask     string // empty: what stands above it asks already
	options []option
	usual   int      // the number that Enter takes; 0: none
	under   []string // lines below the options
	// other gets an answer that is no number and no word of an option. It returns what is wrong with it; empty: it is taken. nil: only options are.
	other func(text string) (wrong string)
}

// choose returns the number of an option, from 1; 0: other has taken the answer.
func (t *talk) choose(ctx context.Context, m menu) (int, error) {
	if m.ask != "" {
		t.tell("%s", m.ask)
	}
	for i, o := range m.options {
		t.tell("  %d  %s", i+1, o.text)
	}
	for _, line := range m.under {
		t.tell("%s", line)
	}
	question := "Your choice:"
	if m.usual > 0 {
		question = fmt.Sprintf("Your choice [%d]:", m.usual)
	}
	for {
		text, err := t.ask(ctx, "%s", question)
		if err != nil {
			return 0, err
		}
		if text == "" {
			if m.usual > 0 {
				return m.usual, nil
			}
			continue
		}
		wrong := fmt.Sprintf("Type a number from 1 to %d.", len(m.options))
		if digits(text) {
			if n, err := strconv.Atoi(text); err == nil && n >= 1 && n <= len(m.options) {
				return n, nil
			}
		} else {
			for i, o := range m.options {
				if o.word != "" && strings.EqualFold(text, o.word) {
					return i + 1, nil
				}
			}
			if m.other != nil {
				if wrong = m.other(text); wrong == "" {
					return 0, nil
				}
			}
		}
		t.tell("%s", wrong)
	}
}

// digits tells whether a text is meant as a number.
func digits(text string) bool {
	return text != "" && strings.Trim(text, "0123456789") == ""
}
