package run

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/program"
)

func innerDmc() int { return 98 }

func TestExitCodeOf32Bits(t *testing.T) {
	dir := t.TempDir()
	path := write(t, filepath.Join(dir, "x.cmd"), "@exit -1073741510\r\n", 0o600) // 0xC000013A, as after a Ctrl-C
	code, last := runReal(t, []string{path}, nil)
	if code != 0xC000013A || !strings.Contains(last, " exit=3221225786 ") {
		t.Errorf("exit code %d, %s", code, last)
	}
}

var hard = []string{
	"plain", "a b", "", "a&b", "a & b", "&", "%PATH%", "100%", "%", "%%", "%cd%", `say "hi"`, `""`, `"a b"`, `{"a": "b c", "d": "%PATH%"}`, `&"a"&`, `"a" & "b"`, "^", "a^b", "^^ ^&",
	`c:\a b\`, `c:\ab\`, `\\x\y`, `a\"b\\"`, `\"\" \`, "(x)", "a|b", "<in", ">out", "!PATH!", "a,b;c=d", "it's", "*", "?", "~", "@x", "ü ế", "tab\there", "--x=a b", `"%"&%`,
}

// Every argument goes through a real batch file, which hands it on as those of npm do.
func TestBatchFile(t *testing.T) {
	read := tell(t)
	t.Setenv("DMC_TEST_EXE", os.Args[0])
	dir := filepath.Join(t.TempDir(), "with space & 100% (x)")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tool.cmd", "tool.BAT"} {
		path := write(t, filepath.Join(dir, name), "@echo off\r\nsetlocal\r\n\"%DMC_TEST_EXE%\" %*\r\n", 0o600)
		for _, args := range append([][]string{hard}, each(hard)...) {
			if code, _ := runReal(t, append([]string{path}, args...), nil); code != 7 {
				t.Errorf("%q: exit code %d", args, code)
			}
			if s := read(); !slices.Equal(s.Args, args) {
				t.Errorf("%q\narrives as\n%q", args, s.Args)
			}
		}
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*")); len(left) != 2 {
		t.Errorf("an argument was taken as an order: %q", left)
	}
	// By name, from PATH, without its ending.
	t.Setenv("PATH", dir+";"+os.Getenv("PATH"))
	if code, _ := runReal(t, []string{"tool", "a b"}, nil); code != 7 {
		t.Errorf("from PATH: exit code %d", code)
	}
}

func each(all []string) (one [][]string) {
	for _, a := range all {
		one = append(one, []string{a})
	}
	return one
}

// What a batch file itself sees of a plain word has no quotes.
func TestBatchFileComparesWords(t *testing.T) {
	path := write(t, filepath.Join(t.TempDir(), "x.cmd"), "@if %1==--fast exit 11\r\n@exit 12\r\n", 0o600)
	if code, _ := runReal(t, []string{path, "--fast"}, nil); code != 11 {
		t.Errorf("exit code %d", code)
	}
}

func TestBatchFileRefuses(t *testing.T) {
	path := write(t, filepath.Join(t.TempDir(), "x.cmd"), "@exit 1\r\n", 0o600)
	for _, arg := range []string{"a\nb", "a\rb", "a\x00b", strings.Repeat("x", 8100), `"`, `a"b&c`, `"&echo x&"`, `"a" "^"`, `"(" x`, `"a" b"`} {
		_, err := NewChild([]string{path, arg})
		if err == nil || cannotStart(err) != 0 { // 125 and code=2
			t.Errorf("%.10q: %v", arg, err)
		}
	}
}

