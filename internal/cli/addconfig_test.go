package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
)

// realSSH lets the real ssh read the configuration of the yard, and never another one. at is called before each look, with its number, and before
// each try of a new text, with 0: 1 is the first look, 2 the one after the choice, 3 the one after the file was written.
func (y *yard) realSSH(at func(n int)) {
	y.Helper()
	if _, err := link.SSH(); err != nil {
		y.Skip(err)
	}
	n := 0
	way.config = func(ctx context.Context, alias string) (string, error) {
		if n++; at != nil {
			at(n)
		}
		if free(y.config()) {
			return sshTried(ctx, "none", alias)
		}
		return sshTried(ctx, y.config(), alias)
	}
	way.tried = func(ctx context.Context, file, alias string) (string, error) {
		if at != nil {
			at(0)
		}
		if filepath.Dir(file) != filepath.Dir(y.config()) {
			y.Errorf("a new text is tried in %s", file)
		}
		return sshTried(ctx, file, alias)
	}
}

func (y *yard) config() string { return filepath.Join(y.home, ".ssh", "config") }

// spare is the first copy of it.
func (y *yard) spare() string { return filepath.Join(y.home, ".ssh", ".config.before-dmc") }

// has checks what is in ~/.ssh beside the keys, by name and content.
func (y *yard) has(want map[string]string) {
	y.Helper()
	got := map[string]string{}
	list, _ := os.ReadDir(filepath.Dir(y.config()))
	for _, e := range list {
		if !strings.HasPrefix(e.Name(), "id_") {
			b, _ := os.ReadFile(filepath.Join(filepath.Dir(y.config()), e.Name()))
			got[e.Name()] = string(b)
		}
	}
	for name, text := range want {
		if is, ok := got[name]; !ok || is != text {
			y.Errorf("%s is there: %v, with\n%q\nwant\n%q", name, ok, is, text)
		}
		delete(got, name)
	}
	if len(got) > 0 {
		y.Errorf("these are there too: %q", got)
	}
}

// part is what dmc adds for a machine of the yard.
func (y *yard) part(name string) string {
	return "# dmc agent add " + name + "\nHost " + name + "\n  User anna\n  ProxyCommand " + filepath.ToSlash(filepath.Join(y.home, ".local", "bin", "dmc.exe")) + " connect %h\n  HostKeyAlias " + name +
		"\n  IdentityFile ~/.ssh/id_ed25519\n  IdentitiesOnly yes\n  ServerAliveInterval 30\n  ForwardAgent no\n\n"
}

// adds answers all questions, and lets dmc write the entry. The Enter after that is for the case that it cannot.
var adds = append(slices.Clone(windowsJobs[:len(windowsJobs)-1]), "1", "")

const byHand = " by hand, as it is shown above.\nThen press Enter: "

