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

// WrongDriveWord says what is wrong with the word by which a job asks for a drive, or nothing. It is the name of one, or a kind.
func WrongDriveWord(word string) string {
	if driveName.MatchString(word) {
		return ""
	}
	return fmt.Sprintf("%q is no drive. Write its name as dmc machines shows it, such as d or data, or a kind: nvme, ssd or hdd", word)
}

// IsDriveKind tells a kind from a name.
func IsDriveKind(word string) bool { return slices.Contains(driveKinds, word) }

// MeansDrive gives what tells whether a job means a drive with this name and kind by its word. names are those of all drives of the
// computer: the name of one goes before a kind. An NVMe drive is an SSD too. Without a word it is every drive.
func MeansDrive(word string, names []string) func(name, kind string) bool {
	switch {
	case word == "":
		return func(string, string) bool { return true }
	case slices.Contains(names, word):
		return func(name, _ string) bool { return name == word }
	}
	return func(_, kind string) bool {
		return kind == word || kind == "nvme" && word == "ssd"
	}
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
