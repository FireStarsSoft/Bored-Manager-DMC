package agentcli

import (
	"io"
	"os"
	"strings"
	"testing"
)

// What this program starts, a job too, must not get what an ssh of Windows has left to it.
func TestMainDisinherits(t *testing.T) {
	const state = "c28fc6f98a2c44abbbd89d6a3037d0d9_POSIX_FD_STATE"
	t.Setenv(state, "AAAAAAICAwA=")
	if code := Main(Setup{}, []string{"version"}, strings.NewReader(""), io.Discard, io.Discard); code != codeOK {
		t.Fatalf("version ended with %d", code)
	}
	if v, is := os.LookupEnv(state); is {
		t.Errorf("%s is still there: %q", state, v)
	}
}
