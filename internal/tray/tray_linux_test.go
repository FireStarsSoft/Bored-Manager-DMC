package tray

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
)

// street is a bus of its own, with nothing on it but what a test puts there.
type street struct {
	*testing.T
	address string
	daemon  *exec.Cmd
}

func newStreet(t *testing.T) *street {
	program, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("there is no dbus-daemon here")
	}
	dir := t.TempDir()
	config := filepath.Join(dir, "bus.conf")
	text := `<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN" "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig><type>session</type><listen>unix:path=` + dir + `/bus</listen>
<policy context="default"><allow send_destination="*" eavesdrop="true"/><allow eavesdrop="true"/><allow own="*"/></policy></busconfig>`
	if err := os.WriteFile(config, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &street{T: t, daemon: exec.Command(program, "--config-file="+config, "--nofork", "--print-address")}
	out, err := s.daemon.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	s.daemon.Stderr = os.Stderr
	if err := s.daemon.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.stop)
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	s.address = strings.TrimSpace(line)
	return s
}

func (s *street) stop() {
	s.daemon.Process.Kill()
	s.daemon.Wait()
}

func (s *street) dial(o ...dbus.ConnOption) (*dbus.Conn, error) { return dbus.Dial(s.address, o...) }

// panel is the part of a desktop that shows icons.
type panel struct {
	*street
	conn *dbus.Conn
	mu   sync.Mutex
	came []string // the icons that were registered
	host bool     // something shows them
	sign chan *dbus.Signal
}

func (s *street) panel(host bool) *panel {
	s.Helper()
	conn, err := connect(s.dial)
	if err != nil {
		s.Fatal(err)
	}
	p := &panel{street: s, conn: conn, host: host, sign: make(chan *dbus.Signal, 1000)}
	s.Cleanup(func() { conn.Close() })
	conn.Signal(p.sign)
	for _, face := range []string{itemFace, menuFace} {
		if err := conn.AddMatchSignal(dbus.WithMatchInterface(face)); err != nil {
			s.Fatal(err)
		}
	}
	conn.ExportMethodTable(map[string]any{"RegisterStatusNotifierItem": func(name string) *dbus.Error {
		p.mu.Lock()
		p.came = append(p.came, name)
		p.mu.Unlock()
		return nil
	}}, watcherPath, watcherName)
	conn.ExportMethodTable(properties(watcherName, func() map[string]any {
		p.mu.Lock()
		defer p.mu.Unlock()
		return map[string]any{"IsStatusNotifierHostRegistered": p.host}
	}), watcherPath, propsFace)
	if _, err := conn.RequestName(watcherName, dbus.NameFlagDoNotQueue); err != nil {
		s.Fatal(err)
	}
	return p
}

// icon waits for the registration and gives the name of the icon on the bus.
func (p *panel) icon() string {
	p.Helper()
	until(p.T, "registered", func() bool { p.mu.Lock(); defer p.mu.Unlock(); return len(p.came) > 0 })
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.came) != 1 {
		p.Errorf("registered: %q", p.came)
	}
	return p.came[0]
}

func (p *panel) ask(icon, path, method string, into []any, args ...any) {
	p.Helper()
	if err := p.conn.Object(icon, dbus.ObjectPath(path)).Call(method, 0, args...).Store(into...); err != nil {
		p.Fatalf("%s: %v", method, err)
	}
}

func (p *panel) prop(icon, path, face, name string) any {
	p.Helper()
	var v dbus.Variant
	p.ask(icon, path, propsFace+".Get", []any{&v}, face, name)
	return v.Value()
}

type shownLine struct {
	ID    int32
	Props map[string]dbus.Variant
	More  []dbus.Variant
}

