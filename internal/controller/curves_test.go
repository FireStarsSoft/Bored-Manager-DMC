package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/board"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/store"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// How large a disk is, is only shown for an agent that lists no drives. A size that makes no sense is left out, and refuses nothing.
func TestTheSizeOfADisk(t *testing.T) {
	work(t, nil, func(d *desk) {
		a, o := d.agent("lab-1"), d.owner()
		says := func(size int64, drives ...view.Drive) view.Machine {
			t.Helper()
			r := round("lab-1") // 100 GiB are free
			r.Readings[0].DiskSize, r.Readings[0].Drives = size, drives
			a.good(wire.KindReport, r)
			m := o.queue().Machines[3]
			if m.Refused != "" || m.Disk == nil || *m.Disk != 100<<30 {
				t.Errorf("a size of %d: %+v", size, m)
			}
			return m
		}
		free := int64(7)
		for _, c := range []struct {
			said, want int64
			drives     []view.Drive
		}{
			{said: 480 << 30, want: 480 << 30}, {said: 0}, {said: 100 << 30, want: 100 << 30}, {said: 100<<30 - 1}, {said: 480 << 30, want: 480 << 30}, {said: -5},
			{said: 480 << 30, want: 480 << 30}, {said: 480 << 30, drives: []view.Drive{{Name: "home", Size: 9, Free: &free}}},
			{said: 480 << 30, drives: []view.Drive{{Name: "no size"}}}, // a list that makes no sense
		} {
			if m := says(c.said, c.drives...); m.DiskSize != c.want {
				t.Errorf("%d, %v: got %d, want %d", c.said, c.drives, m.DiskSize, c.want)
			}
		}
		// The free space that was read last stays while the machine cannot be read, and so does what it is a part of.
		says(480 << 30)
		r := round()
		r.Troubles = []wire.Trouble{{Machine: "lab-1", Reason: "cannot be read"}}
		a.good(wire.KindReport, r)
		if m := o.queue().Machines[3]; m.Disk == nil || m.DiskSize != 480<<30 {
			t.Errorf("after a trouble: %+v", m)
		}
	})
}

