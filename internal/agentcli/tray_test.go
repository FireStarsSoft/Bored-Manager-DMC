package agentcli

import (
	"os"
	"path/filepath"
	"testing"
	"time"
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
