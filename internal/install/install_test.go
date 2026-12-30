package install

import (
	"fmt"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// terminal is somebody in front of a terminal.
type terminal struct {
	in   *os.File
	wait func() (code int) // for the end of the command
	mu   sync.Mutex
	out  []byte
}

func (c *terminal) read(from *os.File) (end chan struct{}) {
	end = make(chan struct{})
	go func() {
		defer close(end)
		b := make([]byte, 4096)
		for {
			n, err := from.Read(b)
			c.mu.Lock()
			c.out = append(c.out, b[:n]...)
			c.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	return end
}

func (c *terminal) output() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return string(c.out)
}

// answer waits for a question and types.
func (c *terminal) answer(t *testing.T, question, keys string) {
	t.Helper()
	c.meanwhile(t, question, func() { c.in.WriteString(keys + "\r") })
}

// meanwhile waits for a question and does something else.
func (c *terminal) meanwhile(t *testing.T, question string, do func()) {
	t.Helper()
	for end := time.Now().Add(time.Minute); !strings.Contains(c.output(), question); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%q did not come:\n%s", question, c.output())
		}
	}
	do()
}

func TestTheFirstTimeAndAgain(t *testing.T) {
	each(t, func(t *testing.T, w way, g *github, c *computer) {
		want := map[string]int{unix.name: 2, powershell.name: 1}[w.name] // with the other name, which TestTheOtherName looks at
		g.release(t, "0.3.0")
		out, code := c.run(t, w.line(g, ""))
		see(t, out, "Installed: ", "(dmc 0.3.0).", "is not in your PATH, so type ")
		if code != 0 {
			t.Errorf("exit code %d", code)
		}
		c.has(t, "dmc", "0.3.0")
		if n := len(c.files(t)); n != want {
			t.Errorf("%d files, not only the program: %v", n, slices.Collect(maps.Keys(c.files(t))))
		}
		if got := g.loaded(); len(got) != 2 || got[0] != "SHA256SUMS" || !slices.Contains(assets, got[1]) {
			t.Errorf("it has loaded %q", got)
		}

		out, code = c.run(t, w.line(g, ""))
		see(t, out, "dmc 0.3.0 is up to date: ")
		if got := g.loaded(); code != 0 || !slices.Equal(got, []string{"SHA256SUMS"}) {
			t.Errorf("exit code %d, and it has loaded %q", code, got)
		}

		g.release(t, "0.4.0")
		out, code = c.run(t, w.line(g, ""))
		see(t, out, "Updated: ", " was dmc 0.3.0 and is dmc 0.4.0 now.")
		if code != 0 {
			t.Errorf("exit code %d", code)
		}
		c.has(t, "dmc", "0.4.0")

		// Back to one that worked, and not to one that never was.
		for _, word := range []string{"v0.3.0", "0.3.0"} {
			if out, code = c.run(t, w.line(g, word)); code != 0 {
				t.Errorf("exit code %d: %s", code, out)
			}
			c.has(t, "dmc", "0.3.0")
		}
		out, code = c.run(t, w.line(g, "v9.0.0"))
		see(t, out, "there is no release v9.0.0. ", "Nothing was installed.")
		if code != 1 {
			t.Errorf("exit code %d", code)
		}
		if n := len(c.files(t)); n != want {
			t.Errorf("%d files, not only the program: %v", n, slices.Collect(maps.Keys(c.files(t))))
		}
	})
}

