package cli

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// These are the questions about a machine that gets a file, or a runner in it.

func (a *adding) askKind(ctx context.Context) error {
	n, err := a.choose(ctx, menu{
		ask:     fmt.Sprintf("What system does %s run?", a.name),
		options: []option{{view.KindWindows, "Windows"}, {view.KindLinux, "Linux"}},
	})
	if err == nil {
		a.kind = []string{view.KindWindows, view.KindLinux}[n-1]
	}
	return err
}

const (
	useJobs = "It runs jobs that other computers send"
	useLook = "It is only measured"
)

func (a *adding) askUse(ctx context.Context) error {
	n, err := a.choose(ctx, menu{ask: fmt.Sprintf("What is %s for?", a.name), options: []option{{text: useJobs}, {text: useLook}}, usual: 1})
	a.jobs = n == 1
	return err
}

// askJobs asks what a machine for jobs needs.
func (a *adding) askJobs(ctx context.Context, p *conf.Plan, wsl bool) error {
	a.alias, a.job = a.name, a.name
	p.Jobs = true
	if err := a.askKey(ctx, keyForPlan); err != nil {
		return err
	}
	if err := a.askProjects(ctx, p); err != nil {
		return err
	}
	if a.kind == view.KindWindows && !wsl {
		return nil
	}
	err := a.askWhich(ctx)
	p.WSL = a.kind == view.KindWindows && a.containers
	return err
}

// whichJobs are the two answers to that question: without containers, and with them.
func (a *adding) whichJobs() [2]string {
	if a.kind == view.KindWindows {
		return [2]string{"Windows jobs", "Windows jobs, and Linux jobs through Docker Desktop and WSL"}
	}
	return [2]string{"Commands and scripts", "These, and jobs in containers"}
}

func (a *adding) askWhich(ctx context.Context) error {
	which := a.whichJobs()
	n, err := a.choose(ctx, menu{ask: "Which jobs?", options: []option{{text: which[0]}, {text: which[1]}}, usual: 1})
	a.containers = n == 2
	return err
}

const mostProjects = 9

// usedProjects are those that the controller knows, the ones used last first. It ends the connection: a question comes next, and somebody else can
// restart the controller meanwhile. Without an answer there are none.
func (a *adding) usedProjects() (names []string) {
	defer a.d.close()
	now, err := a.d.look(wire.Read{What: "queue"})
	if err != nil {
		return nil
	}
	past, err := a.d.look(wire.Read{What: "history", Limit: 200})
	if err != nil {
		return nil
	}
	used := map[string]time.Time{}
	add := func(name string, when time.Time) {
		last, there := used[name]
		if !there && a.wrongProject(name) != "" {
			return
		}
		if !there {
			names = append(names, name)
		}
		if !there || when.After(last) {
			used[name] = when
		}
	}
	for _, r := range now.Runners {
		for _, one := range r.Allow {
			add(one.Project, time.Time{})
		}
	}
	for _, j := range slices.Concat(now.Running, now.Waiting) {
		add(j.Project, now.Made)
	}
	for _, j := range past.Ended {
		add(j.Project, j.Ended)
	}
	slices.SortStableFunc(names, func(a, b string) int { return used[b].Compare(used[a]) })
	return names[:min(len(names), mostProjects)]
}

// askProjects asks for their names. Those that are known have a number too.
func (a *adding) askProjects(ctx context.Context, p *conf.Plan) error {
	known, question := a.usedProjects(), "Projects that may send jobs there, with commas:"
	if len(known) > 0 {
		a.tell("Which projects may send jobs there?")
		for i, name := range known {
			a.tell("  %d  %s", i+1, name)
		}
		question = "Numbers or names, with commas:"
	}
	for len(p.Projects) == 0 {
		text, err := a.ask(ctx, "%s", question)
		if err != nil {
			return err
		}
		names, wrong := a.readProjects(text, known)
		if wrong != "" {
			a.tell("%s", wrong)
			continue
		}
		p.Projects = names
	}
	return nil
}

