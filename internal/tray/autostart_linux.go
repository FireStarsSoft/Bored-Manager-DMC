package tray

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// autostartFile starts the icon when this user signs in to a desktop. "" when nobody knows where it would be.
func autostartFile() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return AutostartFile(dir)
}

// AutostartFile is that file below the folder in which a user has his settings.
func AutostartFile(settings string) string {
	return filepath.Join(settings, "autostart", "dmc-agent-tray.desktop")
}

// Autostart makes that file below settings for the program at self, when there is none. One that is there stays: somebody may have turned it off.
func Autostart(settings, self string) error { return newAutostart(AutostartFile(settings), self) }

func newAutostart(path, self string) error {
	if path == "" || self == "" {
		return errors.New("cannot tell where the file for the sign-in is")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = f.WriteString("[Desktop Entry]\nType=Application\nName=Dev Machines\nComment=Shows what the dmc agent of this computer does\nExec=" +
		execWord(self) + " tray\nTerminal=false\n")
	return errors.Join(err, f.Close())
}

// execWord writes a path as such a file wants it: in quotes with a backslash before some characters, all backslashes twice, and % twice.
func execWord(path string) string {
	path = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", `$`, `\$`).Replace(path)
	return `"` + strings.NewReplacer(`\`, `\\`, `%`, `%%`).Replace(path) + `"`
}

// Starts tells whether such a file starts the program at self.
func Starts(path, self string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	program := ""
	entries(string(b), func(_, key, value string) {
		if key == "Exec" {
			program = firstWord(value)
		}
	})
	if program == self {
		return true
	}
	i, err := os.Stat(program)
	j, also := os.Stat(self)
	return err == nil && also == nil && os.SameFile(i, j)
}

// firstWord reads what execWord writes, and also a path without quotes.
func firstWord(text string) string {
	text = strings.NewReplacer(`\\`, `\`, "%%", "%").Replace(text)
	if !strings.HasPrefix(text, `"`) {
		word, _, _ := strings.Cut(text, " ")
		return word
	}
	var word strings.Builder
	for i := 1; i < len(text) && text[i] != '"'; i++ {
		if text[i] == '\\' && i+1 < len(text) {
			i++
		}
		word.WriteByte(text[i])
	}
	return word.String()
}

// autostarts tells whether the file is there and turned on.
func autostarts(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	on := true
	entries(string(b), func(line, key, value string) {
		if turnsOff(key, value) {
			on = false
		}
	})
	return on
}

func turnsOff(key, value string) bool {
	return key == "Hidden" && value == "true" || key == "X-GNOME-Autostart-enabled" && value == "false"
}

// entries gives each line of the file; key is empty for one that is not in the part that counts.
func entries(text string, each func(line, key, value string)) {
	in := false
	for line := range strings.Lines(text) {
		word := strings.TrimSpace(line)
		if strings.HasPrefix(word, "[") {
			in = word == "[Desktop Entry]"
		}
		key, value, ok := strings.Cut(word, "=")
		if !in || !ok || strings.HasPrefix(word, "#") {
			key, value = "", ""
		}
		each(line, strings.TrimSpace(key), strings.TrimSpace(value))
	}
}

// setAutostart turns the icon at sign-in on or off. All other lines of the file stay.
func setAutostart(path string, self []string, on bool) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		if !on {
			return nil
		}
		if len(self) == 0 {
			return errors.New("cannot tell where this program is")
		}
		return newAutostart(path, self[0])
	}
	if err != nil {
		return err
	}
	var out strings.Builder
	entries(string(b), func(line, key, value string) {
		if key == "Hidden" || on && turnsOff(key, value) {
			return
		}
		out.WriteString(strings.TrimRight(line, "\n") + "\n")
		if strings.TrimSpace(line) == "[Desktop Entry]" && !on {
			out.WriteString("Hidden=true\n")
		}
	})
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real // that of somebody who keeps such files elsewhere
	}
	half := path + ".tmp"
	if err := os.WriteFile(half, []byte(out.String()), 0o644); err != nil {
		return err
	}
	return os.Rename(half, path)
}
