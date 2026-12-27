package read

import (
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestInWSL(t *testing.T) {
	var u unix.Utsname
	if err := unix.Uname(&u); err != nil {
		t.Fatal(err)
	}
	release := unix.ByteSliceToString(u.Release[:])
	if InWSL() != strings.Contains(strings.ToLower(release), "microsoft") {
		t.Errorf("InWSL is %v with the kernel %s", InWSL(), release)
	}
}
