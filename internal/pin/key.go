package pin

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

// Key is the key of this side. However it is printed, only its fingerprint comes out.
type Key struct{ *material }

// material is behind a pointer, so that a value with a Key in it that somebody prints shows an address here.
type material struct {
	secret ed25519.PrivateKey
	print  Fingerprint
	cert   tls.Certificate
}

// Fingerprint is what the other side has to know.
func (k Key) Fingerprint() Fingerprint { return k.print }

func (k Key) Format(f fmt.State, _ rune) { io.WriteString(f, "key "+k.print.String()) }

// NewKey makes a key that is only in memory.
func NewKey() (Key, error) {
	_, secret, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return Key{}, err
	}
	return keyOf(secret)
}

func keyOf(secret ed25519.PrivateKey) (Key, error) {
	f, err := fingerprint(secret.Public().(ed25519.PublicKey))
	if err != nil {
		return Key{}, err
	}
	cert, err := certificate(secret)
	if err != nil {
		return Key{}, err
	}
	return Key{&material{secret, f, cert}}, nil
}

// certificate wraps the key in what TLS wants to see. Nobody reads more of it than the key; the dates say that it never ends.
func certificate(k crypto.Signer) (tls.Certificate, error) {
	c := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Unix(0, 0),
		NotAfter:     time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC),
	}
	der, err := x509.CreateCertificate(rand.Reader, c, c, k.Public(), k)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: k}, err
}

// OpenKey reads the key in a file, and makes the file and its folder when there is none. A file that is damaged, or that others can
// open, is an error and stays as it is: with another key this side would be a stranger to all that know it.
func OpenKey(path string) (Key, error) {
	k, err := load(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return k, err
	}
	if err := create(path); err != nil && !errors.Is(err, fs.ErrExist) { // there: another start was faster, and its key counts
		return Key{}, fmt.Errorf("cannot make the key %s: %w", path, err)
	}
	return load(path) // it also tells whether the disk has taken the rights
}

// mostKey is far above what a file with a key has.
const mostKey = 4096

func load(path string) (Key, error) {
	f, err := os.Open(path)
	if err != nil {
		return Key{}, err // it names the path
	}
	defer f.Close()
	i, err := f.Stat()
	if err != nil {
		return Key{}, err
	}
	if !i.Mode().IsRegular() {
		return Key{}, fmt.Errorf("%s has to be a file with a key", path)
	}
	if err := private(path, f, i); err != nil {
		return Key{}, err
	}
	text, err := io.ReadAll(io.LimitReader(f, mostKey))
	if err != nil {
		return Key{}, err
	}
	k, ok := decode(text)
	if !ok {
		return Key{}, fmt.Errorf("the key %s is damaged. Put back a copy of it; or remove it for a new key, and join again whoever knew the old one", path)
	}
	return k, nil
}

// encode writes the fingerprint and below it the key as other programs write one too (PKCS #8 in PEM). They skip the first line. Here
// it shows whether a character of the key has changed: without it that would only be another key, which nobody knows.
func encode(k Key) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(k.secret)
	if err != nil {
		return nil, err
	}
	return append([]byte(k.print.String()+"\n"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})...), nil
}

// decode takes what encode writes, with any white space between the words. It does not say what is wrong, because the errors of the
// parsers may repeat what they have read.
func decode(text []byte) (Key, bool) {
	block, _ := pem.Decode(text)
	if block == nil {
		return Key{}, false
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	secret, ok := parsed.(ed25519.PrivateKey)
	if err != nil || !ok {
		return Key{}, false
	}
	k, err := keyOf(secret)
	if err != nil {
		return Key{}, false
	}
	want, err := encode(k)
	return k, err == nil && bytes.Equal(bytes.Join(bytes.Fields(text), nil), bytes.Join(bytes.Fields(want), nil))
}

// create puts a new key at path, or returns fs.ErrExist. The file gets its name when it is whole and on the disk: after a power cut
// there is a key or none, never a part of one.
func create(path string) error {
	k, err := NewKey()
	if err != nil {
		return err
	}
	text, err := encode(k)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	half := path + "." + rand.Text() + ".tmp"
	f, err := createPrivate(half)
	if err != nil {
		return err
	}
	_, err = f.Write(text)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err == nil {
		err = rename(half, path)
	}
	if err != nil {
		_ = os.Remove(half) // nobody knows this key, so one that stays does no harm
	}
	return err
}
