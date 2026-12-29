package agentcli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestUfw(t *testing.T) {
	old := ufwConf
	t.Cleanup(func() { ufwConf = old })
	ufwConf = filepath.Join(t.TempDir(), "ufw.conf")
	for text, on := range map[string]bool{"": false, "ENABLED=no\n": false, "# ENABLED=yes\nENABLED=no\n": false, "# x\nENABLED=yes\nLOGLEVEL=low\n": true, "ENABLED=\"Yes\"": true} {
		if err := os.WriteFile(ufwConf, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		w, after, moved := thisWall("/x", 7444), oldWall("/x", 7444, true), oldWall("/x", 7444, false)
		if got := strings.Join(w.types, "\n"); on != (got == "sudo ufw allow 7444/tcp comment 'dmc-agent direct'") || !on && !strings.Contains(w.says, "7444") {
			t.Errorf("%q: %+v", text, w)
		}
		if got := strings.Join(after.types, "\n"); on != (got == "sudo ufw delete allow 7444/tcp") {
			t.Errorf("%q: %+v", text, after)
		}
		if !slices.Equal(moved.types, after.types) || on && !strings.Contains(moved.next, "port 7444") {
			t.Errorf("%q, after another port was named: %+v", text, moved)
		}
	}
	os.Remove(ufwConf)
	if ufwIsOn() {
		t.Error("it is on without its file")
	}
}