func TestTheEntryIsAdded(t *testing.T) {
	const crlf = "Port 22\r\n\r\nHost other\r\n  Port 2222\r\n"
	for name, c := range map[string]struct{ before, above, below string }{
		"an empty file":         {"", "", ""},
		"a key for all":         {"IdentityFile ~/.ssh/other\nHost other\n", "IdentityFile ~/.ssh/other\n", "Host other\n"},
		"values for all":        {"HostKeyAlgorithms ssh-ed25519\nUser anna\n", "HostKeyAlgorithms ssh-ed25519\nUser anna\n", ""},
		"no line end":           {"User anna", "User anna\n", ""},
		"before the first Host": {"User anna\n\nHost other\n  Port 2222\nHost more\n  Port 3\n", "User anna\n\n", "Host other\n  Port 2222\nHost more\n  Port 3\n"},
		"small letters":         {"user anna\n\thost *\n  Port 2222\n", "user anna\n", "\thost *\n  Port 2222\n"},
		"with =":                {"Port 7\nHost=other\n  Port 2222\n", "Port 7\n", "Host=other\n  Port 2222\n"},
		"Match":                 {"Port 7\nMatch host other\n  Port 2222\n", "Port 7\n", "Match host other\n  Port 2222\n"},
		"a Host for all":        {"Host *\n  User bob\n  HostKeyAlias all\n", "", "Host *\n  User bob\n  HostKeyAlias all\n"},
		"a comment above it":    {"Port 7\n# mine\n\n  # the others\n# all\nHost *\n  User bob\n", "Port 7\n# mine\n\n", "  # the others\n# all\nHost *\n  User bob\n"},
		"other words":           {"HostKeyAlgorithms ssh-ed25519\nHostbasedAuthentication no\n# Host x\nHost other\n", "HostKeyAlgorithms ssh-ed25519\nHostbasedAuthentication no\n", "# Host x\nHost other\n"},
		"lines of Windows":      {crlf, "Port 22\r\n\r\n", "Host other\r\n  Port 2222\r\n"},
	} {
		t.Run(name, func(t *testing.T) {
			y := newYard(t)
			y.realSSH(nil)
			y.write("home/.ssh/config", c.before)
			about := func(host string) string {
				says, err := sshTried(context.Background(), y.config(), host)
				if err != nil {
					t.Fatal(err)
				}
				return says
			}
			other, none := about("other"), about("host.example")
			is, _ := os.Stat(y.config())
			out, errs, code := y.add("win-2", adds...)
			see(t, out, "  Host win-2\n    User anna\n") // it is shown all the same
			see(t, errs, "Add this to ", "  1  Add it for me. The file from before is kept as .config.before-dmc\n  2  I have added it myself\nYour choice: ",
				"Added to "+y.config()+". The one from before is "+y.spare()+".\n", "win-2 is open for jobs")
			unseen(t, errs, "press Enter", "by hand")
			if code != codeOK {
				t.Fatalf("exit code %d\n%s", code, errs)
			}
			part := y.part("win-2")
			if c.before == crlf {
				part = strings.ReplaceAll(part, "\n", "\r\n")
			}
			y.has(map[string]string{"config": c.above + part + c.below, ".config.before-dmc": c.before})
			if about("other") != other || about("host.example") != none {
				t.Error("ssh goes another way to other computers now")
			}
			if now, _ := os.Stat(y.config()); !os.SameFile(is, now) || is.Mode() != now.Mode() {
				t.Error("it is not the same file any more")
			}
			if copied, err := os.Stat(y.spare()); err != nil || runtime.GOOS != "windows" && copied.Mode().Perm() != 0o600 {
				t.Errorf("the copy: %v", err)
			}
			// The next run finds it, and asks nothing.
			if _, errs, code = y.add("win-2", "n"); code != codeOK || strings.Contains(errs, "Add this to ") {
				t.Errorf("exit code %d\n%s", code, errs)
			}
		})
	}
}

// The door does not know the account, so the entry has none, and any other one stays.
func TestTheEntryWithoutAnAccount(t *testing.T) {
	y := newYard(t)
	y.user = ""
	y.realSSH(nil)
	y.write("home/.ssh/config", "User bob\n")
	if _, errs, code := y.add("win-2", adds...); code != codeOK {
		t.Errorf("exit code %d\n%s", code, errs)
	}
	y.has(map[string]string{"config": "User bob\n" + strings.Replace(y.part("win-2"), "  User anna\n", "", 1), ".config.before-dmc": "User bob\n"})
}

func TestTheEntryWithoutAFile(t *testing.T) {
	y := newYard(t)
	y.realSSH(nil)
	_, errs, code := y.add("win-2", adds...)
	see(t, errs, "  1  Add it for me\n  2  I have added it myself\nYour choice: ", "Added to "+y.config()+". There was none before.\n", "win-2 is open for jobs")
	y.has(map[string]string{"config": y.part("win-2")})
	if i, err := os.Stat(y.config()); code != codeOK || err != nil || runtime.GOOS != "windows" && i.Mode().Perm() != 0o600 {
		t.Errorf("exit code %d, %v", code, err)
	}

	// Another machine: one more part and one more copy.
	first, _ := os.ReadFile(y.config())
	for i, name := range []string{"win-3", "win-4"} {
		before, _ := os.ReadFile(y.config())
		y.onCode = func(y *yard) { y.join(name) }
		copied := ".config.before-dmc" + []string{"", "-2"}[i]
		_, errs, code := y.add(name, adds...)
		see(t, errs, "is kept as "+copied+"\n", "The one from before is "+filepath.Join(filepath.Dir(y.config()), copied)+".\n")
		if is, _ := os.ReadFile(filepath.Join(filepath.Dir(y.config()), copied)); code != codeOK || string(is) != string(before) {
			t.Errorf("exit code %d, the copy has\n%s", code, is)
		}
	}
	y.has(map[string]string{"config": y.part("win-4") + y.part("win-3") + y.part("win-2"), ".config.before-dmc": string(first), ".config.before-dmc-2": y.part("win-3") + y.part("win-2")})
}

