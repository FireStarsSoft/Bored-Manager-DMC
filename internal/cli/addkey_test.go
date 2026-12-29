package cli

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// pair writes both halves of a key into ~/.ssh. Nobody opens the private one, so it is none.
func (y *yard) pair(name string) {
	y.Helper()
	y.write("home/.ssh/"+name+".pub", newPublicKey(y.T)+" anna@pc\n")
	y.write("home/.ssh/"+name, "nobody opens this\n")
}

// noKeys takes away those that a yard begins with.
func (y *yard) noKeys() {
	os.RemoveAll(filepath.Join(y.home, ".ssh"))
}

func deviceKey() string {
	kind := "sk-ssh-ed25519@" + "openssh.com"
	var b []byte
	for _, part := range []string{kind, strings.Repeat("k", 32), "ssh:"} {
		b = append(binary.BigEndian.AppendUint32(b, uint32(len(part))), part...)
	}
	return kind + " " + base64.StdEncoding.EncodeToString(b) + "\n"
}

func TestWhichKeysAreProposed(t *testing.T) {
	y := newYard(t)
	y.noKeys()
	names := func() string {
		var all []string
		for _, path := range jobKeys(y.home) {
			all = append(all, strings.TrimSuffix(filepath.Base(path), ".pub"))
		}
		return strings.Join(all, " ")
	}
	if got := names(); got != "" {
		t.Errorf("without ~/.ssh: %q", got)
	}
	y.write("home/.ssh/half.pub", newPublicKey(t)+"\n")
	y.write("home/.ssh/other", "a private one without its .pub\n")
	y.write("home/.ssh/touch.pub", deviceKey())
	y.write("home/.ssh/touch", "")
	y.write("home/.ssh/text.pub", "no key\n")
	y.write("home/.ssh/text", "")
	y.write("home/.ssh/folder.pub/x", "")
	y.write("home/.ssh/inside.pub", newPublicKey(t))
	y.write("home/.ssh/inside/x", "")
	y.write("home/.ssh/config", "")
	if got := names(); got != "" {
		t.Errorf("none of these is a pair for jobs: %q", got)
	}
	y.pair("work")
	if got := names(); got != "work" {
		t.Errorf("one: %q", got)
	}
	for _, name := range []string{"id_rsa", "id_ecdsa", "id_ed25519", "archive"} {
		y.pair(name)
	}
	if got := names(); got != "id_ed25519 id_ecdsa id_rsa archive work" {
		t.Errorf("several: %q", got)
	}
	y.pair("dmc_ed25519")
	y.pair("build")
	if got := names(); got != "dmc_ed25519 id_ed25519 id_ecdsa id_rsa archive build" {
		t.Errorf("more than six: %q", got)
	}
}

// Somebody keeps his ~/.ssh on another drive.
func TestKeysBehindAJunction(t *testing.T) {
	y := newYard(t)
	y.noKeys()
	y.write("home/elsewhere/id_rsa.pub", newPublicKey(t)+"\n")
	y.write("home/elsewhere/id_rsa", "nobody opens this\n")
	to, from := filepath.Join(y.home, "elsewhere"), filepath.Join(y.home, ".ssh")
	if runtime.GOOS != "windows" {
		if err := os.Symlink(to, from); err != nil {
			t.Fatal(err)
		}
	} else if out, err := exec.Command("cmd", "/d", "/c", "mklink", "/J", from, to).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	want := filepath.Join(from, "id_rsa.pub")
	if keys := jobKeys(y.home); !slices.Equal(keys, []string{want}) {
		t.Errorf("%q", keys)
	}
	if _, err := publicKey(want); err != nil {
		t.Error(err)
	}
}