// menu is the menu as a panel gets it, with the number of each text.
func (p *panel) menu(icon string) (lines []string, numbers map[string]int32) {
	p.Helper()
	var revision uint32
	var root shownLine
	p.ask(icon, menuPath, menuFace+".GetLayout", []any{&revision, &root}, int32(0), int32(-1), []string{})
	numbers = map[string]int32{}
	seen := map[int32]bool{}
	var walk func(l shownLine, indent string)
	walk = func(l shownLine, indent string) {
		if seen[l.ID] {
			p.Errorf("two lines have the number %d", l.ID)
		}
		seen[l.ID] = true
		label, _ := l.Props["label"].Value().(string)
		line := indent + label
		if kind, _ := l.Props["type"].Value().(string); kind == "separator" {
			line = indent + "-"
		}
		if on, ok := l.Props["enabled"].Value().(bool); ok && !on {
			line += " (info)"
		}
		if v, ok := l.Props["toggle-state"].Value().(int32); ok {
			line += fmt.Sprintf(" [%d]", v)
		}
		if l.ID != 0 {
			lines = append(lines, line)
			numbers[label] = l.ID
			indent += "  "
		}
		for _, m := range l.More {
			var c shownLine
			if err := dbus.Store([]any{m.Value()}, &c); err != nil {
				p.Fatal(err)
			}
			walk(c, indent)
		}
	}
	walk(root, "")
	return lines, numbers
}

func (p *panel) signal(name string) *dbus.Signal {
	p.Helper()
	for end := time.After(10 * time.Second); ; {
		select {
		case s := <-p.sign:
			if strings.HasSuffix(s.Name, "."+name) {
				return s
			}
		case <-end:
			p.Fatalf("no %s", name)
		}
	}
}

type running struct {
	ended chan error
	stop  context.CancelFunc
	mu    sync.Mutex
	told  []string
	again []string
}

func (r *running) all() (told, again []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.told), slices.Clone(r.again)
}

func (s *street) start(files host.Files, h hands, tried string, wait time.Duration) *running {
	ctx, stop := context.WithCancel(context.Background())
	r := &running{ended: make(chan error, 1), stop: stop}
	s.Cleanup(stop)
	o := Options{Files: files, Self: []string{"/opt/dmc-agent"}, Say: func(text string) { s.Log(text) }}
	go func() {
		r.ended <- show(ctx, o, h, tried, func(text string) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.told = append(r.told, text)
		}, s.dial, wait, func(_ Options, version string) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.again = append(r.again, version)
			return nil
		})
	}()
	return r
}

func (r *running) over(t *testing.T) {
	t.Helper()
	select {
	case err := <-r.ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the icon is still there")
	}
}

