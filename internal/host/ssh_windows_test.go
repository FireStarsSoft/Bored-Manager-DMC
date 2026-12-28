package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The task is not started: this computer may have a real one.
func TestTheTaskOfTheSSHServer(t *testing.T) {
	c, err := startsTask(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(os.Getenv("SystemRoot"), "System32", "schtasks.exe")
	if got := strings.Join(c.Args[1:], " "); !strings.EqualFold(c.Path, want) || got != "/run /tn dmc-ssh" {
		t.Errorf("%s %s", c.Path, got)
	}
}
