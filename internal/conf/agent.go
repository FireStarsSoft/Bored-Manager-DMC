package conf

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/BurntSushi/toml"

	"github.com/FireStarsSoft/DevMachinesController/internal/pin"
)

// OwnAgent is agent.toml, on a computer whose agent goes through the door: the program dmc-agent reads and writes it, and no other file.
//
//	machine = "win-2"            # its name in the configuration of the controller
//	address = "192.0.2.10:7443"  # of the door
//	door    = ["sha256:..."]     # its key; two while it changes that
//	joined  = "sha256:..."       # the hash of the join code that was used
//
//	distro           = "docker-desktop"  # Windows: the distribution of WSL that is read
//	speed_gb_per_day = 10                # kept for a later version
//	ssh_port         = 7422              # of the ssh server for jobs, on this computer only. Without it, it is only measured
//
//	[[drive]]                 # a drive for jobs, the preferred one first; without any it is the one with the home folder
//	name   = "d"
//	folder = 'D:\dmc-jobs'
//	kind   = "nvme"           # nvme, ssd or hdd; absent: the agent finds out
//
// Without the first three, or without the file, the agent has not joined yet.
type OwnAgent struct {
	Machine string            `toml:"machine"`
	Address string            `toml:"address"`
	Door    []pin.Fingerprint `toml:"-"`
	Doors   []string          `toml:"door"` // Door as it is written
	Joined  string            `toml:"joined,omitempty"`
	Distro  string            `toml:"distro,omitempty"` // as it stands there; see Reads
	Speed   *int64            `toml:"speed_gb_per_day,omitempty"`
	SSHPort *int64            `toml:"ssh_port,omitempty"`
	Drives  []Drive           `toml:"drive,omitempty"` // as they stand there; see Reads. nil: no entry. Empty: there are some, and none can be used

	Skipped []string `toml:"-"` // what was not used, only from [WatchOwnAgent]: the names of keys, one with a wrong value with what is wrong
}

// Drive is one that this computer offers for jobs.
type Drive struct {
	Name   string `toml:"name"`
	Folder string `toml:"folder"`         // where jobs work on it
	Kind   string `toml:"kind,omitempty"` // empty: not known

	// Home: its folder lies in the home folder, so it is right also on the drive of the system.
	Home bool `toml:"-"`
}

// MostDrives is how many of them a computer can offer.
const MostDrives = 16

