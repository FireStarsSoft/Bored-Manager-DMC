package read

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// shelf has drives that are there, are gone or hang, as the test says. All of it runs inside a bubble of synctest.
type shelf struct {
	drives
	mu     sync.Mutex // every question has a goroutine
	names  []Drive
	spots  map[string]spot // by folder; none: there is no folder
	hangs  map[string]chan struct{}
	asked  map[string]int
	kinds  map[string]string // by device
	kindly chan struct{}     // the kind comes only when this is closed
	looks  int               // for a kind
	heard  [][]Seen
}

func newShelf(names ...string) *shelf {
	s := &shelf{spots: map[string]spot{}, hangs: map[string]chan struct{}{}, asked: map[string]int{}, kinds: map[string]string{}}
	for i, n := range names {
		s.names = append(s.names, Drive{Name: n, Folder: "/" + n + "/jobs"})
		s.spots["/"+n+"/jobs"] = spot{at: "/" + n, device: n, size: 100, free: int64(10 * (i + 1))}
		s.kinds[n] = "ssd"
	}
	s.drives = drives{
		mounts: &Mounts{},
		list:   func() []Drive { return s.names },
		saw:    func(l []Seen) { s.heard = append(s.heard, l) },
		now:    time.Now,
		look: func(d Drive) (spot, error) {
			s.mu.Lock()
			s.asked[d.Name]++
			hang := s.hangs[d.Name]
			s.mu.Unlock()
			if hang != nil {
				<-hang
			}
			at, ok := s.spots[d.Folder]
			if !ok {
				return at, errors.New("there is no folder " + d.Folder)
			}
			return at, nil
		},
		kind: func(at spot) string {
			s.mu.Lock()
			s.looks++
			kind := s.kinds[at.device]
			s.mu.Unlock()
			if s.kindly != nil {
				<-s.kindly
			}
			return kind
		},
	}
	return s
}

// looked is how often the kind of a drive was looked up.
func (s *shelf) looked() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.looks
}

// says is what a look finds, in short: the free space of the machine, and of each drive the name, the kind and the numbers.
func (s *shelf) says(t *testing.T) string {
	t.Helper()
	free, seen, err := s.measure(t.Context())
	if !slices.Equal(s.heard[len(s.heard)-1], seen) {
		t.Errorf("found %+v, and told %+v", seen, s.heard)
	}
	text := fmt.Sprint(free)
	for _, d := range seen {
		text += fmt.Sprintf(" %s:%s", d.Name, d.Kind)
		if d.Gone == "" {
			text += fmt.Sprintf(":%d/%d", d.Free, d.Size)
		} else if d.Size != 0 || d.Free != 0 {
			t.Errorf("%s is gone, and has %d of %d", d.Name, d.Free, d.Size)
		}
	}
	if err != nil {
		text += "; " + err.Error()
	}
	return text
}

func TestDrivesComeAndGo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newShelf("d", "e")
		want := func(what, want string) {
			t.Helper()
			if got := s.says(t); got != want {
				t.Errorf("%s: got  %s\nwant %s", what, got, want)
			}
		}
		want("both", "20 d:ssd:10/100 e:ssd:20/100")
		e := s.spots["/e/jobs"]
		delete(s.spots, "/e/jobs")
		want("the one with more is gone", "10 d:ssd:10/100 e:")
		if why := s.heard[len(s.heard)-1][1].Gone; !strings.Contains(why, "/e/jobs") {
			t.Errorf("this computer is not told where: %q", why)
		}
		d := s.spots["/d/jobs"]
		delete(s.spots, "/d/jobs")
		want("none is there", "0 d: e:; none of its drives for jobs is there: d, e") // without the folders: the controller hears this
		s.spots["/e/jobs"] = e
		want("one is back", "20 d: e:ssd:20/100")
		s.spots["/d/jobs"] = d

		s.names = append(s.names, Drive{Name: "f", Folder: "/f/jobs", Kind: "hdd"})
		s.spots["/f/jobs"] = spot{at: "/f", device: "f", size: 100, free: 0}
		want("one more, which is full", "20 d:ssd:10/100 e:ssd:20/100 f:hdd:0/100")
		s.names = s.names[1:]
		want("one less, and in the order of the list", "20 e:ssd:20/100 f:hdd:0/100")
		s.names = s.names[1:]
		want("a full one is there", "0 f:hdd:0/100")
		s.names = s.names[1:]
		want("entries, and none can be used", "0; none of the drives in agent.toml can be used. On that computer, dmc-agent status says why")
	})
}

