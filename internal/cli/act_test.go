package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

func TestCommandsThatChange(t *testing.T) {
	_, now := example(t, "job.json") // 2026-12-27 in the zone +07:00
	job := func(j view.Job) wire.Answer { return wire.Answer{Job: &j} }
	for _, c := range []struct {
		args   string
		answer wire.Answer
		asked  string
		say    string
	}{
		{"release j7", job(view.Job{Phase: view.PhaseEnded}), `release {"id":"j7"}`, "j7 has given its seat back"},
		{"release j7", job(view.Job{Phase: view.PhaseClosing, Parts: []view.Part{{Kind: "container", Name: "db\x1b[31m"}}}), `release {"id":"j7"}`,
			"j7 is closing: its seat is free when nothing of it runs any more. Still there: container db"},
		{"cancel j7", wire.Answer{}, `cancel {"id":"j7"}`, "j7 is out of the queue"},
		{"drop j7", job(view.Job{Machine: "linux-1"}), `drop {"id":"j7"}`, "j7 is removed. linux-1 takes no new job until"},
		{"drop j7", job(view.Job{}), `drop {"id":"j7"}`, "j7 is removed"},
		{"pause win-1 --for 2h", wire.Answer{Left: []view.Job{{ID: "j3", Name: "e2e", Project: "shop", Machine: "win-1/wsl"}}}, `pause {"machine":"win-1","paused":true,"for_s":7200}`,
			"win-1 takes no new job for 2 h 00. Still there:\n  j3 e2e of shop on win-1/wsl, not started"},
		{"pause win-1", wire.Answer{}, `pause {"machine":"win-1","paused":true}`, "until dmc resume win-1. No job has a seat there"},
		{"resume win-1", wire.Answer{}, `pause {"machine":"win-1","paused":false}`, "win-1 is no longer paused"},
		{"allow lab-1 --project shop --until 2026-12-31", wire.Answer{}, `allow {"machine":"lab-1","project":"shop","until":"2027-01-01T00:00:00+07:00"}`,
			"shop may use lab-1 until the end of 2026-12-31"},
		{"allow lab-1 --project shop --until 2026-12-26", wire.Answer{}, `allow {"machine":"lab-1","project":"shop","until":"2026-12-27T00:00:00+07:00"}`,
			"shop may no longer use lab-1"},
	} {
		l := with(t, func(kind string, _ []byte) (wire.Answer, error) {
			if kind == wire.KindRead {
				return pack(now), nil
			}
			return c.answer, nil
		})
		out, errs, code := main(strings.Fields(c.args)...)
		if code != 0 || out != "" || !strings.Contains(errs, c.say) || strings.Contains(errs, "\x1b") {
			t.Errorf("%s: code %d, %q, %q", c.args, code, out, errs)
		}
		if !slices.Contains(l.asked, c.asked) || len(l.asked) > 2 {
			t.Errorf("%s asked %q, want %q", c.args, l.asked, c.asked)
		}
	}
	// The end of a pause does not open a machine that is untested, nor one inside it.
	for name, says := range map[string]string{
		"win-1":     "win-1 is no longer paused, but it stays closed: win-1 is not tested yet. dmc agent add win-1 tests it and opens it\n",
		"m1":        "m1 is no longer paused, but it stays closed: win-1 is not tested yet. dmc agent add win-1 tests it and opens it\n",
		"win-1/wsl": "win-1/wsl is no longer paused, but it stays closed: win-1 is not tested yet. dmc agent add win-1 tests it and opens it\n",
		"linux-1":   "linux-1 is no longer paused\n",
	} {
		_, a := example(t, "job.json")
		for i := range a.Machines {
			a.Machines[i].Untested = a.Machines[i].Name == "win-1"
		}
		for i := range a.Runners {
			a.Runners[i].SSH = a.Runners[i].Name
		}
		with(t, func(kind string, _ []byte) (wire.Answer, error) {
			if kind == wire.KindRead {
				return pack(a), nil
			}
			return wire.Answer{}, nil
		})
		if _, errs, code := main("resume", name); code != 0 || errs != "dmc: "+says {
			t.Errorf("resume %s: %d, %q", name, code, errs)
		}
	}
	// Where jobs are only typed there is no test, so none is promised.
	_, a := example(t, "job.json")
	for i := range a.Machines {
		a.Machines[i].Untested = a.Machines[i].Name == "win-1"
	}
	for i := range a.Runners {
		a.Runners[i].SSH = ""
	}
	with(t, func(kind string, _ []byte) (wire.Answer, error) {
		if kind == wire.KindRead {
			return pack(a), nil
		}
		return wire.Answer{}, nil
	})
	if _, errs, code := main("resume", "win-1"); code != 0 || errs != "dmc: win-1 is no longer paused, but it stays closed: win-1 is not tested yet. dmc agent add win-1 opens it\n" {
		t.Errorf("resume win-1, without an ssh: %d, %q", code, errs)
	}
	for _, args := range []string{"release j7", "drop j7", "pause win-1", "allow lab-1 --project shop --until 2026-12-31"} {
		with(t, says(wire.Answer{Code: 2, Reason: "only the owner may do that"}))
		if _, errs, code := main(strings.Fields(args)...); code != 2 || errs != "dmc: only the owner may do that\n" {
			t.Errorf("%s, refused: %d, %q", args, code, errs)
		}
	}
}
