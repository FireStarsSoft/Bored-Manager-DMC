package sched

import (
	"bytes"
	"fmt"
	"slices"
	"strconv"
	"testing"
)

// shareSequences are about jobs that were asked for with a share of the queue (Most in Submit), and about what ends to make room.
func shareSequences() []sequence {
	const small = 0.1
	const parked = 24 // steps of five seconds until a ticket that was left at the start is parked
	of := func(most int) ask { return ask{most: most} }
	full := "none of them is parked, and no more are taken"
	// play starts with a job that has the whole machine, so that all others wait.
	play := func(name string, f func(d *desk)) sequence {
		return seq("Share: "+name, func() setup { return one(10, 10).real() }, func(d *desk) {
			d.run("J", small, 10, ask{from: "elsewhere"})
			f(d)
		})
	}
	leave := func(d *desk, names ...string) {
		for _, n := range names {
			d.leave(n)
		}
		d.at(d.t + parked)
		for _, n := range names {
			d.ok(d.job(n).Phase == PhaseParked, "%s is parked: %s", n, d.job(n).Phase)
		}
	}
	refused := func(d *desk, r Result, pattern, what string) {
		d.code(r, CodeInvalid, what)
		d.ok(regexpMatch(pattern, r.Reason), "%s: %q", what, r.Reason)
		d.ok(len(r.Changes) == 0, "%s changes nothing: %+v", what, r.Changes)
	}

	return []sequence{
		play("when it is full, the oldest parked ticket that came with it ends for the new job", func(d *desk) {
			d.sub("person", small, 8, ask{})
			d.sub("away", small, 8, ask{most: 2, from: "other"})
			d.sub("a", small, 8, ask{most: 2, key: "K"})
			d.at(1)
			d.sub("b", small, 8, ask{most: 2, important: true}) // ahead of the older one
			leave(d, "person", "away", "a", "b")
			d.ok(d.queue() == "b,person,away,a", "the queue is %s", d.queue())
			r := d.sub("c", small, 8, of(2))
			d.code(r, CodeOK, "one more")
			d.waits("c")
			d.ended("a", CauseExpired, 1+parked)
			d.ok(r.Save && len(r.Changes) == 2, "one has ended and one waits: %+v", r)
			d.lives("person", "away", "b", "c")

			back := d.back("a")
			d.code(back, CodeGone, "the command of the ended one comes back")
			d.ok(regexpMatch("has ended: expired", back.Reason), "%q", back.Reason)
			again := d.sub("a", small, 8, ask{most: 2, key: "K"})
			d.ok(again.Code == CodeOK && again.Repeated && again.Job.Cause == CauseExpired && len(again.Changes) == 0, "it asks again with its key: %+v", again)

			d.code(d.sub("e", small, 8, of(2)), CodeOK, "another one")
			d.ended("b", CauseExpired, 1+parked)
			refused(d, d.sub("f", small, 8, of(2)), "^2 jobs that keys like this one asked for on m wait or have a seat, "+full, "with nothing parked")
			d.lives("person", "away", "c", "e")
		}),
		play("a seat counts, also after a restart, and jobs that came without one do not", func(d *desk) {
			d.finish("J")
			d.at(2)
			d.run("s", small, 8, of(1))
			d.sub("p1", small, 8, ask{})
			d.sub("p2", small, 8, ask{})
			refused(d, d.sub("a", small, 8, of(1)), "^1 jobs .*"+full, "beside the seat")
			d.code(d.sub("a", small, 8, of(2)), CodeOK, "with a larger share: those of people do not count")
			d.restart()
			d.back("a")
			d.at(3)
			refused(d, d.sub("b", small, 8, of(2)), "^2 jobs .*"+full, "after a restart")
			leave(d, "p1", "p2")
			refused(d, d.sub("b", small, 8, of(2)), "^2 jobs .*"+full, "with only parked tickets of people")
			d.lives("p1", "p2", "a", "s")
			d.code(d.sub("p3", small, 8, ask{}), CodeOK, "a person asks")
		}),
		play("a request that is refused, or was sent before, ends nothing", func(d *desk) {
			d.sub("a", small, 8, ask{most: 2, important: true, project: "demo", key: "A"})
			d.sub("b", small, 8, ask{most: 2, key: "B"})
			leave(d, "a", "b")
			refused(d, d.sub("c", small, 0, of(2)), "above zero", "one without memory")
			refused(d, d.sub("c", small, 8, ask{most: 2, important: true, project: "demo"}), "important ticket in the queue already", "a second important one")
			r := d.sub("c", small, 11, of(2))
			d.code(r, CodeImpossible, "one that fits nowhere")
			d.ok(len(r.Changes) == 0, "it changes nothing: %+v", r.Changes)
			r = d.sub("b", small, 8, ask{most: 2, key: "B"})
			d.ok(r.Repeated && r.Job.Phase == PhaseQueued, "one that is sent again: %+v", r)
			d.lives("a", "b")
			d.code(d.sub("c", small, 8, of(2)), CodeOK, "a good one")
			d.lives("b", "c")
			d.ended("a", CauseExpired, parked)
		}),
		play("a full queue makes room with parked tickets that came with a share, and with no others", func(d *desk) {
			d.sub("person", small, 8, ask{})
			d.sub("away", small, 8, ask{most: 9, from: "other"})
			d.sub("a", small, 8, of(9))
			d.sub("b", small, 8, of(9))
			d.sub("q", small, 8, ask{})
			leave(d, "person", "away", "a", "b")
			for i := len(d.s.tickets) + len(d.s.leases); i < mostOpen; i++ {
				k := *d.s.ticket(d.tasks["q"].id)
				k.ID, k.Num = "x"+strconv.Itoa(i), int64(1000+i)
				d.s.tickets = append(d.s.tickets, &k)
			}
			is := func(what string) {
				n := len(d.s.tickets) + len(d.s.leases)
				d.ok(n == mostOpen, "%s: %d jobs", what, n)
			}
			d.code(d.sub("c", small, 8, of(9)), CodeOK, "one with a share")
			d.ended("a", CauseExpired, parked)
			d.lives("person", "away", "b")
			is("after it")
			d.code(d.sub("d", small, 8, of(3)), CodeOK, "one more")
			d.ended("b", CauseExpired, parked)
			refused(d, d.sub("e", small, 8, of(9)), "^500 jobs wait or have a seat, more are not taken", "with nothing parked from its machine")
			d.lives("person", "away", "c", "d")
			d.code(d.sub("f", small, 8, ask{}), CodeOK, "one of a person")
			d.ended("away", CauseExpired, parked)
			is("after that")
			refused(d, d.sub("g", small, 8, ask{}), "^500 jobs wait or have a seat, more are not taken", "a second one")
			d.lives("person", "c", "d", "f")
		}),
	}
}

