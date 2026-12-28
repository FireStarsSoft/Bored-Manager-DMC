package agentcli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/host"
	"github.com/FireStarsSoft/DevMachinesController/internal/read"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// drive is dmc-agent drive: it shows and changes the list of the drives for jobs.
func drive(p *program, args []string) int {
	files, home, err := places()
	if err != nil {
		return p.fail(codeWrong, "%v", err)
	}
	program := ""
	if len(p.Self) > 0 {
		program = p.Self[0]
	}
	return (&driveCommand{program: p, driveSystem: thisSystem(home, program), files: files}).run(args)
}

// driveHelp is what --help prints, with the words of this system.
func driveHelp() string {
	name, folder := "the letter of the drive", `D:\work`
	if !onWindows {
		name, folder = `the last part of its mount point, or "home"`, "/data/work"
	}
	return fmt.Sprintf(`Usage: dmc-agent drive
       dmc-agent drive add <drive>... [--name <name>] [--kind nvme|ssd|hdd]
       dmc-agent drive remove <name>...

Without a word, it shows the drives that jobs use, the preferred one first,
and the others of this computer. add puts drives at the end of the list, and
remove takes them out. The files of jobs stay.

  dmc-agent drive add %[1]s
  dmc-agent drive add %[1]s --name big --kind hdd
  dmc-agent drive remove big

A drive is %[1]s, or the folder on it that jobs get, such as %[3]s.
--name and --kind are for one drive at a time. The name is else
%[2]s.
Without --kind the computer is asked, and may not know it, as in most virtual
machines. To change either, remove the drive and add it again.
`, example("add"), name, folder)
}

// driveCommand is one run of the command.
type driveCommand struct {
	*program
	driveSystem
	files host.Files
	talks func() bool // somebody sits there who can be asked; nil: look at stdin and stdout
}

func (c *driveCommand) run(args []string) int {
	if len(args) == 0 {
		return c.show()
	}
	f := flag.NewFlagSet("drive "+args[0], flag.ContinueOnError)
	var name, kind string
	run := c.remove
	switch args[0] {
	case "add":
		f.StringVar(&name, "name", "", "")
		f.StringVar(&kind, "kind", "", "")
		run = func(words []string) int { return c.add(words, name, strings.ToLower(kind)) }
	case "remove":
	default:
		if right := conf.Near(args[0], []string{"add", "remove"}); right != "" {
			return c.fail(codeWrong, "drive: there is no %q here; did you mean %s?", args[0], right)
		}
		return c.fail(codeWrong, "drive: there is no %q here, only add and remove", args[0])
	}
	words, ok := c.mixed(f, args[1:])
	if !ok {
		return codeWrong
	}
	if len(words) == 0 {
		return c.fail(codeWrong, "%s: which drive? Such as: %s", f.Name(), c.command(map[bool]string{true: "remove", false: "add"}[args[0] == "remove"], example(args[0])))
	}
	return run(words)
}

// mixed reads flags that stand before, between or behind the words.
func (c *driveCommand) mixed(f *flag.FlagSet, args []string) (words []string, ok bool) {
	f.SetOutput(discard{})
	for {
		if err := f.Parse(args); err != nil {
			c.fail(codeWrong, "%s: %v", f.Name(), err)
			return nil, false
		}
		if f.NArg() == 0 {
			return words, true
		}
		words, args = append(words, f.Arg(0)), f.Args()[1:]
	}
}

type discard struct{}

func (discard) Write(b []byte) (int, error) { return len(b), nil }

// refuse says why nothing was changed, and which commands are the next step.
func (c *driveCommand) refuse(err error) int {
	text := strings.TrimSuffix(err.Error(), ".") + ". Nothing was changed"
	var r *refusal
	if !errors.As(err, &r) || r.next == "" {
		return c.fail(codeWrong, "%s", text)
	}
	c.fail(codeWrong, "%s. %s", text, r.next)
	for _, line := range r.commands {
		fmt.Fprintln(c.errs, "  "+view.Clean(line, 2*longest))
	}
	return codeWrong
}

