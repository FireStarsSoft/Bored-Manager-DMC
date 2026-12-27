package board

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/sched"
	"github.com/FireStarsSoft/DevMachinesController/internal/store"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// over is a line of the history: a job that ended so long ago.
func over(id, project, name string, ago time.Duration) view.Job {
	end := morning.Add(-ago)
	return view.Job{ID: id, Project: project, Name: name, Phase: "ended", Result: "finished", Arrived: end.Add(-3 * time.Minute), Granted: end.Add(-2 * time.Minute), Started: end.Add(-2 * time.Minute), Ended: end}
}

func listed(a *view.Answer) string {
	var ids []string
	for _, j := range a.Ended {
		ids = append(ids, j.ID)
	}
	return fmt.Sprintf("%s of %d, next %q", strings.Join(ids, " "), a.EndedCount, a.Next)
}

func TestPages(t *testing.T) {
	d := open(t, office(), morning)
	day := 24 * time.Hour
	p := past{lines: map[store.Kind][]any{store.Jobs: {
		over("j1", "shop", "unit", 100*day), over("j2", "shop", "unit", 8*day), over("j3", "shop", "unit", 7*day), over("j9", "shop", "unit", 3*day),
		over("j98", "game", "unit", 2*day), over("j10", "shop", "e2e", 2*day), over("j99", "shop", "unit", 2*day), over("j100", "shop", "unit", 2*day),
		over("j101", "shop", "unit", time.Hour), `{"id":"j102","proj`, `{"id":7}`,
	}}}
	for _, c := range []struct {
		q    wire.Read
		want string
	}{
		{wire.Read{What: "mine", Project: "shop"}, `j101 j100 j99 j10 j9 j3 of 6, next ""`},
		{wire.Read{What: "mine", Project: "shop", Limit: 2}, `j101 j100 of 6, next "j100"`},
		{wire.Read{What: "mine", Project: "shop", Limit: 2, Before: "j100"}, `j99 j10 of 6, next "j10"`},
		{wire.Read{What: "mine", Project: "shop", Limit: 2, Before: "j10"}, `j9 j3 of 6, next ""`},
		{wire.Read{What: "mine", Project: "shop", Before: "j3"}, ` of 6, next ""`},
		{wire.Read{What: "history"}, `j101 j100 j99 j98 j10 j9 j3 j2 of 8, next ""`},
		{wire.Read{What: "history", Project: "shop", Name: "unit"}, `j101 j100 j99 j9 j3 j2 of 6, next ""`},
		{wire.Read{What: "history", From: morning.Add(-3 * day), To: morning.Add(-2 * day)}, `j100 j99 j98 j10 j9 of 5, next ""`},
		{wire.Read{What: "history", From: morning.Add(-400 * day), To: morning.Add(day), Limit: -1}, `j101 j100 j99 j98 j10 j9 j3 j2 of 8, next ""`},
	} {
		equal(t, fmt.Sprintf("%+v", c.q), listed(d.build(p, c.q)), c.want)
	}
	d.refused(p, wire.Read{What: "mine", Project: "shop", Before: "j98"}, sched.CodeInvalid) // of another project
	d.refused(p, wire.Read{What: "mine", Project: "shop", Before: "j2"}, sched.CodeInvalid)  // too old

	var many []any
	for i := range 300 {
		many = append(many, over(fmt.Sprintf("j%d", i+1), "shop", "unit", time.Duration(300-i)*time.Minute))
	}
	p.lines[store.Jobs] = many
	for limit, want := range map[int]int{0: 50, 7: 7, 200: 200, 1000: 200} {
		equal(t, fmt.Sprint("limit ", limit), len(d.build(p, wire.Read{What: "history", Limit: limit}).Ended), want)
	}
}

