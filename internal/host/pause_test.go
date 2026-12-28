package host

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
)

func TestUntil(t *testing.T) {
	zone := time.Local
	defer func() { time.Local = zone }()
	time.Local = time.FixedZone("", 7*3600)
	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	for d, want := range map[time.Duration]string{30 * time.Minute: "11:30 (+07:00)", 14 * time.Hour: "2026-12-29 01:00 (+07:00)", 7 * 24 * time.Hour: "2027-01-04 11:00 (+07:00)"} {
		if got := Until(now.Add(d), now); got != want {
			t.Errorf("%s: %s, want %s", d, got, want)
		}
	}
}

// What the reports and the status take from the file, with a clock that somebody can set.
func TestThePauseOfAComputer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pause.json")
	begun := time.Now()
	now := begun
	var said []string
	say := func(text string) { said = append(said, text) }
	p := &pauses{now: func() time.Time { return now }}
	is := func(what, want, log string) {
		t.Helper()
		for range 3 { // what lasts is said once
			if got := p.trouble(path, say); (got == "") != (want == "") || !strings.HasPrefix(got, want) || strings.Contains(got, filepath.Dir(path)) {
				t.Errorf("%s: %q, want %q", what, got, want)
			}
		}
		if strings.Join(said, "\n") == "" != (log == "") || len(said) > 1 || !strings.Contains(strings.Join(said, "\n"), log) {
			t.Errorf("%s: it has said %q, want %q", what, said, log)
		}
		said = nil
	}
	save := func(f conf.Pause) {
		t.Helper()
		if err := f.Save(path); err != nil {
			t.Fatal(err)
		}
	}
	const ended, over = "the pause was ended", "the time of the pause is over"
	is("nothing", "", "")
	hour := conf.PauseFor(time.Hour, now)
	save(hour)
	is("an hour", "paused at this computer until "+Until(hour.Until, now), "it takes no new job")
	eight := conf.PauseFor(8*time.Hour, now)
	save(eight)
	is("a second pause", "paused at this computer until "+Until(eight.Until, now), "it takes no new job")
	now = begun.Add(-3 * time.Hour)
	is("the clock is set back", "paused at this computer until "+Until(eight.Until, now), "")
	p = &pauses{now: p.now}
	is("the agent starts again", "paused at this computer until "+Until(eight.Until, now), "it takes no new job")
	now = begun.Add(-30 * 24 * time.Hour)
	is("a clock that was far ahead", "paused at this computer, and the file of the pause is wrong", "is too far away")
	now = eight.Until.Add(-time.Second)
	is("a second before the end", "paused at this computer until "+Until(eight.Until, now), "it takes no new job")
	now = eight.Until
	is("the end", "", over)
	save(conf.Pause{})
	is("until resumed", "paused at this computer until somebody resumes there", "it takes no new job")
	now = begun.AddDate(1, 0, 0)
	is("a year later", "paused at this computer until somebody resumes there", "")
	for _, text := range []string{"", `{"until":"20`} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		is("wrong", "paused at this computer, and the file of the pause is wrong: only dmc-agent resume there ends it", "pause.json")
		p.last = paused{}
		said = nil
	}
	p.look(path, say)
	said = nil
	if err := conf.EndPause(path); err != nil {
		t.Fatal(err)
	}
	is("resumed", "", ended)
}

// While one pause takes the place of another one, no look may find the computer open.
func TestAPauseInThePlaceOfAnother(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pause.json")
	if err := (conf.Pause{}).Save(path); err != nil {
		t.Fatal(err)
	}
	stop, ended := make(chan struct{}), make(chan error, 1)
	go func() {
		for n := 1; ; n++ {
			select {
			case <-stop:
				ended <- nil
				return
			default:
			}
			if err := conf.PauseFor(time.Duration(n%8+1)*time.Hour, time.Now()).Save(path); err != nil {
				ended <- err
				return
			}
		}
	}()
	p := &pauses{}
	looks := 0
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); looks++ {
		if is := p.look(path, func(string) {}); !is.on || is.wrong != "" {
			t.Fatalf("after %d looks: %+v", looks, is)
		}
	}
	close(stop)
	if err := <-ended; err != nil {
		t.Error(err)
	}
	if looks < 10 {
		t.Errorf("only %d looks", looks)
	}
}

// In the short time in which there is no file, the pause that was known goes on. When it stays away, it was ended.
func TestALookBetweenTwoPauses(t *testing.T) {
	is := &conf.Pause{}
	var files []*conf.Pause // what each read finds
	p := &pauses{load: func(string, time.Time) (*conf.Pause, error) {
		if len(files) == 0 {
			t.Fatal("it reads once more")
		}
		f := files[0]
		files = files[1:]
		return f, nil
	}}
	var said []string
	look := func(what string, on bool, news int, found ...*conf.Pause) {
		t.Helper()
		files, said = found, nil
		if got := p.look("", func(text string) { said = append(said, text) }); got.on != on || len(files) > 0 || len(said) != news {
			t.Errorf("%s: %+v, %d reads left, it has said %q", what, got, len(files), said)
		}
	}
	look("a pause", true, 1, is)
	look("none, and then the next one", true, 0, nil, is)
	look("none, and still none", false, 1, nil, nil)
	look("none for long", false, 0, nil)
}

func TestThePauseInTheStatus(t *testing.T) {
	s, _ := looks(t)
	status := func() (*Status, string) {
		t.Helper()
		s.tell(t.Context()) // that it changed is reason enough to write
		got, b, err := ReadStatus(s.o.Files.Status)
		if err != nil {
			t.Fatal(err)
		}
		return got, strings.Join(slices.Sorted(slices.Values(regexp.MustCompile(`"[a-z_]*paused?[a-z_]*":(true|"[^"]*"|[^,}]*)`).FindAllString(string(b), -1))), " ")
	}
	if got, text := status(); got.Paused || text != "" {
		t.Errorf("open: %s", text)
	}
	f := conf.PauseFor(time.Hour, time.Now())
	if err := f.Save(s.o.Files.Pause); err != nil {
		t.Fatal(err)
	}
	if _, text := status(); text != `"paused":true "paused_until":"`+f.Until.Format(time.RFC3339)+`"` {
		t.Error(text)
	}
	if err := (conf.Pause{}).Save(s.o.Files.Pause); err != nil {
		t.Fatal(err)
	}
	if _, text := status(); text != `"paused":true` {
		t.Error(text)
	}
	if err := os.WriteFile(s.o.Files.Pause, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := status(); !got.Paused || got.PausedUntil != nil || !strings.Contains(got.WrongPause, "unexpected end") {
		t.Errorf("%+v", got)
	}
	if err := conf.EndPause(s.o.Files.Pause); err != nil {
		t.Fatal(err)
	}
	if got, text := status(); got.Paused || text != "" {
		t.Errorf("open again: %s", text)
	}
}
