package hold

import (
	"os"
	"path/filepath"
	"strings"
)

// mountedIn returns where something is mounted in a folder, such as the files of another computer. To remove them would remove them there.
func mountedIn(folder string) (string, error) {
	folder, err := filepath.EvalSymlinks(folder) // the system names it so
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return "", err
	}
	return mountIn(string(b), folder), nil
}

func mountIn(mountinfo, folder string) string {
	for line := range strings.Lines(mountinfo) {
		if f := strings.Fields(line); len(f) > 4 {
			if at := mountNames.Replace(f[4]); at == folder || strings.HasPrefix(at, folder+"/") {
				return at
			}
		}
	}
	return ""
}

// mountNames undoes how the system writes what would part its fields.
var mountNames = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
