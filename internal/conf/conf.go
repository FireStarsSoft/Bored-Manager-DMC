// Package conf reads the files of configuration. A key that it does not know is an error with its name.
package conf

import (
	"slices"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
)

// Machines is machines.toml, on the controller only, with the files of the folder machines.d beside it. Each of those has one or more
// parts [node.x] and [runner.x], as here. What is for all machines stands only in machines.toml.
//
//	here       = "lab-1"      # the machine of the controller, when it is one of the nodes: it is then read without another agent
//	utc_offset = "+07:00"
//	refresh_ms = 1000         # agents read and report this often, and the screen begins with it
//
//	[node.win-1]
//	kind    = "windows"
//	reserve = { cpu = 2, ram = 10, commit = 10 }
//
//	[node."win-1/wsl"]
//	kind    = "wsl-vm"
//	parent  = "win-1"
//	reserve = { cpu = 2, ram = 2 }
//
//	[node.linux-1]
//	id           = "m3"          # a short name, for the screen and for commands
//	address      = "192.0.2.13"  # shown in place of the first one that its agent reports
//	kind         = "linux"
//	reserve      = { cpu = 2, ram = 2 }
//	min_disk_gib = 15
//
//	[runner.linux-1]
//	node   = "linux-1"
//	labels = ["linux", "x64", "docker", "kvm"]
//	ssh    = "linux-1"
//
//	[times]                   # each has a default; the names of sched.Times and of Timing in small letters
//	warm_agent = "1m"
//	beat       = "30s"
type Machines struct {
	Sched  sched.Config // in the order of the file, then those of the folder in the order of their files
	Kinds  []string     // likewise, one for each machine: see view.KindLinux
	Labels []Label      // likewise
	Here   string       // empty: the controller reads no machine itself
	Offset int          // in seconds: only for showing times of day
	Timing Timing
	// SpeedOff: measure_speed is false. Then no line is measured without somebody who has asked for it.
	SpeedOff bool
	// Files has the runners that come from the folder machines.d, each with its file, such as machines.d/win-2.toml. nil: there are none.
	Files map[string]string
	Homes map[string]string // likewise the machines
}

// Label is what people know a machine by, beside its name. Both parts can be empty.
type Label struct {
	ID      string
	Address string
}

// Label returns that of the machine with this index.
func (m *Machines) Label(i int) Label {
	if i < 0 || i >= len(m.Labels) {
		return Label{}
	}
	return m.Labels[i]
}

// Named returns the name of the machine that a person calls so: by its ID, or by its name. Anything else comes back as it is.
func (m *Machines) Named(name string) string {
	if i := slices.IndexFunc(m.Labels, func(l Label) bool { return l.ID != "" && l.ID == name }); i >= 0 {
		return m.Sched.Machines[i].Name
	}
	return name
}

// Timing is refresh_ms and the part of [times] that package sched does not know.
type Timing struct {
	Refresh time.Duration // agents read and report
	Beat    time.Duration // commands send a sign
	Answer  time.Duration // without an answer the connection counts as cut
	Tick    time.Duration // the controller lets time pass
	// Late: when the last event that was taken in is older than this, the controller goes on as after a restart. The last sign of a
	// command can be Beat and Answer old already, and with Late it must not come to sched.Times.HolderLost: the first event would
	// count commands as gone whose signs wait to be read. A file in which it does is refused.
	Late time.Duration
}

// DefaultTiming returns the usual ones.
func DefaultTiming() Timing {
	return Timing{Refresh: time.Second, Beat: 30 * time.Second, Answer: 20 * time.Second, Tick: 5 * time.Second, Late: 35 * time.Second}
}

// Client is client.toml: how the commands and the agent on this computer reach the controller. $DMC_CONFIG names another file.
//
//	machine    = "win-1"                       # in WSL: win-1/wsl
//	controller = "lab-1"                       # SSH alias, or "local"
//	program    = "~/.local/bin/dmc"            # on the controller; the login shell there reads the ~
//
//	ssh_for_jobs = 'C:\Program Files\Git\usr\bin\ssh.exe'  # only for the data of dmc run --there; absent: the usual ssh
//
//	[agent]
//	controller = "lab-1-agent"                 # another alias of the same machine, with the key of the agent and IdentitiesOnly
//	distro     = "docker-desktop"
type Client struct {
	Machine string // name of this machine in the tree
	Command Link
	Agent   Agent
	JobSSH  string // the whole path of another ssh for the data of jobs; empty: the usual one
}

// Link is one way to the controller.
type Link struct {
	Controller string   // SSH alias, or "local": the socket on this machine
	Program    string   // full path of dmc on the controller, or one that begins with ~/
	Connect    []string // the whole command instead of ssh; Controller and Program are not used then
}

// Agent is what only dmc agent needs. It has a way of its own, because its key gives another role than that of the commands. What
// becomes part of a command or a path on this computer stands here and never comes from the controller.
type Agent struct {
	Link   Link    // Program as for the commands when it is not given
	Disk   string  // path on the file system that is looked at; "/" or "C:\" when it is not given
	Distro string  // Windows: the distribution of WSL that is read; "docker-desktop" when it is not given
	Drives []Drive // only from [OwnAgent.Reads]; then they are measured in place of Disk
}
