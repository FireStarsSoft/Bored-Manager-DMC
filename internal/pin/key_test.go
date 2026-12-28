package pin

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestFingerprint(t *testing.T) {
	k := newKey(t)
	spki, err := x509.MarshalPKIXPublicKey(k.secret.Public())
	must(t, err)
	sum := sha256.Sum256(spki)
	text := "sha256:" + hex.EncodeToString(sum[:])
	if got := k.Fingerprint().String(); got != text {
		t.Errorf("got %s, want %s", got, text)
	}
	if got, err := ParseFingerprint(text); err != nil || got != k.Fingerprint() {
		t.Errorf("read as %v, %v", got, err)
	}
	for _, wrong := range []string{"", "sha256:", text[7:], text[:70], text + "0", " " + text, "SHA256:" + text[7:], "sha256:" + strings.Repeat("A", 64), "sha256:" + strings.Repeat("g", 64)} {
		if _, err := ParseFingerprint(wrong); err == nil {
			t.Errorf("%q was taken for a fingerprint", wrong)
		}
	}
}

func TestAKeyIsMadeOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dmc-agent", "key")
	first, err := OpenKey(path)
	must(t, err)
	before, err := os.ReadFile(path)
	must(t, err)
	again, err := OpenKey(path)
	must(t, err)
	after, err := os.ReadFile(path)
	must(t, err)
	if first.Fingerprint() != again.Fingerprint() || !bytes.Equal(before, after) {
		t.Error("the second time it is another key")
	}
	onlyFile(t, path)
}

// Two starts in the same moment: both have the key that stays.
func TestTwoMakeAKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	var keys [8]Key
	var wg sync.WaitGroup
	for i := range keys {
		wg.Go(func() {
			var err error
			if keys[i], err = OpenKey(path); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	for _, k := range keys {
		if k.Fingerprint() != keys[0].Fingerprint() {
			t.Error("two have different keys")
		}
	}
	onlyFile(t, path)
}

func onlyFile(t *testing.T, path string) {
	t.Helper()
	files, err := os.ReadDir(filepath.Dir(path))
	must(t, err)
	if len(files) != 1 {
		t.Errorf("beside the key there is more: %v", files)
	}
}

func TestADamagedKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	k, err := OpenKey(path)
	must(t, err)
	whole, err := os.ReadFile(path)
	must(t, err)
	body, _ := pem.Decode(whole)
	if body == nil {
		t.Fatal("the file has no PEM block")
	}
	half := bytes.IndexByte(whole, '\n') + 1 // where the block begins
	line := strings.Split(string(whole), "\n")[2]

	flip := func(i int) []byte {
		b := bytes.Clone(whole)
		b[i] ^= 1
		return b
	}
	// In the block, the last characters of the base64 are the end of the secret itself.
	inSecret := bytes.Index(whole, []byte(line)) + len(line) - 6
	x := newKey(t)
	strange, err := encode(x)
	must(t, err)
	for name, text := range map[string][]byte{
		"empty":                     {},
		"half of it":                whole[:len(whole)/2],
		"only zeros":                make([]byte, len(whole)),
		"another character":         flip(inSecret),
		"another fingerprint":       flip(10),
		"no fingerprint":            whole[half:],
		"the key of somebody else":  append(bytes.Clone(whole[:half]), strange[bytes.IndexByte(strange, '\n')+1:]...),
		"two keys":                  append(bytes.Clone(whole), strange...),
		"something else, very long": bytes.Repeat([]byte("x"), 1<<20),
	} {
		must(t, os.WriteFile(path, text, 0o600))
		_, err := OpenKey(path)
		if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "damaged") {
			t.Errorf("%s: %v", name, err)
			continue
		}
		quiet(t, strings.ReplaceAll(err.Error(), path, ""), line)
		if now, err := os.ReadFile(path); err != nil || !bytes.Equal(now, text) {
			t.Errorf("%s: the file was changed (%v)", name, err)
		}
	}

	// It is damaged and not missing, so it is still the key as soon as it is put back. An editor may have changed the ends of the lines.
	must(t, os.WriteFile(path, bytes.ReplaceAll(whole, []byte("\n"), []byte("\r\n")), 0o600))
	if back, err := OpenKey(path); err != nil || back.Fingerprint() != k.Fingerprint() {
		t.Errorf("put back: %v", err)
	}
}

// The file is one that other programs read too, below the line with the fingerprint.
func TestTheFormOfAKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	k, err := OpenKey(path)
	must(t, err)
	text, err := os.ReadFile(path)
	must(t, err)
	if first, _, _ := strings.Cut(string(text), "\n"); first != k.Fingerprint().String() {
		t.Errorf("the first line is %q", first)
	}
	block, _ := pem.Decode(text)
	if block == nil || block.Type != "PRIVATE KEY" {
		t.Fatal("no PEM block of a private key")
	}
	if got, err := x509.ParsePKCS8PrivateKey(block.Bytes); err != nil || !k.secret.Equal(got.(ed25519.PrivateKey)) {
		t.Errorf("another key is in the file (%v)", err)
	}
}

func TestAKeyThatIsNoFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	must(t, os.Mkdir(path, 0o700))
	if _, err := OpenKey(path); err == nil || !strings.Contains(err.Error(), path) {
		t.Errorf("a folder: %v", err)
	}
}
