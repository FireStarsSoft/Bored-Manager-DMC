package site

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// systemd gives up on a service that has failed too often, and would refuse this start too.
func TestARestartForgetsWhatHasFailed(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte("#!/bin/sh\necho \"$@\" >> "+log+"\n[ \"$2\" != reset-failed ]\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	err := unit{}.Restart(context.Background())
	b, _ := os.ReadFile(log)
	if want := "--user reset-failed dmc-controller.service\n--user restart dmc-controller.service\n"; err != nil || strings.TrimSpace(string(b)) != strings.TrimSpace(want) {
		t.Errorf("%v, systemctl was told\n%s", err, b)
	}
}
