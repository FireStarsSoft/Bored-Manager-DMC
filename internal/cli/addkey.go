package cli

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
)

// keyUse is what a key is asked for.
type keyUse int

const (
	keyForPlan keyUse = iota // for a machine that gets its runner after one more yes
	keyForLine               // for the line that comes next
	keyOfLine                // for the configuration of ssh in a run without a line: it is the key of the line from before
)

const mostKeys = 6

// firstKeys are proposed before all others.
var firstKeys = []string{"dmc_ed25519.pub", "id_ed25519.pub", "id_ecdsa.pub", "id_rsa.pub"}

// jobKeys are the public keys in ~/.ssh that jobs can sign in with. A job uses the private one, so that has to be there. It is never opened.
func jobKeys(home string) (keys []string) {
	dir := filepath.Join(home, ".ssh")
	list, _ := os.ReadDir(dir)
	var names []string
	for _, e := range list {
		if strings.EqualFold(filepath.Ext(e.Name()), ".pub") {
			names = append(names, e.Name())
		}
	}
	place := func(name string) int {
		if i := slices.Index(firstKeys, name); i >= 0 {
			return i
		}
		return len(firstKeys)
	}
	slices.SortStableFunc(names, func(a, b string) int { return place(a) - place(b) })
	for _, name := range names {
		path := filepath.Join(dir, name)
		if !isFile(path) || !isFile(private(path)) {
			continue
		}
		if key, err := publicKey(path); err != nil || inDevice(key) {
			continue
		}
		if keys = append(keys, path); len(keys) == mostKeys {
			break
		}
	}
	return keys
}

func isFile(path string) bool {
	i, err := os.Stat(path)
	return err == nil && i.Mode().IsRegular()
}

// private is the path of the key that belongs to a .pub file.
func private(path string) string { return path[:len(path)-len(".pub")] }

// inDevice tells whether a key from publicKey belongs to a device that somebody has to touch.
func inDevice(key string) bool {
	raw, _ := base64.StdEncoding.DecodeString(key)
	parts := fields(raw)
	return len(parts) > 0 && strings.HasPrefix(parts[0], "sk-")
}

// free tells whether nothing at all has this name.
func free(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, fs.ErrNotExist)
}

// atHome writes a path as ssh does, when it is in the home folder.
func (a *adding) atHome(path string) string {
	if in, err := filepath.Rel(a.home, path); err == nil && filepath.IsLocal(in) {
		return "~/" + filepath.ToSlash(in)
	}
	return path
}

// fromHome is the other way round.
func (a *adding) fromHome(path string) string {
	if in, ok := strings.CutPrefix(filepath.ToSlash(path), "~/"); ok {
		return filepath.Join(a.home, in)
	}
	return path
}

// plain puts the values into a path that ssh -G shows as it stands in the configuration. ok: all of them are known here.
func (a *adding) plain(path string) (_ string, ok bool) {
	var b strings.Builder
	for path != "" {
		switch {
		case strings.HasPrefix(path, "%%"):
			b.WriteByte('%')
			path = path[2:]
		case strings.HasPrefix(path, "%d"):
			b.WriteString(a.home)
			path = path[2:]
		case strings.HasPrefix(path, "${"):
			name, after, closed := strings.Cut(path[2:], "}")
			value, set := os.LookupEnv(name)
			if !closed || !set {
				return "", false
			}
			b.WriteString(value)
			path = after
		case path[0] == '%':
			return "", false
		default:
			b.WriteByte(path[0])
			path = path[1:]
		}
	}
	return b.String(), true
}

// uses tells from what ssh -G says whether ssh is set to sign in with the key of the line. When that cannot be told it says so too: the sign-in tells.
func (a *adding) uses(says string) bool {
	unsure := false
	for line := range strings.Lines(says) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		if key != "identityfile" {
			continue
		}
		path, ok := a.plain(strings.Trim(value, `"`))
		if !ok {
			unsure = true
			continue
		}
		path = filepath.Clean(a.fromHome(path))
		for _, half := range []string{private(a.key), a.key} { // the public one does when ssh-agent has the other
			if path == half || runtime.GOOS == "windows" && strings.EqualFold(path, half) {
				return true
			}
		}
	}
	return unsure
}

// halves says which of the usual keys have only one half in ~/.ssh, or a public one that cannot be used, so that nobody wonders where they are. makes: a new key would be made.
func (a *adding) halves(makes bool) (says []string) {
	for _, name := range firstKeys {
		public := filepath.Join(a.home, ".ssh", name)
		secret, text := private(public), ""
		switch has := isFile(public); {
		case has && isFile(secret):
			_, err := publicKey(public)
			if err == nil {
				continue
			}
			text = err.Error() + ". So it is not proposed."
		case has == isFile(secret):
			continue
		case has:
			text = a.atHome(public) + " is there without its private key, so it is not proposed. Jobs can sign in with it only while ssh-agent holds that."
		default:
			text = fmt.Sprintf(`%s is there without its .pub file, so it is not proposed. This prints what belongs into that: ssh-keygen -y -f "%s".`, a.atHome(secret), secret)
			if runtime.GOOS == "windows" { // > of Windows PowerShell writes what ssh cannot read
				text = fmt.Sprintf(`%s is there without its .pub file, so it is not proposed. In PowerShell, this writes it: ssh-keygen -y -f "%s" | Out-File -Encoding ascii "%s".`, a.atHome(secret), secret, public)
			}
		}
		if makes && name == firstKeys[0] {
			text += " While it is there, dmc makes no new key."
		}
		says = append(says, text)
	}
	return says
}

