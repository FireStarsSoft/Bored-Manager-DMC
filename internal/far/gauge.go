package far

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/speed"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// Why an agent of the door has not measured its line, as short as those of package speed.
var (
	ErrNoGauge  = errors.New("speed_gb_per_day is 0")
	ErrNoMore   = errors.New("the day's amount is used")
	ErrNoCount  = errors.New("no count of the day")
	errJustNow  = errors.New("measured just now")
	errOldDoor  = errors.New("the door is too old")
	errDoorNo   = errors.New("the door said no")
	errNoSecond = errors.New("no second connection")
)

// Ready says why the configuration of this computer allows no measurement; empty: it does.
func (m *Meter) Ready() string {
	if m.perDay() == 0 {
		return ErrNoGauge.Error()
	}
	return ""
}

// Gauge measures the line of this computer to the door over a second connection, with a key from the controller: bits in a second to it and
// back. That counts for the same day as the measurements of the door. An error is one of the fixed ones here and in package speed.
func (m *Meter) Gauge(ctx context.Context, w Way, key string) (to, back int64, err error) {
	select {
	case m.place <- struct{}{}:
	default:
		return 0, 0, errJustNow
	}
	defer func() { <-m.place }()
	done, err := m.reserve()
	if err != nil {
		return 0, 0, err
	}
	used := int64(0)
	defer func() { done(used) }()

	ctx, stop := context.WithTimeout(ctx, speed.GaugeTime)
	defer stop()
	d, err := w.enter(ctx, wire.DoorAsk{Want: wire.WantGauge, Key: key})
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		err = speed.ErrSlow
	case err != nil:
		err = gaugeWhy(err)
	}
	if err != nil {
		if d != nil {
			d.NetConn().Close()
		}
		return 0, 0, err
	}
	cut := sync.OnceFunc(func() { d.NetConn().Close() }) // without the last words of TLS: they would wait for what is still on its way
	defer cut()
	b, used, err := speed.Gauge(ctx, d, cut, speed.GaugeBytes)
	return b.To.Rate().Bits, b.Back.Rate().Bits, err
}

// reserve sets apart what a gauge may need today, or says why that cannot be. done has to hear how much it was.
func (m *Meter) reserve() (done func(used int64), err error) {
	perDay := m.perDay()
	if perDay == 0 {
		return nil, ErrNoGauge
	}
	const all = 2 * speed.GaugeBytes
	room, done, err := m.day.Reserve(perDay, all, 1)
	switch {
	case err != nil:
		return nil, ErrNoCount
	case room == 0:
		return nil, ErrNoMore
	case room < all: // a measurement with less would say nothing about a fast line
		done(0)
		return nil, ErrNoMore
	}
	return done, nil
}

// Set lets do measure, and counts what it has used for the day. When nothing may be measured, do only hears why.
func (m *Meter) Set(do func(why string) (used int64, err error)) error {
	done, err := m.reserve()
	if err != nil {
		_, err = do(err.Error())
		return err
	}
	used, err := do("")
	done(used)
	return err
}

// gaugeWhy makes a fixed sentence of why the door has not let this computer in. One from before this want says that it does not know it.
func gaugeWhy(err error) error {
	var t *Trouble
	switch {
	case strings.Contains(err.Error(), "does not know what"):
		return errOldDoor
	case errors.As(err, &t) && t.Stage == AtAnswer:
		return errDoorNo
	}
	return errNoSecond
}
