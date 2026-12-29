package tray

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
)

// board is a screen that nobody sees. It writes down what would be there.
type board struct {
	mu     sync.Mutex
	slow   int  // so often there is no taskbar
	late   bool // it takes the next icon, and says that it did not
	pixels int
	log    []string
	menus  [][]string // the text of each menu that was opened
	choose Action
	yes    bool
	write  func(string)
}

func (b *board) say(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	b.log = append(b.log, line)
	if b.write != nil {
		b.write(line)
	}
}

func (b *board) screen() screen {
	return screen{
		notify: func(what uint32, d *notifyIconData) bool {
			b.mu.Lock()
			defer b.mu.Unlock()
			on := slices.Index(b.log, "add") > slices.Index(b.log, "delete") && !slices.Contains(b.log, "taskbar")
			switch what {
			case nimAdd:
				if b.slow--; b.slow >= 0 {
					b.say("no taskbar")
					return false
				}
				b.log = slices.DeleteFunc(b.log, func(l string) bool { return l == "taskbar" })
				b.say("add")
				b.say("%s", windows.UTF16ToString(d.tip[:]))
				if b.late {
					b.late = false
					return false
				}
			case nimModify:
				if !on {
					return false
				}
				b.say("%s", windows.UTF16ToString(d.tip[:]))
			case nimSetVersion:
				b.say("version %d", d.version)
			case nimDelete:
				b.say("delete")
			}
			return true
		},
		size: func() int { b.mu.Lock(); defer b.mu.Unlock(); return max(b.pixels, 16) },
		menu: func(_ windows.HWND, menu windows.Handle, _, _ int32) Action {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.menus = append(b.menus, read(menu))
			a := b.choose
			b.choose = None
			return a
		},
		ask: func(_ windows.HWND, question string) bool {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.say("? %s", question)
			return b.yes
		},
	}
}

func (b *board) has(line string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Contains(b.log, line)
}

// read is what Windows says that a menu has.
func read(menu windows.Handle) (list []string) {
	many, _, _ := user32.NewProc("GetMenuItemCount").Call(uintptr(menu))
	first, _, _ := user32.NewProc("GetMenuDefaultItem").Call(uintptr(menu), 1, 1)
	for i := range many {
		var words [256]uint16
		user32.NewProc("GetMenuStringW").Call(uintptr(menu), i, uintptr(unsafe.Pointer(&words)), uintptr(len(words)), 0x400)
		id, _, _ := user32.NewProc("GetMenuItemID").Call(uintptr(menu), i)
		flags, _, _ := user32.NewProc("GetMenuState").Call(uintptr(menu), i, 0x400)
		line := strconv.Itoa(int(int32(id))) + " " + windows.UTF16ToString(words[:])
		for flag, name := range map[uintptr]string{mfGrayed: " grey", mfChecked: " tick"} {
			if flags&0xff&flag != 0 && int32(id) != -1 && words[0] != 0 {
				line += name
			}
		}
		if i == first && int32(first) >= 0 {
			line += " bold"
		}
		list = append(list, line)
	}
	return list
}

func (b *board) until(t *testing.T, line string) {
	t.Helper()
	until(t, line, func() bool { return b.has(line) })
}

// up starts an icon in this process, on a board. call gives the window a message, and waits until it has done with it.
func up(t *testing.T, files host.Files, b *board, h hands) (f *face, call func(what uint32, w, l uintptr)) {
	t.Helper()
	m := newModel(Options{Files: files, Self: []string{`C:\dmc\dmc-agent.exe`}, Say: func(s string) { t.Log(s) }}, h)
	m.look()
	m.ask(0)
	f = &face{m: m, screen: b.screen()}
	ready, ended := make(chan struct{}), make(chan error, 1)
	go func() { ended <- f.show(func(func(uint32)) { close(ready) }) }()
	select {
	case <-ready:
	case err := <-ended:
		t.Fatal(err)
	}
	call = func(what uint32, w, l uintptr) {
		user32.NewProc("SendMessageW").Call(uintptr(f.window), uintptr(what), w, l)
	}
	t.Cleanup(func() {
		call(msgEnd, 0, 0)
		if err := <-ended; err != nil {
			t.Error(err)
		}
	})
	return f, call
}

