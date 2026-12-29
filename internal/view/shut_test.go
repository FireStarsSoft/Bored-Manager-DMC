package view

import "testing"

func TestWanted(t *testing.T) {
	const update = "it puts dmc-agent 0.4.1 in its place"
	if Replaces("0.4.1") != update {
		t.Error(Replaces("0.4.1"))
	}
	for why, want := range map[string][2]bool{
		"win-2: paused at this computer until 15:04":                              {true, true},
		"win-2: " + update:                                                        {true, false},
		"win-2: paused at this computer until 15:04; " + update:                   {true, true},
		"win-2: paused at this computer until 15:04; the SSH server is not there": {},
		"win-2: cannot be read: " + update:                                        {},
		"win-2: Docker does not answer":                                           {},
		"":                                                                        {},
	} {
		if wanted, paused := Wanted("win-2", why); wanted != want[0] || paused != want[1] {
			t.Errorf("%q: %v, %v, want %v", why, wanted, paused, want)
		}
	}
}
