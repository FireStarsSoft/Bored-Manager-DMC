package e2e

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// fleet are the agents of win-1 and linux-1. Each comes in through a real gateway and reports again and again, with numbers that a test
// can change.
type fleet struct {
	d     *desk
	mu    sync.Mutex
	says  map[string]func() wire.Report // by agent; nil: it is silent. Guarded by mu
	old   []string                      // the containers that are found when an agent has to look. Guarded by mu
	looks func()                        // called when an agent has to look, before it answers. Guarded by mu
}

// fleet lets both agents report until the test is over, and waits until every machine is open.
func (d *desk) fleet() *fleet {
	d.Helper()
	return d.fleetWith(linux)
}

// fleetWith is fleet with another report for linux-1 from the start.
func (d *desk) fleetWith(report func() wire.Report) *fleet {
	d.Helper()
	f := &fleet{d: d, says: map[string]func() wire.Report{"win-1": windows, "linux-1": report}}
	ctx, stop := context.WithCancel(context.Background())
	var all sync.WaitGroup
	for name := range f.says {
		c := d.agent(name)
		all.Go(func() { f.work(ctx, name, c) })
	}
	d.Cleanup(func() { stop(); all.Wait() })
	d.allOpen()
	return f
}

func (d *desk) allOpen() {
	d.Helper()
	d.until("all machines are open", func() string {
		for _, m := range d.queue().Machines {
			if !m.Open {
				return m.Name + " is closed: " + m.Closed.Why
			}
		}
		return ""
	})
}

// work is one agent. An error passes: the link connects again, and the next round says it all again.
func (f *fleet) work(ctx context.Context, name string, c *link.Client) {
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case l := <-c.Lines():
			f.look(ctx, c, l)
		case <-time.After(50 * time.Millisecond):
			f.mu.Lock()
			says := f.says[name]
			f.mu.Unlock()
			if says != nil {
				c.Ask(ctx, wire.KindReport, says())
			}
		}
	}
}

// look answers when the controller wants to know which containers were there before a seat.
func (f *fleet) look(ctx context.Context, c *link.Client, l wire.Line) {
	var s wire.Seats
	if l.Kind != wire.KindSeats || json.Unmarshal(l.Body, &s) != nil {
		return
	}
	for _, w := range s.Seats {
		if w.Look {
			f.mu.Lock()
			old, looks := append([]string{}, f.old...), f.looks
			f.mu.Unlock()
			if looks != nil {
				looks()
			}
			c.Ask(ctx, wire.KindSeen, wire.Seen{ID: w.ID, Containers: old})
		}
	}
}

// says changes what an agent reports from now on; nil: nothing.
func (f *fleet) say(agent string, report func() wire.Report) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.says[agent] = report
}
