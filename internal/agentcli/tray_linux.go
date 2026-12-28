package agentcli

import (
	"context"
	"flag"
	"os"
	"os/signal"
	"syscall"

	"github.com/FireStarsSoft/DevMachinesController/internal/tray"
)

const trayAbout = "show the icon of the agent in the notification area"

// icon is dmc-agent tray. The desktop starts it when the user signs in, and nobody reads what it says then.
func icon(p *program, args []string) int {
	f := flag.NewFlagSet("tray", flag.ContinueOnError)
	tried := f.String("tried", "", "") // it has started itself again for this version of the agent
	if _, ok := p.words(f, args, 0); !ok {
		return codeWrong
	}
	o, err := p.iconOptions()
	if err != nil {
		return p.fail(codeWrong, "%v", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	tell := func(string) {}
	if tray.Typed(p.out) {
		tell = func(text string) { p.say("%s", text) }
	}
	if err := tray.Show(ctx, o, *tried, tell); err != nil {
		return p.fail(codeAway, "%v", err)
	}
	return codeOK
}
