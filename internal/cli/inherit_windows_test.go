package cli

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
)

const inheritTest = "DMC_TEST_INHERIT" // the file for what TestInTheMiddle has seen

// The real ssh of Windows starts dmc as its ProxyCommand and leaves it the variable that would stop an ssh further down. This also fails when
// that ssh gives the variable another name one day. What becomes of a connection needs a server, and no test has one.
func TestWhatSSHLeaves(t *testing.T) {
	ssh, err := link.SSH()
	if err != nil {
		t.Skip(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	seen := filepath.Join(t.TempDir(), "seen")
	ctx, stop := context.WithTimeout(t.Context(), 30*time.Second)
	defer stop()
	c := exec.CommandContext(ctx, ssh, "-F", "none", "-o", "IdentityFile=none", "-o", "BatchMode=yes", "-o", "ConnectTimeout=20",
		"-o", `ProxyCommand="`+filepath.ToSlash(self)+`" -test.run=^TestInTheMiddle$`, "win-2")
	c.Env = append(os.Environ(), inheritTest+"="+seen)
	said, _ := c.CombinedOutput() // it always fails: there is no server
	b, err := os.ReadFile(seen)
	if err != nil {
		t.Fatalf("ssh has not started its ProxyCommand: %v\n%s", err, said)
	}
	const name = "_POSIX_FD_STATE"
	before, after, _ := strings.Cut(string(b), "\n")
	if !strings.Contains(before, name) {
		t.Errorf("ssh leaves no variable with %s any more: %s", name, before)
	}
	if strings.Contains(after, name) {
		t.Errorf("dmc hands it on: %s", after)
	}
}

// TestInTheMiddle is dmc as the ProxyCommand of TestWhatSSHLeaves. It writes the names of its variables before and after the start of dmc.
func TestInTheMiddle(t *testing.T) {
	seen := os.Getenv(inheritTest)
	if seen == "" {
		t.Skip("only for TestWhatSSHLeaves")
	}
	names := func() string {
		var all []string
		for _, v := range os.Environ() {
			name, _, _ := strings.Cut(v, "=")
			all = append(all, name)
		}
		return strings.Join(all, " ")
	}
	before := names()
	Main([]string{"version"}, strings.NewReader(""), io.Discard, io.Discard)
	if err := os.WriteFile(seen, []byte(before+"\n"+names()), 0o600); err != nil {
		t.Fatal(err)
	}
}
