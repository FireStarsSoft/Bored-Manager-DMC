package agentcli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/hold"
	"github.com/FireStarsSoft/DevMachinesController/internal/read"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

const onWindows = runtime.GOOS == "windows"

// longest is how long a path may be that somebody types.
const longest = 1000

// driveSystem is what dmc-agent drive has to know of the computer. The tests have a computer of their own.
type driveSystem struct {
	home    string
	program string // the path of dmc-agent
	user    string
	root    bool
	places  func() []read.Place
	placeOf func(folder string) (read.Place, error)
	look    func([]read.Drive) []read.Seen
	real    func(path string) string // where a path leads behind all links
	// check says why a folder cannot be one for jobs, and changes nothing. A folder that is not there yet is right when this user can make
	// it. When only root can, the error is a refusal with the command for that.
	check func(folder string) error
	make  func(folder string) (made bool, err error) // makes the folder if it is not there, and tries to write in it
	held  func(folder string) ([]hold.Held, error)   // the commands at work there
}

// refusal is an error with a next step.
type refusal struct {
	text     string
	next     string
	commands []string
}

func (r *refusal) Error() string { return r.text }

// offer is a drive of this computer with the word that chooses it.
type offer struct {
	label string
	read.Place
}

func labelsOf(list []offer) (labels []string) {
	for _, o := range list {
		labels = append(labels, o.label)
	}
	return labels
}

// usedDrive is one that jobs use now.
type usedDrive struct {
	read.Seen
	label string
	place read.Place // only when it is there
}

// found is a drive that somebody has named.
type found struct {
	label  string
	folder string
	place  read.Place
	conf.Drive
}

// within tells whether a path is a folder or lies in it.
func within(folder, path string) bool {
	rel, err := filepath.Rel(folder, path)
	return err == nil && filepath.IsLocal(rel)
}

func sameFolder(a, b string) bool { rel, err := filepath.Rel(a, b); return err == nil && rel == "." }

// letter returns the letter of a path of Windows as C:, or nothing.
func letter(path string) string {
	if v := filepath.VolumeName(path); len(v) == 2 && v[1] == ':' {
		return strings.ToUpper(v)
	}
	return ""
}

