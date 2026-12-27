package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/tui"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// screen is dmc screen, and the program under the name devmachinescontroller.
func screen(c command, args []string, s streams) int {
	if _, code, ok := c.parse(newFlags(c.name), args, s); !ok {
		return code
	}
	in, isFile := s.in.(*os.File)
	out, isToo := s.out.(*os.File)
	if !isFile || !isToo {
		s.say("the screen needs a terminal; dmc queue writes the same as text")
		return codeWrong
	}
	d, err := newDesk()
	if err != nil {
		return s.fail(err)
	}
	defer d.close()
	if err := tui.Run(context.Background(), source{d.link()}, in, out); err != nil {
		s.say("%v", err)
		return codeWrong
	}
	return codeOK
}

// source is what the screen shows, over one connection. It has no state of its own, so two goroutines can use it.
type source struct{ l link.Link }

// lookWithin is how long the screen waits for an answer before it says that there is none.
const lookWithin = 5 * time.Second

func (s source) Overview(ctx context.Context) (*view.Answer, error) {
	return s.look(ctx, wire.Read{What: "queue"})
}

func (s source) Job(ctx context.Context, id string) (*view.Answer, error) {
	return s.look(ctx, wire.Read{What: "job", ID: id})
}

func (s source) Next() time.Time { return s.l.State().Next }

// final tells the screen that the link does not connect again, see tui.Source.
type final struct{ error }

func (final) Final() bool { return true }

func (s source) look(ctx context.Context, q wire.Read) (*view.Answer, error) {
	ctx, stop := context.WithTimeout(ctx, lookWithin)
	defer stop()
	a, err := s.l.Ask(ctx, wire.KindRead, q)
	switch {
	case errors.Is(err, link.ErrBye):
		return nil, final{err}
	case err != nil:
		return nil, away(err, s.l.State())
	case a.Code != codeOK:
		return nil, errors.New(a.Reason)
	}
	return decode(json.RawMessage(a.View))
}
