package cli

import (
	"context"
	"errors"
	"io"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/speed"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// gauge is the word for the other end of a measurement. A dmc on another computer starts it over ssh, so it is not in the list of commands.
const gauge = "gauge"

func near(s streams) int {
	if _, err := link.GaugeHere(context.Background(), s.in, s.out, host.Version, ""); err != nil {
		s.say("%v", err)
		return codeAway
	}
	return codeOK
}

// Why nothing was tried, as short as the reasons of package speed.
var (
	errNoSSH   = errors.New("its runner has no ssh")
	errUnknown = errors.New("this dmc is too old") // the controller names a program that it does not know
)

// before is run.Options.Gauge: the way to the machine of a seat, before its job begins.
func (o *outward) before(ctx context.Context, s wire.Seat, there string) (to, back int64, err error) {
	b, err := o.gauge(ctx, s.SSH, there)
	if err != nil {
		return 0, 0, err
	}
	return b.To.Rate().Bits, b.Back.Rate().Bits, nil
}

// gauge measures the way that the data of a job takes to the computer of an alias. An error is as those of package speed.
func (o *outward) gauge(ctx context.Context, alias, there string) (b speed.Both, err error) {
	command, ok := link.GaugeOf(there)
	switch {
	case alias == "" || alias == "local":
		return b, errNoSSH
	case !ok:
		return b, errUnknown
	}
	w := o.ways(alias, there == wire.ThereWindows, o.direct)           // those of a job with --there are known already, by its machine
	if c := o.conf.Command; len(c.Connect) > 0 || c.Controller == "" { // as in to
		w = &ways{alias: alias, open: w.open, say: w.say}
	}
	return w.gauge(ctx, command)
}

// gauger is for ways on which the command gauge answers, and not dmc-agent job.
type gauger struct {
	command string
	open    func(context.Context, link.With) (io.ReadWriteCloser, error)
	last    error // what became of the last way, for the controller too: a fixed sentence. When there is a gauge over there that does not measure, no other way is tried
	stop    context.CancelFunc
}

// ready is ways.greeted for a measurement. Its error is for the notes, and says what the ssh has said.
func (g *gauger) ready(ctx context.Context, with link.With) (io.ReadWriteCloser, error) {
	if err := ctx.Err(); err != nil { // nobody waits any more, or another way has said no
		return nil, err
	}
	with.Command = g.command
	conn, err := g.open(ctx, with)
	if err != nil {
		g.last = link.ErrNoWay
		return nil, err
	}
	err = link.Ready(ctx, conn)
	if g.last = err; err == nil {
		return conn, nil
	}
	if no := (*link.NoGauge)(nil); errors.As(err, &no) {
		g.stop()
	}
	if no := (*link.NoWay)(nil); errors.As(err, &no) && no.Said != "" {
		return nil, errors.New(no.Said)
	}
	return nil, err
}

// gauge tries the ways of the job in their order, and measures the first one that leads there. The job then takes the same one, and what was said
// about the others is said once. When nothing was measured, the job begins from the start and hears nothing of this.
func (w *ways) gauge(ctx context.Context, command string) (b speed.Both, err error) {
	soon, stop := context.WithCancel(ctx)
	defer stop()
	g := &gauger{command: command, open: w.open, stop: stop}
	var notes []string
	w.mu.Lock()
	try := &ways{alias: w.alias, conf: w.conf, self: w.self, known: w.known, ask: w.ask, look: w.look, direct: w.direct, fast: w.fast, gauges: g,
		say:   func(text string) { notes = append(notes, text) },
		usual: func(ctx context.Context) (io.ReadWriteCloser, error) { return g.ready(ctx, link.With{}) }}
	w.mu.Unlock()
	conn, err := try.dial(soon)
	if err == nil {
		b, err = link.GaugeOver(ctx, conn)
	} else if no := (*link.NoGauge)(nil); errors.As(g.last, &no) {
		err = no
	} else if err = g.last; err == nil {
		err = link.ErrNoWay
	}
	switch {
	case err == nil:
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return b, speed.ErrSlow
	case ctx.Err() != nil:
		return b, speed.ErrCut
	default:
		return b, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.direct, w.fast = w.direct && try.direct, w.fast && try.fast
	for _, text := range notes {
		w.say(text)
	}
	return b, nil
}
