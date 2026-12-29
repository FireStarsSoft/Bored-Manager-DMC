package read

import (
	"math"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// meter makes a Round from two looks at one kernel. The zero one has not looked yet.
//
// The one that a look is compared with is the newest that is old enough, or the oldest that there is. So a short burst does not look
// like more use only because somebody looks more often: the peak of a job, and whether it gets a limit, come from these numbers.
type meter struct {
	looks []look // the oldest first
}

type look struct {
	kernel
	at time.Time
}

// round compares a look with an earlier one. The containers have no names yet. Until the first look is old enough there is no round, as
// with slow ones: what a job uses would be too high after a burst, or too low beside what the machine uses. Of two looks that are not
// much closer than usual there is one: with the next, the machine could have been silent for too long. All its containers are new.
func (m *meter) round(k kernel, now time.Time) (Round, error) {
	if n := len(m.looks); n > 0 && (m.looks[n-1].boot != k.boot || k.all <= m.looks[n-1].all || !now.After(m.looks[n-1].at)) {
		m.looks = nil // a restart, or no time between the two
	}
	for len(m.looks) > 1 && now.Sub(m.looks[1].at) >= Usual-Jitter {
		m.looks = m.looks[1:]
	}
	m.looks = append(m.looks, look{k, now})
	last := m.looks[0]
	passed, all := now.Sub(last.at), k.all-last.all
	if passed < Usual-Jitter && (len(m.looks) != 2 || passed < Usual*7/10) {
		return Round{}, ErrFirst
	}
	r := Round{Boot: k.boot, Total: k.total, Used: k.used, Disk: k.disk, DiskSize: k.size, Drives: k.drives, TempC: k.temp}
	// The kernel may correct its counts a little, also downwards.
	busy := min(max(0, k.busy-last.busy), all)
	r.Used.CPU = int64(math.Round(float64(busy) / float64(all) * float64(k.total.CPU)))

	use := func(of func(kernel) map[string]group, id string, g group) view.Amount {
		// One that was not there before has used everything since then.
		sum, before := int64(0), of(last.kernel)[id].cpu
		for _, l := range m.looks[1:] {
			now, there := of(l.kernel)[id]
			if !there {
				continue
			}
			if before > now.cpu {
				before = 0 // it was started again, and counts anew
			}
			sum, before = sum+now.cpu-before, now.cpu
		}
		cpu := float64(sum) / 1000 / passed.Seconds()
		return view.Amount{CPU: min(int64(math.Round(cpu)), k.total.CPU), Mem: g.mem}
	}
	containers, units := func(k kernel) map[string]group { return k.containers }, func(k kernel) map[string]group { return k.units }
	for id, g := range k.containers {
		_, old := last.containers[id]
		r.Containers = append(r.Containers, Container{ID: id, Running: true, New: !old || passed < Usual-Jitter, Measured: g.whole, Use: use(containers, id, g), Limit: g.limit, OOM: g.oom})
	}
	for p, g := range k.units {
		r.Units = append(r.Units, Unit{Name: path.Base(p), Use: use(units, p, g)})
	}
	slices.SortFunc(r.Units, func(a, b Unit) int { return strings.Compare(a.Name, b.Name) })
	return r, nil
}
