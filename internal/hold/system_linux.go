package hold

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// clock counts from any time on, also while the computer sleeps.
func clock() time.Duration {
	var t unix.Timespec
	if unix.ClockGettime(unix.CLOCK_BOOTTIME, &t) != nil {
		return time.Since(begun)
	}
	return time.Duration(t.Nano())
}

var begun = time.Now()

// private makes a folder that only this user can open. One that is there has to be of this user.
func private(dir string) error {
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if i, err := os.Stat(dir); err == nil {
		if s, ok := i.Sys().(*syscall.Stat_t); ok && int(s.Uid) != os.Getuid() {
			return fmt.Errorf("%s belongs to another user", dir)
		}
	}
	return isFolder(dir)
}

// syncFolder lets a new name in it outlive a power cut.
func syncFolder(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// umask is that of this process. There is no way to read it but to set it.
func umask() *int {
	m := unix.Umask(0o077)
	unix.Umask(m)
	return &m
}

// withUmask starts something that gets the umask of the connection. The one of the holder closes its own files to others.
func withUmask(m *int, start func() error) error {
	if m != nil {
		defer unix.Umask(unix.Umask(*m))
	}
	return start()
}

const killedFor = ", as it can happen when the memory is used up"

// noStdin is what a read says when this program was started without one.
const noStdin = unix.EBADF

func lockFile(path string) (free func(), err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, errBusy
		}
		return nil, fmt.Errorf("%s: %w", f.Name(), err)
	}
	return func() { unlock(f) }, nil
}

// unlock gives a lock back. To close the file is not enough: a program that is started at this moment has a copy of it until it runs, and the
// lock stays with that.
func unlock(f *os.File) {
	unix.Flock(int(f.Fd()), unix.LOCK_UN)
	f.Close()
}

func isFull(err error) bool { return errors.Is(err, unix.ENOSPC) || errors.Is(err, unix.EDQUOT) }

// spawn starts the holder as a unit of the user, which lives on when the session ends. Its limits are those of the seat.
func (o Options) spawn(ctx context.Context, q Request, dir string) error {
	args := []string{"--user", "--quiet", "--collect", "--unit=" + q.unit(), "--description=dmc: a command of " + q.Job, "--working-directory=" + o.Home,
		// The holder makes a group of its own for the command, and stays when the kernel kills something in it for memory.
		"-p", "Delegate=yes", "-p", "OOMPolicy=continue",
		// When the holder is killed, systemd ends the rest.
		"-p", "TimeoutStopSec=10", "-p", "UMask=0077"}
	if q.Mem > 0 {
		args = append(args, "-p", "MemoryMax="+strconv.FormatInt(q.Mem, 10), "-p", "MemorySwapMax=0")
	}
	if q.CPU > 0 {
		args = append(args, "-p", fmt.Sprintf("CPUQuota=%d%%", max(1, q.CPU/10)))
	}
	// The holder has the environment of systemd, and has to read the same agent.toml as this program. So it hears also that this is not set: an
	// empty one counts as that.
	args = append(args, "--setenv=XDG_CONFIG_HOME="+os.Getenv("XDG_CONFIG_HOME"))
	c := exec.CommandContext(ctx, "systemd-run", append(append(append(args, "--"), o.self("hold")...), dir)...)
	c.Env = os.Environ()
	if os.Getenv("XDG_RUNTIME_DIR") == "" { // a command that ssh starts does not always have it
		c.Env = append(c.Env, fmt.Sprintf("XDG_RUNTIME_DIR=/run/user/%d", os.Getuid()))
	}
	c.WaitDelay = time.Second // when it was killed
	if out, err := c.CombinedOutput(); err != nil {
		if bytes.Contains(out, []byte("already")) {
			err = fmt.Errorf("%w (%w)", errTwice, err)
		}
		return fmt.Errorf("systemd does not start the program that holds the job: %w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

// group is a part of the unit of the holder: the control group job for the command, beside hold for the holder itself.
type group struct {
	own string // the folder of the unit
	pid int
	its *os.Process // the command itself
}

func newTree(string) (tree, error) {
	own, err := groupOf("self")
	if err != nil {
		return nil, err
	}
	g := &group{own: own}
	for _, name := range []string{"hold", "job"} {
		if err := os.Mkdir(filepath.Join(own, name), 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("a control group for the command: %w", err)
		}
	}
	return g, g.enter("hold")
}

// groupOf is the folder of the control group of a process: of this one, the unit in which systemd has put it. There is one version of the
// control groups, or the older one, or both.
func groupOf(pid string) (string, error) {
	b, err := os.ReadFile(filepath.Join("/proc", pid, "cgroup"))
	if err != nil {
		return "", err
	}
	const root = "/sys/fs/cgroup"
	new, named := "", ""
	for l := range strings.Lines(string(b)) {
		if p := strings.SplitN(strings.TrimSuffix(l, "\n"), ":", 3); len(p) == 3 {
			switch {
			case p[0] == "0" && p[1] == "":
				new = p[2]
			case p[1] == "name=systemd":
				named = p[2]
			}
		}
	}
	for _, dir := range []string{filepath.Join(root, new), filepath.Join(root, "unified", new), filepath.Join(root, "systemd", named)} {
		if dir == root || !strings.HasPrefix(dir, root) {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, "cgroup.procs")); err == nil {
			return dir, nil
		}
	}
	return "", errors.New("systemd has given no control group to process " + pid)
}

// enter moves the holder. What it starts begins where it is itself.
func (g *group) enter(name string) error {
	return write(filepath.Join(g.own, name, "cgroup.procs"), "0")
}

func write(path, text string) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	return errors.Join(err, f.Close())
}

func (g *group) start(c *exec.Cmd) error {
	if c.SysProcAttr == nil {
		c.SysProcAttr = &syscall.SysProcAttr{}
	}
	c.SysProcAttr.Setpgid = true // for the SIGINT, which goes to all of a group
	if err := g.enter("job"); err != nil {
		return err
	}
	restore := likelier()
	err := c.Start()
	restore()
	if back := g.enter("hold"); back != nil && err == nil { // the holder would be suspended with the command
		g.each(func(pid int) {
			if pid != os.Getpid() {
				syscall.Kill(pid, syscall.SIGKILL)
			}
		})
		c.Wait()
		return back
	}
	if err == nil {
		g.pid, g.its = c.Process.Pid, c.Process
	}
	return err
}

// likelier lets the kernel take the command and not the holder when the memory of the seat is used up: they share the limit, and
// without the holder all is lost. What is started now keeps it. Where it cannot be written, it stays as it is.
func likelier() (restore func()) {
	const file = "/proc/self/oom_score_adj"
	b, _ := os.ReadFile(file)
	old, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return func() {}
	}
	write(file, strconv.Itoa(min(old+300, 1000)))
	return func() { write(file, strconv.Itoa(old)) }
}