func TestIcon(t *testing.T) {
	files, write := place(t)
	write("up", "")
	b := &board{slow: 1}
	f, call := up(t, files, b, still())
	const tip = "win-2: connected, 2 ms, no job"
	log := func() string { b.mu.Lock(); defer b.mu.Unlock(); return strings.Join(b.log, "\n") }

	if visible, _, _ := user32.NewProc("IsWindowVisible").Call(uintptr(f.window)); visible != 0 {
		t.Fatal("the window can be seen")
	}
	// One that is only for messages has another parent, and does not hear of a new taskbar.
	desktop, _, _ := user32.NewProc("GetDesktopWindow").Call()
	if parent, _, _ := user32.NewProc("GetAncestor").Call(uintptr(f.window), 1); parent == 0 || parent != desktop {
		t.Fatal("the window is not an ordinary one")
	}
	call(msgLook, 0, 0)
	call(msgLook, 0, 0) // the taskbar is there now
	call(msgLook, 0, 0) // nothing is new
	if got, want := log(), "no taskbar\nadd\n"+tip+"\nversion 4"; got != want {
		t.Fatalf("at the start:\n%s\nwant\n%s", got, want)
	}
	// Explorer starts again: it tells every ordinary window. This one alone hears it here.
	b.mu.Lock()
	b.log = []string{"taskbar"}
	b.mu.Unlock()
	call(f.taskbar, 0, 0)
	if got, want := log(), "add\n"+tip+"\nversion 4"; got != want {
		t.Fatalf("after a new taskbar:\n%s\nwant\n%s", got, want)
	}
	// Another size of the screen.
	b.mu.Lock()
	b.pixels = 24
	b.mu.Unlock()
	call(wmDisplayChange, 0, 0)
	if f.last.size != 24 || log() != "add\n"+tip+"\nversion 4\n"+tip {
		t.Errorf("at 150 percent: %+v\n%s", f.last, log())
	}
	write("lost", "")
	f.m.look()
	call(msgLook, 0, 0)
	if f.last.picture != Lost || !strings.Contains(log(), "win-2: lost for 0 s, no job") {
		t.Errorf("lost: %+v\n%s", f.last, log())
	}
	call(msgEnd, 0, 0)
	if !strings.HasSuffix(log(), "\ndelete") {
		t.Errorf("at the end:\n%s", log())
	}
}

// Somebody else closes the window. The icon must not stay behind without it.
func TestAWindowThatIsClosed(t *testing.T) {
	files, write := place(t)
	write("up", "")
	b := &board{}
	f, call := up(t, files, b, still())
	call(msgLook, 0, 0)
	const wmClose = 0x0010
	call(wmClose, 0, 0)
	b.mu.Lock()
	defer b.mu.Unlock()
	if want := []string{"add", "win-2: connected, 2 ms, no job", "version 4", "delete"}; !slices.Equal(b.log, want) || f.quit {
		t.Errorf("%q, want %q; quit: %v", b.log, want, f.quit)
	}
}

// A slow taskbar takes the icon and says that it did not. The icon needs its version all the same: without it no click opens the menu.
func TestASlowTaskbar(t *testing.T) {
	files, write := place(t)
	write("up", "")
	b := &board{late: true}
	_, call := up(t, files, b, still())
	for range 3 {
		call(msgLook, 0, 0)
	}
	const tip = "win-2: connected, 2 ms, no job"
	b.mu.Lock()
	defer b.mu.Unlock()
	if want := []string{"add", tip, tip, "version 4"}; !slices.Equal(b.log, want) {
		t.Errorf("%q, want %q", b.log, want)
	}
}

