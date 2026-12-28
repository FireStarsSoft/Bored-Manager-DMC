package read

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// Drive is one that the computer offers for jobs.
type Drive struct {
	Name   string
	Folder string // where jobs work on it
	Kind   string // see view.DriveNVMe; empty: it is looked up
	// MountedAt is where its drive was mounted when somebody chose it. Empty: that is not known.
	MountedAt string
	// Home: the folder lies in the home folder of the user. Any other one has to be on a drive of its own.
	Home bool
}

// Seen is what was found of a Drive.
type Seen struct {
	Drive
	Size, Free int64
	Gone       string // why it is not there, with paths of this computer; empty: it is
}

// kindEvery is how often the kind of a drive that stays is looked up. It changes only with the drive.
const kindEvery = time.Hour

// drives measures all that a list names. Each question to a drive has a goroutine of its own, so one that hangs costs the others nothing.
type drives struct {
	list func() []Drive
	saw  func([]Seen)              // hears of each look; nil: nobody wants to
	look func(Drive) (spot, error) // finds the folder and measures
	kind func(spot) string
	now  func() time.Time
	all  map[driveKey]*drive
	// mounts outlives this reader: another one of the same computer must not take what is left of a mount point for the drive.
	mounts *Mounts
}

type driveKey struct{ name, folder string }

// Mounts remembers at which mount point each drive of a list was seen, for as long as it stands there. All readers of a computer share one.
type Mounts struct {
	mu sync.Mutex
	at map[driveKey]string
}

// Saw notes the mount point of a folder. One above the point that is known is never better.
func (m *Mounts) Saw(name, folder, at string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := driveKey{name, folder}
	if m.at == nil {
		m.at = map[driveKey]string{}
	}
	if !above(at, m.at[key]) {
		m.at[key] = at
	}
}

func (m *Mounts) of(one Drive) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.at[driveKey{one.Name, one.Folder}]
}

// keep forgets what has left the list: whoever takes an entry out and adds it again may mean another place.
func (m *Mounts) keep(list []Drive) {
	m.mu.Lock()
	defer m.mu.Unlock()
	maps.DeleteFunc(m.at, func(key driveKey, _ string) bool {
		return !slices.ContainsFunc(list, func(d Drive) bool { return key == driveKey{d.Name, d.Folder} })
	})
}

// spot is where a folder is now.
type spot struct {
	at     string // where its file system begins: the mount point, the root of a drive letter
	due    string // Linux: a mount point at or above the folder that /etc/fstab names; empty: none
	device string // what tells the device from others; only for the lookup of its kind
	source string // Linux: what is mounted, such as /dev/sda1
	size   int64
	free   int64
}

// drive is what is known of one from the looks before.
type drive struct {
	space  question[spot]
	last   spot      // the last answer
	came   time.Time // when that came; zero: there is none, or it was that the drive is not there
	kinds  question[string]
	asked  string    // the device that kinds is about
	device string    // the one that kind is about; empty: none
	kind   string    // of device
	since  time.Time // when that was looked up
}

// question is one to a drive that may never answer. There is never more than one at a time.
type question[T any] struct {
	out  chan answer[T] // nil: no question is open
	late bool           // it did not come in time: nobody waits for it again
}

type answer[T any] struct {
	value T
	err   error
	came  time.Time
}

// recent is how old an answer about the space may be. A drive that always needs some seconds is there all the time, also when a round
// comes only every 10 seconds. One that is silent for longer is gone. With more than about 15 seconds between the rounds, a slow drive would
// come and go; the controller allows that only with a longer stale than the usual one.
const recent = 30 * time.Second

func (q *question[T]) put(now func() time.Time, f func() (T, error)) {
	if q.out != nil {
		return
	}
	out := make(chan answer[T], 1)
	go func() {
		v, err := f()
		out <- answer[T]{v, err, now()}
	}()
	q.out = out
}

// drop forgets an answer that has waited for too long. Nobody may have looked for hours.
func (q *question[T]) drop(now time.Time) {
	select {
	case a := <-q.out:
		if now.Sub(a.came) > recent {
			q.out, q.late = nil, false
		} else {
			q.out <- a
		}
	default:
	}
}

var errSilent = errors.New("it does not answer")

// take waits for the answer until over is closed. After a question that was late it only looks whether the answer is there now.
func (q *question[T]) take(over <-chan struct{}) (a answer[T], err error) {
	select {
	case a = <-q.out: // also when the time is over: another drive may have used it up
	default:
		if q.late {
			return a, errSilent
		}
		select {
		case a = <-q.out:
		case <-over:
			q.late = true
			return a, errSilent
		}
	}
	q.out, q.late = nil, false
	return a, a.err
}

