package setup

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/tray"
)

// The icon ends before its program is changed, and comes back as the program that is there then.
func TestAnUpdateWhileTheIconIsShown(t *testing.T) {
	for name, c := range map[string]struct {
		next  string
		shown bool
		err   error
		code  int
		icon  string // empty: none was started
	}{
		"the new one works":  {otherAgent, true, nil, OK, otherAgent},
		"it is not let in":   {lostAgent, true, nil, Away, "the one before"},
		"none was shown":     {otherAgent, false, nil, OK, ""},
		"it cannot be shown": {otherAgent, true, errors.New("no"), OK, otherAgent},
	} {
		t.Run(name, func(t *testing.T) {
			b, d := newBench(t), newDoor(t)
			b.waits = &Waits{Start: 2 * time.Second, Door: 5 * time.Second, Server: time.Second} // a whole program takes longer to begin
			o := b.installed(d, nil)
			b.real()
			t.Setenv("DISPLAY", ":7")
			t.Setenv("DMC_TEST_OTHER", "not for others")
			word := wordIcon
			if !c.shown {
				word = "status" // no icon, and it ends no more than any other
			}
			icon := b.sleeper(b.target(), word)
			b.waitsFor(1, b.is)
			b.program(c.next)
			linux.iconErr = c.err
			late := false
			b.event = func(line string, command bool) {
				late = late || command && strings.HasSuffix(line, " start dmc-agent.service") && c.shown && alive(icon)
			}
			o.Terminal = false
			if code := Install(t.Context(), o); code != c.code && (c.code != OK || code != Unasked) {
				t.Errorf("it ends with %d:\n%s", code, b.text())
			}
			b.event = nil
			if late || alive(icon) == c.shown {
				t.Errorf("the icon of before runs: %v, also when the next agent began: %v", alive(icon), late)
			}
			want := []string{c.icon}
			if c.icon == "" {
				want = nil
			} else if c.icon == "the one before" {
				real, _ := os.ReadFile(b.target())
				want[0] = string(real)
			}
			if !slices.Equal(linux.icons, want) {
				t.Errorf("%d icons were started, or another program", len(linux.icons))
			}
			for _, line := range b.runs {
				if !strings.Contains(line, "-icon") {
					continue
				}
				words := strings.Fields(line)
				number := strings.TrimPrefix(words[4], "--unit=dmc-agent-icon-")
				if _, err := strconv.ParseInt(number, 10, 64); err != nil {
					t.Errorf("the unit is %s", words[4])
				}
				words[4] = "--unit"
				words = slices.DeleteFunc(words, func(w string) bool { return strings.HasPrefix(w, "--setenv=") && w != "--setenv=DISPLAY=:7" })
				want := "systemd-run --user --quiet --collect --unit --property=PartOf=graphical-session.target --property=KillMode=process --setenv=DISPLAY=:7 " + b.target() + " tray"
				if got := strings.Join(words, " "); got != want || strings.Contains(line, "not for others") {
					t.Errorf("it runs %s", line)
				}
			}
			if !slices.ContainsFunc(b.runs, func(line string) bool { return strings.Contains(line, " --unit=dmc-agent-update ") }) {
				t.Error("the update was not in a unit of its own")
			}
			if c.err != nil { // the unit says it only to the journal, and hands it on
				b.has("the icon was not started again: no. To start it: " + b.target() + " tray\nUpdated: ")
			}
			if c.code == OK {
				b.hasNot("is in place and connected") // the words of the unit that say nothing new
			}
			if there(wordsName(b.target())) {
				t.Error("the file with the words of the unit is still there")
			}
		})
	}
}

