package cli

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// invitation is what stands in an install line.
type invitation struct {
	kind    string // linux or windows
	address string // of the door
	hash    string // SHA-256 of the program that the door gives away
	code    string // empty: it only installs
	key     string // public, for jobs; empty: the machine is only measured
	more    string // --docker or --wsl
}

var (
	hexHash  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	goodCode = regexp.MustCompile(`^dmc-join-1\.[A-Za-z0-9_-]+$`)
	goodKey  = regexp.MustCompile(`^[A-Za-z0-9+/]+=*$`)
)

// keyKinds are those that dmc-agent install takes behind --jobs, without the @ that follows in those of a security key. It is better to hear here
// that a key is not good than there.
var keyKinds = []string{"ssh-ed25519", "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521", "ssh-rsa", "sk-ssh-ed25519", "sk-ecdsa-sha2-nistp256"}

// fields are the parts of a public key, each with its length before it. nil: it has lost its end, or was none.
func fields(raw []byte) (all []string) {
	for len(raw) > 0 {
		if len(raw) < 4 || uint64(binary.BigEndian.Uint32(raw)) > uint64(len(raw)-4) {
			return nil
		}
		n := 4 + binary.BigEndian.Uint32(raw)
		all, raw = append(all, string(raw[4:n])), raw[n:]
	}
	return all
}

// line writes it. A person pastes it into a shell of another computer, so each value has to have the form that needs no quotes there.
func (v invitation) line() (string, error) {
	switch {
	case !pin.ValidAddress(v.address), !hexHash.MatchString(v.hash), v.code != "" && !goodCode.MatchString(v.code), v.key != "" && !goodKey.MatchString(v.key):
		return "", errors.New("the controller has named something that does not fit into an install line")
	}
	words := "install"
	if v.code != "" {
		words += " --join " + v.code
	}
	if v.key != "" {
		words += " --jobs " + v.key
	}
	if v.more != "" {
		words += " " + v.more
	}
	if v.kind == view.KindWindows {
		// No dollar sign in it: a PowerShell around this one would put a value of its own there.
		return `powershell -NoProfile -Command "cd ~; rm dmc-agent.exe -ea 0; curl.exe -fsSo dmc-agent.exe http://` + v.address + `/w; ` +
			`if (-not (Test-Path dmc-agent.exe)) { 'The controller did not give the file. Wait a minute, check the network, then paste this line again.' } ` +
			`elseif ((Get-FileHash dmc-agent.exe).Hash -eq '` + v.hash + `') { .\dmc-agent.exe ` + words + ` } ` +
			`else { 'Not the file that the controller named, or not all of it. Paste this line again. When that does not help, get a new line on your PC.' }"`, nil
	}
	return `cd ~ && rm -f dmc-agent && u=http://` + v.address + `/l && (curl -fsS $u || wget -qO- $u) > dmc-agent && echo '` + v.hash +
		`  dmc-agent' | sha256sum -c && chmod +x dmc-agent && ./dmc-agent ` + words, nil
}

// publicKey returns the key in a .pub file, without its type and its comment. Only such a file is ever opened: the one beside it is
// secret, and somebody may name that by mistake.
func publicKey(path string) (string, error) {
	real := path
	is, err := os.Lstat(path)
	if err == nil && !is.Mode().IsRegular() { // only then: on Windows it fails when a folder above is a junction
		real, err = filepath.EvalSymlinks(path)
	}
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(filepath.Ext(path), ".pub") || !strings.EqualFold(filepath.Ext(real), ".pub") {
		return "", fmt.Errorf("%s is not opened: name the public key, whose name ends in .pub", path)
	}
	f, err := os.Open(real)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 16<<10))
	if err != nil {
		return "", err
	}
	for _, mark := range []string{"\xff\xfe", "\xfe\xff", "\xef\xbb\xbf"} { // Windows PowerShell begins a file with one, also for >
		if bytes.HasPrefix(b, []byte(mark)) {
			return "", fmt.Errorf("%s is not plain text: it begins with a mark of UTF-8 or UTF-16, and ssh cannot read that. In PowerShell, Out-File -Encoding ascii writes it without one", path)
		}
	}
	words := strings.Fields(string(b))
	if len(words) >= 2 && goodKey.MatchString(words[1]) {
		// The key says its own type first, so another base64 text is not taken for one.
		raw, err := base64.StdEncoding.Strict().DecodeString(words[1])
		if parts := fields(raw); err == nil && len(parts) >= 2 && parts[0] == words[0] {
			if name, _, more := strings.Cut(words[0], "@"); !slices.Contains(keyKinds, name) || more && !strings.HasPrefix(name, "sk-") {
				return "", fmt.Errorf("%s is a key of the kind %s, and dmc-agent does not take that for jobs. Make one with: ssh-keygen -t ed25519", path, words[0])
			}
			return words[1], nil
		}
	}
	return "", fmt.Errorf("%s is no public SSH key", path)
}

// entry is the part of ~/.ssh/config for a machine that is reached through its agent.
type entry struct {
	alias   string // what dmc run gives a job as DMC_MACHINE
	machine string
	user    string // may be empty: not known
	program string // dmc on this computer
	known   string // the name under which ssh keeps the key of its server, when that is not the alias
	key     string // the public one
	home    string

	aliasIn, machineIn string // where these two stand, for what is said about them
}

