package hold

import (
	"encoding/json"
	"fmt"
	mathrand "math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/program"
)

func able(*testing.T) {}

// apart starts a process that nothing but the job object holds together with its parent.
func apart(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS}
}

// isHolder looks whether the process is still one that the test with this folder has started: a number comes back, also as that of a program
// of another test. The folder stands in the command line.
func isHolder(pid int, base string) bool {
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(p)
	b := make([]windows.NTUnicodeString, 5<<10) // one, and behind it its text, which has at most 64 KiB
	size := uint32(uintptr(len(b)) * unsafe.Sizeof(b[0]))
	err = windows.NtQueryInformationProcess(p, windows.ProcessCommandLineInformation, unsafe.Pointer(&b[0]), size, &size)
	return err == nil && strings.Contains(b[0].String(), base) && isAlive(pid)
}

// cannotSpawn names a process as the agent that lets nobody be its child, until mend.
func (p *place) cannotSpawn() (mend func()) {
	p.t.Helper()
	save := func(agent int) {
		p.s.Agent = agent
		b, _ := json.Marshal(p.s)
		p.file("setup.json", string(b))
	}
	save(4) // the kernel
	return func() { save(os.Getpid()) }
}

func isAlive(pid int) bool {
	p, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(p)
	e, _ := windows.WaitForSingleObject(p, 0)
	return e == uint32(windows.WAIT_TIMEOUT)
}

// usedCPU is the time on a processor of the whole tree.
func usedCPU(t *testing.T, q Request, _ int) time.Duration {
	name, _ := windows.UTF16PtrFromString(q.unit())
	job, err := windows.CreateJobObject(nil, name)
	defer windows.CloseHandle(job) // it must not outlive its holder
	if err != nil {
		t.Fatal(err)
	}
	var a struct {
		user, kernel, periodUser, periodKernel int64
		faults, all, active, ended             uint32
	}
	if err := windows.QueryInformationJobObject(job, 1, uintptr(unsafe.Pointer(&a)), uint32(unsafe.Sizeof(a)), nil); err != nil {
		t.Fatal(err)
	}
	if a.active == 0 {
		t.Fatal("nothing runs in it")
	}
	return time.Duration(a.user+a.kernel) * 100
}

// block keeps everybody else from a file, as a virus scanner can. Where it can be read although it is locked, it is broken instead, and its holder
// cannot write it anew.
func block(t *testing.T, path string) (release func()) {
	t.Helper()
	name, _ := windows.UTF16PtrFromString(path)
	h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	release = sync.OnceFunc(func() { windows.CloseHandle(h) })
	t.Cleanup(release) // the test can end before it, and nobody can remove the file until then
	if _, err := os.ReadFile(path); err != nil {
		return release
	}
	release()
	until(t, "a moment without a write", func() bool { return os.Mkdir(path+".tmp", 0o700) == nil })
	b, err := os.ReadFile(path) // now nobody writes it
	if err == nil {
		err = os.WriteFile(path, []byte("no JSON"), 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	release = sync.OnceFunc(func() { os.WriteFile(path, b, 0o600); os.Remove(path + ".tmp") })
	t.Cleanup(release)
	return release
}

// closed looks who has rights: this account, SYSTEM and the administrators. A folder does not take any from the one above. It compares the
// accounts and not their text: Windows has short names for some, such as LA for the first administrator.
func closed(t *testing.T, path string, folder bool) {
	t.Helper()
	name, _ := windows.UTF16PtrFromString(path)
	// The flags let it open folders, and a socket, which is a file that leads nowhere.
	h, err := windows.CreateFile(name, windows.READ_CONTROL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		t.Errorf("%s: %v", path, err)
		return
	}
	defer windows.CloseHandle(h)
	rights, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Errorf("%s: %v", path, err)
		return
	}
	text := rights.String()
	if control, _, err := rights.Control(); err != nil || folder && control&windows.SE_DACL_PROTECTED == 0 {
		t.Errorf("%s takes the rights of the folder above: %s, %v", path, text, err)
	}
	list, _, err := rights.DACL()
	if err != nil || list == nil { // without a list everybody has all rights
		t.Errorf("%s has no list of rights: %s, %v", path, text, err)
		return
	}
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	missing := map[string]bool{u.User.Sid.String(): true}
	for _, kind := range []windows.WELL_KNOWN_SID_TYPE{windows.WinLocalSystemSid, windows.WinBuiltinAdministratorsSid} {
		who, err := windows.CreateWellKnownSid(kind)
		if err != nil {
			t.Fatal(err)
		}
		missing[who.String()] = true
	}
	for i := range uint32(list.AceCount) {
		var e *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(list, i, &e); err != nil {
			t.Fatal(err)
		}
		if e.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE { // the account stands elsewhere in some of the others
			t.Errorf("%s has an entry of another kind, %d: %s", path, e.Header.AceType, text)
			continue
		}
		who := (*windows.SID)(unsafe.Pointer(&e.SidStart)).String()
		if !missing[who] {
			t.Errorf("%s has an entry for %s, or a second one: %s", path, who, text)
		}
		delete(missing, who)
	}
	for who := range missing {
		t.Errorf("%s has nothing for %s: %s", path, who, text)
	}
}

// The holder is killed in the moment in which it starts something. Nothing stays behind, not even a process that has not begun to run.
func TestTreeKilledInTheMiddle(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	for range 30 {
		args := p.do("grow")
		c := fromOutside(args)
		out, err := c.StdoutPipe()
		if err == nil {
			err = c.Start()
		}
		if err != nil {
			t.Fatal(err)
		}
		out.Read(make([]byte, 1)) // it begins
		time.Sleep(time.Duration(mathrand.IntN(20_000)) * time.Microsecond)
		c.Process.Kill()
		defer c.Wait() // until then no other process gets its number
		var left []uint32
		for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if left = childrenOf(t, uint32(c.Process.Pid)); len(left) == 0 {
				break
			}
		}
		for _, pid := range left {
			t.Errorf("process %d is left behind", pid)
			if h, err := os.FindProcess(int(pid)); err == nil {
				h.Kill()
			}
		}
	}
}

