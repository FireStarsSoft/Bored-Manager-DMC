package host

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// Updater is what an agent needs to let another version take its place. Package setup has it.
type Updater interface {
	// Good looks at the new program once more, and says why it may not take the place of this one.
	Good(p conf.Program) error
	// Begin starts this program once more under another name, and that one stops the agent and changes the file. It returns when that has
	// ended. An agent that hears of it still runs, so nothing was changed.
	Begin(ctx context.Context, p conf.Program) error
	// Mark remembers the new program that lies there now, if there is one, as one for which nobody waits.
	Mark()
	// Clear takes the marked one away, and none that came later. It says no while an install or an update works here: then the file is of that one.
	Clear() bool
	// Lacks names what is not as this version would set it up. It changes nothing.
	Lacks(ctx context.Context) []string
}

// Renewing is how a new dmc-agent stands to which somebody at this computer has agreed.
type Renewing struct {
	Version string    `json:"version"`
	Step    string    `json:"step"`
	Why     string    `json:"why,omitempty"` // what it waits for
	Until   time.Time `json:"until"`         // it waits
}

// The steps of a new version.
const (
	Waits   = "waits"   // until nothing runs here. New jobs still come
	Closes  = "closes"  // the controller is told to send no job
	Changes = "changes" // another program changes the file, or looks whether the new one works
)

// beginMost is how long the agent may still run after it has started what stops it. Then something has gone wrong there, and this computer takes
// jobs again.
const beginMost = time.Minute

// lacksAgain is between two looks at what is not as it should be. Somebody may have put it right without a new start of the agent.
const lacksAgain = 2 * time.Minute

// renewal lets a new version take the place of this agent when nothing runs on its computer. Only the goroutine of the server uses it, but for
// what mu guards. A nil Updater is an agent that nobody has installed: then nothing happens here.
type renewal struct {
	Updater
	path string // of update.json
	say  func(string)
	most time.Duration // beginMost; a test has less
	poke func()

	looked  bool      // once in the life of this agent
	cleared bool      // what an earlier agent has left was taken away
	wrong   string    // why the file cannot be used, as it was logged last
	at      time.Time // of the yes that counts now
	since   time.Time // when this agent has seen it: a clock that is set back makes no yes longer
	why     string    // what it waits for, as it was logged last

	shut  time.Time // when it has begun to say that no job shall come; zero: it does not
	conn  time.Time // the connection over which
	heard time.Time // the controller has used the first report with that

	began time.Time  // when the other program was started
	ended chan error // nil: there is none

	mu    sync.Mutex
	text  string   // why no job shall come; guarded by mu
	lacks []string // guarded by mu
}

// trouble is why this computer shall get no job; empty: it may.
func (r *renewal) trouble() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.text
}

func (r *renewal) open() {
	r.shut, r.heard = time.Time{}, time.Time{}
	r.mu.Lock()
	r.text = ""
	r.mu.Unlock()
}

// close lets the agent say with each report that no job shall come.
func (r *renewal) close(version string, conn time.Time) {
	r.shut, r.conn, r.heard = time.Now(), conn, time.Time{}
	r.mu.Lock()
	r.text = view.Replaces(version)
	r.mu.Unlock()
}

// end writes down that nothing comes of the yes, and lets jobs come.
func (r *renewal) end(why string) conf.Update {
	r.cleared = false // its file is of no use any more
	r.Mark()
	u, err := r.change(context.Background(), func(u *conf.Update) bool {
		if u.Agreed == nil {
			return false
		}
		if why != "" {
			r.say(fmt.Sprintf("dmc-agent %s was not put in place: %s", u.Agreed.Version, why))
		}
		u.End(time.Now(), why, false)
		return true
	})
	if err != nil { // the yes is still there, and so it is tried again with the next look
		r.say("cannot write how the update has ended: " + err.Error())
	}
	r.open()
	return u
}