// The name that opens the screen is a link beside dmc. What somebody else has put there stays.
func TestTheOtherName(t *testing.T) {
	g := newGithub(t)
	c := newComputer(t, unix, g)
	const name = ".local/bin/devmachinescontroller"
	path := filepath.Join(c.home, filepath.FromSlash(name))
	try := func(want string, parts ...string) {
		t.Helper()
		out, code := c.run(t, unix.line(g, ""))
		see(t, out, parts...)
		if len(parts) == 0 && strings.Contains(out, "devmachinescontroller") {
			t.Errorf("it speaks of the other name: %s", out)
		}
		if got := c.files(t)[name]; code != 0 || got != want {
			t.Errorf("exit code %d, and there is %q, not %q", code, got, want)
		}
	}
	const ours, new, left = "a link to dmc", "The name devmachinescontroller opens the screen of dmc.", "devmachinescontroller is not from here, so it stays as it is. The screen opens with "
	g.release(t, "0.3.0")
	try(ours, "Installed: ", new)
	try(ours)
	g.release(t, "0.4.0")
	try(ours, "Updated: ")
	os.Remove(path)
	try(ours, "is up to date", new) // it came with a version that had no such name
	os.Remove(path)
	c.shell(t, `ln -s "$HOME/.local/bin/dmc" "$1"`, path) // by hand
	try("a link to " + c.shell(t, `readlink "$1"`, path))

	os.Remove(path)
	c.shell(t, `ln -s other "$1"`, path) // it leads to nothing
	try("a link to other", "is up to date", left)
	os.Remove(path)
	if err := os.WriteFile(path, []byte("of anna"), 0o600); err != nil {
		t.Fatal(err)
	}
	g.release(t, "0.5.0")
	try("of anna", "Updated: ", left)
	c.has(t, "dmc", "0.5.0")

	os.Remove(path)
	c.tool(t, "ln", "exit 1")
	try("", "is up to date", "devmachinescontroller cannot be made. The screen opens with ")
}

// Whatever does not come as it should: the old program stays, nothing else is left, and each trouble has its own sentence.
func TestWhatDoesNotCome(t *testing.T) {
	each(t, func(t *testing.T, w way, g *github, c *computer) {
		g.release(t, "0.3.0")
		c.put(t, "dmc", "0.2.0")
		before := c.files(t)
		seen := map[string]string{}
		try := func(name string, parts ...string) {
			t.Helper()
			out, code := c.run(t, w.line(g, ""))
			see(t, out, parts...)
			if code != 1 {
				t.Errorf("%s: exit code %d", name, code)
			}
			if !maps.Equal(before, c.files(t)) {
				t.Errorf("%s: something has changed: %v", name, slices.Collect(maps.Keys(c.files(t))))
			}
			_, seen[name], _ = strings.Cut(out, w.name+": ")
		}
		for status, part := range map[int]string{404: "there is no release at ", 403: "limits how often", 429: "limits how often", 500: "a problem of its own (it says 500)", 503: "a problem of its own (it says 503)"} {
			g.let(func() { g.status = status })
			try(fmt.Sprint(status), part, "Nothing was installed.")
		}
		g.let(func() { g.status = 0 })

		g.let(func() { g.latest = "" })
		try("no release", "there is no release at ", "README.md there says how to build dmc from its source.")
		g.let(func() { g.latest = "v0.3.0" })

		g.let(func() { g.cut = true })
		try("a cut", map[string]string{unix.name: "the download did not work", powershell.name: "Nothing was installed."}[w.name])
		g.let(func() { g.cut = false })

		change := func(name, version string, listed bool) { // the programs, and with listed their hashes too
			g.mu.Lock()
			defer g.mu.Unlock()
			for _, a := range assets {
				if strings.HasPrefix(a, "dmc-linux") || strings.HasPrefix(a, "dmc-windows") {
					g.releases["v0.3.0"][a] = built(t, name, version)
				}
			}
			if listed {
				g.releases["v0.3.0"]["SHA256SUMS"] = sums(g.releases["v0.3.0"])
			}
		}
		change("dmc", "0.3.1", false)
		try("a wrong hash", "is not the one in SHA256SUMS", "Nothing was installed.")
		change("dmc", "broken", true)
		try("a program that does not start", "does not start on this computer.", "Nothing was replaced.")
		change("other", "0.3.0", true)
		try("another program", "does not start on this computer.", "Nothing was replaced.")
		g.let(func() { g.releases["v0.3.0"]["SHA256SUMS"] = []byte("<html>nothing of this kind</html>\n") })
		try("no such file", "this release has no file dmc-")

		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		l.Close()
		c.env = append(c.env, "DMC_RELEASES=http://"+l.Addr().String()+"/releases")
		try("no network", "the download did not work", "Check the network", "Nothing was installed.")

		apart := map[string]bool{}
		for _, name := range []string{"no release", "403", "500", "a wrong hash", "no network"} {
			apart[seen[name]] = true
		}
		if len(apart) != 5 {
			t.Errorf("two of these say the same: %q", seen)
		}
	})
}

