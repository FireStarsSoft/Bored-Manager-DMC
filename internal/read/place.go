package read

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"
)

// Place is a drive of this computer as somebody who chooses one sees it.
type Place struct {
	At         string // where it begins: its mount point, or the root of its letter
	ID         string // the same for two folders on one drive
	Kind       string // see view.DriveNVMe; empty: not known
	Size, Free int64
	Far        bool // it is in the network. Then the others can be empty: nobody has asked it
	Memory     bool // it is a part of the memory, and empty after a restart
}

// placeWait is how long a drive may take when somebody has named it. A disk that sleeps needs some seconds to turn.
const placeWait = 15 * time.Second

// Places lists the drives that are built in, without those that do not answer. One that can be taken out is not among them.
func Places() []Place { return placesAt(placesHere(), placeOf, diskWait) }

func placesAt(points []string, placeOf func(string) (Place, error), wait time.Duration) []Place {
	var all []chan Place
	for _, at := range points {
		out := make(chan Place, 1)
		all = append(all, out)
		go func() {
			p, err := placeOf(at)
			if err != nil || p.Far || p.Size <= 0 {
				p = Place{}
			}
			out <- p
		}()
	}
	var list []Place
	take := func(p Place) {
		if p.At != "" {
			list = append(list, p)
		}
	}
	over, stop := context.WithTimeout(context.Background(), wait)
	defer stop()
	for _, out := range all {
		select {
		case p := <-out: // also when the time is over: another drive may have used it up
			take(p)
		default:
			select {
			case p := <-out:
				take(p)
			case <-over.Done():
			}
		}
	}
	return list
}

// PlaceOf finds the drive of a folder. The error is one of fs.ErrNotExist when there is no such folder or no such drive.
func PlaceOf(folder string) (Place, error) { return placeSoon(folder, placeOf, placeWait) }

func placeSoon(folder string, placeOf func(string) (Place, error), wait time.Duration) (Place, error) {
	var q question[Place]
	q.put(time.Now, func() (Place, error) { return placeOf(folder) })
	ctx, stop := context.WithTimeout(context.Background(), wait)
	defer stop()
	a, err := q.take(ctx.Done())
	return a.value, err
}

// Look measures drives once, as an agent does that has just begun.
func Look(list []Drive) []Seen {
	d := newDrives(Options{Drives: func() []Drive { return list }}, lookHere, kindHere)
	_, seen, _ := d.measure(context.Background()) // each of them says what is wrong with it
	return seen
}

// ---- what is mounted on Linux ----

// mount is a line of /proc/self/mountinfo.
type mount struct {
	at, source, system string
	bare               string // the numbers of the device
	write              bool
}

// mounts reads all of them. What was mounted last at a point hides what was there before.
func mounts(mountinfo string) (list []mount) {
	for line := range strings.Lines(mountinfo) {
		before, after, _ := strings.Cut(line, " - ")
		f, s := strings.Fields(before), strings.Fields(after)
		if len(f) < 6 || len(s) < 2 {
			continue
		}
		m := mount{at: octal.Replace(f[4]), bare: f[2], system: s[0], source: octal.Replace(s[1])}
		fixed := func(options string) bool { return slices.Contains(strings.Split(options, ","), "ro") }
		m.write = !fixed(f[5]) && (len(s) < 3 || !fixed(s[2])) // that of the mount, and that of the file system
		list = append(slices.DeleteFunc(list, func(o mount) bool { return o.at == m.at }), m)
	}
	return list
}

// id is the same for all mounts of one device.
func (m mount) id() string {
	if strings.HasPrefix(m.source, "/dev/") {
		return m.source
	}
	return cmp.Or(m.bare, m.at)
}

// far tells whether it is in the network.
func (m mount) far() bool {
	switch m.system {
	case "nfs", "nfs4", "cifs", "smb3", "smbfs", "ncpfs", "9p", "afs", "ceph", "glusterfs", "lustre", "davfs", "fuse.sshfs", "fuse.rclone", "fuse.glusterfs", "fuse.davfs2", "fuse.s3fs", "fuse.ceph":
		return true
	}
	return strings.HasPrefix(m.source, "//")
}

func (m mount) memory() bool { return m.system == "tmpfs" || m.system == "ramfs" }

// builtIn returns the mount points of the disks that are always there, one for each device. Desktops mount what is plugged in under the
// last two folders.
func builtIn(list []mount) (points []string) {
	seen := map[string]bool{}
	for _, m := range list {
		if !strings.HasPrefix(m.source, "/dev/") || !m.write || m.far() || seen[m.id()] ||
			slices.ContainsFunc([]string{"/boot", "/media", "/run/media"}, func(no string) bool { return m.at == no || above(no, m.at) }) {
			continue
		}
		seen[m.id()] = true
		points = append(points, m.at)
	}
	return points
}