// plainName is what needs no quotes: for ssh, where a * or a space in it would mean more machines, and for the shell that starts ProxyCommand.
var plainName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// quote writes a value for a configuration of ssh. It would replace what begins with % or ${.
func quote(what, text string) (string, error) {
	if text == "" || strings.ContainsAny(text, `"%`) || strings.Contains(text, "${") || strings.ContainsFunc(text, unicode.IsControl) {
		return "", fmt.Errorf("%s %q does not fit into a configuration of ssh", what, text)
	}
	text = strings.ReplaceAll(text, `\`, `\\`)
	if strings.ContainsAny(text, ` '#=`) || strings.Contains(text, `\`) {
		text = `"` + text + `"`
	}
	return text, nil
}

func (e entry) text() (string, error) {
	// Somebody has written both into a file of the controller, so they can be anything.
	if !plainName.MatchString(e.alias) {
		return "", fmt.Errorf("%q, the value of %s, does not fit into a configuration of ssh: only letters, digits, dot, - and _ do. Change it there, then type dmc agent add %s again", e.alias, e.aliasIn, e.machine)
	}
	if !plainName.MatchString(e.machine) {
		return "", fmt.Errorf("%q, the name of a machine in %s, does not fit into a configuration of ssh: only letters, digits, dot, - and _ do. Change it there, then type dmc agent add with the new name: it says when to restart the controller", e.machine, e.machineIn)
	}
	program := filepath.ToSlash(e.program)
	if strings.ContainsAny(program, "\"\r\n") {
		return "", fmt.Errorf("the path of dmc, %q, does not fit into a configuration of ssh", program)
	}
	program = strings.ReplaceAll(program, "%", "%%")
	if strings.ContainsAny(program, " &()'") {
		program = `"` + program + `"`
	}
	to := "%h"
	if e.alias != e.machine || strings.ToLower(e.alias) != e.alias { // ssh makes the letters of %h small
		to = e.machine
	}
	lines := []string{"Host " + e.alias}
	if e.user != "" {
		user, err := quote("the account", e.user)
		if err != nil {
			return "", err
		}
		lines = append(lines, "  User "+user)
	}
	lines = append(lines, "  ProxyCommand "+program+" connect "+to, "  HostKeyAlias "+cmp.Or(e.known, e.alias))
	if e.key != "" {
		key := e.key[:len(e.key)-len(".pub")]
		if in, err := filepath.Rel(e.home, key); err == nil && filepath.IsLocal(in) {
			key = "~/" + in
		}
		key, err := quote("the path of the key", filepath.ToSlash(key))
		if err != nil {
			return "", err
		}
		lines = append(lines, "  IdentityFile "+key, "  IdentitiesOnly yes")
	}
	return strings.Join(append(lines, "  ServerAliveInterval 30", "  ForwardAgent no"), "\n"), nil
}

// hasEntry tells from what ssh -G says whether ssh knows more about an alias than its name.
func hasEntry(alias, says string) bool {
	name, proxied := "", false
	for line := range strings.Lines(says) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch key {
		case "hostname":
			name = value
		case "proxycommand", "proxyjump":
			proxied = proxied || value != "none"
		}
	}
	return proxied || name != "" && !strings.EqualFold(name, alias)
}

// first is the value that counts for ssh, from what ssh -G says. It has the names in small letters.
func first(says, name string) string {
	for line := range strings.Lines(says) {
		if key, value, _ := strings.Cut(strings.TrimSpace(line), " "); key == name {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// sameAccount tells whether two names can mean one account of a machine. Windows does not look at the size of the letters, and takes a name with its
// computer or its domain, and also without.
func sameAccount(kind, one, other string) bool {
	if kind != view.KindWindows {
		return one == other
	}
	parts := func(text string) (domain, name string) {
		if domain, name, ok := strings.Cut(text, `\`); ok {
			return domain, name
		}
		name, _, _ = strings.Cut(text, "@") // that domain has another form, so it is not compared
		return "", name
	}
	d1, n1 := parts(one)
	d2, n2 := parts(other)
	return strings.EqualFold(n1, n2) && (d1 == "" || d2 == "" || strings.EqualFold(d1, d2))
}

// leads tells from what ssh -G says whether ssh goes to a machine through its agent: with dmc connect and the name of that machine. Only then the
// computer that a test gets to is the one that has joined. self is the path of this program, which can have another name than dmc.
func leads(alias, machine, self, says string) bool {
	return machine != "" && ledTo(alias, self, says) == machine
}

// ledTo is the machine to which ssh goes through its agent, in the same way; empty: it goes elsewhere.
func ledTo(alias, self, says string) string {
	of := map[string]string{}
	for line := range strings.Lines(says) {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), " "); ok && of[key] == "" {
			of[key] = strings.TrimSpace(value)
		}
	}
	program, rest, _ := strings.Cut(of["proxycommand"], " ")
	if quoted, ok := strings.CutPrefix(of["proxycommand"], `"`); ok {
		program, rest, _ = strings.Cut(quoted, `"`)
	}
	program = strings.ReplaceAll(strings.ReplaceAll(program, "%%", "%"), `\`, "/")
	words := strings.Fields(rest)
	if len(words) != 2 || words[0] != "connect" {
		return ""
	}
	name := strings.NewReplacer("%h", of["hostname"], "%n", alias, "%k", of["hostkeyalias"]).Replace(strings.Trim(words[1], `"`))
	base := strings.TrimSuffix(strings.ToLower(program[strings.LastIndex(program, "/")+1:]), ".exe")
	if base != "dmc" && !strings.EqualFold(program, filepath.ToSlash(self)) {
		return ""
	}
	return name
}

// projects reads names with commas.
func projects(text string) (names []string) {
	for one := range strings.SplitSeq(text, ",") {
		if one = strings.TrimSpace(one); one != "" && !slices.Contains(names, one) {
			names = append(names, one)
		}
	}
	return names
}