// What the lines open, and when there are such lines. Nothing is opened here.
func TestWhatIsOpened(t *testing.T) {
	dir := t.TempDir()
	files := host.Files{Status: filepath.Join(dir, "agent", "status.json")}
	client, dmc, log := filepath.Join(dir, "client.toml"), filepath.Join(dir, "bin", "dmc.exe"), filepath.Join(dir, "agent", "agent.log")
	t.Setenv("PATH", filepath.Join(dir, "bin"))
	t.Setenv("USERPROFILE", dir)
	t.Setenv("DMC_CONFIG", client)
	var opened []string
	h := handsWith(Options{Files: files}, nil, func(program string, show uint16, words ...string) error {
		opened = append(opened, fmt.Sprint(program, " ", show, " ", words))
		return nil
	}, func(path string) error {
		opened = append(opened, path)
		return nil
	})
	offers := func(what string, overview, log bool) {
		t.Helper()
		var s Seen
		if h.offers(&s); s.Overview != overview || s.Log != log {
			t.Errorf("%s: overview %v, log %v", what, s.Overview, s.Log)
		}
	}
	add := func(path string) {
		t.Helper()
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, nil, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	offers("nothing is there", false, false)
	add(dmc)
	offers("dmc alone", false, false)
	add(client)
	offers("dmc is set up", true, false)
	add(log)
	offers("with a log", true, true)
	os.Remove(dmc)
	offers("without dmc", false, true)
	dmc = filepath.Join(dir, ".local", "bin", "dmc.exe") // where it is installed, which may not be in PATH
	add(dmc)
	offers("dmc in its usual place", true, true)

	if err := errors.Join(h.open(Overview), h.open(Log)); err != nil {
		t.Fatal(err)
	}
	if want := []string{dmc + " 1 [screen]", log}; !slices.Equal(opened, want) {
		t.Errorf("opened %q, want %q", opened, want)
	}
}

func TestMenuOfWindows(t *testing.T) {
	version := host.Version
	host.Version = "9.9.9"
	defer func() { host.Version = version }()
	files, write := place(t)
	write("up", `,"jobs":[{"id":"j1","project":"R&D","machine":"win-2"}]`)
	b := &board{}
	h := still()
	var did []string
	var mu sync.Mutex
	h.agent = func(words ...string) error {
		mu.Lock()
		defer mu.Unlock()
		did = append(did, strings.Join(words, " "))
		return errors.New("there is no command")
	}
	h.open = func(a Action) error {
		mu.Lock()
		defer mu.Unlock()
		did = append(did, fmt.Sprint("open ", a))
		return nil
	}
	f, call := up(t, files, b, h)
	call(msgLook, 0, 0)
	click := func(a Action, how uintptr) []string {
		t.Helper()
		b.mu.Lock()
		b.choose, b.menus = a, nil
		b.mu.Unlock()
		call(msgIcon, 0, how|1<<16)
		b.mu.Lock()
		defer b.mu.Unlock()
		if len(b.menus) != 1 {
			t.Fatalf("%d menus open", len(b.menus))
		}
		return b.menus[0]
	}
	want := []string{"0 win-2\tConnected, 2 ms bold", "0 ", "0 Jobs Here\t1 grey", "0 j1, R&&D grey", "0 ", "-1 Pause New Jobs", "0 ",
		fmt.Sprint(int(Overview), " Open Overview"), fmt.Sprint(int(Log), " Open Log"), fmt.Sprint(int(SignIn), " Start at Sign-In tick"), "0 ", "0 dmc-agent 9.9.9 grey", fmt.Sprint(int(Quit), " Quit")}
	for _, how := range []uintptr{ninSelect, ninKeySelect, wmContextMenu} {
		if got := click(None, how); !slices.Equal(got, want) {
			t.Fatalf("%x:\n%q\nwant\n%q", how, got, want)
		}
	}
	call(msgIcon, 0, wmMouseMove|1<<16)
	if len(b.menus) != 1 {
		t.Error("pointing opens the menu")
	}
	happens := func(want string) {
		t.Helper()
		until(t, want, func() bool { mu.Lock(); defer mu.Unlock(); return slices.Contains(did, want) })
	}
	click(Log, ninSelect)
	happens(fmt.Sprint("open ", Log))
	click(Overview, ninSelect)
	happens(fmt.Sprint("open ", Overview))
	for a, words := range map[Action]string{PauseHour: "pause 1h", PauseDay: "pause 8h", PauseOpen: "pause until-resumed", Resume: "resume"} {
		click(a, ninSelect)
		happens(words)
	}
	until(t, "said that it failed", func() bool { return f.m.now().Failed == "That did not work: there is no command" })
	if got := click(SignIn, ninSelect); !slices.Contains(got, "0 That did not work: there is no command grey") {
		t.Errorf("after a command that failed: %q", got)
	}
	until(t, "turned off", func() bool { s := f.m.now(); return !*s.SignIn && s.Failed == "" })
	if got := click(None, ninSelect); !slices.Contains(got, fmt.Sprint(int(SignIn), " Start at Sign-In")) {
		t.Errorf("turned off: %q", got)
	}

	write("up", `,"jobs":[{"id":"j1","project":"R&D","machine":"win-2"}],"offer":{"version":"9.10.0","size":5,"sha256":"ab"}`)
	f.m.look()
	if got := click(Update, ninSelect); !slices.Contains(got, "-1 Update to 9.10.0") {
		t.Errorf("a newer program: %q", got)
	}
	happens("update 9.10.0")

	const question = "? A job runs here. It goes on, but nobody measures it, and this computer takes no new job."
	click(Quit, ninSelect)
	if !b.has(question) || f.quit || b.has("delete") {
		t.Errorf("after Quit and no: %q", b.log)
	}
	b.yes = true
	click(Quit, ninSelect)
	if !f.quit || !b.has("delete") {
		t.Errorf("after Quit and yes: %q", b.log)
	}
}

func TestQuitWithoutAJobAsksNothing(t *testing.T) {
	files, write := place(t)
	write("up", `,"jobs":[{"id":"j1"}]`)
	b := &board{choose: Quit}
	f, call := up(t, files, b, still())
	call(msgLook, 0, 0)
	write("up", "") // it has ended since the last look
	call(msgIcon, 0, ninSelect|1<<16)
	if !f.quit || strings.Contains(strings.Join(b.log, ""), "?") {
		t.Errorf("%q", b.log)
	}
}

// The picture in the taskbar is the embedded one, pixel by pixel.
func TestIconOfWindows(t *testing.T) {
	gdi := windows.NewLazySystemDLL("gdi32.dll")
	for _, name := range states {
		for _, size := range sizes {
			b, _ := picture(name, size)
			icon, err := newIcon(b, size)
			if err != nil {
				t.Fatal(name, size, err)
			}
			var info struct {
				icon, x, y  uint32
				mask, color windows.Handle
			}
			user32.NewProc("GetIconInfo").Call(uintptr(icon), uintptr(unsafe.Pointer(&info)))
			head := struct {
				size          uint32
				width, height int32
				planes, bits  uint16
				rest          [6]uint32
			}{size: 40, width: int32(size), height: -int32(size), planes: 1, bits: 32}
			pixels := make([]byte, 4*size*size)
			dc, _, _ := gdi.NewProc("CreateCompatibleDC").Call(0)
			lines, _, _ := gdi.NewProc("GetDIBits").Call(dc, uintptr(info.color), 0, uintptr(size), uintptr(unsafe.Pointer(&pixels[0])), uintptr(unsafe.Pointer(&head)), 0)
			gdi.NewProc("DeleteDC").Call(dc)
			gdi.NewProc("DeleteObject").Call(uintptr(info.color))
			gdi.NewProc("DeleteObject").Call(uintptr(info.mask))
			procDestroyIcon.Call(uintptr(icon))
			if int(lines) != size {
				t.Fatalf("%s in %d pixels has %d lines", name, size, lines)
			}
			want, worst := drawn(name, size), 0
			for i := range size * size {
				a := int(want.Pix[4*i+3])
				for c := range 4 {
					w := a // B, G, R with the alpha in them, and the alpha
					if c < 3 {
						w = int(want.Pix[4*i+2-c])
						if a < 255 {
							continue // Windows may keep them with or without it
						}
					}
					worst = max(worst, w-int(pixels[4*i+c]), int(pixels[4*i+c])-w)
				}
			}
			if worst > 1 {
				t.Errorf("%s in %d pixels: %d off", name, size, worst)
			}
		}
	}
}

func TestTasks(t *testing.T) {
	const xml = `<?xml version="1.0" encoding="UTF-16"?><Task><Triggers><LogonTrigger><Enabled>false</Enabled></LogonTrigger></Triggers><Settings>%s</Settings></Task>`
	tasks := map[string]string{}
	var changed []string
	s := scheduler(func(words ...string) (string, error) {
		task := words[2]
		if words[0] == "/run" {
			changed = append(changed, "run "+task)
			return "", nil
		}
		text, ok := tasks[task]
		if !ok {
			return "", errors.New("ERROR: The system cannot find the file specified.")
		}
		if words[0] == "/query" {
			return fmt.Sprintf(xml, text), nil
		}
		changed = append(changed, words[0]+" "+task)
		tasks[task] = map[string]string{"/enable": "<Enabled>true</Enabled>", "/disable": "<Enabled>false</Enabled>"}[words[3]]
		return "", nil
	})
	files, write := place(t)
	var said []string
	typed := func() error {
		said, changed = nil, nil
		return call(Options{Files: files}, s, func(text string) { said = append(said, text) })
	}
	if s.signIn() != nil {
		t.Error("a task that is not there")
	}
	if err := typed(); err == nil || !strings.Contains(err.Error(), "dmc-agent install") || changed != nil {
		t.Errorf("typed without a task: %v, %v", err, changed)
	}
	tasks[agentTask] = "<Priority>7</Priority>"
	if on := s.signIn(); on == nil || !*on {
		t.Error("a task without the word is on")
	}
	if err := s.set(false); err != nil || *s.signIn() || !slices.Equal(changed, []string{"/change " + agentTask}) {
		t.Errorf("turned off: %v, %q", err, changed)
	}
	tasks[serverTask] = "<Enabled> false </Enabled>"
	if err := typed(); err != nil || !slices.Equal(changed, []string{"/change dmc-agent", "/change dmc-ssh", "run dmc-agent"}) || len(said) != 2 || said[0] != "Start at Sign-In was off. It is on again." {
		t.Errorf("typed after it was turned off: %v, %q, %q", err, changed, said)
	}
	if err := typed(); err != nil || !slices.Equal(changed, []string{"run dmc-agent"}) || len(said) != 1 {
		t.Errorf("typed when it is on: %v, %q, %q", err, changed, said)
	}
	write("lost", "")
	const perhaps = "If the agent still runs, it goes on. If not, it starts now, with its icon. When no icon comes, sign out and in again."
	if err := typed(); err != nil || !slices.Equal(changed, []string{"run dmc-agent"}) || !slices.Equal(said, []string{perhaps}) { // its guard may have been killed just now
		t.Errorf("typed with a new status: %v, %q, %q", err, changed, said)
	}
	if err := os.WriteFile(files.Status, []byte(`{"format":2,"at":"2020-01-01T00:00:00Z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := typed(); err != nil || !slices.Equal(changed, []string{"run dmc-agent"}) || !slices.Equal(said, []string{"The agent starts, and its icon comes with it."}) {
		t.Errorf("typed with an old status of another format: %v, %q, %q", err, changed, said)
	}
	s = func(words ...string) (string, error) {
		if words[0] == "/query" {
			return fmt.Sprintf(xml, ""), nil
		}
		return "", errors.New("Access is denied.")
	}
	if err := s.set(false); err == nil || !strings.Contains(err.Error(), "the task dmc-agent: Access is denied.") {
		t.Error(err)
	}
}

// ---- with processes ----

func init() {
	// icon is a process with an icon on a board, which writes what happens into a file.
	roles["icon"] = func(args []string) int {
		files := host.Files{Config: filepath.Join(args[0], "agent.toml"), Status: filepath.Join(args[0], "status.json")}
		b := &board{write: func(line string) { note(args[0], line) }, yes: true}
		if len(args) > 2 {
			b.choose = Quit
			go func() {
				for !b.has("add") {
					time.Sleep(10 * time.Millisecond)
				}
				faces.Range(func(window, _ any) bool {
					procPostMessage.Call(uintptr(window.(windows.HWND)), msgIcon, 0, ninSelect|1<<16)
					return true
				})
			}()
		}
		note(args[0], "start")
		return appear(Options{Files: files, Say: func(text string) { fmt.Fprintln(os.Stderr, text) }}, still(), b.screen(), os.Stdin, args[1], os.Exit)
	}
	// stuck is one whose window does nothing any more.
	roles["stuck"] = func(args []string) int {
		files := host.Files{Config: filepath.Join(args[0], "agent.toml"), Status: filepath.Join(args[0], "status.json")}
		s := (&board{}).screen()
		s.size = func() int {
			note(args[0], "hangs")
			time.Sleep(time.Minute)
			return 16
		}
		return appear(Options{Files: files, Say: func(string) {}}, still(), s, os.Stdin, args[1], os.Exit)
	}
	// agent has an icon beside it, as dmc-agent does.
	roles["agent"] = func(args []string) int {
		if Keep(context.Background(), icon(args...), func(text string) { note(args[0], "say "+text) }) {
			note(args[0], "quit")
		}
		return 0
	}
	// tell writes whether it has a terminal of its own, and goes on for a while.
	roles["tell"] = func(args []string) int {
		var mode uint32
		text := "a terminal"
		if err := windows.GetConsoleMode(windows.Handle(os.Stdin.Fd()), &mode); err != nil {
			text = "no terminal: " + err.Error()
		}
		note(args[0], text)
		time.Sleep(20 * time.Second)
		return 0
	}
	// opener opens such a program in a window of its own, and ends.
	roles["opener"] = func(args []string) int {
		self, _ := os.Executable()
		if err := openConsole(self, windows.SW_HIDE, "tell", args[0]); err != nil {
			note(args[0], err.Error())
			return 1
		}
		return 0
	}
}

func icon(args ...string) func() *exec.Cmd {
	return func() *exec.Cmd {
		self, _ := os.Executable()
		c := exec.Command(self, append([]string{"icon"}, args...)...)
		Apart(c)
		return c
	}
}

func ended(pid int) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return true
	}
	defer windows.CloseHandle(h)
	r, _ := windows.WaitForSingleObject(h, 0)
	return r == windows.WAIT_OBJECT_0
}

func only(t *testing.T) string {
	return fmt.Sprintf(`Local\dmc-test-tray-%d-%s`, os.Getpid(), t.Name())
}

func TestTheIconOfAnAgent(t *testing.T) {
	files, write := place(t)
	dir := filepath.Dir(files.Status)
	write("up", "")
	self, _ := os.Executable()
	start := func() *exec.Cmd {
		t.Helper()
		c := exec.Command(self, "agent", dir, only(t))
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Process.Kill(); c.Wait() })
		return c
	}
	first := start()
	until(t, "an icon", func() bool { return len(noted(dir, "add")) == 1 })
	icon1 := noted(dir, "add")[0]

	// The icon dies: another one comes.
	p, err := os.FindProcess(icon1)
	if err != nil {
		t.Fatal(err)
	}
	p.Kill()
	until(t, "another icon", func() bool { return len(noted(dir, "add")) == 2 })
	icon2 := noted(dir, "add")[1]

	// The next agent is there before the icon of the one before has gone: the new icon waits.
	second := start()
	until(t, "a process for the third icon", func() bool { return len(noted(dir, "start")) == 3 })
	time.Sleep(time.Second)
	if n := len(noted(dir, "add")); n != 2 {
		t.Fatalf("%d icons, and the second one has not gone", n)
	}
	// The agent is killed: its icon goes by itself, and only then the new one comes.
	first.Process.Kill()
	first.Wait()
	until(t, "the third icon", func() bool { return len(noted(dir, "add")) == 3 })
	if gone := noted(dir, "delete"); !slices.Equal(gone, []int{icon2}) {
		t.Errorf("taken away: %v, want that of %d", gone, icon2)
	}
	until(t, "ended", func() bool { return ended(icon2) })
	icon3 := noted(dir, "add")[2]
	second.Process.Kill()
	second.Wait()
	until(t, "ended", func() bool { return ended(icon3) })
}

func TestQuitEndsBoth(t *testing.T) {
	files, write := place(t)
	dir := filepath.Dir(files.Status)
	write("up", `,"jobs":[{"id":"j1"}]`)
	self, _ := os.Executable()
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	c := exec.CommandContext(ctx, self, "agent", dir, only(t), "quit")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(noted(dir, "quit")) != 1 || len(noted(dir, "add")) != 1 || len(noted(dir, "delete")) != 1 {
		b, _ := os.ReadFile(filepath.Join(dir, "log"))
		t.Errorf("%s", b)
	}
}

// The agent ends in order: the icon goes at once, and is not started again.
func TestTheAgentEnds(t *testing.T) {
	files, write := place(t)
	dir := filepath.Dir(files.Status)
	write("up", "")
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan bool)
	go func() { done <- Keep(ctx, icon(dir, only(t)), func(text string) { t.Log(text) }) }()
	until(t, "an icon", func() bool { return len(noted(dir, "add")) == 1 })
	stop()
	began := time.Now()
	if <-done || time.Since(began) > closeTime || len(noted(dir, "delete")) != 1 {
		t.Errorf("after %s: deleted %d times", time.Since(began), len(noted(dir, "delete")))
	}
}

// The window hangs when the pipe breaks: the process ends all the same, without anybody to kill it.
func TestAWindowThatHangs(t *testing.T) {
	files, write := place(t)
	dir := filepath.Dir(files.Status)
	write("up", "")
	self, _ := os.Executable()
	c := exec.Command(self, "stuck", dir, only(t))
	pipe, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer time.AfterFunc(20*time.Second, func() { c.Process.Kill() }).Stop()
	until(t, "hanging", func() bool { return len(noted(dir, "hangs")) == 1 })
	pipe.Close()
	if err := c.Wait(); err != nil {
		t.Errorf("it ends with %v", err)
	}
}

// What the menu opens has a window that it can read from, and goes on without the icon and without the guard of the agent.
func TestWhatIsOpenedStays(t *testing.T) {
	dir := t.TempDir()
	self, _ := os.Executable()
	guarded := exec.Command(self, "opener", dir)
	Apart(guarded)
	if err := host.Guard(func() *exec.Cmd { return guarded }, time.Second, func(text string) { t.Error(text) }); err != nil {
		t.Fatal(err)
	}
	until(t, "opened", func() bool { b, _ := os.ReadFile(filepath.Join(dir, "log")); return strings.HasSuffix(string(b), "\n") })
	pids := noted(dir, "a terminal")
	if len(pids) != 1 {
		b, _ := os.ReadFile(filepath.Join(dir, "log"))
		t.Fatalf("%s", b)
	}
	time.Sleep(500 * time.Millisecond)
	if ended(pids[0]) {
		t.Error("it has ended with the one that opened it")
	}
	if p, err := os.FindProcess(pids[0]); err == nil {
		p.Kill()
		p.Wait()
	}
}
