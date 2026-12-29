// Package controller is the only place that gives seats: one goroutine takes in one event after the other.
//
// # Who owns what
//
//   - The loop, which is the goroutine of [Controller.Serve], owns the state and the list of connections. All that it knows is one
//     board.Now behind a pointer. It never changes what is there: it makes a new one, stores it when it has to outlive a restart, and
//     only then puts it in the place of the old one. See [Controller.change], the only way to a new state.
//   - One goroutine answers the read commands, one after the other, from the board.Now of that moment. The loop does not wait for it.
//     The earlier runs in [past] are the only thing that both use, under its lock.
//   - Each connection has two: one reads its lines, looks at what its role may send, and hands them over one at a time; the other
//     writes. Nobody waits for the one that writes: a connection that does not take its lines is closed.
//
// # When it dies
//
// Every step of a turn can be the last one. The order is: store, show, answer and tell, write the history.
//
//   - Before the state is stored, nothing has happened and nobody has heard of it. The one who asked asks again.
//   - After that, the state has it. The one who asked asks again, and every line gives the same answer a second time: a submit by its
//     Key, a hold and a done by the name of the command. A seat that was given and not told is told then, and one that was told is
//     always in the stored state.
//   - A line of the history that is missing is written at the next start: a job stays in board.Side until its line is there. One that
//     is there twice is found by its ID and its end.
//
// What only the memory knows makes less happen when it is gone, never more: see [Controller.giveUp] and [Controller.kills].
package controller

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"sync"
	"sync/atomic"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/board"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/store"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// Store is what the controller needs of a folder. Tests give one that fails.
type Store interface {
	// Load returns nil at the first start.
	Load() (*store.Saved, error)
	// Save has written it to the disk when it returns.
	Save(store.Saved) error
	// Keep makes a copy of the state under this name, also of a damaged one. It takes the place of an older copy, but never a damaged
	// one that of a whole one.
	Keep(name string) error
	// Add writes lines at the end of the file of that moment.
	Add(k store.Kind, at time.Time, lines ...any) error
	// Each goes through the lines between two moments, the oldest first. A half-written last line is left out.
	Each(k store.Kind, from, to time.Time, f func(line []byte) error) error
	// Free returns the bytes that are free on its file system.
	Free() (int64, error)
	// Prune removes the files whose time is over.
	Prune(now time.Time) error
}

// Options are what the controller works with.
type Options struct {
	Conf    *conf.Machines
	Store   Store
	Version string
	Now     func() time.Time  // time.Now, with its monotonic reading
	Log     func(text string) // from several goroutines; the text can come from another computer
	// NewState: go on with an empty queue when the stored state is damaged or gone (dmc controller --new-state). A state that is whole
	// is used all the same, so it does no harm to leave this set.
	NewState bool
	// Untested says which machines take no job until dmc agent add has seen that one reaches them, see conf.Untested. It is asked at the start
	// and at every tick. nil: there are none.
	Untested func() ([]string, error)
	// Program says which dmc-agent the door gives to a computer of this kind; an empty sum: none. The loop asks with every report of an older
	// agent, so it must not wait for anything. nil: there is no door.
	Program func(kind string) (size int64, sum string)
}

// Controller decides. Make one with [New] and let it work with [Controller.Serve].
type Controller struct {
	o   Options
	now atomic.Pointer[board.Now] // only the loop puts another one here; what it points to is never changed

	deciding chan func()   // run by the loop
	reading  chan func()   // run by the goroutine that answers the read commands
	over     chan struct{} // closed when neither of them takes anything any more
	all      sync.WaitGroup

	mu   sync.Mutex
	open map[*conn]wire.Gate // under mu: every connection that has not ended, also one that was not welcomed

	// Of the loop.
	conns   map[*conn]bool              // those that were welcomed and not replaced; what the others say is not used
	names   map[string]*conn            // the newest connection of each name, see conn.name
	unsaved bool                        // the last state could not be stored, or none was since the start
	stored  bool                        // there is a state in the folder
	failed  string                      // why the last state could not be stored
	blind   string                      // why it is not known which machines are untested
	full    bool                        // the disk has only room for the state
	silent  string                      // why the last line of the history could not be written
	began   string                      // what the event of the start says beside the version
	day     string                      // when clean has worked last
	by      *conn                       // whose line is being answered
	made    time.Time                   // when the last change was made that went well, see wake
	seated  []string                    // the IDs of all seats
	waits   map[string]map[string]bool  // the commands without Runs that waited for a ticket, by its ID
	oom     map[string]map[string]int64 // by job and container: what the last report said, see kills
	used    map[string]view.Level       // by machine: all that was in use at the last report
	owed    []store.Event               // lines that are not written yet
	lines   []string                    // the IDs of ended jobs whose line is not written yet
	written map[string]bool             // the IDs of those that are written and still in the Side
	spans   []*span
	gauges  gauges

	past *past // the history, also for the goroutine that answers the read commands

	// Of the goroutine that answers the read commands: the last overview, and what it was made from. charts has the last curves of each question
	// for them, of which there are no more than machines and view.Spans allow.
	queue struct {
		of   *board.Now
		text json.RawMessage
	}
	charts map[chart]curves
}