// TestAStateFromBeforeTheShare: a job that was stored without the mark counts as one that came without a share.
func TestAStateFromBeforeTheShare(t *testing.T) {
	d := newDesk(one(10, 10))
	d.run("s", 1, 6, ask{most: 2})
	d.sub("k", 1, 8, ask{most: 2})
	if r := d.sub("l", 1, 8, ask{most: 2}); r.Code != CodeInvalid {
		t.Fatalf("the share is not full: %+v", r)
	}
	now := d.s.Snapshot()
	before := bytes.ReplaceAll(now, []byte(`"Shared":true,`), nil)
	if len(now)-len(before) != 2*len(`"Shared":true,`) {
		t.Fatalf("not two marks in %s", now)
	}
	s, err := Restore(d.cfg, before)
	if err != nil {
		t.Fatal(err)
	}
	d.s = s
	for _, name := range []string{"l", "m"} {
		if r := d.sub(name, 1, 8, ask{most: 2}); r.Code != CodeOK {
			t.Errorf("%s: %+v", name, r)
		}
	}
	if r := d.sub("n", 1, 8, ask{most: 2}); r.Code != CodeInvalid {
		t.Errorf("the share is full again: %+v", r)
	}
}

// TestTheOldStateStaysWithManyHolders: the list of holders that others followed is full, so that one more pushes the oldest out.
func TestTheOldStateStaysWithManyHolders(t *testing.T) {
	d := newDesk(one(10, 10))
	d.run("a", 1, 8, ask{})
	id := d.tasks["a"].id
	hold := func(who string) (*State, Result) {
		return d.s.Apply(d.clock(), Hold{ID: id, Who: who, From: "m"})
	}
	var names []string
	for i := range maxReplaced + 5 {
		d.s.lease(id).First = 0 // it said nothing for too long
		old, whole := d.s, dump(d.s)
		hold("thrown away") // as when storing it fails
		if dump(old) != whole {
			t.Fatalf("after %d holders: the old state has changed:\n%s\n%s", i, whole, dump(old))
		}
		names = append(names, d.s.lease(id).Holder)
		next, r := hold(fmt.Sprintf("a%d", i))
		if r.Code != CodeOK {
			t.Fatalf("after %d holders: %+v", i, r)
		}
		d.s = next
	}
	if got := d.s.lease(id).Replaced; !slices.Equal(got, names[5:]) {
		t.Errorf("followed by others: %q, want %q", got, names[5:])
	}
}
