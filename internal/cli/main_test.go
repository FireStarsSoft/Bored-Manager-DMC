package cli

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMain keeps every test away from the client.toml of whoever runs it: with that one a test would talk to a real controller. A test that needs
// a configuration names its own.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "dmc-test-")
	if err != nil {
		panic(err)
	}
	os.Setenv("DMC_CONFIG", filepath.Join(dir, "none.toml"))
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
