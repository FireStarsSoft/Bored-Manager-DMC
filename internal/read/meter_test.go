package read

import (
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// A burst of half a second is the same small part of 5 seconds, however often somebody looks: the peak of a job follows from it.
func TestABurstCountsTheSameInFastRounds(t *testing.T) {
	for _, every := range []time.Duration{100 * time.Millisecond, time.Second, 5 * time.Second} {
		var m meter
		start, most := time.Unix(0, 0), int64(0)
		for at := time.Duration(0); at <= 20*time.Second; at += every {
			burst := min(max(at-10*time.Second, 0), 500*time.Millisecond) // 4 threads from the 10th second on
			k := kernel{boot: "b", all: at.Milliseconds() * 8, busy: burst.Milliseconds() * 4, total: view.Level{CPU: 8000},
				containers: map[string]group{"a": {cpu: burst.Microseconds() * 4}}}
			r, err := m.round(k, start.Add(at))
			if (err != nil) != (at < Usual-Jitter) {
				t.Fatalf("every %s, at %s: %v", every, at, err)
			}
			if err != nil {
				continue
			}
			most = max(most, r.Containers[0].Use.CPU)
			if d := r.Used.CPU - r.Containers[0].Use.CPU; d < -1 || d > 1 {
				t.Errorf("every %s, at %s: the machine uses %d, its only container %d", every, at, r.Used.CPU, r.Containers[0].Use.CPU)
			}
		}
		if most < 390 || most > 450 { // 2 seconds of a thread in 5, or a little less
			t.Errorf("every %s: the peak is %d", every, most)
		}
	}
}

// Before 5 seconds have been seen there is no round: a burst would be the peak of its job, or count for the machine and not for the job.
func TestABurstRightAfterTheStart(t *testing.T) {
	for _, every := range []time.Duration{100 * time.Millisecond, time.Second, 5 * time.Second} {
		var m meter
		most := int64(0)
		for at := time.Duration(0); at <= 10*time.Second; at += every {
			burst := min(at, 500*time.Millisecond) // 4 threads from the first look on
			use := map[string]group{"a": {cpu: burst.Microseconds() * 4}}
			r, err := m.round(kernel{boot: "b", all: at.Milliseconds() * 8, busy: burst.Milliseconds() * 4, total: view.Level{CPU: 8000}, containers: use, units: use}, time.Unix(0, 0).Add(at))
			if (err != nil) != (at < Usual-Jitter) {
				t.Fatalf("every %s, at %s: %v", every, at, err)
			}
			if err != nil {
				continue
			}
			if d := r.Used.CPU - r.Containers[0].Use.CPU; d < -1 || d > 1 {
				t.Errorf("every %s, at %s: the machine uses %d, its only container %d", every, at, r.Used.CPU, r.Containers[0].Use.CPU)
			}
			if r.Units[0].Use != r.Containers[0].Use {
				t.Errorf("every %s, at %s: %+v and %+v", every, at, r.Units[0].Use, r.Containers[0].Use)
			}
			most = max(most, r.Containers[0].Use.CPU)
		}
		if most < 390 || most > 450 { // 2 seconds of a thread in 5, or a little less
			t.Errorf("every %s: the peak is %d", every, most)
		}
	}
}

// After a look that failed, a machine is read again within the 15 seconds after which it counts as silent.
func TestTheGapAfterAFailedLook(t *testing.T) {
	for every := 100 * time.Millisecond; every <= 5*time.Second; every += 100 * time.Millisecond {
		var m meter
		last, longest := time.Duration(0), time.Duration(0)
		for n := range int(60 * time.Second / every) {
			at := time.Duration(n) * every
			if n == int(30*time.Second/every) {
				m = meter{} // what a reader does then
				continue
			}
			if _, err := m.round(kernel{boot: "b", all: at.Milliseconds() * 8, total: view.Level{CPU: 8000}}, time.Unix(0, 0).Add(at)); err == nil {
				if last > 0 {
					longest = max(longest, at-last)
				}
				last = at
			}
		}
		if longest > 15*time.Second {
			t.Errorf("every %s: %s", every, longest)
		}
	}
}

// At a few rates the first round covers less than 5 seconds. A burst counts for more there, but not for much more, and no container gets
// a CPU limit from it.
func TestAShortFirstRound(t *testing.T) {
	for every := 100 * time.Millisecond; every <= 5*time.Second; every += 100 * time.Millisecond {
		var m meter
		for at := time.Duration(0); at <= 10*time.Second; at += every {
			burst := min(at, 2500*time.Millisecond) // 4 threads from the first look on
			r, err := m.round(kernel{boot: "b", all: at.Milliseconds() * 8, total: view.Level{CPU: 8000},
				containers: map[string]group{"a": {cpu: burst.Microseconds() * 4}}}, time.Unix(0, 0).Add(at))
			if err != nil {
				continue
			}
			c := r.Containers[0]
			if short := at < Usual-Jitter; c.New != short || !short && c.Use.CPU > 2250 || c.Use.CPU > 2900 {
				t.Errorf("every %s, at %s: %+v", every, at, c)
			}
		}
	}
}

// A container is new until 5 seconds of it have been seen: before that its use looks smaller than it is.
func TestHowLongAContainerIsNew(t *testing.T) {
	for _, every := range []time.Duration{100 * time.Millisecond, time.Second, 5 * time.Second} {
		var m meter
		for at := time.Duration(0); at <= 25*time.Second; at += every {
			k := kernel{boot: "b", all: at.Milliseconds() * 8, total: view.Level{CPU: 8000}, containers: map[string]group{}}
			if at >= 10*time.Second { // 6 threads from the 10th second on
				k.containers["a"] = group{cpu: (at - 10*time.Second).Microseconds() * 6}
			}
			r, err := m.round(k, time.Unix(0, 0).Add(at))
			if err != nil || len(r.Containers) == 0 {
				continue
			}
			if c := r.Containers[0]; c.New != (at-10*time.Second < Usual-Jitter) || !c.New && c.Use.CPU != 6000 {
				t.Errorf("every %s, at %s: %+v", every, at, c)
			}
		}
	}
}

// One that is started again in the window counts with both parts, and one that could not be read once is not counted twice.
func TestCountsThatBeginAgain(t *testing.T) {
	var m meter
	var got int64
	for i, cpu := range []int64{1000000, 2000000, -1, 3000000, 500000} {
		k := kernel{boot: "b", all: int64(i+1) * 8000, total: view.Level{CPU: 8000}, containers: map[string]group{}}
		if cpu >= 0 {
			k.containers["a"] = group{cpu: cpu}
		}
		if r, err := m.round(k, time.Unix(0, 0).Add(time.Duration(i)*Usual/4)); err == nil && len(r.Containers) == 1 {
			got = r.Containers[0].Use.CPU
		}
	}
	if got != 500 { // 2.5 seconds, in the usual 5
		t.Errorf("CPU %d", got)
	}
}
