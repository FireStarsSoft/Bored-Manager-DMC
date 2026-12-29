package cli

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// A line above the new part wins, also over its ForwardAgent no. That stands against nothing that jobs need, so the part is added, and he hears it.
func TestTheAgentIsLent(t *testing.T) {
	const says = "ssh win-2 lets win-2 use your ssh-agent while you are signed in"
	for before, lent := range map[string]string{
		"ForwardAgent yes\n":              "yes",
		"INCLUDED":                        "yes",
		"ForwardAgent no\n":               "",
		"Host *\n  ForwardAgent yes\n":    "",
		"Host other\n ForwardAgent yes\n": "",
		"":                                "",
	} {
		y := newYard(t)
		y.realSSH(nil)
		if before == "INCLUDED" {
			before = y.included("ForwardAgent yes\n")
		}
		y.write("home/.ssh/config", before)
		_, errs, code := y.add("win-2", adds...)
		if see(t, errs, "Added to "); code != codeOK {
			t.Errorf("%q: exit code %d\n%s", before, code, errs)
		}
		if lent == "" {
			unseen(t, errs, "ssh-agent while")
			continue
		}
		see(t, errs, says+", because ForwardAgent is "+lent+". A line above its part in "+y.config()+", or an included file, can have set that. dmc run --there never does it, but a job that calls ssh win-2 by itself does.")

		// The same when he has added it himself, and nothing more once he has done what it says.
		y.write("home/.ssh/config", before)
		_, errs, _ = y.add("win-2", append(slices.Clone(adds[:7]), "2")...)
		unseen(t, errs, "ssh-agent while") // it is not there yet
		y.write("home/.ssh/config", y.part("win-2")+"Host *\n"+before)
		if _, errs, code = y.add("win-2", "n"); code != codeOK {
			t.Errorf("exit code %d\n%s", code, errs)
		}
		unseen(t, errs, "ssh-agent while")
	}

	y := newYard(t)
	y.write("home/.ssh/config", "ForwardAgent yes\n")
	y.realSSH(func(n int) {
		if n == 2 {
			y.write("home/.ssh/config", "ForwardAgent yes\n"+y.part("win-2"))
		}
	})
	_, errs, code := y.add("win-2", append(slices.Clone(adds[:7]), "2")...)
	if see(t, errs, says); code != codeOK {
		t.Errorf("by hand: exit code %d\n%s", code, errs)
	}

	// It was there before this run, and nobody has said it then.
	y = newYard(t)
	y.realSSH(nil)
	y.write("home/.ssh/config", "ForwardAgent yes\n"+y.part("win-2"))
	_, errs, code = y.add("win-2", slices.Clone(adds[:7])...)
	if see(t, errs, says); code != codeOK || strings.Count(errs, says) != 1 {
		t.Errorf("there before: exit code %d\n%s", code, errs)
	}
}

