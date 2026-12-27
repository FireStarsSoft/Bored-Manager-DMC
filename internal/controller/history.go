package controller

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/board"
	"github.com/FireStarsSoft/DevMachinesController/internal/sched"
	"github.com/FireStarsSoft/DevMachinesController/internal/store"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

const (
	kept     = 90 * 24 * time.Hour // the history goes back so far
	lastRuns = 5                   // so many earlier runs tell how much a work uses and how long it takes
	mostOwed = 1000                // lines that wait for a disk that takes them
)

// ---- writing ----

// owe adds lines for the history. They wait for [Controller.settle].
func (c *Controller) owe(lines ...store.Event) {
	c.owed = append(c.owed, lines...)
	c.owed = c.owed[max(0, len(c.owed)-mostOwed):]
}

// add writes lines, and says when that does not go. Nothing depends on them, so everything else goes on.
func (c *Controller) add(k store.Kind, at time.Time, lines ...any) error {
	err, text := c.o.Store.Add(k, at, lines...), ""
	if err != nil {
		text = "cannot write the history: " + err.Error()
	}
	if text != "" && text != c.silent {
		c.o.Log(text)
	}
	c.silent = text
	return err
}

// writes tells whether there is a disk for lines. Before the first state is stored there must be none: a folder with lines and without a
// state is one that has lost it.
func (c *Controller) writes() bool { return c.stored && !c.full && c.failed == "" }

// settle writes the lines that are owed: what has happened, and each job that has ended. What cannot be written now is tried again
// with the next event. A job stays in the Side until its line is written, so that one is not lost with a restart either.
func (c *Controller) settle() {
	if !c.writes() {
		return
	}
	for len(c.owed) > 0 {
		day := func(e store.Event) string { return e.Time.UTC().Format(time.DateOnly) } // there is a file for each
		var lines []any
		for _, e := range c.owed {
			if day(e) != day(c.owed[0]) {
				break
			}
			lines = append(lines, e)
		}
		if c.add(store.Events, c.owed[0].Time, lines...) != nil {
			return
		}
		c.owed = c.owed[len(lines):]
	}
	c.owed = nil
	n := c.now.Load()
	for len(c.lines) > 0 {
		id := c.lines[0]
		if j, known := board.Job(n, id); known { // or package sched has forgotten it: it could not be written for days
			for _, m := range n.Side.Jobs[id].Moments {
				m.Time = m.Time.Truncate(time.Second)
				j.Moments = append(j.Moments, m)
			}
			if c.add(store.Jobs, j.Ended, j) != nil {
				return
			}
		}
		c.written[id] = true
		c.lines = c.lines[1:]
	}
}

// ---- reading ----

// past is the history for package board: the lines in the files, and in memory what is asked for again and again. Both goroutines of the
// controller use it, the loop to add what has ended.
type past struct {
	Store
	mu   sync.Mutex
	runs map[[2]string][]run // by project and name, in the order in which they ended; guarded by mu
}

// run is what stays known of an ended job that was started.
type run struct {
	id     string
	ended  time.Time
	result string
	ran    int64
	asked  view.Amount
	peak   view.Amount
}

