package run

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

const tail = " asked=8/6g"

func outside(t *testing.T) { t.Setenv("DMC_JOB", "") } // the tests themselves may run in a seat

func TestWholeRun(t *testing.T) {
	outside(t)
	d, w := &desk{turn: 2}, &work{lasts: 45 * time.Second, exit: 7}
	got, f := run(t, Options{Submit: submit, Child: w, Most: -1}, d.on, nil)
	check(t, got, 7, "DMC_RESULT id=j143 started=yes state=released exit=7 code=0"+tail)
	if !strings.HasPrefix(got.out, "JOB=j143\n") {
		t.Errorf("stdout begins with %q", got.out)
	}
	if k := f.kinds(); k != "submit wait wait hold hold done" {
		t.Errorf("sent: %s at %v", k, f.at)
	}
	want := []string{"DMC_JOB=j143", "DMC_RUNNER=tests", "DMC_MACHINE=linux-1", "DMC_CPUS=8", "DMC_MEM=6g", "DMC_PREFIX=shop-j143", "DMC_LABEL=dmc.job=j143"}
	if !slices.Equal(w.env, want) {
		t.Errorf("environment %q", w.env)
	}
	if d.exit == nil || *d.exit != 7 {
		t.Errorf("the controller knows the exit code %v", d.exit)
	}
	contains(t, got.errs, "j143 waits, place 2 of 3 in the queue")
}

// The signs of life go on as long as the work does: without them the controller would take the command for gone.
func TestSignsDuringLongWork(t *testing.T) {
	outside(t)
	d, w := &desk{turn: 1}, &work{lasts: 10*time.Minute + 5*time.Second}
	got, f := run(t, Options{Submit: submit, Child: w, Most: -1}, d.on, nil)
	check(t, got, 0, "DMC_RESULT id=j143 started=yes state=released exit=0 code=0"+tail)
	last := time.Duration(-1)
	for i, kind := range strings.Fields(f.kinds()) {
		if kind != wire.KindHold {
			continue
		}
		if last >= 0 && f.at[i]-last > 30*time.Second {
			t.Errorf("no sign from %s to %s", last, f.at[i])
		}
		last = f.at[i]
	}
	if got.took-last > 30*time.Second {
		t.Errorf("the last sign came %s before the end", got.took-last)
	}
}

// Every message, cut in every way: the work runs once, there is one ticket, and the last line is the same.
func TestCutEverywhere(t *testing.T) {
	outside(t)
	ways := map[string]func(f *fake, a wire.Answer, arrive func() wire.Answer) (wire.Answer, error){
		"before it was sent": func(f *fake, _ wire.Answer, _ func() wire.Answer) (wire.Answer, error) {
			f.drop(3 * time.Second)
			return wire.Answer{}, link.ErrAway
		},
		"on its way": func(f *fake, _ wire.Answer, _ func() wire.Answer) (wire.Answer, error) {
			f.drop(3 * time.Second)
			return wire.Answer{}, link.ErrCut
		},
		"before the answer": func(f *fake, _ wire.Answer, arrive func() wire.Answer) (wire.Answer, error) {
			arrive()
			f.drop(3 * time.Second)
			return wire.Answer{}, link.ErrCut
		},
		"after the answer": func(f *fake, _ wire.Answer, arrive func() wire.Answer) (wire.Answer, error) {
			f.drop(3 * time.Second)
			return arrive(), nil
		},
	}
	for name, cut := range ways {
		for at := 1; at <= 6; at++ {
			t.Run(fmt.Sprint(name, at), func(t *testing.T) {
				d, w := &desk{turn: 2}, &work{lasts: 45 * time.Second, exit: 7}
				var f *fake
				ready := make(chan struct{})
				got, _ := run(t, Options{Submit: submit, Child: w, Most: -1}, func(n int, kind string, body any) (wire.Answer, error) {
					<-ready
					if n == at {
						return cut(f, wire.Answer{}, func() wire.Answer { a, _ := d.on(n, kind, body); return a })
					}
					return d.on(n, kind, body)
				}, func(l *fake) { f = l; close(ready) })
				check(t, got, 7, "DMC_RESULT id=j143 started=yes state=released exit=7 code=0"+tail)
				if d.tickets != 1 || !d.end {
					t.Errorf("%d tickets, ended: %v", d.tickets, d.end)
				}
				if got.took > 2*time.Minute {
					t.Errorf("it took %v", got.took)
				}
			})
		}
	}
}

func TestSeatByPushOnly(t *testing.T) {
	outside(t)
	d, w := &desk{turn: 99}, &work{}
	got, f := run(t, Options{Submit: submit, Child: w, Most: -1}, d.on, func(f *fake) {
		time.Sleep(10 * time.Second)
		other := seat
		other.ID = "j9"
		f.push(t, wire.KindSeat, wire.Granted{Seat: other}) // not ours
		time.Sleep(time.Second)
		f.push(t, wire.KindSeat, wire.Granted{Seat: seat})
	})
	check(t, got, 0, "DMC_RESULT id=j143 started=yes state=released exit=0 code=0"+tail)
	if got.took != 11*time.Second {
		t.Errorf("it took %v: %s", got.took, f.kinds())
	}
}

func TestSeatOvertakesTheAnswer(t *testing.T) {
	outside(t)
	d := &desk{turn: 99}
	var f *fake
	ready := make(chan struct{})
	got, _ := run(t, Options{Submit: submit, Child: &work{}, Most: -1}, func(n int, kind string, body any) (wire.Answer, error) {
		<-ready
		if kind == wire.KindSubmit {
			f.push(t, wire.KindSeat, wire.Granted{Seat: seat})
		}
		return d.on(n, kind, body)
	}, func(l *fake) { f = l; close(ready) })
	check(t, got, 0, "DMC_RESULT id=j143 started=yes state=released exit=0 code=0"+tail)
	if got.took != 0 {
		t.Errorf("it took %v", got.took)
	}
}

// The work must not start before the controller knows of it.
func TestHoldComesFirst(t *testing.T) {
	outside(t)
	d, w := &desk{turn: 1}, &work{}
	began := false
	got, _ := run(t, Options{Submit: submit, Child: w, Most: -1}, func(n int, kind string, body any) (wire.Answer, error) {
		if kind == wire.KindHold {
			time.Sleep(3 * time.Second)
			began = w.began
			return wire.Answer{Code: 5, Reason: "another command works in j143 already"}, nil
		}
		return d.on(n, kind, body)
	}, nil)
	check(t, got, 125, "DMC_RESULT id=j143 started=no state=refused exit=none code=5"+tail)
	if began || w.began {
		t.Error("the work was started")
	}
}

// Each code before the work, for dmc run and for dmc wait.
func TestCodesBeforeTheWork(t *testing.T) {
	outside(t)
	for _, c := range []struct {
		answer wire.Answer
		state  string
	}{
		{wire.Answer{Code: 2, Reason: "no"}, "refused"},
		{wire.Answer{Code: 3, Reason: "no"}, "refused"},
		{wire.Answer{Code: 4, Reason: "no"}, "refused"},
		{wire.Answer{Code: 4, Reason: "no", Job: ended(view.ResultCancelled)}, "cancelled"},
		{wire.Answer{Code: 4, Reason: "no", Job: ended(view.ResultExpired)}, "expired"},
		{wire.Answer{Code: 4, Reason: "no", Job: ended(view.ResultDropped)}, "dropped"},
		{wire.Answer{Code: 4, Reason: "no", Job: ended(view.ResultIdle)}, "idle"},
		{wire.Answer{Code: 4, Reason: "no", Job: ended(view.ResultNeverStarted)}, "idle"},
		{wire.Answer{Code: 4, Reason: "no", Job: ended(view.ResultFinished)}, "released"},
		{wire.Answer{Code: 4, Reason: "no", Job: &view.Job{ID: "j143", Phase: view.PhaseClosing}}, "released"},
		{wire.Answer{Code: 5, Reason: "no"}, "refused"},
		{wire.Answer{Code: 75, Reason: "no"}, "queued"},
		{wire.Answer{Code: 76, Reason: "no"}, "lost"},
	} {
		on := func(int, string, any) (wire.Answer, error) { return c.answer, nil }
		w := &work{}
		for _, o := range []Options{{Ticket: "j143", Child: w, Most: -1}, {Lease: "j143", Child: w, Most: -1}} {
			got, _ := run(t, o, on, nil)
			want := ""
			if c.answer.Job != nil && c.answer.Job.Asked != (view.Amount{}) {
				want = tail
			}
			check(t, got, 125, fmt.Sprintf("DMC_RESULT id=j143 started=no state=%s exit=none code=%d%s", c.state, c.answer.Code, want))
			contains(t, got.errs, "dmc: no\n")
		}
		got, _ := run(t, Options{Ticket: "j143", Most: -1}, on, nil)
		if got.exit != c.answer.Code || got.out != "" || w.began {
			t.Errorf("dmc wait: %d %q, started: %v; want %d", got.exit, got.out, w.began, c.answer.Code)
		}
	}
}