// He puts the part below a line with another account, which wins.
func TestAnEntryWithAnotherAccount(t *testing.T) {
	const says = "ssh win-2 signs in as bob, and dmc-agent there runs as anna. In "
	for name, c := range map[string]struct {
		mends  bool // before he presses Enter
		breaks bool
		code   int
	}{"he leaves it": {code: codeOK}, "he mends it": {mends: true, code: codeOK}, "he breaks it": {breaks: true, code: codeAway}} {
		t.Run(name, func(t *testing.T) {
			y := newYard(t)
			y.realSSH(nil)
			y.write("home/.ssh/config", "")
			signedIn, signIn := "bob", way.signIn
			way.signIn = func(ctx context.Context, alias string, errs io.Writer) (string, error) {
				_, err := signIn(ctx, alias, errs)
				return signedIn, err
			}
			in := &answers{lines: append(slices.Clone(adds[:7]), "2", "", ""), before: map[int]func(){
				7: func() { y.write("home/.ssh/config", "User bob\n"+y.part("win-2")) },
				8: func() {
					if c.mends {
						y.changes("User bob\n", "")
						signedIn = "anna"
					} else if c.breaks {
						y.changes("connect %h", "connect win-3")
					}
				},
			}}
			_, errs, code := y.addWith(context.Background(), "win-2", in)
			see(t, errs, says+y.config()+", set User anna for win-2: ssh takes the first User that it finds.\nThen press Enter: ")
			if n := strings.Count(errs, "signs in as bob"); n != 1 || code != c.code || strings.Contains(y.happened(), "sign in") != (code == codeOK) {
				t.Errorf("exit code %d, said %d times, %s\n%s", code, n, y.happened(), errs)
			}
			if c.breaks {
				see(t, errs, "ssh win-2 still does not go through dmc connect win-2, so win-2 is not tested.")
				return
			}
			see(t, errs, "works, as "+signedIn) // it is said, and refused only by what ssh and the test command find
			// The next run finds it, and says the same as long as it is so.
			_, errs, code = y.add("win-2", "n", "")
			if strings.Contains(errs, "signs in as bob") == c.mends || code != codeOK {
				t.Errorf("the next run: exit code %d\n%s", code, errs)
			}
		})
	}
	for _, c := range []struct {
		kind, one, other string
		same             bool
	}{
		{view.KindLinux, "anna", "anna", true},
		{view.KindLinux, "anna", "Anna", false},
		{view.KindLinux, "anna", `SHOP\anna`, false},
		{view.KindWindows, "anna", "Anna", true},
		{view.KindWindows, "anna", "bob", false},
		{view.KindWindows, "anna", `PC\anna`, true},
		{view.KindWindows, `SHOP\anna`, `shop\Anna`, true},
		{view.KindWindows, `SHOP\anna`, "anna@shop.example", true},
		{view.KindWindows, `SHOP\anna`, `PC\anna`, false},
	} {
		if sameAccount(c.kind, c.one, c.other) != c.same || sameAccount(c.kind, c.other, c.one) != c.same {
			t.Errorf("%s: %q and %q: not %v", c.kind, c.one, c.other, c.same)
		}
	}
}

// ssh -G shows these as they are written.
func TestAPathOfAKeyWithValuesInIt(t *testing.T) {
	a := &adding{home: filepath.Join(t.TempDir(), "anna b")}
	a.key = filepath.Join(a.home, ".ssh", "jobs%d.pub")
	t.Setenv("DMC_TEST_KEYS", filepath.Join(a.home, ".ssh"))
	os.Unsetenv("DMC_TEST_NONE")
	for says, want := range map[string]bool{
		"identityfile %d/.ssh/jobs%%d\n":              true,
		"identityfile ${DMC_TEST_KEYS}/jobs%%d\n":     true,
		"identityfile ~/.ssh/jobs%%d\n":               true,
		"identityfile %d/.ssh/other\n":                false,
		"identityfile ${DMC_TEST_KEYS}/other\n":       false,
		"identityfile ~/.ssh/%h\n":                    true, // nobody here knows, and the sign-in tells
		"identityfile ${DMC_TEST_NONE}/jobs%%d\n":     true,
		"identityfile ${DMC_TEST_KEYS\n":              true,
		"identityfile ~/.ssh/jobs%\n":                 true,
		"identityfile ~/.ssh/a\nidentityfile ~/b%%\n": false,
	} {
		if a.uses(says) != want {
			t.Errorf("%q: %v", says, !want)
		}
	}

	// The whole way, with the real ssh.
	for _, path := range []string{"%d/.ssh/id_ed25519", "${DMC_TEST_HOME}/.ssh/id_ed25519"} {
		y := newYard(t)
		y.realSSH(nil)
		t.Setenv("DMC_TEST_HOME", y.home)
		y.write("home/.ssh/config", strings.Replace(y.part("win-2"), "~/.ssh/id_ed25519", path, 1))
		_, errs, code := y.add("win-2", windowsJobs[:7]...)
		if unseen(t, errs, "is not set to use"); code != codeOK {
			t.Errorf("%s: exit code %d\n%s", path, code, errs)
		}
	}
}

