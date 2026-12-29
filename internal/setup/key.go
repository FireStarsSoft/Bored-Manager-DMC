package setup

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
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
	for line := range bytes.Lines(file) {
		if f := strings.Fields(string(line)); len(f) > 0 && !strings.HasPrefix(f[0], "#") && slices.Contains(f, k.text) {
			return true
		}
	}
	return false
}

// add returns the text with the key at its end.
func (k PublicKey) add(file []byte) string {
	if n := len(file); n > 0 && file[n-1] != '\n' {
		return "\n" + k.line()
	}
	return k.line()
}
