package wire

import "time"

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
//	check   nothing. It asks what a join code is good for, and does not use it up
//	join    nothing. From now on the key of this connection is that of the machine for which the code was made

// DoorAsk is the line of the agent. It does not say which machine it is of: the door knows that by the key.
type DoorAsk struct {
	Want   string `json:"want"`
	Yield  bool   `json:"yield,omitempty"`  // report, stand: only when no other agent of this machine does the same
	Token  string `json:"token,omitempty"`  // carry, speed: from the call
	Secret string `json:"secret,omitempty"` // check, join: of the join code, as pin.Secret.Text writes it
	User   string `json:"user,omitempty"`   // join: the account that jobs log in to
}

// What an agent may want.
const (
	WantReport = "report"
	WantStand  = "stand"
	WantCarry  = "carry"
	WantSpeed  = "speed"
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
}

// Why an agent does not come. The door knows these words, and tells the owner which part is missing.
const (
	NoSSH   = "there is no SSH for jobs on this computer: its agent.toml has no ssh_port"
	NoPlace = "this computer has as many connections through its agent already as are possible"
	NoSpeed = "the speed may not be measured on this computer: speed_gb_per_day in its agent.toml is 0"
	NoMore  = "what is left of speed_gb_per_day in its agent.toml is not enough for today. Try again tomorrow"
)

// NoIdea begins the no to a call that this version of the agent does not know, in the words of every version.
const NoIdea = "this version of dmc-agent "

// What the door calls an agent for. To anything else that stands in Do the agent says no.
const (
	DoCarry = "carry"
	DoSpeed = "speed"
)

// The ways of a measurement.
const (
	WayTo   = "to"
	WayFrom = "from"
)