func TestWorksAreThoseOfTheWholeList(t *testing.T) {
	d := open(t, office(), morning)
	p := past{works: map[string]view.Work{"shop/unit": {Name: "a"}, "game/unit": {Name: "b"}, "shop/e2e": {Name: "c"}},
		lines: map[store.Kind][]any{store.Jobs: {over("j1", "shop", "e2e", 4*time.Hour), over("j2", "shop", "unit", 3*time.Hour), over("j3", "game", "unit", 2*time.Hour),
			over("j4", "game", "never", time.Hour), over("j5", "shop", "unit", time.Minute)}}}
	names := func(q wire.Read) (out string) {
		for _, w := range d.build(p, q).Works {
			out += w.Name
		}
		return out
	}
	equal(t, "all, though the page has one", names(wire.Read{What: "history", Limit: 1}), "abc")
	equal(t, "of one project", names(wire.Read{What: "history", Project: "shop"}), "ac")
}

// After a step back to an older state an ID can be in the history twice.
func TestTheLastLineOfAJobCounts(t *testing.T) {
	d := opened(t)
	alive := d.submit(morning, "shop", "unit", 1<<30)
	first, second, other := over("j50", "shop", "unit", 3*time.Hour), over("j50", "shop", "unit", time.Hour), over("j51", "shop", "unit", 2*time.Hour)
	first.Description, second.Description = "the first", "the second"
	p := past{lines: map[store.Kind][]any{store.Jobs: {first, other, second, over(alive, "shop", "unit", 30*time.Minute)}}}
	a := d.build(p, wire.Read{What: "mine", Project: "shop"})
	equal(t, "each once, and none that is alive", listed(a), `j50 j51 of 2, next ""`)
	equal(t, "which one", a.Ended[0].Description, "the second")
	equal(t, "job", d.build(p, wire.Read{What: "job", ID: "j50"}).Job.Description, "the second")
	equal(t, "job that is alive", d.build(p, wire.Read{What: "job", ID: alive}).Job.Phase, "granted")
}

// A line can be good where it is looked for and bad in the rest.
func TestALineThatIsHalfGood(t *testing.T) {
	d := open(t, office(), morning)
	bad := fmt.Sprintf(`{"id":"j51","project":"shop","name":"unit","ended":%q,"exit":"x"}`, morning.Add(-2*time.Hour).Format(time.RFC3339))
	p := past{lines: map[store.Kind][]any{store.Jobs: {over("j50", "shop", "unit", 3*time.Hour), bad, over("j52", "shop", "unit", time.Hour)}}}
	equal(t, "it is counted and left out", listed(d.build(p, wire.Read{What: "mine", Project: "shop"})), `j52 j50 of 3, next ""`)
	equal(t, "a page that ends with it", listed(d.build(p, wire.Read{What: "history", Limit: 2})), `j52 of 3, next "j51"`)
	equal(t, "the page after it", listed(d.build(p, wire.Read{What: "history", Limit: 2, Before: "j51"})), `j50 of 3, next ""`)
	if _, err := Build(&d.Now, p, wire.Read{What: "job", ID: "j51"}, "win-1"); err == nil || !strings.Contains(err.Error(), "j51") {
		t.Errorf("the job itself: %v", err)
	}
}

// The line of a job is written after its end, or not at all while the disk is full.
func TestJobsWithoutALine(t *testing.T) {
	d := opened(t)
	id := d.submit(morning, "shop", "unit", 1<<30)
	d.hold(morning.Add(time.Second), id)
	d.done(morning.Add(2*time.Second), id, 0)
	d.rounds(morning.Add(20 * time.Second))
	d.Side.Jobs[id] = Extra{Moments: []view.Moment{{Time: morning.Add(3 * time.Second), What: "ended"}}}
	mine := wire.Read{What: "mine", Project: "shop"}
	a := d.build(past{}, mine)
	if len(a.Ended) != 1 || a.Ended[0].Result != "finished" || !a.Ended[0].Ended.Equal(morning.Add(3*time.Second)) || a.Ended[0].Moments != nil {
		t.Fatalf("only the state has it: %+v", a.Ended)
	}
	a = d.build(past{}, wire.Read{What: "job", ID: id})
	equal(t, "moments", len(a.Job.Moments), 1)

	d.Side.Jobs[id] = Extra{Moments: []view.Moment{{Time: morning.Add(-8 * 24 * time.Hour), What: "ended"}}}
	equal(t, "the time of day comes from the Side here too", d.build(past{}, mine).EndedCount, 0)
	d.Side.Jobs[id] = Extra{Moments: []view.Moment{{Time: morning.Add(3 * time.Second), What: "ended"}}}

	line := over(id, "shop", "unit", time.Hour)
	p := past{lines: map[store.Kind][]any{store.Jobs: {line}}}
	equal(t, "an older line, and the new one is not written", d.build(p, mine).Ended[0].Ended, morning.Add(3*time.Second))
	delete(d.Side.Jobs, id)
	a = d.build(p, mine)
	equal(t, "count", a.EndedCount, 1)
	equal(t, "the line is written", a.Ended[0].Ended, line.Ended)
}