// An icon of the program that did not come through ends before its file goes.
func TestTheIconOfAProgramThatIsTakenBack(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	b.waits = &Waits{Start: 2 * time.Second, Door: 5 * time.Second, Server: time.Second} // a whole program takes longer to begin
	b.installed(d, nil)
	b.real()
	s, _ := begin(b.options())
	b.sleeper(b.target(), wordIcon)
	b.waitsFor(1, b.is)
	before, err := os.ReadFile(b.target())
	must(t, err)
	next := stagedName(b.target())
	must(t, copyFile(os.Args[0], next))
	f, err := os.OpenFile(next, os.O_APPEND|os.O_WRONLY, 0)
	must(t, err)
	_, err = f.WriteString("newer")
	must(t, errors.Join(err, f.Close()))
	undo, err := s.swap(t.Context(), next, nil)
	must(t, err)
	second := b.sleeper(b.target(), wordIcon)
	b.waitsFor(1, b.is)
	if left := undo(); len(left) > 0 || alive(second) {
		t.Errorf("%q is left, and the icon of the new program runs: %v", left, alive(second))
	}
	units := map[string]bool{}
	for _, line := range b.runs {
		if _, rest, ok := strings.Cut(line, " --unit=dmc-agent-icon-"); ok {
			units[strings.Fields(rest)[0]] = true
		}
	}
	if len(units) != 2 {
		t.Errorf("the units are %v: the name of one that has just ended may still be taken", units)
	}
	if n := len(linux.icons); n != 2 || linux.icons[1] != string(before) || linux.icons[0] == linux.icons[1] {
		t.Errorf("%d icons were started, or others", n)
	}
}

func TestTheIconAtTheSignIn(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	path := filepath.Join(b.home, ".config", "autostart", "dmc-agent-tray.desktop")
	o := b.installed(d, nil)
	c, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(c), `Exec="`+b.target()+`" tray`) {
		t.Fatalf("%v, %s", err, c)
	}

	// Somebody has removed it. What there is to do now is no reason to write it again.
	must(t, os.Remove(path))
	o.Terminal = false
	for _, next := range []string{goodAgent, otherAgent, goodAgent} {
		b.program(next)
		b.ends(Unasked, o)
		b.hasNot("the icon of dmc-agent comes when")
		if there(path) {
			t.Fatalf("%q has written it again:\n%s", next, b.text())
		}
	}
	b.spoil()
	b.forget()
	b.ends(Unasked, o)
	if b.has("Repaired: "); there(path) {
		t.Fatal("a repair has written it again")
	}
	must(t, os.WriteFile(path, c, 0o644))

	// Somebody has turned it off, and an install is no reason to turn it on again.
	off := strings.Replace(string(c), "[Desktop Entry]\n", "[Desktop Entry]\nHidden=true\n", 1)
	must(t, os.WriteFile(path, []byte(off), 0o644))
	o.Terminal = false
	b.ends(Unasked, o)
	b.program(otherAgent)
	b.ends(Unasked, o)
	if c, _ := os.ReadFile(path); string(c) != off {
		t.Errorf("it is %s", c)
	}

	// From another shell too, and with the file that the menu of an icon makes where this one has its settings.
	b.shell(filepath.Join(b.dir, "another"))
	must(t, tray.Autostart(filepath.Join(b.dir, "another"), b.target()))
	if code := Uninstall(t.Context(), b.options()); code != OK {
		t.Errorf("it ends with %d:\n%s", code, b.text())
	}
	if second := tray.AutostartFile(filepath.Join(b.dir, "another")); there(path) || there(second) {
		t.Errorf("a file is still there: %v, %v", there(path), there(second))
	}
}

// What a line has made is taken away with it, and what was there before stays.
func TestTheIconOfAnInstallThatIsTakenBack(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	d.refuses = "not now"
	o := b.options()
	o.Join, o.Terminal = d.code("win-2"), false
	folder := filepath.Join(b.home, ".config", "autostart")
	b.ends(Away, o)
	if _, err := os.Lstat(folder); err == nil {
		t.Error("its folder is still there")
	}
	must(t, os.MkdirAll(folder, 0o700))
	b.ends(Away, o)
	if list, err := os.ReadDir(folder); err != nil || len(list) > 0 {
		t.Errorf("%v, %v", list, err)
	}
	must(t, tray.Autostart(filepath.Dir(folder), "/opt/mine"))
	before := b.snapshot()
	b.ends(Away, o)
	b.same(before)
}

