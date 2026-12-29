package conf

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestTheMarksOfUntestedMachines(t *testing.T) {
	path := write(t, small)
	if names, err := Untested(path); names != nil || err != nil {
		t.Errorf("without the folder: %q, %v", names, err)
	}
	dir := filepath.Join(filepath.Dir(path), folder)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Beside the marks stand the files of the machines, and what dmc agent add needs for itself.
	for name, text := range map[string]string{MarkName("win-2"): "{}", MarkName("linux-2"): "no JSON", MarkName("a.b"): "", "win-3.toml": "[node]", "win-4.add": "{}",
		"." + MarkName("win-5") + ".new": "{}", ".add": "{}", ".lock": "", ".last-id": "m5"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if names, err := Untested(path); err != nil || !slices.Equal(names, []string{"a.b", "linux-2", "win-2"}) {
		t.Errorf("%q, %v", names, err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if names, err := Untested(path); names != nil || err == nil {
		t.Errorf("a folder that cannot be read: %q, %v", names, err)
	}
}