func TestMomentsOfAnEndedJob(t *testing.T) {
	d := open(t, office(), morning)
	line := over("j50", "shop", "unit", time.Hour)
	event := func(job, what, text string) store.Event {
		return store.Event{Time: line.Arrived.Add(time.Millisecond), What: what, Job: job, Text: text}
	}
	p := past{lines: map[store.Kind][]any{store.Jobs: {line}, store.Events: {event("j50", "queued", ""), event("j5", "queued", ""), event("j50", "granted", "linux-1 fits"),
		event("", "pause", ""), event("j50", "drop", ""), event("j50", "ended", ""), "{"}}}
	job := wire.Read{What: "job", ID: "j50"}
	equal(t, "from the events", d.build(p, job).Job.Moments, []view.Moment{{Time: line.Arrived, What: "queued"}, {Time: line.Arrived, What: "granted", Text: "linux-1 fits"}, {Time: line.Arrived, What: "ended"}})

	line.Moments = []view.Moment{{Time: line.Arrived, What: "queued"}}
	p.lines[store.Jobs] = []any{line}
	equal(t, "from the line", d.build(p, job).Job.Moments, line.Moments)
	if a := d.build(p, wire.Read{What: "history"}); a.Ended[0].Moments != nil {
		t.Error("a list has no moments")
	}
}

func TestAHistoryThatCannotBeRead(t *testing.T) {
	d := opened(t)
	broken := errors.New("the disk does not answer")
	id := d.submit(morning, "shop", "unit", 1<<30)
	d.hold(morning, id)
	for _, q := range []wire.Read{{What: "mine", Project: "shop"}, {What: "history"}, {What: "job", ID: "j7"}, {What: "job", ID: id, Load: true}} {
		if _, err := Build(&d.Now, past{fail: broken}, q, "win-1"); !errors.Is(err, broken) {
			t.Errorf("%+v: %v", q, err)
		}
	}
	d.build(past{fail: broken}, wire.Read{What: "queue"}) // it reads no file
	d.build(past{fail: broken}, wire.Read{What: "job", ID: id})
}

