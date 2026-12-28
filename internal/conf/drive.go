package conf

import (
	"fmt"
	"path/filepath"
	"slices"
)

// JobsFolder is the name of the folder that jobs have on a drive.
const JobsFolder = "dmc-jobs"

// within tells whether a path is a folder or lies in it. Both are whole paths.
func within(folder, path string) bool {
	rel, err := filepath.Rel(folder, path)
	return err == nil && filepath.IsLocal(rel)
}

// AddDrive puts a drive at the end of the list. The first one takes the place of the drive with the home folder.
func (a *OwnAgent) AddDrive(d Drive) error {
	if _, why := WrongDrive(d.Name, d.Kind); why != "" {
		return fmt.Errorf("%s", why)
	}
	switch {
	case len(a.Drives) >= MostDrives:
		return fmt.Errorf("there are %d drives already, and a computer cannot offer more", len(a.Drives))
	case slices.ContainsFunc(a.Drives, func(o Drive) bool { return o.Name == d.Name }):
		return fmt.Errorf("%q is the name of another drive already", d.Name)
	}
	a.Drives = append(slices.Clone(a.Drives), d)
	return nil
}

// RemoveDrive takes a drive out of the list, and tells whether it was there. Without the last one jobs use the drive with the home folder.
func (a *OwnAgent) RemoveDrive(name string) bool {
	i := slices.IndexFunc(a.Drives, func(d Drive) bool { return d.Name == name })
	if i < 0 {
		return false
	}
	if a.Drives = slices.Delete(slices.Clone(a.Drives), i, i+1); len(a.Drives) == 0 {
		a.Drives = nil // an empty list is one of which nothing can be used
	}
	return true
}
