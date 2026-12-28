package agentcli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

func isRoot() bool { return false }

func isTerminal(f *os.File) bool {
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(f.Fd()), &mode) == nil
}

func canMake(folder string) error { return keepsRights(filepath.Dir(folder)) } // for the rest only the attempt tells

// fileSystem gives the name of the file system of a folder, and what it can do. A test has its own.
var fileSystem = func(folder string) (name string, can uint32, err error) {
	p, err := windows.UTF16PtrFromString(folder)
	if err != nil {
		return "", 0, err
	}
	at, text := make([]uint16, windows.MAX_LONG_PATH), make([]uint16, windows.MAX_PATH+1)
	if err := windows.GetVolumePathName(p, &at[0], uint32(len(at))); err != nil {
		return "", 0, err
	}
	err = windows.GetVolumeInformation(&at[0], nil, 0, nil, nil, &can, &text[0], uint32(len(text)))
	return windows.UTF16ToString(text), can, err
}

// keepsRights says why a drive cannot have a folder that is only for this account. On such a one everybody owns everything, which would
// read as if the folder belonged to somebody else.
func keepsRights(folder string) error {
	name, can, err := fileSystem(folder)
	if err != nil || can&windows.FILE_PERSISTENT_ACLS != 0 { // when it does not say so, the owner and the rights still have to be right
		return nil
	}
	return fmt.Errorf("the drive of %s has the file system %s, which cannot close a folder to others, and what jobs write there is only for you. FAT and exFAT cannot be used, NTFS can. A drive that is formatted loses all that is on it", folder, name)
}

func myAccount() (*windows.SID, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return u.User.Sid, nil
}

// newFolder makes a folder for this account, SYSTEM and the administrators. It has these rights from its first moment, and takes none from
// the drive, where usually everybody may read and write.
func newFolder(folder string) error {
	own, err := myAccount()
	if err != nil {
		return err
	}
	rights := "O:" + own.String() + "D:P(A;OICI;FA;;;" + own.String() + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	sd, err := windows.SecurityDescriptorFromString(rights)
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(folder)
	if err != nil {
		return err
	}
	a := windows.SecurityAttributes{SecurityDescriptor: sd}
	a.Length = uint32(unsafe.Sizeof(a))
	return windows.CreateDirectory(name, &a)
}

// trusted are those who can open every file anyway.
func trusted(who, own *windows.SID) bool {
	return who.Equals(own) || who.IsWellKnown(windows.WinLocalSystemSid) || who.IsWellKnown(windows.WinBuiltinAdministratorsSid)
}

func ownerOf(folder string, _ fs.FileInfo) (name string, mine bool, err error) {
	own, err := myAccount()
	if err != nil {
		return "", false, err
	}
	sd, err := windows.GetNamedSecurityInfo(folder, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return "", false, err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return "", false, err
	}
	// What an administrator makes in a window with all rights belongs to the administrators.
	return nameOf(owner), trusted(owner, own), nil
}

func nameOf(who *windows.SID) string {
	if account, _, _, err := who.LookupAccount(""); err == nil {
		return account
	}
	return who.String()
}

func onlyMine(folder string) error {
	const how = "Leave only your account, SYSTEM and Administrators in its security settings. When it is empty, take it away: this command makes it again, and closed. A drive with FAT or exFAT has no such settings and cannot be used"
	own, err := myAccount()
	if err != nil {
		return err
	}
	sd, err := windows.GetNamedSecurityInfo(folder, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	list, _, err := sd.DACL()
	if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) || err == nil && list == nil {
		return notClosed(folder, "everybody", how)
	}
	if err != nil {
		return err
	}
	for i := range uint32(list.AceCount) {
		var one *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(list, i, &one); err != nil {
			return err
		}
		switch one.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE:
		default: // its account stands in another place
			return notClosed(folder, "it has a rule that is not known here", how)
		}
		who := (*windows.SID)(unsafe.Pointer(&one.SidStart))
		if !trusted(who, own) && !who.IsWellKnown(windows.WinCreatorOwnerSid) {
			return notClosed(folder, nameOf(who), how)
		}
	}
	return nil
}
