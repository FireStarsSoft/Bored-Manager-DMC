package read

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The program of the tests is also what stands around a job object: who holds it, what works in it, and who measures it.
func init() {
	if len(os.Args) == 3 {
		switch os.Args[1] {
		case "job-holder":
			holdJob(os.Args[2])
		case "job-work":
			workInJob(os.Args[2])
		case "job-measure":
			for {
				if len(jobs([]string{os.Args[2]})) > 0 {
					fmt.Print(".")
				}
			}
		}
	}
}

// holdJob holds a job object with two processes, as dmc-agent hold does: they end when this one does.
func holdJob(name string) {
	n, _ := windows.UTF16PtrFromString(name)
	h, err := windows.CreateJobObject(nil, n)
	if err != nil {
		os.Exit(91)
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		os.Exit(92)
	}
	c := exec.Command(os.Args[0], "job-work", "2")
	in, _ := c.StdinPipe()
	c.Stdout = os.Stdout
	if c.Start() != nil {
		os.Exit(93)
	}
	p, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(c.Process.Pid))
	if err != nil || windows.AssignProcessToJobObject(h, p) != nil {
		c.Process.Kill()
		os.Exit(94)
	}
	in.Write([]byte("\n"))
	time.Sleep(2 * time.Minute) // a test that dies leaves nothing for longer
	os.Exit(0)
}

// eats is what each process in the job object takes.
const eats = 64 << 20

func workInJob(more string) {
	os.Stdin.Read(make([]byte, 1)) // not before it is in the job object
	if more == "2" {
		c := exec.Command(os.Args[0], "job-work", "1")
		in, _ := c.StdinPipe()
		c.Stdout = os.Stdout
		if c.Start() != nil {
			os.Exit(95)
		}
		in.Write([]byte("\n"))
	}
	b := make([]byte, eats)
	for i := range b {
		b[i] = byte(i)
	}
	fmt.Printf("pid %d\n", os.Getpid())
	for i := 0; ; i++ {
		b[i%len(b)]++
	}
}

var jobCount atomic.Int32

// jobAtWork starts one, and returns it with its two processes. They stay open, so their numbers go to nobody else.
func jobAtWork(t *testing.T) (name string, holder *exec.Cmd, work []windows.Handle) {
	t.Helper()
	name = fmt.Sprintf("dmc-test-read-%d-%d", os.Getpid(), jobCount.Add(1))
	holder = exec.Command(os.Args[0], "job-holder", name)
	out, err := holder.StdoutPipe()
	if err == nil {
		err = holder.Start()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { holder.Process.Kill(); holder.Wait() })
	r := bufio.NewReader(out)
	for range 2 {
		line, err := r.ReadString('\n')
		pid, _ := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "pid ")))
		p, wrong := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
		if err != nil || wrong != nil {
			t.Fatalf("%q: %v, %v", line, err, wrong)
		}
		t.Cleanup(func() { windows.CloseHandle(p) })
		work = append(work, p)
	}
	return name, holder, work
}

// lives counts those that have not ended after so long.
func lives(work []windows.Handle, wait time.Duration) (n int) {
	end := time.Now().Add(wait)
	for _, p := range work {
		if e, _ := windows.WaitForSingleObject(p, uint32(max(0, time.Until(end)).Milliseconds())); e == uint32(windows.WAIT_TIMEOUT) {
			n++
		}
	}
	return n
}

// freeze is what the holder does to suspend it. JOBOBJECT_FREEZE_INFORMATION has 16 bytes, of which the first four say what counts.
func freeze(t *testing.T, name string, on byte) {
	t.Helper()
	n, _ := windows.UTF16PtrFromString(name)
	h, _, err := openJobObject.Call(0x1f003f, 0, uintptr(unsafe.Pointer(n))) // JOB_OBJECT_ALL_ACCESS
	if h == 0 {
		t.Fatal(err)
	}
	defer windows.CloseHandle(windows.Handle(h))
	f := [4]uint32{1, uint32(on), 0, 0}
	if _, err := windows.SetInformationJobObject(windows.Handle(h), 18, uintptr(unsafe.Pointer(&f)), uint32(unsafe.Sizeof(f))); err != nil {
		t.Fatal(err)
	}
}

func TestJobObject(t *testing.T) {
	t.Parallel()
	name, _, _ := jobAtWork(t)
	used := func() (cpu float64) {
		t.Helper()
		at, from := time.Now(), jobs([]string{name, name + "-other"})
		time.Sleep(time.Second)
		to := jobs([]string{name})
		if len(from) != 1 || len(to) != 1 || to[name].mem < 2*eats || to[name].mem > 2*eats+300<<20 {
			t.Fatalf("%+v, and then %+v", from, to)
		}
		return float64(to[name].cpu-from[name].cpu) / float64(time.Since(at).Microseconds())
	}
	// busy is for two that never rest. On a computer that has other work too there can be a second in which they get little.
	busy := func() (cpu float64) {
		t.Helper()
		for range 10 {
			if cpu = used(); cpu >= 0.5 {
				break
			}
		}
		return cpu
	}
	if cpu := busy(); cpu < 0.5 || cpu > 3 { // Go adds some
		t.Errorf("%.2f threads", cpu)
	}
	freeze(t, name, 1)
	if cpu := used(); cpu > 0.05 {
		t.Errorf("suspended it uses %.2f threads", cpu)
	}
	freeze(t, name, 0)
	if cpu := busy(); cpu < 0.5 {
		t.Errorf("and then %.2f threads", cpu)
	}
}