// Who is refused gets no file and no folder, and nothing is asked of the server.
func TestWhoIsRefused(t *testing.T) {
	each(t, func(t *testing.T, w way, g *github, c *computer) {
		g.release(t, "0.3.0")
		try := func(words, part string, env ...string) {
			t.Helper()
			mine := *c
			mine.env = append(slices.Clone(c.env), env...)
			out, code := mine.run(t, w.line(g, words))
			see(t, out, part, "Nothing was changed.")
			if got := g.loaded(); code != 2 || len(got) > 0 || len(c.files(t)) > 0 {
				t.Errorf("exit code %d, and it has loaded %q", code, got)
			}
			if strings.Contains(out, "dmc-join-") {
				t.Errorf("a secret was repeated: %s", out)
			}
		}
		try("--join dmc-join-1.AbC", "only two words can stand here")
		try("vista", "only two words can stand here")
		try("", "has to begin with https://", "DMC_RELEASES=http://192.0.2.10/releases")
		try("", "has to begin with https://", "DMC_RELEASES=http://127.0.0.1.example/releases")
		if w.name == powershell.name {
			try("", "not as administrator", "DMC_TEST_ADMINISTRATOR=yes")
			try("agent", "not as administrator", "DMC_TEST_ADMINISTRATOR=yes")
			try("", "this computer is ARM64", "PROCESSOR_ARCHITEW6432=ARM64")
			return
		}
		c.tool(t, "uname", `[ "$1" = -m ] && echo riscv64 || echo Linux`)
		try("", "this computer is riscv64")
		c.tool(t, "uname", `echo MINGW64_NT-10.0`)
		try("", "has a line for PowerShell")
		c.tool(t, "uname", `[ "$1" = -m ] && echo x86_64 || echo Linux`)
		c.tool(t, "id", "echo 0")
		try("", "not as root")
		try("agent", "not as root")
	})
}

func TestTheAgent(t *testing.T) {
	each(t, func(t *testing.T, w way, g *github, c *computer) {
		g.release(t, "0.3.0")
		out, code := c.run(t, w.line(g, "agent"))
		see(t, out, "dmc-agent 0.3.0 installs, and nobody can be asked")
		if code != given || len(c.files(t)) != 0 {
			t.Errorf("exit code %d, and these are left: %v", code, slices.Collect(maps.Keys(c.files(t))))
		}
		if w.name == powershell.name { // Start-Process would lose the exit code of an installer that has ended early: this fails when the script goes back to it
			c.env = append(c.env, "DMC_TEST_START=slow")
			if out, code = c.run(t, w.line(g, "agent")); code != given {
				t.Errorf("exit code %d of an installer that ends at once: %s", code, out)
			}
			c.env = append(c.env, "DMC_TEST_START=")
		}
		if out, code = c.run(t, w.line(g, "agent v0.4.0")); code != 1 {
			t.Errorf("exit code %d: %s", code, out)
		}

		// The one that is there already looks at the computer again.
		c.put(t, "dmc-agent", "0.3.0")
		g.loaded()
		out, code = c.run(t, w.line(g, "agent"))
		see(t, out, "dmc-agent 0.3.0 is up to date: ", "dmc-agent 0.3.0 installs")
		if got := g.loaded(); code != given || !slices.Equal(got, []string{"SHA256SUMS"}) {
			t.Errorf("exit code %d, and it has loaded %q", code, got)
		}

		// An update would restart it, and nobody can say yes.
		c.put(t, "dmc-agent", "0.2.0")
		out, code = c.run(t, w.line(g, "agent"))
		see(t, out, "dmc-agent 0.2.0 is installed here.", "nothing was changed")
		if got := g.loaded(); code != 10 || strings.Contains(out, "installs") || !slices.Equal(got, []string{"SHA256SUMS"}) {
			t.Errorf("exit code %d, and it has loaded %q: %s", code, got, out)
		}
		c.has(t, "dmc-agent", "0.2.0")
	})
}