// ~/.ssh itself is not there either: the key is in another folder.
func TestTheEntryWithoutAFolder(t *testing.T) {
	answers := slices.Clone(adds)
	answers[2] = "~/keys/jobs.pub"
	for _, wrong := range []bool{false, true} {
		y := newYard(t)
		y.noKeys()
		y.write("home/keys/jobs.pub", newPublicKey(t)+"\n")
		y.realSSH(nil)
		if wrong {
			usual := way.config
			way.config = func(ctx context.Context, alias string) (string, error) {
				says, err := usual(ctx, "another")
				return strings.ReplaceAll(says, "another", alias), err
			}
		}
		_, errs, code := y.add("win-2", answers...)
		if i, err := os.Stat(filepath.Dir(y.config())); wrong && err == nil || !wrong && (err != nil || runtime.GOOS != "windows" && i.Mode().Perm() != 0o700) || (code == codeOK) == wrong {
			t.Errorf("exit code %d, its folder: %v\n%s", code, err, errs)
		}
		if wrong {
			see(t, errs, "Added to ", y.config()+" is taken away again.\n", byHand)
		}
	}
}

// included writes a file that ssh takes from a configuration, and returns the line for it.
func (y *yard) included(text string) string {
	y.Helper()
	y.write("home/included", text)
	path := filepath.Join(y.home, "included")
	if runtime.GOOS == "windows" { // ssh refuses one that others may read, and the folder for tests can be open to some
		if out, err := exec.Command("icacls", path, "/inheritance:r", "/grant:r", os.Getenv("USERNAME")+":F").CombinedOutput(); err != nil {
			y.Fatalf("%v: %s", err, out)
		}
	}
	return "Include " + filepath.ToSlash(path) + "\n"
}

