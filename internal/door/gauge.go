package door

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// gauge measures the line of an agent for the controller, as the gateway does for one that comes over ssh. The agent has asked the
// controller before, and shows the key that it got: the door only passes it on. rest came with its first line.
func (d *Door) gauge(ctx context.Context, g *guest, t *tls.Conn, who pin.Fingerprint, ask wire.DoorAsk, rest []byte) outcome {
	machine, why := d.admitGauge(g, who)
	if why != "" {
		return g.refuse(t, why)
	}
	defer d.unclaim(false)
	soon, stop := context.WithTimeout(ctx, d.o.Limits.Handshake)
	conn, err := d.enter(soon, machine)
	stop()
	const noAnswer = "the controller does not answer. Try again later"
	if err != nil {
		g.refuse(t, noAnswer)
		return away
	}
	defer conn.Close()
	d.mu.Lock()
	g.inside = conn
	d.mu.Unlock()
	agent := gauged{t, io.MultiReader(bytes.NewReader(rest), t), g.conn}
	a, _ := link.Gauged(ctx, conn, ask.Key, agent, func(a wire.Answer) error {
		if a.Code != 0 {
			return nil // it is told below
		}
		g.conn.SetDeadline(time.Time{}) // the measurement has its own time
		return answer(t, wire.DoorAnswer{OK: true, Machine: machine})
	}, func() { g.conn.Close() })
	conn.Close()
	switch {
	case a.Code != 0 && a.Reason == "":
		return g.refuse(t, noAnswer)
	case a.Code != 0:
		return g.refuse(t, "the controller says: "+a.Reason)
	}
	d.letIn()
	return entered
}

// admitGauge lets an agent measure when nothing else is measured through the door, or says why not. It must be ended with unclaim.
func (d *Door) admitGauge(g *guest, who pin.Fingerprint) (machine, why string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if machine = d.pins.machine(who); machine == "" { // as in admit
		return "", unknownKey
	}
	w := &d.traffic(machine).gauges
	now := time.Now()
	for len(w.signIns) > 0 && now.Sub(w.signIns[0]) >= time.Minute {
		w.signIns = w.signIns[1:]
	}
	switch {
	case d.measures != "":
		return "", fmt.Sprintf("the speed of %s is measured just now", d.measures)
	case len(w.signIns) >= d.o.Limits.SignIns:
		return "", fmt.Sprintf("%s has come %d times within a minute. Try again in a minute", machine, len(w.signIns))
	}
	d.measures = machine
	w.signIns = append(w.signIns, now)
	w.in = append(w.in, g)
	g.who = who
	d.stopWaiting(g)
	return machine, ""
}
