package cli

import (
	"context"
	"crypto/sha256"
	"fmt"
	"hash"
	"io"
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// What dmc test --full does after the quick part, in a seat of its own. The scripts for it are in fullwork.go.

var fullSize = view.Amount{CPU: 2000, Mem: 1 << 30}

// What the step load uses, and between what its measured peak has to be.
var (
	loadMem   = int64(512 << 20)
	leastPeak = view.Amount{CPU: 1500, Mem: 400 << 20}
	mostPeak  = view.Amount{CPU: 2500, Mem: 800 << 20}
)

// dataBytes is how much the step data sends in each direction.
var dataBytes = int64(64 << 20)

// fullLimits are how long its parts may take. all is for a runner with everything, the quick part too.
type fullLimits struct {
	all, seat, data, load, cut, stop, container, clean time.Duration
	ends                                               time.Duration // of stop: from the wish to the end
	seen                                               time.Duration // of load: until the controller has the numbers
}

// Tests have less.
var fullTimes = fullLimits{all: 10 * time.Minute, seat: 2 * time.Minute, data: 3 * time.Minute, load: time.Minute, cut: time.Minute, stop: 45 * time.Second,
	container: 75 * time.Second, clean: 20 * time.Second, ends: 25 * time.Second, seen: 10 * time.Second}

// usualImage is the one for the step container when --image names none. Its name has to have the sha256: then it is the same everywhere. As long
// as it is empty, that step is only done with --image.
const usualImage = ""

// imageName keeps everything out that a shell, or docker as a flag, would read as something else, and what is not the same image everywhere.
var imageName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,254}@sha256:[0-9a-f]{64}$`)

// listImages tells where such a name comes from.
const listImages = "docker images --digests lists them there"

func fullStage() stage {
	return stage{fullName, "looks how a longer job goes to", fullSize, fullTimes.seat, fullTimes.all, (*trial).fullWork}
}

// fullWork is work for the second seat. After a step that has failed only clean is done.
func (t *trial) fullWork(ctx context.Context, env []string) int64 {
	since := time.Now()
	s, blocked := t.spot(env)
	held := s != nil && s.held
	docker := t.m.Kind != view.KindWindows && slices.Contains(t.r.Labels, "docker")
	unit := !held && t.m.Kind == view.KindLinux // a job without dmc-agent is only measured as a unit
	if blocked.result == "" && (held || docker) {
		own, stop := context.WithTimeout(ctx, t.within())
		blocked = s.find(ctx, own, t.within())
		stop()
	}
	needs := "it needs dmc-agent on " + t.outer.Name
	from := len(t.Steps)
	over := false
	for _, step := range []struct {
		name   string
		has    bool   // this sort of machine
		nobody string // why it does not
		do     func(context.Context, *spot) verdict
	}{
		{"data", held, needs, t.data},
		{"load", unit || held && t.m.Kind != view.KindWSL, "nothing measures there what a job uses", func(ctx context.Context, s *spot) verdict { return t.load(ctx, s, unit) }},
		{"cut", held, needs, t.broke},
		{"stop", held, needs, t.ends},
		{"container", docker, "its runner has no label docker", t.container},
	} {
		switch {
		case !step.has:
			t.did(step.name, time.Now(), verdict{testNowhere, step.nobody, ""})
		case !over:
			v := blocked
			if v.result == "" {
				since = time.Now()
				v = step.do(ctx, s)
			}
			t.did(step.name, since, v)
			over = v.result == testFailed || blocked.result != "" || ctx.Err() != nil
		}
	}
	since = time.Now()
	reached := blocked.result == ""
	t.did("clean", since, t.clean(ctx, s, reached && docker, reached && (unit || held && t.m.Kind == view.KindLinux)))
	code := int64(codeOK)
	for _, step := range t.Steps[from:] {
		switch step.Result {
		case testFailed:
			return 1
		case testSkipped:
			code = codeFull
		}
	}
	return code
}

// send lets a command do its part of a step, within its own time. words is what it has said on stderr.
func (t *trial) send(ctx context.Context, s *spot, within time.Duration, e errand) (got outcome, words string, v verdict) {
	own, stop := context.WithTimeout(ctx, within)
	defer stop()
	got, err := s.do(own, e)
	if err != nil {
		return got, "", t.broken(ctx, own, within, err)
	}
	words = "See dmc job " + t.Job
	if last := lastLine(noZeros(got.errs)); last != "" {
		words = "It has said: " + strings.TrimRight(last, ".") + ". " + words
	}
	return got, words, verdict{}
}

func (s *spot) script(step, sh, power string) errand {
	script := sh
	if s.t.m.Kind == view.KindWindows {
		script = power
	}
	e := inShell(s.t.m.Kind, s.distro, s.env, script, nil)
	e.step = step
	return e
}

func wrongExit(got outcome, words string) verdict {
	return verdict{testFailed, fmt.Sprintf("exit code %d, not %d", got.exit, quickExit), words}
}

// ---- data: much of it, there and back ----

type counted struct {
	n   int64
	sum hash.Hash
}

func (c *counted) Write(b []byte) (int, error) {
	c.n += int64(len(b))
	return c.sum.Write(b)
}

func (t *trial) data(ctx context.Context, s *spot) verdict {
	var seed [32]byte
	copy(seed[:], newMark())
	there, back := &counted{sum: sha256.New()}, &counted{sum: sha256.New()}
	e := s.script("sdata", echoScript(fullTimes.data), echoPower(fullTimes.data))
	e.from, e.to = io.TeeReader(io.LimitReader(rand.NewChaCha8(seed), dataBytes), there), back
	got, words, v := t.send(ctx, s, fullTimes.data, e)
	switch {
	case v.result != "":
		return v
	case got.exit != quickExit:
		return wrongExit(got, words)
	case back.n != dataBytes:
		return verdict{testFailed, fmt.Sprintf("%d of %d bytes came back", back.n, dataBytes), words}
	case string(there.sum.Sum(nil)) != string(back.sum.Sum(nil)):
		return verdict{testFailed, "its data came back changed", words}
	}
	return verdict{}
}

// ---- load: what the controller measures ----

func (t *trial) load(ctx context.Context, s *spot, unit bool) verdict {
	mark := newMark()
	script := loadScript(mark, loadMem, loadFor)
	if unit {
		script = inUnit(mark, t.unitName(), script, fullSize, loadFor+20*time.Second)
	}
	e := s.script("sload", script, loadPower(mark, loadMem, loadFor))
	e.open = true
	got, words, v := t.send(ctx, s, fullTimes.load, e)
	switch {
	case v.result != "":
		return v
	case strings.Contains(string(got.out), mark+" no-systemd"):
		return verdict{testSkipped, "there is no systemd-run for this user", "Without it nothing measures there what a job uses, which is no container"}
	case got.exit != quickExit || !strings.Contains(string(got.out), mark):
		return wrongExit(got, words)
	}
	bad := func(said string) verdict {
		return verdict{testFailed, "it has used 2 threads and " + mebi(loadMem) + ", and the controller has " + said, "See dmc job " + t.Job}
	}
	var most *view.Amount
	v, late := t.asks(ctx, fullTimes.seen, func(j *view.Job) (bool, verdict) {
		most = j.Peak
		switch {
		case most == nil:
			return false, verdict{}
		case most.CPU > mostPeak.CPU || most.Mem > mostPeak.Mem:
			return true, bad(threadsAnd(*most))
		}
		return most.CPU >= leastPeak.CPU && most.Mem >= leastPeak.Mem, verdict{}
	})
	switch {
	case !late:
		return v
	case most == nil:
		return bad("measured nothing")
	}
	return bad(threadsAnd(*most))
}

func mebi(n int64) string { return fmt.Sprintf("%d MiB", n>>20) }

func threadsAnd(a view.Amount) string {
	return fmt.Sprintf("measured at most %.1f threads and %s", float64(a.CPU)/1000, mebi(a.Mem))
}

// asks looks at the job of this seat until is has seen enough. late: it has not within this time, although the controller has answered.
func (t *trial) asks(ctx context.Context, within time.Duration, is func(*view.Job) (enough bool, v verdict)) (v verdict, late bool) {
	own, stop := context.WithTimeout(ctx, within)
	defer stop()
	d, err := newDesk()
	if err != nil {
		return verdict{testFailed, err.Error(), ""}, false
	}
	defer d.close()
	d.stopped = own
	last := time.Now() // when it has answered
	for {
		a, err := d.look(wire.Read{What: "job", ID: t.Job})
		switch {
		case ctx.Err() != nil:
			return t.cut(ctx, within, "See dmc job "+t.Job), false
		case own.Err() != nil:
			if silent := time.Since(last); silent > within/2 { // what it knows of the job is not known here then
				t.away = true
				more := "See dmc job " + t.Job
				if err != nil {
					more = strings.TrimRight(err.Error(), ".") + ". " + more
				}
				return verdict{testFailed, "the controller has not answered for " + inSeconds(silent.Round(100*time.Millisecond)), more}, false
			}
			return verdict{}, true
		case err != nil:
			t.away = passes(err)
			return verdict{testFailed, err.Error(), "See dmc job " + t.Job}, false
		case a.Job != nil:
			last = time.Now()
			if enough, v := is(a.Job); enough {
				return v, false
			}
		}
		select {
		case <-time.After(quickTimes.look):
		case <-own.Done():
		}
	}
}

// ---- cut: the line breaks ----

// The command prints so many lines, a hundred at a time, and its connection is cut in the middle of the third hundred.
const (
	cutRounds = 10
	cutAfter  = 250
)

func (t *trial) broke(ctx context.Context, s *spot) verdict {
	mark := newMark()
	e := s.script("scut", linesScript(mark, cutRounds, "1"), linesPower(mark, cutRounds, 1000))
	e.cut = cutAfter
	got, words, v := t.send(ctx, s, fullTimes.cut, e)
	switch {
	case v.result != "":
		return v
	case got.exit != quickExit:
		return wrongExit(got, words)
	case string(got.out) != linesOf(mark, cutRounds):
		return verdict{testFailed, fmt.Sprintf("%d of %d lines came, or not in their order", strings.Count(string(got.out), "\n"), cutRounds*100), words}
	case got.lines < 2:
		return verdict{testFailed, "its connection was not cut, so nothing is known of that", words}
	}
	return verdict{}
}

// ---- stop: a command has to end ----

func (t *trial) ends(ctx context.Context, s *spot) verdict {
	mark := newMark()
	e := s.script("sstop", waitScript(mark), waitPower(mark))
	e.open, e.stop = true, mark
	got, words, v := t.send(ctx, s, fullTimes.stop, e)
	switch {
	case v.result != "":
		return v
	case got.took == 0:
		return verdict{testFailed, fmt.Sprintf("it has ended by itself, with exit code %d", got.exit), words}
	case got.took > fullTimes.ends:
		return verdict{testFailed, fmt.Sprintf("it has ended only %.0f s after it was told to, and not within %s", got.took.Seconds(), inSeconds(fullTimes.ends)), words}
	}
	return verdict{}
}

// ---- container: its limit, and what happens above that ----

func (t *trial) container(ctx context.Context, s *spot) verdict {
	image := t.q.image
	if image == "" {
		return verdict{testSkipped, "no image is named", "Name one that is in the Docker over there: dmc test --full --image busybox@sha256:<digest>. " + listImages}
	}
	mark, within := newMark(), 15
	e := s.script("sbox", boxScript(mark, t.Job, t.boxName(), image, limitScript(mark, "/sys/fs/cgroup", fullSize, within, 60)), "")
	e.open = true
	got, words, v := t.send(ctx, s, fullTimes.container, e)
	if v.result != "" {
		if v.more != "" {
			v.more += "."
		}
		v.more = strings.TrimSpace(v.more + " The container " + t.boxName() + " ends by itself within a minute.")
		return v
	}
	return judgeBox(mark, image, within, got, words)
}

func judgeBox(mark, image string, within int, got outcome, words string) verdict {
	has := map[string]string{}
	for line := range strings.Lines(string(got.out)) {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), mark+" "); ok {
			name, value, _ := strings.Cut(rest, " ")
			has[name] = view.Clean(value, 200)
		}
	}
	if _, no := has["no-image"]; no {
		return verdict{testSkipped, "its image is not there", "dmc loads none. To have it, type there: docker pull " + image}
	}
	if limit, no := has["limit"]; no && got.exit == 90 {
		return verdict{testFailed, fmt.Sprintf("the limits of the seat did not come within %d s", within), "They were " + limit + ", so nothing has asked for memory. " + words}
	}
	child := strings.Fields(has["child"])
	switch {
	case got.exit != quickExit:
		return wrongExit(got, words)
	case len(child) != 3:
		return verdict{testFailed, "it does not say how its process has ended", words}
	case child[0] != "137":
		return verdict{testFailed, "a process that asks for twice the memory was not killed: exit code " + child[0], words}
	case child[1] == child[2]:
		return verdict{testFailed, "a process that asks for twice the memory was killed, but not because of the limit", "oom_kill stays at " + child[2] + ". " + words}
	}
	return verdict{}
}

// boxName is that of the container, and unitName that of the unit without dmc-agent. Both have the ID of the job, so nothing else has them.
func (t *trial) boxName() string  { return testProject + "-" + t.Job + "-limit" }
func (t *trial) unitName() string { return "dmc-" + testProject + "-" + t.Job }

// ---- clean: nothing is left ----

// clean only looks. What is left is named, and nobody but its owner removes it.
func (t *trial) clean(ctx context.Context, s *spot, docker, units bool) verdict {
	left := func(names string) verdict {
		return verdict{testFailed, "still there: " + names, "dmc removes none of it, and the seat is not free before it has ended. See dmc job " + t.Job}
	}
	if docker || units {
		mark, own := newMark(), ""
		if s.held {
			own = t.unitName() + "-sclean.service"
		}
		e := s.script("sclean", leftScript(mark, t.Job, t.unitName(), own, docker, units, fullTimes.clean/2), "")
		got, words, v := t.send(ctx, s, fullTimes.clean, e)
		if v.result != "" {
			return v
		}
		_, names, ok := strings.Cut(string(got.out), mark+" left")
		if got.exit != quickExit || !ok {
			return wrongExit(got, words)
		}
		if names = strings.Join(strings.Fields(view.Clean(names, 1000)), ", "); names != "" {
			return left(names)
		}
	}
	var parts []string
	v, late := t.asks(ctx, fullTimes.clean, func(j *view.Job) (bool, verdict) {
		parts = nil
		for _, p := range j.Parts {
			parts = append(parts, p.Kind+" "+p.Name)
		}
		return len(parts) == 0, verdict{}
	})
	if late {
		return left(strings.Join(parts, ", "))
	}
	return v
}