// Another value wins, so dmc would only make a mess.
func TestTheEntryWouldNotWork(t *testing.T) {
	const (
		sets  = "The part would not work there: a line above it, or an included file, sets "
		place = ". It works at the top of the file, with the line Host * under it."
	)
	for before, says := range map[string]string{
		"User bob\n":                     sets + "User bob" + place,
		"HostKeyAlias all\nHost x\n":     sets + "HostKeyAlias all" + place,
		"ProxyJump none\n":               sets + "ProxyCommand none, or ProxyJump none" + place,
		"ProxyCommand none\nHost x\n":    sets + "ProxyCommand none, or ProxyJump none" + place,
		"ProxyJump lab-1\n":              "",
		"ProxyCommand nc 192.0.2.7 22\n": "",
		"INCLUDED\nHost *\n  User eve\n": sets + "User bob" + place,
	} {
		y := newYard(t)
		before = strings.Replace(before, "INCLUDED\n", y.included("User bob\n"), 1)
		y.write("home/.ssh/config", before)
		y.realSSH(nil)
		if before == "ProxyJump none\n" { // it stands in the way of one ssh (9.5 of Windows), and not of another (9.2 of Debian)
			y.write("home/.ssh/config", before+y.part("win-2"))
			said, err := sshTried(context.Background(), y.config(), "win-2")
			if err != nil {
				t.Fatal(err)
			}
			y.write("home/.ssh/config", before)
			if strings.Contains(said, "\nproxycommand ") {
				if _, errs, code := y.add("win-2", adds...); code != codeOK || !strings.Contains(errs, "Added to ") {
					t.Errorf("below %q, which changes nothing for this ssh: exit code %d\n%s", before, code, errs)
				}
				continue
			}
		}
		_, errs, code := y.add("win-2", adds...)
		if says == "" { // that is an entry for every computer
			see(t, errs, "ssh win-2 does not go through dmc connect win-2 now", "Then press Enter:")
			unseen(t, errs, "Add it for me")
		} else {
			see(t, errs, "Add it for me", says+" Nothing was changed.\nChange "+y.config()+byHand, "ssh win-2 still does not go through")
		}
		unseen(t, errs, "Added to")
		if code != codeAway {
			t.Errorf("exit code %d", code)
		}
		y.has(map[string]string{"config": before})
		if says == "" {
			continue
		}
		// He does what it says: it works, and for all other computers nothing is different.
		about := func() string {
			said, err := sshTried(context.Background(), y.config(), "host.example")
			if err != nil {
				t.Fatal(err)
			}
			return said
		}
		other := about()
		y.write("home/.ssh/config", y.part("win-2")+"Host *\n"+before)
		if about() != other {
			t.Errorf("with the part above %q ssh goes another way to other computers", before)
		}
		if _, errs, code = y.add("win-2", "n"); code != codeOK {
			t.Errorf("with the part above %q: exit code %d\n%s", before, code, errs)
		}
		said, _ := sshTried(context.Background(), y.config(), "win-2")
		if said = strings.ReplaceAll(said, "\r", ""); !strings.Contains(said, "\nuser anna\n") || !strings.Contains(said, "\nhostkeyalias win-2\n") {
			t.Errorf("with the part above %q ssh does not take the values of the part", before)
		}
	}

	// An included file that stands against nothing.
	y := newYard(t)
	before := y.included("Host other\n  User bob\n") + "Host *\n  User eve\n"
	y.write("home/.ssh/config", before)
	y.realSSH(nil)
	if _, errs, code := y.add("win-2", adds...); code != codeOK || !strings.Contains(errs, "Added to ") {
		t.Errorf("exit code %d\n%s", code, errs)
	}

	// ssh reads the text in another way than dmc. Each value counts.
	for key, value := range map[string]string{"proxycommand": "none", "hostname": "192.0.2.7", "user": "bob", "hostkeyalias": "all", "identityfile": "~/.ssh/other"} {
		y := newYard(t)
		y.write("home/.ssh/config", "Host other\n")
		y.realSSH(nil)
		usual, n := way.tried, 0
		way.tried = func(ctx context.Context, file, alias string) (string, error) {
			says, err := usual(ctx, file, alias)
			if n++; n == 1 { // the part alone
				return says, err
			}
			var all []string
			for line := range strings.Lines(says) {
				if name, _, _ := strings.Cut(line, " "); name == key {
					line = key + " " + value + "\n"
				}
				all = append(all, line)
			}
			return strings.Join(all, ""), err
		}
		_, errs, code := y.add("win-2", adds...)
		if code != codeAway || n != 2 || !strings.Contains(strings.ToLower(errs), strings.ToLower(sets+key+" "+value+place+" Nothing was changed.")) {
			t.Errorf("%s: exit code %d\n%s", key, code, errs)
		}
		y.has(map[string]string{"config": "Host other\n"})
	}
}

