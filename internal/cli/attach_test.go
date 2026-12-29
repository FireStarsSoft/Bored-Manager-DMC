package cli

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/hold"
	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// computer2 is win-2 with what jobs have left there: frames for each word of a request, a kind and its data.
type computer2 struct {
	mu   sync.Mutex
	says map[string][]string
	got  []hold.Request
	at   string // the alias that was used
}

func (c *computer2) dial(context.Context) (io.ReadWriteCloser, error) {
	fromR, fromW := io.Pipe()
	toR, toW := io.Pipe()
	go func() {
		defer fromW.Close()
		io.WriteString(fromW, `{"hold":1,"version":"9.9.9"}`+"\n")
		r := bufio.NewReader(toR)
		text, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		go io.Copy(io.Discard, r)
		var q hold.Request
		json.Unmarshal(text, &q)
		c.mu.Lock()
		c.got = append(c.got, q)
		frames := c.says[q.Want+q.Step]
		c.mu.Unlock()
		for _, f := range frames {
			b := binary.BigEndian.AppendUint32([]byte{f[0]}, uint32(len(f)-1))
			fromW.Write(append(b, f[1:]...))
		}
	}()
	return struct {
		io.Reader
		io.WriteCloser
	}{fromR, toW}, nil
}

// words are the requests that came, without those for a list.
func (c *computer2) words() (all string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, q := range c.got {
		if q.Want != "list" {
			all += q.Want + q.Step + " "
		}
	}
	return strings.TrimSpace(all)
}

func onWin2(t *testing.T, says map[string][]string) *computer2 {
	c := &computer2{says: says}
	old, often := thereBy, releaseAgain
	thereBy = func(alias string, _ bool) link.Dialer { c.at = alias; return c.dial }
	releaseAgain = 50 * time.Millisecond
	t.Cleanup(func() { thereBy, releaseAgain = old, often })
	return c
}

const listed = `s{"what":"listed"}`

