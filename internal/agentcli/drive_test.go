package agentcli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/hold"
	"github.com/FireStarsSoft/DevMachinesController/internal/host"
	"github.com/FireStarsSoft/DevMachinesController/internal/read"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// computer is one that only a test has. Its folders are names, and nothing of them is on a disk; only agent.toml and the status are.
type computer struct {
	system  driveSystem
	files   host.Files
	mounts  []read.Place
	folders []string          // that are there, beside the mount points
	others  map[string]string // whose folder it is, when it is not that of this user
	made    []string
	links   map[string]string      // where a path leads
	works   map[string][]hold.Held // by the folder for jobs
	blind   bool                   // nobody can see who works
	talks   bool
	typed   string
	asked   func() // runs while the question is open; nil: nothing happens meanwhile
	unclear bool   // what was typed before cannot be thrown away
}

// Read is what is typed at the question.
func (c *computer) Read(b []byte) (int, error) {
	if c.asked != nil {
		c.asked()
		c.asked = nil
	}
	if c.typed == "" {
		return 0, io.EOF
	}
	n := copy(b, c.typed)
	c.typed = c.typed[n:]
	return n, nil
}

// newComputer has the drives of a test. What is built in and what is not says builtIn.
func newComputer(t *testing.T, home, program string, builtIn int, mounts ...read.Place) *computer {
	t.Helper()
	dir := t.TempDir()
	c := &computer{mounts: mounts, folders: []string{home}, others: map[string]string{}, files: host.Files{Config: filepath.Join(dir, "agent.toml"), Status: filepath.Join(dir, "status.json")}}
	place := func(folder string) (best read.Place) {
		for _, m := range c.mounts {
			if within(m.At, folder) && len(m.At) > len(best.At) {
				best = m
			}
		}
		return best
	}
	there := func(folder string) bool {
		same := func(at string) bool { return sameFolder(at, folder) }
		return place(folder).At != "" && (slices.ContainsFunc(c.folders, same) || slices.ContainsFunc(c.mounts, func(m read.Place) bool { return same(m.At) }))
	}
	c.system = driveSystem{home: home, program: program, user: "anna",
		places: func() []read.Place { return c.mounts[:min(builtIn, len(c.mounts))] },
		placeOf: func(folder string) (read.Place, error) {
			for from, to := range c.links {
				if rel, err := filepath.Rel(from, folder); !onWindows && err == nil && filepath.IsLocal(rel) { // Linux says where a link leads, Windows does not
					folder = filepath.Join(to, rel)
				}
			}
			if p := place(folder); p.Far || p.At != "" && there(folder) {
				return p, nil
			}
			return read.Place{}, &fs.PathError{Op: "open", Path: folder, Err: fs.ErrNotExist}
		},
		real: func(path string) string {
			if to := c.links[path]; to != "" {
				return to
			}
			return resolved(path)
		},
		look: func(list []read.Drive) (seen []read.Seen) {
			for _, d := range list {
				s := read.Seen{Drive: d}
				if p := place(d.Folder); !there(d.Folder) || d.MountedAt != "" && !sameFolder(p.At, d.MountedAt) {
					s.Gone = "nothing is there"
				} else if s.Size, s.Free = p.Size, p.Free; s.Kind == "" {
					s.Kind = p.Kind
				}
				seen = append(seen, s)
			}
			return seen
		},
		check: func(folder string) error {
			if who := c.others[folder]; who != "" && there(folder) {
				return fmt.Errorf("%s belongs to %s, and not to anna", folder, who)
			}
			if parent := filepath.Dir(folder); !there(folder) && c.others[parent] != "" {
				return &refusal{text: "anna cannot make a folder in " + parent, commands: []string{"sudo install -d -o anna -m 700 " + quoteWord(folder)}}
			}
			return nil
		},
		make: func(folder string) (bool, error) {
			if there(folder) {
				return false, nil
			}
			if c.others[folder] == "broken" {
				return false, errors.New("anna cannot make the folder " + folder + ": the disk is broken")
			}
			c.folders, c.made = append(c.folders, folder), append(c.made, folder)
			return true, nil
		},
		held: func(folder string) ([]hold.Held, error) {
			if c.blind {
				return nil, errors.New("it is locked")
			}
			return c.works[folder], nil
		},
	}
	return c
}

