package setup

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// moved puts a folder of dmc-agent on another drive, as far as a test has one, with a link in its place.
func (b *bench) moved(dir, to string) (real string) {
	b.Helper()
	real = filepath.Join(b.dir, to)
	must(b.T, os.Rename(dir, real))
	b.link(real, dir)
	return real
}

// inside are the files and folders in it.
func inside(t *testing.T, dir string) (list []string) {
	must(t, filepath.WalkDir(dir, func(path string, _ os.DirEntry, err error) error {
		if rel, _ := filepath.Rel(dir, path); rel != "." {
			list = append(list, filepath.ToSlash(rel))
		}
		return err
	}))
	return list
}

func write(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		must(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700))
		must(t, os.WriteFile(filepath.Join(dir, name), []byte("something"), 0o600))
	}
}

// Behind a link is a folder that dmc-agent has not made. Its own files go from there, the key above all, and nothing else does.
func TestUninstallBehindALink(t *testing.T) {
	strange := []string{"notes.txt", "photos/one.jpg", "photos/key", "jobs/shop-j142/result.txt", "jobs/list.txt", "openssh/mine.txt"}
	for name, more := range map[string][]string{"only its own": nil, "with what is of others": strange} {
		t.Run(name, func(t *testing.T) {
			b, d := newBench(t), newDoor(t)
			b.installed(d, nil)
			dirs := []string{filepath.Dir(b.files.Config)}
			if data := filepath.Dir(b.files.Key); data != dirs[0] { // Linux has two
				dirs = append(dirs, data)
			}
			var real []string
			b.kill()
			os.Remove(b.files.Status + ".half") // of the agent of this test
			for i, dir := range dirs {
				write(t, dir, "jobs/shop-j142/where.json", "jobs/shop-j142/where-s2.json", "jobs/shop-j142/works", "jobs/shop-j142/works-s2", "jobs/shop-j142/lock", "jobs/shop-j143/where.json", "speed.json", "speed.json.lock", "pause.json",
					"openssh/sshd_config", "openssh/host_key", "openssh/host_key.pub", "openssh/authorized_keys", "openssh/sshd.log", "openssh/9.9.0.0p1-Preview/sshd.exe",
					"openssh/9.9.0.0p1-Preview/LICENSE.txt", "openssh/9.9.0.0p1-Preview.broken-1/libcrypto.dll", "openssh/9.9.0.0p1-Preview/_manifest/spdx_2.2/bsi.json")
				real = append(real, b.moved(dir, "drive "+string(rune('a'+i))))
				write(t, real[i], more...)
			}
			if code := Uninstall(t.Context(), b.options()); code != OK {
				t.Errorf("it ends with %d", code)
			}
			b.has("dmc-agent was taken away: its program, its key, its settings")
			for i, dir := range dirs {
				if there(dir) {
					t.Errorf("the link %s is still there", dir)
				}
				if left := slices.DeleteFunc(inside(t, real[i]), func(name string) bool {
					return slices.ContainsFunc(more, func(m string) bool { return m == name || strings.HasPrefix(m, name+"/") })
				}); len(left) > 0 {
					t.Errorf("of dmc-agent there is still %q", left)
				}
				for _, name := range more {
					if c, _ := os.ReadFile(filepath.Join(real[i], name)); string(c) != "something" {
						t.Errorf("%s of somebody else is gone", name)
					}
				}
				says := "  the folder " + real[i] + ", which is empty now. " + dir + " was a link to it\n"
				if more != nil {
					says = "  the folder " + real[i] + " with what is not of dmc-agent: jobs/list.txt, jobs/shop-j142/result.txt, notes.txt, openssh/mine.txt, photos. " + dir + " was a link to it\n"
				}
				b.has("Left as it is, for you to decide:\n", says)
			}
		})
	}
}

