package agent

import (
	"context"
	"sync"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// When the agent measures its line to the controller. It asks first, because only the controller knows what else goes on. But how often it
// does so at the most is decided here: somebody may have captured the controller.
const (
	gaugeSoon    = 10 * time.Second // after the first report of a connection that was used
	gaugeOld     = 4 * time.Hour    // a speed of this age is measured again
	gaugeAgain   = 30 * time.Minute // between two begins, whatever became of the first
	gaugeRefused = 5 * time.Minute  // after a no, until it asks again
)

// Gauge measures the line to the controller, and knows what came of it. It has to outlive [Run]: a new agent must not begin again.
type Gauge struct {
	// Measure does it, with a key that is good for this one time. An error is a fixed sentence of at most 25 characters.
	Measure func(ctx context.Context, key string) (to, back int64, err error)
	// Ready says why it cannot be done on this computer just now, in such a sentence; empty: it can. nil: it always can.
	Ready func() string

	mu       sync.Mutex // guards all below
	begun    time.Time
	at       time.Time // when the two were measured; zero: never
	wall     time.Time // the same, only by the clock on the wall
	to, back int64
	why      string // why the last time gave nothing
}

// Last returns what is known: bits in a second to the controller and back, and when that was by the clock on the wall; zero: it was never
// measured. why is why the last time gave nothing.
func (g *Gauge) Last() (to, back int64, at time.Time, why string) {
	if g.Ready != nil {
		why = g.Ready()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if why == "" {
		why = g.why
	}
	return g.to, g.back, g.wall, why
}

// age is how old the speed is. On Linux the clock of [time.Since] stands still while the computer sleeps, and only the one on the wall goes
// on. That one can be set back, so the longer time counts. The caller has mu.
func (g *Gauge) age(now time.Time) time.Duration { return max(now.Sub(g.at), now.Round(0).Sub(g.wall)) }

// may tells whether it can begin now. Sleep does not count for the half hour: that is only longer then.
func (g *Gauge) may(now time.Time) bool {
	if g.Ready != nil && g.Ready() != "" {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.begun.IsZero() || now.Sub(g.begun) >= gaugeAgain
}

// due tells whether it is time to.
func (g *Gauge) due(now time.Time) bool {
	if !g.may(now) {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.at.IsZero() || g.why != "" || g.age(now) >= gaugeOld
}

// measure is one time, from its begin to what came of it.
func (g *Gauge) measure(ctx context.Context, key string) {
	g.mu.Lock()
	g.begun = time.Now()
	g.mu.Unlock()
	to, back, err := g.Measure(ctx, key)
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case ctx.Err() != nil: // the agent ends. That says nothing about the line
	case err != nil:
		g.why = err.Error()
	default:
		g.to, g.back, g.at, g.why = to, back, time.Now(), ""
		g.wall = g.at.Round(0)
	}
}

// said is what the controller hears. nothing: there is nothing to say yet.
func (g *Gauge) said() (s wire.Gauged, nothing bool) {
	to, back, at, why := g.Last()
	if s.Why = why; !at.IsZero() {
		g.mu.Lock()
		defer g.mu.Unlock()
		s.Bits, s.Back, s.Ago = to, back, g.age(time.Now()).Milliseconds()
	}
	return s, at.IsZero() && why == ""
}

// gauging is what the agent knows of it. All but the goroutine that measures belongs to that of the agent.
type gauging struct {
	on      bool // the other goroutine works
	over    chan gaugeEnd
	tells   bool      // the controller has to hear what is known: the connection is new
	waits   bool      // a job waits for it
	strange bool      // the controller of this connection is older and knows nothing of it
	next    time.Time // not before that; zero: this connection has used no report yet
}

type gaugeEnd struct{ strange, refused bool }

// gauge begins what has to be done now, beside the readings.
func (a *agent) gauge(ctx context.Context) {
	g, now := a.o.Gauge, time.Now()
	if g == nil || a.gauges.on || a.gauges.strange || !a.known || !a.o.Link.State().Up {
		return
	}
	asks := false
	switch {
	case a.gauges.waits:
		a.gauges.waits = false
		asks = g.may(now) // else it only says so again, and the job does not wait
	case a.gauges.tells:
	case !a.gauges.next.IsZero() && !now.Before(a.gauges.next) && g.due(now):
		asks = true
	default:
		return
	}
	a.gauges.on, a.gauges.tells = true, false
	go func(l link.Link, patience time.Duration) { a.gauges.over <- g.once(ctx, l, patience, asks) }(a.o.Link, a.patience)
}

// once asks for the place and measures, or only says what is known.
func (g *Gauge) once(ctx context.Context, l link.Link, patience time.Duration, asks bool) (e gaugeEnd) {
	ask := func(kind string, body any) (wire.Answer, error) {
		ctx, cancel := context.WithTimeout(ctx, patience)
		defer cancel()
		return l.Ask(ctx, kind, body)
	}
	const unknown = 2
	if asks {
		a, err := ask(wire.KindGauge, wire.Gauge{})
		if err != nil || a.Code != 0 || a.Key == "" {
			return gaugeEnd{strange: err == nil && a.Code == unknown, refused: true}
		}
		g.measure(ctx, a.Key)
	}
	s, nothing := g.said()
	if nothing || ctx.Err() != nil {
		return e
	}
	// Without an answer the connection is gone, and the next one hears it.
	a, err := ask(wire.KindGauged, s)
	e.strange = err == nil && a.Code == unknown
	return e
}

// gauged is called when the other goroutine has ended.
func (a *agent) gauged(e gaugeEnd) {
	a.gauges.on = false
	a.gauges.strange = a.gauges.strange || e.strange
	if e.refused {
		a.gauges.next = time.Now().Add(gaugeRefused)
	}
}
