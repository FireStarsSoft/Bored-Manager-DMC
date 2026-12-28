package read

import (
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const mountinfo = "22 1 8:1 / / rw,relatime shared:1 - ext4 /dev/sda1 rw\n" +
	"23 22 0:5 / /dev rw - devtmpfs udev rw\n" +
	"24 22 8:2 / /boot rw - ext4 /dev/sda2 rw\n" +
	"25 24 8:3 / /boot/efi rw - vfat /dev/sda3 rw\n" +
	"26 22 8:17 / /data rw,noatime shared:7 - ext4 /dev/sdb1 rw\n" +
	"27 22 8:17 /inside /srv/inside rw - ext4 /dev/sdb1 rw\n" +
	"28 22 8:33 / /media/anna/stick rw - vfat /dev/sdc1 rw\n" +
	"29 22 8:34 / /run/media/anna/stick rw - vfat /dev/sdc2 rw\n" +
	"30 22 7:0 / /snap/core/1 ro,nodev - squashfs /dev/loop0 ro\n" +
	"31 22 8:49 / /old ro - ext4 /dev/sdd1 rw\n" +
	"32 22 8:50 / /broken rw - ext4 /dev/sdd2 ro,errors=remount-ro\n" +
	"33 22 0:50 / /far rw - nfs4 server:/export rw\n" +
	"34 22 0:51 / /share rw - cifs //server/share rw\n" +
	"35 22 0:52 / /ssh rw - fuse.sshfs anna@server:/x rw\n" +
	"36 22 0:53 / /ram rw - tmpfs tmpfs rw\n" +
	"37 22 0:54 / /hidden rw - ext4 /dev/sde1 rw\n" +
	"38 22 0:55 / /hidden rw - tmpfs tmpfs rw\n" +
	"39 22 259:1 / /my\\040disk rw - xfs /dev/nvme0n1p1 rw\n" +
	"40 22 0:46 bad\n" +
	"41 22 0:56 / /mediathek rw - btrfs /dev/mapper/store rw\n"

func TestTheDrivesThatAreOffered(t *testing.T) {
	list := mounts(mountinfo)
	if got, want := builtIn(list), []string{"/", "/data", "/my disk", "/mediathek"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	for _, m := range list {
		if far := slices.Contains([]string{"/far", "/share", "/ssh"}, m.at); m.far() != far {
			t.Errorf("%s is in the network: %v", m.at, m.far())
		}
		if ram := slices.Contains([]string{"/ram", "/hidden"}, m.at); m.memory() != ram {
			t.Errorf("%s is in the memory: %v", m.at, m.memory())
		}
	}
	id := func(at string) string {
		return list[slices.IndexFunc(list, func(m mount) bool { return m.at == at })].id()
	}
	if id("/data") != id("/srv/inside") || id("/data") == id("/") || id("/far") == id("/ssh") {
		t.Errorf("%s, %s, %s, %s", id("/data"), id("/srv/inside"), id("/far"), id("/ssh"))
	}
}

// An agent that starts when the drive is gone already has only what stands in agent.toml.
func TestADriveThatWasAwayFromTheStart(t *testing.T) {
	for _, c := range []struct {
		what, folder, mounted string
		home                  bool
		at                    string
		want                  string // empty: it is there
	}{
		{"mounted", "/data/dmc-jobs", "/data", false, "/data", ""},
		{"a folder that is a mount itself", "/data/dmc-jobs", "/data", false, "/data/dmc-jobs", ""},
		{"gone, inside another mount", "/mnt/a/b/dmc-jobs", "/mnt/a/b", false, "/mnt/a", "nothing is mounted at /mnt/a/b"},
		{"gone, inside the home folder", "/users/anna/usb/dmc-jobs", "/users/anna/usb", true, "/users", "nothing is mounted at /users/anna/usb"},
		{"gone, on the system", "/data/dmc-jobs", "/data", false, "/", "nothing is mounted at /data"},
		{"nobody has written it down", "/mnt/a/b/dmc-jobs", "", false, "/mnt/a", ""},
	} {
		err := right(Drive{Name: "x", Folder: c.folder, MountedAt: c.mounted, Home: c.home}, "", spot{at: c.at, size: 9})
		if (err == nil) != (c.want == "") || err != nil && (!strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "take the drive x out of the list and add it again")) {
			t.Errorf("%s: %v, want %q", c.what, err, c.want)
		}
	}
}

// The real drives of this computer. Nothing is written.
func TestThePlacesOfThisMachine(t *testing.T) {
	folder := t.TempDir()
	p, err := PlaceOf(folder)
	if err != nil || p.At == "" || p.ID == "" || p.Size <= 0 || p.Far {
		t.Errorf("%+v, %v", p, err)
	}
	if _, err := PlaceOf(filepath.Join(folder, "not", "there")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("no folder: %v", err)
	}
	seen := Look([]Drive{{Name: "a", Folder: folder, Home: true}, {Name: "b", Folder: filepath.Join(folder, "b"), Home: true}})
	if len(seen) != 2 || seen[0].Gone != "" || seen[0].Size != p.Size || seen[1].Gone == "" {
		t.Errorf("%+v", seen)
	}
	ids := map[string]bool{}
	for _, p := range Places() {
		if ids[p.ID] || p.Size < p.Free || p.Size <= 0 {
			t.Errorf("%+v", p)
		}
		ids[p.ID] = true
		t.Logf("%+v", p)
	}
}

// A drive that never answers costs the others nothing, and nobody waits for it for ever.
func TestADriveThatIsSilent(t *testing.T) {
	never := make(chan struct{})
	defer close(never)
	look := func(folder string) (Place, error) {
		switch folder {
		case "silent":
			<-never
		case "far":
			return Place{At: folder, Far: true}, nil
		case "broken":
			return Place{}, errors.New("it is broken")
		}
		return Place{At: folder, Size: 1}, nil
	}
	const wait = 200 * time.Millisecond
	began := time.Now()
	var got []string
	for _, p := range placesAt([]string{"silent", "a", "far", "broken", "b"}, look, wait) {
		got = append(got, p.At)
	}
	if !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("%q", got)
	}
	if _, err := placeSoon("silent", look, wait); err != errSilent {
		t.Errorf("the one that was named: %v", err)
	}
	if p, err := placeSoon("a", look, wait); err != nil || p.At != "a" {
		t.Errorf("%+v, %v", p, err)
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("it took %s", took)
	}
}