// The script comes through a pipe, and the questions still reach the person at the terminal.
func TestTheQuestions(t *testing.T) {
	each(t, func(t *testing.T, w way, g *github, c *computer) {
		if w.name == unix.name && runtime.GOOS == "windows" {
			t.Skip("Git has no terminal of this kind")
		}
		g.release(t, "0.3.0")
		profile, had, added := filepath.Join(c.home, ".bashrc"), "alias ll='ls -l' # no end of the line", "\nexport PATH=\"$HOME/.local/bin:$PATH\"\n"
		if w.name == powershell.name {
			profile, had, added = filepath.Join(c.home, "registry"), `%SystemRoot%\test;`, filepath.Join(c.home, `.local\bin`)
		}
		if err := os.WriteFile(profile, []byte(had), 0o600); err != nil {
			t.Fatal(err)
		}
		talk := func(words string, pairs ...string) (out string, code int) {
			t.Helper()
			s := begin(t, c.command(w.line(g, words)), c.env, c.home)
			for i := 0; i < len(pairs); i += 2 {
				s.answer(t, pairs[i], pairs[i+1])
			}
			code = s.wait()
			return c.end(t, s.output(), code)
		}
		inPath := func(want string) {
			t.Helper()
			if b, _ := os.ReadFile(profile); string(b) != want {
				t.Errorf("%s has %q, not %q", profile, b, want)
			}
		}
		const path = "is not in your PATH. Add it"
		for _, no := range []string{"", "n", "yess"} {
			out, code := talk("", path, no)
			see(t, out, "is not in your PATH, so type ")
			if code != 0 {
				t.Errorf("exit code %d", code)
			}
			inPath(had)
		}
		out, code := talk("", path, "y")
		see(t, out, "dmc 0.3.0 is up to date", "Added.")
		if code != 0 {
			t.Errorf("exit code %d", code)
		}
		inPath(had + added)
		if out, _ = talk(""); strings.Contains(out, "Add it") { // this terminal does not know it yet
			t.Errorf("it asks again: %s", out)
		}
		inPath(had + added)

		out, code = talk("agent", "dmc-agent 0.3.0 asks: ", "blue")
		see(t, out, "it was told <blue>")
		if code != given {
			t.Errorf("exit code %d", code)
		}
		c.put(t, "dmc-agent", "0.2.0")
		const update = "dmc-agent 0.2.0 is installed here. An update restarts the agent. Update it?"
		out, code = talk("agent", update, "")
		see(t, out, "Left as it was.")
		if code != 1 || strings.Contains(out, "asks") {
			t.Errorf("exit code %d: %s", code, out)
		}
		out, code = talk("agent", update, "y", "dmc-agent 0.3.0 asks: ", "green")
		see(t, out, "it was told <green>")
		if code != given {
			t.Errorf("exit code %d", code)
		}
	})
}

