package program

import (
	"os"
	"testing"
)

func TestDisinherit(t *testing.T) {
	const state, other = "c28fc6f98a2c44abbbd89d6a3037d0d9_POSIX_FD_STATE", "DMC_TEST_POSIX_FD_STATE_NOT"
	t.Setenv(state, "AAAAAAICAwA=")
	t.Setenv(other, "stays")
	Disinherit()
	if v, is := os.LookupEnv(state); is {
		t.Errorf("%s is still there: %q", state, v)
	}
	if os.Getenv(other) != "stays" {
		t.Errorf("%s is gone", other)
	}
}