// With one half nothing can be done here, and he hears why it is not among those that he can choose.
func TestHalfAPair(t *testing.T) {
	ask := func(use keyUse, keygen string, answer string, files ...string) (string, *yard, *adding) {
		y := newYard(t)
		y.noKeys()
		for _, name := range files {
			y.write("home/.ssh/"+name, newPublicKey(t)+"\n")
		}
		y.write("home/keys/jobs.pub", newPublicKey(t)+"\n")
		way.keygen = func() string { return keygen }
		talk, says := typed(answer)
		a := &adding{talk: talk, home: y.home, name: "win-2"}
		a.askKey(context.Background(), use)
		return says.String(), y, a
	}
	const (
		noPrivate = " is there without its private key, so it is not proposed. Jobs can sign in with it only while ssh-agent holds that.\n"
		noPublic  = " is there without its .pub file, so it is not proposed. "
		noNew     = "While it is there, dmc makes no new key.\n"
	)
	says, _, _ := ask(keyForPlan, "/opt/ssh-keygen", "1", "id_ed25519", "id_rsa.pub", "id_ecdsa", "id_ecdsa.pub")
	see(t, says, "  1  ~/.ssh/id_ecdsa.pub\n", "~/.ssh/id_ed25519"+noPublic, "~/.ssh/id_rsa.pub"+noPrivate)
	unseen(t, says, noNew, "~/.ssh/id_ecdsa is there", "~/.ssh/id_ecdsa.pub is there")

	says, y, _ := ask(keyForPlan, "/opt/ssh-keygen", "", "dmc_ed25519")
	secret := filepath.Join(y.home, ".ssh", "dmc_ed25519")
	writes := `This prints what belongs into that: ssh-keygen -y -f "` + secret + `"`
	if runtime.GOOS == "windows" {
		writes = `In PowerShell, this writes it: ssh-keygen -y -f "` + secret + `" | Out-File -Encoding ascii "` + secret + `.pub"`
	}
	see(t, says, "~/.ssh/dmc_ed25519"+noPublic+writes+". "+noNew)
	unseen(t, says, "Make a new key")

	// > of Windows PowerShell writes a file that ssh cannot read. Then both halves are there, and still none is proposed.
	for mark, text := range map[string]string{
		"\xff\xfes\x00s\x00h\x00":  " is not plain text: ",
		"\xef\xbb\xbfssh-ed25519 ": " is not plain text: ",
		"":                         " is no public SSH key", // ssh-keygen got a wrong passphrase
	} {
		y.write("home/.ssh/dmc_ed25519.pub", mark)
		talk, said := typed("")
		(&adding{talk: talk, home: y.home, name: "win-2"}).askKey(context.Background(), keyForPlan)
		see(t, said.String(), filepath.Join(y.home, ".ssh", "dmc_ed25519.pub")+text, ". So it is not proposed. "+noNew)
	}
	says, _, _ = ask(keyForLine, "/opt/ssh-keygen", "", "dmc_ed25519.pub")
	see(t, says, "~/.ssh/dmc_ed25519.pub"+strings.TrimSuffix(noPrivate, "\n")+" "+noNew)

	// Where no new key can be made anyway.
	says, _, _ = ask(keyForPlan, "", "", "dmc_ed25519.pub")
	see(t, says, "~/.ssh/dmc_ed25519.pub"+noPrivate)
	unseen(t, says, noNew)
	says, _, _ = ask(keyOfLine, "/opt/ssh-keygen", "", "dmc_ed25519.pub")
	see(t, says, "~/.ssh/dmc_ed25519.pub"+noPrivate)
	unseen(t, says, noNew)

	// He names such a file himself.
	const typedOne = "Its private key is not beside it, so jobs can sign in with it only while ssh-agent holds that.\n"
	says, _, a := ask(keyForPlan, "", "~/keys/jobs.pub", "id_rsa", "id_rsa.pub")
	if see(t, says, typedOne); a.key == "" {
		t.Error("it is not taken")
	}
	says, _, _ = ask(keyForPlan, "", "~/.ssh/id_rsa.pub", "id_rsa", "id_rsa.pub")
	unseen(t, says, "private key")
}

// A pattern of the person must not find the copy, nor the text that is tried: ssh would read them as a part of the configuration.
func TestAnIncludeThatWouldFindTheCopy(t *testing.T) {
	for _, pattern := range []string{"*dmc", "config?*", "?config*"} {
		y := newYard(t)
		y.realSSH(nil)
		folder := filepath.ToSlash(filepath.Dir(y.config()))
		before := "Host *\n  User bob\nInclude \"" + folder + "/" + pattern + "\"\n"
		y.write("home/.ssh/config", before)
		_, errs, code := y.add("win-2", adds...)
		if code != codeOK {
			t.Fatalf("%s: exit code %d\n%s", pattern, code, errs)
		}
		copied := ""
		list, _ := os.ReadDir(folder)
		for _, e := range list {
			if b, _ := os.ReadFile(filepath.Join(folder, e.Name())); string(b) == before {
				copied = e.Name()
			}
		}
		if copied == "" || !strings.HasPrefix(copied, ".") { // no * and no ? finds a dot at the start
			t.Errorf("%s: the copy has the name %q", pattern, copied)
		}
		// A value that only the copy has is not seen by ssh.
		y.write("home/.ssh/"+copied, "Port 2222\n")
		if says, err := sshTried(context.Background(), y.config(), "other"); err != nil || strings.Contains(says, "port 2222") {
			t.Errorf("%s: ssh reads the copy: %v", pattern, err)
		}
	}
}