// askKey asks for the public key, once in a run.
func (a *adding) askKey(ctx context.Context, use keyUse) error {
	if a.key != "" {
		return nil
	}
	keys := jobKeys(a.home)
	m := menu{ask: fmt.Sprintf("Which SSH key do jobs sign in with? %s gets only its public half.", a.name)}
	for _, key := range keys {
		m.options = append(m.options, option{text: a.atHome(key)})
	}
	if len(keys) > 0 {
		m.usual = 1
		m.under = append(m.under, "A key with a passphrase works for jobs only while ssh-agent holds it.")
	}
	made, makes := filepath.Join(a.home, ".ssh", firstKeys[0]), 0
	if use == keyOfLine {
		m.ask = fmt.Sprintf("Which key did %s get with its line?", a.name)
		m.under = append(m.under, fmt.Sprintf("Whoever does not know it types dmc agent add %s again and makes a new line.", a.name))
		if len(keys) > 1 {
			m.usual = 0
		}
	} else if a.keygen = way.keygen(); a.keygen != "" && free(made) && free(private(made)) {
		m.options = append(m.options, option{text: "Make a new key only for dmc: " + a.atHome(private(made)) + ". It has no passphrase, because a job cannot type one"})
		makes = len(m.options)
		if len(keys) == 0 && use == keyForPlan {
			m.usual = makes
		}
	}
	m.under = append(m.under, a.halves(use != keyOfLine && a.keygen != "")...)
	if len(m.options) == 0 { // a menu with one way is none
		for _, line := range append([]string{m.ask}, m.under...) {
			a.tell("%s", line)
		}
		return a.askPath(ctx)
	}
	m.options = append(m.options, option{text: "Another .pub file"})
	m.other = func(text string) string {
		if !strings.EqualFold(filepath.Ext(strings.Trim(text, `"`)), ".pub") && !strings.ContainsAny(text, `/\`) { // a habit, such as y
			return fmt.Sprintf("Type a number from 1 to %d, or the path of a .pub file.", len(m.options))
		}
		return a.takeKey(text)
	}
	switch n, err := a.choose(ctx, m); {
	case err != nil || n == 0:
		return err
	case n <= len(keys):
		a.key = keys[n-1]
	case n == makes:
		a.key, a.makes = made, true
	default:
		return a.askPath(ctx)
	}
	return nil
}

func (a *adding) askPath(ctx context.Context) error {
	for a.key == "" {
		path, err := a.ask(ctx, "Public key that jobs sign in with, a file such as id_ed25519.pub:")
		if err != nil {
			return err
		}
		if path == "" {
			continue
		}
		if wrong := a.takeKey(path); wrong != "" {
			a.tell("%s", wrong)
		}
	}
	return nil
}

// takeKey takes the key in a .pub file that somebody has typed, or returns what is wrong with it.
func (a *adding) takeKey(path string) (wrong string) {
	path, err := filepath.Abs(a.fromHome(strings.Trim(path, `"`)))
	if err != nil {
		return err.Error()
	}
	key, err := publicKey(path)
	if err != nil {
		return err.Error()
	}
	if inDevice(key) {
		a.tell("This key is in a device that somebody has to touch for every job.")
	} else if !isFile(private(path)) {
		a.tell("Its private key is not beside it, so jobs can sign in with it only while ssh-agent holds that.")
	}
	a.key = path
	return ""
}

// makeKey makes the new key, when that was chosen. Nothing is asked of the controller before it is there.
func (a *adding) makeKey(ctx context.Context) error {
	if !a.makes {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	path := private(a.key)
	failed := func(why any) error {
		return fmt.Errorf("the key %s was not made, and the controller was not changed: %v", a.atHome(path), why)
	}
	if !free(path) || !free(a.key) { // ssh-keygen would write over the public one without a question
		return failed("something has that name now")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return failed(err)
	}
	name, err := os.Hostname()
	if err != nil {
		name = "this computer"
	}
	if err := way.makeKey(ctx, a.keygen, "-q", "-t", "ed25519", "-N", "", "-C", "dmc jobs from "+name, "-f", path); err != nil {
		return failed(err)
	}
	if _, err := publicKey(a.key); err != nil {
		return failed(err)
	}
	a.makes = false
	a.tell("The new key is %s.", a.atHome(path))
	return nil
}

// findKeygen returns the ssh-keygen that belongs to the ssh of dmc; empty: there is none.
func findKeygen() string {
	if ssh, err := link.SSH(); err == nil {
		if path, err := exec.LookPath(filepath.Join(filepath.Dir(ssh), "ssh-keygen"+filepath.Ext(ssh))); err == nil {
			return path
		}
	}
	if runtime.GOOS == "windows" { // another one in PATH can be that of Git Bash, or anything
		return ""
	}
	path, err := exec.LookPath("ssh-keygen")
	if err != nil {
		return ""
	}
	return path
}

// runKeygen gives it nothing to read, so it cannot ask. Ctrl+C does not end it, neither from here nor from the terminal: half a key would stay.
func runKeygen(ctx context.Context, program string, args ...string) error {
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer stop()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.SysProcAttr = link.Apart()
	out, err := cmd.CombinedOutput()
	if said := strings.TrimSpace(string(out)); err != nil && said != "" {
		return fmt.Errorf("%w: %s", err, said)
	}
	return err
}
