package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

// sshFile is the configuration of ssh on this computer, as it was read. It belongs to a person, who may have it open right now.
type sshFile struct {
	path  string
	there bool
	text  []byte
}

// readSSHFile reads it. ok: dmc may add to it, because it is a plain file with text, or none is there. A link can lead to a file that other
// computers use too.
func readSSHFile(path string) (f sshFile, ok bool) {
	f.path = path
	i, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return f, true
	}
	if err != nil || !i.Mode().IsRegular() {
		return f, false
	}
	f.there = true
	f.text, err = os.ReadFile(path)
	return f, err == nil && utf8.Valid(f.text) && bytes.IndexByte(f.text, 0) < 0
}

// besides is how the names begin that dmc gives to files beside the configuration of ssh. No * of an Include finds a dot at the start, so ssh does
// not take them for a part of the configuration.
func besides(path string) string {
	return filepath.Join(filepath.Dir(path), "."+filepath.Base(path))
}

// spare is the first name for a copy that nothing has.
func (f sshFile) spare() string {
	first := besides(f.path) + ".before-dmc"
	name := first
	for n := 2; ; n++ {
		if _, err := os.Lstat(name); err != nil { // when it is another error than that there is none, the copy fails
			return name
		}
		name = fmt.Sprint(first, "-", n)
	}
}

var bom = []byte("\xef\xbb\xbf")

// with returns the text with one more part. ssh takes the first value that it finds, so the part goes before all others. What stands above the first
// Host is for every computer: behind it, it would be only for the new one.
func (f sshFile) with(part string) []byte {
	end := "\n"
	if first, _, more := bytes.Cut(f.text, []byte("\n")); more && bytes.HasSuffix(first, []byte("\r")) {
		end = "\r\n"
	}
	part = strings.ReplaceAll(part+"\n\n", "\n", end)
	rest := bytes.TrimPrefix(f.text, bom)
	at, comments, pos := -1, -1, len(f.text)-len(rest)
	for line := range bytes.Lines(rest) {
		if beginsPart(line) {
			if at = pos; comments >= 0 {
				at = comments
			}
			break
		}
		if !bytes.HasPrefix(bytes.TrimLeft(line, " \t"), []byte("#")) {
			comments = -1
		} else if comments < 0 {
			comments = pos
		}
		pos += len(line)
	}
	if at < 0 {
		if at = len(f.text); len(rest) > 0 && !bytes.HasSuffix(rest, []byte("\n")) {
			part = end + part
		}
	}
	return slices.Concat(f.text[:at], []byte(part), f.text[at:])
}

// beginsPart tells whether a line has the first word Host or Match.
func beginsPart(line []byte) bool {
	line = bytes.TrimLeft(line, " \t")
	n := bytes.IndexAny(line, " \t=\r\n")
	if n < 0 {
		n = len(line)
	}
	word := strings.ToLower(string(line[:n]))
	return word == "host" || word == "match"
}

// create writes a file that is not there yet.
func create(path string, text []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(text)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		os.Remove(path)
	}
	return err
}

var errChanged = errors.New("somebody has changed it meanwhile")

var writeAt = (*os.File).WriteAt // tests let it fail

// replace changes a file from old to text, when it is still old. It writes into the file that is there, so its owner and its rights stay.
func replace(path string, old, text []byte) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	is, err := f.Stat()
	if err != nil {
		return err
	}
	if named, err := os.Lstat(path); err != nil || !os.SameFile(is, named) {
		return errChanged
	}
	if now, err := io.ReadAll(f); err != nil {
		return err
	} else if !bytes.Equal(now, old) {
		return errChanged
	}
	write := func(text []byte) error {
		_, err := writeAt(f, text, 0)
		if err == nil {
			err = f.Truncate(int64(len(text))) // only one that was longer gets shorter by this
		}
		return errors.Join(err, f.Sync())
	}
	if err := write(text); err != nil {
		if back := write(old); back != nil {
			return &halfWritten{errors.Join(err, back)}
		}
		return err
	}
	return nil
}

// halfWritten is a change that has failed and could not be taken back.
type halfWritten struct{ error }

// add puts the new text in the place of the old one, which it keeps under the name spare. Without an error the file has the new text.
func (f sshFile) add(text []byte, spare string) error {
	if !f.there {
		return create(f.path, text)
	}
	if err := create(spare, f.text); err != nil {
		return err
	}
	err := replace(f.path, f.text, text)
	var half *halfWritten
	if err != nil && !errors.As(err, &half) {
		os.Remove(spare) // it is of dmc, and nothing was changed
	}
	return err
}

// back undoes add.
func (f sshFile) back(text []byte) error {
	if f.there {
		return replace(f.path, text, f.text)
	}
	now, ok := readSSHFile(f.path)
	if !ok || !now.there || !bytes.Equal(now.text, text) {
		return errChanged
	}
	return os.Remove(f.path)
}

