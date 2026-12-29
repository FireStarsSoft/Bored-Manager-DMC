package host

import (
	"context"
	"io"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/agent"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/far"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// gaugeOver is for the agent that reaches the controller with d. One of the same computer has no line, and one that needs no link at all is
// in the program of the controller.
func gaugeOver(l conf.Link, d link.Dialer) *agent.Gauge {
	if len(l.Connect) == 0 && (l.Controller == "" || l.Controller == "local") {
		return &agent.Gauge{Ready: func() string { return "the same computer" }}
	}
	return &agent.Gauge{Measure: func(ctx context.Context, key string) (to, back int64, err error) {
		b, _, err := link.Gauge(ctx, d, key)
		return b.To.Rate().Bits, b.Back.Rate().Bits, err
	}}
}

// gaugeBy is for one that comes to the door.
func gaugeBy(m *far.Meter, w far.Way) *agent.Gauge {
	return &agent.Gauge{Ready: m.Ready, Measure: func(ctx context.Context, key string) (to, back int64, err error) { return m.Gauge(ctx, w, key) }}
}

// speedOf is what an agent knows of its line, for the status. nil: nothing was tried yet.
func speedOf(g *agent.Gauge, machine string) *view.Speed {
	to, back, at, why := g.Last()
	if at.IsZero() && why == "" {
		return nil
	}
	return &view.Speed{From: machine, Bits: to, Back: back, At: at, Why: why}
}

// GaugeHere is dmc-agent gauge: a command on another computer measures its way to this one over in and out. That counts for the same day as
// the measurements of the agent. files are those of the agent of this user.
func GaugeHere(ctx context.Context, files Files, in io.Reader, out io.Writer) error {
	perDay, err := conf.LoadSpeed(files.Config)
	if err != nil {
		_, err = link.GaugeHere(ctx, in, out, Version, "its agent.toml is wrong")
		return err
	}
	m := newMeter(files, func() int64 { return speedPerDay(&conf.OwnAgent{Speed: perDay}) })
	return m.Set(func(why string) (used int64, err error) { return link.GaugeHere(ctx, in, out, Version, why) })
}
