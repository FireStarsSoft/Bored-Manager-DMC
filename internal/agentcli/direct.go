package agentcli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// usualDirect is the port for direct connections when nobody names one.
const usualDirect = 7444

// ruleName is that of the rule in a firewall.
const ruleName = "dmc-agent direct"

const directHelp = `Usage: dmc-agent direct on [--port 7444]
       dmc-agent direct off
       dmc-agent direct status

A job of dmc run --there reaches this computer through the controller. When both
computers are in the same network, its data can come here directly, which spares
the controller the work and is often faster.

on allows that. The port stays closed until the owner of the controller asks for
a connection. Then it is open for 20 seconds, and only for the addresses of the
computer that has asked. From there it leads to the SSH server for jobs, which
takes the same keys as before. Without the controller nobody can ask.

A firewall here can still be in the way. on and status print the command that
opens it for this program: only an administrator can type that.
`

// wall is what is known of the firewall of this computer. Nothing here changes it.
type wall struct {
	says  string   // a sentence
	next  string   // what to do with the commands
	types []string // the commands, for an administrator
}

// These look at the firewall, for the program of the agent and a port: before somebody comes, and when nobody comes there any more, because
// direct connections are off or because they are at another port now. Tests replace them.
var wallFor, wallAfter = thisWall, oldWall

// direct is dmc-agent direct. It writes the file and prints; the agent at work sees that with its next reading, and opens nothing before it is asked.
func direct(p *program, args []string) int {
	if len(args) == 0 {
		return p.fail(codeWrong, "direct: on, off or status? See dmc-agent direct --help")
	}
	f := flag.NewFlagSet("direct "+args[0], flag.ContinueOnError)
	port := int64(0)
	switch args[0] {
	case "on":
		f.Int64Var(&port, "port", 0, "")
	case "off", "status":
	default:
		if right := conf.Near(args[0], []string{"on", "off", "status"}); right != "" {
			return p.fail(codeWrong, "direct: there is no %q here; did you mean %s?", args[0], right)
		}
		return p.fail(codeWrong, "direct: there is no %q here, only on, off and status", args[0])
	}
	if _, ok := p.words(f, args[1:], 0); !ok {
		return codeWrong
	}
	named := false
	f.Visit(func(*flag.Flag) { named = true })
	if named && (port < conf.LeastDirect || port > 65535) {
		return p.fail(codeWrong, "direct on: the port has to be a number from %d to 65535", conf.LeastDirect)
	}
	files, _, err := places()
	if err != nil {
		return p.fail(codeWrong, "%v", err)
	}
	works := p.works(files)
	if !works && p.stranger(files) || os.Geteuid() == 0 && ofAnother(files) { // as for a pause
		return p.fail(codeWrong, "this is root, and root has no agent here. Type the command as the user whose agent it is, without sudo. Nothing was changed")
	}
	self := ""
	if len(p.Self) > 0 {
		self = p.Self[0]
	}
	if args[0] == "status" {
		own, err := conf.LoadOwnAgent(files.Config)
		switch {
		case err != nil:
			return p.fail(codeWrong, "%v", err)
		case own.Direct == nil:
			p.say("Direct connections are off: this computer opens no port. To turn them on: dmc-agent direct on")
			return codeOK
		}
		p.say("Direct connections are on, at port %d. It is only open for 20 seconds after the owner of the controller has asked, and only for his computer.", *own.Direct)
		if own.SSHPort == nil {
			p.say("But there is no SSH for jobs on this computer, so nobody is let in.")
		}
		p.wall(wallFor(self, *own.Direct))
		return codeOK
	}

	unlock, err := conf.LockOwnAgent(context.Background(), files.Config)
	if err != nil {
		return p.fail(codeWrong, "%v. Nothing was changed", err)
	}
	defer unlock()
	own, err := conf.LoadOwnAgent(files.Config)
	if err != nil {
		return p.fail(codeWrong, "%v. Nothing was changed", err)
	}
	old := own.Direct
	if args[0] == "off" {
		if old == nil {
			p.say("Direct connections are off already. Nothing was changed.")
			return codeOK
		}
		own.Direct = nil
	} else {
		switch {
		case own.SSHPort == nil:
			return p.fail(codeWrong, "direct on: there is no SSH for jobs on this computer, so there is nothing to come to. Nothing was changed")
		case named:
		case old != nil:
			port = *old
		default:
			port = usualDirect
		}
		if port == *own.SSHPort {
			return p.fail(codeWrong, "direct on: port %d is that of the SSH server for jobs. Name another one with --port. Nothing was changed", port)
		}
		own.Direct = &port
	}
	switch err := own.Save(files.Config); {
	case errors.Is(err, conf.ErrWritten):
		p.fail(codeOK, "%v", err)
	case err != nil:
		return p.fail(codeWrong, "agent.toml cannot be written: %v. Nothing was changed", err)
	}
	if own.Direct == nil {
		p.say("Direct connections are off. What is connected now stays until it ends.")
	} else {
		p.say("Direct connections are on, at port %d. It stays closed until the owner of the controller asks, and is then open for 20 seconds, only for his computer.", port)
	}
	if works {
		p.say("The agent sees that within seconds.")
	} else {
		p.say("The agent does not run now. This counts from its next start.")
	}
	if own.Direct == nil {
		p.wall(wallAfter(self, *old, true))
	} else {
		if old != nil && *old != port {
			p.wall(wallAfter(self, *old, false))
		}
		p.wall(wallFor(self, port))
	}
	return codeOK
}

func (p *program) wall(w wall) {
	if w.says != "" {
		p.say("%s", w.says)
	}
	if len(w.types) > 0 {
		p.say("%s", w.next)
	}
	for _, line := range w.types {
		fmt.Fprintln(p.out, "  "+view.Clean(line, 2*longest))
	}
}
