package run

import (
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// hearing is plays, and says afterwards whether its output was taken.
func hearing(took *bool, frames ...string) func(*session) {
	return func(s *session) {
		over := make(chan bool, 1)
		go func() { over <- s.hears('a') }()
		for _, f := range frames {
			if after, ok := strings.CutPrefix(f, "after "); ok {
				d, _ := time.ParseDuration(after)
				time.Sleep(d)
				continue
			}
			s.frame(f[0], f[1:])
		}
		*took = <-over
	}
}

const (
	runs   = `s{"what":"running"}`
	isHeld = `s{"what":"refused","code":5,"held":true,"why":"a dmc run is connected to it"}`
	isAway = `s{"what":"refused","code":69,"why":"j143 has its place on the drive e, and that is not there"}`
)

// One of several commands does not end here. What is known of the work of the seat is said all the same, and nothing is given back.
func TestAttachStays(t *testing.T) {
	over := func(name string) string { return step(name, `"state":"ended","end":{"what":"ended","exit":0}`) }
	works := func(name string) string { return step(name, `"state":"running"`) }
	const broken = "the record of it is only half there"
	wrong := func(name string) string { return step(name, `"state":"","wrong":"`+broken+`"`) }
	after := func(d time.Duration, s os.Signal) func(*fake) {
		return func(f *fake) { time.Sleep(d); f.stop <- s }
	}
	const about = "the command that did the work of j143 is over, and the last line is about that one"
	for name, c := range map[string]struct {
		list   []string
		does   map[string][]string
		during func(*fake)
		ended  bool // the seat
		exit   int
		last   string
		text   string
		says   string
		kept   string // the step whose output must not be taken; - is the main one
	}{
		"main, then a step that is held": {list: []string{main1, works("sa")}, exit: 7, last: "started=yes state=running exit=7 code=0", text: "MAIN", says: about,
			does: map[string][]string{"": {runs, "oMAIN", `s{"what":"ended","exit":7}`}, "sa": {isHeld}}},
		"main by the limit, then a step that is held": {list: []string{main1, works("sa")}, exit: 76, last: "started=yes state=running exit=0 code=76", text: "MAIN", says: "24 h suspended",
			does: map[string][]string{"": {runs, "oMAIN", `s{"what":"ended","exit":0,"limit_s":86400}`}, "sa": {isHeld}}},
		"without a seat": {list: []string{main1, works("sa")}, ended: true, exit: 7, last: "started=yes state=idle exit=7 code=0", text: "MAIN", says: about,
			does: map[string][]string{"": {runs, "oMAIN", `s{"what":"ended","exit":7}`}, "sa": {isHeld}}},
		"a step that is held, then main": {list: []string{works("sa"), main1}, exit: 125, last: "started=yes state=running exit=none code=5", says: "a dmc run is connected", kept: "-",
			does: map[string][]string{"": {runs, "oMAIN", `s{"what":"ended","exit":7}`}, "sa": {isHeld}}},
		"a step that is held between others": {list: []string{over("sa"), works("sb"), works("sc")}, exit: 125, last: "started=yes state=running exit=none code=5", text: "A", says: "a dmc run is connected", kept: "sc",
			does: map[string][]string{"sa": {runs, "oA", `s{"what":"ended","exit":0}`}, "sb": {isHeld}, "sc": {runs, "oC", `s{"what":"ended","exit":0}`}}},
		"Ctrl-C ends main, and a step has ended before": {list: []string{main1, over("sa")}, exit: 3, last: "started=yes state=running exit=3 code=0", text: "MAIN", says: "dmc attach j143",
			does:   map[string][]string{"": {runs, "oMAIN", "after 40s", `s{"what":"ended","exit":3,"stops":1}`}, "sa": {runs, "oA", `s{"what":"ended","exit":0}`}},
			during: after(30*time.Second, os.Interrupt)},
		"SIGTERM in a step behind main": {list: []string{main1, works("sa")}, exit: 7, last: "started=yes state=running exit=7 code=0", text: "MAIN", says: "j143 goes on",
			does:   map[string][]string{"": {runs, "oMAIN", `s{"what":"ended","exit":7}`}, "sa": {runs}},
			during: after(30*time.Second, syscall.SIGTERM)},
		// A drive that is away keeps what is on the others from nobody.
		"a step that is away, then others": {list: []string{works("sa"), over("sb"), works("sc")}, exit: 125, last: "started=yes state=running exit=none code=69", text: "BC", says: "dmc: step 1 of 3 of j143: j143 has its place on the drive e",
			does: map[string][]string{"sa": {isAway}, "sb": {runs, "oB", `s{"what":"ended","exit":0}`}, "sc": {runs, "oC", `s{"what":"ended","exit":0}`}}},
		"two that are away": {list: []string{works("sa"), over("sb"), works("sc")}, exit: 125, last: "started=yes state=running exit=none code=69", text: "B", says: "dmc: step 3 of 3 of j143: j143 has its place on the drive e",
			does: map[string][]string{"sa": {isAway}, "sb": {runs, "oB", `s{"what":"ended","exit":0}`}, "sc": {isAway}}},
		"a step that is away, and one that is held": {list: []string{works("sa"), works("sb"), works("sc")}, exit: 125, last: "started=yes state=running exit=none code=5", says: "a dmc run is connected", kept: "sc",
			does: map[string][]string{"sa": {isAway}, "sb": {isHeld}, "sc": {runs, "oC", `s{"what":"ended","exit":0}`}}},
		"main is away, then a step": {list: []string{main1, works("sa")}, exit: 125, last: "started=yes state=running exit=none code=69", text: "A", says: "dmc: j143 has its place on the drive e",
			does: map[string][]string{"": {isAway}, "sa": {runs, "oA", `s{"what":"ended","exit":0}`}}},
		"main, and a step that is away": {list: []string{main1, works("sa")}, exit: 7, last: "started=yes state=running exit=7 code=0", text: "MAIN", says: about,
			does: map[string][]string{"": {runs, "oMAIN", `s{"what":"ended","exit":7}`}, "sa": {isAway}}},
		"a step that is away without a seat": {list: []string{works("sa"), over("sb")}, ended: true, exit: 125, last: "started=yes state=idle exit=none code=69", text: "B", says: "on the drive e",
			does: map[string][]string{"sa": {isAway}, "sb": {runs, "oB", `s{"what":"ended","exit":0}`}}},
		// Nor does a record that cannot be read. Nobody knows whether that one runs, so its seat is not given back.
		"a step that cannot be read, then others": {list: []string{wrong("sa"), over("sb"), works("sc")}, exit: 125, last: "started=yes state=running exit=none code=69", text: "BC", says: broken,
			does: map[string][]string{"sb": {runs, "oB", `s{"what":"ended","exit":0}`}, "sc": {runs, "oC", `s{"what":"ended","exit":0}`}}},
		"main, and a step that cannot be read": {list: []string{main1, wrong("sa")}, exit: 7, last: "started=yes state=running exit=7 code=0", text: "MAIN", says: about,
			does: map[string][]string{"": {runs, "oMAIN", `s{"what":"ended","exit":7}`}}},
		"main cannot be read, then a step": {list: []string{wrong(""), works("sa")}, exit: 125, last: "started=yes state=running exit=none code=69", text: "A", says: broken,
			does: map[string][]string{"sa": {runs, "oA", `s{"what":"ended","exit":0}`}}},
		// The note of the second one comes when nobody waits for it any more.
		"a step that is refused, and one that has something to say": {list: []string{works("sa"), works("sb")}, exit: 125, last: "started=yes state=running exit=none code=5", says: "a dmc run is connected",
			does: map[string][]string{"sa": {isHeld}, "sb": {"after 50ms", `s{"what":"running","slept_s":60}`}}},
	} {
		t.Run(name, func(t *testing.T) {
			r, took := &room{}, map[string]*bool{}
			if c.ended {
				r.job = view.Job{ID: "j143", Project: "shop", Phase: view.PhaseEnded, Result: view.ResultIdle, Asked: asked}
			}
			l := &left{list: c.list, does: map[string]func(*session){}}
			for at, frames := range c.does {
				took[at] = new(bool)
				l.does[at] = hearing(took[at], frames...)
			}
			got, text := attach(t, r, l, c.during)
			check(t, got, c.exit, "DMC_RESULT id=j143 "+c.last+" asked=8/6g")
			contains(t, got.errs, c.says)
			if strings.Count(got.errs, broken) > 1 {
				t.Error("it is said twice: ", got.errs)
			}
			if text != c.text || r.done != nil || r.released != 0 {
				t.Errorf("%q, %+v", text, r)
			}
			if c.kept != "" && *took[strings.TrimPrefix(c.kept, "-")] {
				t.Error("what nobody has printed was fetched")
			}
		})
	}
}

// Ctrl-C while the output of one that has ended is printed, and another one works. That one is asked to end, and its end is waited for.
func TestAttachCtrlCWhilePrinting(t *testing.T) {
	for name, c := range map[string]struct {
		signals int
		took    time.Duration
		says    string
	}{
		"it ends":      {1, 28 * time.Second, "step 2 of 2 of j143 has ended with exit code 137"},
		"a second one": {2, 22 * time.Second, "step 2 of 2 of j143 has ended with exit code 1"},
		"it is cut":    {1, 55 * time.Second, "step 2 of 2 of j143 may still run there. To end it: dmc stop j143"},
	} {
		t.Run(name, func(t *testing.T) {
			r, took := &room{}, false
			l := &left{list: []string{step("sa", `"state":"ended","end":{"what":"ended","exit":0}`), step("sb", `"state":"running"`)}}
			l.does = map[string]func(*session){
				"sa": plays(runs, "oA"),
				"sb": func(s *session) {
					s.frame('s', `{"what":"running"}`)
					s.frame('o', "B")
					if name == "it is cut" {
						l.hangsUp(true)
						return
					}
					if !s.hears('k') {
						t.Error("it was not asked to end")
						return
					}
					again := make(chan bool, 1)
					go func() { again <- s.hears('k') }()
					exit := "137"
					select {
					case <-again:
						exit = "1"
					case <-time.After(8 * time.Second):
					}
					s.frame('s', `{"what":"ended","exit":`+exit+`,"stops":1}`)
					if exit == "137" {
						took = <-again
					}
				},
			}
			got, text := attach(t, r, l, func(f *fake) {
				time.Sleep(20 * time.Second)
				for range c.signals {
					f.stop <- os.Interrupt
					time.Sleep(2 * time.Second)
				}
			})
			check(t, got, 130, "DMC_RESULT id=j143 started=yes state=running exit=none code=69 asked=8/6g")
			contains(t, got.errs, "step 1 of 2 of j143 has ended. What it has printed is still there: dmc attach j143")
			contains(t, got.errs, c.says)
			if text != "A" || took || r.done != nil || r.released != 0 || got.took < c.took || got.took > c.took+3*time.Second {
				t.Errorf("after %v: %q, taken %v, %+v", got.took, text, took, r)
			}
		})
	}
}

// The seat is gone from the start, and the output takes its time. Nothing is said about a seat then.
func TestAttachWithoutASeatForLong(t *testing.T) {
	r := &room{code: 4, job: view.Job{ID: "j143", Project: "shop", Phase: view.PhaseEnded, Result: view.ResultReleased}}
	l := &left{list: []string{main1}, does: map[string]func(*session){"": plays(runs, "after 40s", "p", "after 40s", `s{"what":"ended","exit":7}`)}}
	got, _ := attach(t, r, l, nil)
	check(t, got, 7, "DMC_RESULT id=j143 started=yes state=released exit=7 code=0")
	if strings.Contains(got.errs, "without a seat") || len(l.asks) != 1 {
		t.Errorf("asked at %v\n%s", l.asks, got.errs)
	}
}