// A drive that hangs costs the others nothing but one wait, and never gets a second question.
func TestADriveThatHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newShelf("d", "e", "f")
		hang := make(chan struct{})
		s.hangs["d"] = hang
		for i, waits := range []time.Duration{diskWait, 0, 0} {
			begin := time.Now()
			if got := s.says(t); i > 0 && got != "30 d: e:ssd:20/100 f:ssd:30/100" || !strings.HasPrefix(got, "30 d: e:") {
				t.Errorf("round %d: %s", i, got)
			}
			if took := time.Since(begin); took != waits {
				t.Errorf("round %d took %s, want %s", i, took, waits)
			}
			synctest.Wait() // until the next round, what does not hang has answered
		}
		all := s.names
		s.names = all[1:]
		s.says(t)
		s.names = all
		s.says(t)
		if s.asked["d"] != 1 {
			t.Errorf("it was asked %d times", s.asked["d"])
		}
		delete(s.hangs, "d")
		close(hang)
		synctest.Wait()
		s.says(t)
		if got := s.says(t); got != "30 d:ssd:10/100 e:ssd:20/100 f:ssd:30/100" {
			t.Errorf("it answers again: %s", got)
		}

		hang = make(chan struct{})
		defer close(hang)
		s.hangs = map[string]chan struct{}{"d": hang, "e": hang, "f": hang}
		if got := s.says(t); got != "30 d:ssd:10/100 e:ssd:20/100 f:ssd:30/100" {
			t.Errorf("all have been silent only once: %s", got)
		}
		time.Sleep(recent) // the same question is still open
		begin := time.Now()
		if got := s.says(t); got != "0 d: e: f:; none of its drives for jobs is there: d, e, f" || time.Since(begin) != 0 {
			t.Errorf("all hang: %s, after %s", got, time.Since(begin))
		}
		if why := s.heard[len(s.heard)-1][0].Gone; !strings.Contains(why, "/d/jobs does not answer. Check") {
			t.Errorf("this computer is not told what to do: %q", why)
		}
		ctx, stop := context.WithCancel(t.Context())
		stop()
		if _, _, err := s.measure(ctx); err == nil {
			t.Error("no error at the end")
		}
	})
}

// A drive that always answers, but later than a round waits, is there all the time.
func TestASlowDrive(t *testing.T) {
	for _, c := range []struct{ every, takes time.Duration }{{time.Second, 3 * time.Second}, {5 * time.Second, 3 * time.Second}, {12 * time.Second, 5 * time.Second}} {
		synctest.Test(t, func(t *testing.T) {
			s := newShelf("d", "e")
			look := s.look
			s.look = func(d Drive) (spot, error) {
				if d.Name == "d" {
					time.Sleep(c.takes)
				}
				return look(d)
			}
			begin := time.Now()
			for i := range 40 {
				got := s.says(t)
				if time.Since(begin) > c.every+c.takes+diskWait && got != "20 d:ssd:10/100 e:ssd:20/100" {
					t.Errorf("every %s, round %d: %s", c.every, i, got)
				}
				time.Sleep(c.every)
			}
			time.Sleep(c.takes)
		})
	}
}

// Nobody has looked for hours, and the answer from then still waits.
func TestAnOldAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newShelf("d")
		hang := make(chan struct{})
		s.says(t)
		s.hangs["d"] = hang
		s.says(t)
		close(hang)
		synctest.Wait()
		time.Sleep(6 * time.Hour)
		s.mu.Lock()
		delete(s.hangs, "d")
		s.mu.Unlock()
		s.spots["/d/jobs"] = spot{at: "/d", device: "d", size: 100, free: 1}
		if got := s.says(t); got != "1 d:ssd:1/100" {
			t.Errorf("the first look: %s", got)
		}

		// The numbers from then are no better when it is silent now.
		time.Sleep(6 * time.Hour)
		hang = make(chan struct{})
		defer close(hang)
		s.hangs["d"] = hang
		if got := s.says(t); !strings.HasPrefix(got, "0 d:;") {
			t.Errorf("silent after hours: %s", got)
		}
	})
}