// In a folder of the PATH there is nothing to add. What comes first there is named.
func TestInThePath(t *testing.T) {
	each(t, func(t *testing.T, w way, g *github, c *computer) {
		g.release(t, "0.3.0")
		i := slices.IndexFunc(c.env, func(v string) bool { return strings.HasPrefix(v, "PATH=") })
		c.env[i] += string(filepath.ListSeparator) + filepath.Join(c.home, ".local", "bin")
		for range 2 {
			if out, code := c.run(t, w.line(g, "")); code != 0 || strings.Contains(out, "PATH") {
				t.Errorf("exit code %d: %s", code, out)
			}
		}
		if err := os.WriteFile(filepath.Join(c.tools, "dmc"+w.end), built(t, "dmc", "0.1.0"), 0o700); err != nil {
			t.Fatal(err)
		}
		out, code := c.run(t, w.line(g, ""))
		see(t, out, "But the word dmc starts another program, ")
		if code != 0 {
			t.Errorf("exit code %d", code)
		}
	})
}

// A shell that gets only a part of a script does nothing with it, wherever it ends.
func TestHalfAScript(t *testing.T) {
	each(t, func(t *testing.T, w way, g *github, c *computer) {
		g.release(t, "0.3.0")
		whole := strings.TrimRight(string(g.scripts[w.name]), "\n")
		var ends []int
		for n := 0; n < len(whole); n += 197 {
			ends = append(ends, n)
		}
		for n := len(whole) - 60; n < len(whole); n++ {
			ends = append(ends, n)
		}
		if w.name == powershell.name { // all in one session, which also has to live on
			text := "$whole = irm " + g.URL + "/install.ps1\nforeach ($n in " + strings.Join(strings.Fields(strings.Trim(fmt.Sprint(ends), "[]")), ",") +
				") { try { $whole.Substring(0, $n) | iex } catch { } }\n$global:LASTEXITCODE = 0"
			if out, code := c.run(t, text); code != 0 {
				t.Errorf("exit code %d: %s", code, out)
			}
		} else {
			for _, n := range ends {
				cmd := exec.Command("sh", "-s", "--", "agent")
				cmd.Env, cmd.Dir, cmd.SysProcAttr, cmd.Stdin = c.env, c.home, alone(), strings.NewReader(whole[:n])
				cmd.Run()
			}
		}
		if got := g.loaded(); len(got) > 0 || len(c.files(t)) > 0 {
			t.Errorf("it has loaded %q, and there is %v", got, slices.Collect(maps.Keys(c.files(t))))
		}
		if out, code := c.run(t, w.line(g, "")); code != 0 { // so it was not for another reason
			t.Errorf("exit code %d: %s", code, out)
		}
	})
}

// The one at work goes on, also on Windows, which does not let anybody write over it.
func TestAProgramAtWork(t *testing.T) {
	each(t, func(t *testing.T, w way, g *github, c *computer) {
		if w.name == unix.name && runtime.GOOS == "windows" {
			t.Skip("Windows starts no program without .exe")
		}
		c.put(t, "dmc", "0.2.0")
		work := exec.Command(c.here(c.home, "dmc"), "work")
		in, err := work.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := work.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() {
			in.Close()
			if err := work.Wait(); err != nil {
				t.Errorf("the one at work: %v", err)
			}
		}()
		for _, version := range []string{"0.3.0", "0.4.0"} { // the second time, one of before is still in use
			g.release(t, version)
			out, code := c.run(t, w.line(g, ""))
			see(t, out, "Updated: ", "until you restart")
			if code != 0 {
				t.Errorf("exit code %d", code)
			}
			c.has(t, "dmc", version)
		}
	})
}