func TestSubmitRefused(t *testing.T) {
	outside(t)
	no := wire.Answer{Code: 3, Reason: "no runner could ever take it. tests: it has 4 threads", Choices: []view.Choice{{Runner: "tests", Never: true, Blocks: []view.Block{{Why: "it has 4 threads"}}}}}
	on := func(int, string, any) (wire.Answer, error) { return no, nil }
	got, _ := run(t, Options{Submit: submit, Child: &work{}, Most: -1}, on, nil)
	check(t, got, 125, "DMC_RESULT id=none started=no state=refused exit=none code=3")
	contains(t, got.errs, "no runner could ever take it")
	contains(t, got.errs, "dmc: no runner could ever take it\ndmc:   tests: it has 4 threads\n")
	if strings.Count(got.errs, "it has 4 threads") != 1 {
		t.Errorf("it says it twice:\n%s", got.errs)
	}
	if got, _ = run(t, Options{Submit: submit, Most: -1}, on, nil); got.exit != 3 {
		t.Errorf("dmc lease gives %d", got.exit)
	}
}

func TestLease(t *testing.T) {
	outside(t)
	d := &desk{turn: 2}
	given := seat
	given.Given = view.Amount{CPU: 1500, Mem: 1536 << 20}
	given.Why = "tests\nfits\x1b[31m"
	got, f := run(t, Options{Submit: submit, Most: -1}, func(n int, kind string, body any) (wire.Answer, error) {
		a, err := d.on(n, kind, body)
		if a.Seat != nil {
			a.Seat = &given
		}
		return a, err
	}, nil)
	want := "JOB=j143\nJOB=j143\nRUNNER=tests\nMACHINE=linux-1\nNODE=win-1/wsl\nCPUS=1.5\nMEM=1536m\nPREFIX=shop-j143\nLABEL=dmc.job=j143\nWHY=tests fits\n"
	if got.exit != 0 || got.out != want {
		t.Errorf("exit code %d, stdout\n%q\nwant\n%q", got.exit, got.out, want)
	}
	if k := f.kinds(); k != "submit wait wait" {
		t.Errorf("sent: %s", k) // no hold: nobody stands there
	}
}

func TestTimeIsOver(t *testing.T) {
	outside(t)
	d := &desk{turn: 99}
	got, f := run(t, Options{Ticket: "j143", Most: 9 * time.Minute}, d.on, nil)
	if got.exit != 75 || got.took != 9*time.Minute || !strings.HasSuffix(f.kinds(), "wait leave") {
		t.Errorf("exit code %d after %v: %s", got.exit, got.took, f.kinds())
	}
	contains(t, got.errs, "dmc wait j143")
	if got, _ = run(t, Options{Submit: submit}, d.on, nil); got.exit != 75 || got.took != 0 { // --wait 0
		t.Errorf("exit code %d after %v", got.exit, got.took)
	}
	got, _ = run(t, Options{Submit: submit, Child: &work{}, Most: time.Minute}, d.on, nil)
	check(t, got, 125, "DMC_RESULT id=j143 started=no state=queued exit=none code=75"+tail)
	// The connection is gone when the time is over.
	got, _ = run(t, Options{Submit: submit, Child: &work{}, Most: 5 * time.Minute}, d.on, func(f *fake) {
		time.Sleep(40 * time.Second)
		f.drop(-1)
	})
	check(t, got, 125, "DMC_RESULT id=j143 started=no state=queued exit=none code=69"+tail)
	if got.took != 5*time.Minute {
		t.Errorf("it took %v", got.took)
	}
}

func TestNoController(t *testing.T) {
	outside(t)
	away := func(f *fake) { f.drop(-1) }
	never := func(int, string, any) (wire.Answer, error) { return wire.Answer{}, errSilent }
	for name, during := range map[string]func(*fake){"away": away, "silent": nil} {
		got, _ := run(t, Options{Submit: submit, Child: &work{}, Most: -1}, never, during)
		check(t, got, 125, "DMC_RESULT id=none started=no state=refused exit=none code=69")
		if got.took != time.Minute {
			t.Errorf("%s: it took %v", name, got.took)
		}
		if name == "silent" != strings.Contains(got.errs, "it may have the request: see dmc mine --project shop") {
			t.Errorf("%s: %s", name, got.errs)
		}
	}
	got, _ := run(t, Options{Submit: submit, Most: 0}, never, away)
	if got.exit != 69 || got.took != time.Minute {
		t.Errorf("dmc lease: %d after %v", got.exit, got.took)
	}
	contains(t, got.errs, "ssh: connect refused")
	got, _ = run(t, Options{Ticket: "j143", Most: 9 * time.Minute}, never, away)
	if got.exit != 69 || got.took != 9*time.Minute {
		t.Errorf("dmc wait: %d after %v", got.exit, got.took)
	}
}

// ssh gives 127 when there is no dmc on the machine of the controller. For the caller that is the same as no controller.
func TestNoProgramAtTheController(t *testing.T) {
	outside(t)
	never := func(int, string, any) (wire.Answer, error) { return wire.Answer{}, errSilent }
	missing := func(f *fake) {
		f.drop(-1)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.state.Exit = 127
	}
	for name, c := range map[string]struct {
		o    Options
		code int
	}{
		"dmc run":   {Options{Submit: submit, Child: &work{}, Most: -1}, 125},
		"dmc lease": {Options{Submit: submit, Most: 0}, 69},
		"dmc wait":  {Options{Ticket: "j143", Most: 0}, 69},
	} {
		got, _ := run(t, c.o, never, missing)
		if got.exit != c.code || got.took != time.Minute {
			t.Errorf("%s: %d after %v", name, got.exit, got.took)
		}
		contains(t, got.errs, "dmc was not found on the machine of the controller")
		if c.code == 125 {
			check(t, got, 125, "DMC_RESULT id=none started=no state=refused exit=none code=69")
		}
	}
}

// With an ID nobody gives up: the ticket keeps its place.
func TestTicketOutlivesALongCut(t *testing.T) {
	outside(t)
	d := &desk{turn: 2}
	got, _ := run(t, Options{Submit: submit, Child: &work{}, Most: -1}, d.on, func(f *fake) {
		time.Sleep(time.Second)
		f.drop(5 * time.Hour)
	})
	check(t, got, 0, "DMC_RESULT id=j143 started=yes state=released exit=0 code=0"+tail)
	contains(t, got.errs, "the controller does not answer")
	contains(t, got.errs, "the controller answers again")
}

func TestFinalErrors(t *testing.T) {
	outside(t)
	d := &desk{turn: 1}
	for _, c := range []struct {
		at    string
		err   error
		state string
		code  int
	}{
		{"submit", link.ErrBye, "id=none started=no state=refused exit=none code=69", 125},
		{"submit", link.ErrLong, "id=none started=no state=refused exit=none code=2", 125},
		{"wait", link.ErrBye, "id=j143 started=no state=queued exit=none code=69" + tail, 125},
		{"hold", link.ErrBye, "id=j143 started=no state=queued exit=none code=69" + tail, 125},
		{"done", link.ErrBye, "id=j143 started=yes state=unknown exit=3 code=0" + tail, 3},
		{"done", link.ErrLong, "id=j143 started=yes state=unknown exit=3 code=0" + tail, 3},
	} {
		got, _ := run(t, Options{Submit: submit, Child: &work{exit: 3}, Most: -1}, func(n int, kind string, body any) (wire.Answer, error) {
			if kind == c.at {
				return wire.Answer{}, c.err
			}
			return d.on(n, kind, body)
		}, nil)
		check(t, got, c.code, "DMC_RESULT "+c.state)
	}
}