// Silence keeps only what the last answer said, and only for as long as that is recent.
func TestSilenceAfterAnAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newShelf("d")
		hang := make(chan struct{})
		s.says(t)
		at := s.spots["/d/jobs"]
		delete(s.spots, "/d/jobs")
		s.says(t)
		s.hangs["d"] = hang
		if got := s.says(t); !strings.HasPrefix(got, "0 d:;") {
			t.Errorf("gone, and then silent: %s", got)
		}

		s.spots["/d/jobs"] = at
		close(hang)
		synctest.Wait()
		time.Sleep(20 * time.Second)
		s.mu.Lock()
		hang = make(chan struct{})
		defer close(hang)
		s.hangs["d"] = hang
		s.mu.Unlock()
		if got := s.says(t); got != "10 d:ssd:10/100" {
			t.Errorf("an answer of 20 seconds ago: %s", got)
		}
		if got := s.says(t); got != "10 d:ssd:10/100" {
			t.Errorf("silent for a moment: %s", got)
		}
		time.Sleep(10 * time.Second) // counted from when it came, not from when it was taken
		if got := s.says(t); !strings.HasPrefix(got, "0 d:;") {
			t.Errorf("silent for more than 30 seconds: %s", got)
		}
	})
}

// A line that starts again and the status without a connection have readers of their own. None of them forgets a mount.
func TestTwoReadersOneAfterTheOther(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first, second := newShelf("d", "e"), newShelf("d", "e")
		second.mounts = first.mounts
		first.says(t)
		left := spot{at: "/", device: "system", size: 9000, free: 9000}
		for _, s := range []*shelf{first, second} {
			s.names[0].Home = true // else a folder on the drive of the system is refused in any case
			s.spots["/d/jobs"] = left
			if got := s.says(t); got != "20 d: e:ssd:20/100" {
				t.Errorf("without its mount: %s", got)
			}
		}
		// Whoever takes the entry out and adds it again means the place as it is now.
		all := second.names
		second.names = all[1:]
		second.says(t)
		second.names = all
		if got := second.says(t); got != "9000 d::9000/9000 e:ssd:20/100" {
			t.Errorf("added again: %s", got)
		}
	})
}

func TestTheKindIsLookedUpRarely(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newShelf("d")
		want := func(what, want string, looks int) {
			t.Helper()
			if got := s.says(t); !strings.HasPrefix(got, want) || s.looked() != looks {
				t.Errorf("%s: %s after %d looks, want %s after %d", what, got, s.looked(), want, looks)
			}
		}
		for range 100 {
			want("the same drive", "10 d:ssd:", 1)
			time.Sleep(time.Second)
		}
		time.Sleep(kindEvery)
		want("an hour later", "10 d:ssd:", 2)
		at := s.spots["/d/jobs"]
		at.device, s.kinds["new"] = "new", "hdd"
		s.spots["/d/jobs"] = at
		want("another device in its place", "10 d:hdd:", 3)
		delete(s.spots, "/d/jobs")
		want("gone", "0 d:;", 3)
		s.kinds["new"] = "nvme"
		s.spots["/d/jobs"] = at
		want("it was away", "10 d:nvme:", 4)

		s.names[0].Kind = "ssd"
		want("what is written wins", "10 d:ssd:", 4)
		s.names[0].Kind = ""
		want("and is not written any more", "10 d:nvme:", 4)

		// It does not answer: not known, and its space is there all the same.
		s.kindly = make(chan struct{})
		at.device, s.kinds["slow"] = "slow", "hdd"
		s.spots["/d/jobs"] = at
		begin := time.Now()
		for range 3 {
			want("the kind does not come", "10 d::10/100", 5)
		}
		if took := time.Since(begin); took != diskWait {
			t.Errorf("three rounds took %s", took)
		}
		at.device, s.kinds["last"] = "last", "ssd" // what comes now is about the one before
		s.spots["/d/jobs"] = at
		close(s.kindly)
		synctest.Wait()
		want("the answer about another one", "10 d::10/100", 5)
		want("now it is right", "10 d:ssd:", 6)
	})
}