// Without a tool nothing is tried, and it is named.
func TestAToolIsMissing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the tools of Git are all in one folder")
	}
	g := newGithub(t)
	c := newComputer(t, unix, g)
	few := filepath.Join(t.TempDir(), "few")
	if err := os.Mkdir(few, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"sh", "sha256sum", "mktemp"} {
		path, err := exec.LookPath(name)
		if err == nil {
			err = os.Symlink(path, filepath.Join(few, name))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"uname", "id"} {
		if err := os.Rename(filepath.Join(c.tools, name), filepath.Join(few, name)); err != nil {
			t.Fatal(err)
		}
	}
	c.env = append(c.env, "PATH="+few)
	script, err := filepath.Abs("../../install.sh")
	if err != nil {
		t.Fatal(err)
	}
	out, code := c.run(t, "sh '"+script+"'")
	see(t, out, "the program curl is missing.", "Nothing was changed.")
	if code != 1 || len(c.files(t)) > 0 {
		t.Errorf("exit code %d", code)
	}
}

// zsh reads another file than bash.
func TestTheFileOfZsh(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Git has no terminal of this kind")
	}
	g := newGithub(t)
	g.release(t, "0.3.0")
	for _, dir := range []string{"", "of zsh"} {
		c := newComputer(t, unix, g)
		c.env = append(c.env, "SHELL=/usr/bin/zsh")
		if dir != "" {
			c.env = append(c.env, "ZDOTDIR="+filepath.Join(c.home, dir))
			if err := os.Mkdir(filepath.Join(c.home, dir), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		s := begin(t, c.command(unix.line(g, "")), c.env, c.home)
		s.answer(t, "is not in your PATH. Add it", "y")
		s.wait()
		var changed []string
		for name := range c.files(t) {
			if name != ".local/bin/dmc" && name != ".local/bin/devmachinescontroller" {
				changed = append(changed, name)
			}
		}
		if want := filepath.Join(dir, ".zshrc"); len(changed) != 1 || changed[0] != want {
			t.Errorf("it has written %q, not %q", changed, want)
		}
	}
}

// Another program can change the PATH while the question stands there.
func TestThePathChangesMeanwhile(t *testing.T) {
	g := newGithub(t)
	g.release(t, "0.3.0")
	c := newComputer(t, powershell, g)
	bin := filepath.Join(c.home, `.local\bin`)
	for now, want := range map[string]string{`C:\one;C:\other`: `C:\one;C:\other;` + bin, `C:\one;` + bin: `C:\one;` + bin} {
		path := filepath.Join(c.home, "registry")
		os.WriteFile(path, []byte(`C:\one`), 0o600)
		s := begin(t, c.command(powershell.line(g, "")), c.env, c.home)
		const question = "is not in your PATH. Add it"
		s.meanwhile(t, question, func() { os.WriteFile(path, []byte(now), 0o600) })
		s.answer(t, question, "y")
		s.wait()
		if b, _ := os.ReadFile(path); string(b) != want {
			t.Errorf("the PATH is %q, not %q", b, want)
		}
	}
}

// The type that the PATH has in the registry stays, and one that is no text is not touched.
func TestTheTypeOfThePath(t *testing.T) {
	g := newGithub(t)
	g.release(t, "0.3.0")
	for kind, want := range map[string]string{"String": "String", "ExpandString": "ExpandString", "None": "ExpandString", "MultiString": "", "Binary": ""} {
		c := newComputer(t, powershell, g)
		c.env = append(c.env, "DMC_TEST_KIND="+kind)
		s := begin(t, c.command(powershell.line(g, "")), c.env, c.home)
		if want != "" {
			s.answer(t, "is not in your PATH. Add it", "y")
		}
		code := s.wait()
		out, code := c.end(t, s.output(), code)
		if want == "" {
			see(t, out, "is not in your PATH, so type ", "has another form in the registry than usual")
		}
		if b, _ := os.ReadFile(filepath.Join(c.home, "registry.kind")); string(b) != want || code != 0 {
			t.Errorf("%s: it was written as %q, not %q, with exit code %d", kind, b, want, code)
		}
	}
}

// The right file that does not start is no program that is up to date: it is loaded again.
func TestTheRightFileDoesNotStart(t *testing.T) {
	each(t, func(t *testing.T, w way, g *github, c *computer) {
		g.release(t, "0.3.0")
		if w.name == unix.name && runtime.GOOS != "windows" { // Windows has no such right
			c.put(t, "dmc", "0.3.0")
			if err := os.Chmod(c.here(c.home, "dmc"), 0o600); err != nil {
				t.Fatal(err)
			}
			out, code := c.run(t, w.line(g, ""))
			see(t, out, "was a dmc that does not start and is dmc 0.3.0 now.")
			if code != 0 {
				t.Errorf("exit code %d", code)
			}
		}
		g.release(t, "broken")
		c.put(t, "dmc", "broken")
		out, code := c.run(t, w.line(g, ""))
		see(t, out, "the new program does not start on this computer.", "Nothing was replaced.")
		if code != 1 || strings.Contains(out, "up to date") {
			t.Errorf("exit code %d: %s", code, out)
		}
	})
}

// Trouble with this computer is not called one of the network, and each has a sentence.
func TestWhatCannotBeWritten(t *testing.T) {
	each(t, func(t *testing.T, w way, g *github, c *computer) {
		g.release(t, "0.3.0")
		try := func(part string) {
			t.Helper()
			out, code := c.run(t, w.line(g, ""))
			see(t, out, w.name+": ", part, "Nothing was installed.")
			if code != 1 || strings.Contains(out, "network") {
				t.Errorf("exit code %d: %s", code, out)
			}
			c.has(t, "dmc", "")
		}
		file := filepath.Join(c.home, ".local")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		try("cannot be written.")
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		if w.name == powershell.name {
			c.env = append(c.env, "DMC_TEST_WEB=full")
			try("Is the disk full?")
			c.env = append(c.env, "DMC_TEST_WEB=", "DMC_TEST_MOVE=yes")
			try("dmc.exe cannot be replaced (words of Windows).")
			c.put(t, "dmc", "0.2.0")
			c.run(t, w.line(g, ""))
			c.has(t, "dmc", "0.2.0")                    // it is back
			c.env = append(c.env, "DMC_TEST_MOVE=stop") // Ctrl-C between the two renames, which no catch sees
			c.start(t, c.command(w.line(g, "")))
			c.has(t, "dmc", "0.2.0")
			return
		}
		c.tool(t, "mktemp", "exit 1")
		try("cannot be written.")
		os.Remove(filepath.Join(c.tools, "mktemp"))
		c.tool(t, "mv", "exit 1")
		try("cannot be replaced.")
		os.Remove(filepath.Join(c.tools, "mv"))
		real, err := exec.LookPath("curl")
		if err != nil {
			real = filepath.Join(c.tools, "real", "curl")
			os.Mkdir(filepath.Dir(real), 0o700)
			if err := os.Rename(filepath.Join(c.tools, "curl"), real); err != nil {
				t.Fatal(err)
			}
		}
		c.tool(t, "curl", `case "$*" in *" -o "*) echo "curl: (23) Failure writing output" >&2; exit 23 ;; esac; exec '`+filepath.ToSlash(real)+`' "$@"`)
		try("Is the disk full?")
	})
}

func TestTheFileForArm(t *testing.T) {
	g := newGithub(t)
	g.release(t, "0.3.0")
	c := newComputer(t, unix, g)
	for _, name := range []string{"aarch64", "arm64"} {
		c.tool(t, "uname", `[ "$1" = -m ] && echo `+name+` || echo Linux`)
		for words, want := range map[string]string{"v0.3.0": "dmc-linux-arm64", "agent": "dmc-agent-linux-arm64"} {
			os.Remove(c.here(c.home, "dmc"))
			c.run(t, unix.line(g, words))
			if got := g.loaded(); !slices.Equal(got, []string{"SHA256SUMS", want}) {
				t.Errorf("%s: it has loaded %q, and not %s", name, got, want)
			}
		}
	}
}

// A server may send the script on, and not to another protocol: from https to http, anybody on the way could change what comes. Here it is the
// other way round, because this server has no certificate.
func TestAnotherProtocol(t *testing.T) {
	g := newGithub(t)
	g.release(t, "0.3.0")
	c := newComputer(t, unix, g)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	came := make(chan bool, 100)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			came <- true
			conn.Close()
		}
	}()
	defer l.Close()
	g.let(func() { g.away = "https://" + l.Addr().String() })
	out, code := c.run(t, unix.line(g, ""))
	see(t, out, "the download did not work")
	if code != 1 || len(came) > 0 {
		t.Errorf("exit code %d, and it was asked %d times there", code, len(came))
	}
}

