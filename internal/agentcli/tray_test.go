package agentcli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/setup"
)

// The question before Quit speaks of the times that stand in agent.toml, also when they were changed since the icon is there.
func TestTheIconKnowsTheTimesOfAJob(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOCALAPPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	files, _, err := places()
	if err != nil {
		t.Fatal(err)
	}
	o, err := (&program{Setup: Usual()}).iconOptions()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(files.Config), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		file         string
		suspend, end time.Duration
	}{
		{"", 30 * time.Minute, 24 * time.Hour},
		{"job_suspend_after = \"5m\"\njob_end_after = \"never\"\n", 5 * time.Minute, -1},
	} {
		if err := os.WriteFile(files.Config, []byte(c.file), 0o600); err != nil {
			t.Fatal(err)
		}
		if suspend, end, err := o.JobTimes(); err != nil || suspend != c.suspend || end != c.end {
			t.Errorf("%q: %v, %v, %v", c.file, suspend, end, err)
		}
	}
	if err := os.WriteFile(files.Config, []byte("job_end_after = \"0\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := o.JobTimes(); err == nil {
		t.Error("a wrong time is taken")
	}
}

// The menu, the page, connect and install say the same words for the program that is installed.
func TestOneNameForTheInstalledProgram(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"LocalAppData", "HOME", "USERPROFILE", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR"} {
		t.Setenv(name, dir)
	}
	_, home, err := places()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"installed", "of Anna O'Neil"} {
		p := &program{Setup: Usual()}
		p.Self = []string{filepath.Join(dir, name, "dmc-agent")}
		icon, err := p.iconOptions()
		if err != nil {
			t.Fatal(err)
		}
		want := setup.Typed(p.Self[0])
		if got := p.typed(); got != want || icon.Typed != want || !strings.Contains(want, filepath.Join(dir, name[:4])) {
			t.Errorf("install says %q, connect %q, the menu %q", want, got, icon.Typed)
		}
		if got := thisSystem(home, p.Self[0]).command("add", "x"); got != want+" drive add x" {
			t.Errorf("install says %q, and of the drives %q", want, got)
		}
	}
}