// ssh says which line it does not understand.
func TestWhySSHCannotReadItsConfiguration(t *testing.T) {
	y := newYard(t)
	y.realSSH(nil)
	y.write("home/.ssh/config", "Port 22\nNonsense yes\n")
	_, errs, code := y.add("win-2", adds...)
	see(t, errs, "the configuration of ssh cannot be read: ", "line 2", "nonsense")
	if code == codeOK || strings.Contains(y.happened(), "sign in") {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
	if strings.ContainsAny(errs, "\r\x1b") {
		t.Errorf("%q", errs)
	}
}

// He is asked to set another key, and what is there after that cannot be read. Then nothing is shown and nothing is tried.
func TestTheEntryBreaksWhileHeChangesTheKey(t *testing.T) {
	y := newYard(t)
	y.realSSH(nil)
	y.write("home/.ssh/config", strings.Replace(y.part("win-2"), "id_ed25519", "other", 1))
	in := &answers{lines: append(slices.Clone(windowsJobs[:7]), "", "", ""), before: map[int]func(){7: func() { y.write("home/.ssh/config", "Nonsense yes\n") }}}
	out, errs, code := y.addWith(context.Background(), "win-2", in)
	see(t, errs, "is not set to use the key that is in the line", "the configuration of ssh cannot be read: ")
	unseen(t, errs, "Add this to ", "Add it for me", "ssh win-2 does not go through")
	if code == codeOK || code == codeAway || strings.Contains(out, "Host win-2") || strings.Contains(y.happened(), "sign in") {
		t.Errorf("exit code %d, %s\n%s", code, y.happened(), out)
	}
}

// An ssh that was ended has not signed in. The other one is this test once more, with other words behind it.
func TestAnSSHThatDoesNotEnd(t *testing.T) {
	switch flag.Arg(0) {
	case "hang":
		time.Sleep(time.Minute)
	case "killed":
		if p, err := os.FindProcess(os.Getpid()); err == nil {
			p.Kill()
		}
		time.Sleep(time.Minute)
	case "255":
		os.Stderr.WriteString("anna@win-2: Permission denied (publickey).\n")
		os.Exit(255)
	case "1":
		os.Exit(1)
	case "0":
		os.Exit(0)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	try := func(ctx context.Context, does string) error {
		return signsIn(ctx, exec.CommandContext(ctx, self, "-test.run=^TestAnSSHThatDoesNotEnd$", does))
	}
	ctx, stop := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer stop()
	if err := try(ctx, "hang"); !errors.Is(err, errSlow) {
		t.Errorf("its time is over: %v", err)
	}
	ctx, end := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, end)
	if err := try(ctx, "hang"); !errors.Is(err, context.Canceled) {
		t.Errorf("Ctrl+C: %v", err)
	}
	for does, want := range map[string]string{"0": "", "1": "", "255": noKey} { // whoami can fail, and ssh was there all the same
		if err := try(context.Background(), does); (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", does, err)
		}
	}
	if err := signsIn(context.Background(), exec.Command(filepath.Join(t.TempDir(), "none"))); err == nil {
		t.Error("there is no ssh, and it has signed in")
	}
	if runtime.GOOS != "windows" { // there somebody who ends a program chooses its exit code
		if err := try(context.Background(), "killed"); err == nil {
			t.Error("somebody has killed it, and it has signed in")
		}
	}

	// The test command has more time, and tries again by itself. So it decides, and he hears what was before it.
	y := newYard(t)
	y.known, y.silent = true, errSlow
	_, errs, code := y.add("win-2", windowsJobs[:7]...)
	see(t, errs, "Without a question ssh win-2 "+errSlow.Error()+". The test command tells whether jobs get there.\n", "win-2 is open for jobs")
	if code != codeOK || !strings.HasSuffix(y.happened(), "start") {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
}
