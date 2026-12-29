package sched

import "testing"

// The one inside can stand before the one around it.
func TestTakesJobs(t *testing.T) {
	c := Config{Machines: []MachineConfig{{Name: "c", Parent: "b"}, {Name: "b", Parent: "a"}, {Name: "a"}, {Name: "d"}}, Runners: []RunnerConfig{{Machine: "c"}}}
	for name, want := range map[string]bool{"a": true, "b": true, "c": true, "d": false} {
		if c.TakesJobs(name) != want {
			t.Errorf("%s: %v", name, !want)
		}
	}
}
