package page

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/host"
	"github.com/FireStarsSoft/DevMachinesController/internal/pin"
)

// aBrowser is one that is installed here and can work without a window.
func aBrowser(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		for _, name := range []string{`Google\Chrome\Application\chrome.exe`, `Microsoft\Edge\Application\msedge.exe`} {
			for _, root := range []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"} {
				path := filepath.Join(os.Getenv(root), name)
				if _, err := os.Stat(path); err == nil && filepath.IsAbs(path) {
					return path
				}
			}
		}
	} else if os.Getuid() == 0 {
		t.Skip("a browser does not start for root")
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	t.Skip("neither Chrome nor Edge is here to run the script of the page")
	return ""
}

// browse opens an address in it, with a profile of its own and without a window. It speaks to this computer alone.
func (d *desk) browse(address string) {
	program := aBrowser(d.T)
	profile, err := os.MkdirTemp("", "dmc-page")
	if err != nil {
		d.Fatal(err)
	}
	var says bytes.Buffer
	x := exec.Command(program, "--headless", "--disable-gpu", "--user-data-dir="+profile, "--no-first-run", "--no-default-browser-check", "--disable-extensions",
		"--disable-background-networking", "--disable-component-update", "--disable-default-apps", "--disable-sync", "--disable-breakpad",
		"--disable-features=MediaRouter", // which looks for screens in the network
		"--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1", address)
	x.Stderr, x.WaitDelay = &says, 5*time.Second
	if err := startTied(x); err != nil {
		os.RemoveAll(profile)
		d.Fatal(err)
	}
	d.Cleanup(func() {
		x.Process.Kill()
		x.Wait()
		if d.Failed() {
			d.Logf("the browser: %s", says.String())
		}
		for end := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) { // its other programs end a little later
			if err := os.RemoveAll(profile); err == nil {
				return
			} else if time.Now().After(end) {
				d.Error(err)
				return
			}
		}
	})
}

// The page in a real browser, with its own script, rules and server; only the way to that server goes through this test, which puts a
// visitor into the page. See testdata/visitor.js for what he does.
func TestTheScriptOfThePage(t *testing.T) {
	aBrowser(t)
	visitor, err := os.ReadFile("testdata/visitor.js")
	if err != nil {
		t.Fatal(err)
	}
	code := aCode(t)
	stopped, joined := make(chan bool, 1), make(chan pin.Join, 2)
	var checks, joins atomic.Int32
	d := newDesk(t, func(d *desk) {
		d.o.Check = func(ctx context.Context, j pin.Join) Answer {
			if checks.Add(1) == 2 {
				<-ctx.Done()
				stopped <- true
			}
			return Answer{Machine: "win-2", Steps: []host.Step{{Name: "Port", State: host.StepOK, Text: "7443 answers in 2 ms"}}}
		}
		d.o.Connect = func(_ context.Context, j pin.Join, _ string, begin func() bool) Answer {
			joined <- j
			if joins.Add(1) == 1 {
				return Answer{Error: "it is away"}
			}
			begin()
			return Answer{Done: "connected as win-2."}
		}
	})
	v := d.page.now
	said := make(chan []string, 1)
	sum := sha256.Sum256(visitor)
	mayRun := "script-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "' "
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/line" {
			line := `cd ~; .\dmc-agent.exe install --join ` + code.Code() + " --jobs AAAAC3Nz\r\n"
			json.NewEncoder(w).Encode(map[string]string{"line": line, "only": code.Code(), "at": code.Address})
			return
		}
		if r.URL.Path == "/said" {
			var wrong []string
			if err := json.NewDecoder(r.Body).Decode(&wrong); err != nil {
				wrong = []string{err.Error()}
			}
			said <- wrong
			return
		}
		if r.Header.Get("Origin") == "http://"+r.Host {
			r.Header.Set("Origin", d.base())
		}
		r.Host = v.host
		if r.Method != http.MethodGet {
			v.ServeHTTP(w, r)
			return
		}
		page := httptest.NewRecorder()
		v.ServeHTTP(page, r)
		for name, values := range page.Header() {
			w.Header()[name] = values
		}
		w.Header().Set("Content-Security-Policy", strings.Replace(page.Header().Get("Content-Security-Policy"), "script-src ", mayRun, 1))
		w.WriteHeader(page.Code)
		w.Write([]byte(strings.Replace(page.Body.String(), "</body>", "<script>"+string(visitor)+"</script></body>", 1)))
	}))
	t.Cleanup(front.Close)
	d.browse(front.URL + "/" + v.token)

	select {
	case wrong := <-said:
		for _, text := range wrong {
			t.Error(text)
		}
	case <-time.After(90 * time.Second):
		t.Fatal("after 90 s the visitor has not said how it was")
	}
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Error("a check goes on after a field was changed")
	}
	if checks.Load() != 4 || joins.Load() != 2 || <-joined != code || <-joined != code {
		t.Errorf("%d checks, %d connections", checks.Load(), joins.Load())
	}
}