func TestTheQuestionAboutTheKey(t *testing.T) {
	const (
		which   = "Which SSH key do jobs sign in with? win-2 gets only its public half.\n"
		had     = "Which key did win-2 get with its line?\n"
		lost    = "Whoever does not know it types dmc agent add win-2 again and makes a new line.\n"
		phrase  = "A key with a passphrase works for jobs only while ssh-agent holds it.\n"
		fresh   = "Make a new key only for dmc: ~/.ssh/dmc_ed25519. It has no passphrase, because a job cannot type one\n"
		another = "Another .pub file\n"
		path    = "Public key that jobs sign in with, a file such as id_ed25519.pub: "
	)
	for name, c := range map[string]struct {
		keys   []string
		use    keyUse
		no     bool // there is no ssh-keygen
		typed  string
		key    string
		makes  bool
		says   string
		unseen string
		err    error
	}{
		"no key, a new machine":        {nil, keyForPlan, false, "", "~/.ssh/dmc_ed25519.pub", true, which + "  1  " + fresh + "  2  " + another + "Your choice [1]: ", phrase, nil},
		"no key, a new line":           {nil, keyForLine, false, "\n1", "~/.ssh/dmc_ed25519.pub", true, which + "  1  " + fresh + "  2  " + another + "Your choice: Your choice: ", "", nil},
		"no key, no new line":          {nil, keyOfLine, false, "~/keys/jobs.pub", "~/keys/jobs.pub", false, had + lost + path, fresh, nil},
		"no key and no ssh-keygen":     {nil, keyForPlan, true, "\nnone.pub\n~/keys/jobs.pub", "~/keys/jobs.pub", false, which + path + path, "Your choice", nil},
		"one key":                      {[]string{"id_rsa"}, keyForPlan, false, "", "~/.ssh/id_rsa.pub", false, which + "  1  ~/.ssh/id_rsa.pub\n  2  " + fresh + "  3  " + another + phrase + "Your choice [1]: ", "", nil},
		"the new one beside it":        {[]string{"id_rsa"}, keyForLine, false, "2", "~/.ssh/dmc_ed25519.pub", true, "Your choice [1]: ", "", nil},
		"another file":                 {[]string{"id_rsa"}, keyForPlan, false, "3\nnone.pub\n~/keys/jobs.pub", "~/keys/jobs.pub", false, "Your choice [1]: " + path, "", nil},
		"a path at the menu":           {[]string{"id_rsa"}, keyForPlan, false, "~/.ssh/id_rsa\n\"~/keys/jobs.pub\"", "~/keys/jobs.pub", false, "is not opened: name the public key, whose name ends in .pub\nYour choice [1]: ", path, nil},
		"no number and no path":        {[]string{"id_rsa"}, keyForPlan, false, "y\n-1\nid_rsa\n\"none.PUB\"\n1", "~/.ssh/id_rsa.pub", false, strings.Repeat("Your choice [1]: Type a number from 1 to 3, or the path of a .pub file.\n", 3) + "Your choice [1]: ", "id_rsa is not opened", nil},
		"a number that is not there":   {[]string{"id_rsa"}, keyForPlan, false, "4\n1", "~/.ssh/id_rsa.pub", false, "Type a number from 1 to 3.\n", "", nil},
		"one of a device":              {[]string{"id_rsa"}, keyForPlan, false, "~/keys/touch.pub", "~/keys/touch.pub", false, "This key is in a device that somebody has to touch for every job.\n", "", nil},
		"the one of dmc":               {[]string{"id_ed25519", "dmc_ed25519"}, keyForPlan, false, "", "~/.ssh/dmc_ed25519.pub", false, which + "  1  ~/.ssh/dmc_ed25519.pub\n  2  ~/.ssh/id_ed25519.pub\n  3  " + another, fresh, nil},
		"one, and no new line":         {[]string{"id_rsa"}, keyOfLine, false, "", "~/.ssh/id_rsa.pub", false, had + "  1  ~/.ssh/id_rsa.pub\n  2  " + another + phrase + lost + "Your choice [1]: ", fresh, nil},
		"two, and no new line":         {[]string{"id_rsa", "id_ed25519"}, keyOfLine, false, "\n2", "~/.ssh/id_rsa.pub", false, had + "  1  ~/.ssh/id_ed25519.pub\n  2  ~/.ssh/id_rsa.pub\n  3  " + another + phrase + lost + "Your choice: Your choice: ", fresh, nil},
		"nobody":                       {[]string{"id_rsa"}, keyForPlan, false, "9", "", false, "", "", errNobody},
		"nobody at the other question": {[]string{"id_rsa"}, keyForPlan, false, "3", "", false, path, "", errNobody},
	} {
		t.Run(name, func(t *testing.T) {
			y := newYard(t)
			y.noKeys()
			for _, key := range c.keys {
				y.pair(key)
			}
			y.write("home/keys/jobs.pub", newPublicKey(t)+"\n")
			y.write("home/keys/touch.pub", deviceKey())
			if !c.no {
				way.keygen = func() string { return "/opt/ssh-keygen" }
			}
			talk, says := typed(c.typed)
			a := &adding{talk: talk, home: y.home, name: "win-2"}
			err := a.askKey(context.Background(), c.use)
			got := ""
			if a.key != "" {
				got = a.atHome(a.key)
			}
			if !errors.Is(err, c.err) || got != c.key || a.makes != c.makes || !strings.Contains(says.String(), c.says) || c.unseen != "" && strings.Contains(says.String(), c.unseen) {
				t.Errorf("%q, makes %v, %v\n%s", got, a.makes, err, says)
			}
		})
	}
	// Half of the pair is there: with the other one ssh-keygen would write over it.
	for _, half := range []string{"dmc_ed25519", "dmc_ed25519.pub"} {
		y := newYard(t)
		y.noKeys()
		y.write("home/.ssh/"+half, "x")
		way.keygen = func() string { return "/opt/ssh-keygen" }
		talk, says := typed("")
		(&adding{talk: talk, home: y.home, name: "win-2"}).askKey(context.Background(), keyForPlan)
		unseen(t, says.String(), "Make a new key")
	}
}

