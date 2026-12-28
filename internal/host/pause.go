package host

import (
	"sync"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// paused is what pause.json says now.
type paused struct {
	on    bool
	until time.Time // zero: until somebody resumes, or wrong
	wrong string    // the file cannot be used. Then the computer is paused: somebody wanted that, and only the end is not known
}

// pauses looks at pause.json, for the reports and for the status. The zero one is ready.
type pauses struct {
	now  func() time.Time                             // nil: the clock of the system
	load func(string, time.Time) (*conf.Pause, error) // nil: conf.LoadPause

	mu   sync.Mutex
	last paused // guarded by mu
}

// look reads the file, and says in the log what is new.
func (p *pauses) look(path string, say func(string)) paused {
	p.mu.Lock()
	defer p.mu.Unlock()
	at := p.clock()
	load := p.load
	if load == nil {
		load = conf.LoadPause
	}
	f, err := load(path, at)
	if f == nil && err == nil && p.last.on { // while a pause takes the place of another one, Windows may show none
		time.Sleep(20 * time.Millisecond)
		f, err = load(path, at)
	}
	var is paused
	switch {
	case err != nil:
		is = paused{on: true, wrong: view.Clean(err.Error(), mostText)}
	case f != nil && !f.Over(at):
		is = paused{on: true, until: f.Until}
	}
	if is != p.last {
		switch {
		case is.wrong != "":
			say("the file of the pause cannot be used, so this computer counts as paused: " + is.wrong + ". To end that: dmc-agent resume")
		case is.on:
			say(is.reason(at) + ": it takes no new job")
		case f != nil:
			say("the time of the pause is over: this computer takes new jobs again")
		default:
			say("the pause was ended: this computer takes new jobs again")
		}
	}
	p.last = is
	return is
}

// trouble is why this computer shall get no job, although it can be read.
func (p *pauses) trouble(path string, say func(string)) string {
	is := p.look(path, say)
	if !is.on {
		return ""
	}
	return is.reason(p.clock())
}

func (p *pauses) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

// reason is for people who may sit anywhere: what is wrong with the file stays on this computer.
func (p paused) reason(now time.Time) string {
	switch {
	case p.wrong != "":
		return "paused at this computer, and the file of the pause is wrong: only dmc-agent resume there ends it"
	case p.until.IsZero():
		return "paused at this computer until somebody resumes there"
	}
	return "paused at this computer until " + Until(p.until, now)
}

// Until writes the end of a pause with the clock of this computer, with its zone: who reads it may be in another one. The day is there when
// it is not today.
func Until(t, now time.Time) string {
	t, now = t.Local(), now.Local()
	const day, clock = "2006-01-02", "15:04 (-07:00)"
	if t.Format(day) == now.Format(day) {
		return t.Format(clock)
	}
	return t.Format(day + " " + clock)
}
