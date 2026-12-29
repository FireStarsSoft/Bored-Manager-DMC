package read

import (
	"context"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// linux reads the kernel that this program runs on. The tests give another root and run it on every system.
type linux struct {
	o      Options
	root   string // before each path; "" for the real one
	disk   disk
	drives *drives // nil: there is only disk
	now    func() time.Time
	docker *docker
	meter  meter
}

func (l *linux) Read(ctx context.Context, fresh bool) (Round, error) {
	if err := ctx.Err(); err != nil {
		return Round{}, err
	}
	r, err := l.round(ctx)
	if err != nil {
		if err != ErrFirst {
			l.meter = meter{}
		}
		return Round{}, err
	}
	if l.docker.name(ctx, &r, l.now(), fresh); ctx.Err() != nil {
		return Round{}, ctx.Err()
	}
	return r, nil
}

func (l *linux) round(ctx context.Context) (Round, error) {
	k, err := linuxKernel(l.text)
	if err != nil {
		return Round{}, err
	}
	if err = k.room(ctx, &l.disk, l.drives); err != nil {
		return Round{}, err
	}
	if l.o.Temp {
		k.temp = l.temp()
	}
	now := l.now()
	k.containers = l.groups(func(p string) string {
		id := strings.TrimSuffix(strings.TrimPrefix(path.Base(p), "docker-"), ".scope")
		if !isID(id) {
			return ""
		}
		return id
	}, l.glob("/sys/fs/cgroup/system.slice/docker-*.scope"), l.glob("/sys/fs/cgroup/docker/*")) // the two drivers of Docker
	var units []string
	for _, top := range append(l.glob("/sys/fs/cgroup/user.slice/user-*.slice/user@*.service"), "/sys/fs/cgroup/system.slice") {
		units = append(units, l.units(top)...)
	}
	k.units = l.groups(func(p string) string { return p }, units)
	return l.meter.round(k, now)
}

func (l *linux) Limit(ctx context.Context, id string, to view.Amount) error {
	return l.docker.limit(ctx, id, to)
}

func (l *linux) Killed(ctx context.Context, id string) bool { return l.docker.killed(ctx, id) }

func (l *linux) Close() error { return nil }

func (l *linux) text(p string) string {
	b, err := os.ReadFile(l.root + p)
	if err != nil {
		return "" // whoever needs it says so
	}
	return string(b)
}

// glob returns paths without the root.
func (l *linux) glob(pattern string) []string {
	found, _ := filepath.Glob(l.root + pattern) // only a wrong pattern is an error
	for i, p := range found {
		found[i] = strings.TrimPrefix(filepath.ToSlash(p), filepath.ToSlash(l.root))
	}
	return found
}

// groups reads cgroups under the name that key makes from the path. "" leaves one out.
func (l *linux) groups(key func(path string) string, lists ...[]string) map[string]group {
	m := map[string]group{}
	for _, p := range slices.Concat(lists...) {
		name := key(p)
		if name == "" {
			continue
		}
		if g, ok := linuxGroup(func(file string) string { return l.text(p + "/" + file) }); ok {
			m[name] = g
		}
	}
	return m
}

// units finds the units of dmc in which something runs. Only slices have other units in them. The holder of a command of dmc run --there has
// that in a group beside its own, and can be there for longer: then nothing of the job runs any more.
func (l *linux) units(top string) []string {
	var found []string
	filepath.WalkDir(l.root+top, func(p string, d fs.DirEntry, err error) error {
		p = strings.TrimPrefix(filepath.ToSlash(p), filepath.ToSlash(l.root))
		if err != nil || p == top {
			return nil // it has gone meanwhile, or there is none
		}
		if !d.IsDir() {
			return nil
		}
		name := d.Name()
		if strings.HasPrefix(name, "dmc-") && (strings.HasSuffix(name, ".service") || strings.HasSuffix(name, ".scope")) &&
			fields(l.text(p + "/cgroup.events"))["populated"] == 1 && !l.over(p) {
			found = append(found, p)
		}
		if !strings.HasSuffix(name, ".slice") {
			return fs.SkipDir
		}
		return nil
	})
	return found
}

// over tells whether only the holder is left in a unit. Its command can still work outside of that: package agent adds what its holder says.
func (l *linux) over(unit string) bool {
	job := l.text(unit + "/job/cgroup.events")
	return job != "" && l.text(unit+"/hold/cgroup.events") != "" && fields(job)["populated"] == 0
}

// temp returns the highest temperature of the processor, or 0 when nothing says it.
func (l *linux) temp() float64 {
	highest := func(files []string) float64 {
		t := 0.0
		for _, f := range files {
			// Sensors that are not connected give numbers that cannot be.
			if c := float64(number(strings.TrimSpace(l.text(f)))) / 1000; c < 150 {
				t = max(t, c)
			}
		}
		return t
	}
	var files []string
	for _, chip := range l.glob("/sys/class/hwmon/*") {
		switch strings.TrimSpace(l.text(chip + "/name")) {
		case "coretemp", "k10temp", "cpu_thermal", "zenpower":
			files = append(files, l.glob(chip+"/temp*_input")...)
		}
	}
	if t := highest(files); t > 0 {
		return t
	}
	return highest(l.glob("/sys/class/thermal/thermal_zone*/temp"))
}
