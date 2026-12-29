package agentcli

import (
	"slices"
	"sync"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/hold"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// held reads the commands of dmc run --there for the agent, on all drives. A record that is of no use is named once in the log.
func held(o hold.Options, say func(string)) func() []host.Held {
	looker := hold.NewLooker(o)
	var mu sync.Mutex
	var named []string
	times := conf.DefaultJobTimes()
	return func() (list []host.Held) {
		all, wrong := looker.Look()
		mu.Lock()
		defer mu.Unlock()
		for _, text := range wrong {
			if !slices.Contains(named, text) {
				say("a job of dmc run --there cannot be seen: " + text)
			}
		}
		named = wrong
		if slices.ContainsFunc(all, func(s hold.Looked) bool { return s.Working }) {
			if t, _, err := conf.LoadJobTimes(o.Config); err == nil { // else a holder goes on with those from before, too
				times = t
			}
		}
		for _, s := range all {
			h := host.Held{Project: s.Project, Job: s.Job, Machine: s.Machine, Unit: s.Unit, Working: s.Working, Waits: s.Waits, Unsure: s.Unsure, Since: s.Since, Drive: s.Drive, Kind: s.Kind,
				Cut: s.Cut, Suspends: s.Suspends, Suspended: s.Suspended, Ends: s.Ends, Over: s.Over}
			if s.Working && !s.Blank {
				h.Then = then(times, s.Stays)
			}
			list = append(list, h)
		}
		return list
	}
}

// then is what becomes of a command without a caller. One that stays is not suspended, whatever agent.toml says. When that says never, it is
// the reason for all of them.
func then(t conf.JobTimes, stays bool) *view.Held {
	h := &view.Held{}
	switch {
	case t.Suspend == conf.Never:
		return h
	case stays:
		h.Stays = true
		return h
	}
	suspend, end := int64(t.Suspend/time.Second), int64(t.End/time.Second)
	if h.Suspend = &suspend; t.End != conf.Never {
		h.End = &end
	}
	return h
}