// add takes in a job that has ended. One with the same ID, from before a step back to an older state, goes.
func (p *past) add(j view.Job) {
	if j.Started.IsZero() {
		return
	}
	r := run{id: j.ID, ended: j.Ended, result: j.Result, ran: j.Ran, asked: j.Asked}
	if j.Peak != nil {
		r.peak = *j.Peak
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	key := [2]string{j.Project, j.Name}
	runs := slices.DeleteFunc(slices.Clone(p.runs[key]), func(o run) bool { return o.id == j.ID })
	p.runs[key] = append(runs, r)
}

// prune forgets what is too old.
func (p *past) prune(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, runs := range p.runs {
		runs = slices.DeleteFunc(slices.Clone(runs), func(r run) bool { return r.ended.Before(now.Add(-kept)) })
		if p.runs[key] = runs; len(runs) == 0 {
			delete(p.runs, key)
		}
	}
}

// Work sums up the earlier runs of one work.
func (p *past) Work(project, name string) (view.Work, bool) {
	p.mu.Lock()
	runs := p.runs[[2]string{project, name}] // never changed in place
	p.mu.Unlock()
	w := view.Work{Project: project, Name: name, Runs: len(runs)}
	if len(runs) == 0 {
		return w, false
	}
	w.Asked = runs[len(runs)-1].asked
	var measured int
	var long []int64
	for _, r := range slices.Backward(runs) {
		switch r.result {
		case view.ResultFailed:
			w.Failed++
		case view.ResultLost:
			w.Lost++
		}
		if r.peak != (view.Amount{}) && measured < lastRuns {
			measured++
			w.Peak = view.Amount{CPU: max(w.Peak.CPU, r.peak.CPU), Mem: max(w.Peak.Mem, r.peak.Mem)}
		}
		// The others were ended by something else, so their time says nothing about the work.
		if slices.Contains([]string{view.ResultFinished, view.ResultFailed, view.ResultReleased}, r.result) && len(long) < lastRuns {
			long = append(long, r.ran)
		}
	}
	if len(long) > 0 {
		slices.Sort(long)
		w.Shortest, w.Longest = long[0], long[len(long)-1]
		w.Median = (long[(len(long)-1)/2] + long[len(long)/2]) / 2
	}
	return w, true
}

// recall reads the history at the start. It returns the highest number of a job in it, and when each job ended by its last line. since is
// when the state was written: only what came after it can have a number that the state does not know.
func (p *past) recall(now, since time.Time) (highest int64, ended map[string]time.Time, err error) {
	seen := func(id string) { highest = max(highest, number(id)) }
	jobs := map[string]view.Job{}
	// A clock that was set back must hide nothing.
	end := now.AddDate(1, 0, 0)
	err = p.Each(store.Jobs, now.Add(-kept), end, func(line []byte) error {
		var j view.Job
		if json.Unmarshal(line, &j) == nil { // one bad line does not hide the others
			seen(j.ID)
			j.Moments, j.Choices, j.Notices, j.Description = nil, nil, nil, ""
			jobs[j.ID] = j
		}
		return nil
	})
	events := func(line []byte) error {
		var e store.Event
		if json.Unmarshal(line, &e) == nil {
			seen(e.Job)
		}
		return nil
	}
	loads := func(line []byte) error {
		var l struct {
			Jobs map[string]json.RawMessage `json:"jobs"`
		}
		if json.Unmarshal(line, &l) == nil {
			for id := range l.Jobs {
				seen(id)
			}
		}
		return nil
	}
	err = errors.Join(err, p.Each(store.Events, since, end, events), p.Each(store.Minutes, since, end, loads), p.Each(store.Quarters, since, end, loads))
	if err != nil {
		return 0, nil, fmt.Errorf("cannot read the history, which knows the IDs that were given: %w", err)
	}
	ended = map[string]time.Time{}
	list := make([]view.Job, 0, len(jobs))
	for id, j := range jobs {
		ended[id] = j.Ended
		list = append(list, j)
	}
	slices.SortFunc(list, func(a, b view.Job) int {
		return cmp.Or(a.Ended.Compare(b.Ended), cmp.Compare(number(a.ID), number(b.ID)))
	})
	for _, j := range list {
		p.add(j)
	}
	return highest, ended, nil
}

// number is the number in an ID such as j142, or 0.
func number(id string) int64 {
	digits, _ := strings.CutPrefix(id, "j")
	n, err := strconv.ParseInt(digits, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// catchUp finds what the state and the history do not both know: the highest number, and ended jobs whose line is missing, because the
// controller stopped before it could write them.
func (c *Controller) catchUp(n *board.Now, saved *store.Saved) error {
	since := n.Made.Add(-kept)
	if saved != nil && saved.Time.Add(-24*time.Hour).After(since) {
		since = saved.Time.Add(-24 * time.Hour)
	}
	highest, ended, err := c.past.recall(n.Made, since)
	if err != nil {
		return err
	}
	n.State = n.State.SkipTo(highest)
	for id := range n.Side.Jobs {
		j, known := board.Job(n, id)
		switch at, written := ended[id]; {
		case known && j.Phase != view.PhaseEnded:
		case known && !(written && at.Equal(j.Ended)):
			c.past.add(j)
			c.lines = append(c.lines, id)
		default:
			c.written[id] = true
		}
	}
	slices.SortFunc(c.lines, func(a, b string) int { return cmp.Compare(number(a), number(b)) })
	for _, j := range n.State.Jobs() {
		if j.Machine != "" && j.Phase != sched.PhaseEnded {
			c.seated = append(c.seated, j.ID)
		}
	}
	return nil
}
