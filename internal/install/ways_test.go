package install

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const raw = "https://raw.githubusercontent.com/FireStarsSoft/Bored-Manager-DMC/main/"

// way is one of the two scripts, on a system where it runs.
type way struct {
	name        string
	plain, word string // the lines of the README; WORDS stands for agent and a version
	end         string // of the name of a program
	here        func(home, program string) string
}

var (
	unix = way{"install.sh", "curl -fsSL " + raw + "install.sh | sh", "curl -fsSL " + raw + "install.sh | sh -s -- WORDS", "",
		func(home, program string) string { return filepath.Join(home, ".local", "bin", program) }}
	powershell = way{"install.ps1", "irm " + raw + "install.ps1 | iex", "& ([scriptblock]::Create((irm " + raw + "install.ps1))) WORDS", ".exe",
		func(home, program string) string {
			if program == "dmc-agent" {
				return filepath.Join(home, "AppData", "Local", "dmc-agent", "dmc-agent.exe")
			}
			return filepath.Join(home, ".local", "bin", program+".exe")
		}}
)

// line is what somebody pastes, with the address of g in the place of GitHub.
func (w way) line(g *github, words string) string {
	text := w.plain
	if words != "" {
		text = strings.ReplaceAll(w.word, "WORDS", words)
	}
	return strings.ReplaceAll(text, raw, g.URL+"/")
}

// each runs a test for every script that this system can run. The sh of Git runs install.sh on Windows too, with a uname that says Linux.
func each(t *testing.T, test func(t *testing.T, w way, g *github, c *computer)) {
	for _, w := range []way{unix, powershell} {
		t.Run(w.name, func(t *testing.T) {
			g := newGithub(t)
			test(t, w, g, newComputer(t, w, g))
		})
	}
}

// computer is a home folder and an environment of its own.
type computer struct {
	way
	home, tools string
	env         []string
}

