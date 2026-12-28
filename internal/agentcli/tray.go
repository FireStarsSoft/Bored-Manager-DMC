package agentcli

import (
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/tray"
)

// iconOptions are what the icon works with. The page that connects a computer is not there yet: without it the menu says what to type.
func (p *program) iconOptions() (tray.Options, error) {
	files, _, err := places()
	jobTimes := func() (suspend, end time.Duration, err error) {
		t, _, err := conf.LoadJobTimes(files.Config)
		return t.Suspend, t.End, err
	}
	return tray.Options{Files: files, Self: p.Self, JobTimes: jobTimes, Say: p.logger()}, err
}