// Windows PowerShell goes from https to http by itself, so the script looks where the hashes came from.
func TestHashesWithoutHttps(t *testing.T) {
	g := newGithub(t)
	c := newComputer(t, powershell, g)
	c.env = append(c.env, "DMC_TEST_WEB=http", "DMC_RELEASES=https://mirror.example/releases")
	out, code := c.run(t, powershell.line(g, ""))
	see(t, out, "to an address without https", "192.0.2.10", "Nothing was installed.")
	if code != 1 {
		t.Errorf("exit code %d", code)
	}
}

// Some companies let PowerShell run only a part of the language.
func TestConstrainedLanguage(t *testing.T) {
	g := newGithub(t)
	g.release(t, "0.3.0")
	c := newComputer(t, powershell, g)
	const limit = "$ExecutionContext.SessionState.LanguageMode = 'ConstrainedLanguage'; "
	out, code := c.start(t, []string{"powershell.exe", "-NoProfile", "-Command", limit + powershell.line(g, "")})
	see(t, out, "PowerShell runs here with a limited language", "Nothing was changed.")
	if code != 1 || strings.Contains(out, "core types") || len(g.loaded()) > 0 || len(c.files(t)) > 0 {
		t.Errorf("exit code %d: %s", code, out)
	}
	out, _ = c.start(t, []string{"powershell.exe", "-NoProfile", "-Command", limit + "try { " + powershell.line(g, "") + " } catch { }; \"it goes on with $LASTEXITCODE\""})
	see(t, out, "it goes on with 2")
	// A session can have been told to be silent about errors.
	out, code = c.start(t, []string{"powershell.exe", "-NoProfile", "-Command", "$ErrorActionPreference = 'SilentlyContinue'; " + limit + powershell.line(g, "")})
	if code != 1 || strings.Contains(out, "core types") || len(g.loaded()) > 0 {
		t.Errorf("silent, exit code %d: %s", code, out)
	}
}