func newComputer(t *testing.T, w way, g *github) *computer {
	t.Helper()
	dir := t.TempDir()
	c := &computer{way: w, home: filepath.Join(dir, "J\u00f6rg \u00c4nne"), tools: filepath.Join(dir, "tools")}
	for _, d := range []string{c.home, c.tools, filepath.Join(c.home, "AppData", "Local", "Temp")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	path := os.Getenv("PATH")
	if w.name == unix.name {
		if _, err := exec.LookPath("sh"); err != nil {
			t.Skip("no sh here")
		}
		c.tool(t, "uname", `[ "$1" = -m ] && echo x86_64 || echo Linux`)
		c.tool(t, "id", "echo 1000") // in a container the tests may run as root
		if _, err := exec.LookPath("curl"); err != nil {
			t.Log("no curl here: a stand-in does it")
			self, err := os.Executable()
			if err == nil {
				err = os.Symlink(self, filepath.Join(c.tools, "curl"))
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	} else if runtime.GOOS != "windows" {
		t.Skip("only on Windows")
	}
	// The dmc of this computer must not be found.
	path = strings.Join(slices.DeleteFunc(filepath.SplitList(path), func(dir string) bool {
		return strings.HasSuffix(filepath.ToSlash(dir), "/.local/bin")
	}), string(filepath.ListSeparator))
	c.env = slices.DeleteFunc(os.Environ(), func(v string) bool {
		name, _, _ := strings.Cut(strings.ToUpper(v), "=")
		return slices.Contains([]string{"HOME", "PATH", "SHELL", "ZDOTDIR", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "TEMP", "TMP", "TMPDIR", "DMC_RELEASES"}, name)
	})
	local := filepath.Join(c.home, "AppData", "Local")
	c.env = append(c.env, "HOME="+c.home, "USERPROFILE="+c.home, "SHELL=/bin/bash", "LOCALAPPDATA="+local, "TEMP="+filepath.Join(local, "Temp"), "TMP="+filepath.Join(local, "Temp"),
		"PATH="+c.tools+string(filepath.ListSeparator)+path, "DMC_RELEASES="+g.URL+"/releases", "DMC_TEST_REGISTRY="+filepath.Join(c.home, "registry"),
		"MSYS=winsymlinks:sys") // the ln of Git would make a copy
	return c
}

// tool puts a small script in front of a program of the system.
func (c *computer) tool(t *testing.T, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(c.tools, name), []byte("#!/bin/sh\n"+text+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
}

// registry stands before every line for PowerShell: what the script would read or write of the account is a file, and nothing is told to
// Windows. An alias goes before a function of the script.
const registry = `
$global:testkind = if ($env:DMC_TEST_KIND) { $env:DMC_TEST_KIND } else { 'ExpandString' }
function Get-Item {
	New-Object psobject | Add-Member ScriptMethod GetValue {
		if (Test-Path -LiteralPath $env:DMC_TEST_REGISTRY) { [IO.File]::ReadAllText($env:DMC_TEST_REGISTRY) }
		elseif ($global:testkind -eq 'MultiString') { ,@('C:\one', 'C:\two') } elseif ($global:testkind -eq 'None') { $args[1] } else { '%SystemRoot%\test;' }
	} -PassThru | Add-Member ScriptMethod GetValueKind { if ($global:testkind -eq 'None') { throw 'there is no such value' }; $global:testkind } -PassThru
}
function New-ItemProperty($path, $name, $propertytype, $value, [switch]$force) {
	[IO.File]::WriteAllText($env:DMC_TEST_REGISTRY, $value)
	[IO.File]::WriteAllText("$env:DMC_TEST_REGISTRY.kind", $propertytype)
}
function Test-Web($uri, [switch]$usebasicparsing, $timeoutsec, $outfile) {
	if ($env:DMC_TEST_WEB -eq 'full' -and $outfile) { throw (New-Object IO.IOException 'words of Windows', -2147024784) }
	if ($env:DMC_TEST_WEB -eq 'full') { return Microsoft.PowerShell.Utility\Invoke-WebRequest $uri -UseBasicParsing }
	New-Object psobject -Property @{ Content = 'x'; BaseResponse = New-Object psobject -Property @{ ResponseUri = [Uri]'http://192.0.2.10/SHA256SUMS' } }
}
function Test-Move($literalpath, $destination) {
	if ($env:DMC_TEST_MOVE -eq 'stop' -and $literalpath -like '*.dmc-install-*') { throw (New-Object Management.Automation.PipelineStoppedException) }
	if ($literalpath -like '*.dmc-install-*') { throw 'words of Windows' }
	Microsoft.PowerShell.Management\Move-Item -LiteralPath $literalpath $destination
}
if ($env:DMC_TEST_MOVE) { Set-Alias Move-Item Test-Move }
if ($env:DMC_TEST_WEB) { Set-Alias Invoke-WebRequest Test-Web }
function Test-Start($filepath, $argumentlist, [switch]$nonewwindow, [switch]$passthru) {
	Microsoft.PowerShell.Management\Start-Process -FilePath $filepath -ArgumentList $argumentlist -NoNewWindow -PassThru
	Start-Sleep 3 # a busy computer: the program has ended before anybody looks at it
}
if ($env:DMC_TEST_START) { Set-Alias Start-Process Test-Start }
function Send-Nothing { }
function Test-Fake { $env:DMC_TEST_ADMINISTRATOR -eq 'yes' }
Set-Alias Send-PathChange Send-Nothing
Set-Alias Test-Administrator Test-Fake
`

// command runs a line as a person's shell does. What PowerShell has in LASTEXITCODE comes at the end of the output.
func (c *computer) command(line string) []string {
	if c.name == unix.name {
		return []string{"sh", "-c", line}
	}
	return []string{"powershell.exe", "-NoProfile", "-Command", registry + "try { " + line + " } finally { [Console]::WriteLine(\"LAST=$LASTEXITCODE\") }"}
}

var last = regexp.MustCompile(`LAST=(\d+)`)

// run pastes the line where there is no terminal. It returns what was printed, and the exit code.
func (c *computer) run(t *testing.T, line string) (out string, code int) {
	t.Helper()
	out, code = c.start(t, c.command(line))
	return c.end(t, out, code)
}

// start runs a command to its end, where there is no terminal.
func (c *computer) start(t *testing.T, args []string) (out string, code int) {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env, cmd.Dir = c.env, c.home
	cmd.SysProcAttr = alone()
	cmd.WaitDelay = 10 * time.Second
	b, err := cmd.CombinedOutput()
	if _, ended := err.(*exec.ExitError); err != nil && !ended {
		t.Fatal(err)
	}
	return string(b), cmd.ProcessState.ExitCode()
}

// end is the exit code that a person sees. powershell itself ends with 0 or 1.
func (c *computer) end(t *testing.T, out string, code int) (string, int) {
	t.Helper()
	if c.name == unix.name {
		return out, code
	}
	m := last.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("the session has ended with the script: %s", out)
	}
	seen, _ := strconv.Atoi(m[1])
	if (seen == 0) != (code == 0) {
		t.Errorf("LASTEXITCODE is %d, and powershell ends with %d", seen, code)
	}
	return out, seen
}

// files are all files and folders of the home folder, with their content.
func (c *computer) files(t *testing.T) map[string]string {
	t.Helper()
	all := map[string]string{}
	err := filepath.WalkDir(c.home, func(path string, d os.DirEntry, err error) error {
		if err == nil && strings.HasPrefix(d.Name(), ".dmc-install") {
			t.Errorf("%s was left", path)
		}
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(c.home, path)
		b, err := os.ReadFile(path)
		if d.Type()&os.ModeSymlink != 0 || strings.HasPrefix(string(b), "!<symlink>") { // the second is one of Git, for the rest of Windows a file
			b, err = []byte("a link to "+c.shell(t, `readlink "$1"`, path)), nil
		}
		all[filepath.ToSlash(rel)] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for name := range all { // what Windows and PowerShell keep for themselves
		if strings.Contains(name, "Microsoft/") || strings.HasPrefix(filepath.Base(name), "__PSScriptPolicyTest") {
			delete(all, name)
		}
	}
	return all
}

// shell runs a few words of sh with a path as $1, and returns what they print.
func (c *computer) shell(t *testing.T, text, path string) string {
	t.Helper()
	cmd := exec.Command("sh", "-c", text, "sh", filepath.ToSlash(path))
	cmd.Env, cmd.Dir = c.env, c.home
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v: %s", text, err, b)
	}
	return strings.TrimSuffix(string(b), "\n")
}

// put places a program as an earlier run of the script has done.
func (c *computer) put(t *testing.T, name, version string) {
	t.Helper()
	path := c.here(c.home, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	os.Remove(path) // Linux may hold one that has just ended, and then nobody can write into it
	if err := os.WriteFile(path, built(t, name, version), 0o700); err != nil {
		t.Fatal(err)
	}
}

// has compares the version of a program in its place; empty: there is none.
func (c *computer) has(t *testing.T, name, version string) {
	t.Helper()
	got := ""
	if b, err := os.ReadFile(c.here(c.home, name)); err == nil {
		got = "another file"
		if _, v, ok := standIn(b); ok {
			got = v
		}
	}
	if got != version {
		t.Errorf("%s is %q, not %q", name, got, version)
	}
}

func see(t *testing.T, out string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(out, p) {
			t.Errorf("%q is not in:\n%s", p, out)
		}
	}
}
