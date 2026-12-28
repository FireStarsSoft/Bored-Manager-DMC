package agentcli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strings"
)

// checkFolder is the check of driveSystem.
func checkFolder(folder string) error {
	i, err := os.Lstat(folder)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return canMake(folder)
	case err != nil:
		return fmt.Errorf("%s cannot open %s: %w", userName(), folder, bare(err))
	case i.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0: // Go calls a junction of Windows irregular
		return fmt.Errorf("%s is a link. Name the folder that it leads to", folder)
	case !i.IsDir():
		return fmt.Errorf("%s is there already, and is no folder", folder)
	}
	if err := keepsRights(folder); err != nil {
		return err
	}
	owner, mine, err := ownerOf(folder, i)
	switch {
	case err != nil:
		return fmt.Errorf("cannot tell whose folder %s is: %w", folder, err)
	case !mine:
		return fmt.Errorf("%s belongs to %s, and not to %s", folder, owner, userName())
	}
	if err := tryToWrite(folder); err != nil {
		return err
	}
	return onlyMine(folder)
}

// makeFolder is the make of driveSystem. Only the last folder of the path is made, and only this user can open it.
func makeFolder(folder string) (made bool, err error) {
	if _, err := os.Lstat(folder); errors.Is(err, fs.ErrNotExist) {
		if err := newFolder(folder); err != nil {
			return false, fmt.Errorf("%s cannot make the folder %s: %w", userName(), folder, bare(err))
		}
		made = true
	}
	if err := checkFolder(folder); err != nil {
		if made {
			os.Remove(folder)
		}
		return false, err
	}
	return made, nil
}

// tryToWrite writes a small file and takes it away again: the rights alone do not say whether that works.
func tryToWrite(folder string) error {
	f, err := os.CreateTemp(folder, ".dmc-try-*")
	if err == nil {
		_, err = io.WriteString(f, "dmc\n")
		err = errors.Join(err, f.Close(), os.Remove(f.Name()))
	}
	if err != nil {
		return fmt.Errorf("%s cannot write in %s: %w", userName(), folder, bare(err))
	}
	return nil
}

// bare is an error without the path, which the text around it names already.
func bare(err error) error {
	if p := (*fs.PathError)(nil); errors.As(err, &p) {
		return p.Err
	}
	return err
}

func userName() string {
	u, err := user.Current()
	if err != nil {
		return "this user"
	}
	return shortName(u.Username, onWindows)
}

// shortName takes the domain or the computer from the name of an account. On Linux a backslash is a part of the name.
func shortName(name string, ofWindows bool) string {
	if !ofWindows {
		return name
	}
	return name[strings.LastIndex(name, `\`)+1:]
}

// notClosed says that others can open a folder.
func notClosed(folder, who, how string) error {
	return fmt.Errorf("others can open %s: %s. What jobs write there is only for you. %s", filepath.Clean(folder), who, how)
}
