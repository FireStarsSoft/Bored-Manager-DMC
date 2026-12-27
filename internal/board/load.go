package board

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/store"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

const (
	mostRows    = 1500
	minute      = 60
	quarter     = 900
	minutesKept = 14 * 24 * time.Hour
)

// machineLoad gives a line over time for each machine that has one.
func machineLoad(n *Now, p Past, from, to time.Time) ([]view.Load, error) {
	step, rows, err := loads(n, p, from, to, func(l store.Load) map[string]view.LoadRow { return l.Machines })
	out := []view.Load{}
	for _, m := range n.Conf.Sched.Machines {
		if r := rows[m.Name]; r != nil {
			out = append(out, view.Load{Machine: m.Name, Step: step, Rows: r})
		}
	}
	return out, err
}

// jobLoad gives the line of one job, from its seat to its end.
func jobLoad(n *Now, p Past, j *view.Job) ([]view.Load, error) {
	if j.Granted.IsZero() {
		return []view.Load{}, nil
	}
	to := n.Made
	if !j.Ended.IsZero() {
		to = j.Ended
	}
	step, rows, err := loads(n, p, j.Granted, to, func(l store.Load) map[string]view.LoadRow {
		if r, seen := l.Jobs[j.ID]; seen {
			return map[string]view.LoadRow{j.ID: r}
		}
		return nil
	})
	if rows[j.ID] == nil {
		return []view.Load{}, err
	}
	return []view.Load{{Job: j.ID, Step: step, Rows: rows[j.ID]}}, err
}

// stride chooses the length of the steps, in seconds, and where to find them.
func stride(made, from, to time.Time) (store.Kind, int64) {
	fits := func(step int64) bool { return (to.Unix()-start(from, step)+step-1)/step <= mostRows }
	if fits(minute) && !from.Before(made.Add(-minutesKept)) {
		return store.Minutes, minute
	}
	step := int64(quarter)
	for !fits(step) {
		step += quarter
	}
	return store.Quarters, step
}

// start is the beginning of the step in which t lies.
func start(t time.Time, step int64) int64 { return t.Unix() - t.Unix()%step }

// sum adds up the rows of one step.
type sum struct {
	count int64
	row   view.LoadRow
}

// loads reads the rows between two times, by name. Several that fall into one step become one row. A step of which nothing is known
// has no row.
func loads(n *Now, p Past, from, to time.Time, of func(store.Load) map[string]view.LoadRow) (int64, map[string][]view.LoadRow, error) {
	kind, step := stride(n.Made, from, to)
	first := time.Unix(start(from, step), 0)
	sums := map[string]map[int64]*sum{}
	err := p.Each(kind, first, to, func(line []byte) error {
		var l store.Load
		if json.Unmarshal(line, &l) != nil || l.Time.Before(first) || !l.Time.Before(to) {
			return nil
		}
		for name, r := range of(l) {
			if sums[name] == nil {
				sums[name] = map[int64]*sum{}
			}
			at := start(l.Time, step)
			if sums[name][at] == nil {
				sums[name][at] = &sum{}
			}
			sums[name][at].add(r)
		}
		return nil
	})
	if err != nil {
		return 0, nil, fmt.Errorf("cannot read the load: %w", err)
	}
	out := map[string][]view.LoadRow{}
	for name, steps := range sums {
		for _, at := range slices.Sorted(maps.Keys(steps)) {
			r := steps[at].mean()
			r.Time = time.Unix(at, 0).UTC()
			out[name] = append(out[name], r)
		}
	}
	return step, out, nil
}

func (s *sum) add(r view.LoadRow) {
	s.count++
	t := &s.row
	t.Open += r.Open
	t.Outside, t.Held, t.Used = plus(t.Outside, r.Outside), plus(t.Held, r.Held), plus(t.Used, r.Used)
	t.Total = r.Total // the newest
	t.Most = view.Level{CPU: max(t.Most.CPU, r.Most.CPU), Mem: max(t.Most.Mem, r.Most.Mem), Commit: max(t.Most.Commit, r.Most.Commit)}
	t.TempC = max(t.TempC, r.TempC)
}

func (s *sum) mean() view.LoadRow {
	r := s.row
	r.Open = math.Round(r.Open/float64(s.count)*1000) / 1000 // more digits only make the answer longer
	for _, l := range []*view.Level{&r.Outside, &r.Held, &r.Used} {
		l.CPU, l.Mem, l.Commit = l.CPU/s.count, l.Mem/s.count, l.Commit/s.count
	}
	return r
}

func plus(a, b view.Level) view.Level {
	return view.Level{CPU: a.CPU + b.CPU, Mem: a.Mem + b.Mem, Commit: a.Commit + b.Commit}
}
