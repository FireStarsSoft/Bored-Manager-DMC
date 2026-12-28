package host

import (
	"path/filepath"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/far"
	"github.com/FireStarsSoft/DevMachinesController/internal/speed"
)

// usualSpeed counts when agent.toml says nothing, in GB.
const usualSpeed = 10

// speedPerDay is how many bytes may be measured on this computer in a day.
func speedPerDay(c *conf.OwnAgent) int64 {
	gb := int64(usualSpeed)
	if c.Speed != nil {
		gb = *c.Speed
	}
	return gb * 1_000_000_000
}

// newMeter keeps its count beside the key: the folder of the status is empty after a restart on some systems.
func newMeter(files Files, perDay func() int64) *far.Meter {
	return far.NewMeter(perDay, speed.NewDay(filepath.Join(filepath.Dir(files.Key), "speed.json")))
}
