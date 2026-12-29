package agentcli

import (
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/tray"
)

// iconOptions are what the icon works with.
func (p *program) iconOptions() (tray.Options, error) {
	files, home, err := places()
	jobTimes := func() (suspend, end time.Duration, err error) {
		t, _, err := conf.LoadJobTimes(files.Config)
		return t.Suspend, t.End, err
	}
	o := tray.Options{Files: files, Self: p.Self, Typed: p.typed(), JobTimes: jobTimes, Say: p.logger()}
	if err == nil && p.Browser != nil && len(p.Self) > 0 {
		o.Page = p.page(files, home).Show
	}
	return o, err
}
