package conf

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A link to nothing: as the folder or as a file it may stand for machines that are gone from sight. The one with a dot is the lock that
// Emacs keeps beside a file with changes that are not saved.
func TestLinksToNothing(t *testing.T) {
	for name, refused := range map[string]bool{"machines.d": true, "machines.d/win-2.toml": true, "machines.d/.#win-2.toml": false} {
		path := write(t, small)
		link := filepath.Join(filepath.Dir(path), name)
		if name != "machines.d" {
			beside(t, path, nil)
		}
		if err := os.Symlink("nothing", link); err != nil {
			t.Fatal(err)
		}
		_, err := LoadMachines(path)
		if refused && (err == nil || !strings.Contains(err.Error(), link)) || !refused && err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
