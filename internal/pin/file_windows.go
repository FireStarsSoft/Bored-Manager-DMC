package pin

import (
	"fmt"
	"io/fs"
	"os"
	"strings"
	"syscall"
	"unsafe"
)

// The standard library has no functions for the rights of a file. Those of the system read and write them as a text (SDDL), so
// nothing here has to know how they lie in memory.
var (
	advapi32 = syscall.NewLazyDLL("advapi32.dll")
	fromText = advapi32.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	toText   = advapi32.NewProc("ConvertSecurityDescriptorToStringSecurityDescriptorW")
	getInfo  = advapi32.NewProc("GetSecurityInfo")
)

const (
	sddlRevision = 1
	fileObject   = 1     // SE_FILE_OBJECT
	ownerAndDACL = 1 | 4 // OWNER_SECURITY_INFORMATION, DACL_SECURITY_INFORMATION
)

// account returns the SID of the account that this process runs as.
func account() (string, error) {
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return "", err
	}
	defer token.Close()
	u, err := token.GetTokenUser()
	if err != nil {
		return "", err
	}
	return u.User.Sid.String()
}

// createPrivate makes a file that only this account can open. It has these rights from its first moment, and takes none from its
// folder.
func createPrivate(path string) (*os.File, error) {
	own, err := account()
	if err != nil {
		return nil, err
	}
	text, err := syscall.UTF16PtrFromString("O:" + own + "D:P(A;;FA;;;" + own + ")")
	if err != nil {
		return nil, err
	}
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	var rights uintptr
	if ok, _, err := fromText.Call(uintptr(unsafe.Pointer(text)), sddlRevision, uintptr(unsafe.Pointer(&rights)), 0); ok == 0 {
		return nil, fmt.Errorf("the rights of a new file: %w", err)
	}
	defer syscall.LocalFree(syscall.Handle(rights))
	attributes := syscall.SecurityAttributes{SecurityDescriptor: rights}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	h, err := syscall.CreateFile(name, syscall.GENERIC_WRITE, 0, &attributes, syscall.CREATE_NEW, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "create", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

// rename gives a file its name, unless there is one with that name. os.Rename would replace that one.
func rename(from, to string) error {
	f, err := syscall.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	t, err := syscall.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	if err := syscall.MoveFile(f, t); err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}

// private refuses a key that others can open. It does not close the file by itself: who had read the key would still have it.
func private(path string, f *os.File, _ fs.FileInfo) error {
	own, err := account()
	if err != nil {
		return err
	}
	text, err := rights(f)
	if err != nil {
		return fmt.Errorf("cannot tell who can open the key %s: %w", path, err)
	}
	if who := outsider(text, own); who != "" {
		return fmt.Errorf("others can open the key %s: %s. Leave only your account, SYSTEM and Administrators in its security settings", path, who)
	}
	return nil
}

// rights returns the owner of an open file and who may do what with it.
func rights(f *os.File) (string, error) {
	var all uintptr
	if code, _, _ := getInfo.Call(f.Fd(), fileObject, ownerAndDACL, 0, 0, 0, 0, uintptr(unsafe.Pointer(&all))); code != 0 {
		return "", syscall.Errno(code)
	}
	defer syscall.LocalFree(syscall.Handle(all))
	var text *uint16
	var n uint32
	if ok, _, err := toText.Call(all, sddlRevision, ownerAndDACL, uintptr(unsafe.Pointer(&text)), uintptr(unsafe.Pointer(&n))); ok == 0 {
		return "", err
	}
	defer syscall.LocalFree(syscall.Handle(unsafe.Pointer(text)))
	return syscall.UTF16ToString(unsafe.Slice(text, n)), nil
}

// outsider returns somebody who has a right to the file, or owns it and so can take one, and is neither this account nor SYSTEM or the
// administrators: those can read every file anyway. It is empty when there is nobody.
func outsider(text, own string) string {
	owner, list, ok := strings.Cut(strings.TrimPrefix(text, "O:"), "D:")
	if !ok || strings.Contains(list, "NO_ACCESS_CONTROL") {
		return "everybody"
	}
	trusted := func(sid string) bool { return sid == own || sid == "S-1-5-18" || sid == "S-1-5-32-544" }
	if owner = numbers(owner); !trusted(owner) {
		return owner
	}
	for _, entry := range strings.Split(list, "(")[1:] {
		// type;flags;rights;object;object;account, and sometimes a condition with parentheses of its own
		p := strings.SplitN(entry, ";", 7)
		if len(p) < 6 || strings.HasSuffix(p[0], "D") { // a part of a condition; a right that is denied
			continue
		}
		if who := numbers(strings.TrimRight(p[5], ")")); !trusted(who) {
			return who
		}
	}
	return ""
}

// numbers writes a SID in numbers: the text has two letters for those that every computer knows.
func numbers(sid string) string {
	s, err := syscall.StringToSid(sid)
	if err != nil {
		return "an unknown account"
	}
	n, err := s.String()
	if err != nil {
		return "an unknown account"
	}
	return n
}
