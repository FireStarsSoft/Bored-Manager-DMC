package conf

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadSpeed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.toml")
	if v, err := LoadSpeed(path); v != nil || err != nil {
		t.Errorf("no file: %v, %v", v, err)
	}
	ten, zero := int64(10), int64(0)
	for text, want := range map[string]*int64{
		"":                            nil,
		"machine = \"win-2\"\n":       nil,
		"speed_gb_per_day = 10\n":     &ten,
		"speed_gb_per_day = 0\nx=1\n": &zero, // what else is wrong there is not for this
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if v, err := LoadSpeed(path); err != nil || (v == nil) != (want == nil) || v != nil && *v != *want {
			t.Errorf("%q: %v, %v", text, v, err)
		}
	}
	for _, text := range []string{"speed_gb_per_day = -1\n", "speed_gb_per_day = \"10\"\n", "speed_gb_per_day =\n"} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if v, err := LoadSpeed(path); err == nil {
			t.Errorf("%q: %v", text, v)
		}
	}
}
