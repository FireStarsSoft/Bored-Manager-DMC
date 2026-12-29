package door

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/speed"
)

// SocketName is the socket for the owner, in the folder of the socket of the controller. Only the user of the door can open it, so whoever
// comes in there is the owner.
//
// He sends one line, an [Ask], and gets one, an [Answer]. Each is a JSON object; a field that is not known is skipped. Then the door ends
// the connection, except after a carry that is OK: from there on it only copies. To speed there are two answers: OK when it begins, and the
// last one some 20 seconds later. When the owner ends the connection before that, the measurement ends too.
//
//	{"want":"code","machine":"win-2"}    {"ok":true,"code":"dmc-join-1...","left_s":900}
//	{"want":"who"}                       {"ok":true,"machines":[{"machine":"win-2","since":"...","reports":1,"stands":true,"carries":0}]}
//	{"want":"carry","machine":"win-2"}   {"ok":true}, or {"ok":false,"why":"...","lacks":"agent"}
//	{"want":"speed","machine":"win-2"}   {"ok":true}, then {"ok":true,"speed":{...}}; in place of each a no, as to carry
//	{"want":"direct","machine":"win-2","from":["192.0.2.5"]}  {"ok":true,"at":"192.0.2.7:7444"}, or a no, as to carry
//	{"want":"end","machine":"win-2"}     {"ok":true}
//	{"want":"remove","machine":"win-2"}  {"ok":true}
const SocketName = "door.sock"

// Ask is the line of the owner.
type Ask struct {
	Want    string `json:"want"`
	Machine string `json:"machine,omitempty"`
	Busy    bool   `json:"busy,omitempty"` // to speed: a job has a seat there, so the answer is no. The door says why, unless there is a better reason

	From []string `json:"from,omitempty"` // to direct: the addresses of the computer that wants to come, see wire.Comers
}

// What the owner may want.
const (
	AskCode   = "code"   // a new join code for this machine. It ends the one before, whatever machine that was for
	AskWho    = "who"    // all machines that have joined
	AskCarry  = "carry"  // a connection through the agent of this machine to the ssh server beside it
	AskSpeed  = "speed"  // measure the way between the door and the agent of this machine
	AskDirect = "direct" // the agent of this machine shall let a computer in without the door, for a moment
	AskEnd    = "end"    // end the join code of this machine, so that nobody joins with it any more. It may have none
	AskRemove = "remove" // forget the key of this machine and its code, and cut all that it has open. It may have none
)

// Answer is the line of the door. Without OK, Why says why not.
type Answer struct {
	OK       bool      `json:"ok"`
	Why      string    `json:"why,omitempty"`   // may have words of an agent in it: not fit for a terminal, see view.Clean
	Lacks    string    `json:"lacks,omitempty"` // to carry and speed: which part is missing, when that is known
	Code     string    `json:"code,omitempty"`
	LeftS    int64     `json:"left_s,omitempty"` // seconds for which the code is good
	Machines []Machine `json:"machines,omitempty"`

	Speed *speed.Result `json:"speed,omitempty"`
	At    string        `json:"at,omitempty"` // to direct: where the agent listens now, as it says. Only the key of the ssh server there proves that it is that machine
}

// What can be missing on the way to a machine.
const (
	LacksDoor    = "door"    // a door does not say this of itself: dmc connect does, where it finds none
	LacksMachine = "machine" // none of this name has joined
	LacksAgent   = "agent"   // it does not wait at the door, or does not come
	LacksSSH     = "ssh"     // its agent has no port for it
	LacksPlace   = "place"   // there are as many connections as may be. When one ends, there is room
	LacksSpeed   = "speed"   // its agent.toml does not let the speed be measured
	LacksTime    = "time"    // the speed cannot be measured now, but later
)

// Machine is one that has joined, and what it does here now.
type Machine struct {
	Machine string    `json:"machine"`
	Since   time.Time `json:"since"`          // when it joined
	User    string    `json:"user,omitempty"` // the account for jobs, as the agent has said when it joined
	Reports int       `json:"reports"`        // connections that report
	Stands  bool      `json:"stands"`         // it can be called
	Carries int       `json:"carries"`
}

// visit takes a connection of the owner. It does not wait among the strangers.
func (d *Door) visit(conn net.Conn) *guest {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.enlist(conn)
}

