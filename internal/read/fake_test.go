package read

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// With this variable the test program stands in for wsl.exe. It names a folder: calls gets a line for each call, running is what
// the list of distributions prints, and round is what one line on stdin gives.
const standIn = "DMC_TEST_WSL"

func TestMain(m *testing.M) {
	if dir := os.Getenv(standIn); dir != "" {
		os.Exit(asWSL(dir, os.Args[1:]))
	}
	os.Exit(m.Run())
}

func asWSL(dir string, args []string) int {
	note := func(name, text string) {
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			panic(err)
		}
		defer f.Close()
		fmt.Fprintln(f, text)
	}
	text := func(name string) string {
		b, _ := os.ReadFile(filepath.Join(dir, name))
		return string(b)
	}
	call, _ := json.Marshal(append([]string{os.Getenv("WSL_UTF8")}, args...))
	note("calls", string(call))
	if args[0] == "-l" {
		fmt.Print(text("running"))
		if text("running") == "" || strings.Contains(text("running"), " ") {
			return 1
		}
		return 0
	}
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		note("stdin", in.Text())
		switch r := text("round"); {
		case in.Text() != "go" || r == "hang":
		case r == "die":
			fmt.Fprintln(os.Stderr, "it broke")
			return 3
		case r == "endless":
			for {
				if _, err := fmt.Println(strings.Repeat("x", 1000)); err != nil {
					return 1
				}
			}
		default:
			fmt.Print(r)
		}
	}
	note("calls", "ended")
	return 0
}

// tree makes files below a new folder.
type tree struct {
	t    *testing.T
	root string
}

func newTree(t *testing.T) tree { return tree{t, t.TempDir()} }

func (f tree) put(path, text string) {
	f.t.Helper()
	p := filepath.Join(f.root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f tree) remove(path string) {
	f.t.Helper()
	if err := os.RemoveAll(filepath.Join(f.root, filepath.FromSlash(path))); err != nil {
		f.t.Fatal(err)
	}
}

// clock is moved by hand.
type clock struct{ at time.Time }

func newClock() *clock                { return &clock{time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)} }
func (c *clock) now() time.Time       { return c.at }
func (c *clock) pass(d time.Duration) { c.at = c.at.Add(d) }
func id(first string) string          { return first + strings.Repeat("0", 64-len(first)) }

func noRoom(string) (free, size int64, err error) { return 0, 0, os.ErrNotExist }
func someRoom(p string) (free, size int64, err error) {
	return int64(len(p)) << 30, int64(len(p)) << 31, nil
}

// fakeDocker answers like Docker, and keeps what it was asked. The lock is for all fields: every request has a goroutine.
type fakeDocker struct {
	sync.Mutex
	asked   []string // method, path and body
	list    string   // the answer about the containers
	info    string
	version string
	update  string
	status  int           // of an update
	state   string        // of one container; empty: it is gone
	broken  bool          // it answers with an error
	hangs   chan struct{} // it answers after this is closed
	addr    string
}

func newFakeDocker(t *testing.T) *fakeDocker {
	f := &fakeDocker{list: "[]", info: `{"ID":"docker-1","OSType":"linux"}`, version: "1.51", update: `{"Warnings":null}`, status: 200}
	s := httptest.NewServer(f)
	t.Cleanup(s.Close)
	f.addr = s.Listener.Addr().String()
	return f
}

func (f *fakeDocker) dial(ctx context.Context) (net.Conn, error) {
	return new(net.Dialer).DialContext(ctx, "tcp", f.addr)
}

func (f *fakeDocker) set(change func()) {
	f.Lock()
	defer f.Unlock()
	change()
}

// took returns what was asked since the last time.
func (f *fakeDocker) took() []string {
	f.Lock()
	defer f.Unlock()
	a := f.asked
	f.asked = nil
	return a
}

func (f *fakeDocker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.Lock()
	hangs := f.hangs
	f.Unlock()
	if hangs != nil {
		<-hangs
	}
	f.Lock()
	defer f.Unlock()
	f.asked = append(f.asked, strings.TrimSpace(r.Method+" "+r.URL.RequestURI()+" "+string(body)))
	switch path := r.URL.Path; {
	case f.broken:
		w.WriteHeader(500)
		io.WriteString(w, `{"message":"the disk is\u001b[31m full"}`)
	case path == "/_ping":
		w.Header().Set("Api-Version", f.version)
		io.WriteString(w, "OK")
	case path == "/v1.51/info":
		io.WriteString(w, f.info)
	case path == "/v1.51/containers/json":
		io.WriteString(w, f.list)
	case strings.HasSuffix(path, "/update"):
		if r.Header.Get("Content-Type") != "application/json" {
			w.WriteHeader(400)
			return
		}
		w.WriteHeader(f.status)
		io.WriteString(w, f.update)
	case f.state != "" && strings.HasPrefix(path, "/v1.51/containers/"):
		io.WriteString(w, `{"Id":"x","State":`+f.state+`,"Config":{"Env":["A=b"]}}`)
	default:
		w.WriteHeader(404)
	}
}

// container is one of the list.
func container(id, state, names, labels string) string {
	return fmt.Sprintf(`{"Id":%q,"State":%q,"Names":[%s],"Labels":{%s}}`, id, state, names, labels)
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
}
