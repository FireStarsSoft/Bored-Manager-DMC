package wire

import "testing"

// rights is written by hand, not made from the table in may.go: o the owner, c a key of CI, v a key that only reads, a an agent.
var rights = map[string]string{
	"submit": "oc", "wait": "oc", "leave": "oc", "hold": "oc", "done": "oc", "release": "oc", "cancel": "oc",
	"read": "ocv",
	"drop": "o", "pause": "o", "allow": "o",
	"report": "a", "seen": "a", "limited": "a",
	"gauge": "oca", "gauged": "oca",
	// The first two lines are not requests, and the rest comes only from the controller.
	"gate": "", "hello": "", "welcome": "", "answer": "", "queue": "", "seat": "", "ended": "", "seats": "", "bye": "", "gauge-stop": "",
	"gauge stop": "", "gauges": "",
	// No kinds.
	"": "", "Read": "", "read ": "", "shutdown": "",
}

func TestMay(t *testing.T) {
	roles := map[Role]string{"owner": "o", "ci": "c", "view": "v", "agent": "a", "": "-", "Owner": "-", "root": "-", "owner ": "-"}
	for kind, who := range rights {
		for role, letter := range roles {
			want := false
			for _, w := range who {
				want = want || string(w) == letter
			}
			if May(role, kind) != want {
				t.Errorf("May(%q, %q) = %v", role, kind, !want)
			}
		}
	}
	for kind := range bodies { // of wire_test.go: every kind that has a body
		if _, known := rights[kind]; !known {
			t.Errorf("the table of this test lacks %q", kind)
		}
	}
	for role := range may {
		if roles[role] == "" || roles[role] == "-" {
			t.Errorf("the table of this test lacks the role %q", role)
		}
	}
}