// measure looks at all drives of the list. free is that of the one with the most; an error says that none is there. It names them without
// their folders: it goes to the controller.
func (d *drives) measure(ctx context.Context) (free int64, seen []Seen, err error) {
	ctx, cancel := context.WithTimeout(ctx, diskWait)
	defer cancel()
	list := d.list()
	d.mounts.keep(list)
	all := map[driveKey]*drive{}
	for _, one := range list {
		key := driveKey{one.Name, one.Folder}
		if all[key] = d.all[key]; all[key] == nil {
			all[key] = &drive{}
		}
		all[key].space.drop(d.now())
		all[key].space.put(d.now, func() (spot, error) { return d.look(one) })
	}
	var names []string
	there := false
	for _, one := range list {
		s := all[driveKey{one.Name, one.Folder}].see(ctx, d, one)
		seen, names = append(seen, s), append(names, s.Name)
		if s.Gone == "" {
			free, there = max(free, s.Free), true
		}
	}
	// One that has left the list and still owes an answer is kept: when it comes back, it must not get a second question.
	for key, old := range d.all {
		if all[key] == nil && (old.space.out != nil || old.kinds.out != nil) {
			all[key] = old
		}
	}
	d.all = all
	if d.saw != nil {
		d.saw(slices.Clone(seen))
	}
	switch {
	case len(list) == 0: // the drive with the home folder was not offered, so it does not take their place
		return 0, seen, errors.New("none of the drives in agent.toml can be used. On that computer, dmc-agent status says why")
	case !there:
		return 0, seen, fmt.Errorf("none of its drives for jobs is there: %s", strings.Join(names, ", "))
	}
	return free, seen, nil
}

func (o *drive) see(ctx context.Context, d *drives, one Drive) Seen {
	s := Seen{Drive: one}
	a, err := o.space.take(ctx.Done())
	at := a.value
	switch {
	case err == nil:
		err = right(one, d.mounts.of(one), at)
	case err != errSilent:
	case d.now().Sub(o.came) <= recent: // slow is not gone
		s.Size, s.Free, s.Kind = o.last.size, o.last.free, cmp.Or(s.Kind, o.kind)
		return s
	default:
		err = fmt.Errorf("the drive of %s does not answer. Check how it is connected", one.Folder)
	}
	if err != nil {
		o.device, o.came = "", time.Time{} // another one may be there the next time
		s.Gone = err.Error()
		return s
	}
	d.mounts.Saw(one.Name, one.Folder, at.at)
	o.last, o.came = at, a.came
	s.Size, s.Free = at.size, at.free
	if s.Kind == "" {
		s.Kind = o.look(ctx, d, at)
	}
	return s
}

// right tells whether the folder is on its drive. When nothing is mounted any more, what is left of a mount point is an ordinary folder,
// on another drive. The space there is never given as that of this one. before: the deepest mount point at which it was seen.
func right(one Drive, before string, at spot) error {
	gone := func(where, more string) error {
		return fmt.Errorf("nothing is mounted at %s, so %s lies on another drive now. Mount its drive%s", where, one.Folder, more)
	}
	switch {
	case above(at.at, one.MountedAt):
		return gone(one.MountedAt, fmt.Sprintf(". When the folder has moved on purpose, take the drive %s out of the list and add it again", one.Name))
	case above(at.at, before):
		return gone(before, ", or start the agent again when the folder has moved on purpose")
	case above(at.at, at.due):
		return gone(at.due, "")
	case at.at == "/" && !one.Home:
		return fmt.Errorf("%s lies on the drive of the system: either its own drive is not mounted, or it has none. Mount the drive, or choose a folder in your home folder", one.Folder)
	case at.size <= 0: // such as an automount without its drive
		return fmt.Errorf("%s is on something without any space. Mount its drive", one.Folder)
	}
	return nil
}

// noFolder says why a folder cannot be opened, and what to do.
func noFolder(folder string, err error) error {
	if p := (*fs.PathError)(nil); errors.As(err, &p) {
		err = p.Err // it names the folder again
	}
	step := "Check its drive"
	switch {
	case errors.Is(err, fs.ErrNotExist):
		step = "Connect or mount its drive, or make the folder again"
	case errors.Is(err, fs.ErrPermission):
		step = "The user of the agent needs the right to open it"
	}
	return fmt.Errorf("the folder %s cannot be opened: %s. %s", folder, strings.TrimSuffix(err.Error(), "."), step)
}

// above tells whether a folder lies above another one. Windows takes D: and d: for the same, and so does whoever writes agent.toml there.
func above(a, b string) bool {
	if runtime.GOOS == "windows" {
		a, b = strings.ToLower(a), strings.ToLower(b)
	}
	return a != b && strings.HasPrefix(filepath.ToSlash(b), strings.TrimSuffix(filepath.ToSlash(a), "/")+"/")
}

// look returns the kind of the device, or nothing as long as that is not known.
func (o *drive) look(ctx context.Context, d *drives, at spot) string {
	device := at.at + " " + at.device
	if o.device != device {
		o.kind, o.since = "", time.Time{}
	}
	if o.kinds.out == nil {
		if o.device == device && d.now().Sub(o.since) < kindEvery {
			return o.kind
		}
		o.asked = device
		o.kinds.put(d.now, func() (string, error) { return d.kind(at), nil })
	}
	o.device = device
	if a, err := o.kinds.take(ctx.Done()); err == nil && o.asked == device {
		o.kind, o.since = a.value, d.now()
	}
	return o.kind
}

