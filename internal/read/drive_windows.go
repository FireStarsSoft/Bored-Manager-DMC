package read

import (
	"encoding/binary"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

// lookAt finds where a folder is, and how much room there is.
func lookAt(d Drive) (spot, error) {
	i, err := os.Stat(d.Folder)
	switch {
	case err != nil:
		return spot{}, noFolder(d.Folder, err)
	case !i.IsDir():
		return spot{}, fmt.Errorf("%s is no folder. Choose one", d.Folder)
	}
	p, err := windows.UTF16PtrFromString(d.Folder)
	if err != nil {
		return spot{}, err
	}
	at := make([]uint16, windows.MAX_LONG_PATH)
	if err := windows.GetVolumePathName(p, &at[0], uint32(len(at))); err != nil { // of a drive in a folder it is that folder
		return spot{}, fmt.Errorf("cannot tell the drive of %s: %w", d.Folder, err)
	}
	var forMe, size uint64
	if err := windows.GetDiskFreeSpaceEx(p, &forMe, &size, nil); err != nil {
		return spot{}, fmt.Errorf("cannot see how much is free at %s: %w", d.Folder, err)
	}
	s := spot{at: windows.UTF16ToString(at), size: int64(size), free: int64(forMe)}
	s.device, _ = volume(s.at) // a drive in the network has none
	return s, nil
}

// volume returns the name of what is at a mount point. Another device there has another one.
func volume(at string) (string, error) {
	p, err := windows.UTF16PtrFromString(at)
	if err != nil {
		return "", err
	}
	name := make([]uint16, 50) // \\?\Volume{ and 36 characters }\
	if err := windows.GetVolumeNameForVolumeMountPoint(p, &name[0], uint32(len(name))); err != nil {
		return "", err
	}
	return windows.UTF16ToString(name), nil
}

// The question of IOCTL_STORAGE_QUERY_PROPERTY. A normal user may ask it, and it reads nothing from the disk.
const (
	queryProperty = 0x2d1400
	aboutDevice   = 0 // StorageDeviceProperty
	aboutSeeks    = 7 // StorageDeviceSeekPenaltyProperty
)

// kindOf asks Windows for the kind of the device.
func kindOf(at spot) string {
	ask, done := questions(at)
	defer done()
	return kindFrom(ask)
}

// questions opens the device. ask returns nothing when there is no answer.
func questions(at spot) (ask func(about uint32) []byte, done func()) {
	nothing := func(uint32) []byte { return nil }
	p, err := windows.UTF16PtrFromString(strings.TrimSuffix(at.device, `\`)) // with it, it would be the folder there
	if err != nil || at.device == "" {
		return nothing, func() {}
	}
	// Without any right to read or to write: more would need an administrator.
	h, err := windows.CreateFile(p, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nothing, func() {}
	}
	return func(about uint32) []byte {
		in, out, n := make([]byte, 12), make([]byte, 1024), uint32(0) // STORAGE_PROPERTY_QUERY
		binary.LittleEndian.PutUint32(in, about)
		if windows.DeviceIoControl(h, queryProperty, &in[0], uint32(len(in)), &out[0], uint32(len(out)), &n, nil) != nil {
			return nil
		}
		return out[:n]
	}, func() { windows.CloseHandle(h) }
}

func kindFrom(ask func(about uint32) []byte) string {
	bus, product, ok := device(ask(aboutDevice))
	seeks := ask(aboutSeeks) // DEVICE_SEEK_PENALTY_DESCRIPTOR: version, size, and whether it takes time
	if !ok || len(seeks) < 9 {
		return ""
	}
	return windowsKind(bus, product, seeks[8] != 0, true)
}

// device reads how a device is connected and what it is called from a STORAGE_DEVICE_DESCRIPTOR.
func device(b []byte) (bus uint32, product string, ok bool) {
	if len(b) < 32 {
		return 0, "", false
	}
	for _, field := range []int{12, 16} { // the vendor and the product: where each text begins, 0 when there is none
		if at := binary.LittleEndian.Uint32(b[field:]); at > 0 && at < uint32(len(b)) {
			text, _, _ := strings.Cut(string(b[at:]), "\x00")
			product += strings.TrimSpace(text) + " "
		}
	}
	return binary.LittleEndian.Uint32(b[28:]), strings.TrimSpace(product), true
}
