package board

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/sched"
	"github.com/FireStarsSoft/DevMachinesController/internal/store"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// So much stands in one answer, which must stay below wire.MostAnswer.
const (
	usualPage = 50
	mostPage  = 200
	mostWorks = 200
	// So many jobs that wait get Choices and HoldsUp. Both take more room and time for each job further back; without them 1,000 jobs
	// with the longest texts fit.
	mostChoices = 100
)

// record is an ended job with only what is needed to find it. The rest is read when it is on the page.
type record struct {
	ID      string    `json:"id"`
	Project string    `json:"project"`
	Name    string    `json:"name"`
	Ended   time.Time `json:"ended"`

	line []byte // of the history; nil: only the state has the job
}

func (r record) job(n *Now) (view.Job, error) {
	if r.line == nil {
		j, _ := Job(n, r.ID)
		return j, nil
	}
	var j view.Job
	err := json.Unmarshal(r.line, &j)
	return j, err
}

// ended returns the jobs that ended since from, the newest first. only names a single one; empty: all.
//
// The history has them all, except those whose line could not be written yet, so the state is asked too. An ID can be in the history
// twice, or be there and still be alive, after somebody went back to an older state. The last line counts, and the state more than
// any line as long as the Side has the job, because it does until the line is written.
func ended(n *Now, p Past, from time.Time, only string) ([]record, error) {
	alive, state := map[string]bool{}, map[string]record{}
	for _, j := range n.State.Jobs() {
		if j.Phase != sched.PhaseEnded {
			alive[j.ID] = true
		} else if only == "" || only == j.ID {
			state[j.ID] = record{ID: j.ID, Project: j.Project, Name: j.Name, Ended: n.when(j.ID, view.PhaseEnded, j.Ended)}
		}
	}
	found := map[string]record{}
	mark := []byte(`"id":"` + only + `"`) // in a text the quotes would be escaped, so only its own lines have this
	err := p.Each(store.Jobs, day(from), n.Made, func(line []byte) error {
		if only != "" && !bytes.Contains(line, mark) {
			return nil
		}
		var r record
		if json.Unmarshal(line, &r) != nil || alive[r.ID] {
			return nil // one bad line does not hide the others; see also page
		}
		r.line = bytes.Clone(line)
		found[r.ID] = r
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("cannot read the history: %w", err)
	}
	for id, r := range state {
		_, unwritten := n.Side.Jobs[id]
		if _, written := found[id]; unwritten || !written {
			found[id] = r
		}
	}
	var out []record
	for _, r := range found {
		if !r.Ended.Before(day(from)) {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b record) int {
		return cmp.Or(b.Ended.Compare(a.Ended), cmp.Compare(len(b.ID), len(a.ID)), cmp.Compare(b.ID, a.ID)) // j100 is newer than j99
	})
	return out, nil
}

// page fills in the part of the ended jobs that was asked for. A job whose line is damaged in the rest is counted and left out.
func page(a *view.Answer, n *Now, all []record, q wire.Read) error {
	a.Ended, a.EndedCount = []view.Job{}, len(all)
	if q.Before != "" {
		i := slices.IndexFunc(all, func(r record) bool { return r.ID == q.Before })
		if i < 0 {
			return &Refused{sched.CodeInvalid, fmt.Sprintf("%q is not in this list (any more): start again without --before", q.Before)}
		}
		all = all[i+1:]
	}
	size := usualPage
	if q.Limit > 0 {
		size = min(q.Limit, mostPage)
	}
	if len(all) > size {
		all = all[:size]
		a.Next = all[size-1].ID
	}
	for _, r := range all {
		j, err := r.job(n)
		if err != nil {
			continue
		}
		j.Moments = nil
		a.Ended = append(a.Ended, j)
	}
	return nil
}

// works sums up the works of these jobs, the one that ran last first.
func works(p Past, all []record) []view.Work {
	out, seen := []view.Work{}, map[[2]string]bool{}
	for _, r := range all {
		key := [2]string{r.Project, r.Name}
		if seen[key] || len(out) == mostWorks {
			continue
		}
		seen[key] = true
		if w, known := p.Work(r.Project, r.Name); known {
			out = append(out, w)
		}
	}
	return out
}

// moments returns the last steps of a job: from the Side, or from the events when it is over and the Side has forgotten it.
func moments(n *Now, p Past, j *view.Job) ([]view.Moment, error) {
	steps := n.Side.Jobs[j.ID].Moments
	if len(steps) == 0 && j.Phase == view.PhaseEnded {
		steps = j.Moments
	}
	if len(steps) == 0 && j.Phase == view.PhaseEnded {
		err := p.Each(store.Events, j.Arrived, j.Ended.Add(time.Second), func(line []byte) error {
			var e store.Event
			if json.Unmarshal(line, &e) == nil && e.Job == j.ID && e.What != "drop" { // that is the command; the step after it is ended
				steps = append(steps, view.Moment{Time: e.Time, What: e.What, Text: e.Text})
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("cannot read the events: %w", err)
		}
	}
	out := []view.Moment{}
	for _, m := range Shorten(steps) {
		m.Time = day(m.Time)
		out = append(out, m)
	}
	return out, nil
}
