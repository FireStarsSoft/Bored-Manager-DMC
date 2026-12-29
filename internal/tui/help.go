package tui

import (
	"fmt"
	"time"
)

// help is the page of words. Its times are those of the configuration of the controller.
func (m Model) help(width int) [][]Span {
	idle := span(limit(m.Data, "idle", 15*time.Minute))
	parked := span(limit(m.Data, "keep_parked", 24*time.Hour))
	ahead := int(limit(m.Data, "head_start", time.Hour) / time.Minute)
	var rows [][]Span
	about := func(what, text string) { rows = append(rows, fact(width, 18, what, say(Text, text))...) }
	head := func(name string) { rows = append(rows, title(width, name)) }

	head("What the Words Mean")
	about("Machine", "Its ID and its name. Commands take either")
	about("Ping", "The time to its agent and back. Lost: nothing comes from its agent. Here: the controller runs on it")
	about("↑ ↓ Mbit/s", fmt.Sprintf("How fast dmc gets bytes to the controller and back. ?: not known, or measured more than %d h ago", speedShown/time.Hour))
	about("Job", "One piece of work. The controller gives its ID; the job states its name and description")
	about("Seat", "The CPU and RAM that a job holds until its work has ended")
	about(unitCPU, "One thread is one logical processor. Used CPU is counted the same way: 2.5 is two and a half threads")
	about(unitCommit, "The memory that Windows has promised to programs. It can run out while RAM is still free")
	about(unitDisk, "The room on the drive that has the most. What is used counts as other load, whoever wrote it")
	about("Drive", "A disk that a machine offers to jobs. A job asks for a kind or a name, or gets the first that fits")
	about(parts[0].char+" "+parts[0].name, "Never given to a job, so the machine stays usable")
	about(parts[1].char+" "+parts[1].name, "Used by programs that have no seat")
	about(parts[2].char+" "+parts[2].name, "What the jobs asked for, even while they use less")
	about(parts[free].char+" "+parts[free].name, "What is left for new jobs")
	if m.Data != nil {
		for _, v := range m.Data.Machines {
			if v.Parent != "" {
				about(v.Name, "Linux inside "+v.Parent+". A job there takes room from both")
			}
		}
	}
	about("!", fmt.Sprintf("Important: queued as if it had asked %d min earlier. One may wait per project", ahead))
	about("Parked", "No command waits for the job. It keeps its place for at most "+parked+" and lets others pass")
	about("Cut Off", "Nobody is connected to a job started with --there. It runs on for 30 min, or as its machine is set")
	about("Suspended", "Cut off for longer. It stands still, keeps its seat and goes on after dmc attach. After 24 h it ends")
	rows = append(rows, nil)

	head("How a Job Can End")
	about("Finished, Failed", "The command ended with exit code 0, or with another one")
	about("Idle", "No command and no work was seen for "+idle)
	about("Never Started", "It got a seat, but no work was seen for "+idle)
	about("Lost", "Its machine restarted. Look at what it left behind; nothing is started again by itself")
	about("Expired", "It was parked for "+parked+", or was a job of CI and made room for a newer one")
	about("Cancelled", "Taken out of the queue with dmc cancel")
	about("Dropped", "Removed with dmc drop")
	rows = append(rows, nil)

	head("Keys")
	about("Tab ↑ ↓", "The next list, and up and down in it. Enter opens the machine or job marked with >")
	about("Shift+Tab", "The list before")
	about("PgUp PgDn", "Further up or down, where not everything fits")
	about("← →", "On the page of a machine: a shorter or a longer time")
	about("+ −", "Refresh faster or slower, from every 100 ms to every 30000 ms")
	about("Esc q", "Back to the Overview, and the end of the screen")
	return append(rows, flow(width, say(Dim, "This screen only shows. Changes go through commands: dmc --help. History: dmc history"))...)
}
