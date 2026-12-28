package agentcli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/read"
)

func linux2(t *testing.T) *computer {
	c := newComputer(t, "/users/anna", "", 5, read.Place{At: "/", ID: "sys", Kind: "nvme", Size: gib(50), Free: gib(20)}, read.Place{At: "/users", ID: "home", Kind: "nvme", Size: gib(480), Free: gib(412)},
		read.Place{At: "/data", ID: "data", Kind: "hdd", Size: gib(1863), Free: gib(1650)}, read.Place{At: "/mnt/my disk", ID: "my", Size: gib(9), Free: gib(9)}, read.Place{At: "/srv/data", ID: "srv", Kind: "ssd", Size: gib(9), Free: gib(9)},
		read.Place{At: "/far", ID: "far", Far: true}, read.Place{At: "/ram", ID: "ram", Memory: true}, read.Place{At: "/users/anna/usb", ID: "usb", Size: gib(9), Free: gib(9)})
	c.folders = append(c.folders, "/only", "/closed")
	c.others["/closed"] = "root"
	return c
}

func TestDrivesOnLinux(t *testing.T) {
	c := linux2(t)
	const caches = "Caches of build tools still go to /users, which dmc then does not watch.\n"
	c.mounts = c.mounts[:3]
	c.want(t, "", 0, "In use, best first: home, NVMe, 412 of 480 GiB free\nAlso here: /data, HDD, 1650 of 1863 GiB free. To use both: dmc-agent drive add /users /data\n", "")
	if got := strings.Join(c.system.sentence(&conf.OwnAgent{}), "\n"); got != "Jobs use /users now (NVMe, 412 of 480 GiB free). To use other drives, best first: dmc-agent drive add /users /data" {
		t.Error(got)
	}
	c.others["/data"] = "root"
	c.want(t, "add /users /data", 2, "dmc-agent: anna cannot make a folder in /data. Nothing was changed. Type this, then the same command again:\n  sudo install -d -o anna -m 700 /data/dmc-jobs\n", "")
	if c.made != nil {
		t.Errorf("made %q", c.made)
	}
	c.folders = append(c.folders, "/data/dmc-jobs")
	c.others["/data/dmc-jobs"] = "root"
	c.want(t, "add /data", 2, "dmc-agent: /data/dmc-jobs belongs to root, and not to anna. Nothing was changed\n", "")
	delete(c.others, "/data/dmc-jobs")
	const both = "home /users/anna/dmc-jobs; data /data/dmc-jobs"
	c.want(t, "add / /data", 0, "Jobs use /users (NVMe), then /data (HDD) from now on.\n", both)
	c.want(t, "remove home", 0, "home is out of the list. The files of jobs stay in /users/anna/dmc-jobs.\nJobs use /data (HDD) from now on.\n"+caches, "data /data/dmc-jobs")
	c.want(t, "add /users/anna", 0, "Jobs use /data (HDD), then /users (NVMe) from now on.\n", "data /data/dmc-jobs; home /users/anna/dmc-jobs")

	c = linux2(t)
	const there = "Nothing was changed. The drives here: /users, /data, /mnt/my disk, /srv/data\n"
	c.want(t, "add /data /nowhere", 2, "dmc-agent: there is no /nowhere here. "+there, "")
	c.want(t, "add /nowhere/x/y", 2, "dmc-agent: there is no /nowhere/x/y here. "+there, "")
	c.want(t, "add /data/x/y", 2, "dmc-agent: there is no folder /data/x, and only the last folder of a path is made. Nothing was changed\n", "")
	c.want(t, "add /users/anna/x/y", 2, "dmc-agent: there is no folder /users/anna/x, and only the last folder of a path is made. Nothing was changed\n", "")
	c.want(t, "add /far/x/y", 2, "dmc-agent: /far/x/y cannot be used: it is in the network, and jobs need a drive of this computer. "+there, "")
	c.want(t, "add /far", 2, "dmc-agent: /far cannot be used: it is in the network, and jobs need a drive of this computer. "+there, "")
	c.want(t, "add /ram", 2, "dmc-agent: /ram cannot be used: it is a part of the memory, and empty after a restart. Nothing was changed\n", "")
	c.want(t, "add /only", 2, "dmc-agent: /only is not a disk of its own: it is on /. Nothing was changed\n", "")
	c.want(t, "add /closed", 2, "dmc-agent: anna cannot write in /closed. It is not a disk of its own: it is on /. Nothing was changed\n", "")
	c.want(t, "add /data /srv/data", 2, `dmc-agent: /srv/data cannot be added: "data" is the name of another drive already. Nothing was changed. Give it a name of its own:`+"\n  dmc-agent drive add /srv/data --name <name>\n", "")
	if c.made != nil {
		t.Errorf("made %q", c.made)
	}
	c.want(t, "add /srv/data/work --name fast", 0, "Jobs use /srv/data/work (SSD) from now on, and no longer /users. To keep both: dmc-agent drive add /users\n"+caches, "fast /srv/data/work")
	c.want(t, "add /users/anna/usb", 0, "Jobs use /srv/data/work (SSD), then /users/anna/usb from now on.\n"+caches, "fast /srv/data/work; usb /users/anna/usb/dmc-jobs")
	if out, code := c.types("add", "/mnt/my disk"); code != 2 || !strings.Contains(out, `"my disk" is no name for a drive`) || !strings.HasSuffix(out, "\n  dmc-agent drive add '/mnt/my disk' --name <name>\n") {
		t.Errorf("code %d, %s", code, out)
	}
	if out, code := c.types("add", "/mnt/my disk", "--name", "my", "--kind", "hdd"); code != 0 {
		t.Errorf("code %d, %s", code, out)
	}
	own, err := conf.LoadOwnAgent(c.files.Config)
	if err != nil || len(own.Drives) != 3 || own.Drives[0].MountedAt != "/srv/data" || own.Drives[1].MountedAt != "/users/anna/usb" || own.Drives[2].MountedAt != "/mnt/my disk" || own.Drives[2].Kind != "hdd" {
		t.Errorf("%+v, %v", own, err)
	}
	c.others["/data"], c.others["/more"] = "root", "root"
	c.mounts = append(c.mounts, read.Place{At: "/more", ID: "more"})
	c.want(t, "add /data /more", 2, "dmc-agent: anna cannot make a folder in /data and in /more. Nothing was changed. Type this, then the same command again:\n  sudo install -d -o anna -m 700 /data/dmc-jobs\n  sudo install -d -o anna -m 700 /more/dmc-jobs\n",
		"fast /srv/data/work; usb /users/anna/usb/dmc-jobs; my /mnt/my disk/dmc-jobs hdd")
}

