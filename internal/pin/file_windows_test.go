package pin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func icacls(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("icacls", args...).CombinedOutput(); err != nil {
		t.Fatalf("icacls: %v: %s", err, out)
	}
}

func TestOnlyForThisUser(t *testing.T) {
	// The folder gives everything in it to everybody, and the key must not take part in that.
	dir := t.TempDir()
	icacls(t, dir, "/grant", "*S-1-1-0:(OI)(CI)F")
	path := filepath.Join(dir, "key")
	k, err := OpenKey(path)
	must(t, err)
	f, err := os.Open(path)
	must(t, err)
	defer f.Close()
	own, err := account()
	must(t, err)
	if got, err := rights(f); err != nil || strings.Count(got, "(") != 1 || !strings.Contains(got, "D:P") {
		t.Errorf("the rights are %s (%v), want one entry, for %s", got, err, own)
	}

	// Everyone, the users of this computer, and whoever is signed in.
	for _, sid := range []string{"S-1-1-0", "S-1-5-32-545", "S-1-5-11"} {
		icacls(t, path, "/grant", "*"+sid+":R")
		if _, err := OpenKey(path); err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), sid) {
			t.Errorf("%s can read it: %v", sid, err)
		}
		icacls(t, path, "/remove", "*"+sid)
	}

	// SYSTEM and the administrators can read every file here. They have a right to one that was copied to its place.
	icacls(t, path, "/grant", "*S-1-5-18:F", "*S-1-5-32-544:F")
	if again, err := OpenKey(path); err != nil || again.Fingerprint() != k.Fingerprint() {
		t.Errorf("with SYSTEM and the administrators: %v", err)
	}

	icacls(t, path, "/inheritance:e")
	if _, err := OpenKey(path); err == nil || !strings.Contains(err.Error(), "S-1-1-0") {
		t.Errorf("with the rights of the folder: %v", err)
	}
}

func TestWhoMayOpenAKey(t *testing.T) {
	own, err := account()
	must(t, err)
	const other = "S-1-5-21-1-2-3-1001"
	for text, want := range map[string]string{
		"O:" + own + "D:P(A;;FA;;;" + own + ")":                            "",
		"O:BAD:AI(A;ID;FA;;;SY)(A;ID;FA;;;BA)(A;ID;FA;;;" + own + ")":      "",
		"O:" + own + "D:P(D;;FA;;;WD)(A;;FA;;;" + own + ")":                "", // a right that is taken away gives nothing
		"O:" + own + "D:P(A;;FR;;;" + other + ")":                          other,
		"O:" + own + "D:P(XA;;FR;;;WD;(@User.a==1))":                       "S-1-1-0",
		"O:" + other + "D:P(A;;FA;;;" + own + ")":                          other,
		"O:" + own + "D:NO_ACCESS_CONTROL":                                 "everybody", // as on a disk without rights
		"O:" + own:                                                         "everybody",
		"O:" + own + "D:P(A;;FA;;;" + own + ")(A;;FA;;;S-1-15-3-1024-1-2)": "S-1-15-3-1024-1-2",
	} {
		if got := outsider(text, own); got != want {
			t.Errorf("%s: %q, want %q", text, got, want)
		}
	}
}
