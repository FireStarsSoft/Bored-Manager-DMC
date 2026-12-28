package host

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/pin"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// Before a computer joins, it measures what its agent will measure: the drives of agent.toml, and without any the one with the home folder.
func TestTheDrivesOfAComputerThatJoins(t *testing.T) {
	home := t.TempDir()
	folder := func(name string) string { return filepath.Join(home, name) }
	if err := os.Mkdir(folder("d"), 0o700); err != nil {
		t.Fatal(err)
	}
	j := Joining{Files: filesIn(t.TempDir()), Home: home, Place: func() (func(), error) { return func() {}, nil }, Conf: &conf.OwnAgent{}}
	where := " GiB of disk free in " + home
	if runtime.GOOS == "windows" {
		where = " GiB of disk free on " + filepath.VolumeName(home)
	}
	d, e, f := conf.Drive{Name: "d", Folder: folder("d")}, conf.Drive{Name: "e", Folder: folder("e")}, conf.Drive{Name: "f", Folder: folder("d"), Kind: "hdd"}
	for _, c := range []struct {
		what   string
		drives []conf.Drive
		state  string
		says   []string
	}{
		{"no list", nil, StepOK, []string{where}},
		{"two, and one is gone", []conf.Drive{d, e, f}, StepOK, []string{" GiB of disk free on d, ", " GiB on f. The drive e is not there: the folder " + folder("e")}},
		{"all are gone", []conf.Drive{e}, StepFail, []string{"none of its drives for jobs is there: e. The drive e is not there: "}},
	} {
		j.Conf.Drives = c.drives
		s := j.computer(t.Context())[0]
		if s.State != c.state {
			t.Errorf("%s: %+v", c.what, s)
		}
		if got := s.Short(); strings.Contains(got, "disk") || s.State == StepOK && !strings.Contains(got, " GiB free ") {
			t.Errorf("%s, on the page: %s", c.what, got)
		}
		for _, text := range c.says {
			if !strings.Contains(s.Text, text) {
				t.Errorf("%s: %s\nwant %s", c.what, s.Text, text)
			}
		}
	}
}

// What another command writes while somebody answers the questions of connect stays: only the way to the door is new.
// joining is one with a door that takes every code and counts them.
func joining(t *testing.T) (j Joining, door pin.Fingerprint, used *atomic.Int32) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	k, err := pin.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	used = new(atomic.Int32)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			if conn, _, err := k.Accept(context.Background(), c, nil, true); err == nil {
				bufio.NewReader(conn).ReadString('\n')
				used.Add(1)
				json.NewEncoder(conn).Encode(wire.DoorAnswer{OK: true, Machine: "win-2"})
			}
			c.Close()
		}
	}()
	code, err := pin.NewJoin(l.Addr().String(), k.Fingerprint())
	if err != nil {
		t.Fatal(err)
	}
	own, err := pin.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	j = Joining{Files: filesIn(t.TempDir()), Home: t.TempDir(), Times: DefaultTimes(), Code: code, Key: own, Conf: &conf.OwnAgent{}}
	return j, k.Fingerprint(), used
}

func TestConnectKeepsWhatIsNew(t *testing.T) {
	j, door, used := joining(t)
	free, err := conf.LockOwnAgent(t.Context(), j.Files.Config)
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { _, _, err := j.Connect(t.Context()); ended <- err }()
	time.Sleep(200 * time.Millisecond)
	if used.Load() != 0 {
		t.Error("the code is used up before anything can be written down")
	}
	want := &conf.OwnAgent{Distro: "Debian", Drives: []conf.Drive{{Name: "d", Folder: filepath.Join(j.Home, "d")}}}
	if err := want.Save(j.Files.Config); err != nil {
		t.Fatal(err)
	}
	free()
	if err := <-ended; !errors.Is(err, ErrNotYet) { // no agent runs here
		t.Fatal(err)
	}
	want.Machine, want.Address, want.Joined = "win-2", j.Code.Address, j.Code.Secret.Hash()
	want.Door, want.Doors = []pin.Fingerprint{door}, []string{door.String()}
	if got, err := conf.LoadOwnAgent(j.Files.Config); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, %v\nwant %+v", got, err, want)
	}
}

// Whoever has to type something reads what works here: the path, where the name alone is not found.
func TestWhatToTypeAfterConnect(t *testing.T) {
	for typed, want := range map[string]string{"": "dmc-agent", `D:\apps\dmc-agent.exe`: `D:\apps\dmc-agent.exe`} {
		j, _, _ := joining(t)
		j.Typed = typed
		if _, _, err := j.Connect(t.Context()); err == nil || !strings.HasSuffix(err.Error(), " Start it: "+want+" run") {
			t.Errorf("no agent runs: %v", err)
		}
		b, err := json.Marshal(Status{Format: StatusFormat, At: time.Now(), State: New})
		if err == nil {
			err = os.MkdirAll(filepath.Dir(j.Files.Status), 0o700)
		}
		if err == nil {
			err = os.WriteFile(j.Files.Status, b, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithTimeout(t.Context(), 2*time.Second)
		if _, _, err := j.Connect(ctx); err == nil || !strings.HasSuffix(err.Error(), ": see "+want+" status") {
			t.Errorf("it does not report: %v", err)
		}
		stop()
	}
}

// The page says less of the code than the command.
func TestTheCodeInShort(t *testing.T) {
	j, _, _ := joining(t)
	j.Place = func() (func(), error) { return func() {}, nil }
	steps, _ := j.Check(t.Context())
	for _, s := range steps {
		if s.Name == "Invite code" && (s.Text != s.Short()+"; checking does not use it up" || !strings.HasPrefix(s.Short(), "for win-2, ") || !strings.HasSuffix(s.Short(), " left")) {
			t.Errorf("%q, in short %q", s.Text, s.Short())
		} else if s.Name == "Port" && s.Short() != s.Text {
			t.Errorf("%q, in short %q", s.Text, s.Short())
		}
	}
	if len(steps) != 7 {
		t.Errorf("%+v", steps)
	}
}

func TestConnectNeedsAFileItCanChange(t *testing.T) {
	j, _, used := joining(t)
	if err := os.WriteFile(j.Files.Config, []byte("later = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := j.Connect(t.Context()); err == nil || !strings.Contains(err.Error(), "the code is still good") || used.Load() != 0 {
		t.Errorf("%v, and %d codes used up", err, used.Load())
	}
	os.Remove(j.Files.Config)
	free, err := conf.LockOwnAgent(t.Context(), j.Files.Config)
	if err != nil {
		t.Fatal(err)
	}
	defer free()
	ctx, stop := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer stop()
	began := time.Now()
	if _, _, err := j.Connect(ctx); err == nil || time.Since(began) > 5*time.Second || used.Load() != 0 {
		t.Errorf("%v after %v, and %d codes used up", err, time.Since(began), used.Load())
	}
}