// ---- what a device says of itself ----

// windowsKind makes the kind of what Windows says of a device: how it is connected, what it is called, and whether it takes time to find a
// track. known: it has said that.
func windowsKind(bus uint32, product string, seeks, known bool) string {
	const iSCSI, nvme, virtual, file = 9, 17, 14, 15 // of STORAGE_BUS_TYPE
	switch {
	case !known || bus == iSCSI || bus == virtual || bus == file:
		return ""
	case !seeks && bus == nvme:
		return view.DriveNVMe
	case !seeks:
		return view.DriveSSD
	case madeUp(product):
		return "" // most virtual machines say so of every drive
	}
	return view.DriveHDD
}

// madeUp tells whether the name of a device is one that a virtual machine gives.
func madeUp(product string) bool {
	product = strings.ToLower(product)
	return slices.ContainsFunc([]string{"virtual", "qemu", "vbox", "virtio"}, func(s string) bool { return strings.Contains(product, s) })
}

// sys is what is needed of the files of Linux. The tests have their own: Windows has no files with such names.
type sys struct {
	text func(path string) string   // "" when there is none
	real func(path string) string   // behind all links; "" when there is none
	list func(path string) []string // the names in a folder
}

// linuxKind makes the kind of what the kernel says of the device of a file system.
func (f sys) linuxKind(at spot) string {
	dir := f.real("/sys/dev/block/" + at.device)
	if dir == "" && strings.HasPrefix(at.source, "/dev/") { // btrfs has no device of its own, but it names one
		name := f.real(at.source)
		dir = f.real("/sys/class/block/" + name[strings.LastIndex(name, "/")+1:])
	}
	if dir == "" {
		return ""
	}
	return f.deviceKind(dir, 0)
}

// deviceKind follows a partition to its device, and what lies on several devices to all of them.
func (f sys) deviceKind(dir string, depth int) string {
	const deepest = 8 // more layers than anybody has
	if f.text(dir+"/partition") != "" {
		dir = dir[:strings.LastIndex(dir, "/")]
	}
	name := dir[strings.LastIndex(dir, "/")+1:]
	below := f.list(dir + "/slaves")
	switch {
	case strings.HasPrefix(name, "nvme"):
		return view.DriveNVMe
	case len(below) > 0 && depth < deepest:
		kind := f.deviceKind(f.real(dir+"/slaves/"+below[0]), depth+1)
		for _, b := range below[1:] {
			switch k := f.deviceKind(f.real(dir+"/slaves/"+b), depth+1); {
			case k == kind:
			case k != "" && kind != "" && k != view.DriveHDD && kind != view.DriveHDD:
				kind = view.DriveSSD // an NVMe drive is one too
			default:
				return ""
			}
		}
		return kind
	case strings.Contains(dir, "/virtual/"): // a file, a part of the memory, something in the network
		return ""
	}
	switch strings.TrimSpace(f.text(dir + "/queue/rotational")) {
	case "0":
		return view.DriveSSD
	case "1":
		if strings.HasPrefix(name, "vd") || strings.HasPrefix(name, "xvd") || f.guest() {
			return "" // most virtual machines say so of every drive
		}
		return view.DriveHDD
	}
	return ""
}

// guest tells whether this is a virtual machine.
func (f sys) guest() bool {
	for line := range strings.Lines(f.text("/proc/cpuinfo")) {
		if name, flags, _ := strings.Cut(line, ":"); strings.TrimSpace(name) == "flags" {
			return slices.Contains(strings.Fields(flags), "hypervisor")
		}
	}
	return false
}

// ---- mounts of Linux ----

// mounted finds a mount by its number in /proc/self/mountinfo.
//
//	36 35 8:1 /inside /data rw,noatime shared:1 - ext4 /dev/sda1 rw
func mounted(mountinfo, id string) (at, device, source string, ok bool) {
	for line := range strings.Lines(mountinfo) {
		before, after, _ := strings.Cut(line, " - ")
		f, s := strings.Fields(before), strings.Fields(after)
		if len(f) >= 6 && len(s) >= 2 && f[0] == id {
			return octal.Replace(f[4]), f[2], octal.Replace(s[1]), true
		}
	}
	return "", "", "", false
}

// planned returns the deepest mount point of /etc/fstab at or above a folder.
func planned(fstab, folder string) (deepest string) {
	for line := range strings.Lines(fstab) {
		f := strings.Fields(line)
		if len(f) < 2 || strings.HasPrefix(f[0], "#") {
			continue
		}
		at := octal.Replace(f[1])
		if at != "/" {
			at = strings.TrimRight(at, "/")
		}
		if strings.HasPrefix(at, "/") && (at == folder || above(at, folder)) && len(at) > len(deepest) {
			deepest = at
		}
	}
	return deepest
}

// octal undoes how the two files write what would part their fields.
var octal = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`, `\043`, "#")