// Code 69 in an answer is a trouble of the controller that passes.
func TestCannotStore(t *testing.T) {
	outside(t)
	d := &desk{turn: 1}
	seen := map[string]bool{}
	got, _ := run(t, Options{Submit: submit, Child: &work{}, Most: -1}, func(n int, kind string, body any) (wire.Answer, error) {
		if !seen[kind] {
			seen[kind] = true
			return wire.Answer{Code: 69, Reason: "cannot store: the disk is full"}, nil
		}
		return d.on(n, kind, body)
	}, nil)
	check(t, got, 0, "DMC_RESULT id=j143 started=yes state=released exit=0 code=0"+tail)
	contains(t, got.errs, "cannot store")
	got, _ = run(t, Options{Submit: submit, Child: &work{}, Most: -1}, func(int, string, any) (wire.Answer, error) {
		return wire.Answer{Code: 69, Reason: "cannot store: the disk is full"}, nil
	}, nil)
	check(t, got, 125, "DMC_RESULT id=none started=no state=refused exit=none code=69")
}

// What the controller says while the work runs never ends the work.
func TestSeatEndsUnderTheWork(t *testing.T) {
	outside(t)
	for _, c := range []struct {
		answer wire.Answer
		state  string
	}{
		{wire.Answer{Code: 76, Reason: "win-1 restarted"}, "lost"},
		{wire.Answer{Code: 4, Reason: "j143 has ended: idle", Job: ended(view.ResultIdle)}, "idle"},
		{wire.Answer{Code: 4, Reason: "j143 has ended: dropped", Job: ended(view.ResultDropped)}, "dropped"},
		{wire.Answer{Code: 4, Reason: "gone"}, "idle"},
		{wire.Answer{Code: 5, Reason: "another command works there"}, "idle"},
	} {
		d, holds := &desk{turn: 1}, 0
		got, f := run(t, Options{Submit: submit, Child: &work{lasts: 10 * time.Minute, exit: 0}, Most: -1}, func(n int, kind string, body any) (wire.Answer, error) {
			if kind == wire.KindHold {
				if holds++; holds > 1 {
					return c.answer, nil
				}
			}
			return d.on(n, kind, body)
		}, func(f *fake) {
			time.Sleep(40 * time.Second)
			f.push(t, wire.KindEnded, wire.Ended{ID: "j143", Code: c.answer.Code})
			time.Sleep(time.Minute)
			f.drop(time.Second) // a new connection does not start the asking again
		})
		check(t, got, 0, "DMC_RESULT id=j143 started=yes state="+c.state+" exit=0 code=0"+tail)
		if got.took != 10*time.Minute+30*time.Second { // the first wait comes after a beat
			t.Errorf("it took %v", got.took)
		}
		contains(t, got.errs, "dmc: "+c.answer.Reason+". The work goes on without a seat\n")
		if holds != 2 || strings.Contains(f.kinds(), "done") {
			t.Errorf("sent: %s", f.kinds())
		}
	}
}

// A push only makes a wait shorter: the answer decides.
func TestEndedIsAskedFor(t *testing.T) {
	outside(t)
	n := 0
	got, _ := run(t, Options{Ticket: "j143", Child: &work{}, Most: -1}, func(int, string, any) (wire.Answer, error) {
		if n++; n == 1 {
			return wire.Answer{Job: waiting()}, nil
		}
		return wire.Answer{Code: 75, Reason: "another command has taken its place"}, nil
	}, func(f *fake) {
		time.Sleep(5 * time.Second)
		f.push(t, wire.KindEnded, wire.Ended{ID: "j9", Code: 4})
		f.push(t, wire.KindEnded, wire.Ended{ID: "j143", Code: 75})
	})
	check(t, got, 125, "DMC_RESULT id=j143 started=no state=queued exit=none code=75"+tail)
	if got.took != 5*time.Second {
		t.Errorf("it took %v", got.took)
	}
}

func TestDone(t *testing.T) {
	outside(t)
	for _, c := range []struct {
		name   string
		cut    bool
		answer wire.Answer
		state  string
	}{
		{"an uncertain one that had arrived", true, wire.Answer{Code: 4}, "released"},
		{"the seat had ended before", false, wire.Answer{Code: 4}, "idle"},
		{"dropped before", true, wire.Answer{Code: 4, Job: ended(view.ResultDropped)}, "dropped"},
		{"lost at the end", false, wire.Answer{Code: 76}, "lost"},
		{"refused", false, wire.Answer{Code: 2, Reason: "what"}, "unknown"},
		{"never stored", false, wire.Answer{Code: 69, Reason: "full"}, "unknown"},
	} {
		d, dones := &desk{turn: 1}, 0
		got, _ := run(t, Options{Submit: submit, Child: &work{exit: 9}, Most: -1}, func(n int, kind string, body any) (wire.Answer, error) {
			if kind != wire.KindDone {
				return d.on(n, kind, body)
			}
			if dones++; c.cut && dones == 1 {
				return wire.Answer{}, link.ErrCut
			}
			return c.answer, nil
		}, nil)
		t.Log(c.name)
		check(t, got, 9, "DMC_RESULT id=j143 started=yes state="+c.state+" exit=9 code=0"+tail)
	}
	// Cut for longer than a minute.
	d := &desk{turn: 1}
	got, _ := run(t, Options{Submit: submit, Child: &work{exit: 9, lasts: time.Minute}, Most: -1}, d.on, func(f *fake) {
		time.Sleep(50 * time.Second)
		f.drop(-1)
	})
	check(t, got, 9, "DMC_RESULT id=j143 started=yes state=unknown exit=9 code=0"+tail)
	if got.took != 30*time.Second+2*time.Minute {
		t.Errorf("it took %v", got.took)
	}
	contains(t, got.errs, "dmc release j143")
}

func TestPeakAndMemory(t *testing.T) {
	outside(t)
	d := &desk{turn: 1}
	got, _ := run(t, Options{Submit: submit, Child: &work{exit: 1}, Most: -1}, func(n int, kind string, body any) (wire.Answer, error) {
		a, err := d.on(n, kind, body)
		if kind == wire.KindSubmit {
			a.Job.Notices = []string{"it asks for far more\nthan before"}
		}
		if kind == wire.KindDone {
			a.Job.Peak, a.Job.OOM = &view.Amount{CPU: 3500, Mem: 4402341478}, 2
		}
		return a, err
	}, nil)
	check(t, got, 1, "DMC_RESULT id=j143 started=yes state=released exit=1 code=0 asked=8/6g peak=3.5/4.1g")
	contains(t, got.errs, "dmc: it asks for far more\n")
	contains(t, got.errs, "memory was used up; it had 6g")
}

type away struct{}

func (away) Error() string { return "no answer" }
func (away) ExitCode() int { return 69 }

func TestCannotStart(t *testing.T) {
	outside(t)
	for _, code := range []int{126, 127} {
		d := &desk{turn: 1}
		got, _ := run(t, Options{Submit: submit, Child: &work{fails: &Unable{Code: code, Err: errors.New("bad file")}}, Most: -1}, d.on, nil)
		check(t, got, code, "DMC_RESULT id=j143 started=no state=released exit=none code=2"+tail)
		if !d.end || d.exit != nil {
			t.Error("the seat was not given back, or with an exit code")
		}
		var out, errs bytes.Buffer
		if got := Refuse(&out, &errs, &Unable{Code: code, Err: errors.New("bad file")}); got != code {
			t.Errorf("before the seat: %d", got)
		}
		if out.String() != "DMC_RESULT id=none started=no state=refused exit=none code=2\n" || errs.String() != "dmc: bad file\n" {
			t.Errorf("before the seat: %q %q", out.String(), errs.String())
		}
	}
	if got := Refuse(&bytes.Buffer{}, &bytes.Buffer{}, errors.New("--cpus is missing")); got != 125 {
		t.Errorf("a wrong flag gives %d", got)
	}
	var out bytes.Buffer
	if got := Refuse(&out, &bytes.Buffer{}, fmt.Errorf("before: %w", away{})); got != 125 || !strings.HasSuffix(out.String(), " code=69\n") {
		t.Errorf("an error with a code of its own gives %d and %q", got, out.String())
	}
}