// hear is one connection of the owner.
func (d *Door) hear(g *guest) {
	g.conn.SetDeadline(g.came.Add(d.o.Limits.First))
	line, rest, err := firstLine(g.conn)
	var ask Ask
	switch {
	case errors.Is(err, errLong):
		g.refuse(g.conn, fmt.Sprintf("the line is longer than %d bytes", mostFirst))
		return
	case err != nil:
		return
	case json.Unmarshal(line, &ask) != nil:
		g.refuse(g.conn, "the line is not what the door expects")
		return
	}
	needs := ask.Want == AskCode || ask.Want == AskCarry || ask.Want == AskSpeed || ask.Want == AskDirect || ask.Want == AskEnd || ask.Want == AskRemove
	switch {
	case needs && ask.Machine == "":
		g.refuse(g.conn, ask.Want+" needs the name of a machine")
	case ask.Want == AskCode:
		if text, err := d.newCode(ask.Machine); err != nil {
			g.refuse(g.conn, err.Error())
		} else {
			g.finish(g.conn, Answer{OK: true, Code: text, LeftS: int64(d.o.Limits.Code / time.Second)})
		}
	case ask.Want == AskWho:
		g.finish(g.conn, Answer{OK: true, Machines: d.who()})
	case ask.Want == AskCarry:
		d.call(g, ask.Machine, rest)
	case ask.Want == AskSpeed:
		d.speed(g, ask)
	case ask.Want == AskDirect:
		d.direct(g, ask)
	case ask.Want == AskEnd:
		d.endCode(ask.Machine)
		g.finish(g.conn, Answer{OK: true})
	case ask.Want == AskRemove:
		if err := d.remove(ask.Machine); err != nil {
			g.refuse(g.conn, "the door could not write that down, so "+ask.Machine+" keeps its key: "+err.Error())
		} else {
			g.finish(g.conn, Answer{OK: true})
		}
	default:
		g.refuse(g.conn, fmt.Sprintf("this door does not know what %.20q is. It knows %q, %q, %q, %q, %q, %q and %q", ask.Want, AskCode, AskWho, AskCarry, AskSpeed, AskDirect, AskEnd, AskRemove))
	}
}

// newCode makes a join code. Only its hash stays here, and only in memory.
func (d *Door) newCode(machine string) (string, error) {
	j, err := pin.NewJoin(d.o.Address, d.Fingerprint())
	if err != nil {
		return "", err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.code = &code{hash: j.Secret.Hash(), machine: machine, until: time.Now().Add(d.o.Limits.Code)}
	return j.Code(), nil
}

// endCode waits for a join that is at work, so that the one who asks who has joined afterwards hears of it. A code that was used stays for the
// one who comes second with it.
func (d *Door) endCode(machine string) {
	d.change.Lock()
	defer d.change.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.code != nil && d.code.machine == machine && !d.code.used {
		d.code = nil
	}
}

func (d *Door) who() (out []Machine) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, p := range d.pins.all() {
		one := Machine{Machine: p.Machine, Since: p.Since, User: p.User}
		if m := d.machines[p.Machine]; m != nil {
			one.Reports, one.Stands, one.Carries = len(m.reports.in), len(m.stands.in) > 0, m.carries()
		}
		out = append(out, one)
	}
	return out
}

// remove takes a machine out. It is no error when there is nothing of it: a command that was cut can be typed again.
func (d *Door) remove(machine string) error {
	d.change.Lock()
	defer d.change.Unlock()
	d.mu.Lock()
	if d.code != nil && d.code.machine == machine {
		d.code = nil
	}
	d.mu.Unlock()
	if err := d.pins.remove(machine); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cut(machine, arrival{why: machine + " was removed at the door", lacks: LacksMachine})
	return nil
}

// cut ends all that a machine has open here, and forgets it: what comes with another key begins anew. Its old key must be out of pins by
// now. no is for those who wait for its agent. The caller has mu.
func (d *Door) cut(machine string, no arrival) {
	m := d.machines[machine]
	if m == nil {
		return
	}
	for _, g := range slices.Concat(m.reports.in, m.stands.in, m.gauges.in) {
		g.cut()
	}
	for _, c := range m.calls {
		c.settle(no)
		if c.agent != nil {
			c.agent.conn.Close()
		}
	}
	delete(d.machines, machine)
}
