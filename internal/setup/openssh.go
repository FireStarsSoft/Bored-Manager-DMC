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
	"regexp"
	"strings"
)

// release is a version of the OpenSSH that Microsoft makes. Its hash stands here, so nothing else is ever unpacked, whoever answers.
type release struct {
	version string // as Microsoft calls it, also in the address of the file
	from    string
	file    string
	sum     string            // SHA-256
	inside  string            // the folder in the archive
	sums    map[string]string // SHA-256 of each of serverPrograms
}

var openSSH = release{
	version: "10.4.0.0p1-Preview",
	sum:     "b67ff8becd203502190ec42ac7787c24c2cd3325ed7700485fe7a1c83d2a7957",
	from:    "https://github.com/PowerShell/Win32-OpenSSH/releases/download",
	file:    "OpenSSH-Win64.zip",
	inside:  "OpenSSH-Win64",
	sums: map[string]string{
		"sshd.exe":         "00d61610a0965b42cc9a9cd401dae8983fe77d5394697f074d776bb68ce6ff0a",
		"sshd-session.exe": "c4c664eac726e23d82f6ff0039298b8f04457f38a7527669f10e2ae067268a1f",
		"sshd-auth.exe":    "6f1e5e4e8f245fa2f2884429ac26c458e3c6e102fa95b8ae629185688e49ba56",
		"sftp-server.exe":  "5f5df08dfa1fb659d0f6eb96f0f942c2bd0852670ba79ff9107578142568e2cf",
		"ssh-keygen.exe":   "a7370caccfe212af57f10f0b87e366a8977139dc08146106d2b80d1433b85b38",
		"libcrypto.dll":    "b4cbfd202d52ec0f094bfa328414c74b05b51234df95d2eb42e5fdb47160c9b5",
	},
}

func (r release) url() string { return r.from + "/" + r.version + "/" + r.file }

// serverPrograms are those without which no session works.
var serverPrograms = []string{"sshd.exe", "sshd-session.exe", "sshd-auth.exe", "sftp-server.exe", "ssh-keygen.exe", "libcrypto.dll"}

// releaseFolder is a folder with the programs of a release, of whatever version: the one in use, one that is unpacked just now, and one that was
// moved out of the way. The archive itself calls its folder otherwise, and so does whoever unpacks one by hand.
var releaseFolder = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+p[0-9]+(-[a-zA-Z]+)?(\.new|\.broken-[0-9]+)?$`)

// releaseFiles are the names of all that the archive has, in the folder of dmc-agent, see ownFiles.
var releaseFiles = []string{
	"openssh/<release>/ssh.exe", "openssh/<release>/ssh-add.exe", "openssh/<release>/ssh-agent.exe", "openssh/<release>/ssh-keygen.exe", "openssh/<release>/ssh-keyscan.exe",
	"openssh/<release>/ssh-pkcs11-helper.exe", "openssh/<release>/ssh-shellhost.exe", "openssh/<release>/ssh-sk-helper.exe",
	"openssh/<release>/sshd.exe", "openssh/<release>/sshd-auth.exe", "openssh/<release>/sshd-session.exe",
	"openssh/<release>/sftp.exe", "openssh/<release>/sftp-server.exe", "openssh/<release>/scp.exe", "openssh/<release>/libcrypto.dll",
	"openssh/<release>/fixhostfilepermissions.ps1", "openssh/<release>/fixuserfilepermissions.ps1", "openssh/<release>/install-sshd.ps1", "openssh/<release>/uninstall-sshd.ps1",
	"openssh/<release>/opensshutils.psd1", "openssh/<release>/opensshutils.psm1", "openssh/<release>/license.txt", "openssh/<release>/notice.txt",
	"openssh/<release>/moduli", "openssh/<release>/openssh-events.man", "openssh/<release>/sshd_config_default",
	"openssh/<release>/_manifest/spdx_[0-9]*/bsi.cose", "openssh/<release>/_manifest/spdx_[0-9]*/bsi.json",
	"openssh/<release>/_manifest/spdx_[0-9]*/manifest.cat", "openssh/<release>/_manifest/spdx_[0-9]*/manifest.spdx.cose",
	"openssh/<release>/_manifest/spdx_[0-9]*/manifest.spdx.json", "openssh/<release>/_manifest/spdx_[0-9]*/manifest.spdx.json.sha256",
	"openssh/<release>/_manifest/spdx_[0-9]*/esrpclientlogs[0-9]*.json",
}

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
DisableForwarding yes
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
