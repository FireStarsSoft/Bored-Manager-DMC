package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/agent"
	"github.com/FireStarsSoft/DevMachinesController/internal/host"
	"github.com/FireStarsSoft/DevMachinesController/internal/read"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// probed is one machine that dmc probe measures.
type probed struct {
	view.Machine
	reader read.Reader
}

const (
	probePause = 5 * time.Second  // CPU is the mean between two rounds
	probeMost  = 20 * time.Second // for one round of one machine
)

// The usual reserve, as in the example of the configuration.
var (
	reserveWindows = view.Level{CPU: 2000, Mem: 10 << 30, Commit: 10 << 30}
	reserveLinux   = view.Level{CPU: 2000, Mem: 2 << 30}
)

// probe measures this computer without a controller. It changes nothing and does not start WSL.
func probe(c command, args []string, s streams) int {
	var o shown
	f := newFlags(c.name)
	o.flags(f)
	if _, code, ok := c.parse(f, args, s); !ok {
		return code
	}
	name, own, err := ownConf()
	if err != nil {
		return s.fail(err)
	}
	if name == "" {
		name = "here"
	}
	here, err := read.Here(read.Options{Disk: own.Disk, Temp: true})
	if err != nil {
		return s.fail(err)
	}
	defer here.Close()
	all := []*probed{{view.Machine{Name: name, Kind: runtime.GOOS, Reserve: reserveLinux}, here}}
	switch {
	case read.InWSL():
		all[0].Kind = view.KindWSL
		s.say("this is only the part of the virtual machine of WSL: it lies inside Windows, and what containers of other distributions use is not seen here. dmc probe on Windows shows both")
	case runtime.GOOS == "windows":
		all[0].Reserve = reserveWindows
		wsl, err := read.WSL(read.Options{Distro: own.Distro})
		if err != nil {
			return s.fail(err)
		}
		defer wsl.Close()
		all = append(all, &probed{view.Machine{Name: name + "/wsl", Parent: name, Kind: view.KindWSL, Reserve: reserveLinux}, wsl})
	}
	first := true
	return o.show(s, question{rest: func() {}, text: probeText, get: func() (json.RawMessage, error) {
		if first {
			first = false
			measure(all)
			time.Sleep(probePause)
		}
		return json.Marshal(measure(all))
	}})
}

// measure takes one round of every machine. What nobody has a seat for is other load here, because there is no controller to ask.
func measure(all []*probed) *view.Answer {
	a := &view.Answer{Format: view.Version, Made: time.Now().UTC().Truncate(time.Second), Controller: view.Controller{Version: host.Version},
		Runners: []view.Runner{}, Strays: []view.Stray{}}
	_, a.Controller.Offset = time.Now().Zone()
	for _, p := range all {
		m := p.Machine
		ctx, stop := context.WithTimeout(context.Background(), probeMost)
		r, err := p.reader.Read(ctx, false)
		stop()
		switch {
		case errors.Is(err, read.ErrOff):
			m.Closed = &view.Block{Kind: "off", Machine: m.Name, Why: err.Error()}
		case err != nil:
			m.Closed = &view.Block{Kind: "trouble", Machine: m.Name, Why: "cannot be measured: " + err.Error()}
		default:
			m.Open, m.Read, m.Total, m.Outside, m.Disk, m.TempC = true, a.Made, r.Total, r.Used, &r.Disk, r.TempC
			m.Free = view.Level{CPU: m.Total.CPU - m.Reserve.CPU - m.Outside.CPU, Mem: m.Total.Mem - m.Reserve.Mem - m.Outside.Mem}
			if m.Kind == view.KindWindows {
				m.Free.Commit = m.Total.Commit - m.Reserve.Commit - m.Outside.Commit
			}
			a.Strays = append(a.Strays, agent.Match(m.Name, nil, r).Strays...)
			if r.NoDocker != nil {
				a.Controller.Trouble = fmt.Sprintf("Docker on %s cannot be asked: %v", m.Name, r.NoDocker)
			}
		}
		a.Machines = append(a.Machines, m)
	}
	return a
}

func probeText(a *view.Answer, width int) string {
	text := ""
	if a.Controller.Trouble != "" {
		text = view.Clean(a.Controller.Trouble, 1000) + "\n\n"
	}
	text += machineTable(a, true, narrow(width)).fit(width) +
		partTable(a.Strays, "All that runs in containers and units now; seats are not known here", "", width)
	text += "\nFree is what is left of the total without the usual reserve and what runs now.\n"
	if len(a.Machines) > 1 {
		text += "A job in WSL counts on both machines.\n"
	}
	return text
}