// change is [conf.ChangeUpdate] with little patience: an agent that waits says nothing, and would count as one that does not run.
func (r *renewal) change(ctx context.Context, change func(*conf.Update) bool) (conf.Update, error) {
	ctx, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	return conf.ChangeUpdate(ctx, r.path, change)
}

// present is this computer in the look that goes on.
type present struct {
	status *Status
	report *wire.Report // the last one that the controller has used over the connection that is there; nil: none
	conn   time.Time    // when that connection was made
	used   time.Time    // when the answer to that report came
	held   []Held
}

// waits says why no program may be changed now; empty: nothing runs here.
func (p present) waits() string {
	n := p.status
	var names []string
	for _, j := range n.Jobs {
		names = append(names, j.ID+" of "+j.Project)
	}
	switch {
	case n.Loads != nil && n.Loads.Held: // it may have been taken back
		return n.Loads.Why
	case n.Loads != nil:
		return "its file has not come from the door yet"
	case n.State != Up:
		return "this computer is not connected to its controller"
	case len(names) == 1:
		return names[0] + " runs here"
	case len(names) > 0:
		return strings.Join(names, ", ") + " run here"
	case slices.ContainsFunc(p.held, func(h Held) bool { return h.Working }): // its seat may be gone, as after a time without the controller
		return "a command of dmc run --there works here"
	case n.Carried > 0:
		return "somebody works here over SSH"
	}
	return ""
}

// says tells whether the controller has used a report with this trouble.
func (p present) says(text string) bool {
	return p.report != nil && slices.ContainsFunc(p.report.Troubles, func(t wire.Trouble) bool { return strings.Contains(t.Reason, text) })
}