// types runs the command as one line of words that have no spaces, and gives what is on the screen.
func (c *computer) types(line ...string) (screen string, code int) {
	var out strings.Builder
	p := &program{Setup: Setup{Forget: func(io.Reader) bool { return !c.unclear }}, in: c, out: &out, errs: &out}
	d := &driveCommand{program: p, driveSystem: c.system, files: c.files, talks: func() bool { return c.talks }}
	code = d.run(line)
	return out.String(), code
}

// want types a line and compares the screen, and what is in the list after it: name and folder of each drive.
func (c *computer) want(t *testing.T, line string, code int, screen, list string) {
	t.Helper()
	got, n := c.types(strings.Fields(line)...)
	if got != screen || n != code {
		t.Errorf("drive %s: code %d\n%swant code %d\n%s", line, n, got, code, screen)
	}
	if got := c.list(t); got != list {
		t.Errorf("drive %s: the list is\n%s\nwant\n%s", line, got, list)
	}
}

func (c *computer) list(t *testing.T) string {
	t.Helper()
	own, err := conf.LoadOwnAgent(c.files.Config)
	if err != nil {
		t.Fatal(err)
	}
	var all []string
	for _, d := range own.Drives {
		all = append(all, strings.TrimSpace(d.Name+" "+d.Folder+" "+d.Kind))
	}
	return strings.Join(all, "; ")
}

func gib(n int64) int64 { return n << 30 }

