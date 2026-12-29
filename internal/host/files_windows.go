package host

import (
	"os"
	"path/filepath"
	"strings"
)

// UserFiles returns where the files of this user are: all in one folder.
func UserFiles() (Files, error) {
	dir, err := os.UserCacheDir() // %LocalAppData%
	if err != nil {
		return Files{}, err
	}
	dir = filepath.Join(dir, "dmc-agent")
	return Files{Config: filepath.Join(dir, "agent.toml"), Key: filepath.Join(dir, "key"), Status: filepath.Join(dir, "status.json"), Pause: filepath.Join(dir, "pause.json"), Update: filepath.Join(dir, "update.json")}, nil
}

// inDomain tells whether an account with this name before it is one of a domain, and not of this computer. Windows writes the short name of
// the computer there, as in this variable.
func inDomain(name string) bool { return !strings.EqualFold(os.Getenv("COMPUTERNAME"), name) }
