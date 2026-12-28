package pin

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

// Secret is what a new agent shows to the door, once. However it is printed, it does not come out.
type Secret [16]byte

func (Secret) Format(f fmt.State, _ rune) { io.WriteString(f, "(secret)") }

// MarshalText refuses, and with it JSON: who sends a secret says so and writes the text himself.
func (Secret) MarshalText() ([]byte, error) {
	return nil, errors.New("the secret of a join code is not written out on its own")
}

// Text is how a secret goes to the door, inside the connection and only there: base64url without padding, 22 characters.
func (s Secret) Text() string { return codeText.EncodeToString(s[:]) }

// ParseSecret takes only what Text writes. Its error does not repeat the text.
func ParseSecret(text string) (s Secret, _ error) {
	// The decoder skips the ends of lines, so the length alone does not say that there are none.
	if len(text) == codeText.EncodedLen(len(s)) && !strings.ContainsFunc(text, notInCode) {
		if b, err := codeText.DecodeString(text); err == nil {
			copy(s[:], b)
			return s, nil
		}
	}
	return Secret{}, errors.New("this is not the secret of a join code")
}

// Hash is what may be kept of a secret: the SHA-256 of its 16 bytes, written like a fingerprint. The door knows an open code by it, and an
// agent the code that it has joined with. Nobody finds 128 random bits by trying, so it needs nothing against that.
func (s Secret) Hash() string { return Fingerprint(sha256.Sum256(s[:])).String() }

// Join is what a join code says.
type Join struct {
	Address string // of the door: host:port
	Door    Fingerprint
	Secret  Secret
}

// A code is codeStart, the version, a dot, and in base64url without padding: the address, the fingerprint of the door, the secret, and
// a CRC-32 (IEEE, the highest byte first) of the version with all before it, and of those three. The address comes first and needs no
// length, because the others have a fixed one.
//
// The sum is there for mistakes, not for somebody who wants to deceive: he could make a code of his own. A CRC sees each change
// within 32 bits in a row, so one wrong character or two that changed places never pass.
const (
	codeStart   = "dmc-join-"
	codeVersion = "1"
	codeTail    = len(Fingerprint{}) + len(Secret{}) + crc32.Size
)

const (
	mostName    = 253 // of a host, as DNS has it
	mostAddress = mostName + len(":65535")
)

// Strict: the last character may have bits that mean nothing, and they must be zero.
var codeText = base64.RawURLEncoding.Strict()

var errMistyped = errors.New("a character of the join code is wrong or is missing. Copy the whole code again")

// NewJoin makes a code with a new secret.
func NewJoin(address string, door Fingerprint) (Join, error) {
	if !validAddress(address) {
		return Join{}, fmt.Errorf("%q is not the address of a door. Write it as 192.0.2.10:7443, [2001:db8::10]:7443 or name:7443", address)
	}
	j := Join{Address: address, Door: door}
	rand.Read(j.Secret[:]) // it never fails
	return j, nil
}

// Code writes the join code. Whoever sees it can join in the place of the new machine as long as it is valid.
func (j Join) Code() string {
	b := append([]byte(j.Address), j.Door[:]...)
	b = append(b, j.Secret[:]...)
	b = binary.BigEndian.AppendUint32(b, sum(b))
	return codeStart + codeVersion + "." + codeText.EncodeToString(b)
}

func sum(b []byte) uint32 {
	return crc32.Update(crc32.ChecksumIEEE([]byte(codeStart+codeVersion+".")), crc32.IEEETable, b)
}

// ReadJoin finds the code in a text: the code alone, or the whole line that installs an agent. Its errors do not repeat the text.
func ReadJoin(text string) (Join, error) {
	_, rest, ok := strings.Cut(text, codeStart)
	if !ok {
		return Join{}, errors.New("there is no join code in this text. It begins with " + codeStart + codeVersion + ".")
	}
	body := strings.TrimLeft(rest, "0123456789")
	version := rest[:len(rest)-len(body)]
	body, ok = strings.CutPrefix(body, ".")
	if !ok || version == "" {
		return Join{}, errMistyped
	}
	if version != codeVersion {
		return Join{}, errors.New("this code needs a newer dmc-agent")
	}
	if end := strings.IndexFunc(body, notInCode); end >= 0 {
		body = body[:end]
	}
	if len(body) > codeText.EncodedLen(mostAddress+codeTail) {
		return Join{}, errors.New("the join code is too long. Copy it again, without what stands behind it")
	}
	b, err := codeText.DecodeString(body)
	if err != nil || len(b) < codeTail { // the error would name a character
		return Join{}, errMistyped
	}
	b, check := b[:len(b)-crc32.Size], b[len(b)-crc32.Size:]
	if binary.BigEndian.Uint32(check) != sum(b) {
		return Join{}, errMistyped
	}
	var j Join
	b, secret := b[:len(b)-len(j.Secret)], b[len(b)-len(j.Secret):]
	b, door := b[:len(b)-len(j.Door)], b[len(b)-len(j.Door):]
	copy(j.Secret[:], secret)
	copy(j.Door[:], door)
	if j.Address = string(b); !validAddress(j.Address) {
		return Join{}, errors.New("the address in the join code is not one of a door")
	}
	return j, nil
}

func notInCode(r rune) bool {
	return !('a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' || r == '-' || r == '_')
}

// validAddress accepts one address that another machine can dial: a name, IPv4, or IPv6 in brackets, each with a port in numbers. An
// agent writes it into a file, so nothing else may be in it.
func validAddress(s string) bool {
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		return false
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 || strconv.FormatUint(n, 10) != port {
		return false
	}
	if a, err := netip.ParseAddr(host); err == nil {
		// A zone is the name of a network card on one machine.
		return !a.IsUnspecified() && a.Zone() == "" && net.JoinHostPort(host, port) == s
	}
	return validName(host) && host+":"+port == s
}

func validName(s string) bool {
	if len(s) > mostName {
		return false
	}
	labels := strings.Split(s, ".")
	for _, l := range labels {
		// An underscore is in no name of DNS for a host, but Windows allows one in that of a computer.
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' || strings.ContainsFunc(l, notInCode) {
			return false
		}
	}
	// 192.0.2.300 is a mistake and not a name.
	return strings.Trim(labels[len(labels)-1], "0123456789") != ""
}
