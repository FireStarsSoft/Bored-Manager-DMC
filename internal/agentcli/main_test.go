package agentcli

import (
	"runtime"
	"testing"
)

// The program does to this computer what only it can do. Tests that start an agent put something else in its place.
func TestUsual(t *testing.T) {
	s, there := Usual(), runtime.GOOS == "windows" // no other system needs these two
	// This program has the usual name. For one with another name: TestNoIconOfATest in e2e.
	if !Program().Icon {
		t.Error("the program has no icon")
	}
	if s.Place == nil || (s.StartSSH != nil) != there || (s.Awake != nil) != there || len(s.Self) != 1 {
		t.Errorf("%+v", s)
	}
}