// growing starts one program after the other as a holder does, several at a time.
func growing() int {
	failed := make(chan int)
	for range 6 {
		go func() {
			for {
				g, err := newTree("dmc-test-" + newRequest(nil).Job)
				if err != nil {
					failed <- 95
				}
				c, err := program.Command([]string{os.Args[0], "in", os.Args[2], "exit", "0"})
				if err != nil {
					failed <- 96
				}
				null, _ := os.OpenFile(os.DevNull, os.O_RDWR, 0)
				c.Stdin, c.Stdout, c.Stderr = null, null, null
				if g.start(c) != nil {
					failed <- 97
				}
				fmt.Print(".")
				null.Close()
				c.Wait()
				g.close()
			}
		}()
	}
	return <-failed
}

func childrenOf(t *testing.T, pid uint32) (ids []uint32) {
	t.Helper()
	list, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(list)
	p := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(list, &p); err == nil; err = windows.Process32Next(list, &p) {
		if p.ParentProcessID == pid && isAlive(int(p.ProcessID)) {
			ids = append(ids, p.ProcessID)
		}
	}
	return ids
}

// When Windows does not list the processes, that is not the same as none.
func TestTreeUnknown(t *testing.T) {
	g := &group{job: windows.InvalidHandle}
	if names, err := g.names(); err == nil {
		t.Errorf("%q", names)
	}
	if err := g.ask(); err == nil {
		t.Error("it has asked everybody in this console")
	}
}

// cmd.exe cannot take every argument, and the reason quotes it. Who has sent it reads that, and the disk does not get it.
func TestHoldWritesNoSecretOfARefusal(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	p.file("deploy.cmd", "@exit /b 0\r\n")
	q := newRequest([]string{p.path("deploy.cmd"), `--token=hunter2"x`})
	first := q
	first.Want = wantRun
	l := p.talk(first)
	if s := hears(t, l); s.What != Refused || s.Code != 2 || !strings.Contains(s.Why, "hunter2") {
		t.Errorf("%+v", s)
	}
	until(t, "the end", func() bool { return p.state(q) == Ended })
	b, err := os.ReadFile(filepath.Join(p.record(q), fileJob))
	if err != nil || strings.Contains(string(b), "hunter2") || !strings.Contains(string(b), "could not be started") {
		t.Errorf("%v: %s", err, b)
	}
	if e := p.call(q, nil).ends(Refused, 0); e.Code != 2 || !strings.Contains(e.Why, "hunter2") {
		t.Errorf("%+v", e)
	}
	until(t, "the output to go", func() bool { return p.gone(q) })
}

// The number of a holder that has ended is that of a program of another test now. That one goes on.
func TestCleanLeavesOthersAlone(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	q := newRequest(p.do("tick", p.path("ticks")))
	c := p.call(q, nil)
	c.explains(func() string { return p.fares(q, p.record(q), "ticks", c) })
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	for what, pid := range map[string]int{"holder": p.pid(q), "command": pidIn(t, p.read("ticks"))} {
		if !isHolder(pid, p.base) {
			t.Errorf("the %s is not known to its own test", what)
		}
		other := newPlace(t, nil)
		other.file("test-j1.pid", strconv.Itoa(pid))
		other.clean()
		if !isAlive(pid) {
			t.Fatalf("another test has ended the %s", what)
		}
	}
	n := p.dots("ticks")
	until(t, "more", func() bool { return p.dots("ticks") > n })
}

// Two trees never share a job object: the end of one would be that of the other.
func TestTreeName(t *testing.T) {
	name := "dmc-test-" + newRequest(nil).Job
	first, err := newTree(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newTree(name); err == nil || !strings.Contains(err.Error(), name) {
		t.Errorf("the same name again: %v", err)
	}
	first.close()
	again, err := newTree(name)
	if err != nil {
		t.Fatal(err)
	}
	again.close()
}

// link puts a junction at a place: for it nobody needs special rights.
func link(t *testing.T, at, to string) {
	t.Helper()
	if out, err := fromOutside([]string{"cmd", "/c", "mklink", "/J", at, to}).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