// makes lets the yard have an ssh-keygen. It writes both halves, or does what does says.
func (y *yard) makes(does func(path string) error) {
	way.keygen = func() string { return "/opt/ssh-keygen" }
	way.makeKey = func(_ context.Context, program string, args ...string) error {
		y.did("key")
		name, _ := os.Hostname()
		path := filepath.Join(y.home, ".ssh", "dmc_ed25519")
		if want := []string{"-q", "-t", "ed25519", "-N", "", "-C", "dmc jobs from " + name, "-f", path}; program != "/opt/ssh-keygen" || !slices.Equal(args, want) {
			y.Errorf("%s was told %q", program, args)
		}
		if i, err := os.Stat(filepath.Dir(path)); err != nil || !i.IsDir() {
			y.Errorf("its folder: %v", err)
		}
		if does != nil {
			return does(path)
		}
		y.pair("dmc_ed25519")
		return nil
	}
}

func TestANewKeyForJobs(t *testing.T) {
	made := func(y *yard) bool { return !free(filepath.Join(y.home, ".ssh", "dmc_ed25519")) }
	newMachine := []string{"windows", "1", "", "shop", "1", "", "y", "2"}

	y := newYard(t)
	y.noKeys()
	y.makes(nil)
	out, errs, code := y.add("win-2", newMachine...)
	see(t, errs, "  Key        a new one, ~/.ssh/dmc_ed25519\n", "Create it? [y/N]", "The new key is ~/.ssh/dmc_ed25519.\n", "Waiting for the controller", "win-2 is open for jobs")
	public, _ := os.ReadFile(filepath.Join(y.home, ".ssh", "dmc_ed25519.pub"))
	see(t, out, " --jobs "+strings.Fields(string(public))[1], "IdentityFile ~/.ssh/dmc_ed25519\n")
	if code != codeOK || y.happened() != "key, restart, code, sign in, start" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
	// The next one gets the same key.
	y.onCode = func(y *yard) { y.join("win-3") }
	_, errs, code = y.add("win-3", newMachine...)
	see(t, errs, "  1  ~/.ssh/dmc_ed25519.pub\n  2  Another .pub file\n")
	if code != codeOK || strings.Contains(y.happened(), "key") {
		t.Errorf("exit code %d, %s", code, y.happened())
	}

	// Nothing is made without the yes.
	for _, last := range []string{"n", "", "1"} {
		y = newYard(t)
		y.noKeys()
		y.makes(nil)
		if _, _, code = y.add("win-2", append(slices.Clone(newMachine[:6]), last)...); code == codeOK || y.happened() != "" || !free(filepath.Join(y.home, ".ssh")) {
			t.Errorf("%q: exit code %d, %s", last, code, y.happened())
		}
	}

	// A machine that was only measured, and one that has its runner already.
	y = newYard(t)
	y.noKeys()
	y.makes(nil)
	y.measured("win-2")
	if _, errs, code = y.add("win-2", "1", "", "shop", "1", "n"); code != codeWrite || made(y) {
		t.Errorf("exit code %d\n%s", code, errs)
	}
	if _, errs, code = y.add("win-2", "1", "", "shop", "1", "y", "2"); code != codeOK || y.happened() != "key, restart, code, sign in, start" {
		t.Errorf("exit code %d, %s\n%s", code, y.happened(), errs)
	}
	y.noKeys()
	if _, errs, code = y.add("win-2", "y", "", "1", "2"); code != codeOK || y.happened() != "key, code, sign in, start" {
		t.Errorf("exit code %d, %s\n%s", code, y.happened(), errs)
	}
	see(t, errs, "  2  Another .pub file\nYour choice: Your choice: ") // Enter takes nothing here
}

