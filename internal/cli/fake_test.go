package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// fake is a link whose controller is a function. It keeps what it was asked, as "kind body". Like the real one it can be asked by several at once.
type fake struct {
	mu     sync.Mutex // guards asked and open while a command is at work
	answer func(kind string, body []byte) (wire.Answer, error)
	asked  []string
	state  link.State
	opened int
	open   bool
	who    string
	lines  chan wire.Line // what the controller says on its own; nil: nothing
}

func (l *fake) Ask(ctx context.Context, kind string, body any) (wire.Answer, error) {
	if ctx.Err() != nil { // like the real one
		return wire.Answer{}, link.ErrAway
	}
	b, _ := json.Marshal(body)
	l.mu.Lock()
	l.asked = append(l.asked, kind+" "+string(b))
	l.mu.Unlock()
	a, err := l.answer(kind, b)
	if err == errSilent {
		<-ctx.Done()
		return a, link.ErrAway
	}
	return a, err
}

var errSilent = errors.New("no answer until the question is given up")

func (l *fake) Up() <-chan wire.Welcome { return nil }
func (l *fake) Lines() <-chan wire.Line { return l.lines }
func (l *fake) State() link.State       { return l.state }
func (l *fake) Close() error            { l.opens(false); return nil }

func (l *fake) isOpen() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.open
}

// opens says that a connection is open, or that none is, and returns what it was before.
func (l *fake) opens(yes bool) (was bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	was, l.open = l.open, yes
	return was
}

// with lets every command of this test ask l, from the machine win-1.
func with(t *testing.T, answer func(kind string, body []byte) (wire.Answer, error)) *fake {
	l := &fake{answer: answer, state: link.State{Up: true}}
	old := newDesk
	newDesk = func() (*desk, error) {
		return &desk{conf: &conf.Client{Machine: "win-1"}, within: time.Minute, connect: func(d *desk) link.Link {
			l.opened++
			l.opens(true)
			l.who = d.who
			return l
		}}, nil
	}
	t.Cleanup(func() { newDesk = old })
	return l
}

// says is a controller that gives the same answer to everything.
func says(a wire.Answer) func(string, []byte) (wire.Answer, error) {
	return func(string, []byte) (wire.Answer, error) { return a, nil }
}

func example(t *testing.T, name string) (json.RawMessage, *view.Answer) {
	t.Helper()
	raw, err := os.ReadFile("../view/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var a view.Answer
	if err := json.Unmarshal(raw, &a); err != nil {
		t.Fatal(err)
	}
	return raw, &a
}

func pack(a *view.Answer) wire.Answer {
	raw, err := json.Marshal(a)
	if err != nil {
		panic(fmt.Sprint("an answer of a test: ", err))
	}
	return wire.Answer{View: raw}
}