// What the reader of Windows says of it, beside the whole computer.
func TestWindowsReadsJobObjects(t *testing.T) {
	t.Parallel()
	name, _, _ := jobAtWork(t)
	names := []string{name, "dmc-test-is-not-there"}
	r, err := Here(Options{Jobs: func() []string { return names }})
	if err != nil {
		t.Fatal(err)
	}
	var got Round
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(time.Second) {
		// One that gets little for a moment, because the computer has other work, is looked at again.
		if got, err = r.Read(t.Context(), false); err == nil && (len(got.Units) != 1 || got.Units[0].Use.CPU >= 500) {
			break
		}
	}
	if err != nil || len(got.Units) != 1 || got.Units[0].Name != name {
		t.Fatalf("%+v, %v", got.Units, err)
	}
	if u := got.Units[0].Use; u.CPU < 500 || u.CPU > got.Used.CPU+500 || u.Mem < 2*eats || u.Mem > got.Used.Mem || u.Mem > got.Used.Commit {
		t.Errorf("%+v of %+v", u, got.Used)
	}
	names = nil
	time.Sleep(100 * time.Millisecond) // Windows counts in ticks
	if got, err = r.Read(t.Context(), false); err != nil || len(got.Units) != 0 {
		t.Errorf("without it: %+v, %v", got.Units, err)
	}
}

// Its holder is killed in the middle of the measuring, which goes on: the whole tree ends all the same.
func TestJobObjectEndsWhileItIsMeasured(t *testing.T) {
	t.Parallel()
	for range 5 {
		name, holder, work := jobAtWork(t)
		stop := make(chan struct{})
		done := make(chan struct{})
		for range 4 {
			go func() {
				for {
					select {
					case <-stop:
						done <- struct{}{}
						return
					default:
						job(name)
					}
				}
			}()
		}
		time.Sleep(50 * time.Millisecond)
		if n := lives(work, 0); n != 2 {
			t.Fatalf("%d of 2 work", n)
		}
		holder.Process.Kill()
		if n := lives(work, 5*time.Second); n > 0 {
			t.Errorf("%d go on without their holder", n)
		}
		close(stop)
		for range 4 {
			<-done
		}
	}
}

// Who measures is killed in the middle of it, by force: the job goes on, and still ends with its holder.
func TestJobObjectOutlivesTheAgent(t *testing.T) {
	t.Parallel()
	name, holder, work := jobAtWork(t)
	for range 5 {
		c := exec.Command(os.Args[0], "job-measure", name)
		c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
		out, err := c.StdoutPipe()
		if err == nil {
			err = c.Start()
		}
		if err != nil {
			t.Fatal(err)
		}
		if n, err := out.Read(make([]byte, 1)); n != 1 {
			t.Fatal("it has measured nothing: ", err)
		}
		time.Sleep(20 * time.Millisecond)
		c.Process.Kill()
		c.Wait()
	}
	if n := lives(work, 500*time.Millisecond); n != 2 {
		t.Errorf("%d of 2 go on", n)
	}
	holder.Process.Kill()
	if n := lives(work, 5*time.Second); n > 0 {
		t.Errorf("%d go on without their holder", n)
	}
}

// Go moves a stack that has become too large while a round is read. What Windows says of the job has to arrive all the same.
func TestJobObjectWhileStacksMove(t *testing.T) {
	name, _, _ := jobAtWork(t)
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if g, _, err := job(name); err == nil && g.cpu > 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("it uses nothing")
		}
	}
	var all, wrong atomic.Int64
	var each sync.WaitGroup
	end := time.Now().Add(2 * time.Second)
	for range 4 {
		each.Go(func() {
			for time.Now().Before(end) {
				deep(64) // the stack is large now, and little of it is in use
				for range 8 {
					if g, _, err := job(name); err != nil || g.cpu == 0 {
						wrong.Add(1)
					}
					all.Add(1)
				}
			}
		})
	}
	each.Go(func() {
		for time.Now().Before(end) {
			runtime.GC()
		}
	})
	if each.Wait(); wrong.Load() > 0 {
		t.Errorf("%d of %d times it has used nothing", wrong.Load(), all.Load())
	}
}

//go:noinline
func deep(n int) (sum byte) {
	var b [1 << 10]byte
	b[n] = byte(n)
	if n > 0 {
		sum = deep(n - 1)
	}
	return sum + b[n]
}
