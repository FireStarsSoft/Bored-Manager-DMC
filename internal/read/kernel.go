package read

import (
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// The files of a Linux kernel. Its own reader opens them, and the loop inside WSL prints them: both are understood here.
const (
	fileStat = "/proc/stat"
	fileMem  = "/proc/meminfo"
	fileBoot = "/proc/sys/kernel/random/boot_id"
)

// kernel is what one look gives. What only means something over time is counted from the start of the kernel, or of the cgroup.
type kernel struct {
	boot       string
	busy, all  int64 // of all threads together, in the unit of the system
	total      view.Level
	used       view.Level // without CPU
	disk, size int64      // free, and how large it is; size only without drives
	drives     []Seen
	temp       float64
	containers map[string]group // by whole ID
	units      map[string]group // by path: a user and the system may have one of the same name
}

// group is what one look at a cgroup gives.
type group struct {
	cpu   int64 // microseconds since it was made
	mem   int64
	limit view.Amount
	oom   int64
	whole bool // the use of memory and both limits were there to read
}

// linuxKernel reads what is not about single cgroups. text gives a file, or "" when there is none.
func linuxKernel(text func(path string) string) (kernel, error) {
	k := kernel{boot: strings.TrimSpace(text(fileBoot))}
	if k.boot == "" {
		return k, errors.New("cannot read " + fileBoot)
	}
	threads := int64(0)
	for line := range strings.Lines(text(fileStat)) {
		f := strings.Fields(line)
		switch {
		case len(f) == 0 || !strings.HasPrefix(f[0], "cpu"):
		case f[0] != "cpu":
			threads++
		case len(f) < 6:
			return k, errors.New("cannot understand " + fileStat)
		default:
			// user nice system idle iowait irq softirq steal, and then guest, which is a part of user already.
			for i, s := range f[1:min(len(f), 9)] {
				n := number(s)
				k.all += n
				if i != 3 && i != 4 {
					k.busy += n
				}
			}
		}
	}
	if threads == 0 || k.all == 0 {
		return k, errors.New("cannot understand " + fileStat)
	}
	k.total.CPU = threads * 1000
	mem := fields(text(fileMem))
	total := mem["MemTotal:"]
	free, ok := mem["MemAvailable:"]
	if !ok || total == 0 {
		return k, errors.New("cannot understand " + fileMem)
	}
	k.total.Mem = total << 10
	k.used.Mem = max(0, total-free) << 10
	return k, nil
}

// linuxGroup reads one cgroup. It may go away in the middle: what is missing counts as nothing, and then it is not whole. false: it
// is none.
func linuxGroup(text func(name string) string) (group, bool) {
	cpu, ok := fields(text("cpu.stat"))["usage_usec"]
	if !ok {
		return group{}, false
	}
	stat := fields(text("memory.stat"))
	current, memMax, cpuMax := text("memory.current"), text("memory.max"), text("cpu.max")
	g := group{cpu: cpu, oom: fields(text("memory.events"))["oom_kill"], whole: current != "" && memMax != "" && cpuMax != ""}
	// The pages of files and the slab that can be given back are not needed. MemAvailable counts both as free, so the load outside
	// of the jobs stays right when a job is taken off.
	g.mem = max(0, number(strings.TrimSpace(current))-stat["inactive_file"]-stat["active_file"]-stat["slab_reclaimable"])
	g.limit.Mem = number(strings.TrimSpace(memMax)) // "max" is no number and gives 0
	if f := strings.Fields(cpuMax); len(f) == 2 {
		if period := number(f[1]); period > 0 {
			g.limit.CPU = int64(math.Round(float64(number(f[0])) * 1000 / float64(period)))
		}
	}
	return g, true
}

// fields reads lines of a name and a number.
func fields(text string) map[string]int64 {
	m := map[string]int64{}
	for line := range strings.Lines(text) {
		if f := strings.Fields(line); len(f) >= 2 {
			m[f[0]] = number(f[1])
		}
	}
	return m
}

// number reads a count of the kernel. What is none gives 0.
func number(s string) int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// isID tells whether a name is the whole ID of a container.
func isID(s string) bool {
	return len(s) == 64 && strings.Trim(s, "0123456789abcdef") == ""
}
