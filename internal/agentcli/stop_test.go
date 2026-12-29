package agentcli

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/hold"
	"github.com/FireStarsSoft/DevMachinesController/internal/host"
)

// placed writes down where a command is, as dmc-agent job does before it starts one.
func placed(t *testing.T, folder, drive, project, job string) (path string) {
	t.Helper()
	files, err := host.UserFiles()
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(filepath.Dir(files.Config), "jobs", project+"-"+job, "where.json")
	text := fmt.Sprintf(`{"hold":1,"project":%q,"job":%q,"key":"k","made":"2026-12-29T10:00:00Z","drive":{"name":%q,"folder":%q}}`, project, job, drive, folder)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"works": "", "where.json": text} { // the first one is free: no holder works
		if err := os.WriteFile(filepath.Join(filepath.Dir(path), name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

// The job is on a drive that has left the list, and on one that is away. Of the second nobody says
// that it is unknown or over.
func TestStopOnADrive(t *testing.T) {
	dir, there := t.TempDir(), t.TempDir()
	was, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(was) })
	for _, name := range []string{"LocalAppData", "HOME", "USERPROFILE", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR"} {
		t.Setenv(name, dir)
	}
	at := filepath.Join(there, ".dmc", "shop-j1")
	if err := os.MkdirAll(at, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(at, "job.json"), []byte(`{"hold":1,"project":"shop","job":"j1","key":"k","made":"2026-12-29T10:00:00Z","state":"taken","end":{"what":"ended","exit":4}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	placed(t, there, "d", "shop", "j1")
	away := placed(t, filepath.Join(there, "away"), "e", "shop", "j2")
	before, _ := os.ReadFile(away)
	if out, errs, code := a("stop", "j1"); code != 0 || !strings.Contains(out, "j1 has ended with exit code 4") {
		t.Errorf("code %d\n%s%s", code, out, errs)
	}
	for range 2 {
		out, errs, code := a("stop", "j2")
		if code != 69 || !strings.Contains(out, "j2 has its place on the drive e, and that is not there") || strings.Contains(out, "j2: j2") || strings.Contains(out+errs, "nothing of") {
			t.Errorf("code %d\n%s%s", code, out, errs)
		}
	}
	if after, _ := os.ReadFile(away); string(after) != string(before) {
		t.Errorf("%s", after)
	}
}

func TestStop(t *testing.T) {
	dir := t.TempDir()
	was, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(was) }) // see hold.Here
	for _, name := range []string{"LocalAppData", "HOME", "USERPROFILE", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR"} {
		t.Setenv(name, dir)
	}
	keep := func(project, job, more string) {
		t.Helper()
		at := filepath.Join(dir, "dmc-jobs", ".dmc", project+"-"+job)
		text := fmt.Sprintf(`{"hold":1,"project":%q,"job":%q,"key":"k","made":"2026-12-29T10:00:00Z",%s}`, project, job, more)
		if err := os.MkdirAll(at, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(at, "job.json"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		placed(t, filepath.Join(dir, "dmc-jobs"), "c", project, job)
	}
	// Those that run have no holder any more: its computer was started again.
	keep("shop", "j1", `"state":"running"`)
	keep("demo", "j1", `"state":"running"`)
	keep("shop", "j2", `"state":"ended","end":{"what":"ended","exit":4}`)
	keep("shop", "j3", `"state":"new-word"`)
	os.WriteFile(filepath.Join(dir, "dmc-jobs", ".dmc", "shop-j3", "job.json"), []byte("no JSON"), 0o600)
	keep("shop", "j4", `"state":"taken","end":{"what":"ended","exit":4}`)
	for _, c := range []struct {
		args string
		code int
		says string
	}{
		{"stop", 2, "1 words are needed"},
		{"stop ../j1", 2, "is no ID of a job"},
		{"stop j9", 4, "nothing of j9 is here. A job belongs to the account whose agent works here"},
		{"stop j1", 2, "Name one: dmc-agent stop --project demo|shop j1"},
		{"stop --project shop j1", 0, "j1 is lost"},
		{"stop j2", 0, "j2 has ended with exit code 4\nwho has sent it finds its output with dmc attach j2"},
		{"stop j3", 69, "job.json"},
	} {
		if out, errs, code := a(strings.Fields(c.args)...); code != c.code || !strings.Contains(out+errs, c.says) {
			t.Errorf("dmc-agent %s: code %d\n%s%s", c.args, code, out, errs)
		}
	}
	if out, _, code := a("stop", "j4"); code != 0 || !strings.Contains(out, "was fetched before") || strings.Contains(out, "7 days") {
		t.Errorf("of one that was fetched: code %d, %s", code, out)
	}

	// A holder whose command does not end.
	keep("shop", "j5", `"state":"running"`)
	usual := stopTime
	stopTime = func(hold.Times) time.Duration { return 500 * time.Millisecond }
	t.Cleanup(func() { stopTime = usual })
	if err := os.Chdir(filepath.Join(dir, "dmc-jobs", ".dmc", "shop-j5")); err != nil { // the whole path can be too long for a socket
		t.Fatal(err)
	}
	door, err := net.Listen("unix", "s")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { door.Close() })
	go func() {
		for {
			c, err := door.Accept()
			if err != nil {
				return
			}
			const says = `{"what":"running","asked":1}`
			c.Write(append(binary.BigEndian.AppendUint32([]byte{'s'}, uint32(len(says))), says...))
			go io.Copy(io.Discard, c)
		}
	}()
	if out, errs, code := a("stop", "j5"); code != 75 || !strings.Contains(out, "j5 was asked to end, and has not ended yet") || strings.Contains(out, "7 days") {
		t.Errorf("of one that does not end: code %d\n%s%s", code, out, errs)
	}
}
