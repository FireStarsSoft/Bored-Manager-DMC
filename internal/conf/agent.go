package conf

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"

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
//	speed_gb_per_day = 10                # kept for a later version, as the next one
//	ssh_port         = 7422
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

	Skipped []string `toml:"-"` // what was not used, only from [WatchOwnAgent]: the names of keys, one with a wrong value with what is wrong
}

// usualDistro is where Docker Desktop has its data.
const usualDistro = "docker-desktop"

// HasJoined tells whether it knows a door.
func (a *OwnAgent) HasJoined() bool { return a.Machine != "" }

// Reads is what the readers of this computer need. Free space counts on the drive of the home folder.
func (a *OwnAgent) Reads(home string) Agent {
	c := Agent{Disk: home, Distro: a.Distro}
	if c.Distro == "" {
		c.Distro = usualDistro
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
	known := []string{"machine", "address", "door", "joined", "distro", "speed_gb_per_day", "ssh_port"}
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
	if *t.file.err != nil {
		return nil, *t.file.err
	}
	return a, nil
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
