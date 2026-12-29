package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/door"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// Two computers behind one address install at the same time. The door gives the file to one of them; the line on the other ends without
// having started anything, and pasted again after that it works.
func TestInstallLineBesideAnotherDownload(t *testing.T) {
	good, kind, name := []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > words\n"), view.KindLinux, door.AgentLinux
	if runtime.GOOS == "windows" {
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		if good, err = os.ReadFile(self); err != nil {
			t.Fatal(err)
		}
		kind, name = view.KindWindows, door.AgentWindows
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	outside, err := net.Listen("tcp", "127.0.0.1:0")
	must(err)
	owner, err := net.Listen("tcp", "127.0.0.1:0")
	must(err)
	dir := filepath.Join(t.TempDir(), "door")
	must(os.MkdirAll(filepath.Join(dir, door.AgentsFolder), 0o700))
	must(os.WriteFile(filepath.Join(dir, door.AgentsFolder, name), good, 0o600))
	// The other computer takes a large file and reads nothing of it.
	other := map[string]string{door.AgentLinux: door.AgentWindows, door.AgentWindows: door.AgentLinux}[name]
	must(os.WriteFile(filepath.Join(dir, door.AgentsFolder, other), make([]byte, 64<<20), 0o600))
	d, err := door.New(door.Options{Folder: dir, Owner: owner, Address: outside.Addr().String(), Limits: door.DefaultLimits(), Log: func(string) {},
		Listen: func() (net.Listener, error) { return outside, nil }})
	must(err)
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() { d.Serve(ctx); close(ended) }()
	defer func() { stop(); <-ended }()

	sum := sha256.Sum256(good)
	line, err := invitation{kind: kind, address: outside.Addr().String(), hash: hex.EncodeToString(sum[:]), code: "dmc-join-1.AbC-_9"}.line()
	must(err)
	home := t.TempDir()
	path := os.Getenv("PATH")
	if kind == view.KindLinux {
		path = tools(t, "curl")
		if _, err := os.Lstat(filepath.Join(path, "wget")); err != nil { // the line goes on with it at once when curl has got nothing
			must(os.Symlink(filepath.Join(tools(t, "wget"), "wget"), filepath.Join(path, "wget")))
		}
	}
	paste := func() (words, said string) {
		shell := map[string]string{view.KindLinux: "sh", view.KindWindows: "cmd"}[kind]
		cmd := exec.Command(shell)
		cmd.Dir = home
		cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "HOMEDRIVE="+filepath.VolumeName(home), "HOMEPATH="+strings.TrimPrefix(home, filepath.VolumeName(home)),
			"LOCALAPPDATA="+home, "APPDATA="+home, "PATH="+path)
		cmd.Stdin = strings.NewReader(line + "\n")
		out, _ := cmd.CombinedOutput()
		b, _ := os.ReadFile(filepath.Join(home, "words"))
		return strings.TrimSpace(string(b)), string(out)
	}

	first, err := net.Dial("tcp", outside.Addr().String())
	must(err)
	defer first.Close()
	fmt.Fprintf(first, "GET /%s HTTP/1.1\r\n\r\n", map[string]string{door.AgentLinux: "l", door.AgentWindows: "w"}[other])
	_, err = io.ReadFull(first, make([]byte, 100))
	must(err)
	words, said := paste()
	if words != "" || kind == view.KindWindows && !strings.Contains(said, "429") {
		t.Errorf("beside another download it has started %q\n%s", words, said)
	}
	t.Logf("beside another download:\n%s", said)

	first.Close() // cut in the middle, without a word
	for end := time.Now().Add(20 * time.Second); words == "" && time.Now().Before(end); {
		words, said = paste()
	}
	if words != "install\n--join\ndmc-join-1.AbC-_9" {
		t.Errorf("after the other download it has started %q\n%s", words, said)
	}
}
