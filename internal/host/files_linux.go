package host

import (
	"os"
	"path/filepath"
	"strconv"
)

// UserFiles returns where the files of this user are. The status goes with the session: after a restart of the computer there is none.
func UserFiles() (Files, error) {
	config, err := os.UserConfigDir()
	if err != nil {
		return Files{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Files{}, err
	}
	run := os.Getenv("XDG_RUNTIME_DIR")
	if !filepath.IsAbs(run) { // a command that ssh starts does not always have it
		run = filepath.Join("/run/user", strconv.Itoa(os.Getuid()))
	}
	return Files{
		Config: filepath.Join(config, "dmc-agent", "agent.toml"),
		Key:    filepath.Join(home, ".local", "share", "dmc-agent", "key"),
		Status: filepath.Join(run, "dmc-agent", "status.json"),
		Pause:  filepath.Join(config, "dmc-agent", "pause.json"),
		Update: filepath.Join(config, "dmc-agent", "update.json"),
	}, nil
}

func inDomain(string) bool { return true } // a backslash is a part of the name here
