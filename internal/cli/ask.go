package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/host"
	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

const (
	// A command that only asks gives up after this. It is enough for a slow ssh, and for a controller that is just starting again.
	connectWithin = 15 * time.Second
	answerWithin  = time.Minute // the link itself cuts earlier; this is for one that is cut again and again
)

// desk is where a command asks the controller. It connects with the first question.
type desk struct {
	conf    *conf.Client
	who     string // only a command that waits or works has a name
	connect func(*desk) link.Link
	within  time.Duration   // for a connection
	l       link.Link       // nil: not connected
	stopped context.Context // ends every question; nil: nothing does
	cut     bool            // the last question was sent more than once: the first one may have arrived
}

// newDesk reads the configuration. Tests put another one in its place.
var newDesk = func() (*desk, error) {
	c, err := conf.LoadClient()
	if err != nil {
		return nil, err
	}
	return &desk{conf: c, within: connectWithin, connect: func(d *desk) link.Link {
		h := wire.Hello{Proto: wire.Proto, Version: host.Version, Machine: c.Machine, Who: d.who}
		return link.Start(context.Background(), link.To(c.Command), h)
	}}, nil
}

func (d *desk) link() link.Link {
	if d.l == nil {
		d.l = d.connect(d)
	}
	return d.l
}

// close ends the connection. The next question makes a new one.
func (d *desk) close() {
	if d.l != nil {
		d.l.Close()
		d.l = nil
	}
}

// ask puts one question. Any other answer than code 0 is a *failure, and so is none at all. What was cut is sent again: every
// request can come twice without harm.
func (d *desk) ask(kind string, body any) (wire.Answer, error) {
	l := d.link()
	base := d.stopped
	if base == nil {
		base = context.Background()
	}
	ctx, stop := context.WithTimeout(base, answerWithin)
	defer stop()
	defer time.AfterFunc(d.within, func() {
		if !l.State().Up {
			stop()
		}
	}).Stop()
	d.cut = false
	for {
		a, err := l.Ask(ctx, kind, body)
		switch {
		case errors.Is(err, link.ErrCut) && ctx.Err() == nil:
			d.cut = true
			continue
		case errors.Is(err, link.ErrLong):
			return a, &failure{codeWrong, fmt.Errorf("%w; ask for less", err)}
		case err != nil:
			if d.cut && errors.Is(err, link.ErrAway) {
				err = link.ErrCut // that one says more: it may have arrived
			}
			return a, away(err, l.State())
		case a.Code != codeOK:
			return a, &failure{a.Code, errors.New(a.Reason)}
		}
		return a, nil
	}
}

// read asks for a view.Answer and returns it as it came.
func (d *desk) read(q wire.Read) (json.RawMessage, error) {
	a, err := d.ask(wire.KindRead, q)
	return a.View, err
}

// look asks for a view.Answer and reads it.
func (d *desk) look(q wire.Read) (*view.Answer, error) {
	raw, err := d.read(q)
	if err != nil {
		return nil, err
	}
	return decode(raw)
}

func decode(raw json.RawMessage) (*view.Answer, error) {
	var a view.Answer
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &failure{codeAway, fmt.Errorf("the answer of the controller cannot be read: %w", err)}
	}
	if a.Format > view.Version { // something in it has another meaning now
		return nil, &failure{codeAway, fmt.Errorf("this dmc (%s) is too old to show the answer of the controller (%s): update it, or use --json", host.Version, a.Controller.Version)}
	}
	return &a, nil
}

// away says why there is no answer, with the exit code for it.
func away(err error, state link.State) *failure {
	f := &failure{codeAway, err}
	if state.Err != nil && !errors.Is(err, state.Err) && !errors.Is(state.Err, link.ErrBye) {
		f.err = fmt.Errorf("%w: %w", err, state.Err)
	}
	switch state.Exit {
	case 127, 255: // of ssh: no dmc over there, or no way to it
		f.code = state.Exit
	}
	return f
}
