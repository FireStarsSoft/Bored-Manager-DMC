package conf

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/FireStarsSoft/DevMachinesController/internal/sched"
)

// Plan is a machine that dmc agent add puts into the folder machines.d, in a file of its own.
type Plan struct {
	Machine string `json:"machine"`
	Kind    string `json:"kind"` // linux or windows
	ID      string `json:"id"`
	CPU     int    `json:"cpu"`      // threads that jobs never get
	RAM     int    `json:"ram_gib"`  // likewise; on Windows also of the commit limit
	Disk    int    `json:"disk_gib"` // with less free space on every drive no job starts

	Jobs     bool     `json:"jobs"` // without it the machine is only measured
	Projects []string `json:"projects,omitempty"`
	WSL      bool     `json:"wsl,omitempty"` // Windows: also the Linux inside, for jobs with containers
	InnerID  string   `json:"inner_id,omitempty"`
}

// remote is the label of a runner that a job has to ask for: dmc run works where it is typed unless it is told to go there, so a job that
// only names a system must never get a seat on such a machine.
const remote = "remote"

var (
	newName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
)

// WrongMachine says why a new machine cannot have this name, or nothing. It becomes the name of a file, of a runner and of an entry in the
// configuration of ssh, so it is narrower than what a file that somebody has written may have.
func WrongMachine(name string) string {
	switch {
	case !newName.MatchString(name):
		return fmt.Sprintf("%q cannot be the name of a new machine: 1 to 32 small letters, digits, - and _, with a letter or a digit first", name)
	case slices.Contains([]string{"local", "here", "auto"}, name): // they mean something else as a runner or for ssh
		return fmt.Sprintf("%q has another meaning in dmc, so no machine can have that name", name)
	}
	return ""
}

// WrongProject says why no job can have this project, or nothing.
func WrongProject(name string) string {
	if sched.GoodProject(name) {
		return ""
	}
	return fmt.Sprintf("%q is no name of a project: small letters, digits and -, at most 16, with a letter first and no - at the end", name)
}

// Propose returns a plan with what is usually kept free.
func Propose(machine, kind string) Plan {
	p := Plan{Machine: machine, Kind: kind, CPU: 2, RAM: 2, Disk: 15}
	if kind == kindWindows {
		p.RAM, p.Disk = 10, 20
	}
	return p
}

func (p Plan) wrong() error {
	if why := WrongMachine(p.Machine); why != "" {
		return errors.New(why)
	}
	switch {
	case p.Kind != kindLinux && p.Kind != kindWindows:
		return fmt.Errorf("%q is not a kind of machine: linux or windows", p.Kind)
	case !shortID.MatchString(p.ID), p.WSL && !shortID.MatchString(p.InnerID):
		return errors.New("an ID is a small letter, then at most 7 of a-z, 0-9 and -")
	case p.CPU < 0 || p.RAM < 0 || p.Disk < 0:
		return errors.New("what is kept free cannot be below zero")
	case p.WSL && (p.Kind != kindWindows || !p.Jobs):
		return errors.New("WSL is only for a Windows machine that takes jobs")
	case p.Jobs && len(p.Projects) == 0:
		return errors.New("say which projects may send jobs")
	}
	for _, name := range p.Projects {
		if why := WrongProject(name); why != "" {
			return errors.New(why)
		}
	}
	return nil
}

// Text writes the file. known: the machine itself stands somewhere already, and only what is for jobs is written.
func (p Plan) Text(known bool) ([]byte, error) {
	if err := p.wrong(); err != nil {
		return nil, err
	}
	var b bytes.Buffer
	windows := p.Kind == kindWindows
	if !known {
		commit := ""
		if windows {
			commit = fmt.Sprintf(", commit = %d", p.RAM)
		}
		fmt.Fprintf(&b, "[node.%s]\nid           = %q\nkind         = %q\nreserve      = { cpu = %d, ram = %d%s }\nmin_disk_gib = %d\n",
			p.Machine, p.ID, p.Kind, p.CPU, p.RAM, commit, p.Disk)
	}
	if !p.Jobs {
		return b.Bytes(), nil
	}
	if b.Len() > 0 {
		b.WriteString("\n")
	}
	allow := `"` + strings.Join(p.Projects, `", "`) + `"`
	runner := func(name, node, labels string) {
		fmt.Fprintf(&b, "[runner.%s]\nnode      = %q\nlabels    = [%s, %q]\nssh       = %q\nexclusive = %q\nallow     = [%s]\n",
			name, node, labels, remote, p.Machine, remote, allow)
	}
	runner(p.Machine, p.Machine, fmt.Sprintf(`%q, "x64"`, p.Kind)) // the label docker comes when Docker has answered there
	if p.WSL {
		inner := p.Machine + "/wsl"
		fmt.Fprintf(&b, "\n[node.%q]\nid      = %q\nkind    = %q\nparent  = %q\nreserve = { cpu = 2, ram = 2 }\n\n", inner, p.InnerID, kindWSL, p.Machine)
		runner(p.Machine+"-wsl", inner, `"linux", "x64", "docker", "wsl"`)
	}
	return b.Bytes(), nil
}

