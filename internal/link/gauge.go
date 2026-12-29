package link

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/speed"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// How a line is measured is in package speed, and what is said about it in wire/gauge.go. Here are the two sides around that: the agent
// with a second connection, and whoever is the end of it at the controller.

// Why there was nothing to measure, as short as those of package speed.
var (
	ErrNoSecond = errors.New("no second connection")
	ErrNoKey    = errors.New("the controller said no")
)

// Gauge measures the line of an agent over a second connection, with a key from the controller. d is what makes the first one too. used is
// what went both ways. An error is one of the fixed ones here and in package speed.
func Gauge(ctx context.Context, d Dialer, key string) (b speed.Both, used int64, err error) {
	ctx, stop := context.WithTimeout(ctx, speed.GaugeTime)
	defer stop()
	conn, err := d(ctx)
	if err != nil {
		return b, 0, ErrNoSecond
	}
	cut := sync.OnceFunc(func() {
		if p, ok := conn.(*process); ok {
			p.cmd.Process.Kill() // an ssh would first send what it still has
		}
		conn.Close()
	})
	defer conn.Close()
	early := context.AfterFunc(ctx, cut)
	if err := use(conn, key); err != nil {
		switch {
		case early():
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			err = speed.ErrSlow
		default:
			err = speed.ErrCut
		}
		return b, 0, err
	}
	early()
	return speed.Gauge(ctx, conn, cut, speed.GaugeBytes)
}

// use says the key. After a yes the other side waits for the first bytes, so none of them is lost in the reader.
func use(conn io.ReadWriter, key string) error {
	if err := wire.Write(conn, wire.KindGauge, 0, wire.Gauge{Key: key}); err != nil {
		return ErrNoSecond
	}
	l, err := wire.NewReader(conn, wire.MostAnswer).Next()
	if err != nil {
		return ErrNoSecond
	}
	var a wire.Answer
	if l.Kind != wire.KindAnswer || json.Unmarshal(l.Body, &a) != nil || a.Code != 0 {
		return ErrNoKey
	}
	return nil
}

// Gauged is the other end, on the computer of the controller. inside is a connection to that one, with its Gate; ready passes its answer on to
// the agent; cut closes the connection of the agent, when that can be done. The controller can stop it at any time, and counts the place as
// taken until it hears the last line here or inside is closed, which the caller does.
//
// a is what the controller has answered, without a reason when it gave no answer. ready can still be at work when this returns, in a Write that
// nothing ends, so the caller goes by a and not by what ready has noted.
func Gauged(ctx context.Context, inside net.Conn, key string, agent io.ReadWriter, ready func(wire.Answer) error, cut func()) (a wire.Answer, err error) {
	none := wire.Answer{Code: codeNoAnswer}
	inside.SetDeadline(time.Now().Add(speed.GaugeTime))
	if err := wire.Write(inside, wire.KindGauge, 0, wire.Gauge{Key: key}); err != nil {
		return none, err
	}
	lines := wire.NewReader(inside, wire.MostAnswer)
	l, err := lines.Next()
	if err != nil {
		return none, err
	}
	if l.Kind != wire.KindAnswer || json.Unmarshal(l.Body, &a) != nil {
		a = none
	}
	inside.SetDeadline(time.Time{})
	if a.Code != 0 {
		return a, ready(a)
	}
	ctx, stop := context.WithTimeout(ctx, speed.GaugeTime)
	defer stop()
	go func() {
		defer stop()
		for {
			if l, err := lines.Next(); err != nil || l.Kind == wire.KindGaugeStop {
				return
			}
		}
	}()
	told := make(chan error, 1)
	go func() { told <- ready(a) }()
	select {
	case err = <-told:
	case <-ctx.Done(): // it does not even take the answer
		cut()
		err = speed.ErrSlow
	}
	if err == nil {
		_, _, err = speed.Gauged(ctx, agent, cut, speed.GaugeBytes)
	}
	var g wire.Gauged // only whether it went well: the agent says the numbers
	if err != nil {
		g.Why = err.Error()
	}
	inside.SetWriteDeadline(time.Now().Add(time.Second))
	return a, wire.Write(inside, wire.KindGauged, 0, g)
}

// codeNoAnswer: the controller has said something else.
const codeNoAnswer = 69
