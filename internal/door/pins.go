package door

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
)

// The files in the folder of the door. There is one name for a pins.json that is half-written: the folder is meant for one door.
const (
	keyName  = "door-key"
	pinsName = "pins.json"
	halfName = "pins.tmp"
)

const (
	pinsFormat = 1
	roleAgent  = "agent"
)

// pins are the keys that the door knows, each with its machine, as they are in pins.json.
type pins struct {
	path  string
	start string // what the log says of them when the door starts
	mu    sync.Mutex
	list  []pinned // guarded by mu; never changed in place
}

type pinned struct {
	Machine string    `json:"machine"`
	Role    string    `json:"role"`
	Key     string    `json:"key"`
	User    string    `json:"user,omitempty"` // the account for jobs, as the agent has said when it joined
	Since   time.Time `json:"since"`

	print pin.Fingerprint // Key
}

type pinsFile struct {
	Format int      `json:"format"`
	Pins   []pinned `json:"pins"`
}

// openFolder reads the folder of the door, and makes it, with a new key, when nothing of it is there. A door that has lost its key gets no
// new one while machines still know the old one: to all of them it would be a stranger, and nobody would learn why.
func openFolder(dir string) (pin.Key, *pins, error) {
	if i, err := os.Stat(dir); err == nil {
		if err := private(dir, i); err != nil {
			return pin.Key{}, nil, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return pin.Key{}, nil, err
	}
	p := &pins{path: filepath.Join(dir, pinsName)}
	there, err := p.read()
	if err != nil {
		return pin.Key{}, nil, err
	}
	path := filepath.Join(dir, keyName)
	_, err = os.Lstat(path)
	fresh := errors.Is(err, fs.ErrNotExist)
	if there && fresh {
		return pin.Key{}, nil, fmt.Errorf("the key %s is missing, and the machines in %s know the door by it. Put back a copy of the key; or remove that file too for a new key, and join every machine again", path, p.path)
	}
	p.start = fmt.Sprintf("machines that have joined: %d", len(p.list))
	if !there && !fresh {
		p.start += fmt.Sprintf(". There is a key and no %s. That is right when no machine has joined yet; else put back a copy of that file and start the door again, or all of them have to join again", p.path)
	}
	key, err := pin.OpenKey(path)
	return key, p, err
}

// read is true when there is a file. What this program does not know in it is an error: it may be there to take a right away.
func (p *pins) read() (there bool, err error) {
	f, err := os.Open(p.path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	i, err := f.Stat()
	if err != nil {
		return false, err
	}
	if err := unwritten(p.path, i); err != nil {
		return true, err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return false, err
	}
	if p.list, err = readPins(b); err != nil {
		return true, fmt.Errorf("%s: %w", p.path, err)
	}
	return true, nil
}

func readPins(b []byte) ([]pinned, error) {
	r := json.NewDecoder(bytes.NewReader(b))
	var all json.RawMessage
	if err := r.Decode(&all); err != nil {
		return nil, err
	}
	if _, err := r.Token(); err != io.EOF {
		return nil, errors.New("there is more than one JSON value in it")
	}
	// The format first: in a newer one it is no surprise that there is something unknown.
	var head struct {
		Format int `json:"format"`
	}
	if err := json.Unmarshal(all, &head); err != nil {
		return nil, err
	}
	if head.Format != pinsFormat {
		return nil, fmt.Errorf("it has format %d, and this program knows format %d", head.Format, pinsFormat)
	}
	var f pinsFile
	r = json.NewDecoder(bytes.NewReader(all))
	r.DisallowUnknownFields()
	if err := r.Decode(&f); err != nil {
		return nil, err
	}
	for i := range f.Pins {
		one := &f.Pins[i]
		if one.Machine == "" {
			return nil, errors.New("a pin has no machine")
		}
		if one.Role != roleAgent {
			return nil, fmt.Errorf("%s has the role %q, and this program knows only %q", one.Machine, one.Role, roleAgent)
		}
		var err error
		if one.print, err = pin.ParseFingerprint(one.Key); err != nil {
			return nil, fmt.Errorf("%s: %w", one.Machine, err)
		}
		for _, o := range f.Pins[:i] {
			if o.Machine == one.Machine {
				return nil, fmt.Errorf("%s is there twice", o.Machine)
			}
			if o.print == one.print {
				return nil, fmt.Errorf("%s and %s have the same key", o.Machine, one.Machine)
			}
		}
	}
	return f.Pins, nil
}

// known returns all keys.
func (p *pins) known() (out []pin.Fingerprint) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, one := range p.list {
		out = append(out, one.print)
	}
	return out
}

// all returns the list, which nobody may change.
func (p *pins) all() []pinned {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.list
}

// machine returns the machine of a key, or nothing.
func (p *pins) machine(f pin.Fingerprint) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, one := range p.list {
		if one.print == f {
			return one.Machine
		}
	}
	return ""
}

// has tells whether a machine has joined.
func (p *pins) has(machine string) bool {
	return slices.ContainsFunc(p.all(), func(o pinned) bool { return o.Machine == machine })
}

// set gives a machine this key and this account in place of those that it had. When it returns without an error, that is on the disk. since is kept to the
// nanosecond: by it dmc agent add tells one join from the next.
func (p *pins) set(machine string, f pin.Fingerprint, user string, since time.Time) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.put(append(p.without(machine), pinned{machine, roleAgent, f.String(), user, since.UTC().Round(0), f}))
}

// remove takes the key of a machine away, if it has one. When it returns without an error, that is on the disk.
func (p *pins) remove(machine string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	list := p.without(machine)
	if len(list) == len(p.list) {
		return nil
	}
	return p.put(list)
}

// without returns a new list. The caller has mu, and so in put.
func (p *pins) without(machine string) []pinned {
	return slices.DeleteFunc(slices.Clone(p.list), func(o pinned) bool { return o.Machine == machine })
}

func (p *pins) put(list []pinned) error {
	b, err := json.Marshal(pinsFile{pinsFormat, list})
	if err != nil {
		return err
	}
	if _, err := readPins(b); err != nil { // it would not start with this
		return err
	}
	if err := replace(p.path, append(b, '\n')); err != nil {
		return err
	}
	p.list = list
	return nil
}

// replace writes a file so that after a power cut there is the new one or the one before, and never a part.
func replace(path string, text []byte) error {
	half := filepath.Join(filepath.Dir(path), halfName)
	f, err := os.OpenFile(half, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(text)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err := os.Rename(half, path); err != nil {
		return err
	}
	if runtime.GOOS == "windows" { // it has no such step
		return nil
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
