package program

import (
	"slices"
	"testing"
)

func TestShared(t *testing.T) {
	t.Setenv("WSL_DISTRO_NAME", "Debian") // so that it is the same on both systems
	t.Setenv("WSLENV", "PATH/l:DMC_JOB")
	env := []string{"DMC_JOB=j1", `DMC_DIR=D:\dmc-jobs\shop`, "DMC_DRIVE=d"}
	got := Shared(env)
	if want := append(slices.Clone(env), "WSLENV=PATH/l:DMC_JOB:DMC_DIR/p:DMC_DRIVE"); !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}