// A script that has the line of the README in it ends with an error when the line does, or can catch it.
func TestTheLineInAScript(t *testing.T) {
	g := newGithub(t) // it has no release
	c := newComputer(t, powershell, g)
	file := filepath.Join(c.home, "ci.ps1")
	script := func(text string) (out string, code int) {
		t.Helper()
		if err := os.WriteFile(file, []byte(registry+text), 0o600); err != nil {
			t.Fatal(err)
		}
		return c.start(t, []string{"powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", file})
	}
	for _, words := range []string{"", "agent"} {
		line := powershell.line(g, words)
		if out, code := script(line + "\n'it goes on'\n"); code != 1 || strings.Contains(out, "it goes on") || !strings.Contains(out, "Nothing was installed.") {
			t.Errorf("%s: exit code %d: %s", line, code, out)
		}
		out, code := script("try { " + line + " } catch { \"caught $LASTEXITCODE\" }\n")
		see(t, out, "caught 1")
		if code != 0 {
			t.Errorf("%s: exit code %d: %s", line, code, out)
		}
	}
	g.release(t, "0.3.0")
	if out, code := script(powershell.line(g, "") + "\n'it goes on'\n"); code != 0 || !strings.Contains(out, "it goes on") {
		t.Errorf("exit code %d: %s", code, out)
	}
}
