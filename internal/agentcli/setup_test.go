package agentcli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/pin"
	"github.com/FireStarsSoft/DevMachinesController/internal/setup"
)

// typed runs a command on a computer that nothing may change: whatever the system is asked for is written down. refuse is what it says to
// these rights.
func typed(t *testing.T, refuse string, args ...string) (out, errs string, code int, ran []string) {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"LocalAppData", "HOME", "USERPROFILE", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR"} {
		t.Setenv(name, dir)
	}
	s := Usual()
	s.Place = func() (func(), error) { return func() {}, nil }
	did := func(name string, args ...string) error {
		ran = append(ran, name+" "+strings.Join(args, " "))
		return errors.New("not here")
	}
	s.System = setup.System{Refuse: func() string { return refuse },
		Run:  func(_ context.Context, name string, args ...string) (string, error) { return "", did(name, args...) },
		Show: func(_ context.Context, name string, args ...string) error { return did(name, args...) },
		Get:  func(_ context.Context, url string) (io.ReadCloser, error) { return nil, did(url) },
	}
	var o, e bytes.Buffer
	code = Main(s, args, strings.NewReader("y\ny\ny\ny\n"), &o, &e)
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, _ error) error {
		if path != dir {
			t.Errorf("%v has made %s", args, path)
		}
		return nil
	})
	return o.String(), e.String(), code, ran
}

func TestInstallWithWrongWords(t *testing.T) {
	k, err := pin.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	j, err := pin.NewJoin("192.0.2.10:7443", k.Fingerprint())
	if err != nil {
		t.Fatal(err)
	}
	secret := j.Secret.Text()
	other := "--docker"
	if onLinux {
		other = "--wsl"
	}
	for name, c := range map[string]struct {
		args []string
		says string
	}{
		"a word too much":      {[]string{"--join", j.Code(), "more"}, "there is a word more"},
		"no such option":       {[]string{"--yes"}, "yes"},
		"code without a space": {[]string{"--join" + j.Code()}, "the code stands behind --join, with a space between them"},
		"code cut":             {[]string{"--join", j.Code()[:40]}, ""},
		"key cut":              {[]string{"--jobs", "AAAAC3NzaC1lZDI1NTE5AAAA"}, "--jobs takes a public SSH key"},
		"the other system":     {[]string{other}, other + " is for "},
	} {
		t.Run(name, func(t *testing.T) {
			out, errs, code, ran := typed(t, "", append([]string{"install"}, c.args...)...)
			if code != codeWrong || !strings.Contains(errs, c.says) || !strings.Contains(errs, "Nothing was changed") || out != "" {
				t.Errorf("code %d, %s%s", code, out, errs)
			}
			if strings.Contains(out+errs, secret) {
				t.Errorf("it shows the code: %s", errs)
			}
			if len(ran) > 0 {
				t.Errorf("it has run %q", ran)
			}
		})
	}
}

// With the wrong rights nothing is even looked at.
func TestInstallWithTheRightsOfAnAdministrator(t *testing.T) {
	const why = "Type this in an ordinary window, not as administrator."
	for _, command := range []string{"install", "uninstall"} {
		out, errs, code, ran := typed(t, why, command)
		if code != codeWrong || out != why+" Nothing was changed.\n" || errs != "" || len(ran) > 0 {
			t.Errorf("%s: code %d, %s%s, it has run %q", command, code, out, errs, ran)
		}
	}
}

// A yes that comes over a pipe is no answer of a person.
func TestOnlyATerminalCanAnswer(t *testing.T) {
	r, w := io.Pipe()
	w.Close()
	if bothTerminals(r, io.Discard) || bothTerminals(strings.NewReader("y\n"), &bytes.Buffer{}) {
		t.Error("a pipe is taken for a terminal")
	}
}

func TestInstallHelp(t *testing.T) {
	out, _, code, _ := typed(t, "", "install", "--help")
	if code != codeOK || !strings.Contains(out, "each part is installed only after a yes") || strings.Contains(out, "--yes") {
		t.Errorf("code %d, %s", code, out)
	}
	out, _, _, _ = typed(t, "", "help")
	if strings.Contains(out, setup.SwapWord) || !strings.Contains(out, "uninstall") {
		t.Errorf("the help is %s", out)
	}
}
