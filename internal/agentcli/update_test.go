package agentcli

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
)

func TestWordsThatAreNoUpdate(t *testing.T) {
	files := alone(t)
	joined(t, files)
	sum := strings.Repeat("a1", 32)
	for line, want := range map[string]string{
		"update --look":                        "update takes a version",
		"update 0.4.1 " + sum + " more":        "update takes a version",
		"update 0.4.1 a1b2":                    `"a1b2" is no SHA-256`,
		"update 0.4.1 " + sum[:63] + "g":       "is no SHA-256",
		"update --now 0.4.1":                   "flag provided but not defined: -now",
		"swap 0.4.1":                           "words are needed here",
		"swap 0.4.1 " + sum + " " + sum[:10]:   "words are needed here",
		"update cancel 0.4.1 " + sum + " more": "update takes a version",
	} {
		if out, errs, code := a(strings.Fields(line)...); code != 2 || out != "" || !strings.Contains(errs, want) {
			t.Errorf("%s: code %d, %s%s\nwant %s", line, code, out, errs, want)
		}
	}
	if _, err := os.Stat(files.Update); err == nil {
		t.Error("the file was written")
	}
}

// Whoever may not install a program here may not change it like this either.
func TestAnUpdateWithTheRightsOfAnAdministrator(t *testing.T) {
	for _, args := range [][]string{{"update"}, {"update", "0.4.1"}, {"update", "cancel"}} {
		if out, errs, code, ran := typed(t, "not with these rights", args...); code != 2 || !strings.Contains(out+errs, "not with these rights") || len(ran) > 0 {
			t.Errorf("%q: code %d, %s%s, it has run %q", args, code, out, errs, ran)
		}
	}
}

// An agent that is not installed cannot be changed, and nothing is made there.
func TestAnUpdateWithoutAnAgent(t *testing.T) {
	out, errs, code, ran := typed(t, "", "update", "0.4.1")
	if code == 0 || !strings.Contains(out+errs, "Nothing was changed") {
		t.Errorf("code %d, %s%s", code, out, errs)
	}
	for _, line := range ran {
		for _, word := range []string{"/create", "/end", "/run", " stop ", " start ", " enable ", "daemon-reload"} {
			if strings.Contains(line, word) {
				t.Errorf("it has run %s", line)
			}
		}
	}
}

func TestTheUpdateInStatus(t *testing.T) {
	files := alone(t)
	now := time.Now()
	until, at := now.Add(5*time.Hour).Truncate(time.Minute).UTC(), now.Add(-time.Hour).Truncate(time.Minute).UTC()
	last := func(done bool) *conf.Tried {
		return &conf.Tried{Program: conf.Program{Version: "0.4.1"}, At: at, Done: done, Why: map[bool]string{false: "it has said nothing within 30 s of its start. The one before is back, and runs"}[done]}
	}
	for want, change := range map[string]func(*host.Status){
		"dmc-agent 0.4.1 takes the place of 0.4.0 when nothing runs here. It waits, until " + host.Until(until, now) + " at most: j1 of shop runs here. To stop that: dmc-agent update cancel\n": func(s *host.Status) {
			s.Update = &host.Renewing{Version: "0.4.1", Step: host.Waits, Why: "j1 of shop runs here", Until: until}
		},
		"dmc-agent 0.4.1 takes the place of 0.4.0 now, and no new job comes until then. To stop that: dmc-agent update cancel\n": func(s *host.Status) {
			s.Update = &host.Renewing{Version: "0.4.1", Step: host.Closes, Until: until}
		},
		"dmc-agent 0.4.1 takes the place of 0.4.0 just now.\n": func(s *host.Status) {
			s.Update = &host.Renewing{Version: "0.4.1", Step: host.Changes, Until: until}
		},
		"dmc-agent 0.4.1 is new here. It stays when the controller uses its reports; else the one before comes back.\n": func(s *host.Status) {
			s.Version, s.Update = "0.4.1", &host.Renewing{Version: "0.4.1", Step: host.Changes, Until: until}
		},
		"dmc-agent 0.4.1 was not put in place (" + host.Until(at, now) + "): it has said nothing within 30 s of its start. The one before is back, and runs.\n": func(s *host.Status) {
			s.Updated = last(false)
		},
		"The SSH server for jobs is of an older version. To put it right, type at this computer: dmc-agent install\n": func(s *host.Status) {
			s.Updated, s.Lacks = last(true), []string{"The SSH server for jobs is of an older version"}
		},
	} {
		atWork(t, files, func(s *host.Status) { s.Version = "0.4.0"; change(s) })
		if out, errs, code := a("status"); code != 0 || errs != "" || !strings.HasSuffix(out, "\n"+want) {
			t.Errorf("code %d, %s%s\nwant %s", code, out, errs, want)
		}
		out, _, _ := a("status", "--json")
		var s struct {
			Format int
			Lacks  []string
		}
		if err := json.Unmarshal([]byte(out), &s); err != nil || s.Format != 1 || strings.HasPrefix(want, "The SSH") && !slices.Equal(s.Lacks, []string{"The SSH server for jobs is of an older version"}) {
			t.Errorf("%v, %s", err, out)
		}
	}
	atWork(t, files, func(s *host.Status) { s.Updated = last(true) })
	if out, _, _ := a("status"); strings.Contains(out, "0.4.1") {
		t.Errorf("one that is done is still said:\n%s", out)
	}
}

// The help fits a window with 80 columns.
func TestTheHelpOfUpdate(t *testing.T) {
	out, _, code := a("update", "--help")
	if code != 0 || !strings.Contains(out, "dmc-agent update cancel") {
		t.Errorf("code %d, %s", code, out)
	}
	for line := range strings.Lines(out) {
		if len(strings.TrimRight(line, "\n")) > 80 {
			t.Errorf("too long: %s", line)
		}
	}
}