func TestAttachAndStopAreRefused(t *testing.T) {
	outside(t)
	works := view.Job{ID: "j1", Project: "shop", Phase: view.PhaseRunning, Runner: "win-2", Machine: "win-2", From: "win-1"}
	jobs := map[string]*view.Job{}
	for id, change := range map[string]func(*view.Job){
		"j1": func(*view.Job) {}, "j2": func(j *view.Job) { j.Phase, j.Runner = view.PhaseQueued, "" }, "j3": func(j *view.Job) { j.Phase, j.Runner = view.PhaseEnded, "" },
		"j4": func(j *view.Job) { j.Runner, j.Machine = "old", "win-1" }, "j5": func(j *view.Job) { j.From = "linux-1" }, "j6": func(j *view.Job) { j.Runner = "removed" },
	} {
		j := works
		j.ID = id
		change(&j)
		jobs[id] = &j
	}
	for _, c := range []struct {
		args string
		code int
		says string
	}{
		{"attach j2", 2, "dmc run --ticket j2 --"},
		{"stop j2", 2, "dmc cancel j2"},
		{"attach j3", 4, "before it had a seat"},
		{"stop j3", 4, "before it had a seat"},
		{"attach j4", 3, "was not sent with --there"},
		{"stop j4", 3, "dmc release j4 only gives its seat back"},
		{"attach j5", 3, "j5 was sent from linux-1: type this there"},
		{"attach j6", 3, "no way to the runner removed"},
		{"attach j1", 3, "win-2 has nothing of j1"},
		{"stop j1", 3, "win-2 has nothing of j1"},
		{"stop j5", 3, "win-2 has nothing of j5"}, // from anywhere
		{"attach j9", 69, "says nothing about j9"},
	} {
		l, far := with(t, farAway(jobs)), onWin2(t, map[string][]string{"list": {listed}})
		word, id, _ := strings.Cut(c.args, " ")
		out, errs, code := main(word, id)
		if !strings.Contains(errs, c.says) || far.words() != "" {
			t.Errorf("%s: %q, and over there came %q", c.args, errs, far.words())
		}
		if word == "attach" {
			if _, last, _ := strings.Cut(out, " code="); code != 125 || !strings.Contains(out, "DMC_RESULT id="+id+" started=no") || strings.TrimSpace(last) != itoa(c.code) {
				t.Errorf("%s: code %d, %q", c.args, code, out)
			}
		} else if code != c.code || out != "" {
			t.Errorf("%s: code %d, %q", c.args, code, out)
		}
		for _, q := range l.asked {
			if !strings.HasPrefix(q, wire.KindRead+" ") {
				t.Errorf("%s: asked %q", c.args, l.asked)
			}
		}
	}
	if _, errs, code := main("attach"); code != 2 || !strings.Contains(errs, "<id> is missing") {
		t.Errorf("%d, %q", code, errs)
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestStop(t *testing.T) {
	const (
		one   = `f{"project":"shop","job":"j1","state":"running"}`
		stepA = `f{"project":"shop","job":"j1","step":"sa","state":"running"}`
		stepB = `f{"project":"shop","job":"j1","step":"sb","state":"ended","end":{"what":"ended","exit":0}}`
		run   = `s{"what":"running","asked":1}`
	)
	outside(t)
	for name, c := range map[string]struct {
		says     map[string][]string
		busy     int // so often a release is answered with code 5
		over     bool
		code     int
		words    string // what was sent
		releases int
		text     string
	}{
		"alone": {map[string][]string{"list": {one, listed}, "stop": {run, `s{"what":"ended","exit":137}`}}, 0, false, 0, "stop", 1,
			"j1 has ended with exit code 137\ndmc: what it has printed is kept for 7 days: dmc attach j1\ndmc: j1 has given its seat back"},
		"just died": {map[string][]string{"list": {one, listed}, "stop": {run, `s{"what":"ended","exit":3}`}}, 3, false, 0, "stop", 4, "Trying for 1 seconds"},
		"connected": {map[string][]string{"list": {one, listed}, "stop": {`s{"what":"running","asked":1,"held":true}`, `s{"what":"ended","exit":3,"held":true}`}}, 0, false, 0, "stop", 0,
			"connected to j1 has its output, and gives the seat back"},
		"steps": {map[string][]string{"list": {stepB, stepA, listed}, "stopsa": {run, `s{"what":"ended","exit":3}`}}, 0, false, 0, "stopsa", 1,
			"step 1 of 2 of j1 has ended with exit code 0\ndmc: step 2 of 2 of j1 has ended with exit code 3"},
		"a script works": {map[string][]string{"list": {stepB, listed}}, 1000, false, 5, "", -1, "a dmc run on linux-1 still works in its seat"},
		"lost":           {map[string][]string{"list": {one, listed}, "stop": {`s{"what":"lost","why":"its holder is gone"}`}}, 0, false, 0, "stop", 1, "j1 is lost: its holder is gone"},
		"over":           {map[string][]string{"list": {strings.Replace(stepB, `"step":"sb",`, "", 1), listed}}, 0, true, 0, "", 0, "kept for 7 days"},
		"too old":        {map[string][]string{"list": {one, listed}, "stop": {`s{"what":"refused","code":69,"why":"too old for stop"}`}}, 0, false, 69, "stop", 0, "too old for stop\ndmc: j1 keeps its seat"},
		"broken":         {map[string][]string{"list": {one, `f{"job":"shop-j1-sc","wrong":"job.json: version 2"}`, listed}, "stop": {run, `s{"what":"ended"}`}}, 0, false, 69, "stop", 0, "version 2"},
	} {
		t.Run(name, func(t *testing.T) {
			j := &view.Job{ID: "j1", Project: "shop", Phase: view.PhaseRunning, Runner: "win-2-wsl", Machine: "win-2/wsl", From: "linux-1"}
			if c.over {
				j.Phase = view.PhaseEnded
			}
			releases, look := 0, farAway(map[string]*view.Job{"j1": j})
			with(t, func(kind string, body []byte) (wire.Answer, error) {
				if kind == wire.KindDone {
					return wire.Answer{}, nil // see mayEnd
				}
				if kind == wire.KindRelease {
					if releases++; releases <= c.busy {
						return wire.Answer{Code: 5, Reason: "another command works there"}, nil
					}
					return wire.Answer{Job: &view.Job{ID: "j1", Phase: view.PhaseEnded}}, nil
				}
				a, err := look(kind, body)
				var v view.Answer
				json.Unmarshal(a.View, &v)
				v.Controller.Times = map[string]int64{"holder_lost": 1}
				return pack(&v), err
			})
			far := onWin2(t, c.says)
			out, errs, code := main("stop", "j1")
			if code != c.code || out != "" || !strings.Contains(errs, c.text) || far.words() != c.words || far.at != "win-2" {
				t.Errorf("code %d, %q, %q over %s\n%s", code, out, far.words(), far.at, errs)
			}
			if c.releases >= 0 && releases != c.releases || c.releases < 0 && releases < 3 {
				t.Errorf("%d times a release", releases)
			}
		})
	}
}