func TestSignalWhileWaiting(t *testing.T) {
	outside(t)
	for _, child := range []bool{true, false} {
		o := Options{Submit: submit, Most: -1}
		want := 75
		w := &work{}
		if child {
			o.Child, want = w, 125
		}
		d := &desk{turn: 99}
		got, _ := run(t, o, d.on, func(f *fake) { time.Sleep(40 * time.Second); f.stop <- os.Interrupt })
		if got.exit != want || !d.left || w.began || got.took != 40*time.Second {
			t.Errorf("exit code %d after %v, left %v", got.exit, got.took, d.left)
		}
		if child {
			check(t, got, 125, "DMC_RESULT id=j143 started=no state=queued exit=none code=75"+tail)
		}
	}
}

func TestSignalAtOtherMoments(t *testing.T) {
	outside(t)
	send := func(times int) func(*fake) {
		return func(f *fake) {
			time.Sleep(time.Second)
			for range times {
				f.stop <- os.Interrupt
			}
		}
	}
	slow := func(d *desk, kind string, takes time.Duration) func(int, string, any) (wire.Answer, error) {
		return func(n int, k string, body any) (wire.Answer, error) {
			if k == kind && takes == 0 {
				return wire.Answer{}, errSilent
			}
			if k == kind {
				time.Sleep(takes)
			}
			return d.on(n, k, body)
		}
	}
	// The answer to the submit is on its way: its ID is worth a moment.
	during := send(1)
	d := &desk{turn: 99}
	got, f := run(t, Options{Submit: submit, Child: &work{}, Most: -1}, slow(d, "submit", 2*time.Second), during)
	check(t, got, 125, "DMC_RESULT id=j143 started=no state=queued exit=none code=75"+tail)
	if !d.left {
		t.Errorf("sent: %s", f.kinds())
	}
	// It does not come: 4 seconds, or a second signal.
	for times, takes := range map[int]time.Duration{1: 5 * time.Second, 2: time.Second} {
		during = send(times)
		got, _ = run(t, Options{Submit: submit, Child: &work{}, Most: -1}, slow(d, "submit", 0), during)
		check(t, got, 125, "DMC_RESULT id=none started=no state=refused exit=none code=69")
		if got.took != takes {
			t.Errorf("it took %v", got.took)
		}
	}
	// The hold is on its way: the seat goes back, and the work does not start.
	during = send(1)
	d = &desk{turn: 99, granted: true}
	w := &work{}
	got, f = run(t, Options{Ticket: "j143", Child: w, Most: -1}, slow(d, "hold", 2*time.Second), during)
	check(t, got, 125, "DMC_RESULT id=j143 started=no state=released exit=none code=4"+tail)
	if w.began || !d.end {
		t.Errorf("started %v, ended %v: %s", w.began, d.end, f.kinds())
	}
	// The same for a step: the seat stays.
	during = send(1)
	d = &desk{turn: 99, granted: true}
	got, f = run(t, Options{Lease: "j143", Child: w, Most: -1}, slow(d, "hold", 2*time.Second), during)
	check(t, got, 125, "DMC_RESULT id=j143 started=no state=released exit=none code=75"+tail)
	if d.left || d.end || w.began {
		t.Errorf("the seat has ended: %s", f.kinds())
	}
	// The seat was given while the leave was on its way.
	during = send(1)
	d = &desk{turn: 99}
	got, _ = run(t, Options{Ticket: "j143", Child: w, Most: -1}, func(n int, kind string, body any) (wire.Answer, error) {
		if kind == wire.KindLeave {
			return wire.Answer{Job: &view.Job{ID: "j143", Phase: view.PhaseClosing, Asked: asked}}, nil
		}
		return d.on(n, kind, body)
	}, during)
	check(t, got, 125, "DMC_RESULT id=j143 started=no state=released exit=none code=4"+tail)
}

func TestSignalWhileRunning(t *testing.T) {
	outside(t)
	d, w := &desk{turn: 1}, &work{lasts: time.Minute, exit: 130}
	got, _ := run(t, Options{Submit: submit, Child: w, Most: time.Second * 40}, d.on, func(f *fake) {
		time.Sleep(50 * time.Second)
		f.stop <- os.Interrupt
		f.stop <- syscall.SIGTERM
	})
	check(t, got, 130, "DMC_RESULT id=j143 started=yes state=released exit=130 code=0"+tail)
	if !slices.Equal(w.passed, []os.Signal{os.Interrupt, syscall.SIGTERM}) || got.took != 90*time.Second {
		t.Errorf("passed on: %v; it took %v", w.passed, got.took)
	}
	// After the end of the work a signal leaves 4 seconds to say so.
	got, _ = run(t, Options{Lease: "j143", Child: &work{exit: 5}, Most: -1}, func(n int, kind string, body any) (wire.Answer, error) {
		if kind == wire.KindDone {
			return wire.Answer{}, errSilent
		}
		return d.on(n, kind, body)
	}, func(f *fake) { time.Sleep(time.Second); f.stop <- syscall.SIGTERM })
	check(t, got, 5, "DMC_RESULT id=j143 started=yes state=unknown exit=5 code=0"+tail)
	if got.took != 5*time.Second {
		t.Errorf("it took %v", got.took)
	}
	// A second one leaves none.
	got, _ = run(t, Options{Lease: "j143", Child: &work{exit: 5}, Most: -1}, func(n int, kind string, body any) (wire.Answer, error) {
		if kind == wire.KindDone {
			return wire.Answer{}, errSilent
		}
		return d.on(n, kind, body)
	}, func(f *fake) {
		time.Sleep(time.Second)
		f.stop <- os.Interrupt
		time.Sleep(time.Second)
		f.stop <- os.Interrupt
	})
	check(t, got, 5, "DMC_RESULT id=j143 started=yes state=unknown exit=5 code=0"+tail)
	if got.took != 2*time.Second {
		t.Errorf("it took %v", got.took)
	}
}

func TestStep(t *testing.T) {
	outside(t)
	d := &desk{granted: true}
	var names []string
	on := func(n int, kind string, body any) (wire.Answer, error) {
		switch b := body.(type) {
		case wire.Hold:
			names = append(names, b.Step)
		case wire.Done:
			names = append(names, b.Step)
		}
		return d.on(n, kind, body)
	}
	w := &work{lasts: 40 * time.Second, exit: 1}
	got, f := run(t, Options{Lease: "j143", Child: w, Most: -1}, on, nil)
	check(t, got, 1, "DMC_RESULT id=j143 started=yes state=released exit=1 code=0"+tail)
	if f.kinds() != "hold hold done" || d.steps != 1 || d.end || w.env[0] != "DMC_JOB=j143" {
		t.Errorf("sent: %s, %+v", f.kinds(), d)
	}
	if len(names) != 3 || names[0] == "" || names[1] != names[0] || names[2] != names[0] {
		t.Errorf("names of the step: %q", names)
	}
}