func TestTheHomeFolderOfRoot(t *testing.T) {
	for home, want := range map[string]string{"/root": "/root", "/users/anna": "/users", "/srv/people/anna": "/srv/people"} {
		c := newComputer(t, home, "", 1, read.Place{At: "/", ID: "sys", Size: 1})
		if h, err := c.system.homeDrive(); err != nil || h.label != want {
			t.Errorf("%s: %q, %v", home, h.label, err)
		}
	}
}

// A link does not hide where a folder is, and agent.toml has no links in it.
func TestALinkToADrive(t *testing.T) {
	dir := resolved(t.TempDir())
	for _, name := range []string{"home", "disk", "other"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(filepath.Join(dir, "disk"), link); err != nil {
		t.Fatal(err)
	}
	c := newComputer(t, filepath.Join(dir, "home"), "", 9, read.Place{At: "/", ID: "sys"}, read.Place{At: filepath.Join(dir, "disk"), ID: "disk"})
	real := c.system.placeOf
	c.system.placeOf = func(folder string) (read.Place, error) { return real(resolved(folder)) }
	if f, err := c.system.find(link); err != nil || f.folder != filepath.Join(dir, "disk", "dmc-jobs") {
		t.Errorf("%+v, %v", f, err)
	}
	// The home folder is a link too: a folder above its name means it, and agent.toml has its name.
	users := filepath.Join(dir, "users")
	if err := errors.Join(os.Mkdir(users, 0o700), os.Symlink(filepath.Join(dir, "disk", "anna"), filepath.Join(users, "anna")), os.MkdirAll(filepath.Join(dir, "disk", "anna", "work"), 0o700)); err != nil {
		t.Fatal(err)
	}
	c.system.home = filepath.Join(users, "anna")
	c.folders = append(c.folders, filepath.Join(dir, "disk", "anna"), filepath.Join(dir, "disk", "anna", "work"), users)
	for word, want := range map[string]string{users: "dmc-jobs", filepath.Join(dir, "disk", "anna", "work"): "work"} {
		if f, err := c.system.find(word); err != nil || f.folder != filepath.Join(users, "anna", want) {
			t.Errorf("%s: %+v, %v", word, f, err)
		}
	}
	if err := os.Symlink(filepath.Join(dir, "other"), filepath.Join(dir, "disk", "dmc-jobs")); err != nil {
		t.Fatal(err)
	}
	if err := checkFolder(filepath.Join(dir, "disk", "dmc-jobs")); err == nil || !strings.Contains(err.Error(), "is a link") {
		t.Errorf("a link in the place of the folder: %v", err)
	}
}

func TestAFolderThatRootHasToMake(t *testing.T) {
	if isRoot() {
		t.Skip("root may do everything")
	}
	var r *refusal
	if err := checkFolder("/usr/it's here"); !errors.As(err, &r) || len(r.commands) != 1 || r.commands[0] != "sudo install -d -o "+quoteWord(userName())+` -m 700 '/usr/it'\''s here'` {
		t.Errorf("%v, %+v", err, r)
	}
	if err := checkFolder("/proc/x"); err == nil || errors.As(err, &r) && len(r.commands) == 0 {
		t.Errorf("%v", err)
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	r = nil
	if err := checkFolder(filepath.Join(dir, "x")); err == nil || errors.As(err, &r) {
		t.Errorf("a closed folder above it: %v", err)
	}
	if err := checkFolder(dir); err == nil || errors.As(err, &r) || !strings.Contains(err.Error(), "cannot write in") {
		t.Errorf("a folder that cannot be written: %v", err)
	}
}

// Root follows a link that somebody else has put in the place of the folder, so the command is only for a parent that nobody else can change.
func TestTheParentOfAFolderThatRootMakes(t *testing.T) {
	type dir struct {
		owner string
		id    int
		mode  fs.FileMode
	}
	root, open, sticky, bob, me := dir{"root", 0, 0o755}, dir{"root", 0, 0o775}, dir{"root", 0, 0o777 | fs.ModeSticky}, dir{"bob", 4001, 0o755}, dir{"anna", os.Geteuid(), 0o500}
	for _, x := range []struct {
		what         string
		above, there dir
		want         string
	}{
		{"root", root, root, ""},
		{"somebody else", root, bob, "/above/there belongs to bob"},
		{"this user", root, me, "/above/there belongs to anna"},
		{"a group can write", root, open, "others than root can write in /above/there"},
		{"everybody can write", root, sticky, "others than root can write in /above/there"},
		{"somebody else, above", bob, root, "/above belongs to bob"},
		{"a group can write above", open, root, "others than root can write in /above"},
		{"a sticky one above", sticky, root, ""},
		{"this user, above", me, root, ""},
	} {
		if isRoot() && (x.there == me || x.above == me) {
			continue
		}
		got := notOnlyRoots("/above/there", func(at string) (string, int, fs.FileMode, error) {
			d := map[string]dir{"/": root, "/above": x.above, "/above/there": x.there}[at]
			return d.owner, d.id, d.mode, nil
		})
		if got != x.want {
			t.Errorf("%s: %q, want %q", x.what, got, x.want)
		}
	}
	if isRoot() {
		t.Skip("root may do everything")
	}
	closed := t.TempDir()
	if err := os.Chmod(closed, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(closed, 0o700)
	var r *refusal
	if err := checkFolder(filepath.Join(closed, "x")); err == nil || errors.As(err, &r) || !strings.Contains(err.Error(), closed+" belongs to ") {
		t.Errorf("a folder of this user: %v", err)
	}
}

// agent.toml names the folders already, so they stay, and the person hears what is not sure.
func TestAFileThatMayNotLast(t *testing.T) {
	if isRoot() {
		t.Skip("root may open everything")
	}
	c, a, _ := two(t)
	if out, code := c.types("remove", "a"); code != 0 {
		t.Fatal(out)
	}
	dir := filepath.Dir(c.files.Config)
	if err := os.Chmod(dir, 0o300); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	for _, line := range [][]string{{"add", a}, {"remove", "a"}} {
		out, code := c.types(line...)
		if code != 0 || !strings.Contains(out, "agent.toml is written, but a power cut could bring the one before back") || strings.Contains(out, "Nothing was changed") || strings.Contains(c.list(t), "; a ") != (line[0] == "add") {
			t.Errorf("%q: code %d, %s\nthe list: %s", line, code, out, c.list(t))
		}
	}
}

func openToAll(t *testing.T, folder string) {
	t.Helper()
	if err := os.Chmod(folder, 0o755); err != nil {
		t.Fatal(err)
	}
}