// What is left of a mount point is an ordinary folder on another drive.
func TestTheSpaceOfAnotherDrive(t *testing.T) {
	const big = 1000
	for _, c := range []struct {
		what   string
		folder string
		home   bool
		before string // where it was seen
		now    spot
		want   string // a part of why it is gone; empty: it is there
	}{
		{"its mount", "/data/dmc-jobs", false, "", spot{at: "/data", size: big}, ""},
		{"still", "/data/dmc-jobs", false, "/data", spot{at: "/data", device: "8:2", size: big}, ""}, // it may come back as another device
		{"the mount itself", "/data", false, "", spot{at: "/data", size: big}, ""},
		{"taken away, and a folder is left", "/data", false, "/data", spot{at: "/", size: big}, "nothing is mounted at /data"},
		{"taken away inside another mount", "/mnt/a/b", false, "/mnt/a/b", spot{at: "/mnt/a", size: big}, "nothing is mounted at /mnt/a/b"},
		{"taken away inside the home folder", "/users/anna/usb", true, "/users/anna/usb", spot{at: "/users", size: big}, "nothing is mounted at /users/anna/usb"},
		{"not mounted yet, and planned", "/users/anna/usb", true, "", spot{at: "/", due: "/users/anna/usb", size: big}, "nothing is mounted at /users/anna/usb"},
		{"planned and mounted", "/data/dmc-jobs", false, "", spot{at: "/data", due: "/data", size: big}, ""},
		{"mounted deeper than planned", "/data/x/y", false, "", spot{at: "/data/x", due: "/data", size: big}, ""},
		{"not mounted yet, and nobody knows of it", "/data/dmc-jobs", false, "", spot{at: "/", size: big}, "drive of the system"},
		{"the home folder on the system", "/users/anna", true, "", spot{at: "/", due: "/", size: big}, ""},
		{"a name that only begins the same", "/data2/x", false, "/data", spot{at: "/data2", size: big}, ""},
		{"an automount without its drive", "/data", false, "", spot{at: "/data"}, "without any space"},
	} {
		err := right(Drive{Name: "x", Folder: c.folder, Home: c.home}, c.before, c.now)
		if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.what, err, c.want)
		} else if err != nil && !strings.Contains(err.Error(), ". Mount ") {
			t.Errorf("%s: it does not say what to do: %v", c.what, err)
		}
	}
	synctest.Test(t, func(t *testing.T) { // over several rounds
		s := newShelf("d", "e")
		s.names[0].Folder = "/d"
		s.spots["/d"] = s.spots["/d/jobs"]
		s.says(t)
		s.spots["/d"] = spot{at: "/", device: "system", size: 9000, free: 9000}
		for range 2 {
			if got := s.says(t); got != "20 d: e:ssd:20/100" {
				t.Errorf("without its mount: %s", got)
			}
		}
		s.spots["/d"] = spot{at: "/d", device: "d", size: 100, free: 15}
		if got := s.says(t); got != "20 d:ssd:15/100 e:ssd:20/100" {
			t.Errorf("mounted again: %s", got)
		}
	})
}

func TestMountsOfLinux(t *testing.T) {
	const info = "22 1 8:1 / / rw,relatime shared:1 - ext4 /dev/sda1 rw\n" +
		"36 22 8:17 / /my\\040data rw,noatime master:1 shared:7 - ext4 /dev/sdb1 rw\n" +
		"40 22 0:45 /@home /home rw - btrfs /dev/mapper/a\\040b rw\n" + "41 22 0:46 bad\n"
	for id, want := range map[string]string{"22": "/ 8:1 /dev/sda1 true", "36": "/my data 8:17 /dev/sdb1 true", "40": "/home 0:45 /dev/mapper/a b true", "41": "   false", "3": "   false", "": "   false"} {
		at, device, source, ok := mounted(info, id)
		if got := fmt.Sprintf("%s %s %s %v", at, device, source, ok); got != want {
			t.Errorf("mount %q: %s, want %s", id, got, want)
		}
	}
	const fstab = "# /data is no line\n#UUID=1 /old ext4 defaults 0 1\nUUID=2 / ext4 defaults 0 1\nUUID=3 /data/ ext4 noauto 0 2\n/dev/sdc1 /data/in\\040side xfs defaults\nUUID=4 none swap sw 0 0\nshort\n\n"
	for folder, want := range map[string]string{"/x": "/", "/data": "/data", "/data/x": "/data", "/data2/x": "/", "/data/in side/x/y": "/data/in side", "/old": "/"} {
		if got := planned(fstab, folder); got != want {
			t.Errorf("%s: %q, want %q", folder, got, want)
		}
	}
	if got := planned("", "/data"); got != "" {
		t.Errorf("without the file: %q", got)
	}
}

