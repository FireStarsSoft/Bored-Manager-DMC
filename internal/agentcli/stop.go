package agentcli

import (
	"cmp"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/FireStarsSoft/DevMachinesController/internal/hold"
)

// stopTime is only replaced by tests.
var stopTime = hold.Times.StopTime

const stopAbout = "end a job that somebody has sent here with dmc run --there"

// stop is for the person at this computer. It says the same to the commands of the job as dmc stop does, and knows nothing of the seat.
func stop(p *program, args []string) int {
	f := flag.NewFlagSet("stop", flag.ContinueOnError)
	project := f.String("project", "", "")
	words, ok := p.words(f, args, 1)
	if !ok {
		return codeWrong
	}
	id := words[0]
	o, err := holding(p)
	if err != nil {
		return p.fail(codeAway, "%v", err)
	}
	a := hold.Asked{Request: hold.Request{Name: hold.Name{Project: *project, Job: id}}, Dial: hold.Here(o), Times: o.Times, Note: p.logger()}
	list := hold.List(a).Wait()
	if list.What != hold.Listed {
		return p.fail(cmp.Or(list.Code, codeAway), "%s", list.Why)
	}
	var projects []string
	left := list.Found[:0:0]
	for _, one := range list.Found {
		if one.Wrong != "" {
			p.fail(codeAway, "%s", one.Wrong)
			continue
		}
		left = append(left, one)
		if !one.Over() && !slices.Contains(projects, one.Project) {
			projects = append(projects, one.Project)
		}
	}
	switch {
	case len(left) == 0 && len(list.Found) > 0:
		return codeAway
	case len(left) == 0:
		return p.fail(codeGone, "nothing of %s is here. A job belongs to the account whose agent works here: type this as that one. dmc-agent status shows what runs", id)
	case len(projects) > 1: // jobs of two controllers can have the same ID
		return p.fail(codeWrong, "there are jobs %s of several projects here. Name one: dmc-agent stop --project %s %s", id, strings.Join(projects, "|"), id)
	case len(projects) == 1:
		left = slices.DeleteFunc(left, func(f hold.Found) bool { return f.Project != projects[0] })
	}
	code, waits := codeOK, false
	if slices.ContainsFunc(list.Found, func(f hold.Found) bool { return f.Wrong != "" }) {
		code = codeAway // nobody knows whether that one runs
	}
	for i, e := range hold.StopAll(a, left, stopTime(o.Times)) {
		p.say("%s", e.Words(hold.Title(left[i], left)))
		waits = waits || e.What == hold.Ended && !e.Held
		switch {
		case e.What == hold.Ended || e.What == hold.Lost || e.Never:
		case e.What == hold.Left && e.Seen:
			code = codeFull
		default:
			code = codeAway
		}
	}
	if code == codeOK && waits {
		p.say("who has sent it finds its output with dmc attach %s, for 7 days", id)
	}
	return code
}

func stopHelp() string {
	return fmt.Sprintf(`Usage: dmc-agent stop [--project <name>] <id>

%s.

The command gets a Ctrl-C (Windows: Ctrl-Break) and has 10 seconds to clean up.
Then it is ended with everything that it has started; a second dmc-agent stop
does that at once. Containers go on. Who is connected to it gets its output and
its exit code. Type it as the account whose agent works here. --project is only
needed when two projects have a job with this ID here.

Exit code 0: it has ended; 2: that is no ID, or --project is needed; 4: nothing
of that job is here; 75: it has not ended yet; 69: something could not be asked.
`, strings.ToUpper(stopAbout[:1])+stopAbout[1:])
}
