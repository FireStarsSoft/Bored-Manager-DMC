package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/tui"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// show is tui.Run, or what a test puts in its place.
var show = tui.Run

// screen is dmc screen, and the program under the name devmachinescontroller.
func screen(c command, args []string, s streams) int {
	f, refresh := newFlags(c.name), time.Duration(0)
	f.Func("refresh", "get new numbers every so many `milliseconds`; without it as often as the agents report, see refresh_ms in machines.toml", func(text string) error {
		ms, err := strconv.Atoi(text)
		if refresh = time.Duration(ms) * time.Millisecond; err != nil || refresh < tui.Fastest || ms > 60*60*1000 {
			return errors.New("write whole milliseconds, from 100 to 3600000")
		}
		return nil
	})
	if _, code, ok := c.parse(f, args, s); !ok {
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
	if err := show(context.Background(), source{d.link()}, in, out, refresh); err != nil {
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