// The desktop has the settings of the sign-in, and the shell of an install may have others.
func TestTheIconFromAShellWithOtherSettings(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	usual, other := filepath.Join(b.home, ".config"), filepath.Join(b.dir, "another")
	o := b.shell(other)
	o.Join, o.Terminal = d.code("win-2"), false
	d.refuses = "not now"
	b.ends(Away, o)
	if there(filepath.Join(usual, "autostart")) || there(filepath.Join(other, "autostart")) {
		t.Error("an install that was taken back has left a file for the sign-in")
	}
	d.refuses = ""
	b.forget()
	b.ends(Unasked, o)
	files := []string{tray.AutostartFile(usual), tray.AutostartFile(other)}
	for _, path := range files {
		if !tray.Starts(path, b.target()) {
			t.Errorf("%s does not start the icon", path)
		}
	}
	b.has("On a desktop, the icon of dmc-agent comes when " + b.who + " signs in. To turn that off: Show This Icon at Sign-In in its menu, or delete " + strings.Join(files, " and "))
	if code := Uninstall(t.Context(), b.options()); code != OK || there(files[0]) || there(files[1]) {
		t.Errorf("an uninstall ends with %d, and a file is left: %v, %v", code, there(files[0]), there(files[1]))
	}

	// Off in one of them is off.
	must(t, os.MkdirAll(filepath.Dir(files[0]), 0o700))
	must(t, os.WriteFile(files[0], []byte("[Desktop Entry]\nHidden=true\n"), 0o644))
	o.Join = d.code("win-2")
	b.ends(Unasked, o)
	if there(files[1]) {
		t.Error("it is on again for the other shell")
	}
}

// The name of the file is no proof that it is ours. What it starts can be this program all the same, so only what is sure is said.
func TestAFileForTheSignInOfAnotherProgram(t *testing.T) {
	for _, line := range []string{"/opt/mine/start", "dmc-agent tray", "env A=b dmc-agent tray"} {
		t.Run(line, func(t *testing.T) {
			b, d := newBench(t), newDoor(t)
			path := tray.AutostartFile(filepath.Join(b.home, ".config"))
			text := "[Desktop Entry]\nExec=" + line + "\n"
			must(t, os.MkdirAll(filepath.Dir(path), 0o700))
			must(t, os.WriteFile(path, []byte(text), 0o644))
			b.installed(d, nil)
			if code := Uninstall(t.Context(), b.options()); code != OK {
				t.Errorf("it ends with %d", code)
			}
			b.has("Left as it is, for you to decide:\n", "  the file "+path+" for the sign-in, which this program has not written\n")
			if c, _ := os.ReadFile(path); string(c) != text {
				t.Errorf("the file is %q", c)
			}
		})
	}
}

// The next run finds the program that could not be taken away, so it is no install and writes no file.
func TestTheFileForTheSignInStaysWithTheProgram(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root removes a file from every folder")
	}
	b, d := newBench(t), newDoor(t)
	d.refuses = "not now"
	o := b.options()
	o.Join, o.Terminal = d.code("win-2"), false
	folder := filepath.Dir(b.target())
	t.Cleanup(func() { os.Chmod(folder, 0o700) })
	b.event = func(line string, _ bool) {
		if strings.HasPrefix(line, "Installed: ") {
			must(t, os.Chmod(folder, 0o500))
		}
	}
	b.ends(Away, o)
	b.event = nil
	b.has("Not all could be taken back: the new program is still there: ",
		"with the new program stays what starts its icon at the sign-in. Delete "+tray.AutostartFile(filepath.Join(b.home, ".config")))
	if !there(b.target()) || !tray.Starts(tray.AutostartFile(filepath.Join(b.home, ".config")), b.target()) {
		t.Errorf("the program is there: %v, and the icon does not come with it", there(b.target()))
	}
}
