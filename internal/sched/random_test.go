package sched

import (
	"flag"
	"fmt"
	"maps"
	"math/rand"
	"slices"
	"sync"
	"testing"
	"time"
)

var (
	stories   = flag.Int("stories", 400, "how many random stories TestRandomStories runs (10,000 and more for a long run)")
	firstSeed = flag.Int64("seed", 1, "the seed of the first random story; a failure prints its own")
)

// shorter brings the limits of hours down to minutes, so that short stories reach them.
func shorter(t Times) Times {
	t.LongRun, t.LongWait, t.ClosedDoor = 20*time.Minute, 90*time.Minute, 8*time.Minute
	return t
}

// story plays one random story: requests, commands that come and go, work, outside load, silence, restarts.
func story(seed int64) (o *oracle) {
	defer func() {
		if r := recover(); r != nil { // a wrong rule can leave the books without a job
			o = &oracle{fails: []string{fmt.Sprint("the story stops: ", r)}}
		}
	}()
	r := rand.New(rand.NewSource(seed))
	between := func(a, b int) int { return a + r.Intn(b-a+1) }
	f := func(a, b int) float64 { return float64(between(a, b)) }
	c := flatNested(f(8, 24), f(10, 36), f(8, 32), f(8, 24), f(10, 48))
	c.cfg.Machines[0].MinDisk = 10 * GiB
	add := func(name string, cpu, mem float64, run RunnerConfig) {
		m, s := box(name, [2]float64{cpu, mem}, [2]float64{cpu, mem})
		if r.Intn(7) == 0 {
			run.SSH = ""
		}
		c.cfg.Machines, c.cfg.Runners, c.sites[name] = append(c.cfg.Machines, m), append(c.cfg.Runners, run), s
	}
	if r.Intn(10) < 7 {
		add("linux-1", f(8, 48), f(8, 36), linuxRunner("linux", "linux-1"))
		if r.Intn(2) == 0 {
			add("controller", f(4, 20), f(4, 20), RunnerConfig{Name: "lab", Machine: "controller", SSH: "controller",
				Labels: []string{"linux", "x64", "docker", "lab"}, Exclusive: "lab", Allow: []string{"demo", "shop"}})
		}
	}
	c.cfg.Times = DefaultTimes()
	c.cfg.Times.Stale = 90 * time.Second // the world moves in steps of a minute
	if seed%2 == 0 {
		c.cfg.Times = shorter(c.cfg.Times)
	}
	w := &world{oracle: newOracle(c, seed+1e9), known: map[string]string{}, between: between, r: r, crowd: r.Intn(4) == 0}
	w.minute()
	w.minute()
	if w.crowd {
		for range 24 {
			w.ask()
		}
	}
	for range between(20, 60) {
		w.something()
		switch k := r.Intn(200); {
		case k < 100:
		case k < 170:
			w.minutes(between(1, 3))
		case k < 199:
			w.minutes(between(5, 35))
		default:
			w.minutes(1445)
		}
		w.look()
		if len(w.fails) > 0 {
			break
		}
	}
	return w.oracle
}

type world struct {
	*oracle
	known   map[string]string // identities the controller has heard of
	between func(a, b int) int
	r       *rand.Rand
	n       int
	looks   int
	crowd   bool // many small jobs, so that the door has much to look at
}

func (w *world) minutes(n int) {
	for range n {
		if len(w.fails) > 0 {
			return
		}
		w.minute()
	}
}