// labelOf is how people write a mount point: C:, /data.
func labelOf(at string) string {
	if l := letter(at); l != "" && sameFolder(at, l+`\`) {
		return l
	}
	return filepath.Clean(at)
}

// homeDrive returns the drive with the home folder. On Linux its word is a folder above the home folder: / does not look like the place of
// jobs.
func (s driveSystem) homeDrive() (offer, error) {
	p, err := s.placeOf(s.home)
	if err != nil {
		return offer{}, err
	}
	label := labelOf(p.At)
	if l := letter(s.home); l != "" {
		label = l
	} else if label == "/" {
		if label = filepath.Dir(s.home); label == "/" {
			label = s.home
		}
	}
	return offer{label, p}, nil
}

// here lists the drives that this computer offers.
func (s driveSystem) here() (list []offer) {
	home, err := s.homeDrive()
	known := err != nil || home.Far
	for _, p := range s.places() {
		switch {
		case err == nil && p.ID == home.ID:
			known = true
			list = append(list, home)
		case p.At != "/": // the word for that would choose the drive with the home folder
			list = append(list, offer{labelOf(p.At), p})
		}
	}
	if !known {
		list = append([]offer{home}, list...)
	}
	return list
}

// others lists those that jobs do not use.
func (s driveSystem) others(used []usedDrive) []offer {
	return slices.DeleteFunc(s.here(), func(o offer) bool {
		return slices.ContainsFunc(used, func(u usedDrive) bool { return u.Gone == "" && u.place.ID == o.ID || u.label == o.label })
	})
}

// used measures the drives that jobs use with this agent.toml.
func (s driveSystem) used(own *conf.OwnAgent) (list []usedDrive) {
	var ask []read.Drive
	for _, d := range own.Reads(s.home).Drives {
		ask = append(ask, read.Drive(d))
	}
	home, noHome := s.homeDrive()
	for _, seen := range s.look(ask) {
		u := usedDrive{Seen: seen, label: seen.Folder}
		if seen.Gone == "" {
			if p, err := s.placeOf(seen.Folder); err == nil {
				u.place = p
			} else {
				u.Gone = err.Error() // it has just gone
			}
		}
		is := func(at string) bool { return at != "" && sameFolder(seen.Folder, filepath.Join(at, conf.JobsFolder)) }
		switch l := letter(seen.Folder); {
		case noHome == nil && (own.Drives == nil || is(s.home)):
			u.label = home.label
		case l != "" && is(l+`\`):
			u.label = l
		case is(seen.MountedAt):
			u.label = labelOf(seen.MountedAt)
		case is(u.place.At):
			u.label = labelOf(u.place.At)
		}
		list = append(list, u)
	}
	return list
}

// on tells whether a drive of the list is the one at a place. One that is not there, or is silent just now, is told by where it would be.
func (s driveSystem) on(u usedDrive, p read.Place) bool {
	switch l := letter(u.Folder); {
	case u.Gone == "":
		return u.place.ID == p.ID
	case u.MountedAt != "":
		return sameFolder(u.MountedAt, p.At)
	case u.Home:
		h, err := s.homeDrive()
		return err == nil && h.ID == p.ID
	default:
		return l != "" && sameFolder(p.At, l+`\`)
	}
}

// means tells whether a word names a drive of the list: its name, its folder, or the word that has added it.
func (s driveSystem) means(word string, u usedDrive) bool {
	if word == u.Name || word == u.label {
		return true
	}
	if l := letter(word); l != "" && len(word) == 2 {
		word = l + `\`
	}
	if !filepath.IsAbs(word) {
		return false
	}
	return sameFolder(word, u.Folder) || sameFolder(filepath.Join(word, conf.JobsFolder), u.Folder) || within(word, s.home) && sameFolder(filepath.Join(s.home, conf.JobsFolder), u.Folder)
}

// errNotHere is in the error about a drive that is not there.
var errNotHere = errors.New("it is not there")

// find tells which folder of which drive a word means, and changes nothing.
func (s driveSystem) find(word string) (found, error) {
	if word == "" || view.Clean(word, longest) != word {
		return found{}, fmt.Errorf("%q has characters that the path of a drive should not have, or too many", word)
	}
	path := word
	if len(path) == 2 && letter(path) != "" {
		path += `\`
	}
	path = filepath.Clean(path) // which also turns the slashes round that would hide how it begins
	if !filepath.IsAbs(path) || slices.ContainsFunc([]string{`\\?\`, `\\.\`, `\??\`}, func(begin string) bool { return strings.HasPrefix(path, begin) }) {
		return found{}, fmt.Errorf("%q is no drive. Write %s", word, map[bool]string{true: `D:, or a whole path such as D:\work`, false: "a whole path, such as /data"}[onWindows])
	}
	if letter(path) != "" {
		path = letter(path) + path[2:]
	}
	atHome := func() (found, error) {
		h, err := s.homeDrive()
		if err == nil {
			err = unfit(h.Place)
		}
		if err != nil {
			return found{}, fmt.Errorf("the drive with your home folder cannot be used: %w", err)
		}
		return s.settle(found{label: h.label, folder: filepath.Join(s.home, conf.JobsFolder)})
	}
	if within(path, s.home) {
		return atHome()
	}

	f := found{label: labelOf(path), folder: path}
	near := path // the folder itself, or the first one above it that is there
	place, err := s.placeOf(near)
	for errors.Is(err, fs.ErrNotExist) && filepath.Dir(near) != near {
		near = filepath.Dir(near)
		place, err = s.placeOf(near)
	}
	there, parent := near == path, filepath.Dir(path)
	missing := errors.Is(err, fs.ErrNotExist) || err == nil && !there && place.At == "/" && !within(s.home, path)
	if err == nil {
		err = unfit(place)
	}
	switch l := letter(path); {
	case missing && l != "":
		return f, fmt.Errorf("there is no %s here: %w", l, errNotHere)
	case missing:
		return f, fmt.Errorf("there is no %s here: %w", f.label, errNotHere)
	case err != nil:
		return f, fmt.Errorf("%s cannot be used: %w", f.label, bare(err))
	case !there && near != parent:
		return f, fmt.Errorf("there is no folder %s, and only the last folder of a path is made", parent)
	}

	// The agent finds the mount point behind all links, so agent.toml has the folder without them. On Windows only what is behind them tells
	// which drive it is.
	if there {
		path = s.real(path)
	} else {
		path = filepath.Join(s.real(parent), filepath.Base(path))
	}
	if f.place, err = s.placeFor(path); err != nil {
		return f, fmt.Errorf("%s cannot be used: %w", f.label, bare(err))
	}
	home := s.real(s.home)
	switch {
	case within(path, home):
		return atHome()
	case within(home, path): // agent.toml has the home folder as the system names it
		rel, err := filepath.Rel(home, path)
		if err != nil {
			return f, err
		}
		f.folder = filepath.Join(s.home, rel)
	default:
		f.folder = path
	}
	if there && sameFolder(path, f.place.At) {
		f.folder = filepath.Join(f.folder, conf.JobsFolder)
	} else if f.place.At == "/" && !within(s.home, f.folder) {
		// On the system the agent would take it for the rest of a mount point.
		text := fmt.Sprintf("%s is not a disk of its own: it is on /", f.label)
		if s.check(filepath.Join(path, conf.JobsFolder)) != nil {
			text = fmt.Sprintf("%s cannot write in %s. It is not a disk of its own: it is on /", s.user, f.label)
		}
		return f, errors.New(text)
	}
	return s.settle(f)
}

// settle ends find when the folder is known. That folder is what jobs get, so the place is the one of it, which can be another one than that
// of the word.
func (s driveSystem) settle(f found) (_ found, err error) {
	if view.Clean(f.folder, longest) != f.folder { // behind a link; agent.toml with such a path could not be read again
		return f, fmt.Errorf("%s leads to %q, which has characters that the path of a drive should not have, or too many", f.label, f.folder)
	}
	if f.place, err = s.placeFor(f.folder); err != nil {
		return f, fmt.Errorf("%s cannot be used: %w", f.folder, bare(err))
	}
	return f, nil
}

// placeFor is the place of a folder that is there or that can be made, behind all links. One that jobs cannot have is an error.
func (s driveSystem) placeFor(folder string) (read.Place, error) {
	p, err := s.placeOf(s.real(folder))
	if errors.Is(err, fs.ErrNotExist) {
		p, err = s.placeOf(s.real(filepath.Dir(folder)))
	}
	if err == nil {
		err = unfit(p)
	}
	return p, err
}

func resolved(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}

// unfit says why jobs cannot have a place.
func unfit(p read.Place) error {
	switch {
	case p.Far:
		return errors.New("it is in the network, and jobs need a drive of this computer")
	case p.Memory:
		return errors.New("it is a part of the memory, and empty after a restart")
	}
	return nil
}

// namesThose adds the drives that are there to an error about one that is not, or that is far away.
func (s driveSystem) namesThose(err error) error {
	if !errors.Is(err, errNotHere) && !strings.Contains(err.Error(), "in the network") {
		return err
	}
	text := strings.TrimSuffix(err.Error(), ": "+errNotHere.Error())
	if labels := labelsOf(s.here()); len(labels) > 0 {
		return &refusal{text: text, next: "The drives here: " + strings.Join(labels, ", ")}
	}
	return errors.New(text)
}

// nameOf is the name that a drive gets when nobody gives it one.
func (s driveSystem) nameOf(f found) string {
	if h, err := s.homeDrive(); err == nil && h.ID == f.place.ID {
		return (&conf.OwnAgent{}).Reads(s.home).Drives[0].Name
	}
	label := labelOf(f.place.At)
	if l := letter(label); l == label {
		return strings.ToLower(strings.TrimSuffix(l, ":"))
	}
	return strings.ToLower(filepath.Base(label))
}

// mountedAt is what agent.toml says of where the drive of a folder was mounted. The letter of a drive goes with it, and whoever can type
// here has the home folder, so of those there is nothing to say.
func (s driveSystem) mountedAt(folder string) string {
	p, err := s.placeOf(folder)
	at := filepath.Clean(p.At)
	if err != nil || p.At == "" || labelOf(at) == letter(at) && letter(at) != "" || within(at, s.home) || !within(at, folder) {
		return ""
	}
	return at
}

// ---- commands to type ----

// command writes a command of dmc-agent drive so that it can be typed here. The installer of Windows does not change PATH, so there it has
// the whole path.
func (s driveSystem) command(what string, words ...string) string {
	line := []string{"dmc-agent"}
	if found, err := exec.LookPath("dmc-agent"); s.program != "" && (onWindows || err != nil || !sameFile(found, s.program)) {
		if line[0] = quoteWord(s.program); onWindows && line[0] != s.program {
			line[0] = "& " + line[0] // without it, PowerShell takes the path for a text
		}
	}
	line = append(line, "drive")
	if what != "" {
		line = append(line, what)
	}
	for _, w := range words {
		if w != "<name>" {
			w = quoteWord(w)
		}
		line = append(line, w)
	}
	return strings.Join(line, " ")
}

func sameFile(a, b string) bool {
	i, err := os.Stat(a)
	j, also := os.Stat(b)
	return err == nil && also == nil && os.SameFile(i, j)
}

// plainWord finds the words that mean the same in every shell.
var plainWord = regexp.MustCompile(map[bool]string{true: `^[\pL\pN_:/\\.~+-]+$`, false: `^[A-Za-z0-9_@%+=:,./-]+$`}[onWindows])

var powerShellQuote = regexp.MustCompile(`['\x{2018}-\x{201B}]`)

func quoteWord(word string) string {
	switch {
	case plainWord.MatchString(word):
		return word
	case onWindows: // for PowerShell, which takes the quotes of print for the plain one
		return "'" + powerShellQuote.ReplaceAllString(word, "$0$0") + "'"
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

func example(what string) string {
	switch {
	case what == "remove" && onWindows:
		return "d"
	case what == "remove":
		return "data"
	case onWindows:
		return "D:"
	}
	return "/data"
}
