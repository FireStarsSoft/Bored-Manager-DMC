package agentcli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

func isRoot() bool { return os.Geteuid() == 0 }

func isTerminal(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), unix.TCGETS)
	return err == nil
}

// keepsRights is for Windows. Here the owner and the mode of a folder say the same: they are those of the mount.
func keepsRights(string) error { return nil }

// canMake tells whether this user can make a folder. When only the right to do that is missing, the refusal has the command for it.
func canMake(folder string) error {
	parent := filepath.Dir(folder)
	switch err := unix.Access(parent, unix.W_OK|unix.X_OK); {
	case err == nil:
		return nil
	case !errors.Is(err, unix.EACCES): // such as a drive that is mounted to be read only: root could do no more
		return fmt.Errorf("%s cannot make a folder in %s: %w", userName(), parent, err)
	}
	if why := notOnlyRoots(parent, ownerAndMode); why != "" {
		return fmt.Errorf("%s cannot make a folder in %s: %s", userName(), parent, why)
	}
	return &refusal{text: fmt.Sprintf("%s cannot make a folder in %s", userName(), parent),
		commands: []string{fmt.Sprintf("sudo install -d -o %s -m 700 %s", quoteWord(userName()), quoteWord(folder))}}
}

// notOnlyRoots says why somebody else than root could put a link in the place of a new folder in dir, or nothing. The command would follow
// the link as root, and give what is behind it to this user. Whoever owns a folder above dir could change dir itself.
func notOnlyRoots(dir string, look func(dir string) (owner string, id int, mode fs.FileMode, err error)) string {
	for at := dir; ; at = filepath.Dir(at) {
		owner, id, mode, err := look(at)
		switch {
		case err != nil:
			return fmt.Sprintf("cannot tell whose folder %s is: %v", at, bare(err))
		case id != 0 && (at == dir || id != os.Geteuid()):
			return fmt.Sprintf("%s belongs to %s", at, owner)
		case mode.Perm()&0o022 != 0 && (at == dir || mode&fs.ModeSticky == 0): // in a sticky folder nobody can change what belongs to another
			return fmt.Sprintf("others than root can write in %s", at)
		case at == filepath.Dir(at):
			return ""
		}
	}
}

func ownerAndMode(dir string) (owner string, id int, mode fs.FileMode, err error) {
	i, err := os.Lstat(dir)
	if err != nil {
		return "", 0, 0, err
	}
	owner, _, err = ownerOf(dir, i)
	if s, ok := i.Sys().(*syscall.Stat_t); ok {
		id = int(s.Uid)
	}
	return owner, id, i.Mode(), err
}

func newFolder(folder string) error { return os.Mkdir(folder, 0o700) }

func ownerOf(_ string, i fs.FileInfo) (name string, mine bool, err error) {
	s, ok := i.Sys().(*syscall.Stat_t)
	if !ok {
		return "", false, errors.New("the system does not say it")
	}
	id := strconv.Itoa(int(s.Uid))
	if name = "user " + id; int(s.Uid) == os.Geteuid() {
		return name, true, nil
	}
	if u, err := user.LookupId(id); err == nil {
		name = u.Username
	}
	return name, false, nil
}

func onlyMine(folder string) error {
	i, err := os.Stat(folder)
	if err != nil {
		return err
	}
	if m := i.Mode().Perm(); m&0o077 != 0 {
		return notClosed(folder, fmt.Sprintf("its mode is %04o", m), "Close it with chmod 700 "+quoteWord(folder)+", or choose another drive when that changes nothing")
	}
	return nil
}