// dmc does not touch these, and does not offer it.
func TestAFileThatDmcDoesNotTouch(t *testing.T) {
	byThePerson := func(t *testing.T, y *yard) {
		t.Helper()
		_, errs, _ := y.add("win-2", append(slices.Clone(adds[:7]), "")...)
		see(t, errs, "Then press Enter:")
		unseen(t, errs, "Add it for me", "Added to")
	}
	for name, text := range map[string]string{"a NUL byte": "Port 7\n\x00", "no UTF-8": "# caf\xe9\nPort 7\n", "UTF-16": "\xff\xfeP\x00o\x00"} {
		t.Run(name, func(t *testing.T) {
			y := newYard(t) // its ssh has read the file, whatever is in it
			y.write("home/.ssh/config", text)
			byThePerson(t, y)
			y.has(map[string]string{"config": text})
		})
	}
	t.Run("a link", func(t *testing.T) {
		y := newYard(t)
		y.write("home/shared", "Port 7\n")
		if err := os.Symlink(filepath.Join(y.home, "shared"), y.config()); err != nil {
			t.Skip(err) // Windows may not allow it
		}
		byThePerson(t, y)
		if b, _ := os.ReadFile(filepath.Join(y.home, "shared")); string(b) != "Port 7\n" {
			t.Errorf("%q", b)
		}
	})
	t.Run("a link to nothing", func(t *testing.T) {
		y := newYard(t)
		if err := os.Symlink(filepath.Join(y.home, "shared"), y.config()); err != nil {
			t.Skip(err)
		}
		byThePerson(t, y)
		if !free(filepath.Join(y.home, "shared")) {
			t.Error("the file behind it was made")
		}
	})
	t.Run("a folder", func(t *testing.T) {
		y := newYard(t)
		y.write("home/.ssh/config/x", "")
		byThePerson(t, y)
	})
	t.Run("another entry", func(t *testing.T) {
		y := newYard(t)
		y.realSSH(nil)
		y.write("home/.ssh/config", "Host win-2\n  HostName 192.0.2.7\n")
		byThePerson(t, y)
		y.has(map[string]string{"config": "Host win-2\n  HostName 192.0.2.7\n"})
	})
	t.Run("another alias", func(t *testing.T) {
		y := newYard(t)
		y.measured("win-2")
		y.write("machines.d/jobs.toml", "[runner.big]\nnode = \"win-2\"\nlabels = [\"windows\"]\nssh = \"big-box\"\n")
		y.write("machines.d/.win-2.add", "{}\n")
		y.Restart(context.Background())
		y.leads["big-box"] = "win-2"
		_, errs, code := y.add("win-2", "n", "", "")
		see(t, errs, "Add this to ", "Then press Enter:")
		unseen(t, errs, "Add it for me")
		if code != codeOK {
			t.Errorf("exit code %d", code)
		}
	})
	t.Run("only to read", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root may write it")
		}
		y := newYard(t)
		y.realSSH(nil)
		y.write("home/.ssh/config", "Port 7\n")
		if err := os.Chmod(y.config(), 0o400); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(y.config(), 0o600) })
		_, errs, code := y.add("win-2", adds...)
		see(t, errs, y.config()+" cannot be written: ", "Nothing was changed.\nChange "+y.config()+byHand)
		unseen(t, errs, "Added to")
		if code != codeAway {
			t.Errorf("exit code %d", code)
		}
		y.has(map[string]string{"config": "Port 7\n"})
	})
}

// He, or his editor, writes the file while dmc is at work. His text stays.
func TestSomebodyChangesTheFile(t *testing.T) {
	const his = "Port 7\nHost his\n"
	for name, c := range map[string]struct {
		before string // empty: there is no file
		at     int
		wrong  bool // ssh does not go the right way afterwards
		has    func(y *yard) map[string]string
		says   string
	}{
		"during the question":            {"Port 7\n", 2, false, nil, "Added to "},
		"before it is written":           {"Port 7\n", 0, false, func(*yard) map[string]string { return map[string]string{"config": his} }, " cannot be written: somebody has changed it meanwhile. Nothing was changed."},
		"makes one during the question":  {"", 2, false, func(*yard) map[string]string { return map[string]string{"config": his} }, "Somebody has changed "},
		"makes one before it is written": {"", 0, false, func(*yard) map[string]string { return map[string]string{"config": his} }, " cannot be written: "},
		"before it is put back": {"Port 7\n", 3, true, func(*yard) map[string]string {
			return map[string]string{"config": his, ".config.before-dmc": "Port 7\n"}
		}, " stays as it is now: somebody has changed it meanwhile. To undo it, take out the part from the line # dmc agent add win-2 to the next empty line. The file from before is "},
		"before the new one is taken away": {"", 3, true, func(*yard) map[string]string { return map[string]string{"config": his} }, " stays as it is now: somebody has changed it meanwhile."},
	} {
		t.Run(name, func(t *testing.T) {
			y := newYard(t)
			if c.before != "" {
				y.write("home/.ssh/config", c.before)
			}
			y.realSSH(func(n int) {
				if n == c.at {
					y.write("home/.ssh/config", his)
				}
			})
			_, errs, code := y.add("win-2", adds...)
			see(t, errs, "Add it for me", c.says)
			if c.has == nil { // the change is a part of what is written
				y.has(map[string]string{"config": "Port 7\n" + y.part("win-2") + "Host his\n", ".config.before-dmc": his})
				if code != codeOK {
					t.Errorf("exit code %d", code)
				}
				return
			}
			see(t, errs, byHand)
			y.has(c.has(y))
			if code != codeAway {
				t.Errorf("exit code %d", code)
			}
		})
	}
	// Something takes the name of the copy, or a link comes in the place of the file.
	for name, does := range map[string]func(y *yard) error{
		"a copy": func(y *yard) error { y.write("home/.ssh/.config.before-dmc", "his"); return nil },
		"a link": func(y *yard) error {
			y.write("home/shared", "Port 7\n")
			os.Remove(y.config())
			return os.Symlink(filepath.Join(y.home, "shared"), y.config())
		},
	} {
		y := newYard(t)
		y.write("home/.ssh/config", "Port 7\n")
		done, able := false, true
		y.realSSH(func(n int) {
			if n == 0 && !done {
				done, able = true, does(y) == nil // Windows may not allow a link
			}
		})
		_, errs, code := y.add("win-2", adds...)
		if !able {
			continue
		}
		see(t, errs, " cannot be written: ", "Nothing was changed.", byHand)
		want := map[string]string{"config": "Port 7\n"}
		if name == "a copy" {
			want[".config.before-dmc"] = "his"
		} else if b, _ := os.ReadFile(filepath.Join(y.home, "shared")); string(b) != "Port 7\n" {
			t.Errorf("the file behind the link has %q", b)
		}
		if y.has(want); code != codeAway {
			t.Errorf("%s: exit code %d", name, code)
		}
	}
	// He has added an entry of his own, right or not.
	for entry, says := range map[string]string{
		"Host win-2\n  ProxyCommand dmc connect win-2\n": "ssh win-2 goes through dmc connect win-2 already, so nothing was written.\n",
		"Host win-2\n  HostName 192.0.2.7\n":             "Somebody has changed ",
	} {
		y := newYard(t)
		y.write("home/.ssh/config", "Port 7\n")
		y.realSSH(func(n int) {
			if n == 2 {
				y.write("home/.ssh/config", entry)
			}
		})
		_, errs, code := y.add("win-2", adds...)
		see(t, errs, says)
		if (code == codeOK) != strings.Contains(entry, "Proxy") {
			t.Errorf("exit code %d\n%s", code, errs)
		}
		y.has(map[string]string{"config": entry})
	}
}

