package wire

import (
	"errors"
	"fmt"
	"net/netip"
	"time"
)

// What an agent and the door of the controller say to each other before the lines of this language begin: one line from the agent, and
// one from the door. Each is a JSON object. A field that is not known is skipped.
//
//	agent  {"want":"report"}
//	door   {"ok":true,"machine":"win-2"}
//
// What comes after them depends on what the agent wants:
//
//	report  its Hello, as behind a gateway. The [Gate] is written by the door
//	stand   a [DoorLine] now and then, both ways, for as long as both live
//	carry   bytes of somebody else, both ways. Each side can end what it says and still hear the other
//	speed   one way of a measurement, as package speed has it. The call has said which. On the way to the agent, the round trips come
//	        first: the door asks. Then the side that gives begins
//	gauge   a short measurement of both ways, when the door has said yes. The controller has given the key for it, see [KindGauge]. The
//	        agent gives first
//	check   nothing. It asks what a join code is good for, and does not use it up
//	join    nothing. From now on the key of this connection is that of the machine for which the code was made

// DoorAsk is the line of the agent. It does not say which machine it is of: the door knows that by the key.
type DoorAsk struct {
	Want   string `json:"want"`
	Yield  bool   `json:"yield,omitempty"`  // report, stand: only when no other agent of this machine does the same
	Token  string `json:"token,omitempty"`  // carry, speed: from the call
	Key    string `json:"key,omitempty"`    // gauge: from the controller
	Secret string `json:"secret,omitempty"` // check, join: of the join code, as pin.Secret.Text writes it
	User   string `json:"user,omitempty"`   // join: the account that jobs log in to
}

// What an agent may want.
const (
	WantReport = "report"
	WantStand  = "stand"
	WantCarry  = "carry"
	WantSpeed  = "speed"
	WantGauge  = "gauge"
	WantCheck  = "check"
	WantJoin   = "join"
)

// DoorAnswer is the line of the door. Without OK it says why not, ends the connection, and may think otherwise later.
type DoorAnswer struct {
	OK      bool   `json:"ok"`
	Machine string `json:"machine,omitempty"` // as the controller calls the one of this key
	Why     string `json:"why,omitempty"`
	Used    string `json:"used,omitempty"` // check: the machine for which the code was used
}

// DoorCheck is the answer to check when the code is good.
type DoorCheck struct {
	DoorAnswer
	LeftS      int64     `json:"left_s"`  // seconds until the code ends
	Version    string    `json:"version"` // of the door
	Now        time.Time `json:"now"`
	Controller bool      `json:"controller"` // it runs
}

// DoorLine is a line on the way of an agent that stands. One with nothing in it that the other side knows is skipped, and still shows that
// somebody is there.
//
//	door   {"do":"carry","machine":"win-2","token":"..."}  connect again, with this token
//	door   {"do":"speed","way":"to","token":"..."}         likewise: to is to the agent, from is from it
//	door   {"do":"direct","from":["192.0.2.5"],"token":"..."}  let who comes from there in without the door, for a short time
//	agent  {"at":"192.0.2.7:7444","token":"..."}           the answer to that one: it does not connect again
//	agent  {"no":"why not","token":"..."}                  in place of that
//	door   {"no":"another agent of win-2 has ..."}         its last line: who comes back now without yield takes the place from that one
//	both   {"ping":1}
type DoorLine struct {
	Do      string `json:"do,omitempty"`
	Machine string `json:"machine,omitempty"`
	Way     string `json:"way,omitempty"`   // speed: see WayTo
	Token   string `json:"token,omitempty"` // good once, for a short time, and only with the key of the agent that got it
	No      string `json:"no,omitempty"`
	Ping    int    `json:"ping,omitempty"`

	From []string `json:"from,omitempty"` // direct: see Comers
	At   string   `json:"at,omitempty"`   // direct: where the agent listens now, an address and a port
}

// MostFrom is how many addresses one question for a direct connection may name. A computer has one in each of its networks.
const MostFrom = 8

// Comers reads the addresses for which a direct connection is asked. Only one that a single computer can have counts: with 0.0.0.0, or that of
// a whole group, somebody could try to mean everybody.
func Comers(from []string) (list []netip.Addr, err error) {
	if len(from) == 0 || len(from) > MostFrom {
		return nil, fmt.Errorf("a direct connection is for 1 to %d addresses, not for %d", MostFrom, len(from))
	}
	for _, text := range from {
		a, err := netip.ParseAddr(text)
		if err != nil || !OfOne(a) {
			return nil, fmt.Errorf("%.40q is no IPv4 address of a computer", text)
		}
		list = append(list, a)
	}
	return list, nil
}

// OfOne tells whether this is an IPv4 address that one computer can have.
func OfOne(a netip.Addr) bool {
	return a.Is4() && !a.IsUnspecified() && !a.IsMulticast() && a != netip.AddrFrom4([4]byte{255, 255, 255, 255})
}

// Place reads the At of an agent.
func Place(at string) (p netip.AddrPort, err error) {
	if p, err = netip.ParseAddrPort(at); err != nil || !OfOne(p.Addr()) || p.Port() == 0 {
		return p, errors.New("the agent does not say in a way that can be read where it listens")
	}
	return p, nil
}

// Why an agent does not come. The door knows these words, and tells the owner which part is missing.
const (
	NoSSH    = "there is no SSH for jobs on this computer: its agent.toml has no ssh_port"
	NoPlace  = "this computer has as many connections through its agent already as are possible"
	NoSpeed  = "the speed may not be measured on this computer: speed_gb_per_day in its agent.toml is 0"
	NoDirect = "direct connections are off on this computer: its agent.toml has no direct_port"
	NoMore   = "what is left of speed_gb_per_day in its agent.toml is not enough for today. Try again tomorrow"
)

// NoIdea begins the no to a call that this version of the agent does not know, in the words of every version.
const NoIdea = "this version of dmc-agent "

// What the door calls an agent for. To anything else that stands in Do the agent says no.
const (
	DoCarry  = "carry"
	DoSpeed  = "speed"
	DoDirect = "direct"
)

// The ways of a measurement.
const (
	WayTo   = "to"
	WayFrom = "from"
)