// NextIDs returns the next two IDs of the form m5. They follow the highest one that was ever given, so that one that was given back does not
// come to mean another machine: last is what LastID has said before, or empty.
func (m *Machines) NextIDs(last string) (string, string) {
	most := numberOf(m.LastID(last))
	return fmt.Sprintf("m%d", most+1), fmt.Sprintf("m%d", most+2)
}

// LastID returns the highest ID of the form m5 that is here, or last when that is higher.
func (m *Machines) LastID(last string) string {
	most := numberOf(last)
	for _, l := range m.Labels {
		most = max(most, numberOf(l.ID))
	}
	return fmt.Sprintf("m%d", most)
}

// numberOf is 0 for an ID of another form.
func numberOf(id string) int {
	var n int
	if _, err := fmt.Sscanf(id, "m%d", &n); err != nil || n < 0 || fmt.Sprintf("m%d", n) != id {
		return 0
	}
	return n
}

// Tree returns the names of a machine and of those inside it, or nothing when there is no such machine.
func (m *Machines) Tree(name string) (names []string) {
	if m.node(name) < 0 {
		return nil
	}
	for _, c := range m.Sched.Machines {
		for up := c.Name; up != ""; up = m.Sched.Machines[m.node(up)].Parent { // no node lies inside itself: that was looked at
			if up == name {
				names = append(names, c.Name)
				break
			}
		}
	}
	return names
}

// AddLabel gives a runner in the text of a file one more label, and leaves everything else as somebody has written it. It knows only the
// usual form: the header on a line of its own, and all labels on one line. For any other it is an error, and somebody has to do it by hand.
func AddLabel(text []byte, runner, label string) ([]byte, error) {
	name := regexp.QuoteMeta(runner)
	header := regexp.MustCompile(`(?m)^[ \t]*\[[ \t]*runner[ \t]*\.[ \t]*(?:` + name + `|"` + name + `"|'` + name + `')[ \t]*\][ \t]*(?:#[^\n]*)?\r?$`)
	at := header.FindIndex(text)
	if at == nil {
		return nil, fmt.Errorf("there is no line [runner.%s]", runner)
	}
	part := text[at[1]:]
	if next := regexp.MustCompile(`(?m)^[ \t]*\[`).FindIndex(part); next != nil {
		part = part[:next[0]]
	}
	list := regexp.MustCompile(`(?m)^[ \t]*labels[ \t]*=[ \t]*\[([^\]#\n]*)\]`).FindSubmatchIndex(part)
	if list == nil {
		return nil, fmt.Errorf("the labels of [runner.%s] are not on one line", runner)
	}
	had := strings.TrimRight(string(part[list[2]:list[3]]), " \t")
	had = strings.TrimSuffix(had, ",")
	if strings.TrimSpace(had) != "" {
		had += ", "
	}
	return slices.Concat(text[:at[1]+list[2]], []byte(fmt.Sprintf("%s%q", had, label)), text[at[1]+list[3]:]), nil
}

// OnlyLabel tells whether next is this configuration with this label more for this runner, and nothing else.
func (m *Machines) OnlyLabel(next *Machines, runner, label string) bool {
	want := *m
	want.Sched.Runners = slices.Clone(m.Sched.Runners)
	i := slices.IndexFunc(want.Sched.Runners, func(r sched.RunnerConfig) bool { return r.Name == runner })
	if i < 0 {
		return false
	}
	want.Sched.Runners[i].Labels = append(slices.Clone(want.Sched.Runners[i].Labels), label)
	return reflect.DeepEqual(&want, next)
}
