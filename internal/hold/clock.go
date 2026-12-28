package hold

import (
	"errors"
	"slices"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
)

// watch suspends the command when nobody was connected for long enough, and ends it when it was suspended for long enough.
func (h *holder) watch() {
	t := time.NewTicker(h.o.Times.Look)
	defer t.Stop()
	for {
		select {
		case <-t.C:
		case <-h.kick:
		}
		h.mu.Lock()
		over := h.exited
		h.mu.Unlock()
		if over {
			return
		}
		if h.look() {
			h.stop() // as somebody would who does not want it any more
			return
		}
	}
}

// look does what is due. true: the command has to end. The lock is held all the time, so nobody can connect in the middle of it.
func (h *holder) look() (end bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.line != nil || h.exited || h.st.Stops > 0 {
		return false
	}
	h.read()
	now := clock()
	due := h.times.Suspend != conf.Never && now-h.heard >= h.times.Suspend
	switch {
	case h.frozen && !due: // agent.toml has another time now
		h.wake()
	case h.frozen:
		if h.times.End != conf.Never && now-h.since >= h.times.End && now-h.endAt >= h.o.Times.Sure {
			h.st.Limit = max(1, int64(h.times.End/time.Second))
			return true
		}
	case due && now >= h.next:
		h.suspend(now)
	}
	return false
}

// read takes the times from agent.toml. With a slip in the file the ones before go on: it must not end a job. Nor must a file that is
// empty or away for a moment, while somebody saves it: so a new time for the end counts only when it has stood there for Times.Sure.
func (h *holder) read() {
	t, _, err := conf.LoadJobTimes(h.o.Config)
	why := ""
	if err != nil {
		why = err.Error()
	} else {
		if t.End != h.times.End {
			h.endAt = clock()
		}
		h.times = t
	}
	if why != h.st.Times {
		h.st.Times = why
		h.tell()
	}
}

// goesOn tells whether something in the tree has its real work elsewhere. When the system does not say, there may be.
func (h *holder) goesOn() bool {
	names, err := h.tree.names()
	return err != nil || slices.ContainsFunc(names, isOutside)
}

// suspend stops every process. The names are looked at once more when nothing can start a program any more.
func (h *holder) suspend(now time.Duration) {
	h.next = now + h.o.Times.Inside
	if h.goesOn() {
		return
	}
	if err := h.tree.freeze(true); err != nil {
		if errors.Is(err, errFirm) && h.st.Firm == "" {
			h.st.Firm = err.Error()
			h.tell()
		}
		return
	}
	if h.goesOn() {
		h.tree.freeze(false)
		return
	}
	h.frozen, h.since = true, now
	h.note(suspended) // only for those who look: without it everything goes on
}

// wake lets the command go on, and returns for how long it was suspended. It is called with mu held.
func (h *holder) wake() time.Duration {
	if !h.frozen {
		return 0
	}
	h.tree.freeze(false)
	h.frozen, h.next = false, 0
	if !h.done { // it can end while it is suspended, when something kills it
		h.note(running)
	}
	return clock() - h.since
}
