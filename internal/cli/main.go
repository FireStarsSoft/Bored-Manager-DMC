// Package cli reads the command line, puts the other packages together and prints what they say.
//
// Stdout has only what was asked for. Every sentence for people goes to stderr. Text that came over a connection goes through
// view.Clean before it is printed.
package cli

import (
	"errors"
	"fmt"
	"io"
	"runtime"
	"slices"
	"strings"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/program"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// The exit codes that come from here. All others come from the controller or from the work.
const (
	codeOK    = 0
	codeWrite = 1  // stdout cannot be written
	codeWrong = 2  // the command line, the configuration, or the wrong place
	codeNever = 3  // no runner for it, or no machine that it could connect to
	codeGone  = 4  // the job is over
	codeHeld  = 5  // another command works in the seat
	codeAway  = 69 // no controller, or it cannot do its work
	codeFull  = 75 // not now: every place is taken
	codeLost  = 76 // the machine of the job restarted
)

// command is one word behind dmc.
type command struct {
	name  string
	words string // what stands behind the name, beside flags
	about string
	more  string // for its --help, below the flags
	run   func(c command, args []string, s streams) int
}

// streams are those of the program. Only the work of dmc run and the screen use the ones of package os.
type streams struct {
	in        io.Reader
	out, errs io.Writer
}

// say prints a sentence for people. An error of the configuration can have several lines.
func (s streams) say(format string, args ...any) {
	lines := strings.Split(fmt.Sprintf(format, args...), "\n")
	for i := range lines {
		lines[i] = view.Clean(lines[i], 1000)
	}
	fmt.Fprintln(s.errs, "dmc: "+strings.Join(lines, "\n"))
}

// fail says why a command ends, and gives the exit code for it.
func (s streams) fail(err error) int {
	s.say("%v", err)
	var f *failure
	if errors.As(err, &f) {
		return f.code
	}
	return codeWrong
}

// failure is an error with an exit code of its own.
type failure struct {
	code int
	err  error
}

func (f *failure) Error() string { return f.err.Error() }

func (f *failure) Unwrap() error { return f.err }

// ExitCode is where run.Refuse looks for the code.
func (f *failure) ExitCode() int { return f.code }

var commands = []command{
	{"run", "-- <command>", "wait for a seat, run a command in it, and give the seat back", moreRun, runJob},
	{"lease", "", "only ask for a seat, for a script that cannot be put into one command", moreLease, lease},
	{"wait", "<id>", "go on waiting for a job; its place in the queue is kept", moreWait, wait},
	{"attach", "<id>", "come back to a job of dmc run --there, for its output and its end", moreAttach, attach},
	{"stop", "<id>", "end a job of dmc run --there, and give its seat back", moreStop, stopJob},
	{"release", "<id>", "give a seat back", "", release},
	{"cancel", "<id>", "take a job that waits out of the queue", "", cancel},

	{"queue", "", "the machines, what runs there, what waits and why", "", queue},
	{"machines", "", "the machines and runners: addresses, what is free, what is closed and why", "", machines},
	{"job", "<id>", "all about one job", moreJob, job},
	{"mine", "", "the jobs of one project, with those that ended in the last 7 days", "", mine},
	{"history", "", "jobs that have ended, and what earlier runs of a work used", "", history},
	{"screen", "", "show it all in the terminal, always up to date", "", screen},
	{"probe", "", "measure this computer; needs no configuration and no controller", "", probe},
	{"test", "[machine ...]", "send a small job to each machine and say where it does not get through", moreTest, testMachines},

	{"pause", "<machine>", "for the owner: no new job on a machine and those inside it", moreMachine, pause},
	{"resume", "<machine>", "for the owner: end a pause", moreMachine, resume},
	{"allow", "<machine>", "for the owner: let a project use the exclusive runners of a machine", moreMachine, allow},
	{"drop", "<id>", "for the owner: remove a job that is stuck, whatever still runs", "", drop},
	{"speedtest", "<machine>", "for the owner: measure how fast bytes get to a machine and back", moreSpeed, speedtest},

	{"connect", "<machine>", "be the way of ssh to a machine behind the door: its ProxyCommand", moreConnect, connect},

	{"controller", "", "decide which job starts when; one on the whole network", "", controllerMain},
	{"door", "", "let agents of the network in to the controller on this machine", moreDoor, doorMain},
	{"agent", "", "measure this computer for the controller; one on each computer", moreAgent, agentMain},
	{"gateway", "", "connect stdin and stdout with the controller on this machine; ssh starts it", "", gateway},
}

// Main runs one command and returns the exit code of the program.
func Main(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	program.Disinherit()
	s := streams{stdin, stdout, stderr}
	if len(args) == 0 {
		fmt.Fprint(stderr, brief)
		return codeWrong
	}
	switch args[0] {
	case "help", "-h", "-help", "--help":
		switch {
		case len(args) == 1 || args[1] == "help":
			fmt.Fprint(stdout, teach)
			return codeOK
		case args[1] == "version":
			fmt.Fprint(stdout, "Usage: dmc version\n\nPrint the version of this program and the number of the language that it speaks.\n")
			return codeOK
		}
		if args[1] == "agent" && len(args) > 2 {
			args = []string{"agent", args[2], "--help"} // dmc help agent update
		} else {
			args = []string{args[1], "--help"} // dmc help run
		}
	case gauge:
		return near(s)
	case "version", "-version", "--version":
		fmt.Fprintf(stdout, "dmc %s, protocol %d, %s/%s\n", host.Version, wire.Proto, runtime.GOOS, runtime.GOARCH)
		return codeOK
	}
	if i := slices.IndexFunc(commands, func(c command) bool { return c.name == args[0] }); i >= 0 {
		return commands[i].run(commands[i], args[1:], s)
	}
	names := []string{"help", "version"}
	for _, c := range commands {
		names = append(names, c.name)
	}
	if right := conf.Near(args[0], names); right != "" {
		s.say("there is no command %q; did you mean %s?", args[0], right)
	} else {
		s.say("there is no command %q; dmc help lists them", args[0])
	}
	return codeWrong
}