// save writes agent.toml. After an error the file is still the one before.
func (c *driveCommand) save(own *conf.OwnAgent) error {
	err := own.Save(c.files.Config)
	if errors.Is(err, conf.ErrWritten) {
		c.fail(codeOK, "%v", err)
		return nil
	}
	return err
}

func (c *driveCommand) load() (*conf.OwnAgent, error) {
	own, err := conf.LoadOwnAgent(c.files.Config)
	if err == nil && c.root {
		err = errors.New("the agent belongs to a normal user, and this is root. Type the command as that user, without sudo")
	}
	return own, err
}

// ---- show ----

func (c *driveCommand) show() int {
	own, err := conf.LoadOwnAgent(c.files.Config)
	if err != nil {
		return c.fail(codeWrong, "%v", err)
	}
	used := c.used(own)
	var texts, gone []string
	for _, u := range used {
		if u.Gone != "" {
			texts, gone = append(texts, u.Name+", not there"), append(gone, fmt.Sprintf("%s is not there: %s", u.Name, u.Gone))
		} else {
			texts = append(texts, u.Name+", "+figures(u.Kind, u.Free, u.Size))
		}
	}
	c.say("In use, best first: %s", strings.Join(texts, "; "))
	for _, why := range gone {
		c.say("%s.", strings.TrimSuffix(why, "."))
	}
	others := c.others(used)
	if slices.ContainsFunc(used, func(u usedDrive) bool { return u.Gone == "" && u.Kind == "" }) || slices.ContainsFunc(others, func(o offer) bool { return o.Kind == "" }) {
		defer c.say("A kind that is not known here can be given with --kind when a drive is added. See: %s", c.command("--help"))
	}
	if len(others) == 0 {
		return codeOK
	}
	texts = nil
	for _, o := range others {
		texts = append(texts, o.label+", "+figures(o.Kind, o.Free, o.Size))
	}
	text := "Also here: " + strings.Join(texts, "; ")
	if len(own.Drives)+len(others) <= conf.MostDrives {
		labels := labelsOf(others)
		what := "it"
		if len(others) > 1 {
			what = "them"
		}
		what += " too"
		if own.Drives == nil { // the first one that is added takes the place of the one with the home folder, so that has to be named as well
			labels = append([]string{used[0].label}, labels...)
			if what = "all"; len(labels) == 2 {
				what = "both"
			}
		}
		text += fmt.Sprintf(". To use %s: %s", what, c.command("add", labels...))
	}
	c.say("%s", text)
	return codeOK
}

func figures(kind string, free, size int64) string {
	return fmt.Sprintf("%s, %d of %d GiB free", view.DriveKind(kind), free>>30, size>>30)
}

// DriveSentence says for an installer which drives jobs use now, and how to choose others. home is the home folder, and program the path of
// dmc-agent as it is installed. Each text is a line.
func DriveSentence(own *conf.OwnAgent, home, program string) []string {
	return thisSystem(home, program).sentence(own)
}

func (s driveSystem) sentence(own *conf.OwnAgent) []string {
	used := s.used(own)
	var texts []string
	for _, u := range used {
		if u.Gone != "" {
			texts = append(texts, u.label+" (not there)")
		} else {
			texts = append(texts, fmt.Sprintf("%s (%s)", u.label, figures(u.Kind, u.Free, u.Size)))
		}
	}
	text := "Jobs use " + strings.Join(texts, ", then ") + "."
	if len(used) == 1 {
		text = strings.Replace(text, " (", " now (", 1)
	}
	others := labelsOf(s.others(used))
	switch {
	case len(others) == 0:
		return []string{text}
	case own.Drives != nil: // somebody has chosen
		return []string{text + " To see all drives of this computer: " + s.command("")}
	case onWindows:
		return []string{text + " To use other drives instead, best first:", "  " + s.command("add", others...)}
	}
	return []string{text + " To use other drives, best first: " + s.command("add", append([]string{used[0].label}, others...)...)}
}

