package read

import (
	"cmp"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

var lookHere, kindHere = lookAt, kindOf

// placesHere returns the letters that Windows calls fixed.
func placesHere() []string {
	all, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	return fixed(all, driveType)
}

func fixed(all uint32, driveType func(root string) uint32) (roots []string) {
	for i := range 26 {
		if root := string(rune('A'+i)) + `:\`; all&(1<<i) != 0 && driveType(root) == windows.DRIVE_FIXED {
			roots = append(roots, root)
		}
	}
	return roots
}

func driveType(root string) uint32 {
	p, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return windows.DRIVE_NO_ROOT_DIR
	}
	return windows.GetDriveType(p)
}

func placeOf(folder string) (Place, error) { return placeBy(folder, driveType) }

func placeBy(folder string, driveType func(root string) uint32) (Place, error) {
	letter := filepath.VolumeName(folder)
	if len(letter) == 2 && letter[1] == ':' {
		switch driveType(letter + `\`) { // that asks nobody in the network
		case windows.DRIVE_NO_ROOT_DIR:
			return Place{}, &os.PathError{Op: "open", Path: letter, Err: fs.ErrNotExist}
		case windows.DRIVE_REMOTE:
			return Place{At: letter + `\`, Far: true}, nil
		}
	} else if strings.HasPrefix(letter, `\\`) && !strings.HasPrefix(letter, `\\?\`) && !strings.HasPrefix(letter, `\\.\`) {
		return Place{At: letter, Far: true}, nil
	}
	if _, err := os.Stat(folder); err != nil {
		return Place{}, err
	}
	at, err := lookAt(Drive{Folder: folder})
	if err != nil {
		return Place{}, err
	}
	return Place{At: at.at, ID: cmp.Or(at.device, strings.ToLower(at.at)), Kind: kindOf(at), Size: at.size, Free: at.free, Memory: driveType(at.at) == windows.DRIVE_RAMDISK}, nil
}