func (w *world) ids(seat bool) []string {
	var out []string
	for id, e := range w.jobs {
		if e.seat() == seat {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

func pick[T any](r *rand.Rand, list []T) T { return list[r.Intn(len(list))] }

// minute: every command that is alive gives a sign, every agent reports.
func (w *world) minute() {
	w.now = w.now.Add(time.Minute)
	for _, m := range w.cfg.Machines { // troubles pass
		if h := w.hosts[m.Name]; h.why != "" && w.r.Intn(6) == 0 {
			h.why = ""
		}
	}
	for _, id := range w.ids(false) {
		if e := w.jobs[id]; e != nil && !e.seat() && !e.waitDead {
			for _, who := range slices.Sorted(maps.Keys(e.waiters)) {
				if !e.seat() { // the sign of another command may have brought the seat
					w.wait(e, who)
				}
			}
		}
	}
	for _, id := range w.ids(true) {
		if e := w.jobs[id]; e != nil {
			for _, h := range slices.Sorted(maps.Keys(e.holders)) {
				if !e.dead[h] {
					w.hold(e, e.command(h), h, e.from)
				}
			}
		}
	}
	for _, root := range w.roots() {
		if !w.hosts[root].agentAway {
			w.round(root, false)
		}
	}
	w.send(Tick{})
}

func (w *world) roots() []string {
	var out []string
	for _, m := range w.cfg.Machines {
		if m.Parent == "" {
			out = append(out, m.Name)
		}
	}
	return out
}

func (w *world) round(root string, fresh bool) {
	w.silent()
	want := CodeOK
	if w.noteBoots(root, w.known) {
		want = CodeInvalid
		w.seen["duplicate"]++
	}
	var used []string
	for _, m := range w.cfg.Machines {
		if outermost(m.Name) == root && !w.unused(root) && !w.unused(m.Name) {
			used = append(used, m.Name)
		}
	}
	r := w.report(root, fresh)
	if r.Code != want || !slices.Equal(slices.Sorted(slices.Values(r.Used)), slices.Sorted(slices.Values(used))) {
		w.fail("the report of %s answers %d and was used for %q, expected %d and %q: %s", root, r.Code, r.Used, want, used, r.Reason)
	}
}

// command names what holds a seat, or a step in it, or did so last.
func (e *entry) command(step string) string {
	if step == "" {
		return e.holder
	}
	if by := e.by[step]; by != "" {
		return by
	}
	return "for-" + step
}

func (w *world) wait(e *entry, who string) {
	w.waitAs(e, who, e.runs[who])
}

func (w *world) waitAs(e *entry, who string, runs bool) {
	w.silent()
	if !e.seat() && w.ending(e) != "" {
		return
	}
	code, out := w.waits(e, who, e.from, runs)
	if r := w.send(Wait{ID: e.id, Who: who, From: e.from, Runs: runs}); r.Code != code || r.Replaced != out {
		w.fail("%s waits for %s: answer %d (%s), %q replaced; expected %d, %q", who, e.id, r.Code, r.Reason, r.Replaced, code, out)
	}
}

func (w *world) hold(e *entry, who, step, from string) {
	w.silent()
	_, there := e.holders[step]
	_, off := e.cut[step]
	want, by := CodeOK, e.there()
	switch {
	case from != e.from:
		want = CodeImpossible
	case e.closing && !there && !off:
		want = CodeGone
	case step == "" && e.replaced[who]:
		want = CodeReplaced
		w.seen["replaced and wants to work"]++
		if e.followed[who] {
			w.seen["followed in the seat and wants to work"]++
		}
	case step == "" && by != "" && by != who:
		want = CodeHeld
		w.seen["second command"]++
	case step != "" && there && e.by[step] != who:
		want = CodeHeld
		w.seen["second command for a step"]++
	case step != "":
		if off && e.by[step] != who {
			w.seen["another command for a step"]++
		}
		e.by[step] = who
	case step == "":
		if e.holder != "" && e.holder != who {
			w.seen["another holder"]++
			e.replaced[e.holder], e.followed[e.holder] = true, true
		}
		e.holder = who
	}
	if want == CodeOK {
		e.holders[step] = w.now
		delete(e.cut, step)
		delete(e.dead, step)
		e.quiet = nil
		if e.started == nil {
			at := w.now
			e.started = &at
		}
	}
	if r := w.send(Hold{ID: e.id, Who: who, Step: step, From: from}); r.Code != want {
		w.fail("%s holding %s as %q from %s: answer %d (%s), expected %d", who, e.id, step, from, r.Code, r.Reason, want)
	}
}

func (w *world) done(e *entry, who, step string) {
	w.silent()
	_, was := e.holders[step]
	_, off := e.cut[step]
	if step != "" && (was || off) && e.by[step] != who {
		want := CodeOK
		if was {
			want = CodeHeld
		}
		w.seen[fmt.Sprintf("end of another step %d", want)]++
		if r := w.send(Done{ID: e.id, Who: who, Step: step}); r.Code != want {
			w.fail("the end of %s as %s in %s answers %d, expected %d", who, step, e.id, r.Code, want)
		}
		return
	}
	if by := e.there(); step == "" && e.holder != who {
		want := CodeOK // the late end of a command that another one has followed, or that never had the seat
		if by != "" {
			want = CodeHeld
		}
		w.seen["end of another command"]++
		if r := w.send(Done{ID: e.id, Who: who}); r.Code != want {
			w.fail("the end of %s in %s answers %d, expected %d", who, e.id, r.Code, want)
		}
		return
	}
	if was {
		e.empty, e.quiet = 0, nil
	}
	delete(e.holders, step)
	delete(e.cut, step)
	if step == "" && !e.closing {
		e.closing, e.empty = true, 0 // a step that was cut off gets no further time by this
	}
	if r := w.send(Done{ID: e.id, Who: who, Step: step}); r.Code != CodeOK {
		w.fail("the end of %s in %s answers %d (%s)", who, e.id, r.Code, r.Reason)
	}
}

func (w *world) something() {
	h := w.hosts[pick(w.r, w.cfg.Machines).Name]
	root := outermost(h.cfg.Name)
	if w.r.Intn(3) == 0 {
		w.repair(root)
	}
	seats, queue := w.ids(true), w.ids(false)
	var s, k *entry
	if len(seats) > 0 {
		s = w.jobs[pick(w.r, seats)]
	}
	if len(queue) > 0 {
		k = w.jobs[pick(w.r, queue)]
	}
	switch q := w.r.Intn(100); {
	case q < 27:
		if w.crowd || len(seats) < 9 && len(queue) < 9 {
			w.ask()
		}
	case q < 36 && s != nil: // an ordinary end
		s.work, s.use = false, Amount{}
		for _, step := range slices.Sorted(maps.Keys(s.holders)) {
			if w.jobs[s.id] != nil && (step != "" || w.r.Intn(4) > 0) {
				w.done(s, s.command(step), step)
			}
		}
		if w.jobs[s.id] != nil && len(s.holders) == 0 {
			w.release(s)
		}
	case q < 44 && s != nil:
		s.work = !s.work
		if !s.work && w.r.Intn(2) == 0 {
			s.use = Amount{}
		}
	case q < 50 && s != nil:
		s.use = Amount{CPU: th(float64(w.between(0, 8))), Mem: max(0, s.given.Mem+gb(0.5)*int64(w.between(-6, 4)))}
		s.work = true
	case q < 55 && s != nil: // a command dies without a word
		if len(s.holders) > 0 {
			s.dead[pick(w.r, slices.Sorted(maps.Keys(s.holders)))] = true
		}
	case q < 63 && s != nil: // a command comes: a step, one that was cut off, or the first one again
		if len(s.replaced) > 0 && w.r.Intn(2) == 0 { // or one that was replaced while the ticket waited
			if who := pick(w.r, slices.Sorted(maps.Keys(s.replaced))); w.r.Intn(2) == 0 {
				w.waitAs(s, who, true)
			} else {
				w.hold(s, who, "", s.from)
			}
			return
		}
		step := pick(w.r, []string{"", "s1", "s2", "s3"})
		if len(s.cut) > 0 && w.r.Intn(4) > 0 {
			step = pick(w.r, slices.Sorted(maps.Keys(s.cut)))
		} else if s.there() == "" && !s.closing && w.r.Intn(3) > 0 { // the first one is gone
			step = ""
		}
		who := s.command(step)
		if step == "" && (who == "" || s.there() == "" || w.r.Intn(3) == 0) {
			who = pick(w.r, []string{"w1", "w2", "w3"})
		} else if step != "" && w.r.Intn(2) == 0 {
			who = pick(w.r, []string{"w1", "w2"})
		}
		switch w.r.Intn(10) {
		case 0:
			w.hold(s, who, step, "another place")
		case 1:
			w.waitAs(s, pick(w.r, []string{"w1", "w2", "w3"}), w.r.Intn(4) > 0)
		default:
			was := s.holder
			if w.hold(s, who, step, s.from); was != "" && was != s.holder { // the one before it was only away
				if w.r.Intn(2) == 0 {
					w.hold(s, was, "", s.from)
				} else {
					w.done(s, was, "")
				}
			}
		}
	case q < 67 && s != nil:
		step := pick(w.r, []string{"", "s1", "s2"})
		if len(s.cut) > 0 { // rare enough
			step = pick(w.r, slices.Sorted(maps.Keys(s.cut)))
		}
		who := s.command(step)
		if step == "" && (who == "" || w.r.Intn(3) == 0) {
			who = pick(w.r, []string{"w1", "w2", "w3"})
		} else if step != "" && w.r.Intn(3) > 0 {
			who = pick(w.r, []string{"w1", "w2"})
		}
		w.done(s, who, step)
	case q < 69 && s != nil:
		w.release(s)
	case q < 70 && s != nil:
		w.silent()
		if w.r.Intn(2) == 0 { // its work goes on
			for n, h := range w.hosts {
				if inside(s.machine, n) {
					h.outside.CPU, h.outside.Mem = h.outside.CPU+s.use.CPU, h.outside.Mem+s.use.Mem
					if h.cfg.CountCommit {
						h.outside.Commit += s.use.Mem
					}
				}
			}
		}
		w.dropping(s)
		w.send(Drop{ID: s.id})
	case q < 74 && k != nil:
		if w.r.Intn(3) == 0 {
			k.waitDead = true
			return
		}
		w.silent()
		for _, who := range slices.Sorted(maps.Keys(k.waiters)) {
			delete(k.waiters, who)
			k.left = w.now
			w.send(Leave{ID: k.id, Who: who})
		}
	case q < 78 && k != nil:
		k.waitDead = false
		who := pick(w.r, []string{"w1", "w2", "w3", "looker"})
		w.waitAs(k, who, who != "looker" && (k.ask.Runs || w.r.Intn(3) == 0))
	case q < 80 && k != nil:
		if w.r.Intn(3) == 0 {
			w.silent()
			w.dropping(k)
			w.send(Drop{ID: k.id})
			w.seen["ticket dropped"]++
			return
		}
		k.cancelled = true
		w.send(Cancel{ID: k.id})
	case q < 87:
		l := Level{CPU: h.total.CPU - h.cfg.Reserve.CPU, Mem: h.total.Mem - h.cfg.Reserve.Mem}
		part := func(v int64) int64 { return v * int64(w.between(-1, 11)*w.between(1, 3)) / 30 }
		h.outside = Level{CPU: max(0, part(l.CPU)), Mem: max(0, part(l.Mem))}
		if w.r.Intn(3) == 0 {
			h.outside = Level{}
		}
		if h.cfg.CountCommit {
			h.outside.Commit = max(0, part(h.total.Commit-h.cfg.Reserve.Commit))
		}
	case q < 91:
		g := w.hosts[root]
		g.agentAway = !g.agentAway
		if !g.agentAway {
			if w.r.Intn(3) == 0 {
				w.reboot(h.cfg.Name)
			}
			w.round(root, true)
		}
	case q < 92:
		w.reboot(h.cfg.Name)
	case q < 94:
		if w.r.Intn(3) == 0 {
			h.why = "the agent is too old"
		} else if h.unread = !h.unread; h.unread && w.r.Intn(2) == 0 {
			h.why = "it cannot be read"
		}
	case q < 96:
		in := w.hosts["win-1/wsl"]
		if in.off = !in.off; !in.off {
			w.reboot("win-1/wsl")
		}
	case q < 97:
		w.silent()
		h.paused, h.until = !h.paused, 0
		if h.paused && w.r.Intn(2) == 0 {
			h.until = w.now.Add(time.Duration(w.between(1, 60)) * time.Minute)
		}
		w.send(Pause{Machine: h.cfg.Name, Paused: h.paused, Until: h.until})
	case q < 98:
		h.disk = 110*GiB - h.disk // full, or free again
	case q < 99:
		w.stranger()
	default:
		if w.r.Intn(2) == 0 {
			w.reconfigure()
		} else {
			w.restart()
		}
	}
}

// reconfigure changes the approvals while everything goes on. Another difference is refused.
func (w *world) reconfigure() {
	w.seen["new configuration"]++
	other := w.cfg
	if other.Machines = slices.Clone(other.Machines); w.r.Intn(2) == 0 {
		other.Machines[w.r.Intn(len(other.Machines))].Reserve.Mem++
	} else {
		other.Times.HeadStart++
	}
	if _, _, err := w.s.Reconfigure(w.now, other); err == nil {
		w.fail("another machine or time was taken while everything goes on")
	}
	w.silent()
	w.cfg.Runners = slices.Clone(w.cfg.Runners)
	for i := range w.cfg.Runners {
		if w.cfg.Runners[i].Exclusive != "" {
			w.cfg.Runners[i].Allow = pick(w.r, [][]string{nil, {"demo"}, {"demo", "shop"}})
		}
	}
	for _, e := range w.jobs {
		if !e.seat() {
			_, e.names = w.mayGet(e.ask)
		}
	}
	s, res, err := w.s.Reconfigure(w.now, w.cfg)
	if err != nil {
		w.fail("reconfigure: %v", err)
		return
	}
	w.s = s
	w.check(res)
}

// repair ends what keeps a machine closed, so that most of the time most of them are open.
func (w *world) repair(root string) {
	back := w.hosts[root].agentAway
	w.hosts[root].agentAway = false
	for _, m := range w.cfg.Machines {
		h := w.hosts[m.Name]
		if outermost(m.Name) != root {
			continue
		}
		h.why = ""
		if h.unread, h.disk = false, 100*GiB; h.off {
			h.off = false
			w.reboot(m.Name)
		}
		if h.paused {
			h.paused, h.until = false, 0
			w.send(Pause{Machine: m.Name})
		}
	}
	if back {
		w.round(root, true)
	}
}

func (w *world) ask() {
	w.n++
	r := w.r
	ev := Submit{Key: fmt.Sprintf("key-%d", w.n), Who: pick(r, []string{"w1", "w1", "w2"}), Runs: r.Intn(10) < 7, Project: pick(r, []string{"demo", "shop", "chat", "maps", "game"}), Name: "test", Description: "a test",
		Important: r.Intn(4) == 0, Reason: "a test", CPU: th(float64(w.between(1, 12))), Mem: gb(float64(w.between(1, 40)*w.between(1, 2)) / 4),
		Need: pick(r, [][]string{nil, nil, nil, {"windows"}, {"windows"}, {"windows"}, {"docker"}, {"wsl"}, {"wsl"}, {"lab"}, {"windows", "kvm"}, {"windows", "linux"}})}
	if w.crowd && r.Intn(5) > 0 {
		ev.CPU, ev.Mem, ev.Need = th(0.1), gb(float64(w.between(1, 12))/4), pick(r, [][]string{{"wsl"}, {"windows"}})
	}
	if r.Intn(10) == 0 {
		ev.Key = fmt.Sprintf("key-%d", w.between(1, w.n))
	}
	ev.From = pick(r, []string{"win-1", "win-1/wsl", "win-1", "win-1/wsl", "win-1", "linux-1", "controller", "elsewhere"})
	if r.Intn(5) == 0 {
		ev.Runner = pick(r, []string{"win", "wsl", "linux", "lab", "nosuch"})
	}
	if !w.crowd && r.Intn(3) == 0 {
		ev.Most = w.between(1, 2)
	}
	if !ev.Important || r.Intn(20) == 0 {
		ev.MemMax, ev.CPUMax = r.Intn(8) == 0, r.Intn(8) == 0
	}
	w.silent()
	w.send(ev)
}

func (w *world) release(e *entry) {
	w.silent()
	want := CodeOK
	if len(e.holders) > 0 {
		want = CodeHeld
	} else {
		if !e.closing {
			e.empty = 0
		}
		e.closing, e.cut = true, map[string]Point{}
	}
	w.seen[fmt.Sprintf("release %d", want)]++
	if r := w.send(Release{ID: e.id}); r.Code != want {
		w.fail("release of %s answers %d (%s), expected %d", e.id, r.Code, r.Reason, want)
	}
}

// stranger is an agent that is not configured.
func (w *world) stranger() {
	if w.r.Intn(2) == 0 {
		w.misnamed()
		return
	}
	in := w.hosts["win-1/wsl"]
	w.silent()
	if r := w.send(Report{Machine: "stranger", Readings: []Reading{{Machine: "stranger", Boot: in.boot, Total: in.total}}}); r.Code != CodeInvalid {
		w.fail("the report of a stranger answers %d", r.Code)
	}
}

// misnamed: for one report an agent on the kernel of the machine inside win-1 says that it is linux-1. While the agent of win-1
// gives that identity too they are duplicates; otherwise it is a restart of linux-1.
func (w *world) misnamed() {
	h, boot := w.hosts["linux-1"], w.known["win-1/wsl"]
	if h == nil || h.agentAway || h.unread || boot == "" {
		return
	}
	w.seen["misnamed"]++
	own := h.boot
	h.boot = boot
	w.round("linux-1", w.r.Intn(2) == 0)
	h.boot = own
}

// restart: the controller stops and starts again from what it has stored.
func (w *world) restart() {
	w.seen["restart of the controller"]++
	s, err := Restore(w.cfg, w.s.Snapshot())
	if err != nil {
		w.fail("restore: %v", err)
		return
	}
	w.s, w.saved = s, w.now
	w.silent()
	for _, h := range w.hosts {
		h.read, h.said, h.outs, h.closed, h.offCount, h.trouble = 0, 0, nil, nil, 0, ""
		if n := len(h.rooms); n > 0 {
			h.rooms = []moment{{0, h.rooms[n-1].v}}
		}
	}
	w.last = map[string]Point{}
	for _, e := range w.jobs {
		if e.seat() {
			for step := range e.holders {
				e.holders[step] = w.now
				e.dead[step] = w.r.Intn(4) == 0 // most commands connect again
			}
			for step := range e.cut {
				e.cut[step] = 0
			}
			e.empty, e.quiet = 0, nil
			continue
		}
		e.waiters, e.left = map[string]Point{}, w.now
		if e.parked != nil {
			at := w.now
			e.parked = &at
		}
	}
	w.send(Tick{})
	if w.r.Intn(4) == 0 {
		w.misnamed()
	}
	for _, root := range w.roots() {
		if !w.hosts[root].agentAway {
			w.round(root, true)
		}
	}
	for _, id := range append(w.ids(false), w.ids(true)...) {
		e := w.jobs[id]
		switch {
		case e == nil || w.r.Intn(4) == 0:
		case e.seat():
			if w.r.Intn(4) == 0 {
				w.release(e)
			}
			if e.holder != "" && !e.closing {
				w.hold(e, e.holder, "", e.from)
			}
			for _, step := range slices.Sorted(maps.Keys(e.by)) {
				if w.r.Intn(3) == 0 { // another command tries first
					w.hold(e, pick(w.r, []string{"w1", "w2"}), step, e.from)
				}
				if w.r.Intn(2) == 0 {
					w.hold(e, e.command(step), step, e.from)
				}
			}
		case e.parked == nil:
			who := pick(w.r, []string{"w1", "w2"})
			if e.runner != "" && w.r.Intn(4) > 0 {
				who = e.runner
			}
			w.waitAs(e, who, e.ask.Runs)
		}
	}
}

// manyStories runs stories on four goroutines and returns the failures by seed, and what was reached.
func manyStories(first int64, count int) (bad []string, seen map[string]int) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	seen = map[string]int{}
	next := first
	for range 4 {
		wg.Go(func() {
			for {
				mu.Lock()
				seed := next
				next++
				stop := seed >= first+int64(count)
				mu.Unlock()
				if stop {
					return
				}
				o := story(seed)
				mu.Lock()
				for k, v := range o.seen {
					seen[k] += v
				}
				if len(o.fails) > 0 {
					bad = append(bad, fmt.Sprintf("seed %d: %s", seed, o.fails[0]))
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	slices.Sort(bad)
	return bad, seen
}

func TestRandomStories(t *testing.T) {
	bad, seen := manyStories(*firstSeed, *stories)
	for i, b := range bad {
		if i == 10 {
			t.Errorf("and %d more", len(bad)-i)
			break
		}
		t.Error(b)
	}
	for _, k := range slices.Sorted(maps.Keys(seen)) {
		t.Logf("%-28s %d", k, seen[k])
	}
	t.Logf("%d stories from seed %d, %d failed", *stories, *firstSeed, len(bad))
	for _, k := range []string{"seat", "door", "door behind a long job", "door after a long wait", "door away", "choice", "parked", "ended released", "ended idle",
		"ended never-started", "ended lost", "ended expired", "ended cancelled", "ended dropped", "found off twice", "restarted", "more than the least",
		"second important", "out of reach", "repeated key 0", "repeated key 3", "repeated key 5", "release 5", "code 2", "code 3", "duplicate", "restart of the controller", "new configuration",
		"replaced", "replaced and asks again", "replaced and asks for the seat", "replaced and wants to work", "run for a seat that is taken", "second command", "another holder", "end of another command", "step given up",
		"second command for a step", "misnamed", "ticket dropped", "read again by an agent that was there", "a new connection without a gap",
		"ahead on a closed machine", "door of 11 to 16", "choice of the most", "pause over", "trouble", "jobs that must end",
		"share is full", "share makes room", "share makes no room for a refused one", "followed in the seat and wants to work"} {
		if seen[k] == 0 && *stories >= 400 {
			t.Errorf("the stories never reached %q", k)
		}
	}
	for _, k := range []string{"another command for a step", "end of another step 0", "end of another step 5"} {
		if seen[k] == 0 && *stories >= 3000 { // these are rare
			t.Errorf("the stories never reached %q", k)
		}
	}
}