func TestIconOnABus(t *testing.T) {
	s := newStreet(t)
	p := s.panel(true)
	files, write := place(t)
	write("up", `,"jobs":[{"id":"j1","project":"a_b","machine":"win-2"}],"here":[{"machine":"win-2","id":"m5"}]`)
	h := still()
	var mu sync.Mutex
	var did []string
	h.agent = func(words ...string) error {
		mu.Lock()
		defer mu.Unlock()
		did = append(did, strings.Join(words, " "))
		return nil
	}
	r := s.start(files, h, "", time.Minute)
	icon := p.icon()
	if want := fmt.Sprintf("org.kde.StatusNotifierItem-%d-1", os.Getpid()); icon != want {
		t.Errorf("it is %s, want %s", icon, want)
	}

	// What a panel reads of the icon.
	if v := p.prop(icon, itemPath, itemFace, "ItemIsMenu"); v != true {
		t.Errorf("ItemIsMenu is %v", v)
	}
	if v := p.prop(icon, itemPath, itemFace, "Menu"); v != dbus.ObjectPath(menuPath) {
		t.Errorf("Menu is %v", v)
	}
	call := p.conn.Object(icon, itemPath).Call(propsFace+".GetAll", 0, itemFace)
	if call.Err != nil {
		t.Fatal(call.Err)
	}
	all := call.Body[0].(map[string]dbus.Variant)
	if got := all["IconPixmap"].Signature().String(); got != "a(iiay)" {
		t.Errorf("the pictures are %s", got)
	}
	if got := all["ToolTip"].Signature().String(); got != "(sa(iiay)ss)" {
		t.Errorf("the tip is %s", got)
	}
	if tip := fmt.Sprint(all["ToolTip"].Value()); !strings.Contains(tip, "win-2: connected, 2 ms, 1 job") {
		t.Errorf("the tip is %s", tip)
	}
	var list []pixels
	if err := dbus.Store([]any{all["IconPixmap"].Value()}, &list); err != nil || len(list) != 4 {
		t.Fatalf("%d pictures, %v", len(list), err)
	}
	for i, size := range sizes {
		want := drawn(Busy, size)
		if int(list[i].Width) != size || len(list[i].Data) != 4*size*size {
			t.Fatalf("picture %d: %d wide, %d bytes", i, list[i].Width, len(list[i].Data))
		}
		middle := size/2*size + size/2 // in the block of the job
		px := list[i].Data[4*middle:][:4]
		if w := want.Pix[4*middle:]; px[0] != w[3] || px[1] != w[0] || px[2] != w[1] || px[3] != w[2] {
			t.Errorf("in the middle of %d: %x, want A R G B of %x", size, px, w[:4])
		}
	}

	lines, numbers := p.menu(icon)
	want := []string{"m5 win-2: Connected, 2 ms (info)", "-", "Jobs Here: 1 (info)", "j1, a__b (info)", "-", "Pause New Jobs", "  For 1 Hour", "  For 8 Hours", "  Until I Resume", "-", "Show This Icon at Sign-In [1]", "-", "dmc-agent dev (info)", "Hide This Icon"}
	if !slices.Equal(lines, want) {
		t.Errorf("the menu is\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	var part shownLine
	var revision uint32
	p.ask(icon, menuPath, menuFace+".GetLayout", []any{&revision, &part}, numbers["Pause New Jobs"], int32(1), []string{"label"})
	if len(part.More) != 3 {
		t.Errorf("the lines behind Pause: %+v", part)
	}
	if p.ask(icon, menuPath, menuFace+".GetLayout", []any{&revision, &part}, int32(0), int32(0), []string{}); len(part.More) != 0 {
		t.Errorf("no level: %+v", part)
	}
	var v dbus.Variant
	p.ask(icon, menuPath, menuFace+".GetProperty", []any{&v}, numbers["Hide This Icon"], "label")
	if v.Value() != "Hide This Icon" {
		t.Errorf("one property: %v", v)
	}
	var group []node
	p.ask(icon, menuPath, menuFace+".GetGroupProperties", []any{&group}, []int32{int32(Quit), int32(SignIn)}, []string{})
	if len(group) != 2 {
		t.Errorf("a group: %+v", group)
	}
	if err := p.conn.Object(icon, menuPath).Call(menuFace+".GetLayout", 0, int32(77), int32(-1), []string{}).Err; err == nil {
		t.Error("a line that is not there has a layout")
	}

	// Another number in it is not another menu; another line is.
	click := func(text string) {
		t.Helper()
		p.ask(icon, menuPath, menuFace+".Event", nil, numbers[text], "clicked", dbus.MakeVariant(0), uint32(0))
	}
	write("lost", `,"jobs":[{"id":"j1","project":"a_b","machine":"win-2"}],"here":[{"machine":"win-2","id":"m5"}]`)
	p.signal("NewIcon")
	p.signal("LayoutUpdated")
	time.Sleep(1100 * time.Millisecond) // lost for one more second
	var update bool
	if p.ask(icon, menuPath, menuFace+".AboutToShow", []any{&update}, int32(0)); update {
		t.Error("the same lines with another time are another menu")
	}
	p.signal("ItemsPropertiesUpdated")

	click("For 8 Hours")
	until(t, "paused", func() bool { mu.Lock(); defer mu.Unlock(); return slices.Equal(did, []string{"pause 8h"}) })
	click("Show This Icon at Sign-In")
	until(t, "the tick away", func() bool {
		lines, _ := p.menu(icon)
		return slices.Contains(lines, "Show This Icon at Sign-In [0]")
	})
	p.ask(icon, menuPath, menuFace+".Event", nil, numbers["Hide This Icon"], "hovered", dbus.MakeVariant(0), uint32(0))
	click("Jobs Here: 1") // nothing
	click("Hide This Icon")
	r.over(t)
	var on bool
	if p.ask("org.freedesktop.DBus", "/org/freedesktop/DBus", "org.freedesktop.DBus.NameHasOwner", []any{&on}, icon); on {
		t.Error("the icon is still on the bus")
	}
	if told, again := r.all(); len(told) != 1 || again != nil {
		t.Errorf("told %q, again %q", told, again)
	}
}

// The menu is open while the door gets another program. A click on the line of before is a yes to what stood there.
func TestTheOfferChangesUnderAnOpenMenu(t *testing.T) {
	s := newStreet(t)
	files, write := place(t)
	h := still()
	did := make(chan string, 10)
	h.agent = func(words ...string) error { did <- strings.Join(words, " "); return nil }
	offers := func(version string) {
		write("up", `,"offer":{"version":"`+version+`","size":5,"sha256":"ab"}`)
	}
	offers("0.4.0")
	p := s.panel(true)
	s.start(files, h, "", 3*time.Second)
	icon := p.icon()
	_, before := p.menu(icon)
	offers("0.5.0")
	p.signal("LayoutUpdated") // from the look that comes by itself
	_, after := p.menu(icon)
	const line = "Update When No Job Runs"
	for _, c := range []struct {
		number int32
		want   string
	}{{before[line], "update 0.4.0"}, {after[line], "update 0.5.0"}} {
		p.ask(icon, menuPath, menuFace+".Event", nil, c.number, "clicked", dbus.MakeVariant(0), uint32(0))
		select {
		case got := <-did:
			if got != c.want {
				t.Errorf("a click on %d: %q, want %q", c.number, got, c.want)
			}
		case <-time.After(10 * time.Second):
			t.Errorf("a click on %d does nothing", c.number)
		}
	}
}

// The panel goes away and comes back: the icon waits, and registers again.
func TestThePanelStartsAgain(t *testing.T) {
	s := newStreet(t)
	files, write := place(t)
	write("up", "")
	r := s.start(files, still(), "", 3*time.Second)
	time.Sleep(time.Second)
	p := s.panel(true) // it comes later than the icon
	icon := p.icon()
	p.conn.Close()
	time.Sleep(5 * time.Second) // longer than it waits for the first one
	select {
	case err := <-r.ended:
		t.Fatalf("the icon has ended with the panel: %v", err)
	default:
	}
	write("up", "")
	next := s.panel(true)
	if again := next.icon(); again != icon {
		t.Errorf("it comes back as %s, and was %s", again, icon)
	}
	if lines, _ := next.menu(icon); len(lines) < 5 {
		t.Errorf("its menu: %q", lines)
	}
	// Two looks later it has not registered once more.
	time.Sleep(2*looks + looks/2)
	next.icon()
	next.conn.Close() // and a panel that is back before anybody looks
	s.panel(true).icon()
	s.stop() // the session is over
	r.over(t)
}

func TestNoPanel(t *testing.T) {
	s := newStreet(t)
	files, write := place(t)
	write("up", "")
	for _, watcher := range []bool{false, true} { // without one, and with one that shows nothing
		if watcher {
			s.panel(false)
		}
		began := time.Now()
		r := s.start(files, still(), "", 3*time.Second)
		r.over(t)
		if told, _ := r.all(); !slices.Equal(told, []string{"This desktop shows no such icons. Use: dmc-agent status"}) || time.Since(began) < 3*time.Second {
			t.Errorf("after %s: %q", time.Since(began), told)
		}
	}
	s.address = "unix:path=/nowhere/bus"
	r := s.start(files, still(), "", time.Hour)
	r.over(t)
	if told, _ := r.all(); len(told) != 1 || told[0] != noIcons {
		t.Errorf("without a bus: %q", told)
	}
}

// A bus that takes the connection and then says nothing does not hold the icon for ever.
func TestABusThatIsSilent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bus")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	s := &street{T: t, address: "unix:path=" + path}
	files, _ := place(t)
	r := s.start(files, still(), "", time.Hour)
	r.over(t)
	if told, _ := r.all(); !slices.Equal(told, []string{noIcons}) {
		t.Errorf("%q", told)
	}
}

func TestOnlyOneIcon(t *testing.T) {
	s := newStreet(t)
	p := s.panel(true)
	files, write := place(t)
	write("up", "")
	first := s.start(files, still(), "", time.Minute)
	p.icon()
	second := s.start(files, still(), "", time.Minute)
	second.over(t)
	if told, _ := second.all(); !slices.Equal(told, []string{"The icon is there already."}) {
		t.Errorf("%q", told)
	}
	p.icon() // still one
	first.stop()
	first.over(t)
}

// The agent is another one than the icon: that was started again from its file, once for each version.
func TestAnotherVersion(t *testing.T) {
	s := newStreet(t)
	p := s.panel(true)
	files, write := place(t)
	version := func(v string) {
		t.Helper()
		write("up", "")
		b, _ := os.ReadFile(files.Status)
		if err := os.WriteFile(files.Status, []byte(strings.Replace(string(b), `"version":"dev"`, `"version":"`+v+`"`, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	version("2.0.0")
	r := s.start(files, still(), "1.0.0", time.Minute)
	r.over(t)
	if _, again := r.all(); !slices.Equal(again, []string{"2.0.0"}) {
		t.Errorf("started again for %q", again)
	}
	version("2.0.0")
	r = s.start(files, still(), "2.0.0", time.Minute) // which did not help
	icon := p.icon()
	time.Sleep(looks + looks/2)
	if _, again := r.all(); again != nil {
		t.Errorf("started again for %q", again)
	}
	// A format that nobody knows here. It is tried once too.
	if err := os.WriteFile(files.Status, []byte(`{"format":2,"version":"2.0.0"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	until(t, "the word of it", func() bool {
		lines, _ := p.menu(icon)
		return slices.Equal(lines, []string{"Sign out and in again to update this icon (info)"})
	})
	if err := os.WriteFile(files.Status, []byte(`{"format":2,"version":"3.0.0"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r.over(t)
	if _, again := r.all(); !slices.Equal(again, []string{"3.0.0"}) {
		t.Errorf("started again for %q", again)
	}
}

func TestAutostart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config", "autostart", "x.desktop")
	self := []string{`/opt/my $5 "100%" \ dir/dmc-agent`}
	if autostarts(path) || setAutostart(path, self, false) != nil || exists(path) {
		t.Error("without a file it is off, and stays so")
	}
	if err := setAutostart(path, self, true); err != nil || !autostarts(path) {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !Starts(path, self[0]) || Starts(path, "/opt/my") || Starts(path+"x", self[0]) {
		t.Error("nobody can tell which program it starts")
	}
	if want := `Exec="/opt/my \\$5 \\"100%%\\" \\\\ dir/dmc-agent" tray` + "\n"; !strings.Contains(string(b), want) || !strings.HasPrefix(string(b), "[Desktop Entry]\nType=Application\n") {
		t.Errorf("%s\nwant %s", b, want)
	}
	first := string(b)
	if err := setAutostart(path, self, false); err != nil || autostarts(path) {
		t.Error("it is not off", err)
	}
	if b, _ := os.ReadFile(path); string(b) != strings.Replace(first, "[Desktop Entry]\n", "[Desktop Entry]\nHidden=true\n", 1) {
		t.Errorf("turned off:\n%s", b)
	}
	if err := newAutostart(path, "/other"); err != nil || autostarts(path) {
		t.Error("an install turns it on again", err)
	}
	if err := setAutostart(path, self, true); err != nil || !autostarts(path) {
		t.Error("it is not on again", err)
	}
	if b, _ := os.ReadFile(path); string(b) != first {
		t.Errorf("on again:\n%s", b)
	}
	const theirs = "# mine\n[Desktop Entry]\nExec=x\nX-GNOME-Autostart-enabled = false\n[Other]\nHidden=true"
	if err := os.WriteFile(path, []byte(theirs), 0o644); err != nil || autostarts(path) {
		t.Error("one that GNOME has turned off is on", err)
	}
	if err := setAutostart(path, self, true); err != nil || !autostarts(path) {
		t.Error(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "# mine\n[Desktop Entry]\nExec=x\n[Other]\nHidden=true\n" {
		t.Errorf("the lines of somebody else:\n%s", b)
	}
}

func TestStatusOfAnotherFormat(t *testing.T) {
	files, _ := place(t)
	m := newModel(Options{Files: files, Say: func(string) {}}, still())
	if v := other(m, ""); v != "" {
		t.Errorf("without a status: %q", v)
	}
}
