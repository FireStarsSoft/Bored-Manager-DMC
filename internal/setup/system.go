package setup

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// RealSystem is the one of this computer.
func RealSystem() System {
	return System{Refuse: RefuseRights, Run: run, Show: show, Get: get, Start: startApart}
}

// runMost is how long a command that only asks or switches something may take. An update waits for the door in it.
const runMost = 10 * time.Minute

// run runs a command that a Ctrl-C does not reach: ctx ends it, and what is undone after the first Ctrl-C has to outlive a second one.
func run(ctx context.Context, name string, args ...string) (string, error) {
	ctx, stop := context.WithTimeout(ctx, runMost)
	defer stop()
	c := exec.CommandContext(ctx, name, args...)
	c.Env = environment()
	c.SysProcAttr = ownGroup()
	c.WaitDelay = time.Second
	out, err := c.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s: %w%s", name, err, said(out))
	}
	return string(out), nil
}

// said is what a command has printed, behind its error.
func said(out []byte) string {
	if text := strings.TrimSpace(string(bytes.ToValidUTF8(out, []byte("?")))); text != "" {
		return ": " + view.Clean(text, 300)
	}
	return ""
}

func show(ctx context.Context, name string, args ...string) error {
	c := exec.CommandContext(ctx, name, args...)
	c.Env = environment()
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := c.Run(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// getMost is how long a download may take.
const getMost = 10 * time.Minute

func get(ctx context.Context, url string) (io.ReadCloser, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	a, err := (&http.Client{Timeout: getMost}).Do(r)
	if err != nil {
		return nil, err
	}
	if a.StatusCode != http.StatusOK {
		a.Body.Close()
		return nil, fmt.Errorf("%s: %s", url, a.Status)
	}
	return a.Body, nil
}

// greets tells whether an SSH server answers at a port of this computer.
func greets(port int64) bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.FormatInt(port, 10)), time.Second)
	if err != nil {
		return false
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	line, _ := bufio.NewReader(io.LimitReader(c, 256)).ReadString('\n')
	return strings.HasPrefix(line, "SSH-2.0-")
}

// hostKey is the fingerprint of a public key file, as ssh shows it to who comes for the first time.
func hostKey(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	k, err := ReadKey(string(b))
	if err != nil {
		return ""
	}
	return k.Fingerprint()
}
