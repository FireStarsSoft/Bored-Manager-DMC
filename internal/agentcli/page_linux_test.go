package agentcli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Another program stands here for the one that knows the browser of the desktop.
func TestBrowse(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if err := browse("http://127.0.0.1:1/x"); err == nil || !strings.Contains(err.Error(), "xdg-open is not here") {
		t.Errorf("without the program: %v", err)
	}
	for text, want := range map[string]string{"printf %s \"$1\" > " + filepath.Join(dir, "saw"): "", "exit 3": "has found none"} {
		if err := os.WriteFile(filepath.Join(dir, "xdg-open"), []byte("#!/bin/sh\n"+text+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		err := browse("http://127.0.0.1:1/x")
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "127.0.0.1")) {
			t.Errorf("%s: %v", text, err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "saw")); err != nil || string(b) != "http://127.0.0.1:1/x" {
		t.Errorf("%q, %v", b, err)
	}
}
