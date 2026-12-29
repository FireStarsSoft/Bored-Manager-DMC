package door

import (
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// direct asks the agent of a machine to let the computer of the owner in without the door, and tells him where. Only the owner gets here, as
// for a carry: what comes from the network, with whatever key, has no way to this question. The door itself opens nothing and lets nobody
// in by this. The agent decides, and behind it is the ssh server that a carry leads to, which takes only keys.
func (d *Door) direct(owner *guest, ask Ask) {
	if _, err := wire.Comers(ask.From); err != nil {
		owner.refuse(owner.conn, err.Error())
		return
	}
	c, no := d.ring(ask.Machine, wire.DoorLine{Do: wire.DoDirect, From: ask.From})
	if no.why == "" {
		defer d.forget(c)
		no = d.await(c, ask.Machine)
	}
	if no.why != "" {
		owner.finish(owner.conn, Answer{Why: no.why, Lacks: no.lacks})
		return
	}
	owner.finish(owner.conn, Answer{OK: true, At: no.at})
}

// listens: an agent says where it can be reached now. Only the one that was asked for that can.
func (d *Door) listens(who pin.Fingerprint, token, at string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.waits(who, token)
	if c == nil || c.do != wire.DoDirect {
		return
	}
	if p, err := wire.Place(at); err != nil {
		c.settle(arrival{why: err.Error(), lacks: LacksAgent})
	} else {
		c.settle(arrival{at: p.String()})
	}
}