// The lines over time have the lowest free space of each drive, and only of drives that were there.
func TestTheDrivesOverTime(t *testing.T) {
	work(t, nil, func(d *desk) {
		free := func(n int64) *int64 { return &n }
		var win, lab *peer
		say := func(home int64, data view.Drive) {
			r := round("win-1", "win-1/wsl")
			r.Readings[1].DiskSize, r.Readings[1].Disk = 500, 100+home
			win.good(wire.KindReport, r)
			r = round("lab-1")
			r.Readings[0].Drives = []view.Drive{{Name: "home", Kind: "nvme", Size: 90, Free: free(home)}, data, {Name: "never", Kind: "hdd", Gone: true}}
			lab.good(wire.KindReport, r)
			time.Sleep(5 * time.Second)
		}
		time.Sleep(time.Until(time.Now().Truncate(15 * time.Minute).Add(15*time.Minute - time.Second)))
		win, lab = d.agent("win-1"), d.agent("lab-1") // nobody reads linux-1
		for i := range 15 * 12 {                      // a quarter of an hour
			data := view.Drive{Name: "data", Kind: "hdd", Gone: true}
			if i/12 == 1 || i/12 == 3 { // it is there in two of its minutes
				data = view.Drive{Name: "data", Kind: "hdd", Size: 40 + int64(i/12), Free: free(int64(30 - i/12))}
			}
			say(50-int64(i%12), data)
		}
		say(90, view.Drive{Name: "data", Gone: true})
		text := func(l store.Load) string {
			b, err := json.Marshal(l.Drives)
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
		lines := read[store.Load](t, d.files, store.Minutes)
		lines = lines[len(lines)-15:]
		const some, wsl = `{"lab-1":[{"name":"home","size_bytes":90,"free_bytes":39}%s],"win-1/wsl":[{"name":"","size_bytes":500,"free_bytes":139}]}`, "win-1/wsl"
		for i, data := range map[int]string{0: "", 1: `,{"name":"data","size_bytes":41,"free_bytes":29}`, 2: "", 3: `,{"name":"data","size_bytes":43,"free_bytes":27}`, 14: ""} {
			if got, want := text(lines[i]), fmt.Sprintf(some, data); got != want {
				t.Errorf("minute %d: got %s, want\n%s", i, got, want)
			}
			if _, read := lines[i].Machines["win-1"]; !read {
				t.Errorf("minute %d: win-1 said no size, and has no row: %v", i, lines[i].Machines)
			}
		}
		quarters := read[store.Load](t, d.files, store.Quarters)
		if got, want := text(quarters[len(quarters)-1]), fmt.Sprintf(some, `,{"name":"data","size_bytes":43,"free_bytes":27}`); got != want {
			t.Errorf("the quarter: got %s, want\n%s", got, want)
		}
		win.Close()
		lab.Close()
		time.Sleep(3 * time.Minute)
		if err := d.owner().ask(wire.KindRead, wire.Read{What: "curves", Machine: wsl, Span: 3600}); err.Code != 0 {
			t.Errorf("%+v", err)
		}
	})
}

// An agent that sends other names each time, a faulty one or one with a stolen key, makes no line longer than one with the most drives.
func TestDrivesWithOtherNames(t *testing.T) {
	work(t, nil, func(d *desk) {
		time.Sleep(time.Until(time.Now().Truncate(15 * time.Minute).Add(15*time.Minute - time.Second)))
		lab, free := d.agent("lab-1"), int64(7)
		for i := range 15*12 + 1 {
			r := round("lab-1")
			for k := range conf.MostDrives {
				r.Readings[0].Drives = append(r.Readings[0].Drives, view.Drive{Name: fmt.Sprintf("x%d-%d", i, k), Kind: "hdd", Size: 9, Free: &free})
			}
			lab.good(wire.KindReport, r)
			time.Sleep(5 * time.Second)
		}
		for _, kind := range []store.Kind{store.Minutes, store.Quarters} {
			lines := read[store.Load](t, d.files, kind)
			if n := len(lines[len(lines)-1].Drives["lab-1"]); n != conf.MostDrives {
				t.Errorf("%s: a line has %d drives", kind, n)
			}
		}
	})
}

// A drive that gets another size within the time of a line: the newest size less the free space is still the most that was used.
func TestALineWithTwoSizes(t *testing.T) {
	free := func(n int64) *int64 { return &n }
	for want, now := range map[string][]view.Drive{
		"2000 1900": {{Size: 500, Free: free(400)}, {Size: 2000, Free: free(1900)}},
		"2000 1700": {{Size: 500, Free: free(400)}, {Size: 2000, Free: free(1700)}, {Size: 2000, Free: free(1800)}},
		"50 0":      {{Size: 500, Free: free(400)}, {Size: 50, Free: free(30)}},
	} {
		var line []view.Drive
		first := *now[0].Free
		for _, d := range now {
			line = lowest(line, []view.Drive{d})
		}
		if got := fmt.Sprint(line[0].Size, " ", *line[0].Free); got != want || *now[0].Free != first {
			t.Errorf("got %s, want %s; the reading has %d", got, want, *now[0].Free)
		}
	}
}

// counting is a folder that counts how often lines over time are read.
type counting struct {
	*folder
	reads atomic.Int64
	fails atomic.Bool
}

func (c *counting) Each(k store.Kind, from, to time.Time, f func([]byte) error) error {
	if k == store.Minutes || k == store.Quarters {
		c.reads.Add(1)
		if c.fails.Load() {
			return errors.New("no disk")
		}
	}
	return c.folder.Each(k, from, to, f)
}

// All screens together let the files be read once for each step, and each gets the same text.
func TestCurvesAreMadeOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		files := &counting{folder: &folder{}}
		d := start(t, files.folder, func(o *Options) { o.Store = files })
		defer d.close()
		w := d.staff()
		w.pass(3 * time.Minute)
		time.Sleep(time.Until(time.Now().Truncate(time.Hour).Add(time.Hour + 20*time.Second)))
		ask := func(q wire.Read, reads int64) wire.Answer {
			t.Helper()
			p := d.owner() // each time another screen
			defer p.Close()
			q.What = "curves"
			before := files.reads.Load()
			a := p.ask(wire.KindRead, q)
			if got := files.reads.Load() - before; got != reads {
				t.Errorf("%+v: the files were read %d times, want %d", q, got, reads)
			}
			return a
		}
		hour, day := wire.Read{Span: 3600}, wire.Read{Machine: "linux-1", Span: 24 * 3600}
		first := ask(hour, 1)
		var v view.Answer
		if err := json.Unmarshal(first.View, &v); err != nil || first.Code != 0 || len(v.Curves) != 4 || v.Machines != nil || v.Curves[3].Machine != "lab-1" || v.Curves[3].CPU.Total != 16000 {
			t.Fatalf("%v, code %d %s: %+v", err, first.Code, first.Reason, v)
		}
		if again := ask(hour, 0); string(again.View) != string(first.View) {
			t.Errorf("another text:\n%s\n%s", first.View, again.View)
		}
		ask(day, 1)
		ask(wire.Read{Machine: "m3", Span: 24 * 3600}, 0) // the same one
		ask(wire.Read{Machine: "linux-1", Span: 3600}, 1)
		ask(wire.Read{Machine: "win-1", Span: 24 * 3600}, 1)
		if a := ask(wire.Read{Machine: "m9", Span: 3600}, 0); a.Code != codeGone {
			t.Errorf("a machine that is not there: %+v", a)
		}
		if a := ask(wire.Read{Span: 7}, 0); a.Code != codeInvalid || a.Reason == "" {
			t.Errorf("a time that there is not: %+v", a)
		}
		time.Sleep(time.Minute)
		files.fails.Store(true)
		if a := ask(hour, 1); a.Code != codeAway || !strings.Contains(a.Reason, "no disk") {
			t.Errorf("%+v", a)
		}
		ask(day, 0) // a quarter is not over
		files.fails.Store(false)
		if a := ask(hour, 1); a.Code != 0 || string(a.View) == string(first.View) {
			t.Errorf("a minute later: %d, %s", a.Code, a.View)
		}
		ask(hour, 0)
		time.Sleep(15 * time.Minute)
		ask(day, 1)
		if most := len(office().Sched.Machines)*len(view.Spans) + 1; len(d.charts) > most || len(d.charts) != 4 {
			t.Errorf("%d texts are kept", len(d.charts))
		}
	})
}

