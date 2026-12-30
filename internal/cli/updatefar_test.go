package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
)

// This program is the new dmc-agent in one test below, and what ends over there in another one.
func init() {
	text := os.Getenv("DMC_TEST_FAR")
	if text == "" {
		return
	}
	if code, why, ok := strings.Cut(text, " fails: "); ok {
		fmt.Fprintln(os.Stderr, why)
		n := 0
		fmt.Sscan(code, &n)
		os.Exit(n)
	}
	if code, why, ok := strings.Cut(text, " says: "); ok { // as dmc-agent update says no
		fmt.Println(why)
		n := 0
		fmt.Sscan(code, &n)
		os.Exit(n)
	}
	if ssh, why, ok := strings.Cut(text, " before: "); ok { // ssh shows the greeting of the server, and then the program says no on stdout
		fmt.Fprintln(os.Stderr, ssh)
		fmt.Println(why)
		os.Exit(1)
	}
	if text == "sleep" {
		time.Sleep(time.Minute)
	}
	fmt.Println(text)
	os.Exit(0)
}

func TestTheWordsForTheFarSide(t *testing.T) {
	hash := strings.Repeat("0a", 32)
	for _, windows := range []bool{true, false} {
		w := words{windows}
		got := strings.Join([]string{w.version(), w.status(), w.room(), w.try(), w.may("0.4.1", hash), w.agree("0.4.1", hash), w.withdraw(), w.drop(), w.freshPath()}, "\n")
		want := `~/.local/bin/dmc-agent version
~/.local/bin/dmc-agent status --json
df -Pk ~/.local/bin
chmod 700 ~/.local/bin/dmc-agent.new && ~/.local/bin/dmc-agent.new version
~/.local/bin/dmc-agent update --look 0.4.1 ` + hash + `
~/.local/bin/dmc-agent update 0.4.1 ` + hash + `
~/.local/bin/dmc-agent update cancel
rm -f ~/.local/bin/dmc-agent.new
.local/bin/dmc-agent.new`
		if windows {
			want = `"%LocalAppData%\dmc-agent\dmc-agent.exe" version
"%LocalAppData%\dmc-agent\dmc-agent.exe" status --json
powershell -NoProfile -Command "(Get-Item $env:LocalAppData).PSDrive.Free"
"%LocalAppData%\dmc-agent\dmc-agent.new.exe" version
"%LocalAppData%\dmc-agent\dmc-agent.exe" update --look 0.4.1 ` + hash + `
"%LocalAppData%\dmc-agent\dmc-agent.exe" update 0.4.1 ` + hash + `
"%LocalAppData%\dmc-agent\dmc-agent.exe" update cancel
del /q "%LocalAppData%\dmc-agent\dmc-agent.new.exe" & if exist "%LocalAppData%\dmc-agent\dmc-agent.new.exe" exit 1
AppData/Local/dmc-agent/dmc-agent.new.exe`
		}
		if got != want {
			t.Errorf("windows %v:\n%s\nwant\n%s", windows, got, want)
		}
	}
}

