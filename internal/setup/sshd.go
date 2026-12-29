package setup

import (
	"os"
	"path/filepath"
	"strings"
)

// sshdFolder is where the SSH server of a Linux system has its configuration.
const sshdFolder = "/etc/ssh"

// sshdValues returns what stands behind a keyword in the configuration of sshd, for everybody who comes: only the first line with it counts,
// except for Port. root stands before the paths. What cannot be read says nothing.
func sshdValues(root, keyword string) (values []string) {
	readSSHD(root, sshdFolder+"/sshd_config", keyword, 0, &values)
	return values
}

func readSSHD(root, path, keyword string, depth int, values *[]string) {
	b, err := os.ReadFile(root + path)
	if err != nil || depth > 16 {
		return
	}
	for line := range strings.Lines(string(b)) {
		line, _, _ = strings.Cut(line, "#")
		f := strings.FieldsFunc(line, func(r rune) bool { return r == '=' || r == '"' || r <= ' ' })
		if len(f) < 2 {
			continue
		}
		switch {
		case strings.EqualFold(f[0], "Match"):
			return // from here to the end of the file it is only for some
		case strings.EqualFold(f[0], "Include"):
			for _, pattern := range f[1:] {
				if !strings.HasPrefix(pattern, "/") {
					pattern = sshdFolder + "/" + pattern
				}
				all, _ := filepath.Glob(root + pattern)
				for _, one := range all {
					readSSHD(root, strings.TrimPrefix(filepath.ToSlash(one), filepath.ToSlash(root)), keyword, depth+1, values)
				}
			}
		case strings.EqualFold(f[0], keyword) && (len(*values) == 0 || strings.EqualFold(keyword, "Port")):
			*values = append(*values, f[1:]...)
		}
	}
}
