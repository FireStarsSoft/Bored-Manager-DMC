package sched

import (
	"fmt"
	"testing"
	"time"
)

// What one report costs when the windows of outside load (5 minutes) and of the largest room (30 minutes) are full. A state keeps one
// sample of each reading in them, so that depends on how often the agents report.
func BenchmarkReportWithFullWindows(b *testing.B) {
	for _, every := range []time.Duration{5 * time.Second, time.Second, 100 * time.Millisecond} {
		b.Run(every.String(), func(b *testing.B) {
			c := desktop()
			c.cfg.Times = DefaultTimes()
			s, err := New(c.cfg)
			if err != nil {
				b.Fatal(err)
			}
			now := epoch
			report := func() {
				now = now.Add(every)
				r := Report{Machine: "win-1", NewConnection: now == epoch.Add(every)}
				for i, name := range []string{"win-1", "win-1/wsl"} {
					total := c.sites[name].total
					load := Level{CPU: Thread + int64(now/Point(every))%7, Mem: 2 * GiB, Commit: int64(1-i) * 2 * GiB}
					r.Readings = append(r.Readings, Reading{Machine: name, Boot: name, Total: total, Used: load, FreeDisk: 100 * GiB, TempC: 50})
				}
				s, _ = s.Apply(now, r)
			}
			for range c.cfg.Times.DoorWindow / every {
				report()
			}
			if s.shut(0) != nil || len(s.machines[0].rooms) < int(c.cfg.Times.DoorWindow/every) {
				b.Fatal(fmt.Sprint("the machine is closed, or its windows are not full: ", s.shut(0)))
			}
			b.ReportAllocs()
			for b.Loop() {
				report()
			}
		})
	}
}