// New reads the stored state and goes on from there. Nothing happens before [Controller.Serve].
func New(o Options) (*Controller, error) {
	at := o.Now()
	n := &board.Now{Made: at, Started: at, Conf: o.Conf, Version: o.Version, Side: &board.Side{Format: board.SideFormat},
		Live: &board.Live{Agents: map[string]board.Heard{}, Parts: map[string][]view.Part{}, Drives: map[string][]view.Drive{}, Sizes: map[string]int64{}, Held: map[string]board.Held{},
			Speeds: map[board.Way]board.Speed{}, Gauges: map[string]bool{}}}
	c := &Controller{
		o: o, deciding: make(chan func()), reading: make(chan func()), over: make(chan struct{}),
		open: map[*conn]wire.Gate{}, conns: map[*conn]bool{}, made: at, names: map[string]*conn{},
		unsaved: true, // so the first Tick shows whether this folder can be written
		waits:   map[string]map[string]bool{}, oom: map[string]map[string]int64{}, used: map[string]view.Level{}, written: map[string]bool{},
		spans: []*span{{kind: store.Minutes, long: time.Minute}, {kind: store.Quarters, long: 15 * time.Minute}},
		past:  &past{Store: o.Store, runs: map[[2]string][]run{}}, charts: map[chart]curves{},
	}
	if o.Untested != nil {
		var err error
		if n.Untested, err = o.Untested(); err != nil {
			// Nothing is known from before, and to guess could open a machine that nobody has tested.
			return nil, fmt.Errorf("cannot see which machines are untested: %w", err)
		}
	}
	saved, err := o.Store.Load()
	if err == nil && saved != nil {
		err = c.restore(n, saved)
	}
	if errors.Is(err, store.ErrDamaged) && o.NewState {
		o.Log("starting with an empty queue: " + err.Error())
		c.began = " with an empty queue: the stored state was damaged or gone"
		// Somebody may still want to look at what is left of it.
		if err = o.Store.Keep("damaged"); errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		saved, n.Side = nil, &board.Side{Format: board.SideFormat} // a part of it may have been read
	}
	if err != nil {
		return nil, err
	}
	if saved == nil {
		n.State, err = sched.New(c.approved(n))
	} else if saved.Program != o.Version {
		// An older program may not be able to read what this one will write in its place.
		err = o.Store.Keep(cmp.Or(saved.Program, "unknown"))
	}
	if err != nil {
		return nil, err
	}
	if n.Side.Jobs == nil {
		n.Side.Jobs = map[string]board.Extra{}
	}
	n.Clock, c.stored = sched.StartClock(n.State.Now(), at), saved != nil
	if err := c.catchUp(n, saved); err != nil {
		return nil, err
	}
	c.now.Store(n)
	return c, nil
}

// restore reads the two parts of a state. The store only knows that both are there, so what is wrong inside them is found here.
func (c *Controller) restore(n *board.Now, saved *store.Saved) (err error) {
	damaged := func(err error) error {
		return fmt.Errorf("%w: %w; put back a copy (state-<version>.json), or start with an empty queue (--new-state)", store.ErrDamaged, err)
	}
	// The format comes first and alone: in another one a field can have another type, and the state is whole all the same.
	var form struct{ Format int }
	if err := json.Unmarshal(saved.Side, &form); err != nil {
		return damaged(err)
	}
	if form.Format < 1 {
		return damaged(fmt.Errorf("the part of the controller has the format %d", form.Format))
	}
	if form.Format != board.SideFormat {
		return fmt.Errorf("the stored part of the controller has format %d, this program knows %d: start the version that wrote it, or put back a copy of the state from before it", form.Format, board.SideFormat)
	}
	if err := json.Unmarshal(saved.Side, n.Side); err != nil {
		return damaged(err)
	}
	n.State, err = sched.Restore(c.approved(n), saved.Sched)
	if errors.Is(err, sched.ErrDamaged) {
		return damaged(err)
	}
	return err // such as a machine that is gone from the configuration while a job has a seat there
}

// Attach takes a connection from inside this program: that of its own agent. It has the role of an agent for the machine of the
// controller, so its first line is the Hello and not a Gate.
func (c *Controller) Attach(rw io.ReadWriteCloser) {
	c.connect(rw, wire.Gate{Role: wire.Agent, Machine: c.o.Conf.Here})
}
