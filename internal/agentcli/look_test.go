package agentcli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// a runs a command with nothing on its stdin.
func a(args ...string) (stdout, stderr string, code int) {
	var out, errs bytes.Buffer
	code = Main(Usual(), args, strings.NewReader(""), &out, &errs)
	return out.String(), errs.String(), code
}

func TestStatus(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"LocalAppData", "HOME", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR"} {
		t.Setenv(name, dir)
	}
	files, err := host.UserFiles()
	if err != nil || !strings.HasPrefix(files.Status, dir) {
		t.Fatal(files, err)
	}
	if err := os.MkdirAll(filepath.Dir(files.Status), 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	up := host.Status{Format: host.StatusFormat, At: now, Machine: "win-2", Address: "192.0.2.10:7443", State: host.Up, Since: now, Ping: 2300, Jobs: []host.Job{}}
	with := func(change func(*host.Status)) host.Status { s := up; change(&s); return s }
	clock := view.Clock(now, now, time.Local)
	here := (&program{Setup: Usual()}).typed()
	for name, c := range map[string]struct {
		status host.Status
		want   string
	}{
		"up":    {up, "win-2 is connected to 192.0.2.10:7443, 2 ms. No job runs here. It is only measured.\n"},
		"quick": {with(func(s *host.Status) { s.Ping = 300 }), "win-2 is connected to 192.0.2.10:7443, less than 1 ms. No job runs here. It is only measured.\n"},
		"jobs": {with(func(s *host.Status) { s.Jobs = []host.Job{{ID: "j1", Project: "demo"}, {ID: "j2", Project: "shop"}} }),
			"win-2 is connected to 192.0.2.10:7443, 2 ms. Jobs here: j1 of demo, j2 of shop. It is only measured.\n"},
		"jobs without their caller": {with(func(s *host.Status) {
			s.Jobs = []host.Job{{ID: "j1", Project: "demo", Cut: now, Suspends: now}, {ID: "j2", Project: "shop", Cut: now, Suspended: now, Ends: now}, {ID: "j3", Project: "maps", Suspended: now}}
		}), "win-2 is connected to 192.0.2.10:7443, 2 ms. Jobs here: j1 of demo (cut off at " + clock + ", suspends " + clock + "), j2 of shop (suspended since " + clock + ", ends " + clock +
			", nobody is connected to it), j3 of maps (suspended since " + clock + ", nobody is connected to it). It is only measured.\n"},
		"connections": {with(func(s *host.Status) { s.Carried = 2 }),
			"win-2 is connected to 192.0.2.10:7443, 2 ms. No job runs here. It is only measured.\nSSH connections through this agent: 2. They end when it does.\n"},
		"a report that was not used": {with(func(s *host.Status) { s.Why = "too old" }),
			"win-2 is connected to 192.0.2.10:7443, 2 ms. No job runs here. It is only measured.\nThe controller did not use the last report: too old\n"},
		"a speed": {with(func(s *host.Status) {
			s.Speed = &view.Speed{From: "win-2", Bits: 299e6, Back: 390e6, At: now.Add(-2*time.Hour - time.Minute)}
		}),
			"win-2 is connected to 192.0.2.10:7443, 2 ms. No job runs here. It is only measured.\nTo the controller 300 Mbit/s, back 390, measured 2 h ago.\n"},
		"a speed, and then a try that failed": {with(func(s *host.Status) {
			s.Speed = &view.Speed{From: "win-2", Bits: 299e6, Back: 390e6, At: now.Add(-5*time.Hour - time.Minute), Why: "the line stood still\x1b[2J."}
		}),
			"win-2 is connected to 192.0.2.10:7443, 2 ms. No job runs here. It is only measured.\nTo the controller 300 Mbit/s, back 390, measured 5 h ago. The last try failed: the line stood still.\n"},
		"a speed that is not known": {with(func(s *host.Status) { s.Speed = &view.Speed{From: "win-2", Why: "the door is too old"} }),
			"win-2 is connected to 192.0.2.10:7443, 2 ms. No job runs here. It is only measured.\nThe speed to the controller is not known: the door is too old.\n"},
		"a speed of the day before": {with(func(s *host.Status) {
			s.Speed = &view.Speed{From: "win-2", Bits: 299e6, Back: 390e6, At: now.Add(-25 * time.Hour)}
		}),
			"win-2 is connected to 192.0.2.10:7443, 2 ms. No job runs here. It is only measured.\nThe speed to the controller is not known: not measured for 24 hours.\n"},
		"untested": {with(func(s *host.Status) {
			s.Here = []wire.Here{{Machine: "win-2", Closed: "untested"}, {Machine: "win-2/wsl", Closed: "untested"}}
		}),
			"win-2 is connected to 192.0.2.10:7443, 2 ms. No job runs here. It is only measured.\nNo new job comes yet: win-2 is not tested. On the computer from which you manage your machines this tests it and opens it: dmc agent add win-2\n"},
		"a newer version": {with(func(s *host.Status) { s.Version, s.Offer = "0.3.1", &host.Offer{Offer: wire.Offer{Version: "0.4.0"}} }),
			"win-2 is connected to 192.0.2.10:7443, 2 ms. No job runs here. It is only measured.\nThe door has dmc-agent 0.4.0, and this is 0.3.1. To put it in its place when no job runs here: " + here + " update\n"},
		"a newer version that did not work": {with(func(s *host.Status) { s.Offer = &host.Offer{Offer: wire.Offer{Version: "0.4.0"}, Broken: true} }),
			"win-2 is connected to 192.0.2.10:7443, 2 ms. No job runs here. It is only measured.\nThe door has dmc-agent 0.4.0, which did not work here before. To try it once more: " + here + " update 0.4.0\n"},
		"a newer version on its way": {with(func(s *host.Status) {
			s.Offer, s.Loads = &host.Offer{Offer: wire.Offer{Version: "0.4.0"}, Agreed: true}, &host.Loads{Version: "0.4.0"}
		}), "win-2 is connected to 192.0.2.10:7443, 2 ms. No job runs here. It is only measured.\ndmc-agent 0.4.0 is on its way from the door.\n"},
		"a newer version that does not come": {with(func(s *host.Status) {
			s.Offer, s.Loads = &host.Offer{Offer: wire.Offer{Version: "0.4.0"}, Agreed: true}, &host.Loads{Version: "0.4.0", Why: "the line was cut", Next: &now}
		}), "win-2 is connected to 192.0.2.10:7443, 2 ms. No job runs here. It is only measured.\ndmc-agent 0.4.0 has not come from the door yet: the line was cut. The next try is at " + host.Until(now, now) + ".\n"},
		"a newer version that is not offered now": {with(func(s *host.Status) {
			s.Version, s.Loads = "0.3.1", &host.Loads{Version: "0.4.0", Why: "the controller does not offer it just now", Held: true}
		}), "win-2 is connected to 192.0.2.10:7443, 2 ms. No job runs here. It is only measured.\ndmc-agent 0.4.0 does not take the place of 0.3.1: the controller does not offer it just now.\n"},
		"drives": {with(func(s *host.Status) {
			free := int64(590 << 30)
			s.Drives = []host.Drive{{Drive: view.Drive{Name: "d", Kind: "nvme", Size: 930 << 30, Free: &free}, Folder: "/d/jobs"}, {Drive: view.Drive{Name: "e", Gone: true}, Folder: "/e/jobs", Why: "nothing is mounted at /e. Mount its drive"},
				{Drive: view.Drive{Name: "f", Gone: true}, Folder: "/f/jobs"}}
		}), "win-2 is connected to 192.0.2.10:7443, 2 ms. No job runs here. It is only measured.\nDrives for jobs, the preferred ones first:\n" +
			"  d                NVMe             590 of 930 GiB free\n  e                kind not known   not there: nothing is mounted at /e. Mount its drive\n" +
			"  f                kind not known   not there: /f/jobs\n"},
		"lost": {with(func(s *host.Status) { s.State, s.Since, s.Why = host.Lost, now.Add(-3*time.Minute), "nobody answers." }),
			"win-2 is not connected to 192.0.2.10:7443, for 3 min now: nobody answers. The agent goes on trying.\n"},
		"lost, with jobs": {with(func(s *host.Status) {
			s.State, s.Since, s.Why = host.Lost, now.Add(-3*time.Minute), "nobody answers."
			s.Jobs = []host.Job{{ID: "j1", Project: "demo"}, {ID: "j2", Project: "shop", Cut: now, Suspended: now, Ends: now}}
		}), "win-2 is not connected to 192.0.2.10:7443, for 3 min now: nobody answers. The agent goes on trying. Jobs here: j1 of demo, j2 of shop (suspended since " + clock + ", ends " + clock +
			", nobody is connected to it).\n"},
		"new": {host.Status{Format: host.StatusFormat, At: now, State: host.New}, "This computer is not connected to a controller, and sends nothing. To connect it: dmc-agent connect\n"},
		"a file that was wrong from the start": {host.Status{Format: host.StatusFormat, At: now, State: host.New, Wrong: files.Config + ": line 3"},
			"This computer cannot connect, because its file is wrong. Correct it: " + files.Config + ": line 3\n"},
		"a file that is not all used": {with(func(s *host.Status) { s.Skipped, s.Wrong = []string{"drive", "hold"}, "line 3" }),
			"win-2 is connected to 192.0.2.10:7443, 2 ms. No job runs here. It is only measured.\nNot used in " + files.Config + ": drive; hold\nThe file is wrong, and the one before counts: line 3\n"},
	} {
		b, err := json.Marshal(c.status)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(files.Status, b, 0o600); err != nil {
			t.Fatal(err)
		}
		if out, errs, code := a("status"); out != c.want || errs != "" || code != 0 {
			t.Errorf("%s: code %d, %s%s\nwant %s", name, code, out, errs, c.want)
		}
		if out, _, code := a("status", "--json"); code != 0 || !json.Valid([]byte(out)) {
			t.Errorf("%s: code %d, %s", name, code, out)
		}
	}
}

func TestHelp(t *testing.T) {
	out, errs, code := a("help")
	if code != 0 || errs != "" || strings.Contains(out, work+" ") {
		t.Errorf("code %d, %s%s", code, out, errs)
	}
	for _, c := range commands {
		if !strings.Contains(out, "\n  "+c.name) {
			t.Errorf("help does not name %s", c.name)
		}
		if one, _, code := a(c.name, "--help"); code != 0 || !strings.HasPrefix(one, "Usage: dmc-agent "+c.name) {
			t.Errorf("%s --help: code %d, %s", c.name, code, one)
		}
	}
	// A code in the words of a program is a secret that others can see. It is not said again.
	if out, errs, code := a("check", "dmc-join-1.secret"); code != 2 || strings.Contains(out+errs, "secret") || !strings.Contains(errs, "dmc-agent connect") {
		t.Errorf("a code for check: code %d, %s%s", code, out, errs)
	}
	if out, errs, code := a("dmc-join-1.secret"); code != 2 || strings.Contains(out+errs, "secret") || !strings.Contains(errs, "dmc-agent connect") {
		t.Errorf("a code for a command: code %d, %s%s", code, out, errs)
	}
}