// readProjects reads names with commas, and numbers in their place when there are names that have one.
func (a *adding) readProjects(text string, known []string) (names []string, wrong string) {
	for _, name := range projects(text) {
		if len(known) > 0 && digits(name) { // no project has such a name
			n, err := strconv.Atoi(name)
			if err != nil || n < 1 || n > len(known) {
				return nil, fmt.Sprintf("Type a number from 1 to %d, or a name.", len(known))
			}
			name = known[n-1]
		}
		if wrong := a.wrongProject(name); wrong != "" {
			return nil, wrong
		}
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names, ""
}

func (a *adding) wrongProject(name string) string {
	why := conf.WrongProject(name)
	if why == "" && a.noFolder(name) {
		why = fmt.Sprintf("Windows can have no folder with the name %s, so this project cannot work there. Give it another name", name)
	}
	return why
}

// deviceName is what Windows keeps for its devices. A job there works in a folder with the name of its project.
var deviceName = regexp.MustCompile(`^(con|prn|aux|nul|com[1-9]|lpt[1-9])$`)

func (a *adding) noFolder(project string) bool {
	return a.kind == view.KindWindows && deviceName.MatchString(project)
}

func keptFree(p *conf.Plan) string {
	return fmt.Sprintf("%d threads, %d GiB of RAM, %d GiB of each drive", p.CPU, p.RAM, p.Disk)
}

func (a *adding) askReserve(ctx context.Context, p *conf.Plan) error {
	n, err := a.choose(ctx, menu{
		ask:     fmt.Sprintf("What stays free for the person at %s?", a.name),
		options: []option{{text: keptFree(p)}, {text: "Other numbers"}},
		usual:   1,
		other: func(text string) string {
			if takeReserve(p, text) {
				return ""
			}
			return "Type a number from 1 to 2."
		},
	})
	if err != nil || n != 2 {
		return err
	}
	for {
		text, err := a.ask(ctx, "Threads, GiB of RAM and GiB of each drive, such as %d %d %d:", p.CPU, p.RAM, p.Disk)
		if err != nil || takeReserve(p, text) {
			return err
		}
		if text != "" {
			a.tell("Write three numbers in this order, such as: %d %d %d", p.CPU, p.RAM, p.Disk)
		}
	}
}

// takeReserve reads three numbers.
func takeReserve(p *conf.Plan, text string) bool {
	var n []int
	for _, word := range strings.FieldsFunc(text, func(r rune) bool { return r == ' ' || r == ',' }) {
		one, err := strconv.ParseUint(word, 10, 16)
		if err != nil {
			return false
		}
		n = append(n, int(one))
	}
	if len(n) != 3 {
		return false
	}
	p.CPU, p.RAM, p.Disk = n[0], n[1], n[2]
	return true
}

// summary repeats the answers before the last question. known: the machine is there already, and was only asked about jobs.
func (a *adding) summary(p *conf.Plan, known bool) {
	line := func(name, text string) { a.tell("  %-10s %s", name, text) }
	a.blank()
	a.tell("%s:", a.name)
	if !known {
		line("System", map[string]string{view.KindWindows: "Windows", view.KindLinux: "Linux"}[a.kind])
	}
	if a.jobs {
		line("For", useJobs)
		key := a.atHome(a.key)
		if a.makes {
			key = "a new one, " + a.atHome(private(a.key))
		}
		line("Key", key)
		line("Projects", strings.Join(p.Projects, ", "))
		which := a.whichJobs()[0]
		if a.containers {
			which = a.whichJobs()[1]
			if a.kind == view.KindLinux {
				which = "Commands and scripts, and jobs in containers"
			}
		}
		line("Jobs", which)
	} else {
		line("For", useLook)
	}
	if !known {
		line("Kept free", keptFree(p))
	}
}