// The file is written, and ssh still does not go the right way: it reads another one, for example.
func TestTheEntryIsPutBack(t *testing.T) {
	for _, before := range []string{"\r\n# mine\r\nHost other\r\n", "", "none"} {
		for name, says := range map[string]string{
			"still wrong": "ssh win-2 still does not go through dmc connect win-2.\n",
			"an error":    "the configuration of ssh cannot be read: exit status 255\n",
			"Ctrl+C":      "",
		} {
			t.Run(name, func(t *testing.T) {
				y := newYard(t)
				want := map[string]string{}
				if before != "none" {
					y.write("home/.ssh/config", before)
					want = map[string]string{"config": before, ".config.before-dmc": before}
				}
				ctx, stop := context.WithCancel(context.Background())
				defer stop()
				seen := ""
				y.realSSH(func(n int) {
					if n == 3 {
						b, _ := os.ReadFile(y.config())
						if seen = string(b); name == "Ctrl+C" {
							stop()
						}
					}
				})
				usual, n := way.config, 0
				way.config = func(ctx context.Context, alias string) (string, error) {
					said, err := usual(ctx, alias)
					if n++; n == 3 {
						if name == "an error" {
							return "", errors.New("exit status 255")
						}
						return "hostname win-2\n", err
					}
					return said, err
				}
				_, errs, code := y.addWith(ctx, "win-2", strings.NewReader(strings.Join(append(slices.Clone(adds), ""), "\n")))
				if !strings.Contains(seen, "Host win-2") {
					t.Fatalf("it was not written: %q\n%s", seen, errs)
				}
				see(t, errs, "Added to ", says, map[bool]string{true: y.config() + " is taken away again.\n", false: y.config() + " has the text from before again. The copy " + y.spare() + " stays too.\n"}[before == "none"])
				if name == "Ctrl+C" {
					see(t, errs, "Stopped. What is done stays")
					unseen(t, errs, "press Enter", "by hand")
				} else {
					see(t, errs, "Change "+y.config()+byHand, "ssh win-2 still does not go through dmc connect win-2, so win-2 is not tested.")
				}
				if want := map[bool]int{true: codeStopped, false: codeAway}[name == "Ctrl+C"]; code != want {
					t.Errorf("exit code %d", code)
				}
				y.has(want)
			})
		}
	}
}

