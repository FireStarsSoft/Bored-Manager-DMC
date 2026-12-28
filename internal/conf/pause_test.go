package conf

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var noon = time.Date(2026, 12, 28, 4, 0, 20, 0, time.UTC)

func TestPauseFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "pause.json")
	if p, err := LoadPause(path, noon); p != nil || err != nil {
		t.Errorf("no file: %+v, %v", p, err)
	}
	for want, p := range map[string]Pause{
		`{"until":"2026-12-28T04:31:00Z"}` + "\n": PauseFor(30*time.Minute, noon), // never too early
		`{"until":"2026-12-28T04:30:00Z"}` + "\n": PauseFor(30*time.Minute, noon.Truncate(time.Minute)),
		`{"until":null}` + "\n":                   {},
	} {
		if err := p.Save(path); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(path); string(b) != want {
			t.Errorf("%s, want %s, %v", b, want, err)
		}
		if got, err := LoadPause(path, noon); err != nil || *got != p {
			t.Errorf("%+v, want %+v, %v", got, p, err)
		}
	}
	for range 2 {
		if err := EndPause(path); err != nil {
			t.Error(err)
		}
	}
	if list, err := os.ReadDir(filepath.Dir(path)); len(list) != 0 || err != nil {
		t.Errorf("something is left: %v, %v", list, err)
	}
	p := PauseFor(LongestPause, noon)
	if err := p.Save(path); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadPause(path, noon.Add(-pauseSlack+time.Minute)); err != nil || got.Until != p.Until {
		t.Errorf("the longest one, and then the clock was set back: %+v, %v", got, err)
	}
}

func TestWhenAPauseIsOver(t *testing.T) {
	p := PauseFor(time.Hour, noon)
	if p.Over(noon.Add(time.Hour)) || !p.Over(p.Until) || !p.Over(noon.AddDate(1, 0, 0)) {
		t.Errorf("%+v", p)
	}
	if (Pause{}).Over(noon.AddDate(100, 0, 0)) {
		t.Error("one without an end is over")
	}
}

func TestAPauseFileThatIsWrong(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pause.json")
	for text, want := range map[string]string{
		"":                                      "unexpected end",
		`{"until":"2026-12-28T0`:                "unexpected end",
		`{"until":nul`:                          "unexpected end",
		"\x00\x00\x00\x00":                      "invalid character",
		"null":                                  `"until" is missing`,
		"{}":                                    `"until" is missing`,
		`{"Until":null}`:                        `"until" is missing`,
		`{"until":"11:30"}`:                     "until: ",
		`{"until":1798432200}`:                  "until: ",
		`{"until":"2027-12-28T04:30:00Z"}`:      "2027-12-28 04:30 UTC, is too far away: a pause lasts at most 7 days",
		`{"until":"2027-12-28T11:30:00+07:00"}`: "2027-12-28 04:30 UTC, is too far away",
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if p, err := LoadPause(path, noon); p != nil || err == nil || !strings.HasPrefix(err.Error(), path+": ") || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %+v, %v", text, p, err)
		}
	}
	// By hand, with the zone of the person, and with a word that this version does not know.
	if err := os.WriteFile(path, []byte(`{"until": "2026-12-28T11:30:00+07:00", "why": "a game"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if p, err := LoadPause(path, noon); err != nil || p.Until != time.Date(2026, 12, 28, 4, 30, 0, 0, time.UTC) {
		t.Errorf("by hand: %+v, %v", p, err)
	}
	os.Remove(path)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if p, err := LoadPause(path, noon); p != nil || err == nil {
		t.Errorf("a folder in its place: %+v, %v", p, err)
	}
	if err := EndPause(path); err != nil {
		t.Error(err)
	}
}
