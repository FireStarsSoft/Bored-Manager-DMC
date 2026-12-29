package conf

import (
	"path/filepath"
	"slices"
)

// trial is one file of the folder machines.d as it might become.
type trial struct {
	name string // such as win-2.toml
	text []byte // nil: it is taken away
}

// TryMachines reads the whole configuration as it would be with this text in the file machines.d/<name>, and changes nothing. A text that
// is nil stands for no such file.
func TryMachines(path, name string, text []byte) (*Machines, error) {
	return loadMachines(path, &trial{name, text})
}

// names puts the file of the trial among those of the folder, or takes it out.
func (t *trial) names(there []string) []string {
	if t == nil {
		return there
	}
	there = slices.DeleteFunc(there, func(n string) bool { return n == t.name })
	if t.text != nil {
		there = append(there, t.name)
		slices.Sort(there) // as os.ReadDir gives them
	}
	return there
}

func (t *trial) open(path string) (table, error) {
	if t != nil && filepath.Base(path) == t.name {
		return parse(path, t.text)
	}
	return open(path)
}
