package agent

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// Held is one command of dmc run --there on this computer, as its holder has written it down. A time that does not count is zero.
type Held struct {
	Project, Job string
	Machine      string // of the seat. For one inside this computer the command is here all the same. Empty: nobody knows it
	Unit         string // the name of its unit or job object
	Working      bool   // it has not ended
	Waits        bool   // it is about to start
	Unsure       bool   // nobody can tell whether it works, so neither that nor the end is said
	Since        time.Time
	Drive, Kind  string // where it works, and of which kind that drive is; empty: not known

	Cut, Suspends, Suspended, Ends time.Time
	Over                           bool       // it was ended because nobody came back for it
	Then                           *view.Held // what becomes of it without a caller; only when it works. nil: nobody knows
}

// skew is how far the clock of the controller may be ahead of that of this computer.
const skew = 5 * time.Minute

// Stand is how the commands of dmc run --there in one seat stand: a Work with only its times, Held, Drive and Over. working are those that work.
// Several can: the seat counts as cut off or suspended when all of them are, and what becomes of it is what becomes of the last one. When
// nobody knows that of one of them, nobody knows it of the seat.
func Stand(w wire.Watch, held []Held) (s wire.Work, working []Held) {
	s.ID = w.ID
	var newest time.Time
	over, waits, cut, suspended, never, stays, blank := false, false, true, true, false, false, false
	for _, h := range held {
		if h.Project != w.Project || h.Job != w.ID || h.Machine != w.Machine && h.Machine != "" {
			continue
		}
		if !h.Working {
			waits = waits || h.Waits || h.Unsure
			switch {
			case h.Since.After(newest):
				newest, over = h.Since, h.Over
			case h.Since.Equal(newest):
				over = over && h.Over
			}
			continue
		}
		working, s.Held, blank = append(working, h), s.Held.Later(h.Then), blank || h.Then == nil
		cut = cut && !(h.Cut.IsZero() && h.Suspended.IsZero())
		s.Heard = later(s.Heard, h.Cut)
		if h.Suspended.IsZero() {
			suspended = false
			stays = stays || h.Suspends.IsZero()
			s.Suspends = later(s.Suspends, h.Suspends)
			continue
		}
		s.Suspended = later(s.Suspended, h.Suspended)
		never = never || h.Ends.IsZero()
		s.Ends = later(s.Ends, h.Ends)
	}
	if blank {
		s.Held = nil
	}
	s.Drive = driveOf(working)
	switch {
	case len(working) == 0:
		// The numbers of jobs begin again when a controller loses its state: an old record with this one is not about this seat.
		s.Over = over && !waits && !w.Started.IsZero() && newest.After(w.Started.Add(-skew))
		return s, nil
	case !cut:
		return wire.Work{ID: w.ID, Held: s.Held, Drive: s.Drive}, working
	case suspended:
		s.Suspends = time.Time{}
		if never {
			s.Ends = time.Time{}
		}
	default:
		s.Suspended, s.Ends = time.Time{}, time.Time{}
		if stays {
			s.Suspends = time.Time{}
		}
	}
	return s, working
}

// driveOf is the drive on which all of these work. nil: they are on several, or of one nobody knows it.
func driveOf(working []Held) *view.Drive {
	if len(working) == 0 || working[0].Drive == "" {
		return nil
	}
	d := &view.Drive{Name: working[0].Drive}
	for _, h := range working {
		if h.Drive != d.Name {
			return nil
		}
		d.Kind = cmp.Or(d.Kind, h.Kind)
	}
	return d
}

// later returns the later one, as it is given out.
func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b.UTC().Truncate(time.Second)
	}
	return a
}

// join adds what the holders say to what one round on a machine has found. A command that works and was not measured keeps the seat as
// well: such as one in WSL, or one that has started since.
func (f *Found) join(machine string, seats []wire.Watch, held []Held) {
	for _, w := range on(machine, seats) {
		s, working := Stand(w, held)
		if len(working) == 0 && !s.Over {
			continue
		}
		i := slices.IndexFunc(f.Works, func(o wire.Work) bool { return o.ID == w.ID })
		if s.Over && i >= 0 {
			continue // something else of it works
		}
		if i < 0 {
			i = len(f.Works)
			f.Works = append(f.Works, wire.Work{Parts: []view.Part{}})
		}
		s.Use, s.Parts = f.Works[i].Use, f.Works[i].Parts
		for _, h := range working {
			if !slices.ContainsFunc(s.Parts, func(p view.Part) bool { return strings.TrimSuffix(p.Name, ".service") == h.Unit }) {
				s.Parts = append(s.Parts, view.Part{Kind: view.PartHeld, Name: h.Unit})
			}
		}
		f.Works[i] = s
	}
}
