package setup

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// release is a version of the OpenSSH that Microsoft makes. Its hash stands here, so nothing else is ever unpacked, whoever answers.
type release struct {
	version string // as Microsoft calls it, also in the address of the file
	from    string
	file    string
	sum     string // SHA-256
	inside  string // the folder in the archive
}

var openSSH = release{
	version: "10.4.0.0p1-Preview",
	sum:     "b67ff8becd203502190ec42ac7787c24c2cd3325ed7700485fe7a1c83d2a7957",
	from:    "https://github.com/PowerShell/Win32-OpenSSH/releases/download",
	file:    "OpenSSH-Win64.zip",
	inside:  "OpenSSH-Win64",
}

func (r release) url() string { return r.from + "/" + r.version + "/" + r.file }

// serverPrograms are those without which no session works.
var serverPrograms = []string{"sshd.exe", "sshd-session.exe", "sshd-auth.exe", "sftp-server.exe", "ssh-keygen.exe", "libcrypto.dll"}

// mostArchive is far above what the archive has, in it and unpacked.
const mostArchive = 256 << 20

// fetch reads the archive to its end and looks at its hash before anything else is done with it.
func (r release) fetch(from io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(from, mostArchive))
	if err != nil {
		return nil, fmt.Errorf("the download of OpenSSH broke off: %w", err)
	}
	if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != r.sum {
		return nil, fmt.Errorf("what came from %s is not OpenSSH %s: its SHA-256 is another one. Nothing of it was used", r.url(), r.version)
	}
	return b, nil
}

// unpack puts the files of the archive into a new folder.
func (r release) unpack(archive []byte, to string) error {
	z, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return err
	}
	for _, f := range z.File {
		name, ok := strings.CutPrefix(f.Name, r.inside+"/")
		if !ok || name == "" || strings.HasSuffix(name, "/") {
			continue
		}
		if !filepath.IsLocal(filepath.FromSlash(name)) {
			return fmt.Errorf("the archive has a file outside its folder: %q", f.Name)
		}
		if err := unpackOne(f, filepath.Join(to, filepath.FromSlash(name))); err != nil {
			return err
		}
	}
	return nil
}

func unpackOne(f *zip.File, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	in, err := f.Open()
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, io.LimitReader(in, mostArchive)); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// serverConfig is the configuration of the SSH server for jobs. It listens only on this computer itself, takes only keys, and carries nothing
// but sessions. The agent brings every session, so all come from one address: a penalty for that would hit everybody.
func serverConfig(port int64, hostKey, keys, sftp string) string {
	path := func(p string) string { return `"` + filepath.ToSlash(p) + `"` }
	return fmt.Sprintf(`# Written by dmc-agent install.
Port %d
ListenAddress 127.0.0.1
HostKey %s
PidFile none
AuthorizedKeysFile %s
AuthenticationMethods publickey
PasswordAuthentication no
AllowTcpForwarding no
AllowAgentForwarding no
PerSourcePenalties no
LoginGraceTime 20
ClientAliveInterval 15
ClientAliveCountMax 3
Subsystem sftp %s
`, port, path(hostKey), strings.ReplaceAll(path(keys), "%", "%%"), path(sftp))
}

// configPort finds the port in a configuration that serverConfig has written, or 0.
func configPort(text string) (port int64) {
	for line := range strings.Lines(text) {
		if n, _ := fmt.Sscanf(line, "Port %d", &port); n == 1 {
			return port
		}
	}
	return 0
}