// look does what is due, and puts into the status how it stands.
func (r *renewal) look(ctx context.Context, p present) {
	if r.Updater == nil {
		return
	}
	defer func() {
		r.mu.Lock()
		p.status.Lacks = slices.Clone(r.lacks)
		r.mu.Unlock()
	}()
	u, err := conf.LoadUpdate(r.path)
	wrong := ""
	if err != nil {
		wrong = view.Clean(err.Error(), mostText)
	}
	if wrong != r.wrong && wrong != "" {
		r.say("the file of an update cannot be used, so nobody has agreed to one: " + wrong)
	}
	r.wrong = wrong
	if !r.looked {
		r.looked = true
		r.Mark() // one that somebody brings from now on is none that an earlier agent has left
		if u.Agreed != nil && u.Agreed.Begun.IsZero() {
			why := "the agent was started again while it waited"
			if u.Agreed.Version == Version { // somebody has installed it meanwhile
				why = ""
			}
			u = r.end(why)
		}
	}
	if !r.cleared && r.ended == nil {
		switch {
		case u.Agreed != nil && u.Agreed.Begun.IsZero(): // the file that is there now is this one
			r.cleared = true
		case !r.Clear(): // what has started this agent still looks at it
		default:
			if r.cleared = true; u.Agreed != nil {
				why := "the update was ended before it was done"
				if u.Agreed.Version == Version {
					why = ""
				}
				u = r.end(why)
			}
		}
	}
	defer func() {
		if u.Last != nil && (u.Last.Done || u.Last.Version != Version) { // one that was not put in place can have been installed since
			last := *u.Last
			last.Why = view.Clean(last.Why, mostText)
			p.status.Updated = &last
		}
	}()
	if r.ended != nil {
		select {
		case err := <-r.ended:
			r.ended = nil
			why := "the program that was to change it has ended and does not say why"
			if err != nil {
				why = "the program that was to change it could not work: " + err.Error()
			}
			if now, err := conf.LoadUpdate(r.path); err == nil { // it may have written there
				u = now
			}
			if u.Agreed != nil && !u.Agreed.Begun.IsZero() {
				u = r.end(why)
			} else if u.Agreed == nil && u.Last != nil && !r.shut.IsZero() {
				r.say(fmt.Sprintf("dmc-agent %s was not put in place: %s", u.Last.Version, u.Last.Why))
			}
			r.open()
		default:
			if u.Agreed != nil && !u.Agreed.Begun.IsZero() && time.Since(r.began) > r.most {
				u = r.end(fmt.Sprintf("the program that was to change it has not begun within %s", view.Ago(r.most)))
			}
		}
	}
	if u.Agreed == nil {
		if r.at, r.why = (time.Time{}), ""; !r.shut.IsZero() {
			r.open()
		}
		return
	}
	a := *u.Agreed
	if !a.At.Equal(r.at) {
		r.at, r.since, r.why = a.At, time.Now(), ""
	}
	is := &Renewing{Version: a.Version, Step: Changes, Until: a.At.Add(conf.LongestWait)}
	p.status.Update = is
	if !a.Begun.IsZero() {
		return // this agent has begun it, or it is the new one and is looked at
	}
	is.Step = Waits
	is.Why = p.waits()
	if r.ended != nil && is.Why == "" {
		is.Why = "the program of the last update has not ended"
	}
	if a.Over(time.Now()) || time.Since(r.since) > conf.LongestWait {
		why := "nobody can tell any more how long ago somebody has agreed to it"
		if time.Since(a.At) > 0 {
			why = fmt.Sprintf("it has waited for %s", view.Ago(conf.LongestWait))
			if is.Why != "" {
				why += ", at last because " + is.Why
			}
		}
		u, p.status.Update = r.end(why), nil
		return
	}
	if is.Why != "" {
		if !r.shut.IsZero() {
			r.say("this computer takes jobs again: " + is.Why)
			r.open()
		} else if is.Why != r.why {
			r.say(fmt.Sprintf("dmc-agent %s waits: %s", a.Version, is.Why))
		}
		r.why = is.Why
		return
	}
	is.Step = Closes
	if r.why = ""; r.shut.IsZero() {
		r.say(fmt.Sprintf("nothing runs here: dmc-agent %s comes in the place of %s, and no new job until then", a.Version, Version))
		r.close(a.Version, p.conn)
		return
	}
	// A seat can be given at the moment in which the controller hears this. The line about it comes before the answer to that report, but by another
	// way through this program, and it has arrived for certain when the report after that one was made.
	if !p.conn.Equal(r.conn) {
		r.conn, r.heard = p.conn, time.Time{}
	}
	if !p.says(r.trouble()) || !p.used.After(r.shut) {
		return
	}
	if r.heard.IsZero() {
		r.heard = p.used
		return
	}
	if !p.used.After(r.heard) {
		return
	}
	if err := r.Good(a.Program); err != nil {
		u, p.status.Update = r.end(err.Error()), nil
		return
	}
	begun := false
	u, err = r.change(ctx, func(u *conf.Update) bool {
		if begun = u.Agreed != nil && *u.Agreed == a; begun { // somebody may have said cancel
			u.Agreed.Begun = time.Now().UTC()
		}
		return begun
	})
	if err != nil || !begun {
		if p.status.Update = nil; err != nil {
			r.say("cannot write that the update begins: " + err.Error())
		}
		r.open()
		return
	}
	is.Step = Changes
	r.say(fmt.Sprintf("dmc-agent %s stops now, and %s takes its place", Version, a.Version))
	ended := make(chan error, 1)
	r.began, r.ended = time.Now(), ended
	go func() { // nobody waits for it: it ends this agent
		ended <- r.Begin(context.WithoutCancel(ctx), a.Program)
		r.poke()
	}()
}

// watch looks at what is not as this version would set it up, until all is or ctx ends.
func (r *renewal) watch(ctx context.Context) {
	said := map[string]bool{}
	for {
		list := r.Lacks(ctx)
		if ctx.Err() != nil {
			return
		}
		for i, text := range list {
			if list[i] = view.Clean(text, mostText); !said[text] {
				said[text] = true
				r.say(text + ". To put it right, somebody types at this computer: dmc-agent install")
			}
		}
		r.mu.Lock()
		r.lacks = list
		r.mu.Unlock()
		r.poke()
		if len(list) == 0 {
			return
		}
		select {
		case <-time.After(lacksAgain):
		case <-ctx.Done():
			return
		}
	}
}
