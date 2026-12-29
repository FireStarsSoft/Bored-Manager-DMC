package hold

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
)

// Used returns the drives on which there can be something of a command, by what stands beside agent.toml: also those that have left its list.
// lost are the files of it that do not say where that is: they are broken, of another version, or name no whole path.
func Used(o Options) (list []conf.Drive, lost []string) {
	seats, err := os.ReadDir(o.seats())
	if err != nil && !isGone(err) {
		lost = append(lost, o.seats())
	}
	for _, e := range seats {
		dir := filepath.Join(o.seats(), e.Name())
		files, err := os.ReadDir(dir)
		if err != nil && !isGone(err) {
			lost = append(lost, dir)
		}
		for _, f := range files {
			if !strings.HasPrefix(f.Name(), "where") || filepath.Ext(f.Name()) != ".json" { // as readSeat, which passes over what is wrong
				continue
			}
			w, err := readWhere(filepath.Join(dir, f.Name()))
			switch {
			case isGone(err), err == nil && w.Drive == nil:
			case err != nil || !filepath.IsAbs(w.Drive.Folder):
				lost = append(lost, filepath.Join(dir, f.Name()))
			case !slices.ContainsFunc(list, func(d conf.Drive) bool { return sameFolder(d.Folder, w.Drive.Folder) }):
				list = append(list, conf.Drive(*w.Drive))
			}
		}
	}
	return list, lost
}
