package far

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// longest is a number of tries after which the wait between them does not grow any more.
const longest = 100

// mostNo is how many answers to calls may wait until the door takes them. It has no more calls open to one machine.
const mostNo = 8

// errTaken ends the connection of an agent whose place another one with the same key has taken.
var errTaken = errors.New("another agent with the key of this computer has taken the place at the door")

// Stand keeps the connection on which the door can call this agent, and makes it again whenever it ends, until ctx does. When another
// agent has taken its place, it lets that one be: from then on it comes in only when the place is free. Otherwise two computers with a
// copy of one key would push each other out for ever. say hears why it is not there, once for each reason.
//
// What the door calls it for goes to k. Those connections live on when this one ends, but not longer than ctx: Stand returns when none is left.
func (w Way) Stand(ctx context.Context, k *Carrier, say func(string)) {
	defer k.all.Wait()
	yield, said := false, ""
	for n := 0; ; n++ {
		c, err := w.enter(ctx, wire.DoorAsk{Want: wire.WantStand, Yield: yield})
		if err == nil {
			said = ""
			began := time.Now()
			err = w.wait(ctx, c, k)
			c.Close()
			if link.Settled(time.Since(began)) {
				n = 0
			}
			if errors.Is(err, errTaken) {
				yield, n = true, longest
			}
		}
		if ctx.Err() != nil {
			return
		}
		if err.Error() != said {
			said = err.Error()
			say("the door cannot call this agent: " + said)
		}
		select {
		case <-time.After(link.Wait(n)):
		case <-ctx.Done():
			return
		}
	}
}

// wait hears what the door says, until one side has gone.
func (w Way) wait(ctx context.Context, c *conn, k *Carrier) error {
	defer context.AfterFunc(ctx, func() { c.NetConn().Close() })()
	g := newGate(ctx, w, k, c.NetConn().LocalAddr())
	defer g.close() // nobody can ask any more, and this computer may be in another network by now
	answers, gone, silent := make(chan wire.DoorLine, mostNo), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(silent)
		w.speak(c, answers, gone)
	}()
	defer func() {
		close(gone)
		c.NetConn().Close() // it may wait in a Write
		<-silent
	}()
	for {
		c.SetReadDeadline(time.Now().Add(w.Times.Silent))
		text, err := c.r.ReadSlice('\n')
		switch {
		case errors.Is(err, os.ErrDeadlineExceeded):
			return fmt.Errorf("nothing has come from it for %s", view.Lasts(w.Times.Silent))
		case errors.Is(err, io.EOF):
			return errors.New("the door has ended the connection")
		case err != nil: // also when the line is too long
			return fmt.Errorf("the connection was cut: %w", bare(err))
		}
		var line wire.DoorLine
		if json.Unmarshal(text, &line) != nil {
			continue
		}
		switch {
		case line.No != "" && line.Token == "":
			return errTaken
		case line.Do != "":
			no := func(why string) {
				select {
				case answers <- wire.DoorLine{No: why, Token: line.Token}:
				default: // it calls and does not take the answers
				}
			}
			switch {
			case line.Do == wire.DoCarry:
				k.take(ctx, w, line.Token, no)
			case line.Do == wire.DoSpeed && k.Meter != nil:
				k.Meter.take(ctx, w, line, &k.all, no)
			case line.Do == wire.DoDirect && k.Direct != nil:
				at, why := g.open(line.From)
				if why != "" {
					no(why)
					continue
				}
				select {
				case answers <- wire.DoorLine{At: at.String(), Token: line.Token}:
				default:
				}
			default:
				no(declines(line.Do))
			}
		}
	}
}

// declines is why this agent does not come. The owner reads it behind the name of the machine.
func declines(do string) string { return fmt.Sprintf(wire.NoIdea+"does not know what %.20q is", do) }

// speak sends the answers, and a ping now and then.
func (w Way) speak(c *conn, answers <-chan wire.DoorLine, gone <-chan struct{}) {
	tick := time.NewTicker(w.Times.Ping)
	defer tick.Stop()
	for {
		line := wire.DoorLine{Ping: 1}
		select {
		case <-gone:
			return
		case line = <-answers:
		case <-tick.C:
		}
		b, err := json.Marshal(line)
		if err != nil {
			continue
		}
		c.SetWriteDeadline(time.Now().Add(w.Times.Stuck))
		if _, err := c.Write(append(b, '\n')); err != nil {
			c.NetConn().Close()
			return
		}
		c.SetWriteDeadline(time.Time{}) // TLS also writes on its own, when it reads
	}
}