func TestAKeyThatCannotBeMade(t *testing.T) {
	newMachine := []string{"windows", "1", "", "shop", "1", "", "y", "2"}
	fails := func(t *testing.T, y *yard, want string, events string) {
		t.Helper()
		out, errs, code := y.addWith(context.Background(), "win-2", &answers{lines: newMachine})
		see(t, errs, "Create it? [y/N]", "the key ~/.ssh/dmc_ed25519 was not made, and the controller was not changed: "+want)
		if code == codeOK || y.happened() != events || out != "" || y.file("win-2.toml") != "" {
			t.Errorf("exit code %d, %s", code, y.happened())
		}
	}
	y := newYard(t)
	y.noKeys()
	y.makes(func(string) error { return errors.New("exit status 1: no space left on device") })
	fails(t, y, "exit status 1: no space left on device", "key")

	y = newYard(t)
	y.noKeys()
	y.makes(func(string) error { return nil }) // it says that all is well
	fails(t, y, "", "key")

	// Somebody makes one of that name while the questions are asked.
	for _, half := range []string{"dmc_ed25519", "dmc_ed25519.pub"} {
		y = newYard(t)
		y.noKeys()
		y.makes(nil)
		out, errs, code := y.addWith(context.Background(), "win-2", &answers{lines: newMachine, before: map[int]func(){6: func() { y.write("home/.ssh/"+half, "mine") }}})
		see(t, errs, "was not made, and the controller was not changed: something has that name now")
		if b, _ := os.ReadFile(filepath.Join(y.home, ".ssh", half)); string(b) != "mine" || code == codeOK || y.happened() != "" || out != "" {
			t.Errorf("exit code %d, %s, the file has %q", code, y.happened(), b)
		}
	}
}

