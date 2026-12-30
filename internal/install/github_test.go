package install

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
)

// assets are the files of a release. TestFilesOfARelease compares them with those that packaging/release.sh makes, and github has no others:
// so the scripts look for the names that are there.
var assets = []string{
	"LICENSE", "SHA256SUMS", "THIRD_PARTY_LICENSES",
	"dmc-agent-linux-amd64", "dmc-agent-linux-arm64", "dmc-agent-windows-amd64.exe",
	"dmc-linux-amd64", "dmc-linux-arm64", "dmc-windows-amd64.exe",
}

// github is what the scripts see of GitHub.
type github struct {
	*httptest.Server
	mu       sync.Mutex
	releases map[string]map[string][]byte // the files of each version
	latest   string
	away     string            // where it sends those who ask for the newest release, in the place of its own address
	status   int               // what it answers to everything but the scripts; 0: as it should
	cut      bool              // it loses the connection in the middle of a program
	scripts  map[string][]byte // install.sh and install.ps1, when they are not those of this repository
	asked    []string          // for which files of a release
}

func newGithub(t *testing.T) *github {
	g := &github{releases: map[string]map[string][]byte{}, scripts: map[string][]byte{}}
	for _, name := range []string{"install.sh", "install.ps1"} {
		b, err := os.ReadFile("../../" + name)
		if err != nil {
			t.Fatal(err)
		}
		g.scripts[name] = b
	}
	g.Server = httptest.NewServer(http.HandlerFunc(g.serve))
	t.Cleanup(g.Close)
	return g
}

// release makes a release the newest one.
func (g *github) release(t *testing.T, version string) {
	t.Helper()
	files := map[string][]byte{}
	for _, name := range assets {
		if program, isProgram := strings.CutPrefix(name, "dmc"); isProgram {
			of := "dmc"
			if strings.HasPrefix(program, "-agent") {
				of = "dmc-agent"
			}
			files[name] = built(t, of, version)
		}
	}
	files["SHA256SUMS"] = sums(files)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.releases["v"+version], g.latest = files, "v"+version
}

// let changes how it works from now on. A server may still be at work for the script of before.
func (g *github) let(change func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	change()
}

func sums(files map[string][]byte) []byte {
	var b bytes.Buffer
	for _, name := range assets {
		if f, ok := files[name]; ok {
			fmt.Fprintf(&b, "%x  %s\n", sha256.Sum256(f), name)
		}
	}
	return b.Bytes()
}

func (g *github) serve(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/")
	if b, ok := g.scripts[path]; ok {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8") // as raw.githubusercontent.com
		w.Write(b)
		return
	}
	if name, ok := strings.CutPrefix(path, "releases/latest/download/"); ok && g.latest != "" && g.status == 0 {
		http.Redirect(w, r, g.away+"/releases/download/"+g.latest+"/"+name, http.StatusFound)
		return
	}
	g.asked = append(g.asked, path[strings.LastIndexByte(path, '/')+1:])
	version, name, _ := strings.Cut(strings.TrimPrefix(path, "releases/download/"), "/")
	b, ok := g.releases[version][name]
	switch {
	case g.status != 0:
		http.Error(w, "no", g.status)
	case !ok:
		http.NotFound(w, r)
	default:
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", fmt.Sprint(len(b)))
		if g.cut && strings.HasPrefix(name, "dmc") {
			w.Write(b[:len(b)/2])
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}
		w.Write(b)
	}
}

// loaded says which files of a release were asked for since the last time.
func (g *github) loaded() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	names := slices.Clone(g.asked)
	g.asked = nil
	return names
}
