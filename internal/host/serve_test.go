package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/agent"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/far"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/read"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

func filesIn(dir string) Files {
	return Files{Config: filepath.Join(dir, "agent.toml"), Key: filepath.Join(dir, "own", "key"), Status: filepath.Join(dir, "run", "status.json"), Pause: filepath.Join(dir, "pause.json")}
}

func TestStatusFile(t *testing.T) {
	path := filesIn(t.TempDir()).Status
	if _, _, err := ReadStatus(path); !errors.Is(err, ErrNotRunning) {
		t.Errorf("no file: %v", err)
	}
	disk, docker, began := int64(5<<30), false, time.Date(2026, 12, 28, 3, 2, 15, 0, time.UTC)
	s := Status{Format: StatusFormat, At: time.Now().Round(0), Version: "9.9.9", Machine: "win-2", Address: "192.0.2.10:7443", State: Up, Since: time.Now().Round(0), Ping: 2000,
		Total: &view.Level{CPU: 8000, Mem: 32 << 30}, Used: &view.Level{}, Disk: &disk, Drives: []Drive{{Drive: view.Drive{Name: "d", Kind: "ssd", Size: 9 << 30, Free: &disk}, Folder: "/d/jobs"}, {Drive: view.Drive{Name: "e", Gone: true}, Folder: "/e/jobs", Why: "no /e/jobs"}}, Docker: &docker, Jobs: []Job{{ID: "j1", Project: "demo", Machine: "win-2/wsl", Name: "build", Started: began}, {ID: "j2"}, {ID: "j3", Project: "maps", Machine: "win-2", Cut: began, Suspended: began, Ends: began}, {ID: "j4", Cut: began, Suspends: began}}, Here: []wire.Here{{Machine: "win-2", ID: "m5", Closed: "paused", Until: began}, {Machine: "win-2/wsl", ID: "m6"}}, Carried: 2, Offer: &Offer{Offer: wire.Offer{Version: "9.9.10", Size: 5, Sum: "ab"}, Agreed: true}, Loads: &Loads{Version: "9.9.10", Why: "no answer"}, Skipped: []string{"drive"}, Wrong: "x"}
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
	for _, key := range []string{`"ping_us":2000`, `"disk_free_bytes":5368709120`, `"docker":false`,
		`"drives":[{"name":"d","kind":"ssd","size_bytes":9663676416,"free_bytes":5368709120,"folder":"/d/jobs"},{"name":"e","gone":true,"folder":"/e/jobs","why":"no /e/jobs"}]`, `"wrong_file":"x"`, `"carried":2`, `"jobs":[{"id":"j1","project":"demo","machine":"win-2/wsl","name":"build","started":"2026-12-28T03:02:15Z"},{"id":"j2","project":"","machine":""},`,
		`{"id":"j3","project":"maps","machine":"win-2","cut":"2026-12-28T03:02:15Z","suspended":"2026-12-28T03:02:15Z","ends":"2026-12-28T03:02:15Z"},{"id":"j4","project":"","machine":"","cut":"2026-12-28T03:02:15Z","suspends":"2026-12-28T03:02:15Z"}]`,
		`"here":[{"machine":"win-2","id":"m5","closed":"paused","until":"2026-12-28T03:02:15Z"},{"machine":"win-2/wsl","id":"m6"}]`,
		`"offer":{"version":"9.9.10","size":5,"sha256":"ab","agreed":true}`, `"loads":{"version":"9.9.10","why":"no answer"}`} {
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
	s.Format, s.At = StatusFormat+1, time.Now().Add(-time.Minute)
	if err := s.write(path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadStatus(path); !errors.Is(err, ErrNotRunning) {
		t.Errorf("an old one of another format: %v", err)
	}
	s.At = time.Now()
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
		Times: Times{Look: 10 * time.Millisecond, Write: 50 * time.Millisecond, Rest: time.Second, SSH: time.Minute, Door: far.Times{Dial: time.Second, Ping: time.Second, Silent: 3 * time.Second, Stuck: time.Second}}}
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

// What the controller says of a job here comes into the status whole.
func TestTheJobsInTheStatus(t *testing.T) {
	began := time.Date(2026, 12, 28, 3, 2, 15, 0, time.UTC)
	l := &line{shown: agent.Shown{Seats: []wire.Watch{{ID: "j1", Project: "demo", Machine: "win-2/wsl", Name: "build", Started: began}, {ID: "j2", Project: "shop", Machine: "win-2"}}}}
	var n Status
	l.into(&n)
	if want := []Job{{ID: "j1", Project: "demo", Machine: "win-2/wsl", Name: "build", Started: began}, {ID: "j2", Project: "shop", Machine: "win-2"}}; !reflect.DeepEqual(n.Jobs, want) {
		t.Errorf("%+v, want %+v", n.Jobs, want)
	}
}

// looks gives the part of an agent that looks at its file, without what goes on around it.
func looks(t *testing.T) (s *server, said func() []string) {
	t.Helper()
	var mu sync.Mutex // several parts of an agent speak
	var lines []string
	said = func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(lines)
	}
	s = &server{conf: &conf.OwnAgent{}, state: New, poke: make(chan struct{}, 1), o: Serving{
		Files: filesIn(t.TempDir()), Home: t.TempDir(), Place: func() (func(), error) { return func() {}, nil }, Times: DefaultTimes(),
		Say: func(text string) {
			mu.Lock()
			defer mu.Unlock()
			lines = append(lines, text)
		},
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
	if len(said()) != 1 || strings.Contains(said()[0], "goes on as before") || !strings.HasSuffix(said()[0], ". Until that is right, the agent cannot connect") {
		t.Errorf("%q", said())
	}
}

// On Windows nobody can read a file at the moment in which another one takes its place.
func TestTheStatusIsWrittenJustNow(t *testing.T) {
	j := Joining{Files: filesIn(t.TempDir()), Home: t.TempDir(), Conf: &conf.OwnAgent{}}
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
	if d := first.reads().Drives; len(d) != 1 || d[0].Folder != s.o.Home {
		t.Errorf("without an entry: %+v", d)
	}
	c.Drives = []conf.Drive{{Name: "d", Folder: t.TempDir()}, {Name: "e", Folder: t.TempDir()}}
	s.sees(t, c)
	if d := first.reads().Drives; s.line != first || len(d) != 2 || d[1].Name != "e" {
		t.Errorf("other drives: the same line: %v, it reads %+v", s.line == first, d)
	}
	s.state = Up // as the last look at the line has found it, and meanwhile it is not
	c.Joined = k.Fingerprint().String()
	s.sees(t, c)
	if s.line == first || s.line.reads().Distro != "Debian" {
		t.Errorf("after a new code: the same line: %v, it reads %+v", s.line == first, s.line.reads())
	}
}

// An agent without a controller measures its drives too. A drive that goes or comes is told at once, and why it is gone stays here.
func TestTheDrivesInTheStatus(t *testing.T) {
	s, said := looks(t)
	home := s.o.Home
	mkdir := func(name string) string {
		t.Helper()
		if err := os.Mkdir(filepath.Join(home, name), 0o700); err != nil {
			t.Fatal(err)
		}
		return filepath.Join(home, name)
	}
	c := conf.OwnAgent{Drives: []conf.Drive{{Name: "d", Folder: mkdir("d"), Kind: "nvme"}, {Name: "e", Folder: filepath.Join(home, "e")}}}
	s.sees(t, c)
	drives := func(want string) {
		t.Helper()
		s.wrote = time.Time{} // the time has come
		s.tell(t.Context())
		got, _, err := ReadStatus(s.o.Files.Status)
		if err != nil {
			t.Fatal(err)
		}
		text := ""
		for _, d := range got.Drives {
			if text += d.Name; d.Gone {
				text += " gone"
			}
			if d.Gone != strings.Contains(d.Why, d.Folder) || d.Gone != (strings.HasSuffix(d.Why, "make the folder again") || strings.Contains(d.Why, "Mount its drive")) {
				t.Errorf("why it is gone: %+v", d)
			}
			if d.Gone != (d.Free == nil) || d.Gone != (d.Size == 0) || d.Folder != filepath.Join(home, d.Name) {
				t.Errorf("%+v", d)
			}
			text += "; "
		}
		if text != want {
			t.Errorf("%s, want %s", text, want)
		}
	}
	drives("d; e gone; ")
	mkdir("e")
	drives("d; e; ")
	drives("d; e; ")
	os.Remove(filepath.Join(home, "d"))
	os.Remove(filepath.Join(home, "e"))
	drives("d gone; e gone; ")
	mkdir("d")
	drives("d; e gone; ")
	c.Drives = c.Drives[:1]
	s.sees(t, c)
	drives("d; ")
	want := []string{"the drive e is not there: ", "the drive e is there again", "the drive d is not there: ", "the drive e is not there: ", "the drive d is there again"}
	if len(said()) != len(want) {
		t.Fatalf("%q", said())
	}
	for i, text := range said() {
		if !strings.HasPrefix(text, want[i]) || strings.HasSuffix(want[i], ": ") && !strings.Contains(text, home) {
			t.Errorf("%q, want %q", text, want[i])
		}
	}

	// Every reader knows where a drive was seen by the one before, that of the status as well as that of a line.
	folder := c.Drives[0].Folder
	s.mounts.Saw("d", folder, folder)
	drives("d gone; ")
	if text := said()[len(said())-1]; !strings.HasPrefix(text, "the drive d is not there: nothing is mounted at "+folder) {
		t.Error(text)
	}
	k, err := pin.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	c.Machine, c.Address, c.Door = "win-2", "127.0.0.1:1", []pin.Fingerprint{k.Fingerprint()}
	s.sees(t, c)
	r, err := s.line.opener()(wire.Watched{Name: "win-2", Kind: runtime.GOOS})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.Read(t.Context(), false); err == nil || !strings.Contains(err.Error(), "none of its drives for jobs is there: d") {
		t.Errorf("a line has forgotten it: %v", err)
	}

	// While the agent works, its rounds say it: only a change is news.
	l := &line{poke: make(chan struct{}, 1)}
	news := func(what string, want bool, list ...read.Seen) {
		t.Helper()
		l.saw(list)
		select {
		case <-l.poke:
			if !want {
				t.Errorf("%s is news", what)
			}
		default:
			if want {
				t.Errorf("%s is no news", what)
			}
		}
	}
	d := read.Seen{Drive: read.Drive{Name: "d"}, Size: 9, Free: 5}
	news("the first round", true, d)
	d.Free = 4
	news("another number", false, d)
	news("one more", true, d, read.Seen{Drive: read.Drive{Name: "e"}, Size: 1})
	news("one that is gone", true, d, read.Seen{Drive: read.Drive{Name: "e"}, Gone: "no"})
	a, b := Status{Drives: stored([]read.Seen{d})}, Status{Drives: stored([]read.Seen{d})}
	b.Drives[0].Size++
	if !sameNews(a, b) || a.Drives[0].Size != 9 || a.Drives[0].Free == nil {
		t.Errorf("%+v", a)
	}
	b.Drives[0].Gone = true
	if sameNews(a, b) {
		t.Error("a drive that is gone is no news")
	}
}

// The words of the file are those of the public form.
func TestTheKindsOfADrive(t *testing.T) {
	for _, kind := range []string{view.DriveNVMe, view.DriveSSD, view.DriveHDD} {
		if key, why := conf.WrongDrive("d", kind); key != "" || view.DriveKind(kind) == view.DriveKind("") {
			t.Errorf("%s: %s, %s", kind, why, view.DriveKind(kind))
		}
		if key, _ := conf.WrongDrive(kind, ""); key != "name" {
			t.Errorf("%s can be the name of a drive", kind)
		}
	}
}
