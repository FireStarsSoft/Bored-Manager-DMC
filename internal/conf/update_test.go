package conf

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func fileOf(version string) Program { return Program{version, strings.Repeat("a", 60) + version[:1]} }

func TestTheFileOfAnUpdate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "own", "update.json")
	if u, err := LoadUpdate(path); err != nil || !reflect.DeepEqual(u, Update{}) {
		t.Fatalf("no file: %+v, %v", u, err)
	}
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	want := Update{Agreed: &Agreed{Program: fileOf("0.4.1"), At: now}}
	if _, err := ChangeUpdate(t.Context(), path, func(u *Update) bool { *u = want; return true }); err != nil {
		t.Fatal(err)
	}
	if u, err := LoadUpdate(path); err != nil || !reflect.DeepEqual(u, want) {
		t.Errorf("%+v, %v", u, err)
	}
	b, _ := os.ReadFile(path)
	if want := `{"agreed":{"version":"0.4.1","sha256":"` + fileOf("0.4.1").SHA256 + `","at":"2026-12-29T10:00:00Z"}}` + "\n"; string(b) != want {
		t.Errorf("%s, want %s", b, want)
	}
	if _, err := ChangeUpdate(t.Context(), path, func(u *Update) bool { u.Agreed = nil; return false }); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(b) {
		t.Errorf("nothing was wanted, and it says %s", after)
	}

	// Nobody can tell what was agreed to, so nothing was; the next yes takes the place of that.
	if err := os.WriteFile(path, []byte(`{"agreed":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if u, err := LoadUpdate(path); err == nil || u.Agreed != nil || !strings.Contains(err.Error(), path) {
		t.Errorf("half a file: %+v, %v", u, err)
	}
	if u, err := ChangeUpdate(t.Context(), path, func(u *Update) bool { *u = want; return true }); err != nil || !reflect.DeepEqual(u, want) {
		t.Errorf("after half a file: %+v, %v", u, err)
	}
}

func TestHowLongAYesCounts(t *testing.T) {
	now := time.Now()
	for ago, over := range map[time.Duration]bool{0: false, 23 * time.Hour: false, 24 * time.Hour: true, 1000 * time.Hour: true, -30 * time.Second: false, -time.Hour: true} {
		if is := (Agreed{At: now.Add(-ago)}).Over(now); is != over {
			t.Errorf("said %s ago: over is %v", ago, is)
		}
	}
}

func TestHowAnUpdateEnds(t *testing.T) {
	now := time.Now()
	var u Update
	if u.End(now, "why", true); u.Last != nil || u.Broken != nil {
		t.Errorf("nobody had agreed: %+v", u)
	}
	end := func(version, why string, broken bool) {
		t.Helper()
		u.Agreed = &Agreed{Program: fileOf(version), At: now}
		if u.End(now, why, broken); u.Agreed != nil || u.Last == nil || u.Last.Program != fileOf(version) || u.Last.Done != (why == "") || u.Last.Why != why || u.Last.Broken != broken {
			t.Errorf("%s: %+v", version, u)
		}
	}
	broken := func(want ...string) {
		t.Helper()
		var is []string
		for _, b := range u.Broken {
			is = append(is, b.Version)
		}
		if !reflect.DeepEqual(is, want) {
			t.Errorf("broken are %q, want %q", is, want)
		}
	}
	end("0.4.1", "it does not run", true)
	end("0.5.0", "it does not run", true)
	broken("0.4.1", "0.5.0")
	end("0.4.1", "somebody has said cancel", false) // that says nothing about it
	broken("0.4.1", "0.5.0")
	end("0.4.1", "it does not run", true)
	broken("0.5.0", "0.4.1")
	end("0.4.1", "", false)
	broken("0.5.0")
	for range 3 * mostBroken {
		end("0.4.1", "it does not run", true)
		end("0.6.0", "", false)
		u.Broken = append(u.Broken, fileOf("0.7.0"))
	}
	if end("0.4.1", "it does not run", true); len(u.Broken) != mostBroken || u.Broken[mostBroken-1].Version != "0.4.1" {
		t.Errorf("%d are remembered", len(u.Broken))
	}
}

// The command, the agent and an update write into it, and none of them may lose what another one has written.
func TestManyChangeTheFileOfAnUpdate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "update.json")
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			if _, err := ChangeUpdate(context.Background(), path, func(u *Update) bool { u.Broken = append(u.Broken, fileOf("0.4.1")); return true }); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	if u, err := LoadUpdate(path); err != nil || len(u.Broken) != 8 {
		t.Errorf("%d of 8, %v", len(u.Broken), err)
	}
}
