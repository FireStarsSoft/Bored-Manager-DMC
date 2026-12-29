package agentcli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/read"
)

const agentHere = `C:\people\anna\AppData\Local\dmc-agent\dmc-agent.exe`

func win2(t *testing.T) *computer {
	return newComputer(t, `C:\people\anna`, agentHere, 3, read.Place{At: `C:\`, ID: "c", Kind: "nvme", Size: gib(475), Free: gib(96)}, read.Place{At: `D:\`, ID: "d", Kind: "nvme", Size: gib(930), Free: gib(590)},
		read.Place{At: `E:\`, ID: "e", Kind: "hdd", Size: gib(1863), Free: gib(1629)}, read.Place{At: `U:\`, ID: "u", Size: gib(28), Free: gib(9)}, read.Place{At: `Z:\`, Far: true}, read.Place{At: `\\server\share`, Far: true}, read.Place{At: `C:\mnt\d`, ID: "x", Size: 1})
}

func TestDrivesOnWindows(t *testing.T) {
	c := win2(t)
	const caches = "Caches of build tools still go to C:, which dmc then does not watch.\n"
	c.want(t, "", 0, "In use, best first: c, NVMe, 96 of 475 GiB free\nAlso here: D:, NVMe, 590 of 930 GiB free; E:, HDD, 1629 of 1863 GiB free. To use all: "+agentHere+" drive add C: D: E:\n", "")
	if got := strings.Join(c.system.sentence(&conf.OwnAgent{}), "\n"); got != "Jobs use C: now (NVMe, 96 of 475 GiB free). To use other drives instead, best first:\n  "+agentHere+" drive add D: E:" {
		t.Error(got)
	}
	const there = "Nothing was changed. The drives here: C:, D:, E:\n"
	c.want(t, "add D: F:", 2, "dmc-agent: there is no F: here. "+there, "")
	c.want(t, `add F:\work`, 2, "dmc-agent: there is no F: here. "+there, "")
	c.want(t, "add D: Z:", 2, "dmc-agent: Z: cannot be used: it is in the network, and jobs need a drive of this computer. "+there, "")
	c.want(t, `add \\server\share\x`, 2, `dmc-agent: \\server\share\x cannot be used: it is in the network, and jobs need a drive of this computer. `+there, "")
	for _, word := range []string{`//?/UNC/server/share`, `\\?\UNC\server\share`, `\??\UNC\server\share`, `//./D:/`} {
		if out, code := c.types("add", word); code != 2 || !strings.Contains(out, " is no drive. Write D:") {
			t.Errorf("%s: code %d, %s", word, code, out)
		}
	}
	c.want(t, `add D:\a\b`, 2, `dmc-agent: there is no folder D:\a, and only the last folder of a path is made. Nothing was changed`+"\n", "")
	if c.made != nil {
		t.Errorf("made %q", c.made)
	}

	c.want(t, "add d:", 0, "Jobs use D: (NVMe) from now on, and no longer C:. To keep both: "+agentHere+" drive add C:\n"+caches, `d D:\dmc-jobs`)
	c.want(t, "remove D:", 0, `d is out of the list. The files of jobs stay in D:\dmc-jobs.`+"\nThe list is empty, so jobs use C: (NVMe) from now on, the drive with the home folder.\n", "")
	c.want(t, `add D:\ E:`, 0, "Jobs use D: (NVMe), then E: (HDD) from now on, and no longer C:. To keep C: too: "+agentHere+" drive add C:\n"+caches, `d D:\dmc-jobs; e E:\dmc-jobs`)
	c.want(t, "add D:", 0, "D: is in the list already, as d.\nNothing was changed.\n", `d D:\dmc-jobs; e E:\dmc-jobs`)
	c.want(t, `add D:\work`, 2, `dmc-agent: D:\work is on a drive that is in the list already, as d with the folder D:\dmc-jobs, and jobs have one folder on each drive. Nothing was changed. To use the new one instead:`+
		"\n  "+agentHere+" drive remove d\n  "+agentHere+` drive add D:\work`+"\n", `d D:\dmc-jobs; e E:\dmc-jobs`)
	c.want(t, "", 0, "In use, best first: d, NVMe, 590 of 930 GiB free; e, HDD, 1629 of 1863 GiB free\nAlso here: C:, NVMe, 96 of 475 GiB free. To use it too: "+agentHere+" drive add C:\n", `d D:\dmc-jobs; e E:\dmc-jobs`)
	c.want(t, "remove d", 0, `d is out of the list. The files of jobs stay in D:\dmc-jobs.`+"\nJobs use E: (HDD) from now on.\n"+caches, `e E:\dmc-jobs`)
	c.want(t, `add C:\people D:\work\`, 0, "Jobs use E: (HDD), then C: (NVMe), then D:\\work (NVMe) from now on.\n", `e E:\dmc-jobs; c C:\people\anna\dmc-jobs; d D:\work`)
	c.want(t, `add C:\mnt\d`, 2, `dmc-agent: C:\mnt\d cannot be added: "d" is the name of another drive already. Nothing was changed. Give it a name of its own:`+"\n  "+agentHere+` drive add C:\mnt\d --name <name>`+"\n",
		`e E:\dmc-jobs; c C:\people\anna\dmc-jobs; d D:\work`)
	c.want(t, `add --name x C:\mnt\d --kind ssd`, 0, "Jobs use E: (HDD), then C: (NVMe), then D:\\work (NVMe), then C:\\mnt\\d (SSD) from now on.\n", `e E:\dmc-jobs; c C:\people\anna\dmc-jobs; d D:\work; x C:\mnt\d\dmc-jobs ssd`)
	c.want(t, "add U:", 0, "Jobs use E: (HDD), then C: (NVMe), then D:\\work (NVMe), then C:\\mnt\\d (SSD), then U: from now on.\n", // it is not listed, and can be named
		`e E:\dmc-jobs; c C:\people\anna\dmc-jobs; d D:\work; x C:\mnt\d\dmc-jobs ssd; u U:\dmc-jobs`)
	own, err := conf.LoadOwnAgent(c.files.Config)
	if err != nil || own.Drives[2].MountedAt != "" || own.Drives[3].MountedAt != `C:\mnt\d` {
		t.Errorf("where they were mounted: %+v, %v", own, err)
	}
	c.mounts = c.mounts[:3]
	c.want(t, "", 0, "In use, best first: e, HDD, 1629 of 1863 GiB free; c, NVMe, 96 of 475 GiB free; d, NVMe, 590 of 930 GiB free; x, not there; u, not there\nx is not there: nothing is there.\nu is not there: nothing is there.\n",
		`e E:\dmc-jobs; c C:\people\anna\dmc-jobs; d D:\work; x C:\mnt\d\dmc-jobs ssd; u U:\dmc-jobs`)
}

// Such a line is for cmd too, and is read by two PowerShells when it is typed in one.
func TestCommandsForAPathWithASpace(t *testing.T) {
	s := driveSystem{program: `C:\people\Anna O'Neil\dmc-agent.exe`}
	want := `powershell -NoProfile -Command "& 'C:\people\Anna O''Neil\dmc-agent.exe'" drive add "'D:\my work'" E:`
	if got := s.command("add", `D:\my work`, "E:"); got != want {
		t.Errorf("%s, want %s", got, want)
	}
}

// PowerShell ends a text in single quotes also at the quotes of print.
func TestQuotesForPowerShell(t *testing.T) {
	for word, want := range map[string]string{"D:\\Anna\u2019s disk; x": "'D:\\Anna\u2019\u2019s disk; x'", "\u2018 '\u201a\u201b x": "'\u2018\u2018 ''\u201a\u201a\u201b\u201b x'"} {
		if got := quoteWord(word); got != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
}

func TestAFileSystemWithoutRights(t *testing.T) {
	dir := t.TempDir()
	if _, can, err := fileSystem(dir); err != nil || can&windows.FILE_PERSISTENT_ACLS == 0 {
		t.Skipf("temporary folders have no rights here: %x, %v", can, err)
	}
	real := fileSystem
	defer func() { fileSystem = real }()
	fileSystem = func(string) (string, uint32, error) { return "exFAT", windows.FILE_CASE_PRESERVED_NAMES, nil }
	for _, folder := range []string{dir, filepath.Join(dir, "new")} {
		if err := checkFolder(folder); err == nil || !strings.Contains(err.Error(), "has the file system exFAT") || !strings.Contains(err.Error(), "NTFS can") {
			t.Errorf("%s: %v", folder, err)
		}
	}
	if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
		t.Errorf("%v is left, %v", left, err)
	}
	fileSystem = func(string) (string, uint32, error) { return "", 0, windows.ERROR_INVALID_FUNCTION }
	if err := checkFolder(filepath.Join(dir, "new")); err != nil {
		t.Errorf("one that does not say what it can do: %v", err)
	}
}

// openToAll lets everybody read a folder, as Windows does on most drives.
func openToAll(t *testing.T, folder string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString("D:(A;OICI;FA;;;OW)(A;OICI;FR;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	list, _, err := sd.DACL()
	if err == nil {
		err = windows.SetNamedSecurityInfo(folder, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, list, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestAJunctionIsALink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "link")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, t.TempDir()).CombinedOutput(); err != nil {
		t.Skipf("%v: %s", err, out)
	}
	if err := checkFolder(link); err == nil || !strings.Contains(err.Error(), "is a link") {
		t.Error(err)
	}
}