func TestTheKindOnWindows(t *testing.T) {
	const scsi, sata, usb, raid, sas = 1, 11, 7, 8, 10
	for _, c := range []struct {
		what         string
		bus          uint32
		product      string
		seeks, known bool
		want         string
	}{
		{"NVMe", 17, "Example 990", false, true, "nvme"},
		{"SSD", sata, "Example 870", false, true, "ssd"},
		{"an SSD behind a controller", raid, "Example Volume", false, true, "ssd"},
		{"HDD", sata, "Example 16TB", true, true, "hdd"},
		{"HDD in a case", usb, "Example Desktop", true, true, "hdd"},
		{"it does not answer", usb, "Example Card Reader", false, false, ""},
		{"NVMe that does not answer", 17, "Example 990", false, false, ""},
		{"a file that is mounted as a drive", 15, "Msft Virtual Disk", false, true, ""},
		{"a virtual drive", 14, "Example", true, true, ""},
		{"a drive in the network", 9, "Example Target", true, true, ""},
		{"spins, says a virtual machine", sas, "Msft Virtual Disk", true, true, ""},
		{"spins, says another one", scsi, "QEMU HARDDISK", true, true, ""},
	} {
		if got := windowsKind(c.bus, c.product, c.seeks, c.known); got != c.want {
			t.Errorf("%s: %q, want %q", c.what, got, c.want)
		}
	}
}

func TestTheKindOnLinux(t *testing.T) {
	files := map[string]string{}
	links := map[string]string{}
	// disk adds a device, with a first partition when that has a number.
	disk := func(number, partition, path, rotational string) {
		name := path[strings.LastIndex(path, "/")+1:]
		links["/sys/dev/block/"+number], links["/sys/class/block/"+name] = path, path
		files[path+"/queue/rotational"] = rotational + "\n"
		if partition != "" {
			p := path + "/" + name + "1"
			links["/sys/dev/block/"+partition], links["/sys/class/block/"+name+"1"], files[p+"/partition"] = p, p, "1\n"
		}
	}
	on := func(upper string, lower ...string) {
		for _, l := range lower {
			name := l[strings.LastIndex(l, "/")+1:]
			links[upper+"/slaves/"+name] = l
		}
	}
	const pci, virtual = "/sys/devices/pci0000:00/", "/sys/devices/virtual/block/"
	disk("259:0", "259:1", pci+"0000:01:00.0/nvme/nvme0/nvme0n1", "0")
	disk("259:4", "", "/sys/devices/virtual/nvme-subsystem/nvme-subsys0/nvme1n1", "0")
	disk("8:0", "8:1", pci+"ata1/block/sda", "0")
	disk("8:16", "8:17", pci+"ata2/block/sdb", "1")
	disk("252:0", "252:1", pci+"virtio1/block/vda", "1")
	disk("252:16", "", pci+"virtio2/block/vdb", "0")
	disk("7:0", "", virtual+"loop0", "1")
	disk("8:32", "", pci+"ata3/block/sdc", "") // it does not say
	for i, below := range [][]string{
		{pci + "ata2/block/sdb/sdb1"}, // 253:0, encrypted
		{virtual + "dm-0"},            // 253:1, a volume on that
		{pci + "0000:01:00.0/nvme/nvme0/nvme0n1", pci + "ata1/block/sda/sda1"},        // 253:2
		{pci + "ata1/block/sda", pci + "ata2/block/sdb"},                              // 253:3
		{pci + "0000:01:00.0/nvme/nvme0/nvme0n1", virtual + "loop0"},                  // 253:4
		{"/sys/devices/virtual/nvme-subsystem/nvme-subsys0/nvme1n1", pci + "nvme0n1"}, // 253:5
	} {
		path := fmt.Sprintf("%sdm-%d", virtual, i)
		disk(fmt.Sprintf("253:%d", i), "", path, "0")
		on(path, below...)
	}
	links["/dev/sda1"], links["/dev/mapper/store"] = "/dev/sda1", "/dev/dm-1"
	f := sys{text: func(p string) string { return files[p] }, real: func(p string) string { return links[p] }, list: func(p string) (names []string) {
		for l := range links {
			if name, ok := strings.CutPrefix(l, p+"/"); ok {
				names = append(names, name)
			}
		}
		slices.Sort(names)
		return names
	}}
	for _, c := range []struct {
		what, device, source string
		bare, guest          string // on a computer, and in a virtual machine
	}{
		{"NVMe", "259:0", "", "nvme", "nvme"},
		{"a partition of it", "259:1", "", "nvme", "nvme"},
		{"NVMe with two ways to it", "259:4", "", "nvme", "nvme"},
		{"SSD", "8:0", "", "ssd", "ssd"},
		{"a partition of it", "8:1", "", "ssd", "ssd"},
		{"HDD, or a virtual sd", "8:16", "", "hdd", ""},
		{"a partition of it", "8:17", "", "hdd", ""},
		{"virtual vd that spins", "252:1", "", "", ""},
		{"virtual vd that does not", "252:16", "", "ssd", "ssd"},
		{"a file", "7:0", "", "", ""},
		{"no answer", "8:32", "", "", ""},
		{"encrypted", "253:0", "", "hdd", ""},
		{"a volume on that", "253:1", "", "hdd", ""},
		{"NVMe and SSD together", "253:2", "", "ssd", "ssd"},
		{"SSD and HDD together", "253:3", "", "", ""},
		{"NVMe and a file together", "253:4", "", "", ""},
		{"two of NVMe", "253:5", "", "nvme", "nvme"},
		{"a file system without a device", "0:45", "/dev/sda1", "ssd", "ssd"},
		{"and with a link to it", "0:45", "/dev/mapper/store", "hdd", ""},
		{"in the network", "0:50", "server:/export", "", ""},
		{"a device that is gone", "0:50", "/dev/sdz1", "", ""},
	} {
		for text, want := range map[string]string{"model name : x\nflags\t\t: fpu sse\nbugs : hypervisor\n": c.bare, "flags\t\t: fpu hypervisor lahf_lm\n": c.guest} {
			files["/proc/cpuinfo"] = text
			if got := f.linuxKind(spot{device: c.device, source: c.source}); got != want {
				t.Errorf("%s, guest %v: %q, want %q", c.what, f.guest(), got, want)
			}
		}
	}
}

