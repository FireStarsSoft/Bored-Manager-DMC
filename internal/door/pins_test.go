package door

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newKey(t *testing.T) pin.Key {
	t.Helper()
	k, err := pin.NewKey()
	must(t, err)
	return k
}

func write(t *testing.T, path, text string) {
	t.Helper()
	must(t, os.WriteFile(path, []byte(text), 0o600))
}

func TestTheKeyOfTheDoor(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "dmc-door")
	first, _, err := openFolder(dir)
	must(t, err)
	again, _, err := openFolder(dir)
	if err != nil || again.Fingerprint() != first.Fingerprint() {
		t.Errorf("another start has the key %v, %v; want %v", again, err, first)
	}

	key, pins := filepath.Join(dir, keyName), filepath.Join(dir, pinsName)
	write(t, key, "no key") // the file stays the same, and with it who can open it
	if _, _, err := openFolder(dir); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Errorf("a damaged key: %v", err)
	}

	// Without a machine that knows the key, nothing is lost with it.
	must(t, os.Remove(key))
	if other, _, err := openFolder(dir); err != nil || other.Fingerprint() == first.Fingerprint() {
		t.Errorf("no key and no pins: %v, %v", other, err)
	}

	must(t, os.Remove(key))
	write(t, pins, `{"format":1,"pins":[]}`)
	_, _, err = openFolder(dir)
	if err == nil || !strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), pins) {
		t.Errorf("pins without a key: %v", err)
	}
	if _, err := os.Lstat(key); err == nil {
		t.Error("it has made a new key")
	}
}

// A door that has lost pins.json starts, because one that nobody has joined yet looks the same. The log says what it knows, and what is odd.
func TestWhatTheLogSaysOfTheMachines(t *testing.T) {
	dir := t.TempDir()
	says := func(count string, odd bool) {
		t.Helper()
		work(t, func(o *Options) { o.Folder = dir }, func(d *desk) {
			logs := d.said()
			if len(logs) == 0 || !strings.HasPrefix(logs[0], "machines that have joined: "+count) {
				t.Fatalf("the log says %q, want %s", logs, count)
			}
			if got := strings.Contains(logs[0], filepath.Join(dir, pinsName)); got != odd {
				t.Errorf("that the file is missing: %v, want %v: %s", got, odd, logs[0])
			}
		})
	}
	says("0", false) // it has made its key just now
	says("0", true)
	_, p, err := openFolder(dir)
	must(t, err)
	must(t, p.set("win-2", newKey(t).Fingerprint(), "anna", time.Now()))
	must(t, p.set("linux-2", newKey(t).Fingerprint(), "anna", time.Now()))
	says("2", false)
	must(t, p.remove("win-2"))
	must(t, p.remove("linux-2"))
	says("0", false) // the file is there, and has none
	must(t, os.Remove(filepath.Join(dir, pinsName)))
	says("0", true)
}