func TestNested(t *testing.T) {
	set := func(job, cpus, mem string) {
		t.Setenv("DMC_JOB", job)
		t.Setenv("DMC_CPUS", cpus)
		t.Setenv("DMC_MEM", mem)
	}
	ask := func(size string, cpu, mem int64) Options {
		s := submit
		s.Size, s.Asked = size, view.Amount{CPU: cpu, Mem: mem}
		return Options{Submit: s, Child: &work{}, Most: -1}
	}
	for _, c := range []struct {
		cpus, mem string
		o         Options
		ok        bool
	}{
		{"8", "6g", ask("", 8000, 6<<30), true},
		{"8", "6g", ask("m", 0, 0), true},
		{"8", "6g", ask("auto", 0, 0), true},
		{"8", "6g", ask("", 8001, 1), false},
		{"8", "6g", ask("", 1, 6<<30+1), false},
		{"8", "6g", ask("l", 0, 0), false},
		{"1.5", "1536m", ask("", 1500, 1536<<20), true},
		{"1.5", "1536m", ask("", 1501, 1), false},
		{"1.5", "1536m", ask("", 1, 1536<<20+1), false},
		{"", "", ask("", 99000, 1<<40), true}, // only the ID was given on
		{"many", "6g", ask("", 1, 1), false},
		{"8", "six", ask("", 1, 1), false},
	} {
		set("j143", c.cpus, c.mem)
		d := &desk{granted: true}
		got, f := run(t, c.o, d.on, nil)
		if c.ok {
			check(t, got, 0, "DMC_RESULT id=j143 started=yes state=released exit=0 code=0"+tail)
			if f.kinds() != "hold done" {
				t.Errorf("sent: %s", f.kinds())
			}
		} else {
			check(t, got, 125, "DMC_RESULT id=none started=no state=refused exit=none code=2")
			if odd := c.cpus == "many" || c.mem == "six"; odd != strings.Contains(got.errs, "is not an amount") {
				t.Errorf("stderr: %s", got.errs)
			}
			if f.kinds() != "" {
				t.Errorf("sent: %s", f.kinds())
			}
		}
	}
	set("j143", "8", "6g")
	// Another runner is another seat. What it needs is only told.
	t.Setenv("DMC_RUNNER", "tests")
	o := ask("s", 0, 0)
	o.Submit.Runner = "lab"
	got, f := run(t, o, (&desk{granted: true}).on, nil)
	check(t, got, 125, "DMC_RESULT id=none started=no state=refused exit=none code=2")
	contains(t, got.errs, "lab")
	if f.kinds() != "" {
		t.Errorf("sent: %s", f.kinds())
	}
	o = ask("s", 0, 0)
	o.Submit.Runner, o.Submit.Need = "tests", []string{"windows"}
	got, _ = run(t, o, (&desk{granted: true}).on, nil)
	check(t, got, 0, "DMC_RESULT id=j143 started=yes state=released exit=0 code=0"+tail)
	contains(t, got.errs, "--need windows")

	got, _ = run(t, ask("s", 0, 0), func(int, string, any) (wire.Answer, error) {
		return wire.Answer{Code: 4, Reason: "j143 has ended: released", Job: ended(view.ResultReleased)}, nil
	}, nil)
	check(t, got, 125, "DMC_RESULT id=j143 started=no state=released exit=none code=4"+tail)
	contains(t, got.errs, "Unset DMC_JOB")
	// A dmc lease would hold a second seat while the first one waits for it.
	d := &desk{turn: 1}
	got, f = run(t, Options{Submit: submit, Most: -1}, d.on, nil)
	if got.exit != 2 || got.out != "" || f.kinds() != "" {
		t.Errorf("dmc lease: %d, %q, sent %s", got.exit, got.out, f.kinds())
	}
	contains(t, got.errs, "dmc run --lease j143")
	contains(t, got.errs, "unset DMC_JOB")
	// An ID that was given counts more than the variable.
	if got, _ := run(t, Options{Ticket: "j143", Most: -1}, d.on, nil); got.exit != 0 {
		t.Errorf("dmc wait: %d", got.exit)
	}
	if _, f := run(t, Options{Ticket: "j150", Child: &work{}, Most: 0}, d.on, nil); !strings.HasPrefix(f.kinds(), "wait") {
		t.Errorf("--ticket sent: %s", f.kinds())
	}
}

// The line about the queue comes when the place or a reason changes, not when an amount does, and every ten minutes.
func TestLinesWhileWaiting(t *testing.T) {
	outside(t)
	at := func(place int, free int64, machine string) wire.Queue {
		j := *waiting()
		j.Position = place
		j.Choices = []view.Choice{{Runner: "tests", Machine: machine, Blocks: []view.Block{{Kind: "outside", Machine: machine, Resource: "memory", Need: 6 << 30, Free: &free, Why: "w"}}}}
		return wire.Queue{Job: j, QueueLength: 4}
	}
	d := &desk{turn: 99}
	got, _ := run(t, Options{Ticket: "j143", Most: 14 * time.Minute}, d.on, func(f *fake) {
		for _, q := range []wire.Queue{at(2, 1<<30, "linux-1"), at(2, 2<<30, "linux-1"), at(1, 2<<30, "linux-1")} {
			time.Sleep(time.Second)
			f.push(t, wire.KindQueue, q)
		}
	})
	t.Log(got.errs)
	if n := strings.Count(got.errs, "place 2 of 4"); n != 1 {
		t.Errorf("the same place was told %d times", n)
	}
	contains(t, got.errs, "place 1 of 4")
	got, _ = run(t, Options{Ticket: "j143", Most: 25 * time.Minute}, d.on, nil)
	if n := strings.Count(got.errs, "place 2 of 3"); n != 3 {
		t.Errorf("in 25 minutes without a change it was told %d times", n)
	}
}

func TestAmounts(t *testing.T) {
	for bytes, want := range map[int64]string{6 << 30: "6g", 1536 << 20: "1536m", 3 << 10: "3k", 1001: "1001", 0: "0"} {
		got := mem(bytes)
		back, err := readMem(got)
		if got != want || err != nil || back != bytes {
			t.Errorf("%d: %s, back %d %v", bytes, got, back, err)
		}
	}
	for milli, want := range map[int64]string{8000: "8", 1500: "1.5", 100: "0.1", 1001: "1.001"} {
		got := cpus(milli)
		if back, err := readCPUs(got); got != want || err != nil || back != milli {
			t.Errorf("%d: %s, back %d %v", milli, got, back, err)
		}
	}
}

// A leave is cut in every way: it is said again while there is time, and the last line is the same.
func TestLeaveIsCut(t *testing.T) {
	outside(t)
	for _, c := range []struct {
		arrives bool
		away    time.Duration
		took    time.Duration
	}{{false, 0, 0}, {true, 0, 0}, {false, 2 * time.Second, 2 * time.Second}, {true, 2 * time.Second, 2 * time.Second}, {false, -1, leaveTime}} {
		d, leaves := &desk{turn: 99}, 0
		var f *fake
		ready := make(chan struct{})
		got, _ := run(t, Options{Ticket: "j143", Child: &work{}, Most: -1}, func(n int, kind string, body any) (wire.Answer, error) {
			<-ready
			if kind != wire.KindLeave {
				return d.on(n, kind, body)
			}
			if leaves++; leaves > 1 {
				return d.on(n, kind, body)
			}
			if c.arrives {
				d.on(n, kind, body)
			}
			if c.away != 0 {
				f.drop(c.away)
			}
			return wire.Answer{}, link.ErrCut
		}, func(l *fake) {
			f = l
			close(ready)
			time.Sleep(time.Second)
			f.stop <- os.Interrupt
		})
		check(t, got, 125, "DMC_RESULT id=j143 started=no state=queued exit=none code=75"+tail)
		if got.took != time.Second+c.took || (c.away >= 0) != (leaves == 2) {
			t.Errorf("%+v: %d leaves in %v", c, leaves, got.took)
		}
	}
}

// An answer that was on its way when the job ended may be older than the end: ask again at once.
func TestEndedWhileAsking(t *testing.T) {
	outside(t)
	n := 0
	got, _ := run(t, Options{Ticket: "j143", Child: &work{}, Most: -1}, func(int, string, any) (wire.Answer, error) {
		if n++; n == 1 {
			time.Sleep(2 * time.Second)
			return wire.Answer{Job: waiting()}, nil
		}
		return wire.Answer{Code: 4, Job: ended(view.ResultCancelled)}, nil
	}, func(f *fake) {
		time.Sleep(time.Second)
		f.push(t, wire.KindEnded, wire.Ended{ID: "j143", Code: 4})
	})
	check(t, got, 125, "DMC_RESULT id=j143 started=no state=cancelled exit=none code=4"+tail)
	if got.took != 2*time.Second {
		t.Errorf("it took %v", got.took)
	}
}