// offer asks who puts the part for the machine into the configuration of ssh. added: dmc has done it, and ssh goes the right way. byHand: dmc could
// not, and the person has to do it. look asks ssh.
func (a *adding) offer(ctx context.Context, part string, look func() (says string, right bool, err error)) (added, byHand bool, err error) {
	path := a.configFile()
	f, ok := readSSHFile(path)
	if !ok {
		return false, true, nil
	}
	spare, first := f.spare(), "Add it for me"
	if f.there {
		first += ". The file from before is kept as " + filepath.Base(spare)
	}
	n, err := a.choose(ctx, menu{options: []option{{text: first}, {text: "I have added it myself"}}})
	if err != nil || n == 2 {
		return false, false, err
	}
	says, right, err := look()
	if err != nil {
		return false, false, err
	}
	if right {
		a.tell("ssh %s goes through dmc connect %s already, so nothing was written.", a.alias, a.name)
		return true, false, nil
	}
	if added, err = a.enter(ctx, part, says, f.there, spare, look); !added && err == nil {
		a.tell("Change %s by hand, as it is shown above.", path)
	}
	return added, true, err
}

// enter puts the part into the file. Whatever goes wrong, the file is then as it was before, or it says what to do.
func (a *adding) enter(ctx context.Context, part, says string, there bool, spare string, look func() (string, bool, error)) (added bool, err error) {
	part = "# dmc agent add " + a.name + "\n" + part
	path := a.configFile()
	f, ok := readSSHFile(path) // the one from before the question can be old
	if !ok || f.there != there || hasEntry(a.alias, says) {
		a.tell("Somebody has changed %s meanwhile, so dmc leaves it as it is.", path)
		return false, nil
	}
	dir := filepath.Dir(path)
	if err := os.Mkdir(dir, 0o700); err == nil {
		defer os.Remove(dir) // that works only when nothing has come into it
	} else if !errors.Is(err, fs.ErrExist) {
		a.tell("Nothing was changed: %v", err)
		return false, nil
	}
	text := f.with(part)
	why, err := a.wouldLead(ctx, dir, part, text)
	if err != nil {
		return false, err
	}
	if why != "" {
		a.tell("%s Nothing was changed.", why)
		return false, nil
	}
	if err := f.add(text, spare); err != nil {
		var half *halfWritten
		if errors.As(err, &half) {
			a.tell("%s could be written only in part: %v. The file from before is %s: put it back.", path, err, spare)
		} else {
			a.tell("%s cannot be written: %v. Nothing was changed.", path, err)
		}
		return false, nil
	}
	if f.there {
		a.tell("Added to %s. The one from before is %s.", path, spare)
	} else {
		a.tell("Added to %s. There was none before.", path)
	}

	_, right, err := look()
	switch {
	case err == nil && right:
		return true, nil
	case ctx.Err() != nil:
	case err != nil:
		a.tell("%v", err)
	default:
		a.tell("ssh %s still does not go through dmc connect %s.", a.alias, a.name)
	}
	if err := f.back(text); err != nil {
		more := ""
		if f.there {
			more = " The file from before is " + spare + "."
		}
		a.tell("%s stays as it is now: %v. To undo it, take out the part from the line # dmc agent add %s to the next empty line.%s", path, err, a.name, more)
	} else if f.there {
		a.tell("%s has the text from before again. The copy %s stays too.", path, spare)
	} else {
		a.tell("%s is taken away again.", path)
	}
	return false, ctx.Err()
}

// decided are the values that the way to a machine depends on, by the names that ssh -G gives them.
var decided = [][2]string{{"proxyjump", "ProxyJump"}, {"proxycommand", "ProxyCommand"}, {"hostname", "HostName"}, {"user", "User"}, {"hostkeyalias", "HostKeyAlias"}, {"identityfile", "IdentityFile"}}

// wouldLead tries a text for the configuration of ssh in a file of its own. why is what stands against it; empty: nothing does. What ssh says about
// the part alone is what it shall say with all the rest around it.
func (a *adding) wouldLead(ctx context.Context, dir, part string, text []byte) (why string, err error) {
	alone, _, err := a.try(ctx, dir, []byte(part+"\n"))
	var all map[string][]string
	right := false
	if err == nil {
		all, right, err = a.try(ctx, dir, text)
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return fmt.Sprintf("The new text could not be tried: %v.", err), nil
	}
	for _, d := range decided {
		key, name := d[0], d[1]
		if key == "user" && (a.k.Door == nil || a.k.Door.User == "") { // then the part has none
			continue
		}
		wants, has := alone[key], all[key]
		if key != "identityfile" { // of these ssh uses all
			has = has[:min(len(has), 1)]
		}
		if len(wants) == 0 && len(has) > 0 || len(wants) > 0 && !slices.Contains(has, wants[0]) {
			value := "none, or ProxyJump none" // ssh -G shows neither
			if len(has) > 0 {
				value = has[0]
			}
			// Without that Host the lines below would be only for the new machine.
			return fmt.Sprintf("The part would not work there: a line above it, or an included file, sets %s %s. It works at the top of the file, with the line Host * under it.", name, value), nil
		}
	}
	if !right {
		return fmt.Sprintf("With it ssh %s would still not go through dmc connect %s.", a.alias, a.name), nil
	}
	return "", nil
}

// try asks ssh about the alias with this text as its configuration. The file is beside the real one, where the same rights hold.
func (a *adding) try(ctx context.Context, dir string, text []byte) (values map[string][]string, right bool, err error) {
	f, err := os.CreateTemp(dir, filepath.Base(besides(a.configFile()))+".dmc-")
	if err != nil {
		return nil, false, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(text)
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, false, err
	}
	says, err := way.tried(ctx, f.Name(), a.alias)
	if err != nil {
		return nil, false, err
	}
	values = map[string][]string{}
	for line := range strings.Lines(says) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		values[key] = append(values[key], strings.TrimSpace(value))
	}
	return values, leads(a.alias, a.name, a.self, says), nil
}
