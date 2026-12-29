package conf

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// A mark stands beside the files of the machines for as long as one is not tested: until dmc agent add has seen that a job reaches it. The
// controller closes such a machine. What the file says is for dmc agent add; that it is there is enough here, so one that is broken
// closes the machine as well.
const markBefore, markAfter = ".", ".add"

// MarkName is the name of the mark of a machine in the folder machines.d. With the dot in front it is not read as the file of one.
func MarkName(machine string) string { return markBefore + machine + markAfter }

// Untested returns the names of all machines with a mark beside this machines.toml, in the order of their names. After an error nothing is
// known of any.
func Untested(path string) (names []string, err error) {
	dir := filepath.Join(filepath.Dir(path), folder)
	list, err := os.ReadDir(dir)
	if _, none := os.Lstat(dir); err != nil && !errors.Is(none, fs.ErrNotExist) {
		return nil, err
	}
	for _, e := range list {
		name, before := strings.CutPrefix(e.Name(), markBefore)
		name, after := strings.CutSuffix(name, markAfter)
		if before && after && name != "" {
			names = append(names, name)
		}
	}
	return names, nil
}
