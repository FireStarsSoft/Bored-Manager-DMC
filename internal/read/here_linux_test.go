package read

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func TestInWSL(t *testing.T) {
	var u unix.Utsname
	if err := unix.Uname(&u); err != nil {
		t.Fatal(err)
	}
	release := unix.ByteSliceToString(u.Release[:])
	if InWSL() != strings.Contains(strings.ToLower(release), "microsoft") {
		t.Errorf("InWSL is %v with the kernel %s", InWSL(), release)
	}
}

// Where something is mounted on every Linux.
func TestWhereAFolderIs(t *testing.T) {
	for folder, at := range map[string]string{"/": "/", "/proc/self": "/proc", "/sys/kernel": "/sys"} {
		if s, err := theSys.lookAt(Drive{Folder: folder}); err != nil || s.at != at || s.device == "" {
			t.Errorf("%s: %+v, %v", folder, s, err)
		}
	}
	if s, err := theSys.lookAt(Drive{Folder: "/proc/version"}); err == nil {
		t.Errorf("a file: %+v", s)
	}
}

// What the kernel and /etc/fstab say reaches the drive that a reader reports. Whatever this computer has, the test says it in their place.
func TestAReaderAsksTheSystem(t *testing.T) {
	folder := t.TempDir()
	fstab, f := "", theSys
	f.text = func(path string) string {
		if path == "/etc/fstab" {
			return fstab
		}
		return theSys.text(path)
	}
	f.real = func(path string) string {
		if strings.HasPrefix(path, "/sys/dev/block/") {
			return "/sys/devices/pci0000:00/nvme/nvme0/nvme0n1"
		}
		return ""
	}
	sees := func() (d Seen) {
		t.Helper()
		r := here(Options{Drives: func() []Drive { return []Drive{{Name: "d", Folder: folder, Home: true}} }, Saw: func(l []Seen) { d = l[0] }}, f)
		r.Read(t.Context(), false) // the first round is never whole
		return d
	}
	if d := sees(); d.Gone != "" || d.Kind != "nvme" || d.Size <= 0 {
		t.Errorf("%+v", d)
	}
	fstab = "/dev/sdz1 " + folder + " ext4 noauto 0 2\n"
	if d := sees(); !strings.Contains(d.Gone, "nothing is mounted at "+folder) {
		t.Errorf("planned, and not mounted: %+v", d)
	}
}

// A real mount that is taken away: the folder stays, on another file system. It needs a system where a user may have mounts of his own.
func TestAMountThatIsTakenAway(t *testing.T) {
	const child = "DMC_TEST_MOUNTS"
	if os.Getenv(child) == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestAMountThatIsTakenAway$", "-test.v")
		cmd.Env = append(os.Environ(), child+"=yes")
		cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: unix.CLONE_NEWUSER | unix.CLONE_NEWNS,
			UidMappings: []syscall.SysProcIDMap{{HostID: os.Getuid(), Size: 1}}, GidMappings: []syscall.SysProcIDMap{{HostID: os.Getgid(), Size: 1}}}
		out, err := cmd.CombinedOutput()
		if errors.Is(err, unix.EPERM) || errors.Is(err, unix.ENOSPC) || strings.Contains(string(out), "no mounts here") {
			t.Skipf("no mounts here: %v\n%s", err, out)
		}
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}

	folder := t.TempDir()
	mount := func() {
		t.Helper()
		if err := unix.Mount("dmc-test", folder, "tmpfs", 0, "size=8m"); err != nil {
			t.Skipf("no mounts here: %v", err)
		}
	}
	mounts := &Mounts{}
	reader := func() *drives {
		return newDrives(Options{Mounts: mounts, Drives: func() []Drive { return []Drive{{Name: "d", Folder: folder, Home: true}} }}, theSys.lookAt, theSys.linuxKind)
	}
	d := reader()
	mount()
	for range 2 {
		free, seen, err := d.measure(t.Context())
		if err != nil || free != 8<<20 || seen[0].Size != 8<<20 || seen[0].Kind != "" {
			t.Fatalf("mounted: %d, %+v, %v", free, seen, err)
		}
		if err := unix.Unmount(folder, 0); err != nil { // an open folder would keep it busy
			t.Fatal(err)
		}
		for what, d := range map[string]*drives{"the same reader": d, "a new one": reader()} {
			if free, seen, err := d.measure(t.Context()); err == nil || free != 0 || !strings.Contains(seen[0].Gone, "nothing is mounted at "+folder) {
				t.Errorf("taken away, %s: %d, %+v, %v", what, free, seen, err)
			}
		}
		mount()
	}
	if err := unix.Unmount(folder, 0); err != nil {
		t.Fatal(err)
	}
}