// A submit that is said again may find a job that has ended: only a wait says how.
func TestSubmitFindsAnEndedJob(t *testing.T) {
	outside(t)
	got, _ := run(t, Options{Submit: submit, Child: &work{}, Most: -1}, func(_ int, kind string, _ any) (wire.Answer, error) {
		if kind == wire.KindSubmit {
			return wire.Answer{Job: ended(view.ResultCancelled)}, nil
		}
		return wire.Answer{Code: 4, Job: ended(view.ResultCancelled)}, nil
	}, nil)
	check(t, got, 125, "DMC_RESULT id=j143 started=no state=cancelled exit=none code=4"+tail)
	if got.took != 0 {
		t.Errorf("it took %v", got.took)
	}
}

// The controller has the job but still looks what was there before: the work waits.
func TestNoSeatYet(t *testing.T) {
	outside(t)
	for _, o := range []Options{{Ticket: "j143", Child: &work{}, Most: -1}, {Lease: "j143", Child: &work{}, Most: -1}} {
		n := 0
		d := &desk{granted: true}
		got, _ := run(t, o, func(at int, kind string, body any) (wire.Answer, error) {
			a, err := d.on(at, kind, body)
			if n++; n == 1 {
				a.Seat = nil
			}
			return a, err
		}, nil)
		check(t, got, 0, "DMC_RESULT id=j143 started=yes state=released exit=0 code=0"+tail)
		if n < 3 {
			t.Errorf("it did not ask again")
		}
	}
}

// The work has stderr for itself: a cut that heals is not told.
func TestQuietWhileRunning(t *testing.T) {
	outside(t)
	d := &desk{granted: true}
	got, _ := run(t, Options{Ticket: "j143", Child: &work{lasts: 10 * time.Minute}, Most: -1}, func(n int, kind string, body any) (wire.Answer, error) {
		if n == 4 {
			return wire.Answer{Code: 69, Reason: "cannot store"}, nil
		}
		if n > 4 && kind == wire.KindHold {
			return wire.Answer{Code: 2, Reason: "odd"}, nil // said once, not every beat
		}
		return d.on(n, kind, body)
	}, func(f *fake) {
		time.Sleep(40 * time.Second)
		f.drop(2 * time.Minute)
	})
	check(t, got, 0, "DMC_RESULT id=j143 started=yes state=released exit=0 code=0"+tail)
	if got.errs != "dmc: odd\n" {
		t.Errorf("stderr: %q", got.errs)
	}
}

// The controller no longer wants to hear of it: that is told once, and nothing more is sent.
func TestByeWhileRunning(t *testing.T) {
	outside(t)
	for err, more := range map[error]bool{link.ErrBye: false, link.ErrLong: true} {
		d, holds := &desk{granted: true}, 0
		got, _ := run(t, Options{Ticket: "j143", Child: &work{lasts: 5 * time.Minute, exit: 2}, Most: -1}, func(n int, kind string, body any) (wire.Answer, error) {
			if kind == wire.KindHold {
				if holds++; holds > 1 {
					return wire.Answer{}, err
				}
			}
			return d.on(n, kind, body)
		}, nil)
		check(t, got, 2, "DMC_RESULT id=j143 started=yes state=released exit=2 code=0"+tail)
		if (holds > 2) != more || strings.Count(got.errs, "The work goes on") != 1 {
			t.Errorf("%v: %d holds, stderr %q", err, holds, got.errs)
		}
	}
}

