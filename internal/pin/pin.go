// Package pin decides who is at the other end of a connection between an agent and the door of the controller. Each side has one key
// and knows the fingerprint of the other; there is no name, no date and no authority behind it. A join code tells a new agent where
// the door is and which key it has.
//
// It uses only the standard library, because what a stranger sends arrives here first.
package pin

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"strings"
)

// Fingerprint names a public key: the SHA-256 of it, in the form that a certificate has it (SPKI). It is no secret.
type Fingerprint [sha256.Size]byte

const printPrefix = "sha256:"

func (f Fingerprint) String() string { return printPrefix + hex.EncodeToString(f[:]) }

// ParseFingerprint takes only what String writes, so that two that differ as texts are different.
func ParseFingerprint(s string) (Fingerprint, error) {
	var f Fingerprint
	digits, ok := strings.CutPrefix(s, printPrefix)
	if ok && len(digits) == hex.EncodedLen(len(f)) {
		if _, err := hex.Decode(f[:], []byte(digits)); err == nil && f.String() == s {
			return f, nil
		}
	}
	// It does not repeat the text: somebody may have put a join code there.
	return Fingerprint{}, errors.New("a fingerprint is " + printPrefix + " and 64 digits 0-9 a-f")
}

func fingerprint(public ed25519.PublicKey) (Fingerprint, error) {
	spki, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		return Fingerprint{}, err
	}
	return sha256.Sum256(spki), nil
}