// The round of a machine has the drives, and ends without them.
func TestDrivesInARound(t *testing.T) {
	f := newTree(t)
	f.machine()
	l, c := newLinux(t, f, newFakeDocker(t))
	there := true
	l.disk.room = func(string) (int64, int64, error) { t.Error("the one disk was looked at"); return 0, 0, nil }
	l.drives = newDrives(Options{Drives: func() []Drive { return []Drive{{Name: "home", Folder: "/x", Home: true, Kind: "ssd"}} }},
		func(Drive) (spot, error) {
			if !there {
				return spot{}, errors.New("gone")
			}
			return spot{at: "/", size: 9, free: 7}, nil
		}, nil)
	first(t, l)
	c.pass(Usual)
	f.put("proc/stat", stat("200 0 100 1100 100 0 0 0 50 0"))
	if r := good(t, l); r.Disk != 7 || r.DiskSize != 0 || len(r.Drives) != 1 || r.Drives[0].Name != "home" || r.Drives[0].Size != 9 {
		t.Errorf("%d of %d, %+v", r.Disk, r.DiskSize, r.Drives)
	}
	there = false
	if _, err := l.Read(t.Context(), false); err == nil || !strings.Contains(err.Error(), "none of its drives for jobs is there: home") {
		t.Errorf("without a drive: %v", err)
	}
}

// The real system: a folder that is there, and one that goes away. Whatever the kind is, it is a known word or none.
func TestTheDrivesOfThisMachine(t *testing.T) {
	folder := t.TempDir() + "/jobs"
	list := []Drive{{Name: "here", Folder: folder, Home: true}, {Name: "never", Folder: folder + "/not/there", Home: true}}
	var seen []Seen
	r, err := Here(Options{Drives: func() []Drive { return list }, Saw: func(l []Seen) { seen = l }})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.Read(t.Context(), false); err == nil || errors.Is(err, ErrFirst) || !strings.HasSuffix(err.Error(), ": here, never") || len(seen) != 2 {
		t.Errorf("no folder: %v, %+v", err, seen)
	}
	mkdir(t, folder)
	if _, err := r.Read(t.Context(), false); !errors.Is(err, ErrFirst) {
		t.Fatalf("%v, %+v", err, seen)
	}
	d := seen[0]
	if want, all, err := room(folder); err != nil || all != d.Size || d.Gone != "" || d.Size < d.Free || d.Free <= 0 || max(want, d.Free)-min(want, d.Free) > 1<<30 || !slices.Contains([]string{"", "nvme", "ssd", "hdd"}, d.Kind) {
		t.Errorf("%+v, %v; %d of %d are free", d, err, want, all)
	}
	if seen[1].Gone == "" {
		t.Errorf("%+v", seen[1])
	}
	t.Logf("%+v", seen)
}