// Ctrl+C before the file is touched, and an ssh that cannot read the new text.
func TestTheEntryIsNotWritten(t *testing.T) {
	y := newYard(t)
	y.write("home/.ssh/config", "Port 7\n")
	ctx, stop := context.WithCancel(context.Background())
	y.realSSH(func(n int) {
		if n == 0 {
			stop()
		}
	})
	_, errs, code := y.addWith(ctx, "win-2", strings.NewReader(strings.Join(append(slices.Clone(adds), ""), "\n")))
	if unseen(t, errs, "Added to", "by hand"); code != codeStopped {
		t.Errorf("exit code %d", code)
	}
	y.has(map[string]string{"config": "Port 7\n"})

	y = newYard(t)
	y.write("home/.ssh/config", "Port 7\n")
	y.realSSH(nil)
	way.tried = func(context.Context, string, string) (string, error) { return "", errors.New("exit status 255") }
	_, errs, _ = y.add("win-2", adds...)
	see(t, errs, "The new text could not be tried: exit status 255. Nothing was changed.\n", byHand)
	y.has(map[string]string{"config": "Port 7\n"})
}

// The number 2 and nobody at the keyboard: nothing is written.
func TestTheEntryOfThePerson(t *testing.T) {
	y := newYard(t)
	y.write("home/.ssh/config", "Port 7\n")
	y.realSSH(nil)
	_, errs, code := y.add("win-2", append(slices.Clone(adds[:7]), "", "yes", "3", "2")...)
	see(t, errs, "Your choice: Your choice: Type a number from 1 to 2.\nYour choice: Type a number from 1 to 2.\nYour choice: ", "ssh win-2 still does not go through dmc connect win-2, so win-2 is not tested.")
	if code != codeAway {
		t.Errorf("exit code %d", code)
	}
	if _, _, code = y.add("win-2", "n", ""); code != codeWrong {
		t.Errorf("nobody: exit code %d", code)
	}
	y.has(map[string]string{"config": "Port 7\n"})
}

// The disk is full, for example.
func TestTheWritingFails(t *testing.T) {
	const before = "Host other\n  Port 2222\n"
	usual := writeAt
	defer func() { writeAt = usual }()
	for good, want := range map[int]map[string]string{ // so many bytes are written before each error
		1: {"config": before},
		2: {"config": "# dt other\n  Port 2222\n", ".config.before-dmc": before},
	} {
		y := newYard(t)
		y.realSSH(nil)
		y.write("home/.ssh/config", before)
		n := 0
		writeAt = func(f *os.File, b []byte, at int64) (int, error) {
			if n++; n > good {
				return usual(f, b, at)
			}
			done, _ := usual(f, b[:map[int]int{1: 3, 2: 0}[n]], at)
			return done, errors.New("no space left on device")
		}
		_, errs, code := y.add("win-2", adds...)
		if good == 1 {
			see(t, errs, y.config()+" cannot be written: no space left on device. Nothing was changed.\n", byHand)
		} else {
			see(t, errs, y.config()+" could be written only in part: no space left on device", ". The file from before is "+y.spare()+": put it back.\n", byHand)
		}
		unseen(t, errs, "Added to")
		if code != codeAway || n != 2 {
			t.Errorf("exit code %d, %d times written", code, n)
		}
		y.has(want)
	}
}