// two returns a computer with two drives in its list, a and b. The words for them are those of its mount points.
func two(t *testing.T) (c *computer, a, b string) {
	t.Helper()
	root := map[bool]string{true: `C:\`, false: "/"}[onWindows]
	at := func(name string) string { return filepath.Join(root, name) }
	c = newComputer(t, filepath.Join(root, "home", "anna"), "", 3, read.Place{At: root, ID: "system", Kind: "nvme", Size: gib(475), Free: gib(96)},
		read.Place{At: at("a"), ID: "a", Kind: "ssd", Size: gib(100), Free: gib(50)}, read.Place{At: at("b"), ID: "b", Kind: "hdd", Size: gib(200), Free: gib(70)})
	if out, code := c.types("add", at("a"), at("b")); code != 0 {
		t.Fatal(out)
	}
	return c, at("a"), at("b")
}

func TestADriveWithAJob(t *testing.T) {
	work := func(job, step string) hold.Held {
		return hold.Held{Name: hold.Name{Project: "demo", Job: job, Step: step}, Machine: "win-2"}
	}
	at := time.Now()
	cut := func(h hold.Held) hold.Held { h.Cut, h.Suspends = at, at; return h }
	still := func(h hold.Held) hold.Held { h.Cut, h.Suspended, h.Ends = at, at, at; return h }
	stays := func(h hold.Held) hold.Held { h.Cut = at; return h }
	never := func(h hold.Held) hold.Held { h.Cut, h.Suspended = at, at; return h }
	clock := view.Clock(at, at, time.Local)
	onA := func(list ...hold.Held) func(*computer, string, string) {
		return func(c *computer, a, _ string) { c.works = map[string][]hold.Held{a: list} }
	}
	const question = "\nTake a out of the list? A job that works there goes on, and its files stay. [y/N] "
	for _, x := range []struct {
		what  string
		is    func(c *computer, a, b string)
		talks bool
		typed string
		code  int
		stays bool
		says  string
	}{
		{"no job", onA(), false, "", 0, false, "a is out of the list. The files of jobs stay in "},
		{"a job on another drive", func(c *computer, _, b string) { c.works = map[string][]hold.Held{b: {work("j1", "")}} }, false, "", 0, false, "a is out of the list."},
		{"yes", onA(work("j1", ""), work("j1", "s1"), work("j2", "")), true, "y\n", 0, false, "At work on a: j1 of demo, j2 of demo." + question + "a is out"},
		{"Enter", onA(work("j1", "")), true, "\n", 1, true, "Nothing was changed."},
		{"another word", onA(work("j1", "")), true, "a\n", 1, true, "Nothing was changed."},
		{"the end of what is typed", onA(work("j1", "")), true, "", 1, true, "Nothing was changed."},
		{"no terminal", onA(work("j1", "")), false, "y\n", 1, true, "At work on a: j1 of demo. Without a terminal nobody can be asked. Nothing was changed"},
		{"without their callers", onA(cut(work("j1", "")), still(work("j2", "")), work("j3", "s1"), still(work("j3", "s2")), still(work("j4", "s1")), still(work("j4", "s2"))), true, "\n", 1, true, "At work on a: j1 of demo (cut off at " + clock +
			", suspends " + clock + "), j2 of demo (suspended since " + clock + ", ends " + clock + ", nobody is connected to it), j3 of demo, j4 of demo (suspended since " + clock + ", ends " + clock + ", nobody is connected to it)." + question},
		{"one of them runs on", onA(still(work("j1", "s1")), cut(work("j1", "s2")), still(work("j2", "s1")), stays(work("j2", "s2")), still(work("j3", "s1")), never(work("j3", "s2"))), true, "\n", 1, true, "At work on a: j1 of demo (cut off at " + clock +
			", suspends " + clock + "), j2 of demo (cut off at " + clock + ", runs on), j3 of demo (suspended since " + clock + ", nobody is connected to it)." + question},
		{"nobody can look", func(c *computer, _, _ string) { c.blind = true }, true, "\n", 1, true, "Nobody can tell whether a job works on a: it is locked." + question},
		{"it is away", func(c *computer, a, _ string) { c.away(t, a, "j1", ""); c.away(t, a, "j2", `,"end":{"what":"ended"}`) }, true, "\n", 1, true,
			"a is not there, and nobody can tell whether these jobs have ended on it: j1 of demo." + question},
		{"it is away, and nobody was there", func(c *computer, a, b string) { c.away(t, a, "j2", `,"end":{"what":"ended"}`); c.away(t, b, "j1", "") }, false, "", 0, false, "a is out of the list."},
	} {
		c, a, b := two(t)
		x.is(c, filepath.Join(a, conf.JobsFolder), filepath.Join(b, conf.JobsFolder))
		c.talks, c.typed = x.talks, x.typed
		before, err := os.ReadFile(c.files.Config)
		if err != nil {
			t.Fatal(err)
		}
		out, code := c.types("remove", "a")
		after, err := os.ReadFile(c.files.Config)
		if err != nil || code != x.code || !strings.Contains(out, x.says) || (string(before) == string(after)) != x.stays {
			t.Errorf("%s: code %d, %v\n%s\nthe list: %s", x.what, code, err, out, c.list(t))
		}
	}
}

// away takes the drive with a folder out, after a job was sent to it. more is what else is known of the job.
func (c *computer) away(t *testing.T, folder, job, more string) {
	t.Helper()
	c.folders = slices.DeleteFunc(c.folders, func(f string) bool { return sameFolder(f, folder) })
	dir := filepath.Join(filepath.Dir(c.files.Config), "jobs", "demo-"+job)
	text := fmt.Sprintf(`{"hold":1,"project":"demo","job":%q,"key":"k","drive":{"name":"x","folder":%q}%s}`, job, folder, more)
	if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, "where.json"), []byte(text), 0o600)); err != nil {
		t.Fatal(err)
	}
}

// Who typed ahead had not seen the question.
func TestAYesThatMayBeOlderThanTheQuestionOfDrive(t *testing.T) {
	c, a, _ := two(t)
	c.works = map[string][]hold.Held{filepath.Join(a, conf.JobsFolder): {{Name: hold.Name{Project: "demo", Job: "j1"}, Machine: "win-2"}}}
	before := c.list(t)
	c.talks, c.typed, c.unclear = true, "y\n", true
	if out, code := c.types("remove", "a"); code != codeNo || !strings.Contains(out, "nothing here counts as a yes.\nNothing was changed.\n") || c.list(t) != before {
		t.Errorf("code %d, %s\nthe list: %s", code, out, c.list(t))
	}
}

// What stands in agent.toml beside the drives stays.
func TestTheRestOfTheFileStays(t *testing.T) {
	c, a, _ := two(t)
	own, err := conf.LoadOwnAgent(c.files.Config)
	if err != nil {
		t.Fatal(err)
	}
	port := int64(7422)
	own.SSHPort, own.Distro = &port, "Debian"
	if err := own.Save(c.files.Config); err != nil {
		t.Fatal(err)
	}
	if out, code := c.types("remove", "a"); code != 0 {
		t.Fatal(out)
	}
	if out, code := c.types("add", a, "--kind", "HDD"); code != 0 {
		t.Fatal(out)
	}
	got, err := conf.LoadOwnAgent(c.files.Config)
	if err != nil {
		t.Fatal(err)
	}
	if own.Drives[0].Kind = "hdd"; own.Drives[0].MountedAt != a {
		t.Errorf("where it was mounted: %+v", own.Drives[0])
	}
	slices.Reverse(own.Drives)
	if !reflect.DeepEqual(got, own) {
		t.Errorf("%+v, want %+v", got, own)
	}
	if err := os.WriteFile(c.files.Config, []byte("later = 1"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, line := range [][]string{{"add", a}, {"remove", "a"}, {}} {
		if out, code := c.types(line...); code != 2 || !strings.Contains(out, "later: unknown key") {
			t.Errorf("%q with a key of another version: code %d, %s", line, code, out)
		}
	}
	if b, err := os.ReadFile(c.files.Config); err != nil || string(b) != "later = 1" {
		t.Errorf("%s, %v", b, err)
	}
}

// Nothing is left of a command that ends half way. Here the folders are real ones.
func TestNothingIsLeftOfAFailure(t *testing.T) {
	dir := resolved(t.TempDir())
	at := func(name string) string { return filepath.Join(dir, name) }
	for _, name := range []string{"home", "a", "b"} {
		if err := os.Mkdir(at(name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	c := newComputer(t, at("home"), "", 3, read.Place{At: at("home"), ID: "home"}, read.Place{At: at("a"), ID: "a"}, read.Place{At: at("b"), ID: "b"})
	fake := c.system.make
	c.system.make = func(folder string) (bool, error) {
		if made, err := fake(folder); err != nil {
			return made, err
		}
		return makeFolder(folder)
	}
	left := func(what, says string) {
		t.Helper()
		if out, code := c.types("add", at("a"), at("b")); code != 2 || !strings.Contains(out, says) || !strings.Contains(out, "Nothing was changed") {
			t.Errorf("%s: code %d, %s", what, code, out)
		}
		c.folders = c.folders[:1]
		for _, name := range []string{"a", "b"} {
			if all, err := os.ReadDir(at(name)); err != nil || len(all) != 0 {
				t.Errorf("%s: %v is left in %s, %v", what, all, name, err)
			}
		}
		if _, err := conf.LoadOwnAgent(c.files.Config); err != nil {
			t.Error(err)
		} else if got := c.list(t); got != "" {
			t.Errorf("%s: the list is %s", what, got)
		}
	}
	look := c.system.look
	c.system.look = func(list []read.Drive) []read.Seen {
		seen := look(list)
		if seen[len(seen)-1].Name == "b" {
			seen[len(seen)-1].Gone = "nothing is mounted there"
		}
		return seen
	}
	left("the agent would not use it", "b cannot be used: nothing is mounted there")
	c.system.look = look
	config := c.files.Config
	c.files.Config = filepath.Join(at("home"), "file", "agent.toml")
	if err := os.WriteFile(at("home/file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, code := c.types("add", at("a")); code != 2 {
		t.Errorf("agent.toml cannot be written: code %d, %s", code, out)
	}
	if _, err := os.Stat(filepath.Join(at("a"), conf.JobsFolder)); err == nil {
		t.Error("agent.toml cannot be written, and the folder is left")
	}
	c.files.Config, c.folders = config, c.folders[:1]
	c.system.look = func(list []read.Drive) []read.Seen { // something else takes the place of agent.toml
		if err := os.MkdirAll(filepath.Join(config, "x"), 0o700); err != nil {
			t.Fatal(err)
		}
		return look(list)
	}
	if out, code := c.types("add", at("a")); code != 2 || !strings.Contains(out, "Nothing was changed") {
		t.Errorf("agent.toml cannot be replaced: code %d, %s", code, out)
	}
	if _, err := os.Stat(filepath.Join(at("a"), conf.JobsFolder)); err == nil {
		t.Error("agent.toml cannot be replaced, and the folder is left")
	}
	if err := os.RemoveAll(config); err != nil {
		t.Fatal(err)
	}
	c.system.look, c.folders = look, c.folders[:1]
	c.others[filepath.Join(at("b"), conf.JobsFolder)] = "broken"
	left("the second one cannot be made", "the disk is broken")
}

func TestWrongWords(t *testing.T) {
	c, a, b := two(t)
	many := []string{"add"}
	for i := range conf.MostDrives {
		at := filepath.Join(filepath.Dir(a), fmt.Sprint("n", i))
		c.mounts = append(c.mounts, read.Place{At: at, ID: at, Size: 1})
		many = append(many, at)
	}
	before := c.list(t)
	for _, x := range []struct {
		line []string
		want string
	}{
		{[]string{"ad", a}, `there is no "ad" here; did you mean add?`},
		{[]string{"add"}, "drive add: which drive? Such as: dmc-agent drive add "},
		{[]string{"remove"}, "drive remove: which drive? Such as: dmc-agent drive remove d"},
		{[]string{"add", a, b, "--name", "x"}, "--name and --kind are for one drive"},
		{[]string{"add", a, "--kind", "tape"}, `--kind: "tape" is not known. Write nvme, ssd or hdd, or leave it out. Nothing was changed`},
		{[]string{"add", a, "--size", "1"}, "flag provided but not defined"},
		{[]string{"add", "data"}, `"data" is no drive. Write `},
		{[]string{"add", a + "\x1b[2J"}, "characters that the path of a drive should not have"},
		{[]string{"add", a, "--name", "x"}, "is in the list already, as a. Nothing was changed. To change it, take it out and add it again:\n  dmc-agent drive remove a\n  dmc-agent drive add " + a + " --name x\n"},
		{[]string{"add", many[1], "--name", "ssd"}, `"ssd" is a kind of drive, so it cannot be the name of one. Nothing was changed. Give it a name of its own:`},
		{[]string{"add", many[1], "--name", "b"}, `"b" is the name of another drive already. Nothing was changed. Give it a name of its own:` + "\n  dmc-agent drive add " + many[1] + " --name <name>\n"},
		{[]string{"add", many[1], many[1]}, "is on a drive that was named already"},
		{many, "there are 16 drives already, and a computer cannot offer more. Nothing was changed\n"},
		{[]string{"remove", "x"}, "no drive in the list has the name x. In use: a, b. Nothing was changed"},
		{[]string{"remove", "a", "x"}, "no drive in the list has the name x"},
	} {
		if out, code := c.types(x.line...); code != 2 || !strings.Contains(out, x.want) || strings.Contains(out, "\x1b") {
			t.Errorf("%q: code %d, %s\nwant %s", x.line, code, out, x.want)
		}
	}
	if after := c.list(t); after != before || len(c.made) != 2 {
		t.Errorf("%s, want %s; made %q", after, before, c.made)
	}
	c.system.root = true
	if out, code := c.types("remove", "a"); code != 2 || !strings.Contains(out, "without sudo. Nothing was changed") || c.list(t) != before {
		t.Errorf("root: code %d, %s", code, out)
	}
}

// The real folders of this computer, all inside a temporary one.
func TestAFolderForJobs(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "a", conf.JobsFolder)
	if made, err := makeFolder(folder); err == nil || made {
		t.Errorf("more than the last folder is made: %v, %v", made, err)
	}
	folder = filepath.Join(dir, conf.JobsFolder)
	if err := checkFolder(folder); err != nil {
		t.Errorf("one that can be made: %v", err)
	}
	if _, err := os.Stat(folder); err == nil {
		t.Error("the check has made it")
	}
	for i := range 2 {
		if made, err := makeFolder(folder); err != nil || made != (i == 0) {
			t.Errorf("time %d: %v, %v", i, made, err)
		}
		if err := checkFolder(folder); err != nil {
			t.Error(err)
		}
	}
	if left, err := os.ReadDir(folder); err != nil || len(left) != 0 {
		t.Errorf("%v is left in it, %v", left, err)
	}
	if err := os.WriteFile(filepath.Join(folder, "x"), nil, 0o600); err != nil {
		t.Errorf("this user cannot write there: %v", err)
	}
	file := filepath.Join(folder, "x")
	if err := checkFolder(file); err == nil || !strings.Contains(err.Error(), "is no folder") {
		t.Errorf("a file: %v", err)
	}
	system := map[bool]string{true: os.Getenv("SystemRoot"), false: "/etc"}[onWindows]
	if err := checkFolder(system); !isRoot() && (err == nil || !strings.Contains(err.Error(), " belongs to ")) {
		t.Errorf("%s: %v", system, err)
	}
	open := filepath.Join(dir, "open")
	if err := os.Mkdir(open, 0o755); err != nil {
		t.Fatal(err)
	}
	openToAll(t, open)
	if err := checkFolder(open); err == nil || !strings.Contains(err.Error(), "others can open "+open) {
		t.Errorf("one that others can open: %v", err)
	}
	// What is above it does not open it, as with the root of a drive that everybody may read.
	inside := filepath.Join(open, conf.JobsFolder)
	if made, err := makeFolder(inside); err != nil || !made {
		t.Errorf("inside of that one: %v, %v", made, err)
	}
	if err := onlyMine(inside); err != nil {
		t.Error(err)
	}
}

// Through Main, and with this computer as it is: it is only looked at.
func TestDrivesOfThisComputer(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"LocalAppData", "HOME", "USERPROFILE", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR"} {
		t.Setenv(name, dir)
	}
	out, errs, code := a("drive")
	if code != 0 || errs != "" || !strings.HasPrefix(out, "In use, best first: ") || !strings.Contains(out, " GiB free") {
		t.Errorf("code %d, %s%s", code, out, errs)
	}
	t.Log(out)
	text := strings.Join(DriveSentence(&conf.OwnAgent{}, dir, "dmc-agent"), "\n")
	if !strings.HasPrefix(text, "Jobs use ") || !strings.Contains(text, " now (") {
		t.Error(text)
	}
	t.Log(text)
	if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
		t.Errorf("it has written %v, %v", left, err)
	}
	// The home folder is a temporary one, so a folder for jobs in it is no real one.
	if isRoot() {
		t.Skip("root has no agent")
	}
	if p, err := read.PlaceOf(dir); err != nil || p.Far || p.Memory {
		t.Skipf("temporary folders are on no disk here: %+v, %v", p, err)
	}
	word := map[bool]string{true: letter(dir), false: "/"}[onWindows]
	out, errs, code = a("drive", "add", word)
	if i, err := os.Stat(filepath.Join(dir, conf.JobsFolder)); code != 0 || err != nil || !i.IsDir() || !strings.HasPrefix(out, "Jobs use ") || strings.Contains(out, "no longer") {
		t.Errorf("code %d, %v, %s%s", code, err, out, errs)
	}
	t.Log(out)
	if out, errs, code = a("drive", "remove", word); code != 0 || !strings.Contains(out, "The list is empty") {
		t.Errorf("code %d, %s%s", code, out, errs)
	}
}

// change is what another command does to agent.toml. It has the lock for a while.
func (c *computer) change(t *testing.T, how func(own *conf.OwnAgent)) {
	t.Helper()
	free, err := conf.LockOwnAgent(t.Context(), c.files.Config)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		defer free()
		time.Sleep(200 * time.Millisecond)
		own, err := conf.LoadOwnAgent(c.files.Config)
		if err == nil {
			how(own)
			err = own.Save(c.files.Config)
		}
		if err != nil {
			t.Error(err)
		}
	}()
}

// Another command changes agent.toml after this one has read it.
func TestAnotherCommandMeanwhile(t *testing.T) {
	joins := func(own *conf.OwnAgent) { own.Distro = "Debian" }
	distro := func(c *computer) string {
		own, err := conf.LoadOwnAgent(c.files.Config)
		if err != nil {
			t.Fatal(err)
		}
		return own.Distro
	}
	add := func(c *computer, folder string, how func(own *conf.OwnAgent)) (string, int) {
		check := c.system.check
		c.system.check = func(folder string) error {
			c.change(t, how)
			return check(folder)
		}
		defer func() { c.system.check = check }()
		return c.types("add", folder)
	}
	c, a, _ := two(t)
	if out, code := c.types("remove", "a"); code != 0 {
		t.Fatal(out)
	}
	if out, code := add(c, a, joins); code != 0 || distro(c) != "Debian" || !strings.HasPrefix(c.list(t), "b ") || !strings.Contains(c.list(t), "; a ") {
		t.Errorf("add beside connect: code %d, %s, %q\n%s", code, c.list(t), distro(c), out)
	}
	if out, code := c.types("remove", "a"); code != 0 {
		t.Fatal(out)
	}
	c.folders, c.made = c.folders[:1], nil
	other := conf.Drive{Name: "x", Folder: filepath.Join(a, "x")}
	out, code := add(c, a, func(own *conf.OwnAgent) { own.AddDrive(other) })
	if code != 2 || !strings.Contains(out, "another command has changed the list of drives meanwhile. Nothing was changed.") || !strings.HasSuffix(c.list(t), "; x "+other.Folder) || c.made != nil {
		t.Errorf("add beside another add: code %d, %s, made %q\n%s", code, c.list(t), c.made, out)
	}

	c, a, b := two(t)
	at := func(folder string) string { return filepath.Join(folder, conf.JobsFolder) }
	works := []hold.Held{{Name: hold.Name{Project: "demo", Job: "j1"}}}
	c.works = map[string][]hold.Held{at(a): works, at(b): works}
	c.talks, c.typed = true, "y\n"
	c.asked = func() {
		c.change(t, func(own *conf.OwnAgent) {
			own.Distro = "Debian"
			own.AddDrive(other)
		})
	}
	if out, code := c.types("remove", "a"); code != 0 || distro(c) != "Debian" || c.list(t) != "b "+filepath.Join(b, conf.JobsFolder)+"; x "+other.Folder {
		t.Errorf("remove: code %d, %s, %q\n%s", code, c.list(t), distro(c), out)
	}
	c.typed, c.asked = "y\n", func() { c.change(t, func(own *conf.OwnAgent) { own.RemoveDrive("b") }) }
	if out, code := c.types("remove", "b"); code != 2 || !strings.Contains(out, "b has left the list meanwhile. Nothing was changed") {
		t.Errorf("remove beside the same one: code %d, %s", code, out)
	}
}

// The files of jobs are not touched, and without a list there is a folder in the home folder.
func TestWhatIsThereAfterRemove(t *testing.T) {
	dir := resolved(t.TempDir())
	at := func(name string) string { return filepath.Join(dir, name) }
	for _, name := range []string{"home", "a"} {
		if err := os.Mkdir(at(name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	c := newComputer(t, at("home"), "", 2, read.Place{At: at("home"), ID: "home"}, read.Place{At: at("a"), ID: "a"})
	fake := c.system.make
	c.system.make = func(folder string) (bool, error) {
		if made, err := fake(folder); err != nil {
			return made, err
		}
		return makeFolder(folder)
	}
	if out, code := c.types("add", at("a")); code != 0 {
		t.Fatal(out)
	}
	file := filepath.Join(at("a"), conf.JobsFolder, "demo", "result")
	if err := errors.Join(os.Mkdir(filepath.Dir(file), 0o700), os.WriteFile(file, []byte("x"), 0o600)); err != nil {
		t.Fatal(err)
	}
	c.made = nil
	if out, code := c.types("remove", "a"); code != 0 {
		t.Fatal(out)
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "x" {
		t.Errorf("the file of a job: %q, %v", b, err)
	}
	folder := filepath.Join(at("home"), conf.JobsFolder)
	if i, err := os.Stat(folder); err != nil || !i.IsDir() || !slices.Equal(c.made, []string{folder}) {
		t.Errorf("the folder in the home folder: %v, made %q", err, c.made)
	}
}

// A drive that is in the list and not there gets no job, so nothing says that it is in use.
func TestADriveOfTheListThatIsNotThere(t *testing.T) {
	c, a, b := two(t)
	if got, want := strings.Join(c.system.sentence(own(t, c)), "\n"), "Jobs use "+a+" (SSD, 50 of 100 GiB free), then "+b+" (HDD, 70 of 200 GiB free). To see all drives of this computer: dmc-agent drive"; got != want {
		t.Errorf("%s\nwant %s", got, want)
	}
	c.mounts = c.mounts[:2]
	if got, want := strings.Join(c.system.sentence(own(t, c)), "\n"), "Jobs use "+a+" (SSD, 50 of 100 GiB free), then "+b+" (not there). To see"; !strings.HasPrefix(got, want) {
		t.Errorf("%s\nwant %s", got, want)
	}
	if out, code := c.types("remove", "a"); code != 0 || !strings.Contains(out, "\nJobs use "+b+" (not there) from now on.\nNo job can start on this computer until "+b+" is back.\n") {
		t.Errorf("the only one that is there is removed: code %d, %s", code, out)
	}
	if out, code := c.types("add", a); code != 0 || !strings.HasPrefix(out, "Jobs use "+b+" (not there), then "+a+" (SSD) from now on.") || strings.Contains(out, "No job can start") {
		t.Errorf("one that is there is added: code %d, %s", code, out)
	}
}

func own(t *testing.T, c *computer) *conf.OwnAgent {
	t.Helper()
	own, err := conf.LoadOwnAgent(c.files.Config)
	if err != nil {
		t.Fatal(err)
	}
	return own
}

// One that sleeps can be silent for the look at the list, and awake when somebody has named it.
func TestOneFolderOnADriveThatWasSilent(t *testing.T) {
	c, a, b := two(t)
	look := c.system.look
	c.system.look = func(list []read.Drive) []read.Seen {
		seen := look(list)
		for i := range seen {
			if seen[i].Name == "b" {
				seen[i].Gone, seen[i].Size = "it does not answer", 0
			}
		}
		return seen
	}
	before := c.list(t)
	if out, code := c.types("add", filepath.Join(b, "work"), "--name", "b2"); code != 2 || !strings.Contains(out, "is on a drive that is in the list already, as b with the folder ") || c.list(t) != before {
		t.Errorf("code %d, %s\n%s", code, c.list(t), out)
	}
	for _, x := range []struct {
		what   string
		folder string
		at     string // where it was mounted
		home   bool
		place  string
		want   bool
	}{
		{"mounted there", filepath.Join(b, "x"), b, false, b, true},
		{"mounted at another place", filepath.Join(b, "x"), b, false, a, false},
		{"in the home folder", filepath.Join(c.system.home, "x"), "", true, filepath.Dir(filepath.Dir(c.system.home)), true},
		{"in the home folder, and another place", filepath.Join(c.system.home, "x"), "", true, a, false},
	} {
		p, err := c.system.placeOf(x.place)
		if err != nil {
			t.Fatal(err)
		}
		u := usedDrive{Seen: read.Seen{Drive: read.Drive{Folder: x.folder, MountedAt: x.at, Home: x.home}, Gone: "it does not answer"}}
		if got := c.system.on(u, p); got != x.want {
			t.Errorf("%s: %v", x.what, got)
		}
	}
}

// Only what is behind a link tells which drive it is.
func TestALinkToSomewhereElse(t *testing.T) {
	c, a, b := two(t)
	if out, code := c.types("remove", "b"); code != 0 {
		t.Fatal(out)
	}
	root := filepath.Dir(a)
	at := func(name string) string { return filepath.Join(root, name) }
	c.mounts = append(c.mounts, read.Place{At: at("share"), Far: true}, read.Place{At: at("ram"), ID: "ram", Memory: true})
	c.folders = append(c.folders, at("link"), filepath.Join(a, "bad\nname"), at("share"))
	before, made := c.list(t), len(c.made)
	for _, x := range []struct{ to, word, want string }{
		{at("share"), at("link"), "it is in the network"},
		{at("share"), filepath.Join(at("link"), "new"), "it is in the network"},
		{at("ram"), at("link"), "it is a part of the memory"},
		{filepath.Join(a, "bad\nname"), at("link"), "has characters that the path of a drive should not have"},
		{a, filepath.Join(at("link"), "new"), "is on a drive that is in the list already, as a"},
	} {
		c.links = map[string]string{at("link"): x.to}
		if out, code := c.types("add", x.word); code != 2 || !strings.Contains(out, x.want) || c.list(t) != before || len(c.made) != made {
			t.Errorf("%s to %q: code %d, %s\nthe list: %s", x.word, x.to, code, out, c.list(t))
		}
	}
	c.links = map[string]string{at("link"): b}
	if f, err := c.system.find(at("link")); err != nil || f.folder != filepath.Join(b, conf.JobsFolder) || f.place.ID != "b" {
		t.Errorf("another drive of this computer: %+v, %v", f, err)
	}
	// The folder for jobs is a place of its own.
	c.mounts = append(c.mounts, read.Place{At: filepath.Join(b, conf.JobsFolder), Far: true})
	if _, err := c.system.find(b); err == nil || !strings.Contains(err.Error(), "it is in the network") {
		t.Errorf("a share at the folder for jobs: %v", err)
	}
	c.mounts[len(c.mounts)-1] = read.Place{At: filepath.Join(b, conf.JobsFolder), ID: "other"}
	if f, err := c.system.find(b); err != nil || f.place.ID != "other" || c.system.nameOf(f) != conf.JobsFolder {
		t.Errorf("another disk at the folder for jobs: %+v, %v", f, err)
	}
}

func TestTheHelpOfDrive(t *testing.T) {
	out, _, code := a("drive", "--help")
	for _, want := range []string{"--name <name>", "--kind nvme|ssd|hdd", "dmc-agent drive add " + example("add") + "\n", "dmc-agent drive remove "} {
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("code %d, no %q in\n%s", code, want, out)
		}
	}
	const hint = "A kind that is not known here can be given with --kind when a drive is added. See: dmc-agent drive --help\n"
	c, _, _ := two(t)
	if out, _ := c.types(); strings.Contains(out, "--kind") {
		t.Error(out)
	}
	c.mounts[1].Kind = ""
	if out, _ := c.types(); !strings.Contains(out, "a, kind not known") || !strings.HasSuffix(out, hint) {
		t.Error(out)
	}
	if out, code := c.types("remove", "a"); code != 0 {
		t.Fatal(out)
	}
	if out, _ := c.types(); !strings.Contains(out, ", kind not known") || !strings.HasSuffix(out, hint) {
		t.Error(out)
	}
}

func TestTheShortNameOfAnAccount(t *testing.T) {
	for name, want := range map[string][2]string{`CORP\anna`: {`CORP\anna`, "anna"}, "anna": {"anna", "anna"}} {
		if linux, windows := shortName(name, false), shortName(name, true); linux != want[0] || windows != want[1] {
			t.Errorf("%s: %s, %s", name, linux, windows)
		}
	}
}
