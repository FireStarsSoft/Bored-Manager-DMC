package wire

// A gauge is a short measurement of how fast bytes get from one computer to another. The controller has one place for all of them, gives
// it to one at a time, and carries none of the bytes. No side measures without having asked, and each keeps its own limits whatever the
// controller says.
//
//	agent       {"t":"gauge","n":41,"b":{}}                   on the connection of its reports: may I?
//	controller  {"t":"answer","n":41,"b":{"code":0,"key":"…"}} yes. 75: not now, ask again in some minutes. 2: an older controller, never here
//	agent       {"t":"gauge","b":{"key":"…"}}                 on a second connection, in place of its Hello
//	controller  {"t":"answer","b":{"code":0}}                 and then the gateway measures with the agent, see package speed
//	controller  {"t":"gauge-stop"}                            to the gateway at any time: it closes the way to the agent
//	gateway     {"t":"gauged","b":{...}}                      it has stopped. Without this line the controller waits before the next one
//	agent       {"t":"gauged","n":42,"b":{...}}               on the connection of its reports: what it was
//
// The door of dmc-agent does the same as the gateway, see [WantGauge].
//
// A command asks with the job that waits for it, and for the way to the machine of that one. It gets its answer when the agent there has
// measured its own way, or did not in time. After a yes it has the place until it says gauged, but at most for a minute, and hears a gauge-stop
// itself.
//
// dmc speedtest asks with a machine in place of a job, and only the owner may do that. Neither the half hour nor measure_speed holds it up, and
// it has the place for at most two minutes. 69: no agent of that machine is connected.
const (
	KindGauge     = "gauge"      // Gauge, from an agent and a command
	KindGauged    = "gauged"     // Gauged, likewise
	KindGaugeStop = "gauge-stop" // with nothing in it, from the controller to whoever measures
)

// Gauge asks for the place, or uses the key that came as the answer.
type Gauge struct {
	Key string `json:"key,omitempty"` // only as the first line of a second connection. It is good once, for 5 seconds, for one machine
	Job string `json:"job,omitempty"` // from a command that has a seat for it

	// These two only from dmc speedtest, in place of Job.
	To    string `json:"to,omitempty"`    // the machine at the other end. The one where it is typed: the line of that one to the controller
	Force bool   `json:"force,omitempty"` // also beside jobs, and a new seat does not end it
}

// Gauged says what was measured. Both sides know the same numbers. An agent says it again after each new connection, so the controller
// can forget it.
type Gauged struct {
	To   string `json:"to,omitempty"`              // from a command: Answer.To. Absent: the controller, or a command that never heard its yes
	Bits int64  `json:"bits_per_s,omitempty"`      // from who says it. Absent: it was never measured
	Back int64  `json:"back_bits_per_s,omitempty"` // to who says it
	Ago  int64  `json:"ago_ms,omitempty"`          // how old the two are: the clocks of two computers are not the same
	Why  string `json:"why,omitempty"`             // the last try gave nothing. The numbers are those from before it

	// Door is only from dmc speedtest: what the door has measured with the machine at the other end. That command can also say nothing but
	// this, or nothing at all: then the line between the two computers was not tried. A dmc run that somebody stops while it measures says nothing but To:
	// its place is free again, and that is no failure of the line.
	Door *Both `json:"door,omitempty"`
}

// Both ways of the line of an agent to the controller.
type Both struct {
	Bits int64 `json:"bits_per_s"`      // from the agent
	Back int64 `json:"back_bits_per_s"` // to it
}

// What the other end of the way to a machine is, in Answer.There: which program measures with a command that has asked.
const (
	ThereDmc     = "dmc"
	ThereAgent   = "dmc-agent"
	ThereWindows = "dmc-agent.exe"
)