// The shell of this system understands them, in a home folder whose name has a space.
func TestTheShellTakesTheWords(t *testing.T) {
	w := words{runtime.GOOS == "windows"}
	home := filepath.Join(t.TempDir(), "Anna B")
	fresh := filepath.Join(home, filepath.FromSlash(w.freshPath()))
	self, err := os.ReadFile(os.Args[0])
	if err := errors.Join(err, os.MkdirAll(filepath.Dir(fresh), 0o700), os.WriteFile(fresh, self, 0o600)); err != nil {
		t.Fatal(err)
	}
	run := func(command string) string {
		t.Helper()
		cmd := throughShell(command)
		cmd.Env = append(os.Environ(), "HOME="+home, "LocalAppData="+filepath.Join(home, "AppData", "Local"), fmt.Sprintf("DMC_TEST_FAR=dmc-agent 0.4.1, protocol 1, %s/%s", runtime.GOOS, runtime.GOARCH))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", command, err, out)
		}
		return string(out)
	}
	if is, ok := programSays(run(w.try())); !ok || is != (what{"0.4.1", runtime.GOOS, runtime.GOARCH}) {
		t.Errorf("the new program says %+v", is)
	}
	if free, ok := freeOf(w.windows, run(w.room())); !ok || free < 1<<20 {
		t.Errorf("%d bytes are free, %v", free, ok)
	}
	run(w.drop())
	if _, err := os.Lstat(fresh); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the new program is still there: %v", err)
	}
	run(w.drop()) // without the file it is no error either

	if w.windows { // a program that still runs cannot be deleted there, and del itself ends well
		if err := os.WriteFile(fresh, self, 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(fresh)
		cmd.Env = append(os.Environ(), "DMC_TEST_FAR=sleep")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { cmd.Process.Kill(); cmd.Wait() }()
		del := throughShell(w.drop())
		del.Env = append(os.Environ(), "LocalAppData="+filepath.Join(home, "AppData", "Local"))
		if out, err := del.CombinedOutput(); err == nil || len(out) == 0 {
			t.Errorf("a program that runs was deleted: %v\n%s", err, out)
		}
	}
}

func TestWhatAProgramSaysItIs(t *testing.T) {
	for text, want := range map[string]what{
		"dmc-agent 0.4.1, protocol 1, windows/amd64\r\n":                    {"0.4.1", "windows", "amd64"},
		"Last login: today\ndmc-agent 0.4.1-pre, protocol 2, linux/arm64\n": {"0.4.1-pre", "linux", "arm64"},
		"dmc-agent dev, protocol 1, linux/amd64":                            {"dev", "linux", "amd64"},
		"dmc 0.4.1, protocol 1, linux/amd64\n":                              {},
		"dmc-agent 0.4.1; reboot, protocol 1, linux/amd64\n":                {},
		"dmc-agent $(reboot), protocol 1, linux/amd64\n":                    {},
		"dmc-agent 0.4.1, protocol 1, linux/../x\n":                         {},
		"": {},
	} {
		if got, ok := programSays(text); got != want || ok != (want != what{}) {
			t.Errorf("%q: %+v, %v", text, got, ok)
		}
	}
}

func TestHowMuchIsFree(t *testing.T) {
	const head = "Filesystem     1024-blocks     Used Available Capacity Mounted on\n"
	for _, c := range []struct {
		windows bool
		said    string
		free    int64
		ok      bool
	}{
		{true, "54383632384\r\n", 54383632384, true}, {true, "", 0, false}, {true, "Get-Item : no\r\n", 0, false},
		{false, head + "/dev/sda1 1000 200 800 20% /home\n", 800 << 10, true}, {false, head, 0, false}, {false, "", 0, false},
	} {
		if free, ok := freeOf(c.windows, c.said); ok != c.ok || ok && free != c.free {
			t.Errorf("%q: %d, %v", c.said, free, ok)
		}
	}
}

// How ssh and what it starts have ended: that decides whether something is known about the other side.
func TestHowACommandThereEnds(t *testing.T) {
	for says, want := range map[string]struct {
		code     int
		said     string
		answered bool
	}{
		"2 fails: dmc-agent: that is another file":                                 {2, "dmc-agent: that is another file", true},
		"1 says: A remark.\nIt is too late for that.":                              {1, "It is too late for that.", true},
		"255 fails: Connection closed by 192.0.2.7":                                {255, "Connection closed by 192.0.2.7", false},
		"255 fails: @ WARNING: " + otherKey + "! @\nHost key verification failed.": {255, otherKey, false},
		"sleep": {-1, "it has not ended within 0.1 s", false},
	} {
		t.Setenv("DMC_TEST_FAR", says)
		within := time.Minute
		if says == "sleep" {
			within = 100 * time.Millisecond
		}
		_, err := goThere(context.Background(), within, os.Args[0], nil)
		var e *unwell
		if !errors.As(err, &e) || e.code != want.code || e.Error() != want.said || answered(err) != want.answered {
			t.Errorf("%q: %v, %+v", says, err, e)
		}
	}
	t.Setenv("DMC_TEST_FAR", "fine")
	if out, err := goThere(context.Background(), time.Minute, os.Args[0], nil); err != nil || strings.TrimSpace(out) != "fine" {
		t.Errorf("%q, %v", out, err)
	}
	ctx, stop := context.WithCancel(context.Background())
	stop()
	if _, err := goThere(ctx, time.Minute, os.Args[0], nil); err == nil || answered(err) {
		t.Errorf("after Ctrl+C: %v", err)
	}
	if _, err := goThere(context.Background(), time.Minute, filepath.Join(t.TempDir(), "none"), nil); err == nil || answered(err) {
		t.Errorf("without a program: %v", err)
	}
}

