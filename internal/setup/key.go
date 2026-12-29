package setup

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// PublicKey is a public key of SSH, as it stands in a line of authorized_keys. It is no secret.
type PublicKey struct {
	kind string // such as ssh-ed25519
	text string // base64
	blob []byte
}

// keyKinds are those that ssh-keygen makes today, without the domain that the last two have behind an @.
var keyKinds = []string{"ssh-ed25519", "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521", "ssh-rsa",
	"sk-ssh-ed25519", "sk-ecdsa-sha2-nistp256"}

// mark ends the line that is written, so that somebody who sees it later knows whose it is.
const mark = "dmc-jobs"

// ReadKey takes the part of a public key that is in base64, or the whole line of a .pub file. Its error does not repeat the text: somebody may
// have taken the wrong file.
func ReadKey(text string) (PublicKey, error) {
	for _, word := range strings.Fields(text) {
		if !strings.HasPrefix(word, "AAAA") { // the length of the first word in it, which is short
			continue
		}
		b, err := base64.StdEncoding.Strict().DecodeString(word)
		if err != nil {
			break
		}
		var kind string
		n := 0
		for rest := b; len(rest) > 0; n++ { // words, each with its length before it, up to the end: a key that lost its tail has none
			if len(rest) < 4 {
				n = 0
				break
			}
			size := binary.BigEndian.Uint32(rest)
			if rest = rest[4:]; uint64(size) > uint64(len(rest)) {
				n = 0
				break
			}
			if n == 0 {
				kind = string(rest[:size])
			}
			rest = rest[size:]
		}
		if name, _, _ := strings.Cut(kind, "@"); n >= 2 && slices.Contains(keyKinds, name) && (name == kind || strings.HasPrefix(name, "sk-")) {
			return PublicKey{kind, word, b}, nil
		}
		break
	}
	return PublicKey{}, errors.New("--jobs takes a public SSH key: the long word in a .pub file, which begins with AAAA. Copy the whole line again from your PC")
}

// Fingerprint is written as ssh shows it.
func (k PublicKey) Fingerprint() string {
	sum := sha256.Sum256(k.blob)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// line is what authorized_keys gets.
func (k PublicKey) line() string { return k.kind + " " + k.text + " " + mark + "\n" }

// in tells whether the text of an authorized_keys has the key.
func (k PublicKey) in(file []byte) bool {
	n := 0
	for line := range bytes.Lines(file) {
		n++
		text, spoilt := asRead(line, n)
		if f := strings.Fields(text); !spoilt && len(f) > 0 && !strings.HasPrefix(f[0], "#") && slices.Contains(f, k.text) {
			return true
		}
	}
	return false
}

// asRead is the line with this number as the SSH server reads it. That of Windows passes over the byte order mark that an editor can have put before
// the first one. Everywhere else such a mark is a part of the line, and spoils it.
func asRead(line []byte, number int) (text string, spoilt bool) {
	text, marked := strings.CutPrefix(string(line), "\ufeff")
	return strings.TrimSpace(text), marked && !(skipsMark && number == 1)
}

// mostComment is how much of a comment is shown, and mostOthers how many keys, where nothing happens to them.
const (
	mostComment = 60
	mostOthers  = 10
)

// others are the keys in an authorized_keys beside this one, one for each line, as it is shown, and rest is the file without these lines. A line
// that cannot be read here is one too: sshd may know more. No two are the same. The comments are the text of somebody else.
func (k PublicKey) others(file []byte) (list []string, rest []byte) {
	quoted := func(text string) string { return `"` + view.Clean(text, mostComment) + `"` }
	n := 0
	for line := range bytes.Lines(file) {
		n++
		text, spoilt := asRead(line, n)
		options, blob, comment := readLine(text)
		if spoilt {
			blob = nil
		}
		if text == "" || text[0] == '#' || blob != nil && bytes.Equal(blob, k.blob) {
			rest = append(rest, line...)
			continue
		}
		says := fmt.Sprintf("line %d, which cannot be read here: %s", n, quoted(text))
		if spoilt {
			says = fmt.Sprintf("line %d, which cannot be read because of the byte order mark before it: %s", n, quoted(text))
		}
		if blob != nil {
			if says = (PublicKey{blob: blob}).Fingerprint(); comment == "" {
				says += " without a comment"
			} else {
				says += " " + quoted(comment)
			}
			if strings.Contains(strings.ToLower(options), "cert-authority") {
				says += ", and every key that it has signed"
			}
		}
		if slices.Contains(list, says) {
			says += fmt.Sprintf(", again in line %d", n)
		}
		list = append(list, says)
	}
	return list, rest
}

// readLine takes a line of an authorized_keys apart. blob is nil when there is no key in it.
func readLine(text string) (options string, blob []byte, comment string) {
	key := func(text string) bool {
		kind, rest, _ := strings.Cut(text, " ")
		word, more, _ := strings.Cut(strings.TrimSpace(rest), " ")
		b, err := base64.StdEncoding.DecodeString(word)
		if err != nil || len(b) < 4 || uint64(binary.BigEndian.Uint32(b)) != uint64(len(kind)) || !bytes.HasPrefix(b[4:], []byte(kind)) {
			return false
		}
		blob, comment = b, strings.TrimSpace(more)
		return true
	}
	text = strings.ReplaceAll(text, "\t", " ")
	if key(text) {
		return "", blob, comment
	}
	quoted := false // options come first, and have spaces only between quotes
	for i := 0; i < len(text); i++ {
		switch c := text[i]; {
		case c == '\\' && i+1 < len(text) && text[i+1] == '"':
			i++
		case c == '"':
			quoted = !quoted
		case c == ' ' && !quoted:
			key(strings.TrimSpace(text[i:]))
			return text[:i], blob, comment
		}
	}
	return "", nil, ""
}

// count says how many other keys there are.
func count(others []string) string {
	if len(others) == 1 {
		return "1 other key"
	}
	return fmt.Sprintf("%d other keys", len(others))
}

// shown are the others, one in a line, and at most so many of them.
func shown(others []string, most int) (lines []string) {
	for i, text := range others {
		if i == most {
			return append(lines, fmt.Sprintf("  and %d more", len(others)-i))
		}
		lines = append(lines, "  "+text)
	}
	return lines
}

// already is what the question for a key says of the others in the file.
func already(others []string) []string {
	if len(others) == 0 {
		return nil
	}
	return append([]string{count(others) + " may sign in here already:"}, shown(others, mostOthers)...)
}

// add returns the text with the key at its end.
func (k PublicKey) add(file []byte) string {
	if n := len(file); n > 0 && file[n-1] != '\n' {
		return "\n" + k.line()
	}
	return k.line()
}
