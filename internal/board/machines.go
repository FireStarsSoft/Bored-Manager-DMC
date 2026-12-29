package board

import (
	"cmp"
	"slices"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

func machines(n *Now) []view.Machine {
	out := []view.Machine{}
	for i, m := range n.State.Machines() { // in the order of the configuration, as Kinds
		c := n.Conf.Sched.Machines[i]
		label := n.Conf.Label(i)
		v := view.Machine{
			Name: m.Name, ID: label.ID, Address: label.Address, Parent: m.Parent, Kind: n.Conf.Kinds[i], Open: m.Open, Since: n.wall(m.Since), Read: n.wall(m.Read),
			Total: view.Level(m.Total), Reserve: view.Level(m.Reserve), Outside: view.Level(m.Outside), Held: view.Level(m.Held), Free: view.Level(m.Free),
			MinDisk: c.MinDisk, TempC: m.TempC, MaxTempC: c.MaxTempC,
			Paused: m.Paused, PausedUntil: n.wall(m.PausedUntil), Untested: m.Untested, Restarts: m.Restarts,
		}
		if m.Closed != nil {
			b := n.block(*m.Closed)
			v.Closed = &b
		}
		if !m.Read.IsZero() { // then 0 is a disk without a free byte. The size alone also comes from before a restart
			v.Disk, v.DiskSize, v.Drives = &m.FreeDisk, n.Live.Sizes[m.Name], n.Live.Drives[m.Name]
		}
		a, connected := n.Live.Agents[outermost(n, m.Name)]
		v.Lost = !connected || n.Made.Sub(a.At) > n.Conf.Sched.Times.Stale
		if connected {
			if m.Parent == "" && a.Ping > 0 && !v.Lost {
				ms := float64(a.Ping.Microseconds()) / 1000
				v.Ping = &ms
			}
			v.Agent, v.Refused = a.Version, a.Refused
			if m.Parent == "" && view.Older(a.Version, n.Version) {
				v.Update, v.Outdated = n.Version, a.Outdated
			}
			v.Direct = a.Direct && m.Parent == ""
			if a.Computer != nil && m.Parent == "" {
				v.Host, v.Addresses = a.Computer.Host, list(a.Computer.Addresses)
				if v.Address == "" && len(v.Addresses) > 0 {
					v.Address = v.Addresses[0]
				}
			}
		}
		out = append(out, v)
	}
	return out
}

// outermost is the machine whose agent reads this one. A name that is not configured stands for itself.
func outermost(n *Now, name string) string {
	for {
		i := slices.IndexFunc(n.Conf.Sched.Machines, func(m sched.MachineConfig) bool { return m.Name == name })
		if i < 0 || n.Conf.Sched.Machines[i].Parent == "" {
			return name
		}
		name = n.Conf.Sched.Machines[i].Parent
	}
}

// runners lists the runners, with Use when a project is given.
func runners(n *Now, project, from string) []view.Runner {
	out := []view.Runner{}
	for _, r := range n.Conf.Sched.Runners {
		v := view.Runner{Name: r.Name, Machine: r.Machine, Labels: list(r.Labels), SSH: r.SSH, Exclusive: r.Exclusive}
		if r.Exclusive != "" {
			v.Allow = allowed(n, r)
		}
		if project != "" {
			v.Use = use(n, v, project, from)
		}
		out = append(out, v)
	}
	return out
}

// allowed lists the projects of an exclusive runner: those of the configuration, then those of dmc allow whose time has not passed.
func allowed(n *Now, r sched.RunnerConfig) (out []view.Allow) {
	for _, p := range r.Allow {
		out = append(out, view.Allow{Project: p})
	}
	for _, a := range n.Side.Allow {
		over := !a.Until.IsZero() && !a.Until.After(n.Made)
		if a.Machine == r.Machine && !over && !slices.Contains(r.Allow, a.Project) {
			out = append(out, view.Allow{Project: a.Project, Until: day(a.Until)})
		}
	}
	return out
}

// use says whether a request of the project that names no runner and no label can come to this one, and if not, why.
func use(n *Now, r view.Runner, project, from string) *view.Use {
	switch {
	case r.Exclusive != "" && !slices.ContainsFunc(r.Allow, func(a view.Allow) bool { return a.Project == project }):
		return &view.Use{Why: project + " is not approved for it"}
	case r.SSH == "" && outermost(n, from) != outermost(n, r.Machine):
		return &view.Use{Why: "it cannot be reached from " + cmp.Or(from, "there")}
	case !slices.Contains(r.Labels, "linux"): // package sched adds that label to a request that names no system
		return named(project, "--runner "+r.Name)
	case r.Exclusive != "":
		return named(project, "--need "+r.Exclusive)
	}
	return &view.Use{OK: true}
}

// named is for a runner that comes only to a request with these flags. Why says it too, for a dmc that does not know How.
func named(project, how string) *view.Use {
	return &view.Use{How: how, Why: project + " asks for it with " + how}
}

func (n *Now) block(b sched.Block) view.Block {
	v := view.Block{Kind: string(b.Kind), Machine: b.Machine, Resource: b.Resource, Need: b.Need, Job: b.Job, Left: b.Left, Ends: n.wall(b.Ends), Why: b.Why}
	switch b.Kind {
	case sched.BlockFull, sched.BlockOutside, sched.BlockSize: // here 0 is a number, elsewhere it is none
		v.Free = &b.Free
	}
	return v
}

func (n *Now) choices(id string) []view.Choice { return n.Choices(n.State.Choices(id)) }

// Choices is the public form of what package sched says about each runner. An answer gives those of a [sched.Result] this way: they are
// about a request that has become no job.
func (n *Now) Choices(list []sched.Choice) []view.Choice {
	out := []view.Choice{}
	for _, c := range list {
		v := view.Choice{Runner: c.Runner, Machine: c.Machine, Never: c.Never, Blocks: []view.Block{}, After: c.After}
		for _, b := range c.Blocks {
			v.Blocks = append(v.Blocks, n.block(b))
		}
		out = append(out, v)
	}
	return out
}
