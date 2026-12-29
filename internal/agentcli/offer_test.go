package agentcli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/setup"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// installedHere is a system that only knows that dmc-agent was installed on it, and does nothing.
func installedHere(t *testing.T) setup.System {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	who, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		unit := filepath.Join(home, ".config", "systemd", "user", "dmc-agent.service") // alone has given this user another home
		if err := errors.Join(os.MkdirAll(filepath.Dir(unit), 0o700), os.WriteFile(unit, []byte("[Service]\nExecStart=/srv/bin/dmc-agent run\n"), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	return setup.System{Root: t.TempDir(), Refuse: func() string { return "" },
		Run: func(_ context.Context, name string, args ...string) (string, error) {
			if slices.Contains(args, "/query") {
				return "<Task><Principals><Principal><UserId>" + who.Uid + "</UserId></Principal></Principals><Actions><Exec><Command>conhost.exe</Command>" +
					"<Arguments>--headless \"C:\\data\\dmc-agent\\dmc-agent.exe\" run</Arguments></Exec></Actions></Task>", nil
			}
			t.Errorf("it runs %s %q", name, args)
			return "", errors.New("not here")
		},
		Show: func(_ context.Context, name string, args ...string) error {
			t.Errorf("it shows %s %q", name, args)
			return errors.New("not here")
		},
		Get: func(_ context.Context, url string) (io.ReadCloser, error) {
			t.Errorf("it loads %s", url)
			return nil, errors.New("not here")
		}}
}

// The menu of the icon types this. A stand without a terminal is never taken for a yes, and a version is one.
func TestUpdateFromTheDoor(t *testing.T) {
	files := alone(t)
	joined(t, files)
	s := Usual()
	s.System = installedHere(t)
	a := func(args ...string) (stdout, stderr string, code int) {
		var out, errs bytes.Buffer
		code = Main(s, args, strings.NewReader(""), &out, &errs)
		return out.String(), errs.String(), code
	}
	sum := strings.Repeat("ab", 32)
	atWork(t, files, func(s *host.Status) {
		s.Version, s.Offer = host.Version, &host.Offer{Offer: wire.Offer{Version: "99.4.0", Size: 5, Sum: sum}}
	})
	yes := func() *conf.Agreed {
		u, err := conf.LoadUpdate(files.Update)
		if err != nil {
			t.Fatal(err)
		}
		return u.Agreed
	}
	if out, errs, code := a("update"); code != 0 || errs != "" || !strings.Contains(out, "The door has dmc-agent 99.4.0") || !strings.Contains(out, "update 99.4.0\n") || yes() != nil {
		t.Errorf("without a terminal: code %d, %s%s, %+v", code, out, errs, yes())
	}
	if out, _, code := a("update", "99.3.9"); code != codeWrong || !strings.Contains(out, "The door has dmc-agent 99.4.0, and not 99.3.9") || yes() != nil {
		t.Errorf("another version: code %d, %s, %+v", code, out, yes())
	}
	if _, errs, code := a("update", "99.4.0", "more"); code != codeWrong || errs == "" || yes() != nil {
		t.Errorf("too many words: code %d, %s", code, errs)
	}
	out, errs, code := a("update", "99.4.0")
	if got := yes(); code != 0 || errs != "" || got == nil || got.Version != "99.4.0" || got.SHA256 != sum || got.Load != 5 || !got.Begun.IsZero() || !strings.Contains(out, "The agent loads dmc-agent 99.4.0 from the door now.") {
		t.Errorf("code %d, %s%s, %+v", code, out, errs, got)
	}
}

// One that comes from the door is said once: what it waits for stands in the line of the update, and only why the load has failed in its own.
func TestAnUpdateFromTheDoorInStatus(t *testing.T) {
	files := alone(t)
	sum := strings.Repeat("ab", 32)
	for name, c := range map[string]struct {
		loads host.Loads
		waits string
		lines int
	}{
		"it is on its way":  {host.Loads{Version: "0.4.1"}, "its file has not come from the door yet", 1},
		"it was taken back": {host.Loads{Version: "0.4.1", Held: true, Why: "the controller does not offer it just now"}, "the controller does not offer it just now", 1},
		"a load has failed": {host.Loads{Version: "0.4.1", Why: "the line was cut"}, "its file has not come from the door yet", 2},
	} {
		atWork(t, files, func(s *host.Status) {
			s.Version, s.Offer, s.Loads = "0.4.0", &host.Offer{Offer: wire.Offer{Version: "0.4.1", Size: 5, Sum: sum}, Agreed: true}, &c.loads
			s.Update = &host.Renewing{Version: "0.4.1", Step: host.Waits, Why: c.waits, Until: time.Now().Add(time.Hour)}
		})
		out, errs, code := a("status")
		if code != 0 || errs != "" || strings.Count(out, "dmc-agent 0.4.1") != c.lines || !strings.Contains(out, " at most: "+c.waits+". To stop that: ") || !strings.Contains(out, c.loads.Why) {
			t.Errorf("%s: code %d, %s%s", name, code, out, errs)
		}
	}
}