// Behind a link lies what somebody else has given a name of the same kind. dmc-agent has not made it, so it is named and stays.
func TestWhatOnlyLooksLikeItsOwnStays(t *testing.T) {
	own := []string{"key", "agent.toml.123456.tmp", "key." + strings.Repeat("A2", 13) + ".tmp", "dmc-agent.before.exe", "dmc-agent.before-2.exe", "dmc-agent.new.exe.part", "dmc-ssh.task.xml",
		"update.json", "update.json.lock", "update.json.123456.tmp", "dmc-agent.exe.back",
		"jobs/shop-j142/where-s2.json", "jobs/my-shop-j143/works-s2", "openssh/10.4.0.0p1-Preview/ssh.exe", "openssh/10.4.0.0p1-Preview.new/sshd.exe",
		"openssh/9.8.1.0p1-Beta.broken-12/_manifest/spdx_2.2/manifest.cat"}
	of := map[string][]string{ // each folder or file that is named, with what is in it
		"openssh/OpenSSH-Win64":                {"ssh.exe", "sshd.exe", "LICENSE.txt"},
		"openssh/10.4":                         {"ssh.exe"},
		"openssh/v9.9.0.0p1-Preview":           {"sshd.exe"},
		"openssh/9.9.0.0p1-Preview-mine":       {"sshd.exe"},
		"openssh/10.4.0.0p1-Preview/ssh-x.exe": nil, "openssh/10.4.0.0p1-Preview/bsi.json": nil,
		"jobs/backup": {"lock", "old", "where.json"}, "jobs/shop-j142/whereabouts.json": nil, "jobs/shop-j142-s2": {"lock"},
		"agent.toml.mine.tmp": nil, "key.old.tmp": nil, "dmc-agent.before-the-trip.exe": nil, "dmc-agent-removed-by-me.exe": nil, "dmc-backup.task.xml": nil,
	}
	dir := t.TempDir()
	write(t, dir, prefixed("tools", own)...)
	for name, in := range of {
		if in == nil {
			write(t, dir, "tools/"+name)
		}
		write(t, dir, prefixed("tools/"+name, in)...)
	}
	strange, some, err := clearOwn(filepath.Join(dir, "tools"), "", "")
	slices.Sort(strange)
	if want := slices.Sorted(maps.Keys(of)); err != nil || !some || !slices.Equal(strange, want) {
		t.Errorf("it names\n%q\nand not\n%q, %v", strange, want, err)
	}
	for name, in := range of {
		if in == nil {
			in = []string{""}
		}
		for _, file := range prefixed("tools/"+name, in) {
			if c, _ := os.ReadFile(filepath.Join(dir, file)); string(c) != "something" {
				t.Errorf("%s of somebody else is gone", file)
			}
		}
	}
	for _, name := range own {
		if there(filepath.Join(dir, "tools", name)) {
			t.Errorf("%s of dmc-agent is still there", name)
		}
	}
}

func prefixed(dir string, names []string) (list []string) {
	for _, name := range names {
		list = append(list, dir+"/"+name)
	}
	return list
}

// One folder in it can be a link too.
func TestUninstallWithALinkInside(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	b.installed(d, nil)
	dir := filepath.Dir(b.files.Config)
	write(t, dir, "jobs/shop-j142/where.json")
	real := b.moved(filepath.Join(dir, "jobs"), "elsewhere")
	write(t, real, "notes.txt")
	if code := Uninstall(t.Context(), b.options()); code != OK || there(dir) {
		t.Errorf("it ends with %d, and its folder is there: %v", code, there(dir))
	}
	if left := inside(t, real); !slices.Equal(left, []string{"notes.txt"}) {
		t.Errorf("there is %q", left)
	}
	b.has("  the folder " + real + " with what is not of dmc-agent: jobs/notes.txt. " + filepath.Join(dir, "jobs") + " was a link to it\n")
}

// A drive that is away keeps its key, and nobody says that it is gone.
func TestUninstallOfALinkToNowhere(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	b.installed(d, nil)
	b.kill()
	dir := filepath.Dir(b.files.Key)
	real := b.moved(dir, "a drive")
	must(t, os.Rename(real, real+" that is away"))
	Uninstall(t.Context(), b.options())
	b.has("  what may be in the folder ", real+", which cannot be looked at. "+dir+" was a link to it\n")
	b.has("dmc-agent was taken away as far as it could be found: its program, its key, its settings, and dmc-agent (")
	if there(dir) || !there(filepath.Join(real+" that is away", "key")) {
		t.Error("the link is there, or more than the link is gone")
	}
}