// With the real files, which look at the times themselves.
func TestWithTheFilesOfTheController(t *testing.T) {
	dir, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	d := open(t, office(), morning)
	for i, ago := range []time.Duration{40 * 24 * time.Hour, 7 * 24 * time.Hour, time.Hour, 0} {
		j := over(fmt.Sprintf("j%d", i+1), "shop", "unit", ago)
		row := view.LoadRow{Used: view.Level{CPU: int64(i)}}
		for _, err := range []error{dir.Add(store.Jobs, j.Ended, j), dir.Add(store.Events, j.Ended, store.Event{Time: j.Ended.Add(time.Millisecond), What: "ended", Job: j.ID}),
			dir.Add(store.Minutes, j.Started, store.Load{Time: j.Started, Jobs: map[string]view.LoadRow{j.ID: row}})} {
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	h := files{dir: dir}
	equal(t, "mine", listed(d.build(h, wire.Read{What: "mine", Project: "shop"})), `j4 j3 j2 of 3, next ""`)
	equal(t, "history", listed(d.build(h, wire.Read{What: "history"})), `j4 j3 j2 j1 of 4, next ""`)
	a := d.build(h, wire.Read{What: "job", ID: "j3", Load: true})
	equal(t, "moments", len(a.Job.Moments), 1)
	equal(t, "load", len(a.Load), 1)
	equal(t, "rows", a.Load[0].Rows[0].Used.CPU, int64(2))
}

// files is a Past with the lines of a real folder.
type files struct {
	past
	dir *store.Dir
}

func (f files) Each(k store.Kind, from, to time.Time, g func([]byte) error) error {
	return f.dir.Each(k, from, to, g)
}

// The controller must not send a line that the other side refuses.
func TestTheLongestAnswerFits(t *testing.T) {
	d := opened(t)
	text := strings.Repeat("<", 200) // six bytes each in JSON
	p := past{works: map[string]view.Work{}, lines: map[store.Kind][]any{}}
	for i := range 2000 {
		at := morning.Add(time.Duration(i) * time.Millisecond)
		name := fmt.Sprintf("a-name-of-a-work-%d", i)
		id := d.do(at, sched.Submit{Who: "a", From: "win-1", Project: "a-project-of-16c", Name: name, Description: text, Important: true, Reason: text, CPU: 1000, Mem: 1 << 30}).Job.ID
		d.do(at, sched.Drop{ID: id})
		p.works["a-project-of-16c/"+name] = view.Work{Project: "a-project-of-16c", Name: name, Runs: 100, Peak: view.Amount{CPU: 12345, Mem: 1 << 40}, Median: 100000}
	}
	level := view.Level{CPU: 123456, Mem: 1 << 40, Commit: 1 << 40}
	row := view.LoadRow{Open: 1.0 / 3, Total: level, Outside: level, Held: level, Used: level, Most: level, TempC: 58.5}
	for i := range 1500 {
		p.lines[store.Minutes] = append(p.lines[store.Minutes], store.Load{Time: morning.Add(time.Duration(i-1500) * time.Minute),
			Machines: map[string]view.LoadRow{"win-1": row, "win-1/wsl": row, "linux-1": row, "lab-1": row}})
	}
	d.Made = morning.Add(10 * time.Second)
	for _, q := range []wire.Read{{What: "queue"}, {What: "mine", Project: "a-project-of-16c", Limit: 200}, {What: "history", Limit: 200, Load: true, From: morning.Add(-1499 * time.Minute)}} {
		a := d.build(p, q)
		b, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		if t.Logf("%s: %d bytes", q.What, len(b)); len(b) > wire.MostAnswer-1000 {
			t.Errorf("%s: %d bytes, at most %d can be sent", q.What, len(b), wire.MostAnswer)
		}
		if q.What == "history" && (len(a.Works) != mostWorks || len(a.Load) != 4 || len(a.Load[0].Rows) < 1490) {
			t.Errorf("not the longest: %d works, %d machines", len(a.Works), len(a.Load))
		}
		if q.What != "queue" && (a.EndedCount != 2000 || len(a.Ended) != 200 || a.Next == "") {
			t.Errorf("%s: %d of %d jobs, next %q", q.What, len(a.Ended), a.EndedCount, a.Next)
		}
	}
}

// As many jobs as there can be, each as long as it can be.
func TestALongQueueFits(t *testing.T) {
	d := opened(t)
	text, labels := strings.Repeat("<", 200), slices.Repeat([]string{"linux"}, 20)
	for i := range 500 { // the small ones get a seat, so that there is much to say of the others
		cpu, mem := int64(900), int64(900<<20)
		if i >= 14 {
			cpu, mem = int64(500+700*(i%9)), int64(2+i%9)<<30
		}
		d.do(morning, sched.Submit{Who: "a", From: "win-1", Runs: true, Project: fmt.Sprintf("a-project-%d", i), Name: fmt.Sprintf("a-name-of-a-work-%d", i),
			Description: text, Important: true, Reason: text, Need: labels, CPU: cpu, Mem: mem})
	}
	a := d.build(past{}, wire.Read{What: "queue"})
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	if t.Logf("%d run, %d wait: %d bytes", len(a.Running), len(a.Waiting), len(b)); len(a.Running) < 10 || len(a.Waiting) < 480 || len(b) > wire.MostAnswer-1000 {
		t.Errorf("%d run, %d wait: %d bytes, at most %d can be sent", len(a.Running), len(a.Waiting), len(b), wire.MostAnswer)
	}
}
