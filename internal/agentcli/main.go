// Package agentcli is the command line of dmc-agent.
//
// Stdout has what was asked for, stderr what went wrong and what an agent at work says. All text that came over a connection goes through
// view.Clean before it is printed.
package agentcli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"runtime"
	"slices"
	"strings"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	start "github.com/FireStarsSoft/Bored-Manager-DMC/internal/program"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/setup"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// The exit codes. They are those of dmc.
const (
	codeOK    = 0
	codeNo    = 1  // the person has said no
	codeWrong = 2  // the command line or agent.toml
	codeGone  = 4  // there is no such job here
	codeAway  = 69 // no door, no controller, or no agent at work
	codeFull  = 75 // not yet
)

// Setup is what a test changes: its agents run beside the one of the computer, and have less time.
type Setup struct {
	Place func() (free func(), err error)
	Times host.Times
	Self  []string // how this program is started, without the word for what it does

	StartSSH func(context.Context) error // these two: see host.Serving
	Awake    func() (free func(), err error)

	// Icon lets run on Windows show an icon in the notification area. No test sets it: somebody may be at that screen.
	Icon bool
	// Browser shows an address to this user. nil: there is no page that connects this computer, and the menu of the icon says what to type.
	Browser func(address string) error

	Forget func(in io.Reader) bool // throws away what was typed until now, and tells whether it could

	Installing
}

// Program is the setup of the real dmc-agent. One that a test has built has another name for its agent, and shows nothing either.
func Program() Setup {
	s := Usual()
	if s.Icon = host.Usual(); s.Icon {
		s.Browser = browse
	}
	return s
}

// Usual is that without what others could see.
func Usual() Setup {
	s := Setup{Place: host.Place, Times: host.DefaultTimes(), StartSSH: host.StartSSH, Awake: host.KeepAwake, Forget: forget, Installing: usualInstalling()}
	if path, err := os.Executable(); err == nil {
		s.Self = []string{path}
	}
	return s
}

// program is one run of dmc-agent.
type program struct {
	Setup
	in        io.Reader
	out, errs io.Writer
}

type command struct {
	name  string
	words string // what stands behind the name
	about string
	run   func(p *program, args []string) int
}

var commands = []command{
	{"install", "[options]", "put the agent on this computer, or put right what is there", install},
	{"connect", "", "check an invite code, and connect this computer to the controller of it", connect},
	{"check", "<address>", "see whether a door answers at an address, and which key it has; needs no code", check},
	{"status", "[--json]", "say whether the agent is connected, and what runs here", status},
	{"stop", "<id>", stopAbout, stop},
	{"drive", "[add|remove]", "show the drives for jobs, or change them: dmc-agent drive --help", drive},
	{"direct", "on|off|status", "let the data of a job come here without the controller, in the same network", direct},
	{"pause", "<time>", "let no new job come to this computer: 1h, 8h or until-resumed", pause},
	{"resume", "", "end the pause of this computer", resume},
	{"update", "[cancel]", "let a new version take the place of this one when no job runs here", update},
	{"run", "", "be the agent of this computer; a service or a task starts it", run},
	{"tray", "", trayAbout, icon},
	{"uninstall", "", "take the agent away again", uninstall},
}

// work is run without its guard. The guard starts it, and nobody types it.
const work = "work"

// These two are for dmc run --there: it starts the first over ssh, and that one the second. The third is for each dmc run and for
// dmc speedtest, which measure the way to this computer with it. Nobody types them.
const (
	job    = "job"
	holder = "hold"
	gauge  = "gauge"
)

const teach = `dmc-agent measures this computer for a controller of dmc, which shares a few
machines between heavy jobs. It connects by itself, and opens no port here
unless you turn on direct connections.

  dmc-agent connect

asks for the code that "dmc agent add" on your PC has printed, checks it, and
connects this computer when you say yes.

Commands:
`

// Main runs one command and returns the exit code of the program.
func Main(s Setup, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	start.Disinherit()
	p := &program{s, stdin, stdout, stderr}
	if len(args) == 0 {
		p.help(stderr)
		return codeWrong
	}
	switch args[0] {
	case "help", "-h", "-help", "--help":
		p.help(stdout)
		return codeOK
	case "version", "-version", "--version":
		fmt.Fprintf(stdout, "dmc-agent %s, protocol %d, %s/%s\n", host.Version, wire.Proto, runtime.GOOS, runtime.GOARCH)
		return codeOK
	case work:
		return serve(p)
	case job:
		return carry(p)
	case holder:
		return keep(p, args[1:])
	case gauge:
		return near(p)
	case setup.SwapWord:
		return swap(p, args[1:])
	}
	names := []string{"help", "version"}
	for _, c := range commands {
		if c.name == args[0] {
			if slices.ContainsFunc(args[1:], func(a string) bool { return a == "-h" || a == "-help" || a == "--help" }) {
				text := fmt.Sprintf("Usage: dmc-agent %s\n\n%s.\n", strings.TrimSpace(c.name+" "+c.words), strings.ToUpper(c.about[:1])+c.about[1:])
				switch c.name {
				case "drive":
					text = driveHelp()
				case "direct":
					text = directHelp
				case "pause":
					text = pauseHelp
				case "resume":
					text = resumeHelp
				case "install":
					text += installHelp
				case "stop":
					text = stopHelp()
				case "update":
					text = updateHelp
				}
				fmt.Fprint(stdout, text)
				return codeOK
			}
			return c.run(p, args[1:])
		}
		names = append(names, c.name)
	}
	if strings.Contains(args[0], "dmc-join-") { // it is not repeated: it is a secret
		return p.fail(codeWrong, "a code is no command. Type dmc-agent connect, and the code when it asks for it")
	}
	if right := conf.Near(args[0], names); right != "" {
		return p.fail(codeWrong, "there is no command %q; did you mean %s?", args[0], right)
	}
	return p.fail(codeWrong, "there is no command %q; dmc-agent help lists them", args[0])
}

func (p *program) help(w io.Writer) {
	fmt.Fprint(w, teach)
	for _, c := range append(slices.Clone(commands), command{name: "version", about: "print the version"}, command{name: "help", about: "print this"}) {
		fmt.Fprintf(w, "  %-20s %s\n", strings.TrimSpace(c.name+" "+c.words), c.about)
	}
}

// say prints a line of what was asked for.
func (p *program) say(format string, args ...any) {
	fmt.Fprintln(p.out, view.Clean(fmt.Sprintf(format, args...), 1000))
}

// fail says why a command ends, and returns its exit code.
func (p *program) fail(code int, format string, args ...any) int {
	fmt.Fprintln(p.errs, "dmc-agent: "+view.Clean(fmt.Sprintf(format, args...), 1000))
	return code
}

// words reads the flags of a command and gives what stands beside them, when that are as many words as there have to be.
func (p *program) words(f *flag.FlagSet, args []string, many int) ([]string, bool) {
	f.SetOutput(io.Discard)
	if err := f.Parse(args); err != nil {
		p.fail(codeWrong, "%s: %v", f.Name(), err)
		return nil, false
	}
	if f.NArg() != many {
		p.fail(codeWrong, "%s: %d words are needed here, not %d. See dmc-agent %s --help", f.Name(), many, f.NArg(), f.Name())
		return nil, false
	}
	return f.Args(), true
}

// logger gives a function that several goroutines can use.
func (p *program) logger() func(string) {
	out := log.New(p.errs, "dmc-agent: ", 0)
	return func(text string) { out.Print(view.Clean(text, 1000)) }
}
