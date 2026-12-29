package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// programs is a folder of this computer with the files of a release, under their names there.
type programs string

const sumsFile = "SHA256SUMS"

// digest is one of them, with its hash.
type digest struct {
	path string
	sum  string // SHA-256, 64 small digits
}

// sums reads the list of the hashes.
func (p programs) sums() (map[string]string, error) {
	path := filepath.Join(string(p), sumsFile)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("there is no %s. Put the files of a release into that folder: dmc-agent-windows-amd64.exe, dmc-agent-linux-amd64 and %s. Or name the folder that has them with --from", path, sumsFile)
	}
	if err != nil {
		return nil, err
	}
	of := map[string]string{}
	for line := range strings.Lines(string(b)) {
		sum, name, ok := strings.Cut(strings.TrimSpace(line), " ")
		if sum = strings.ToLower(sum); ok && hexHash.MatchString(sum) {
			of[strings.TrimPrefix(strings.TrimSpace(name), "*")] = sum
		}
	}
	return of, nil
}

// find returns the dmc-agent for a system. One that is not as the list says is not taken: it can be only a part of it.
func (p programs) find(system, arch string) (*digest, error) {
	of, err := p.sums()
	if err != nil {
		return nil, err
	}
	name := "dmc-agent-" + system + "-" + arch
	if system == "windows" {
		name += ".exe"
	}
	path, err := filepath.Abs(filepath.Join(string(p), name))
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("there is no %s here", path)
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	d := &digest{path: path}
	if _, err := io.Copy(h, f); err != nil {
		return nil, err
	}
	d.sum = hex.EncodeToString(h.Sum(nil))
	switch of[name] {
	case d.sum:
		return d, nil
	case "":
		return nil, fmt.Errorf("%s does not name %s", filepath.Join(string(p), sumsFile), name)
	}
	return nil, fmt.Errorf("%s is not the file that %s beside it names. Copy both again", path, sumsFile)
}