func TestScripts(t *testing.T) {
	bin, dir := t.TempDir(), t.TempDir()
	read := tell(t)
	t.Setenv("DMC_TEST_EXE", os.Args[0])
	path := os.Getenv("PATH")
	t.Setenv("PATH", bin)
	script := func(name, first string) string { return write(t, filepath.Join(dir, name), first+"\necho\n", 0o600) }

	for _, first := range []string{"#!/usr/bin/env dmc-test-sh", "#!/bin/dmc-test-sh\r", "#! /usr/bin/env -S dmc-test-sh -e", "#!/bin/dmc-test-sh -e"} {
		file := script("x.sh", first)
		unable(t, []string{file}, 126, "asks for dmc-test-sh")
		shell := write(t, filepath.Join(bin, "dmc-test-sh.cmd"), "@\"%DMC_TEST_EXE%\" %*\r\n", 0o600)
		runReal(t, []string{file, "a b"}, nil)
		want := []string{filepath.ToSlash(file), "a b"}
		if strings.HasSuffix(first, "-e") {
			want = append([]string{"-e"}, want...)
		}
		if s := read(); !slices.Equal(s.Args, want) {
			t.Errorf("%q: %q", first, s.Args)
		}
		os.Remove(shell)
	}
	unable(t, []string{script("x.py", "print(1)")}, 126, "names no program")
	unable(t, []string{script("x.sh", "#!")}, 126, "names no program")

	// Beside gradlew.bat there is a gradlew for Linux.
	script("gradlew", "#!/bin/sh")
	write(t, filepath.Join(dir, "gradlew.bat"), "@exit 13\r\n", 0o600)
	if code, _ := runReal(t, []string{filepath.Join(dir, "gradlew")}, nil); code != 13 {
		t.Errorf("gradlew: exit code %d", code)
	}

	// The ways into WSL are no bash.
	apps := filepath.Join(t.TempDir(), "WindowsApps")
	os.Mkdir(apps, 0o700)
	write(t, filepath.Join(apps, "bash.exe"), "MZ", 0o600)
	t.Setenv("PATH", filepath.Join(os.Getenv("SystemRoot"), "System32")+";"+apps)
	unable(t, []string{script("y.sh", "#!/usr/bin/env bash")}, 126, "asks for bash")
	t.Setenv("PATH", path)
}

// The current folder is not searched; the message says what to write.
func TestCurrentFolder(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "dmc-test-here.cmd"), "@exit 14\r\n", 0o600)
	t.Chdir(dir)
	unable(t, []string{"dmc-test-here"}, 126, `.\dmc-test-here`)
	for _, name := range []string{`.\dmc-test-here`, "./dmc-test-here", "./dmc-test-here.cmd"} {
		if code, _ := runReal(t, []string{name}, nil); code != 14 {
			t.Errorf("%s: exit code %d", name, code)
		}
	}
}

// The real shell of Git, where it is installed: it must not read the arguments a second time.
func TestGitBash(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("there is no git")
	}
	root := filepath.Dir(filepath.Dir(git))
	bash := filepath.Join(root, "usr", "bin", "bash.exe")
	if _, err := os.Stat(bash); err != nil {
		if bash = filepath.Join(filepath.Dir(root), "usr", "bin", "bash.exe"); exec.Command(bash, "-c", "exit").Run() != nil {
			t.Skip("there is no bash of Git beside " + git)
		}
	}
	dir := t.TempDir()
	t.Chdir(dir)
	write(t, "a.txt", "", 0o600)
	write(t, "b.txt", "", 0o600)
	// No \\server\share here: the programs of Git ask the network for it when they start.
	args := []string{"*.txt", "a b", "it's", "~", "@a.txt", "{a,b}", "?.txt", `q"r`, `e\`, "$HOME", "[ab].txt", "", "a\nb", `^\(a\|b\)$`, `s/\\(a\\)/b/`, `x\\my share`, `x\\y*`, `a\"b \\"`, "\t", `c:\a b\`}
	t.Setenv("PATH", filepath.Dir(bash)+";"+os.Getenv("PATH"))
	write(t, "x.sh", "#!/usr/bin/env bash\nprintf '%s\\0' \"$@\" > out\nexit 15\n", 0o600)
	if code, _ := runReal(t, append([]string{"./x.sh"}, args...), nil); code != 15 {
		t.Errorf("exit code %d", code)
	}
	b, _ := os.ReadFile("out")
	if got := strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00"); !slices.Equal(got, args) {
		t.Errorf("arguments %q\nwant      %q", got, args)
	}
	// Both ways into it: the program itself, and the one in bin that only starts it.
	for _, path := range []string{bash, filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(bash))), "bin", "bash.exe")} {
		if _, err := os.Stat(path); err != nil {
			continue
		}
		if code, _ := runReal(t, []string{path, "-c", "true\nexit 16"}, nil); code != 16 {
			t.Errorf("%s: a script of two lines gives %d", path, code)
		}
	}
}

// Whether Windows takes the line is known before the seat.
func TestLongestLine(t *testing.T) {
	read := tell(t)
	n := program.MostLine - len(program.Line([]string{os.Args[0], ""})) + len(`""`)
	c, err := NewChild([]string{os.Args[0], strings.Repeat("x", n)})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(nil); err != nil {
		t.Fatal(err)
	}
	c.Wait()
	if s := read(); len(s.Args) != 1 || len(s.Args[0]) != n {
		t.Error("the longest one does not arrive")
	}
	if _, err := NewChild([]string{os.Args[0], strings.Repeat("x", n+1)}); err == nil || cannotStart(err) != 0 { // 125 and code=2
		t.Errorf("one more: %v", err)
	}
}