// What dmc-agent says is the reason, and not what ssh has said before it.
func TestWhyTheAgentSaysNo(t *testing.T) {
	for says, want := range map[string]string{
		"Only for members of the shop.\nBe kind. before: A remark.\nIt is too late for that.": "It is too late for that",
		"Only for members of the shop.\ndmc-agent: update takes a version. before: Welcome":   "update takes a version",
		"1 fails: The system cannot find the path specified.":                                 "The system cannot find the path specified",
	} {
		t.Setenv("DMC_TEST_FAR", says)
		text, err := goThere(context.Background(), time.Minute, os.Args[0], nil)
		if got := whyNot(text, err); !answered(err) || got != want {
			t.Errorf("%q: %q, %v", says, got, err)
		}
	}
}

// scp goes the way of the jobs, and the real one takes these arguments: it gets as far as a port at which nobody listens.
func TestTheCopyGoesTheWayOfAJob(t *testing.T) {
	ssh, err := link.SSH()
	if err != nil {
		t.Skip(err)
	}
	args := scpArgs(ssh, "win-2", "a file", "b/c")
	for _, o := range link.Options() {
		if o != "-T" && !slices.Contains(args, o) {
			t.Errorf("%q is missing in %q", o, args)
		}
	}
	if slices.Contains(args, "-T") || !slices.Equal(args[len(args)-5:], []string{"-S", ssh, "--", "a file", "win-2:b/c"}) {
		t.Errorf("%q", args)
	}
	scp, err := scpBeside(ssh)
	if err != nil {
		t.Skip(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0") // a port of the system itself can be one that says nothing at all
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	dir := t.TempDir()
	config, file := filepath.Join(dir, "config"), filepath.Join(dir, "file")
	if err := errors.Join(os.WriteFile(config, fmt.Appendf(nil, "Host win-2\n  HostName 127.0.0.1\n  Port %d\n", port), 0o600), os.WriteFile(file, []byte("x"), 0o600)); err != nil {
		t.Fatal(err)
	}
	_, err = goThere(context.Background(), time.Minute, scp, append([]string{"-F", config}, scpArgs(ssh, "win-2", file, "b/c")...))
	if err == nil || !strings.HasSuffix(err.Error(), "Connection refused") || answered(err) {
		t.Errorf("%v", err)
	}
}

// What dmc-agent of this version says about an update is what dmc agent update reads.
func TestTheStatusOfThisVersion(t *testing.T) {
	until := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	b, err := json.Marshal(host.Status{Format: host.StatusFormat, Machine: "win-2", Lacks: []string{"an older server"},
		Update:  &host.Renewing{Version: "0.4.1", Step: host.Changes, Why: "j1 of shop runs here", Until: until},
		Updated: &conf.Tried{Program: conf.Program{Version: "0.4.0"}, Why: "it has said nothing"}})
	if err != nil {
		t.Fatal(err)
	}
	s, err := readStatus("welcome\n" + string(b))
	if err != nil || s.Machine != "win-2" || !s.waitsFor("0.4.1") || *s.Update != (farUpdate{"0.4.1", farChanges, "j1 of shop runs here", until}) ||
		*s.Updated != (farEnd{"0.4.0", "it has said nothing"}) || len(s.Lacks) != 1 {
		t.Errorf("%+v, %v", s, err)
	}
}