// house has six machines, as many as an owner of some computers has. The disk of each WSL has no list.
func house() *conf.Machines {
	c := office()
	level := sched.Level{CPU: 2000, Mem: 2 << 30}
	c.Sched.Machines = append(c.Sched.Machines, sched.MachineConfig{Name: "win-2", Reserve: level}, sched.MachineConfig{Name: "win-2/wsl", Parent: "win-2", Reserve: level})
	c.Sched.Runners = append(c.Sched.Runners, sched.RunnerConfig{Name: "win-2", Machine: "win-2", Labels: []string{"windows"}, SSH: "win-2"},
		sched.RunnerConfig{Name: "win-2-wsl", Machine: "win-2/wsl", Labels: []string{"linux", "docker"}, SSH: "win-2"})
	c.Kinds = append(c.Kinds, view.KindWindows, view.KindWSL)
	c.Labels = append(c.Labels, conf.Label{ID: "m5"}, conf.Label{ID: "m6"})
	return c
}

// The answer that every screen gets each second grows only by the size of a disk without a list. The rest is asked for on its own.
func TestTheLiveAnswerStaysSmall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := start(t, &folder{}, func(o *Options) { o.Conf = house() })
		defer d.close()
		free := int64(210 << 30)
		all := map[string]*peer{"win-1": d.agent("win-1"), "win-2": d.agent("win-2"), "linux-1": d.agent("linux-1"), "lab-1": d.agent("lab-1")}
		ask := func(q wire.Read) int {
			o := d.owner()
			defer o.Close()
			return len(o.ask(wire.KindRead, q).View)
		}
		live := func(size int64) (bytes int) {
			for name, a := range all {
				r := round(name)
				r.Readings[0].Drives = []view.Drive{{Name: "home", Kind: "nvme", Size: 930 << 30, Free: &free}, {Name: "data", Kind: "hdd", Size: 930 << 30, Free: &free}}
				if strings.HasPrefix(name, "win") {
					r.Readings = append(r.Readings, round(name+"/wsl").Readings...)
					r.Readings[1].DiskSize = size
				}
				a.good(wire.KindReport, r)
			}
			return ask(wire.Read{What: "queue"})
		}
		before, after := live(0), live(480<<30)
		if grown := after - before; grown != 2*len(`,"disk_size_bytes":515396075520`) {
			t.Errorf("the live answer has %d bytes more: %d, and %d before", grown, after, before)
		}
		for range 13 * 12 * 5 {
			live(480 << 30)
			time.Sleep(5 * time.Second)
		}
		hour := ask(wire.Read{What: "curves", Span: 3600})
		if again := ask(wire.Read{What: "queue"}); again > after+100 || hour > 6*900+1000 {
			t.Errorf("after an hour the live answer has %d bytes, the curves %d", again, hour)
		}
		t.Logf("6 machines: the live answer has %d bytes, and %d before; the last hour of all %d", after, before, hour)
	})
}

