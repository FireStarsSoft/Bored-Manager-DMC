package conf

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAddAndRemoveADrive(t *testing.T) {
	a := &OwnAgent{}
	names := func() string {
		var all []string
		for _, d := range a.Drives {
			all = append(all, d.Name)
		}
		return strings.Join(all, " ")
	}
	for _, name := range []string{"d", "e", "f"} {
		if err := a.AddDrive(Drive{Name: name, Folder: whole(name)}); err != nil {
			t.Fatal(err)
		}
	}
	before := a.Drives
	for _, c := range []struct{ name, kind, want string }{{"e", "", "is the name of another drive already"}, {"ssd", "", "is a kind of drive"}, {"D", "", "is no name for a drive"}, {"x", "tape", "is not known"}} {
		if err := a.AddDrive(Drive{Name: c.name, Kind: c.kind, Folder: whole("x")}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %s: %v", c.name, c.kind, err)
		}
	}
	if a.RemoveDrive("x") || !a.RemoveDrive("e") || names() != "d f" || before[1].Name != "e" {
		t.Errorf("%s are left, and there were %+v", names(), before)
	}
	a.RemoveDrive("d")
	if a.RemoveDrive("f"); a.Drives != nil {
		t.Errorf("without any entry, a list is left: %#v", a.Drives)
	}
	for i := range MostDrives {
		if err := a.AddDrive(Drive{Name: fmt.Sprint("n", i), Folder: whole("x")}); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.AddDrive(Drive{Name: "more", Folder: whole("x")}); err == nil || len(a.Drives) != MostDrives {
		t.Errorf("one more than there can be: %v, %d", err, len(a.Drives))
	}
}

// Where a drive was mounted is written down, and read again by both readers.
func TestWhereADriveWasMounted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.toml")
	a := &OwnAgent{Drives: []Drive{{Name: "data", Folder: whole(filepath.Join("data", "jobs")), MountedAt: whole("data")}, {Name: "x", Folder: whole("x"), MountedAt: whole("x")}, {Name: "y", Folder: whole("y")}}}
	if err := a.Save(path); err != nil {
		t.Fatal(err)
	}
	for _, read := range []func(string) (*OwnAgent, error){LoadOwnAgent, WatchOwnAgent} {
		if got, err := read(path); err != nil || !reflect.DeepEqual(got.Drives, a.Drives) || got.Skipped != nil {
			t.Errorf("%+v, %v", got, err)
		}
	}
	for _, wrong := range []string{whole("other"), whole("dat"), "data", whole(filepath.Join("data", "jobs", "x"))} {
		a.Drives[0].MountedAt = wrong
		if err := a.Save(path); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadOwnAgent(path); err == nil || !strings.Contains(err.Error(), "drive: number 1: mounted_at: ") {
			t.Errorf("%s: %v", wrong, err)
		}
		if got, err := WatchOwnAgent(path); err != nil || len(got.Drives) != 2 || len(got.Skipped) != 1 {
			t.Errorf("%s, the agent at work: %+v, %v", wrong, got, err)
		}
	}
}

// Several commands may save at once, and an agent reads meanwhile.
func TestSaveAtTheSameTime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.toml")
	full := OwnAgent{}
	for i := range MostDrives {
		if err := full.AddDrive(Drive{Name: fmt.Sprint("n", i), Folder: whole(strings.Repeat("x", 200))}); err != nil {
			t.Fatal(err)
		}
	}
	first := full
	if err := first.Save(path); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var writers sync.WaitGroup
	for range 3 {
		writers.Go(func() {
			a := full
			for range 30 {
				if err := a.Save(path); err != nil {
					t.Error(err)
				}
			}
		})
	}
	over := make(chan struct{})
	go func() { writers.Wait(); close(over) }()
	for done := false; !done; {
		select {
		case <-over:
			done = true
		default:
		}
		if b, err := os.ReadFile(path); err != nil && runtime.GOOS == "windows" {
			time.Sleep(time.Millisecond) // it is replaced just now
		} else if err != nil || !bytes.Equal(b, want) {
			t.Errorf("a part of the file: %d bytes of %d, %v", len(b), len(want), err)
		}
	}
	if left, err := os.ReadDir(filepath.Dir(path)); err != nil || len(left) != 1 {
		t.Errorf("%v are left beside it, %v", left, err)
	}
	// One that cannot take its place leaves nothing either.
	path = filepath.Join(t.TempDir(), "agent.toml")
	if err := os.MkdirAll(filepath.Join(path, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := first.Save(path); err == nil || errors.Is(err, ErrWritten) {
		t.Errorf("in the place of a folder: %v", err)
	}
	if left, err := os.ReadDir(filepath.Dir(path)); err != nil || len(left) != 1 {
		t.Errorf("%v are left beside it, %v", left, err)
	}
}

func TestOneCommandChangesTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dmc-agent", "agent.toml")
	free, err := LockOwnAgent(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	usual := lockWait
	defer func() { lockWait = usual }()
	lockWait = 100 * time.Millisecond
	if _, err := LockOwnAgent(t.Context(), path); err == nil || !strings.Contains(err.Error(), "another command") {
		t.Errorf("a second one: %v", err)
	}
	if _, err := LoadOwnAgent(path); err != nil {
		t.Errorf("a look at it: %v", err)
	}
	lockWait = usual
	time.AfterFunc(100*time.Millisecond, free)
	again, err := LockOwnAgent(t.Context(), path)
	if err != nil {
		t.Fatalf("one that waits: %v", err)
	}
	again()
}

func TestTheWordForADrive(t *testing.T) {
	for word, right := range map[string]bool{"d": true, "ssd": true, "data-2": true, "": false, "D": false, "d:": false, "a drive": false, "../x": false} {
		if (WrongDriveWord(word) == "") != right {
			t.Errorf("%q: %s", word, WrongDriveWord(word))
		}
	}
	names := []string{"c", "tape"}
	for _, x := range []struct {
		word, name, kind string
		is               bool
	}{
		{"", "c", "", true}, {"c", "c", "hdd", true}, {"c", "tape", "hdd", false}, {"hdd", "c", "hdd", true}, {"hdd", "c", "", false},
		{"ssd", "c", "ssd", true}, {"ssd", "c", "nvme", true}, {"nvme", "c", "ssd", false}, {"nvme", "c", "nvme", true},
		{"tape", "c", "tape", false}, {"tape", "tape", "hdd", true}, // a name that became a kind later
	} {
		if MeansDrive(x.word, names)(x.name, x.kind) != x.is {
			t.Errorf("%+v", x)
		}
	}
}
