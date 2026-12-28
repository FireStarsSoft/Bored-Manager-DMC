package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// What nobody can ever have is refused before anything is queued. What is only not there now waits for its seat.
func TestDriveFlags(t *testing.T) {
	free := int64(1 << 30)
	now := time.Now()
	drives := []view.Drive{{Name: "d", Kind: "nvme", Size: 900 << 30, Free: &free}, {Name: "e", Kind: "hdd", Size: 400 << 30, Free: &free}, {Name: "tape", Kind: "ssd", Gone: true}}
	a := &view.Answer{
		Machines: []view.Machine{
			{Name: "win-1", Kind: view.KindWindows, Open: true, Read: now},
			{Name: "win-2", Kind: view.KindWindows, Open: true, Read: now, MinDisk: 10 << 30, Drives: drives},
			{Name: "win-2/wsl", Kind: view.KindWSL, Parent: "win-2", Open: true, Read: now},
			{Name: "win-3", Kind: view.KindWindows, Lost: true, Read: now, Drives: drives[:1]},
			{Name: "linux-1", Kind: "linux", Open: true, Read: now, MinDisk: 10 << 30, Drives: drives[:2]},
			{Name: "linux-2", Kind: "linux", Open: true, Read: now, Drives: []view.Drive{{Name: "home", Size: 100 << 30, Free: &free}}},
			{Name: "win-4", Kind: view.KindWindows, Open: true, Read: now, MinDisk: 1000 << 30, Drives: drives[:2]},
		},
		Runners: []view.Runner{{Name: "old", Machine: "win-1", SSH: "win-1"}, {Name: "win-2", Machine: "win-2", SSH: "win-2"}, {Name: "win-2-wsl", Machine: "win-2/wsl", SSH: "win-2"},
			{Name: "win-3", Machine: "win-3", SSH: "win-3"}, {Name: "linux-1", Machine: "linux-1", SSH: "linux-1"}, {Name: "linux-2", Machine: "linux-2", SSH: "linux-2"},
			{Name: "win-4", Machine: "win-4", SSH: "win-4"}},
	}
	const asks = "it was asked for a seat"
	for _, c := range []struct{ args, code, says string }{
		{"--runner win-2 --drive d", "2", "--drive goes with --there"},
		{"--runner win-2 --disk 5g", "2", "--disk goes with --there"},
		{"--there --runner win-2 --drive D:", "2", `"D:" is no drive. Write its name as dmc machines shows it`},
		{"--there --runner win-2 --drive=", "2", "is no drive"},
		{"--there --runner win-2 --disk 50", "2", "write the space as 50g for GiB"},
		{"--there --runner win-2 --disk 0g", "2", "above zero"},
		{"--there --runner win-2 --disk 99999999g", "2", "no drive has so much"},

		{"--there --runner win-2 --drive d", "3", asks},
		{"--there --runner win-2 --drive ssd", "3", asks},
		{"--there --runner win-2 --drive tape", "3", asks}, // it is away, and can come back
		{"--there --runner win-2 --drive hdd --disk 390g", "3", asks},
		{"--there --runner win-2 --drive ssd --disk 2000g", "3", asks}, // the size of the one that is away is not known
		{"--there --runner win-2-wsl --drive d", "3", asks},
		{"--there --runner win-3 --drive x", "3", asks},     // it is away: nobody knows what it will have
		{"--there --runner linux-2 --drive hdd", "3", asks}, // nobody knows its kind

		{"--there --runner win-2 --drive x", "3", "win-2 has no drive x for jobs. It has: d NVMe, e HDD, tape SSD"},
		{"--there --runner win-2-wsl --drive x", "3", "win-2 has no drive x for jobs"},
		{"--there --runner win-2 --drive hdd --disk 391g", "3", "win-2 can never have so much free: e has 400 GiB, and 10 have to stay free"},
		{"--there --runner linux-1 --disk 900g", "3", "d has 900 GiB, e has 400 GiB, and 10 have to stay free"},
		{"--there --runner linux-2 --disk 101g", "3", "linux-2 can never have so much free: home has 100 GiB\n"},
		{"--there --runner linux-2 --drive d", "3", "linux-2 has no drive d for jobs. It has: home kind not known"},
		{"--there --runner win-4", "3", "dmc: win-4 can never have room for a job: d has 900 GiB, e has 400 GiB, and 1000 have to stay free"},
		{"--there --runner win-4 --drive hdd", "3", "dmc: win-4 can never have room for a job on hdd: e has 400 GiB, and"},
		{"--there --runner old --drive d", "3", "needs dmc-agent on win-1"},
	} {
		outside(t)
		l := with(t, func(kind string, _ []byte) (wire.Answer, error) {
			if kind != wire.KindRead {
				return wire.Answer{Code: 3, Reason: asks}, nil
			}
			return pack(a), nil
		})
		out, errs, code := main(append([]string{"run"}, strings.Fields(good+c.args+" -- x")...)...)
		if code != 125 || !strings.Contains(out, "started=no") || !strings.Contains(out+" ", "code="+c.code) || !strings.Contains(errs, c.says) {
			t.Errorf("%s: code %d, %q, %q", c.args, code, out, errs)
		}
		seat := false
		for _, q := range l.asked {
			seat = seat || !strings.HasPrefix(q, wire.KindRead+" ")
		}
		if seat != (c.says == asks) {
			t.Errorf("%s: asked %q", c.args, l.asked)
		}
	}
}