// ---- add ----

func (c *driveCommand) add(words []string, name, kind string) int {
	if len(words) > 1 && (name != "" || kind != "") {
		return c.fail(codeWrong, "--name and --kind are for one drive. Add each drive with a command of its own")
	}
	own, err := c.load()
	if err != nil {
		return c.refuse(err)
	}
	if _, why := conf.WrongDrive("x", kind); why != "" {
		return c.refuse(fmt.Errorf("--kind: %s", strings.Replace(why, "the line", "it", 1)))
	}
	var used []usedDrive
	if own.Drives != nil {
		used = c.used(own)
	}

	// First only look, at all of them.
	next := *own
	var news []found
	var folders, already, closed, commands []string // closed: where this user cannot make the folder
	for _, word := range words {
		f, err := c.find(word)
		if err != nil {
			return c.refuse(c.namesThose(err))
		}
		if i := slices.IndexFunc(used, func(u usedDrive) bool { return sameFolder(u.Folder, f.folder) }); i >= 0 {
			u := used[i]
			if name != "" && name != u.Name || kind != "" && kind != own.Drives[i].Kind {
				return c.refuse(&refusal{text: fmt.Sprintf("%s is in the list already, as %s", f.label, u.Name), next: "To change it, take it out and add it again:",
					commands: []string{c.command("remove", u.Name), c.command("add", append([]string{word}, flags(name, kind)...)...)}})
			}
			already = append(already, fmt.Sprintf("%s is in the list already, as %s.", f.label, u.Name))
		} else if i := slices.IndexFunc(used, func(u usedDrive) bool { return c.on(u, f.place) }); i >= 0 {
			u := used[i]
			return c.refuse(&refusal{text: fmt.Sprintf("%s is on a drive that is in the list already, as %s with the folder %s, and jobs have one folder on each drive", f.folder, u.Name, u.Folder),
				next: "To use the new one instead:", commands: []string{c.command("remove", u.Name), c.command("add", append([]string{word}, flags(name, kind)...)...)}})
		} else if slices.ContainsFunc(news, func(n found) bool { return n.place.ID == f.place.ID }) {
			return c.refuse(fmt.Errorf("%s is on a drive that was named already, and jobs have one folder on each drive", word))
		} else {
			f.Drive = conf.Drive{Name: name, Folder: f.folder, Kind: kind}
			if name == "" {
				f.Drive.Name = c.nameOf(f)
			}
			if err := next.AddDrive(f.Drive); err != nil {
				r := &refusal{text: fmt.Sprintf("%s cannot be added: %v", f.label, err)}
				if len(next.Drives) < conf.MostDrives {
					r.next, r.commands = "Give it a name of its own:", []string{c.command("add", append([]string{word}, flags("<name>", kind)...)...)}
				}
				return c.refuse(r)
			}
			news = append(news, f)
		}
		var r *refusal
		switch err := c.check(f.folder); {
		case errors.As(err, &r) && r.commands != nil:
			commands, closed = append(commands, r.commands...), append(closed, filepath.Dir(f.folder))
		case err != nil:
			return c.refuse(err)
		}
		folders = append(folders, f.folder)
	}
	if len(commands) > 0 {
		return c.refuse(&refusal{text: fmt.Sprintf("%s cannot make a folder in %s", c.user, strings.Join(closed, " and in ")), next: "Type this, then the same command again:", commands: commands})
	}

	// Then change, while no other command can. What was made goes away again when the rest does not work.
	unlock, err := conf.LockOwnAgent(context.Background(), c.files.Config)
	if err != nil {
		return c.refuse(err)
	}
	defer unlock()
	now, err := c.load() // the looks and the drives may have taken a while
	if err != nil {
		return c.refuse(err)
	}
	if !slices.Equal(now.Drives, own.Drives) { // what was found above is about another list
		return c.refuse(&refusal{text: "another command has changed the list of drives meanwhile", next: "Look at it, then type yours again:", commands: []string{c.command("")}})
	}
	var made []string
	undo := func(err error) int {
		for _, folder := range made {
			os.Remove(folder) // it is empty
		}
		return c.refuse(err)
	}
	for _, folder := range folders {
		isNew, err := c.make(folder)
		if isNew {
			made = append(made, folder)
		}
		if err != nil {
			return undo(err)
		}
	}
	if len(news) == 0 {
		for _, text := range already {
			c.say("%s", text)
		}
		for _, folder := range made {
			c.say("Its folder was gone and is there again: %s", folder)
		}
		if len(made) == 0 {
			c.say("Nothing was changed.")
		}
		return codeOK
	}
	next = *now
	for _, f := range news {
		f.Drive.MountedAt = c.mountedAt(f.folder)
		if err := next.AddDrive(f.Drive); err != nil {
			return undo(err)
		}
	}
	after := c.used(&next)
	for _, u := range after[len(own.Drives):] {
		if u.Gone != "" { // the agent would not use it
			return undo(fmt.Errorf("%s cannot be used: %s", u.label, u.Gone))
		}
	}
	if err := c.save(&next); err != nil {
		return undo(err)
	}
	for _, text := range already {
		c.say("%s", text)
	}
	text := "Jobs use " + inOrder(after) + " from now on"
	if h, err := c.homeDrive(); err == nil && own.Drives == nil && !watched(after, h) {
		keep := "To keep both: "
		if len(after) > 1 {
			keep = fmt.Sprintf("To keep %s too: ", h.label)
		}
		text += fmt.Sprintf(", and no longer %s. %s%s", h.label, keep, c.command("add", h.label))
		c.say("%s", text)
	} else {
		c.say("%s.", text)
	}
	c.caches(after)
	return codeOK
}