func TestReadPins(t *testing.T) {
	a, b := newKey(t).Fingerprint(), newKey(t).Fingerprint()
	one := func(machine, role, key string) string {
		return `{"machine":"` + machine + `","role":"` + role + `","key":"` + key + `","since":"2026-12-28T10:00:00Z"}`
	}
	file := func(pins ...string) string { return `{"format":1,"pins":[` + strings.Join(pins, ",") + `]}` }
	good := one("win-2", "agent", a.String())
	for name, c := range map[string]struct{ text, why string }{
		"usual":              {file(good, one("linux-2", "agent", b.String())) + "\n", ""},
		"none":               {file(), ""},
		"newer format":       {strings.Replace(file(good), `"format":1`, `"format":2`, 1), "format 2"},
		"newer, with a key":  {`{"format":2,"rules":{},"pins":[]}`, "format 2"},
		"no format":          {`{"pins":[]}`, "format 0"},
		"unknown key":        {`{"format":1,"pins":[],"rules":[]}`, `"rules"`},
		"unknown key of one": {file(strings.Replace(good, `"since"`, `"until":"2027-01-01T00:00:00Z","since"`, 1)), `"until"`},
		"unknown role":       {file(one("win-2", "owner", a.String())), `role "owner"`},
		"no machine":         {file(one("", "agent", a.String())), "no machine"},
		"no fingerprint":     {file(one("win-2", "agent", "sha256:00")), "win-2: a fingerprint is"},
		"a key twice":        {file(good, one("linux-2", "agent", a.String())), "win-2 and linux-2 have the same key"},
		"a machine twice":    {file(good, one("win-2", "agent", b.String())), "win-2 is there twice"},
		"half of it":         {file(good)[:60], "unexpected"},
		"empty":              {"", "EOF"},
		"more behind it":     {file() + file(good), "more than one"},
		"no object":          {"[]", "array"},
	} {
		dir := t.TempDir()
		_, _, err := openFolder(dir)
		must(t, err)
		path := filepath.Join(dir, pinsName)
		write(t, path, c.text)
		_, p, err := openFolder(dir)
		if c.why != "" {
			if err == nil || !strings.Contains(err.Error(), c.why) || !strings.Contains(err.Error(), path) {
				t.Errorf("%s: %v, want something with %q and the path", name, err, c.why)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if name == "usual" && (p.machine(a) != "win-2" || p.machine(b) != "linux-2" || p.machine(pin.Fingerprint{}) != "" || len(p.known()) != 2) {
			t.Errorf("%s: %+v", name, p.list)
		}
	}
}

func TestSetPins(t *testing.T) {
	dir := t.TempDir()
	_, p, err := openFolder(dir)
	must(t, err)
	a, b, c := newKey(t).Fingerprint(), newKey(t).Fingerprint(), newKey(t).Fingerprint()
	since := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	must(t, p.set("win-2", a, "anna", since))
	must(t, p.set("linux-2", b, "anna", since))
	must(t, p.set("win-2", c, "anna", since)) // it has joined again: the key before it counts no more
	look := func(who string, p *pins) {
		t.Helper()
		if p.machine(a) != "" || p.machine(b) != "linux-2" || p.machine(c) != "win-2" || len(p.known()) != 2 {
			t.Errorf("%s: %+v", who, p.list)
		}
	}
	look("in memory", p)
	_, read, err := openFolder(dir)
	must(t, err)
	look("on the disk", read)
	// Somebody joins twice within a second. What was said of the first one must not count for the other.
	must(t, p.set("linux-2", b, "anna", since.Add(time.Millisecond)))
	_, read, err = openFolder(dir)
	must(t, err)
	for _, p := range []*pins{p, read} {
		if i := slices.IndexFunc(p.list, func(o pinned) bool { return o.Machine == "linux-2" }); !p.list[i].Since.Equal(since.Add(time.Millisecond)) {
			t.Errorf("it joined at %v", p.list[i].Since)
		}
	}
	if err := p.set("linux-2", c, "anna", since); err == nil {
		t.Error("two machines with one key")
	}
	look("after a key that is taken", p)

	i, err := os.Stat(filepath.Join(dir, pinsName))
	must(t, err)
	if runtime.GOOS != "windows" && i.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", i.Mode())
	}
	if files, _ := filepath.Glob(filepath.Join(dir, "*")); len(files) != 2 {
		t.Errorf("the folder has %q", files)
	}

	// Each time it is another file, put in the place of the one before. Written into the same file, a power cut at the wrong moment would
	// leave a part of it, and that moment is too short for a test that kills the door.
	path := filepath.Join(dir, pinsName)
	before := opened(t, path)
	must(t, p.set("win-2", c, "anna", since))
	if os.SameFile(before, opened(t, path)) {
		t.Error("it writes into the file that is there")
	}

	// A disk that takes nothing changes nothing.
	p.path = filepath.Join(dir, "gone", pinsName)
	if err := p.set("win-3", a, "anna", since); err == nil {
		t.Error("it has written into a folder that is not there")
	}
	look("after an error", p)
}

// opened returns what a file is while it is open. On Windows os.Stat would look only later which one it was.
func opened(t *testing.T, path string) os.FileInfo {
	t.Helper()
	f, err := os.Open(path)
	must(t, err)
	defer f.Close() // while it is open, Windows lets nobody replace it
	i, err := f.Stat()
	must(t, err)
	return i
}

const writes = "DMC_TEST_WRITES_PINS"

// The door is killed while it writes pins.json, again and again. Each time all machines are still in it.
func TestKilledWhileItWrites(t *testing.T) {
	if dir := os.Getenv(writes); dir != "" { // this is the door
		_, p, err := openFolder(dir)
		must(t, err)
		for os.Stdout.WriteString("."); ; {
			f := newKey(t).Fingerprint()
			p.set("win-2", f, "anna", time.Now()) // on Windows somebody may have the file open: then the one before it stays
		}
	}
	dir := t.TempDir()
	_, p, err := openFolder(dir)
	must(t, err)
	for _, m := range []string{"win-2", "linux-2", "linux-3"} {
		must(t, p.set(m, newKey(t).Fingerprint(), "anna", time.Now()))
	}
	for n := range 10 {
		cmd := exec.Command(os.Args[0], "-test.run=^TestKilledWhileItWrites$")
		cmd.Env = append(os.Environ(), writes+"="+dir)
		out, err := cmd.StdoutPipe()
		must(t, err)
		must(t, cmd.Start())
		_, err = out.Read(make([]byte, 1))
		time.Sleep(time.Duration(n) * 3 * time.Millisecond)
		cmd.Process.Kill()
		cmd.Wait()
		must(t, err)
		if _, p, err = openFolder(dir); err != nil || len(p.list) != 3 {
			t.Fatalf("after %d: %+v, %v", n, p, err)
		}
	}
}
