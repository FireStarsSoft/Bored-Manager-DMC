package agentcli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/host"
)

// Root with the HOME of the user, as after sudo -E: the agent of that user could not read what root writes. To end such a pause works.
func TestPauseAsRootWithTheHomeOfAnother(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("this is not root")
	}
	for _, name := range []string{"agent.toml", "its folder", "status.json"} {
		files := alone(t)
		joined(t, files)
		path := map[string]string{"agent.toml": files.Config, "its folder": filepath.Dir(files.Config), "status.json": files.Status}[name]
		if name == "status.json" { // its agent is at work
			atWork(t, files, func(*host.Status) {})
		}
		if err := os.Chown(path, 1000, 1000); err != nil {
			t.Fatal(err)
		}
		if out, errs, code := a("pause", "1h"); code != 2 || out != "" || !strings.Contains(errs, "without sudo. Nothing was changed") {
			t.Errorf("%s: code %d, %s%s", name, code, out, errs)
		}
		if _, err := os.Stat(files.Pause); err == nil {
			t.Errorf("%s: the file was written", name)
		}
		if err := conf.PauseFor(time.Hour, time.Now()).Save(files.Pause); err != nil {
			t.Fatal(err)
		}
		if out, errs, code := a("resume"); code != 0 || !strings.HasPrefix(out, "The pause is over.") {
			t.Errorf("%s: resume: code %d, %s%s", name, code, out, errs)
		}
	}
}
