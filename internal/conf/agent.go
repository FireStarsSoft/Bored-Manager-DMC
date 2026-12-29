package conf

import (
	"bytes"
	"context"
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

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
)

// OwnAgent is agent.toml, on a computer whose agent goes through the door: the program dmc-agent reads and writes it, and no other file.
//
//	machine = "win-2"            # its name in the configuration of the controller
//	address = "192.0.2.10:7443"  # of the door
//	door    = ["sha256:..."]     # its key; two while it changes that
//	joined  = "sha256:..."       # the hash of the join code that was used
//
//	distro           = "docker-desktop"  # Windows: the distribution of WSL that is read
//	speed_gb_per_day = 10                # so much may be measured in a day, both ways together; 0: nothing. Absent: 10
//	ssh_port         = 7422              # of the ssh server for jobs, on this computer only. Without it, it is only measured
//	direct_port      = 7444              # the owner may come to that server without the door, see package far. Absent: no port is ever opened
//
//	job_suspend_after = "30m"    # a job that nobody is connected to is suspended after this; "never"
//	job_end_after     = "24h"    # and ended when it was suspended for so long; "never"
//
//	[[drive]]                 # a drive for jobs, the preferred one first; without any it is the one with the home folder
//	name   = "d"
//	folder = 'D:\dmc-jobs'
//	kind   = "nvme"           # nvme, ssd or hdd; absent: the agent finds out
//	mounted_at = "/data"      # where its drive was mounted when it was added; absent: nobody has written it down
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
	Direct  *int64            `toml:"direct_port,omitempty"`
	// See [LoadJobTimes], which is what counts for a job. Here they are only kept and looked at.
	SuspendAfter string `toml:"job_suspend_after,omitempty"`
	EndAfter     string `toml:"job_end_after,omitempty"`

	Drives []Drive `toml:"drive,omitempty"` // as they stand there; see Reads. nil: no entry. Empty: there are some, and none can be used

	Skipped []string `toml:"-"` // what was not used, only from [WatchOwnAgent]: the names of keys, one with a wrong value with what is wrong
}

// Drive is one that this computer offers for jobs.
type Drive struct {
	Name   string `toml:"name"`
	Folder string `toml:"folder"`         // where jobs work on it
	Kind   string `toml:"kind,omitempty"` // empty: not known
	// MountedAt is the mount point of its drive, at the folder or above it. When the folder lies on something above that point, the drive is
	// not there, also for an agent that has never seen it. Empty: it is not known, or it says nothing, as with the letter of a drive.
	MountedAt string `toml:"mounted_at,omitempty"`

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

// LeastDirect is the smallest port for direct connections. Those below belong to the services of a system, and the agent is none.
const LeastDirect = 1024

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

// LoadSpeed reads only speed_gb_per_day: nil when it is not there. An error says what is wrong with it or with the file, and then nobody knows
// how much this computer allows. Anything else in the file is not looked at.
func LoadSpeed(path string) (perDay *int64, err error) {
	t, err := open(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, err
	}
	perDay = t.speed()
	return perDay, *t.file.err
}

func (t table) speed() *int64 { return t.whole("speed_gb_per_day", 0, 1e6) }

func loadOwnAgent(path string, strict bool) (*OwnAgent, error) {
	t, err := open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &OwnAgent{}, nil
	}
	if err != nil {
		return nil, err
	}
	known := []string{"machine", "address", "door", "joined", "distro", "speed_gb_per_day", "ssh_port", "direct_port", keySuspend, keyEnd, "drive"}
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
		func(rest table) { a.Speed = rest.speed() },
		func(rest table) { a.SSHPort = rest.whole("ssh_port", 1, 65535) },
		func(rest table) { a.Direct = rest.whole("direct_port", LeastDirect, 65535) },
		func(rest table) {
			a.SuspendAfter = rest.text(keySuspend)
			rest.jobTime(keySuspend, new(time.Duration))
		},
		func(rest table) { a.EndAfter = rest.text(keyEnd); rest.jobTime(keyEnd, new(time.Duration)) },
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
	known := []string{"name", "folder", "kind", "mounted_at"}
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
		d := Drive{Name: e.text("name"), Folder: e.text("folder"), Kind: e.text("kind"), MountedAt: e.text("mounted_at")}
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
		if d.MountedAt != "" {
			if d.MountedAt = filepath.Clean(d.MountedAt); !within(d.MountedAt, filepath.Clean(d.Folder)) {
				e.fail("mounted_at", "%q is not the folder of the entry and not above it", d.MountedAt)
			}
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

var errBusy = errors.New("somebody else has the lock")

// lockWait is how long a command waits for another one. The longest of them asks each drive of the list, which may take some seconds.
var lockWait = 30 * time.Second

// LockOwnAgent keeps every other command from changing the file at path, until unlock. A command that changes it takes the lock before it
// reads what it saves; else it could undo what another one has written meanwhile. Reading needs no lock.
func LockOwnAgent(ctx context.Context, path string) (unlock func(), err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	for end := time.Now().Add(lockWait); ; time.Sleep(20 * time.Millisecond) {
		f, err := lockFile(path + ".lock") // it stays: whoever took it away could part two that wait for it
		switch {
		case err == nil:
			return func() { f.Close() }, nil
		case !errors.Is(err, errBusy):
			return nil, fmt.Errorf("cannot lock %s: %w", path, err)
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case time.Now().After(end):
			return nil, fmt.Errorf("another command of dmc-agent changes %s just now. Try again when it has ended", path)
		}
	}
}

// ErrWritten is in the error of [OwnAgent.Save] when the new file has taken its place all the same.
var ErrWritten = errors.New("agent.toml is written, but a power cut could bring the one before back")

// Save writes the file with all that is known in it, and makes its folder. Only this user can open it. An agent that reads it at the same
// moment gets the file before or this one, never a part, also when two save at once; so does one that starts after a power cut.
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
	lasts, err := put(path, b.Bytes())
	if err == nil && lasts != nil {
		err = fmt.Errorf("%w: %w", ErrWritten, lasts)
	}
	return err
}

// put writes a file in the place of the one before. After an error that one is still there; lasts says why a power cut could bring it back.
func put(path string, data []byte) (lasts, err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp") // only this user can open it
	if err != nil {
		return nil, err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err == nil {
		err = replace(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
		return nil, err
	}
	if runtime.GOOS == "windows" {
		return nil, nil
	}
	dir, err := os.Open(filepath.Dir(path))
	if err == nil {
		err = errors.Join(dir.Sync(), dir.Close())
	}
	return err, nil
}

func replace(half, path string) (err error) {
	if runtime.GOOS != "windows" {
		return os.Rename(half, path)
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
