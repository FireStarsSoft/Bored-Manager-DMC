package main

import (
	"slices"
	"testing"
)

func TestTheLongNameOpensTheScreen(t *testing.T) {
	for _, c := range []struct {
		args     []string
		terminal bool
		want     []string
	}{
		{[]string{"/bin/devmachinescontroller"}, true, []string{"screen"}},
		{[]string{"DevMachinesController.exe"}, true, []string{"screen"}},
		{[]string{"devmachinescontroller"}, false, nil},
		{[]string{"devmachinescontroller", "queue"}, true, []string{"queue"}},
		{[]string{"/bin/dmc"}, true, nil},
		{nil, true, nil},
	} {
		if got := words(c.args, c.terminal); !slices.Equal(got, c.want) {
			t.Errorf("%q, terminal %v: %q", c.args, c.terminal, got)
		}
	}
}