func flags(name, kind string) (list []string) {
	if name != "" {
		list = append(list, "--name", name)
	}
	if kind != "" {
		list = append(list, "--kind", kind)
	}
	return list
}

// caches says what goes on outside of the list.
func (c *driveCommand) caches(after []usedDrive) {
	if h, err := c.homeDrive(); err == nil && !watched(after, h) {
		c.say("Caches of build tools still go to %s, which dmc then does not watch.", h.label)
	}
}

func watched(list []usedDrive, h offer) bool {
	return slices.ContainsFunc(list, func(u usedDrive) bool { return u.Home && u.MountedAt == "" || u.Gone == "" && u.place.ID == h.ID })
}

func inOrder(list []usedDrive) string {
	var texts []string
	for _, u := range list {
		text := u.label
		if u.Gone != "" {
			text += " (not there)"
		} else if u.Kind != "" {
			text += " (" + view.DriveKind(u.Kind) + ")"
		}
		texts = append(texts, text)
	}
	return strings.Join(texts, ", then ")
}

// noneThere says so when no job can start.
func (c *driveCommand) noneThere(list []usedDrive) {
	if !slices.ContainsFunc(list, func(u usedDrive) bool { return u.Gone == "" }) {
		c.say("No job can start on this computer until %s is back.", strings.Join(labelsUsed(list), " or "))
	}
}

func labelsUsed(list []usedDrive) (labels []string) {
	for _, u := range list {
		labels = append(labels, u.label)
	}
	return labels
}

// ---- remove ----

