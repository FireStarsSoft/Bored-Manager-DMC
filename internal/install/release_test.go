package install

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// The lines that are tried here are those that people read.
func TestTheLinesOfTheReadme(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []way{unix, powershell} {
		script, err := os.ReadFile("../../" + w.name)
		if err != nil {
			t.Fatal(err)
		}
		agent := strings.ReplaceAll(w.word, "WORDS", "agent")
		see(t, string(readme), w.plain+"\n", agent+"\n")
		see(t, string(script), w.plain+"\n")
		if bytes.IndexFunc(script, func(r rune) bool { return r > 126 || r == '\r' }) >= 0 { // iex and sh read it in whatever code page there is
			t.Errorf("%s is not plain ASCII with LF", w.name)
		}
	}
}

func TestFilesOfARelease(t *testing.T) {
	if testing.Short() {
		t.Skip("it builds six programs")
	}
	for _, tool := range []string{"go", "sh"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no ", tool, " here")
		}
	}
	dir := filepath.Join(t.TempDir(), "release")
	if out, err := exec.Command("sh", "../../packaging/release.sh", "v9.8.7", filepath.ToSlash(dir)).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	files := map[string][]byte{}
	for _, f := range list {
		names = append(names, f.Name())
		if files[f.Name()], err = os.ReadFile(filepath.Join(dir, f.Name())); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(names, assets) {
		t.Fatalf("release.sh makes %q, and the scripts are tried with %q", names, assets)
	}
	want := ""
	for _, name := range names {
		if name != "SHA256SUMS" {
			want += fmt.Sprintf("%x  %s\n", sha256.Sum256(files[name]), name)
		}
	}
	if got := string(files["SHA256SUMS"]); got != want {
		t.Errorf("SHA256SUMS:\n%swant:\n%s", got, want)
	}
	if out, err := exec.Command("sh", "../../packaging/release.sh", "9.8.7", filepath.ToSlash(dir)).CombinedOutput(); err == nil {
		t.Errorf("it has made a release over another one: %s", out)
	}

	// The real programs, as the script puts them here.
	w := unix
	if runtime.GOOS == "windows" {
		w = powershell
	}
	g := newGithub(t)
	g.releases["v9.8.7"], g.latest = files, "v9.8.7"
	c := newComputer(t, w, g)
	out, code := c.run(t, w.line(g, ""))
	see(t, out, "(dmc 9.8.7).")
	if code != 0 {
		t.Errorf("exit code %d", code)
	}
}

// THIRD_PARTY_LICENSES has every module that goes into a program of a release, and its whole licence.
func TestThirdPartyLicenses(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go here")
	}
	b, err := os.ReadFile("../../THIRD_PARTY_LICENSES")
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	root, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		t.Fatal(err)
	}
	whole := func(dir string) {
		t.Helper()
		found := 0
		for _, name := range []string{"LICENSE", "COPYING", "PATENTS", "NOTICE"} {
			one, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				continue
			}
			if name != "PATENTS" {
				found++
			}
			if !strings.Contains(text, strings.TrimSpace(strings.ReplaceAll(string(one), "\r\n", "\n"))) {
				t.Errorf("the text of %s in %s is not in the file", name, dir)
			}
		}
		if found == 0 {
			t.Errorf("no licence in %s", dir)
		}
	}
	whole(strings.TrimSpace(string(root)))

	in := map[string]map[string]bool{} // for each module the programs that it goes into
	for _, name := range assets {
		program, isProgram := strings.CutPrefix(strings.TrimSuffix(name, ".exe"), "dmc-")
		if !isProgram {
			continue
		}
		part := strings.Split(program, "-")
		of := "dmc"
		if part[0] == "agent" {
			of, part = "dmc-agent", part[1:]
		}
		cmd := exec.Command("go", "list", "-deps", "-json=Module", "../../cmd/"+of)
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+part[0], "GOARCH="+part[1])
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		for d := json.NewDecoder(bytes.NewReader(out)); d.More(); {
			var p struct {
				Module *struct {
					Path, Version, Dir string
					Main               bool
				}
			}
			if err := d.Decode(&p); err != nil {
				t.Fatal(err)
			}
			if p.Module == nil || p.Module.Main {
				continue
			}
			key := p.Module.Path + " " + p.Module.Version
			if in[key] == nil {
				in[key] = map[string]bool{}
				whole(p.Module.Dir)
			}
			in[key][of+" for "+part[0]] = true
		}
	}
	bar := strings.Repeat("=", 80) + "\n"
	parts := strings.Split(text, bar) // the head, and then for each work its name and its text
	var listed []string
	for i := 3; i < len(parts); i += 2 { // the first is Go
		name, where, _ := strings.Cut(strings.TrimSpace(parts[i]), "\n")
		listed = append(listed, name)
		want := "in dmc and dmc-agent, for every system"
		if len(in[name]) == 1 {
			for one := range in[name] {
				want = "in " + strings.Replace(one, "linux", "Linux", 1)
			}
		} else if len(in[name]) != 4 {
			want = fmt.Sprint(in[name])
		}
		if where != want {
			t.Errorf("%s: %q, and it is %q", name, where, want)
		}
	}
	var linked []string
	for name := range in {
		linked = append(linked, name)
	}
	slices.Sort(linked)
	slices.Sort(listed)
	if !slices.Equal(linked, listed) {
		t.Errorf("linked are %q, and the file has %q", linked, listed)
	}
}
