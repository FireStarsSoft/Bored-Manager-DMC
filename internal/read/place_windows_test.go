package read

import (
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// Which drives are offered, and which are in the network. Nobody in the network is asked: these computers are not there.
func TestLettersAndShares(t *testing.T) {
	types := func(root string) uint32 {
		switch root {
		case `C:\`, `E:\`:
			return windows.DRIVE_FIXED
		case `U:\`:
			return windows.DRIVE_REMOVABLE
		case `Z:\`:
			return windows.DRIVE_REMOTE
		}
		return windows.DRIVE_NO_ROOT_DIR
	}
	bit := func(letter rune) uint32 { return 1 << (letter - 'A') }
	if got := fixed(bit('C')|bit('E')|bit('U')|bit('Z'), types); !slices.Equal(got, []string{`C:\`, `E:\`}) {
		t.Errorf("%q", got)
	}
	began := time.Now()
	for _, folder := range []string{`Z:\`, `Z:\work`, `\\server\share`, `\\server\share\x`} {
		if p, err := placeBy(folder, types); err != nil || !p.Far {
			t.Errorf("%s: %+v, %v", folder, p, err)
		}
	}
	if took := time.Since(began); took > time.Second {
		t.Errorf("it took %s, so somebody was asked", took)
	}
	if p, err := placeBy(t.TempDir(), driveType); err != nil || p.Far {
		t.Errorf("a folder of this computer: %+v, %v", p, err)
	}
	if p, err := placeOf(`\\server\share\x`); err != nil || !p.Far {
		t.Errorf("%+v, %v", p, err)
	}
}

// A path of Windows means the same in small and in capital letters, and agent.toml can be written by hand.
func TestWhereADriveWasMountedInOtherLetters(t *testing.T) {
	one := Drive{Name: "x", Folder: `d:\mnt\x\dmc-jobs`, MountedAt: `D:\MNT\x`}
	if err := right(one, "", spot{at: `d:\`, size: 9}); err == nil {
		t.Error("nothing is mounted there, and it is taken for the drive")
	}
	if err := right(one, "", spot{at: `d:\mnt\x\`, size: 9}); err != nil {
		t.Error(err)
	}
}
