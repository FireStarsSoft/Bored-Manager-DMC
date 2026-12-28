package agentcli

import (
	"flag"

	"github.com/FireStarsSoft/DevMachinesController/internal/tray"
)

const trayAbout = "start the agent again, with its icon in the notification area"

// pipeFlag stands behind tray when the agent starts its icon. Nobody types it.
const pipeFlag = "pipe"

// icon is dmc-agent tray.
func icon(p *program, args []string) int {
	f := flag.NewFlagSet("tray", flag.ContinueOnError)
	child := f.Bool(pipeFlag, false, "")
	if _, ok := p.words(f, args, 0); !ok {
		return codeWrong
	}
	if !p.Icon {
		return p.fail(codeWrong, "this program was built for a test, and shows no icon")
	}
	o, err := p.iconOptions()
	if err != nil {
		return p.fail(codeWrong, "%v", err)
	}
	if *child {
		return tray.Show(o, p.in)
	}
	if err := tray.Call(o, func(text string) { p.say("%s", text) }); err != nil {
		return p.fail(codeAway, "%v", err)
	}
	return codeOK
}
