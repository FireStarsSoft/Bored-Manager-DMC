package agentcli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/host"
)

// alone gives this test files of its own.
func alone(t *testing.T) host.Files {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"LocalAppData", "HOME", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR"} {
		t.Setenv(name, dir)
	}
	files, err := host.UserFiles()
	if err != nil || !strings.HasPrefix(files.Pause, dir) || filepath.Dir(files.Pause) != filepath.Dir(files.Config) {
		t.Fatal(files, err)
	}
	if err := os.MkdirAll(filepath.Dir(files.Status), 0o700); err != nil {
		t.Fatal(err)
	}
	return files
}

// joined makes it a computer whose agent is this user, also when that is root.
func joined(t *testing.T, files host.Files) {
	t.Helper()
	door := "machine = \"win-2\"\naddress = \"192.0.2.10:7443\"\ndoor = [\"sha256:" + strings.Repeat("a", 64) + "\"]\n"
	if err := os.MkdirAll(filepath.Dir(files.Config), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files.Config, []byte(door), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err := conf.WatchOwnAgent(files.Config); err != nil || !c.HasJoined() {
		t.Fatal(c, err)
	}
}

func atWork(t *testing.T, files host.Files, change func(*host.Status)) {
	t.Helper()
	s := host.Status{Format: host.StatusFormat, At: time.Now(), Machine: "win-2", Address: "192.0.2.10:7443", State: host.Up, Jobs: []host.Job{}}
	change(&s)
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files.Status, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPauseAndResume(t *testing.T) {
	files := alone(t)
	joined(t, files)
	want := func(code int, out string, args ...string) {
		t.Helper()
		if o, errs, c := a(args...); c != code || o != out || errs != "" {
			t.Errorf("%q: code %d, %s%s\nwant %d, %s", args, c, o, errs, code, out)
		}
	}
	paused := func() *conf.Pause {
		t.Helper()
		p, err := conf.LoadPause(files.Pause, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	const next = "The agent does not run now. The pause counts from its next start.\n"
	want(0, "This computer is not paused here. Nothing was changed. A pause of the controller is ended there, with dmc resume.\n", "resume")
	for word, d := range map[string]time.Duration{"8h": 8 * time.Hour, "90m": 90 * time.Minute, "1h": time.Hour, "168h": 7 * 24 * time.Hour, "1ms": time.Millisecond} {
		before := time.Now()
		out, errs, code := a("pause", word)
		p := paused()
		if p == nil {
			t.Fatalf("%s: no file", word)
		}
		if end := p.Until.Sub(before); end < d || end > d+time.Minute+5*time.Second {
			t.Errorf("%s: it ends in %s", word, end)
		}
		if text := "This computer takes no new job until " + host.Until(p.Until, before) + ". Then it opens by itself. To open it before: dmc-agent resume\n" + next; code != 0 || errs != "" || out != text {
			t.Errorf("%s: code %d, %s%s\nwant %s", word, code, out, errs, text)
		}
	}
	want(0, "This computer takes no new job until you type: dmc-agent resume\n"+next, "pause", "until-resumed") // in the place of the one before
	if p := paused(); p == nil || !p.Until.IsZero() {
		t.Errorf("until-resumed: %+v", p)
	}
	want(0, "The pause is over. The agent does not run now: this computer takes new jobs again after its next start.\n", "resume")
	if p := paused(); p != nil {
		t.Errorf("after resume: %+v", p)
	}

	atWork(t, files, func(*host.Status) {})
	want(0, "This computer takes no new job until you type: dmc-agent resume\nThe agent sees that within seconds. A job that runs here goes on.\n", "pause", "until-resumed")
	want(0, "The pause is over. Within seconds this computer takes new jobs again, unless something else keeps it closed, such as a pause on the controller.\n", "resume")
	for text, out := range map[string]string{`{"until":"2020-01-01T00:00:00Z"}`: "The pause was over already.\n",
		"": "The pause is over. Within seconds this computer takes new jobs again, unless something else keeps it closed, such as a pause on the controller.\n"} {
		if err := os.WriteFile(files.Pause, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		want(0, out, "resume")
		if p := paused(); p != nil {
			t.Errorf("%q is still there: %+v", text, p)
		}
	}
}

func TestWordsThatAreNoPause(t *testing.T) {
	files := alone(t)
	joined(t, files)
	for line, want := range map[string]string{
		"pause":         "for how long? Such as dmc-agent pause 1h",
		"pause 1h 8h":   "1 words are needed here, not 2",
		"pause 8":       `"8" is no time. Write it as 1h, 8h or 90m, or write until-resumed`,
		"pause 2d":      `"2d" is no time`,
		"pause 0s":      "0s is no time to come. To end a pause: dmc-agent resume",
		"pause -- -1h":  "-1h is no time to come",
		"pause 169h":    "169h is too long: at most 168h, that is 7 days. For more: dmc-agent pause until-resumed",
		"pause resumed": "did you mean until-resumed?",
		"resume 1h":     "0 words are needed here, not 1",
	} {
		if out, errs, code := a(strings.Fields(line)...); code != 2 || out != "" || !strings.Contains(errs, want) {
			t.Errorf("%s: code %d, %s%s\nwant %s", line, code, out, errs, want)
		}
	}
	if _, err := os.Stat(files.Pause); err == nil {
		t.Error("the file was written")
	}
}

// Nobody may believe that new jobs stay away while the agent of another user takes them.
func TestPauseWithoutAConnection(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root is refused, see TestPauseAsRoot")
	}
	files := alone(t)
	const first = "This computer is not connected by this user, so this stops no job now. The pause counts once it is connected, until "
	if out, errs, code := a("pause", "until-resumed"); code != 0 || errs != "" || out != first+"you type: dmc-agent resume\n" {
		t.Errorf("code %d, %s%s", code, out, errs)
	}
	out, errs, code := a("pause", "1h")
	f, err := conf.LoadPause(files.Pause, time.Now())
	if err != nil || f == nil {
		t.Fatal(f, err)
	}
	want := first + host.Until(f.Until, time.Now()) + ". To end it before: dmc-agent resume\n"
	if code != 0 || errs != "" || out != want {
		t.Errorf("code %d, %s%s\nwant %s", code, out, errs, want)
	}
	// An agent of this user is at work, and has not joined: it leaves the place to that of the other one.
	atWork(t, files, func(s *host.Status) { s.State, s.Paused, s.PausedUntil = host.New, true, &f.Until })
	for line, want := range map[string]string{
		"pause 1h": want,
		"status":   "Paused: no new job comes to this computer once it is connected, until " + host.Until(f.Until, time.Now()) + ". Then it opens by itself.",
	} {
		if out, errs, code := a(strings.Fields(line)...); code != 0 || errs != "" || !strings.Contains(out, want) || strings.Contains(out, "takes no new job") {
			t.Errorf("%s: code %d, %s%s\nwant %s", line, code, out, errs, want)
		}
	}
	if out, errs, code := a("resume"); code != 0 || errs != "" || out != "The pause is over. This computer is not connected by this user, so it has stopped no job.\n" {
		t.Errorf("code %d, %s%s", code, out, errs)
	}
}

// Whoever starts the agent later hears before that it will be paused.
func TestThePauseInStatusWithoutAnAgent(t *testing.T) {
	files := alone(t)
	now := time.Now()
	hour := conf.PauseFor(time.Hour, now)
	const none = "dmc-agent: this computer is not connected to a controller, and the agent does not run"
	const from = ". It is paused from the next start of the agent, until "
	status := func(what, want string) {
		t.Helper()
		if out, errs, code := a("status"); code != 69 || out != "" || errs != want+"\n" {
			t.Errorf("%s: code %d, %s%s\nwant %s", what, code, out, errs, want)
		}
	}
	save := func(f conf.Pause) {
		t.Helper()
		if err := f.Save(files.Pause); err != nil {
			t.Fatal(err)
		}
	}
	status("no pause", none)
	save(hour)
	status("not connected", none+from+host.Until(hour.Until, now)+". To end that before: dmc-agent resume")
	joined(t, files)
	const stopped = "dmc-agent: the agent does not run. This computer is win-2, and is not measured now"
	status("an hour", stopped+from+host.Until(hour.Until, now)+". To end that before: dmc-agent resume")
	save(conf.Pause{})
	status("until resumed", stopped+from+"you type: dmc-agent resume")
	save(conf.Pause{Until: now.Add(-time.Minute)})
	status("over", stopped)
	if err := os.WriteFile(files.Pause, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	status("wrong", stopped+". The file of its pause is wrong, so it is paused from the next start of the agent: "+files.Pause+": unexpected end of JSON input. To end that: dmc-agent resume")
	if err := os.WriteFile(files.Config, []byte("machine = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	save(hour)
	if out, errs, code := a("status"); code != 69 || out != "" || !strings.Contains(errs, "its file is wrong") || !strings.HasSuffix(errs, from+host.Until(hour.Until, now)+". To end that before: dmc-agent resume\n") {
		t.Errorf("a wrong agent.toml: code %d, %s%s", code, out, errs)
	}
}

// The file of root would pause nobody.
func TestPauseAsRoot(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("this is not root")
	}
	files := alone(t)
	for _, line := range []string{"pause 1h", "resume"} {
		if out, errs, code := a(strings.Fields(line)...); code != 2 || !strings.Contains(errs, "without sudo") {
			t.Errorf("%s: code %d, %s%s", line, code, out, errs)
		}
	}
	if _, err := os.Stat(files.Pause); err == nil {
		t.Error("the file was written")
	}
	atWork(t, files, func(*host.Status) {}) // an agent of root
	if out, errs, code := a("pause", "1h"); code != 0 {
		t.Errorf("code %d, %s%s", code, out, errs)
	}
}

func TestThePauseInStatus(t *testing.T) {
	files := alone(t)
	until := time.Now().Add(time.Hour).Truncate(time.Minute).UTC()
	for want, change := range map[string]func(*host.Status){
		"Paused: no new job comes to this computer until " + host.Until(until, time.Now()) + ". Then it opens by itself. To open it before: dmc-agent resume\n": func(s *host.Status) {
			s.Paused, s.PausedUntil = true, &until
		},
		"Paused: no new job comes to this computer until you type: dmc-agent resume\n": func(s *host.Status) { s.Paused, s.State = true, host.Lost },
		"Paused: no new job comes to this computer once it is connected, because the file of its pause is wrong: it is empty. To end that: dmc-agent resume\n": func(s *host.Status) {
			s.Paused, s.WrongPause, s.State = true, "it is empty", host.New
		},
	} {
		atWork(t, files, change)
		if out, errs, code := a("status"); code != 0 || errs != "" || !strings.HasSuffix(out, "\n"+want) {
			t.Errorf("code %d, %s%s\nwant %s", code, out, errs, want)
		}
	}
	atWork(t, files, func(*host.Status) {})
	if out, _, _ := a("status"); strings.Contains(out, "aused") {
		t.Error(out)
	}
}