func (c *driveCommand) remove(words []string) int {
	own, err := c.load()
	if err != nil {
		return c.refuse(err)
	}
	if own.Drives == nil {
		h := c.used(own)[0]
		return c.refuse(fmt.Errorf("there is no list of drives: jobs use %s, the drive with the home folder", h.label))
	}
	used := c.used(own)
	var outs []usedDrive
	for _, word := range words {
		i := slices.IndexFunc(used, func(u usedDrive) bool { return c.means(word, u) })
		if i < 0 {
			var names []string
			for _, u := range used {
				names = append(names, u.Name)
			}
			return c.refuse(fmt.Errorf("no drive in the list has the name %s. In use: %s", word, strings.Join(names, ", ")))
		}
		if !slices.ContainsFunc(outs, func(u usedDrive) bool { return u.Name == used[i].Name }) {
			outs = append(outs, used[i])
		}
	}
	if code := c.mayRemove(outs); code != codeOK {
		return code
	}
	unlock, err := conf.LockOwnAgent(context.Background(), c.files.Config)
	if err != nil {
		return c.refuse(err)
	}
	defer unlock()
	if own, err = c.load(); err != nil { // somebody may have changed it while the question was open
		return c.refuse(err)
	}
	for _, u := range outs {
		if !own.RemoveDrive(u.Name) {
			return c.refuse(fmt.Errorf("%s has left the list meanwhile", u.Name))
		}
	}
	if err := c.save(own); err != nil {
		return c.refuse(err)
	}
	for _, u := range outs {
		c.say("%s is out of the list. The files of jobs stay in %s.", u.Name, u.Folder)
	}
	after := c.used(own)
	if own.Drives == nil {
		c.say("The list is empty, so jobs use %s from now on, the drive with the home folder.", inOrder(after))
		folder := filepath.Join(c.home, conf.JobsFolder)
		err := c.check(folder)
		if err == nil {
			_, err = c.make(folder)
		}
		if err != nil {
			c.say("But jobs have no folder there yet: %v", err)
		}
		return codeOK
	}
	c.say("Jobs use %s from now on.", inOrder(after))
	c.noneThere(after)
	c.caches(after)
	return codeOK
}

// mayRemove asks when a job may work on one of the drives.
func (c *driveCommand) mayRemove(outs []usedDrive) int {
	list, sure, err := jobsOn(c.files.Status, outs)
	if err == nil && len(list) == 0 {
		return codeOK
	}
	var names []string
	for _, u := range outs {
		names = append(names, u.Name)
	}
	what := strings.Join(names, " and ")
	text := jobs(list) + "."
	switch {
	case err != nil:
		text = fmt.Sprintf("Nobody can tell whether a job works on %s: %v.", what, err)
	case !sure:
		text += fmt.Sprintf(" It is not known on which drive a job works, so it may be %s.", what)
	}
	talks := c.talks
	if talks == nil {
		talks = c.terminal
	}
	if !talks() {
		return c.fail(codeNo, "%s Without a terminal nobody can be asked. Nothing was changed", text)
	}
	c.say("%s", text)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	fmt.Fprintf(c.out, "Take %s out of the list? A job that works there goes on, and its files stay. [y/N] ", what)
	if answer := c.answer(ctx, bufio.NewReader(c.in)); answer != "y" && answer != "yes" {
		c.say("Nothing was changed.")
		return codeNo
	}
	return codeOK
}

// jobsOn returns the jobs that may work on one of the drives, as the agent at work knows them. sure: they do. The status names the jobs of
// this computer and not their drives, so today it is never sure. Without an agent at work nobody knows of a job.
func jobsOn(status string, _ []usedDrive) (list []host.Job, sure bool, err error) {
	for n := range statusLooks {
		if n > 0 {
			time.Sleep(statusPause)
		}
		var s *host.Status
		if s, _, err = host.ReadStatus(status); err == nil {
			return s.Jobs, false, nil
		} else if errors.Is(err, host.ErrNotRunning) {
			return nil, false, nil
		}
	}
	return nil, false, err
}

// On Windows nobody can read the status at the moment in which it is written.
const (
	statusLooks = 5
	statusPause = 50 * time.Millisecond
)

// terminal tells whether somebody can be asked.
func (c *driveCommand) terminal() bool {
	in, ok := c.in.(*os.File)
	out, also := c.out.(*os.File)
	return ok && also && isTerminal(in) && isTerminal(out)
}

// thisSystem gives the answers of this computer.
func thisSystem(home, program string) driveSystem {
	return driveSystem{home: home, program: program, user: userName(), root: isRoot(), places: read.Places, placeOf: read.PlaceOf, look: read.Look, real: resolved, check: checkFolder, make: makeFolder}
}