// The real program, with the words of dmc: a key without a passphrase, and never over one that is there.
func TestTheRealKeygen(t *testing.T) {
	keygen := findKeygen()
	if keygen == "" {
		t.Skip("there is no ssh-keygen here")
	}
	y := newYard(t)
	y.noKeys()
	way.keygen, way.makeKey = findKeygen, runKeygen
	_, errs, code := y.add("win-2", windowsJobs...)
	if code != codeOK {
		t.Fatalf("exit code %d\n%s", code, errs)
	}
	path := filepath.Join(y.home, ".ssh", "dmc_ed25519")
	public, err := os.ReadFile(path + ".pub")
	if name, _ := os.Hostname(); err != nil || !strings.HasPrefix(string(public), "ssh-ed25519 ") || !strings.HasSuffix(strings.TrimSpace(string(public)), " dmc jobs from "+name) {
		t.Errorf("%v: %s", err, public)
	}
	if out, err := exec.Command(keygen, "-y", "-P", "", "-f", path).Output(); err != nil || strings.Fields(string(out))[1] != strings.Fields(string(public))[1] {
		t.Errorf("it needs a passphrase: %v", err)
	}
	if i, err := os.Stat(path); err != nil {
		t.Error(err)
	} else if err := runKeygen(context.Background(), keygen, "-q", "-t", "ed25519", "-N", "", "-C", "x", "-f", path); err == nil {
		t.Error("it writes over a key")
	} else if !strings.Contains(err.Error(), "already exists") {
		t.Errorf("its own words are missing: %v", err)
	} else if now, _ := os.Stat(path); !now.ModTime().Equal(i.ModTime()) {
		t.Error("the key is another one")
	}
	if keys := jobKeys(y.home); len(keys) != 1 || keys[0] != path+".pub" {
		t.Errorf("the next run proposes %q", keys)
	}
	// Ctrl+C comes when it has begun: it still makes both halves.
	ctx, stop := context.WithCancel(context.Background())
	stop()
	other := filepath.Join(y.home, "other")
	if err := runKeygen(ctx, keygen, "-q", "-t", "ed25519", "-N", "", "-C", "x", "-f", other); err != nil || !isFile(other) || !isFile(other+".pub") {
		t.Errorf("after Ctrl+C: %v", err)
	}
}

// The terminal sends a Ctrl+C to every program of it, and not only to dmc. So a dmc gets a terminal of its own here, and a slow program for
// ssh-keygen: both are this test once more, with other words behind it.
func TestCtrlCWhileAKeyIsMade(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const again = "-test.run=^TestCtrlCWhileAKeyIsMade$"
	switch path := flag.Arg(1); flag.Arg(0) {
	case "keygen":
		os.WriteFile(path, nil, 0o600)
		time.Sleep(time.Second)
		os.WriteFile(path+".pub", nil, 0o600)
	case "terminal":
		time.AfterFunc(30*time.Second, func() { panic("nothing happens") })
		heard, ended := hearCtrlC(), make(chan error, 1)
		go func() { ended <- runKeygen(context.Background(), self, again, "keygen", path) }()
		for !isFile(path) {
			time.Sleep(10 * time.Millisecond)
		}
		if err := sendCtrlC(); err != nil {
			t.Fatal(err)
		}
		<-heard
		if err := <-ended; err != nil || !isFile(path+".pub") {
			t.Errorf("only half a key is there: %v", err)
		}
	default:
		cmd := exec.Command(self, again, "terminal", filepath.Join(t.TempDir(), "key"))
		cmd.SysProcAttr = ownTerminal()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%v: %s", err, out)
		}
	}
}

// No line is made, so the key is the one from before, and that is not known.
func TestTheKeyOfTheLineFromBefore(t *testing.T) {
	y := newYard(t)
	y.add("win-2", windowsJobs...)
	y.makes(nil)
	y.pair("id_rsa")
	out, errs, code := y.add("win-2", "n", "", "2", "2")
	see(t, errs, "Make a new line for win-2? [y/N]", "Which key did win-2 get with its line?\n  1  ~/.ssh/id_ed25519.pub\n  2  ~/.ssh/id_rsa.pub\n  3  Another .pub file\n", "Your choice: Your choice: ", "Add this to ")
	see(t, out, "IdentityFile ~/.ssh/id_rsa\n")
	unseen(t, errs, "Which SSH key", "Make a new key")
	if code != codeOK || y.happened() != "sign in, start" {
		t.Errorf("exit code %d, %s", code, y.happened())
	}
	// With an entry that leads there nobody has to know it.
	y.known = true
	if _, errs, code = y.add("win-2", "n"); code != codeOK || strings.Contains(errs, "Which key") {
		t.Errorf("exit code %d\n%s", code, errs)
	}
}