// The machine has an entry, and its new line another key: he hears it, or ssh goes on with the old one.
func TestTheEntryNamesAnotherKey(t *testing.T) {
	for name, c := range map[string]struct {
		does func(y *yard) // before he presses Enter
		says string
		code int
	}{
		"he leaves it":    {nil, "If ssh asks about a fingerprint", codeOK}, // the sign-in tells whether it works
		"he puts it in":   {func(y *yard) { y.changes("id_ed25519", "dmc_ed25519") }, "If ssh asks about a fingerprint", codeOK},
		"he breaks it":    {func(y *yard) { y.changes("connect %h", "connect win-3") }, "ssh win-2 does not go through dmc connect win-2 now", codeAway},
		"nobody is there": {nil, "", codeWrong},
	} {
		t.Run(name, func(t *testing.T) {
			y := newYard(t)
			y.realSSH(nil)
			y.add("win-2", adds...)
			// The same key once more: there is nothing to say.
			if _, errs, code := y.add("win-2", "y", ""); code != codeOK || strings.Contains(errs, "is not set to use") {
				t.Fatalf("exit code %d\n%s", code, errs)
			}
			y.pair("dmc_ed25519")
			in := &answers{lines: []string{"y", "", "", ""}, before: map[int]func(){2: func() {
				if c.does != nil {
					c.does(y)
				}
			}}}
			if c.code == codeWrong {
				in.lines = in.lines[:2]
			}
			_, errs, code := y.addWith(context.Background(), "win-2", in)
			see(t, errs, "  1  ~/.ssh/dmc_ed25519.pub\n", "ssh win-2 is not set to use the key that is in the line. In "+y.config()+", set IdentityFile ~/.ssh/dmc_ed25519 for win-2.\nThen press Enter: ", c.says)
			if code != c.code || strings.Contains(y.happened(), "sign in") != (code == codeOK) {
				t.Errorf("exit code %d, %s\n%s", code, y.happened(), errs)
			}
		})
	}
	a := &adding{home: filepath.Join(t.TempDir(), "anna b")}
	a.key = filepath.Join(a.home, "my keys", "jobs.pub")
	for says, want := range map[string]bool{
		"identityfile ~/.ssh/id_rsa\nidentityfile ~/my keys/jobs\n":                 true,
		"identityfile ~/my keys/jobs.pub\r\n":                                       true,
		"identityfile " + filepath.ToSlash(a.home) + "/my keys/jobs\n":              true,
		"identityfile \"" + filepath.Join(a.home, "my keys", "jobs") + "\"\n":       true,
		"identityfile ~/my keys/jobs2\n":                                            false,
		"identityfile none\nuser ~/my keys/jobs\n":                                  false,
		"identityfile " + strings.ToUpper(filepath.Join(a.home, "my keys", "jobs")): runtime.GOOS == "windows",
	} {
		if a.uses(says) != want {
			t.Errorf("%q: %v", says, !want)
		}
	}
}

// changes is what somebody does to his configuration of ssh with an editor.
func (y *yard) changes(old, new string) {
	b, _ := os.ReadFile(y.config())
	y.write("home/.ssh/config", strings.Replace(string(b), old, new, 1))
}

// Only the text: ssh of other systems does not read a file with a mark at its start.
func TestWhereThePartGoes(t *testing.T) {
	const bom = "\xef\xbb\xbf"
	for before, want := range map[string]string{
		"":                             "P\n\n",
		bom:                            bom + "P\n\n",
		bom + "Host x\n":               bom + "P\n\nHost x\n",
		bom + "# y\nHost x\n":          bom + "P\n\n# y\nHost x\n",
		bom + "Port 7\r\nHost x":       bom + "Port 7\r\nP\r\n\r\nHost x",
		"Port 7":                       "Port 7\nP\n\n",
		"Port 7\r\nUser x":             "Port 7\r\nUser x\r\nP\r\n\r\n",
		"# only this":                  "# only this\nP\n\n",
		"\n":                           "\nP\n\n",
		"HOST\n":                       "P\n\nHOST\n",
		"mAtCh all\n":                  "P\n\nmAtCh all\n",
		"Hosts x\nMatching\nPort 7\n":  "Hosts x\nMatching\nPort 7\nP\n\n",
		"# a\nPort 7\n#b\n\t# c\nHost": "# a\nPort 7\nP\n\n#b\n\t# c\nHost",
		"Port 7 # Host x\nHost\tx\n":   "Port 7 # Host x\nP\n\nHost\tx\n",
	} {
		if got := string(sshFile{text: []byte(before)}.with("P")); got != want {
			t.Errorf("%q becomes\n%q\nwant\n%q", before, got, want)
		}
	}
}

func TestAMarkAtTheStartOfTheFile(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("ssh reads such a file only on Windows")
	}
	y := newYard(t)
	y.realSSH(nil)
	y.write("home/.ssh/config", "\xef\xbb\xbfHost *\n  User bob\n")
	if _, errs, code := y.add("win-2", adds...); code != codeOK {
		t.Errorf("exit code %d\n%s", code, errs)
	}
	y.has(map[string]string{"config": "\xef\xbb\xbf" + y.part("win-2") + "Host *\n  User bob\n", ".config.before-dmc": "\xef\xbb\xbfHost *\n  User bob\n"})
}
