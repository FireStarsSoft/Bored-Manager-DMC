package read

import (
	"math"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// meter makes a Round from two looks at one kernel. The zero one has not looked yet.
type meter struct {
	last kernel
	at   time.Time
}

// round compares a look with the one before. The containers have no names yet.
func (m *meter) round(k kernel, now time.Time) (Round, error) {
	last, passed := m.last, now.Sub(m.at)
	m.last, m.at = k, now
	all := k.all - last.all
	if last.boot != k.boot || all <= 0 || passed <= 0 {
		return Round{}, ErrFirst
	}
	r := Round{Boot: k.boot, Total: k.total, Used: k.used, Disk: k.disk, TempC: k.temp}
	// The kernel may correct its counts a little, also downwards.
	busy := min(max(0, k.busy-last.busy), all)
	r.Used.CPU = int64(math.Round(float64(busy) / float64(all) * float64(k.total.CPU)))

	use := func(g, before group) view.Amount {
		if before.cpu > g.cpu {
			before.cpu = 0 // it was started again, and counts anew
		}
		// One that was not there before has used everything since then.
		cpu := float64(g.cpu-before.cpu) / 1000 / passed.Seconds()
		return view.Amount{CPU: min(int64(math.Round(cpu)), k.total.CPU), Mem: g.mem}
	}
	for id, g := range k.containers {
		r.Containers = append(r.Containers, Container{ID: id, Running: true, Measured: g.whole, Use: use(g, last.containers[id]), Limit: g.limit, OOM: g.oom})
	}
	for p, g := range k.units {
		r.Units = append(r.Units, Unit{Name: path.Base(p), Use: use(g, last.units[p])})
	}
	slices.SortFunc(r.Units, func(a, b Unit) int { return strings.Compare(a.Name, b.Name) })
	return r, nil
}