var (
	driveName  = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,15}$`)
	driveKinds = []string{"nvme", "ssd", "hdd"}
)

// WrongDrive says what is wrong with the name or the kind of a drive, or nothing. A job asks for a drive by one of the two, so no name can
// be a kind.
func WrongDrive(name, kind string) (key, why string) {
	switch {
	case !driveName.MatchString(name):
		return "name", fmt.Sprintf("%q is no name for a drive: 1 to 16 small letters, digits, _ and -, with a letter or a digit first", name)
	case slices.Contains(driveKinds, name):
		return "name", fmt.Sprintf("%q is a kind of drive, so it cannot be the name of one", name)
	case kind != "" && !slices.Contains(driveKinds, kind):
		return "kind", fmt.Sprintf("%q is not known. Write nvme, ssd or hdd, or leave the line out", kind)
	}
	return "", ""
}

// usualDistro is where Docker Desktop has its data.
const usualDistro = "docker-desktop"

// HasJoined tells whether it knows a door.
func (a *OwnAgent) HasJoined() bool { return a.Machine != "" }

// Reads is what the readers of this computer need. Without an entry there is one drive, with the home folder. With entries that
// cannot be used there is none: nobody has offered that one.
func (a *OwnAgent) Reads(home string) Agent {
	c := Agent{Distro: a.Distro, Drives: slices.Clone(a.Drives)}
	if c.Distro == "" {
		c.Distro = usualDistro
	}
	if c.Drives == nil {
		name := "home"
		if letter, ok := strings.CutSuffix(strings.ToLower(filepath.VolumeName(home)), ":"); ok {
			if key, _ := WrongDrive(letter, ""); key == "" { // such as that of \\?\C:\home
				name = letter
			}
		}
		c.Drives = []Drive{{Name: name, Folder: home}}
	}
	for i := range c.Drives {
		rel, err := filepath.Rel(home, c.Drives[i].Folder)
		c.Drives[i].Home = err == nil && filepath.IsLocal(rel)
	}
	return c
}

// LoadOwnAgent reads the file at path for a command that somebody has typed: what is wrong with any key is an error.
func LoadOwnAgent(path string) (*OwnAgent, error) { return loadOwnAgent(path, true) }

// WatchOwnAgent reads it for an agent at work. Only the way to the door has to be right. A key of a newer version, or a slip in one of the
// others, must not keep the agent away: then nobody would reach this computer to put it right.
func WatchOwnAgent(path string) (*OwnAgent, error) { return loadOwnAgent(path, false) }

func loadOwnAgent(path string, strict bool) (*OwnAgent, error) {
	t, err := open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &OwnAgent{}, nil
	}
	if err != nil {
		return nil, err
	}
	known := []string{"machine", "address", "door", "joined", "distro", "speed_gb_per_day", "ssh_port", "drive"}
	a := &OwnAgent{}
	if strict {
		t.only(known...)
	} else {
		for _, name := range t.names() {
			if !slices.Contains(known, name) {
				a.Skipped = append(a.Skipped, name)
			}
		}
	}

	a.Machine, a.Address, a.Doors = t.text("machine"), t.text("address"), t.texts("door")
	if a.Machine != "" || a.Address != "" || len(a.Doors) > 0 {
		switch {
		case a.Machine == "":
			t.fail("machine", "missing: the name of this computer in the configuration of the controller")
		case !pin.ValidAddress(a.Address):
			t.fail("address", `%q is not the address of a door, such as "192.0.2.10:7443"`, a.Address)
		case len(a.Doors) == 0:
			t.fail("door", "missing: the fingerprint of the door. dmc-agent connect writes it")
		}
	}
	for _, text := range a.Doors {
		f, err := pin.ParseFingerprint(text)
		if err != nil {
			t.fail("door", "%v", err)
		}
		a.Door = append(a.Door, f)
	}

	for _, read := range []func(rest table){
		func(rest table) { a.Joined = rest.text("joined") },
		func(rest table) { a.Distro = rest.text("distro") },
		func(rest table) { a.Speed = rest.whole("speed_gb_per_day", 0, 1e6) },
		func(rest table) { a.SSHPort = rest.whole("ssh_port", 1, 65535) },
	} {
		rest := t
		if !strict {
			rest.file = &file{path: "agent.toml", keys: t.file.keys, err: new(error)}
		}
		if read(rest); !strict && *rest.file.err != nil {
			a.Skipped = append(a.Skipped, (*rest.file.err).Error())
		}
	}
	var skipped []string
	a.Drives, skipped = drives(t, strict)
	a.Skipped = append(a.Skipped, skipped...)
	if *t.file.err != nil {
		return nil, *t.file.err
	}
	return a, nil
}

// drives reads the entries [[drive]]. An entry is told by its number, because its name can be what is wrong. Without strict, one that
// cannot be used is left out and the others count. The list is nil only without any entry.
func drives(t table, strict bool) (list []Drive, skipped []string) {
	const key = "drive"
	if !t.has(key) {
		return nil, nil
	}
	wrong := func(format string, args ...any) {
		if one := t; strict {
			one.fail(key, format, args...)
		} else {
			one.file = &file{path: "agent.toml", err: new(error)}
			one.fail(key, format, args...)
			skipped = append(skipped, (*one.file.err).Error())
		}
	}
	list = []Drive{}
	entries, ok := t.values[key].([]map[string]any)
	if !ok {
		wrong("expected entries that begin with [[drive]], found %s", describe(t.values[key]))
		return list, skipped
	}
	known := []string{"name", "folder", "kind"}
	for i, values := range entries {
		if i == MostDrives {
			wrong("there are %d, and at most %d can be used", len(entries), MostDrives)
			break
		}
		// The list of keys of the file does not tell the entries apart.
		e := table{file: &file{path: t.file.path, err: new(error)}, values: values}
		for name := range values {
			e.file.keys = append(e.file.keys, toml.Key{name})
		}
		slices.SortFunc(e.file.keys, func(a, b toml.Key) int { return strings.Compare(a[0], b[0]) })
		if strict {
			e.only(known...)
		} else {
			for _, name := range e.names() {
				if !slices.Contains(known, name) {
					skipped = append(skipped, fmt.Sprintf("%s of number %d in drive", name, i+1))
				}
			}
		}
		d := Drive{Name: e.text("name"), Folder: e.text("folder"), Kind: e.text("kind")}
		if key, why := WrongDrive(d.Name, d.Kind); key != "" {
			e.fail(key, "%s", why)
		}
		switch {
		case slices.ContainsFunc(list, func(o Drive) bool { return o.Name == d.Name }):
			e.fail("name", "%q is the name of another one already", d.Name)
		case strings.ContainsFunc(d.Folder, unicode.IsControl): // "D:\temp" has a tab
			e.fail("folder", "%q has a character that no path has. "+singleQuotes, d.Folder)
		case !filepath.IsAbs(d.Folder):
			e.fail("folder", "%q is not a whole path, such as %s", d.Folder, map[bool]string{true: `'D:\dmc-jobs'`, false: `"/data/dmc-jobs"`}[runtime.GOOS == "windows"])
		}
		if err := *e.file.err; err != nil {
			wrong("number %d: %s", i+1, strings.TrimPrefix(err.Error(), t.file.path+": "))
			continue
		}
		d.Folder = filepath.Clean(d.Folder)
		list = append(list, d)
	}
	return list, skipped
}

// whole returns a whole number, or nil when the key is not there.
func (t table) whole(name string, least, most int64) *int64 {
	if !t.has(name) {
		return nil
	}
	n, ok := t.values[name].(int64)
	switch {
	case !ok:
		t.wrong(name, "a whole number")
		return nil
	case n < least || n > most:
		t.fail(name, "expected a number from %d to %d, found %d", least, most, n)
		return nil
	}
	return &n
}

// Save writes the file with all that is known in it, and makes its folder. Only this user can open it. An agent that reads it at the same
// moment gets the file before or this one, never a part; so does one that starts after a power cut.
func (a *OwnAgent) Save(path string) error {
	a.Doors = nil
	for _, f := range a.Door {
		a.Doors = append(a.Doors, f.String())
	}
	var b bytes.Buffer
	b.WriteString("# Written by dmc-agent. An agent at work sees a change within seconds.\n")
	if err := toml.NewEncoder(&b).Encode(a); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	half := path + ".tmp"
	f, err := os.OpenFile(half, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b.Bytes())
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		if err := os.Rename(half, path); err != nil {
			return err
		}
		dir, err := os.Open(filepath.Dir(path))
		if err != nil {
			return err
		}
		return errors.Join(dir.Sync(), dir.Close())
	}
	// Windows does not replace a file that somebody reads. The agent does that every few seconds, for a moment.
	for range 100 {
		if err = os.Rename(half, path); err == nil {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fmt.Errorf("cannot replace the file, is it open in another program: %w", err)
}