// history writes full files: every minute of 14 days and every quarter of 90, of six machines, with some jobs in each line.
func history(b *testing.B, path string, now time.Time) {
	row := func(i, machine int) view.LoadRow {
		n := int64(i*7919+machine*104729) % 9973
		return view.LoadRow{Open: 1, Total: view.Level{CPU: 24000, Mem: 64 << 30, Commit: 112 << 30}, Outside: view.Level{CPU: n, Mem: n << 22, Commit: n << 22}, Held: view.Level{CPU: 8000, Mem: 12 << 30},
			Used: view.Level{CPU: n / 2, Mem: n << 20}, Most: view.Level{CPU: n * 2, Mem: n << 23, Commit: n << 22}, TempC: 50 + float64(n%30)/2}
	}
	put := func(kind store.Kind, layout string, long time.Duration, count int) {
		if err := os.MkdirAll(filepath.Join(path, string(kind)), 0o700); err != nil {
			b.Fatal(err)
		}
		files := map[string][]byte{}
		for i := count; i > 0; i-- {
			at := now.UTC().Truncate(long).Add(-time.Duration(i) * long)
			l := store.Load{Time: at, Machines: map[string]view.LoadRow{}, Jobs: map[string]view.LoadRow{}, Drives: map[string][]view.Drive{}}
			for m, c := range house().Sched.Machines {
				free := int64(i*7919+m) % 9973 << 25
				l.Machines[c.Name] = row(i, m)
				if l.Drives[c.Name] = []view.Drive{{Size: 480 << 30, Free: &free}}; c.Parent == "" {
					l.Drives[c.Name] = []view.Drive{{Name: "home", Size: 930 << 30, Free: &free}, {Name: "data", Size: 930 << 30, Free: &free}}
				}
			}
			for j := range 4 {
				l.Jobs[fmt.Sprint("j", 1000+j+i/60)] = view.LoadRow{Used: row(i, j).Used, Most: row(i, j).Most}
			}
			text, err := json.Marshal(l)
			if err != nil {
				b.Fatal(err)
			}
			name := at.Format(layout)
			files[name] = append(append(files[name], text...), '\n')
		}
		total, lines := 0, count
		for name, text := range files {
			if err := os.WriteFile(filepath.Join(path, string(kind), name+".jsonl"), text, 0o600); err != nil {
				b.Fatal(err)
			}
			total += len(text)
		}
		b.Logf("%s: %d lines of %d bytes, %d KiB in all", kind, lines, total/lines, total>>10)
	}
	put(store.Minutes, time.DateOnly, time.Minute, 14*24*60)
	put(store.Quarters, "2006-01", 15*time.Minute, 90*24*4)
}

// What the goroutine of the read commands does for one screen, with six machines and full files. The first question of each step reads the
// files; the others of that step get the same text.
func BenchmarkRead(b *testing.B) {
	path, now := b.TempDir(), time.Date(2026, 12, 30, 23, 58, 0, 0, time.UTC) // both files are at their longest
	history(b, path, now)
	dir, err := store.Open(path)
	if err != nil {
		b.Fatal(err)
	}
	defer dir.Close()
	c, err := New(Options{Conf: house(), Store: dir, Version: "0.4.0", Now: func() time.Time { return now }, Log: func(string) {}, NewState: true})
	if err != nil {
		b.Fatal(err)
	}
	ask := func(b *testing.B, q wire.Read, fresh bool) {
		body, err := json.Marshal(q)
		if err != nil {
			b.Fatal(err)
		}
		k := &conn{rw: nothing{}, out: make(chan frame, 1), over: make(chan struct{})}
		size := 0
		b.ReportAllocs()
		for b.Loop() {
			if fresh {
				c.queue.of = nil
				clear(c.charts)
			}
			c.look(k, wire.Line{Kind: wire.KindRead, N: 1, Body: body})
			f := <-k.out
			k.bytes.Store(0)
			size = len(f.line)
		}
		if size < 1000 {
			b.Fatal("the answer is only so long: ", size)
		}
		b.ReportMetric(float64(size), "B/answer")
	}
	b.Run("queue", func(b *testing.B) { ask(b, wire.Read{What: "queue"}, true) })
	b.Run("the last hour of all", func(b *testing.B) { ask(b, wire.Read{What: "curves", Span: 3600}, true) })
	b.Run("the same again", func(b *testing.B) { ask(b, wire.Read{What: "curves", Span: 3600}, false) })
	for _, s := range view.Spans {
		b.Run(fmt.Sprint("one machine over ", time.Duration(s.Long)*time.Second), func(b *testing.B) {
			ask(b, wire.Read{What: "curves", Machine: "linux-1", Span: s.Long}, true)
		})
	}
}

// nothing is the other end of a connection that nobody uses.
type nothing struct{ io.ReadWriter }

func (nothing) Close() error { return nil }

// A Course decides by itself what an answer is kept for, so two moments of one minute are the same one.
func TestACourseStaysForAMinute(t *testing.T) {
	c, err := New(Options{Conf: office(), Store: &folder{}, Version: "0.4.0", Now: time.Now, Log: func(string) {}})
	if err != nil {
		t.Fatal(err)
	}
	n := *c.now.Load()
	at := func(s string) board.Course {
		t.Helper()
		if n.Made, err = time.Parse(time.TimeOnly, s); err != nil {
			t.Fatal(err)
		}
		got, err := board.CourseOf(&n, wire.Read{What: "curves", Span: 3600})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if a, b, later := at("10:02:10"), at("10:03:09"), at("10:03:10"); !reflect.DeepEqual(a, b) || b == later || later.End.Sub(a.End) != time.Minute {
		t.Errorf("%+v, %+v, %+v", a, b, later)
	}
}
