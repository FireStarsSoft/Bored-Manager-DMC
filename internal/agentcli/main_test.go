package agentcli

import (
	"bytes"
	"runtime"
	"strings"
	"testing"
)

// What a command does stands in one column, also behind the longest name.
func TestTheColumnOfTheHelp(t *testing.T) {
	var out bytes.Buffer
	new(program).help(&out)
	for _, c := range commands {
		line := "\n  " + strings.TrimSpace(c.name+" "+c.words)
		if want := line + strings.Repeat(" ", max(0, 24-len(line))) + c.about + "\n"; !strings.Contains(out.String(), want) {
			t.Errorf("%s is not in its column:\n%s", c.name, &out)
		}
	}
}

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