func TestContextEnds(t *testing.T) {
	outside(t)
	synctest.Test(t, func(t *testing.T) {
		d := &desk{turn: 99}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		var out bytes.Buffer
		f := newFake(d.on)
		close(f.stop) // a channel that is closed is no signal
		if code := Run(ctx, Options{Link: f, Ticket: "j143", Child: &work{}, Most: -1, Stop: f.stop, Out: &out, Err: &out}); code != 125 || !d.left {
			t.Errorf("while it waits: %d, left %v", code, d.left)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		d := &desk{granted: true}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		var out bytes.Buffer
		w := &work{lasts: time.Minute, exit: 6}
		if code := Run(ctx, Options{Link: newFake(d.on), Ticket: "j143", Child: w, Most: -1, Out: &out, Err: &out}); code != 6 || !d.end || w.passed != nil {
			t.Errorf("while the work runs: %d, told %v, passed on %v", code, d.end, w.passed)
		}
	})
}

// A new connection carries the request at once, not at the next beat: the controller may have forgotten who waits.
func TestAsksOnANewConnection(t *testing.T) {
	outside(t)
	d := &desk{turn: 2}
	got, f := run(t, Options{Ticket: "j143", Child: &work{}, Most: -1}, d.on, func(f *fake) {
		time.Sleep(5 * time.Second)
		f.drop(3 * time.Second)
	})
	check(t, got, 0, "DMC_RESULT id=j143 started=yes state=released exit=0 code=0"+tail)
	if got.took != 8*time.Second {
		t.Errorf("it took %v: %s", got.took, f.kinds())
	}
}

// A name from the controller cannot look like a second field.
func TestNamesAreCleaned(t *testing.T) {
	outside(t)
	bad := seat
	bad.SSH = "linux-1 x DMC_JOB=j1\u200b"
	w := &work{}
	run(t, Options{Ticket: "j143", Child: w, Most: -1}, func(_ int, kind string, _ any) (wire.Answer, error) {
		return wire.Answer{Job: waiting(), Seat: &bad}, nil
	}, nil)
	if w.env[2] != "DMC_MACHINE=linux-1_x_DMC_JOB=j1" {
		t.Errorf("%q", w.env[2])
	}
}

// The last line is a line of its own, whatever the work has printed before it.
func TestLastLineStandsAlone(t *testing.T) {
	outside(t)
	got, _ := run(t, Options{Ticket: "j143", Child: &work{}, Most: -1}, (&desk{granted: true}).on, nil)
	if want := "\nDMC_RESULT id=j143 started=yes state=released exit=0 code=0" + tail + "\n"; got.out != want {
		t.Errorf("stdout %q", got.out)
	}
	got, _ = run(t, Options{Ticket: "j143", Child: &work{fails: errors.New("no")}, Most: -1}, (&desk{granted: true}).on, nil)
	if !strings.HasPrefix(got.out, "DMC_RESULT") {
		t.Errorf("stdout %q", got.out)
	}
}

// The time ends while the hold is on its way: the controller may have it, so the seat goes back.
func TestTimeEndsDuringTheHold(t *testing.T) {
	outside(t)
	for _, c := range []struct {
		o    Options
		away bool
		last string
	}{
		{Options{Ticket: "j143"}, false, "state=released exit=none code=4"},
		{Options{Ticket: "j143"}, true, "state=unknown exit=none code=69"},
		{Options{Lease: "j143"}, false, "state=released exit=none code=75"},
		{Options{Lease: "j143"}, true, "state=unknown exit=none code=69"}, // it never heard what the job asked for
	} {
		d, w := &desk{granted: true}, &work{}
		var f *fake
		ready := make(chan struct{})
		c.o.Child, c.o.Most = w, 2*time.Minute
		got, _ := run(t, c.o, func(n int, kind string, body any) (wire.Answer, error) {
			<-ready
			a, err := d.on(n, kind, body)
			if kind == wire.KindHold {
				if c.away {
					f.drop(-1)
				}
				return wire.Answer{}, errSilent
			}
			return a, err
		}, func(l *fake) { f = l; close(ready) })
		c.last += tail
		if c.away && c.o.Lease != "" {
			c.last = strings.TrimSuffix(c.last, tail)
		}
		check(t, got, 125, "DMC_RESULT id=j143 started=no "+c.last)
		if w.began || d.end != (c.o.Lease == "" && !c.away) || d.steps == 1 != (c.o.Lease != "" && !c.away) {
			t.Errorf("started %v, %+v", w.began, d)
		}
	}
}

// slow is a stderr that takes a moment for its first line. A signal comes in that time.
type slow struct {
	stop chan os.Signal
	once sync.Once
}

func (s *slow) Write(b []byte) (int, error) {
	s.once.Do(func() {
		time.Sleep(flushTime / 2)
		s.stop <- os.Interrupt
	})
	return len(b), nil
}

// A signal that is there when the hold has been answered, but was not taken yet, still stops the start.
func TestSignalWithTheHold(t *testing.T) {
	outside(t)
	synctest.Test(t, func(t *testing.T) {
		d, w := &desk{granted: true}, &work{}
		f := newFake(func(n int, kind string, body any) (wire.Answer, error) {
			a, err := d.on(n, kind, body)
			if kind == wire.KindSubmit {
				a.Job.Notices, a.Seat = []string{"a line for stderr"}, &seat
			}
			return a, err
		})
		var out bytes.Buffer
		code := Run(t.Context(), Options{Link: f, Submit: submit, Child: w, Most: -1, Stop: f.stop, Out: &out, Err: &slow{stop: f.stop}})
		if w.began || !d.end || code != 125 || !strings.Contains(f.kinds(), "hold") {
			t.Errorf("started %v, ended %v, exit code %d: %s", w.began, d.end, code, f.kinds())
		}
	})
}

// A script puts the names of the seat into its commands: one that reads as an option never gets there, and the seat goes back.
func TestNamesThatLookLikeOptions(t *testing.T) {
	outside(t)
	for _, spoil := range []func(*wire.Seat){
		func(s *wire.Seat) { s.SSH = "-oProxyCommand=calc" },
		func(s *wire.Seat) { s.SSH = "\u200b-oProxyCommand=calc" }, // the first sign is not shown and not given on
		func(s *wire.Seat) { s.Runner = "-x" },
		func(s *wire.Seat) { s.Machine = "-x" },
		func(s *wire.Seat) { s.Project = "-x" },
		func(s *wire.Seat) { s.SSH = "linux-1\nDMC_JOB=j1" },
	} {
		bad := seat
		spoil(&bad)
		for _, o := range []Options{{Ticket: "j143", Child: &work{}, Most: -1}, {Lease: "j143", Child: &work{}, Most: -1}, {Submit: submit, Most: -1}} {
			d := &desk{granted: true, turn: 1}
			released := false
			got, _ := run(t, o, func(n int, kind string, body any) (wire.Answer, error) {
				if released = kind == wire.KindRelease; released {
					return wire.Answer{Job: waiting()}, nil
				}
				a, err := d.on(n, kind, body)
				if a.Seat != nil {
					a.Seat = &bad
				}
				return a, err
			}, nil)
			contains(t, got.errs, "Tell the owner")
			if o.Child == nil {
				if got.exit != 69 || !released || got.out != "JOB=j143\n" {
					t.Errorf("dmc lease: %d %q, given back %v", got.exit, got.out, released)
				}
				continue
			}
			check(t, got, 125, "DMC_RESULT id=j143 started=no state=released exit=none code=69"+tail)
			if o.Child.(*work).began || (o.Lease == "") != d.end || (o.Lease != "") != (d.steps == 1) {
				t.Errorf("%+v: started, or not given back: %+v", o, d)
			}
		}
	}
}

// stuck is a stderr that nobody reads.
type stuck chan struct{}

func (s stuck) Write(b []byte) (int, error) {
	<-s
	return len(b), nil
}

func TestStuckStderr(t *testing.T) {
	outside(t)
	synctest.Test(t, func(t *testing.T) {
		f := newFake((&desk{turn: 99}).on)
		errs := make(stuck)
		defer close(errs)
		go func() {
			for i := range 300 { // more lines than are kept
				q := wire.Queue{Job: *waiting(), QueueLength: 400}
				q.Job.Position = 400 - i
				f.push(t, wire.KindQueue, q)
			}
		}()
		start := time.Now()
		code := Run(t.Context(), Options{Link: f, Ticket: "j143", Most: 20 * time.Minute, Stop: f.stop, Out: &bytes.Buffer{}, Err: errs})
		if n := strings.Count(f.kinds(), "wait"); code != 75 || n < 40 || time.Since(start) > 20*time.Minute+5*time.Second {
			t.Errorf("exit code %d, %d waits in %v", code, n, time.Since(start))
		}
	})
}

// The seat may be given while the leave after --wait is on its way, after the last question.
func TestSeatAtTheEndOfTheTime(t *testing.T) {
	outside(t)
	for _, c := range []struct {
		phase string
		child bool
		exit  int
		sent  string
	}{
		{view.PhaseClosing, false, 4, "submit wait leave"},
		{view.PhaseClosing, true, 125, "submit wait leave"},
		{view.PhaseRunning, false, 0, "submit wait leave wait"}, // somebody else counts on it, so it is still there
	} {
		o := Options{Submit: submit}
		if c.child {
			o.Child = &work{}
		}
		d := &desk{turn: 2}
		got, f := run(t, o, func(n int, kind string, body any) (wire.Answer, error) {
			if kind == wire.KindLeave {
				j := waiting()
				j.Phase = c.phase
				return wire.Answer{Job: j}, nil
			}
			return d.on(n, kind, body)
		}, nil)
		if got.exit != c.exit || f.kinds() != c.sent || (c.exit == 0) != strings.Contains(got.out, "MACHINE=linux-1\n") {
			t.Errorf("%+v: exit code %d, sent %s, %q", c, got.exit, f.kinds(), got.out)
		}
		switch {
		case c.child:
			check(t, got, 125, "DMC_RESULT id=j143 started=no state=released exit=none code=4"+tail)
		case c.exit != 0:
			contains(t, got.errs, "came at the same moment")
		}
	}
	// A signal ends it also when the seat is still there.
	got, f := run(t, Options{Ticket: "j143", Most: -1}, func(n int, kind string, body any) (wire.Answer, error) {
		j := waiting()
		if kind == wire.KindLeave {
			j.Phase = view.PhaseRunning
		}
		return wire.Answer{Job: j}, nil
	}, func(f *fake) { time.Sleep(time.Second); f.stop <- os.Interrupt })
	if got.exit != 75 || f.kinds() != "wait leave" {
		t.Errorf("a signal: %d, sent %s", got.exit, f.kinds())
	}
}

// The time of --wait is over, and one more question goes out. An agent that looks what was there before keeps the seat from being told,
// so only the answer shows it. Whatever comes instead, the command ends soon and with the code for it.
func TestTheLastQuestion(t *testing.T) {
	outside(t)
	granted, closing := waiting(), waiting()
	granted.Phase, closing.Phase = view.PhaseGranted, view.PhaseClosing
	type on = func(f *fake, n int) (wire.Answer, error) // n counts the waits
	say := func(a wire.Answer) on { return func(*fake, int) (wire.Answer, error) { return a, nil } }
	silent := func(*fake, int) (wire.Answer, error) { return wire.Answer{}, errSilent }
	cut := func(away time.Duration) on {
		return func(f *fake, n int) (wire.Answer, error) {
			if n > 1 {
				return wire.Answer{Job: granted, Seat: &seat}, nil
			}
			f.drop(away)
			return wire.Answer{}, link.ErrCut
		}
	}
	for name, c := range map[string]struct {
		wait  on
		leave wire.Answer
		slow  time.Duration // until the answer to the leave
		code  int
		state string // of dmc run
		took  time.Duration
		sent  string // by dmc lease, after the submit
	}{
		"a seat": {wait: say(wire.Answer{Job: granted, Seat: &seat}), sent: "wait"},
		"a seat that is told later": {wait: func(_ *fake, n int) (wire.Answer, error) {
			if n < 3 {
				return wire.Answer{Job: granted}, nil
			}
			return wire.Answer{Job: granted, Seat: &seat}, nil
		}, took: 2 * troubleTime, sent: "wait wait wait"},
		"a push and no answer": {wait: func(f *fake, _ int) (wire.Answer, error) {
			time.Sleep(time.Second)
			f.push(t, wire.KindSeat, wire.Granted{Seat: seat})
			return wire.Answer{}, errSilent
		}, took: time.Second, sent: "wait"},
		"a push after the time": {wait: func(f *fake, _ int) (wire.Answer, error) {
			time.Sleep(leaveTime + time.Second/2) // the answer to the leave is on its way for a second
			f.push(t, wire.KindSeat, wire.Granted{Seat: seat})
			return wire.Answer{Job: granted, Seat: &seat}, nil
		}, leave: wire.Answer{Job: closing}, slow: time.Second, code: 4, state: "released", took: leaveTime + time.Second, sent: "wait leave"},
		"still in the queue":        {wait: say(wire.Answer{Job: waiting()}), leave: wire.Answer{Job: waiting()}, code: 75, state: "queued", sent: "wait leave"},
		"cancelled":                 {wait: say(wire.Answer{Code: 4, Job: ended(view.ResultCancelled)}), code: 4, state: "cancelled", sent: "wait"},
		"replaced":                  {wait: say(wire.Answer{Code: 75, Job: waiting()}), code: 75, state: "queued", sent: "wait"},
		"lost":                      {wait: say(wire.Answer{Code: 76, Job: ended(view.ResultLost)}), code: 76, state: "lost", sent: "wait"},
		"no disk":                   {wait: say(wire.Answer{Code: 69, Reason: "cannot store"}), code: 69, state: "queued", took: leaveTime, sent: "wait"},
		"silence":                   {wait: silent, leave: wire.Answer{Job: waiting()}, code: 75, state: "queued", took: leaveTime, sent: "wait leave"},
		"a cut":                     {wait: cut(2 * time.Second), took: 2 * time.Second, sent: "wait wait"},
		"the connection stays away": {wait: cut(-1), code: 69, state: "queued", took: leaveTime, sent: "wait"},
		"a signal": {wait: func(f *fake, _ int) (wire.Answer, error) {
			time.Sleep(time.Second)
			f.stop <- os.Interrupt
			return wire.Answer{}, errSilent
		}, leave: wire.Answer{Job: waiting()}, code: 75, state: "queued", took: time.Second, sent: "wait leave"},
	} {
		for _, child := range []Child{nil, &work{}} {
			what := name + ", dmc lease"
			if child != nil {
				what = name + ", dmc run"
			}
			t.Run(what, func(t *testing.T) {
				var f *fake
				ready := make(chan struct{})
				waits := 0
				got, _ := run(t, Options{Submit: submit, Child: child}, func(_ int, kind string, _ any) (wire.Answer, error) { // --wait 0
					<-ready
					switch kind {
					case wire.KindSubmit:
						return wire.Answer{Job: waiting(), QueueLength: 3}, nil
					case wire.KindWait:
						waits++
						return c.wait(f, waits)
					case wire.KindLeave:
						time.Sleep(c.slow)
						return c.leave, nil
					}
					return wire.Answer{Job: granted, Seat: &seat}, nil
				}, func(l *fake) { f = l; close(ready) })
				sent := "submit " + c.sent
				if child != nil {
					last := "DMC_RESULT id=j143 started=yes state=released exit=0 code=0"
					if c.code == 0 {
						sent += " hold done"
						check(t, got, 0, last+tail)
					} else {
						check(t, got, 125, fmt.Sprintf("DMC_RESULT id=j143 started=no state=%s exit=none code=%d", c.state, c.code)+tail)
					}
				} else if got.exit != c.code || (c.code == 0) != strings.Contains(got.out, "MACHINE=linux-1\n") {
					t.Errorf("exit code %d, want %d: %q\n%s", got.exit, c.code, got.out, got.errs)
				}
				if got.took != c.took || f.kinds() != sent {
					t.Errorf("sent %s in %v, want %s in %v", f.kinds(), got.took, sent, c.took)
				}
			})
		}
	}
}

// When the controller has said already that it cannot do it now, the end of --wait needs no further question.
func TestNoLastQuestionInTrouble(t *testing.T) {
	outside(t)
	got, f := run(t, Options{Submit: submit, Most: 42 * time.Second}, func(_ int, kind string, _ any) (wire.Answer, error) {
		if kind == wire.KindSubmit {
			return wire.Answer{Job: waiting(), QueueLength: 3}, nil
		}
		return wire.Answer{Code: 69, Reason: "cannot store"}, nil
	}, nil)
	if got.exit != 69 || got.took != 42*time.Second || f.kinds() != "submit wait wait wait" {
		t.Errorf("exit code %d after %v, sent %s", got.exit, got.took, f.kinds())
	}
}

// --wait 0 finds room, but an agent still looks what was there before. To leave now would give the seat back, each time.
func TestGivenAtTheEndOfTheTime(t *testing.T) {
	outside(t)
	for _, c := range []struct{ looked, round, most time.Duration }{{8 * time.Second, 0, givenTime}, {time.Hour, 0, givenTime}, {20 * time.Second, 9 * time.Second, 23 * time.Second}} {
		looked := c.looked
		for _, child := range []Child{nil, &work{}} {
			begun := time.Time{}
			got, f := run(t, Options{Submit: submit, Child: child}, func(_ int, kind string, _ any) (wire.Answer, error) {
				if begun.IsZero() {
					begun = time.Now()
				}
				j := waiting()
				j.Phase = view.PhaseGranted
				if kind == wire.KindLeave {
					j.Phase = view.PhaseClosing
				}
				a := wire.Answer{Job: j}
				if time.Since(begun) >= looked {
					a.Seat = &seat
				}
				return a, nil
			}, func(f *fake) {
				f.mu.Lock()
				defer f.mu.Unlock()
				f.state.Welcome.Round = c.round.Milliseconds()
			})
			left := strings.Contains(f.kinds(), "leave")
			if (got.exit == 0) != (looked < c.most) || left == (got.exit == 0) || got.took > c.most {
				t.Errorf("looked after %v: exit code %d after %v, sent %s", looked, got.exit, got.took, f.kinds())
			}
		}
	}
}

// Times of day stand in the zone of the controller, and with a day only when it is another one: also after the controller was off
// for so long that the job has waited less than the time since it came.
func TestTimesWhileWaiting(t *testing.T) {
	outside(t)
	for offset, want := range map[int]string{7 * 60 * 60: "is paused until 10:00\n", 0: "is paused until 03:00 UTC\n"} {
		synctest.Test(t, func(t *testing.T) { // it begins at midnight in UTC
			j := *waiting()
			j.Arrived, j.Waited = time.Now().UTC().Add(-11*time.Hour), 60*60
			j.Choices = []view.Choice{{Runner: "tests", Machine: "linux-1", Blocks: []view.Block{{Kind: "paused", Machine: "linux-1", Ends: time.Now().UTC().Add(3 * time.Hour)}}}}
			f := newFake(func(int, string, any) (wire.Answer, error) { return wire.Answer{Job: &j, QueueLength: 3}, nil })
			f.state.Welcome.Offset = offset
			var errs bytes.Buffer
			Run(t.Context(), Options{Link: f, Ticket: "j143", Stop: f.stop, Out: &bytes.Buffer{}, Err: &errs})
			contains(t, errs.String(), want)
		})
	}
}

type gone struct{}

func (gone) Write([]byte) (int, error) { return 0, errors.New("nobody reads") }

// The seat of a dmc lease is there, but its caller never hears of it.
func TestSeatThatCannotBePrinted(t *testing.T) {
	outside(t)
	synctest.Test(t, func(t *testing.T) {
		f := newFake((&desk{granted: true}).on)
		var errs bytes.Buffer
		code := Run(t.Context(), Options{Link: f, Ticket: "j143", Most: -1, Stop: f.stop, Out: gone{}, Err: &errs})
		if code != 1 {
			t.Errorf("exit code %d", code)
		}
		contains(t, errs.String(), "nobody reads. dmc wait j143 shows it again")
	})
}

func TestKilledWork(t *testing.T) {
	outside(t)
	for _, c := range []struct {
		exit, seen int64
		want       string
	}{
		{137, 0, "often for lack of memory. dmc job j143 shows"},
		{137, 2, "2 times something in its containers was killed"},
		{143, 0, ""},
	} {
		d := &desk{turn: 1}
		got, _ := run(t, Options{Submit: submit, Child: &work{exit: c.exit}, Most: -1}, func(n int, kind string, body any) (wire.Answer, error) {
			a, err := d.on(n, kind, body)
			if kind == wire.KindDone {
				a.Job.OOM = c.seen
			}
			return a, err
		}, nil)
		contains(t, got.errs, c.want)
		if n := strings.Count(got.errs, "killed"); n > 1 || (n == 1) != (c.want != "") {
			t.Errorf("%+v: %s", c, got.errs)
		}
	}
}