func (g *group) ask() error {
	if g.pid == 0 {
		return errNotStarted
	}
	return syscall.Kill(-g.pid, syscall.SIGINT)
}

// kill also ends what has left its process group and its session, and the strays. A kernel before 5.14 has no word for all at once.
func (g *group) kill() {
	left := g.strays() // first: without their parents nobody finds them
	write(filepath.Join(g.own, "job", "cgroup.kill"), "1")
	for end := time.Now().Add(killTime); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		g.each(func(pid int) { left = append(left, pid) })
		if len(left) == 0 {
			return
		}
		for _, pid := range left {
			syscall.Kill(pid, syscall.SIGKILL)
		}
		left = g.strays()
	}
}

// strays are found from parent to child, beginning with the command itself: such as one that was started with systemd-run --scope. Of one whose
// parent has ended nobody knows. So what such a command leaves behind outside of its unit when it ends goes on, and no seat counts it.
func (g *group) strays() (left []int) {
	var all []int
	g.each(func(pid int) { all = append(all, pid) })
	if g.its != nil && g.its.Signal(syscall.Signal(0)) == nil { // else its number can be that of another process
		all = append(all, g.pid)
	}
	job := filepath.Join(g.own, "job")
	for i := 0; i < len(all); i++ {
		pid := strconv.Itoa(all[i])
		if at, err := groupOf(pid); err == nil && at != job && !strings.HasPrefix(at, job+"/") {
			left = append(left, all[i])
		}
		threads, _ := filepath.Glob("/proc/" + pid + "/task/*/children")
		for _, path := range threads {
			b, _ := os.ReadFile(path)
			for _, word := range strings.Fields(string(b)) {
				if child, err := strconv.Atoi(word); err == nil && !slices.Contains(all, child) {
					all = append(all, child)
				}
			}
		}
	}
	return left
}

// each calls f for every process in the group, and in those that the command has made below it.
func (g *group) each(f func(pid int)) {
	filepath.WalkDir(filepath.Join(g.own, "job"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		b, _ := os.ReadFile(filepath.Join(path, "cgroup.procs"))
		for _, word := range strings.Fields(string(b)) {
			if pid, err := strconv.Atoi(word); err == nil && pid > 0 {
				f(pid)
			}
		}
		return nil
	})
}

// freeze waits until the kernel has stopped the last one.
func (g *group) freeze(on bool) error {
	file := filepath.Join(g.own, "job", "cgroup.freeze")
	if !on {
		return write(file, "0")
	}
	if err := write(file, "1"); err != nil { // the older version of the control groups has no such file
		return fmt.Errorf("%w: %w", errFirm, err)
	}
	for end := time.Now().Add(freezeTime); time.Now().Before(end); time.Sleep(time.Millisecond) {
		b, _ := os.ReadFile(filepath.Join(g.own, "job", "cgroup.events"))
		if bytes.Contains(b, []byte("frozen 1")) {
			return nil
		}
	}
	write(file, "0")
	return errors.New("a process of the job does not stop")
}

// probe lets go on what is not suspended: nothing happens, but the file has to be there.
func (g *group) probe() error {
	if err := write(filepath.Join(g.own, "job", "cgroup.freeze"), "0"); err != nil {
		return fmt.Errorf("%w: %w", errFirm, err)
	}
	return nil
}

// freezeTime is short: a process that waits for a disk cannot be stopped before that has answered, and the next look tries again.
const freezeTime = time.Second

func (g *group) names() (names []string, err error) {
	g.each(func(pid int) {
		b, bad := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
		switch {
		case bad == nil:
			names = append(names, strings.TrimSpace(string(b)))
		case !isGone(bad) && !errors.Is(bad, unix.ESRCH): // these have just ended
			err = bad
		}
	})
	return names, err
}

func (g *group) close() {}
