package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/far"
	"github.com/FireStarsSoft/DevMachinesController/internal/pin"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

func filesIn(dir string) Files {
	return Files{Config: filepath.Join(dir, "agent.toml"), Key: filepath.Join(dir, "own", "key"), Status: filepath.Join(dir, "run", "status.json")}
}

func TestStatusFile(t *testing.T) {
	path := filesIn(t.TempDir()).Status
	if _, _, err := ReadStatus(path); !errors.Is(err, ErrNotRunning) {
		t.Errorf("no file: %v", err)
	}
	disk, docker := int64(5<<30), false
	s := Status{Format: StatusFormat, At: time.Now().Round(0), Version: "9.9.9", Machine: "win-2", Address: "192.0.2.10:7443", State: Up, Since: time.Now().Round(0), Ping: 2000,
		Total: &view.Level{CPU: 8000, Mem: 32 << 30}, Used: &view.Level{}, Disk: &disk, Docker: &docker, Jobs: []Job{{"j1", "demo", "win-2/wsl"}}, Skipped: []string{"drive"}, Wrong: "x"}
	if err := s.write(path); err != nil {
		t.Fatal(err)
	}
	got, b, err := ReadStatus(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []*time.Time{&got.At, &got.Since, &s.At, &s.Since} {
		*at = at.UTC()
	}
	if !reflect.DeepEqual(*got, s) {
		t.Errorf("%+v, want %+v", *got, s)
	}
	for _, key := range []string{`"ping_us":2000`, `"disk_free_bytes":5368709120`, `"docker":false`, `"wrong_file":"x"`, `"jobs":[{"id":"j1","project":"demo","machine":"win-2/wsl"}]`} {
		if !strings.Contains(string(b), key) {
			t.Errorf("no %s in %s", key, b)
		}
	}
	// The agent has ended without a word, as with a power cut.
	for _, age := range []time.Duration{time.Minute, -time.Minute} {
		s.At = time.Now().Add(-age)
		if err := s.write(path); err != nil {
			t.Fatal(err)
		}
		if _, _, err := ReadStatus(path); !errors.Is(err, ErrNotRunning) {
			t.Errorf("%s old: %v", age, err)
		}
	}
	s.Format, s.At = StatusFormat+1, time.Now()
	if err := s.write(path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadStatus(path); err == nil || !strings.Contains(err.Error(), "another version") {
		t.Errorf("another format: %v", err)
	}
}

// An agent that has not joined must not keep the one of another user from working, so it does not even ask for the place.
func TestThePlaceIsForAnAgentThatHasJoined(t *testing.T) {
	files := filesIn(t.TempDir())
	var claims, frees atomic.Int32
	var refuse atomic.Bool
	o := Serving{Files: files, Home: t.TempDir(), Say: func(text string) { t.Log(text) },
		Place: func() (func(), error) {
			claims.Add(1)
			if refuse.Load() {
				return nil, errors.New("another agent runs here")
			}
			return func() { frees.Add(1) }, nil
		},
		Times: Times{Look: 10 * time.Millisecond, Write: 50 * time.Millisecond, Rest: time.Second, Door: far.Times{Dial: time.Second, Ping: time.Second, Silent: 3 * time.Second, Stuck: time.Second}}}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	ended := make(chan error, 1)
	go func() { ended <- Serve(ctx, o) }()
	state := func(want string) {
		t.Helper()
		var s *Status
		var err error
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			if s, _, err = ReadStatus(files.Status); err == nil && s.State == want {
				return
			}
		}
		t.Fatalf("%+v, %v; want %s", s, err, want)
	}
	state(New)
	if n := claims.Load(); n != 0 {
		t.Errorf("it has claimed the place %d times", n)
	}
	k, err := pin.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	c := conf.OwnAgent{Machine: "win-2", Address: "127.0.0.1:1", Door: []pin.Fingerprint{k.Fingerprint()}}
	if err := c.Save(files.Config); err != nil {
		t.Fatal(err)
	}
	state(Lost)
	if claims.Load() != 1 || frees.Load() != 0 {
		t.Errorf("%d claims, %d given back", claims.Load(), frees.Load())
	}
	if err := os.Remove(files.Config); err != nil {
		t.Fatal(err)
	}
	state(New)
	if claims.Load() != 1 || frees.Load() != 1 {
		t.Errorf("after agent.toml is gone: %d claims, %d given back", claims.Load(), frees.Load())
	}
	refuse.Store(true)
	if err := c.Save(files.Config); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-ended:
		if !errors.Is(err, ErrPlace) || !strings.Contains(fmt.Sprint(err), "another agent runs here") {
			t.Errorf("without a place: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("it goes on without a place")
	}
	if _, err := os.Stat(files.Status); err == nil {
		t.Error("the status is still there")
	}
}

// looks gives the part of an agent that looks at its file, without what goes on around it.
func looks(t *testing.T) (s *server, said *[]string) {
	t.Helper()
	said = &[]string{}
	s = &server{conf: &conf.OwnAgent{}, state: New, poke: make(chan struct{}, 1), o: Serving{
		Files: filesIn(t.TempDir()), Home: t.TempDir(), Place: func() (func(), error) { return func() {}, nil }, Times: DefaultTimes(),
		Say: func(text string) { *said = append(*said, text) },
	}}
	t.Cleanup(s.end)
	return s, said
}

func (s *server) sees(t *testing.T, c conf.OwnAgent) {
	t.Helper()
	if err := c.Save(s.o.Files.Config); err != nil {
		t.Fatal(err)
	}
	if err := s.look(); err != nil {
		t.Fatal(err)
	}
}

func TestAFileThatIsWrongFromTheStart(t *testing.T) {
	s, said := looks(t)
	if err := os.MkdirAll(filepath.Dir(s.o.Files.Config), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.o.Files.Config, []byte("machine = "), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.look(); err != nil {
		t.Fatal(err)
	}
	if len(*said) != 1 || strings.Contains((*said)[0], "goes on as before") || !strings.HasSuffix((*said)[0], ". Until that is right, the agent cannot connect") {
		t.Errorf("%q", *said)
	}
}

// On Windows nobody can read a file at the moment in which another one takes its place.
func TestTheStatusIsWrittenJustNow(t *testing.T) {
	j := Joining{Files: filesIn(t.TempDir()), Home: t.TempDir()}
	path := j.Files.Status
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	j.Place = func() (func(), error) {
		s := Status{Format: StatusFormat, At: time.Now(), State: Lost}
		if err := s.write(path); err != nil {
			t.Error(err)
		}
		return nil, errors.New("another agent runs here")
	}
	if s := j.computer(t.Context())[0]; s.State != StepOK {
		t.Errorf("our own agent: %+v", s)
	}
	os.Remove(path)
	j.Place = func() (func(), error) { return nil, errors.New("another agent runs here") }
	if s := j.computer(t.Context())[0]; s.State != StepFail || s.Text != "another agent runs here" {
		t.Errorf("the agent of another user: %+v", s)
	}
}

// What changes in agent.toml, and what becomes of the connections. Nobody is at the door, so none of them is up.
func TestWhatAChangeOfTheFileDoes(t *testing.T) {
	s, _ := looks(t)
	k, err := pin.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	c := conf.OwnAgent{Machine: "win-2", Address: "127.0.0.1:1", Door: []pin.Fingerprint{k.Fingerprint()}}
	s.sees(t, c)
	first := s.line
	if first == nil || first.reads().Distro != "docker-desktop" {
		t.Fatalf("%+v", first)
	}
	c.Distro = "Debian"
	s.sees(t, c)
	if s.line != first || first.reads().Distro != "Debian" {
		t.Errorf("another distribution: the same line: %v, it reads %+v", s.line == first, s.line.reads())
	}
	s.state = Up // as the last look at the line has found it, and meanwhile it is not
	c.Joined = k.Fingerprint().String()
	s.sees(t, c)
	if s.line == first || s.line.reads().Distro != "Debian" {
		t.Errorf("after a new code: the same line: %v, it reads %+v", s.line == first, s.line.reads())
	}
}
