package tray

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image/color"
	"image/png"
	"os"
	"reflect"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

// The names of the two protocols: that of an icon, and that of its menu. The desktop draws both.
const (
	watcherName = "org.kde.StatusNotifierWatcher"
	watcherPath = "/StatusNotifierWatcher"
	itemFace    = "org.kde.StatusNotifierItem"
	itemPath    = "/StatusNotifierItem"
	menuFace    = "com.canonical.dbusmenu"
	menuPath    = "/MenuBar"
	propsFace   = "org.freedesktop.DBus.Properties"
	// ownName belongs to the one icon of this user in this session.
	ownName = "io.github.firestarssoft.dmc_agent_tray"
)

// others is the first number of a line without an action. One with an action has the number of that.
const others = 100

// item is the icon on a bus. The bus calls its methods from goroutines of its own.
type item struct {
	m    *model
	conn *dbus.Conn
	name string
	quit chan struct{} // closed when the user wants the icon to go

	mu       sync.Mutex // guards what follows
	sight    sight
	lines    []Line
	offers   offers
	revision uint32
	once     sync.Once
}

type sight struct{ picture, tip string }

var errOther = errors.New("the icon is there already")

// newItem puts an icon on the bus. Nobody shows it before it is registered.
func newItem(conn *dbus.Conn, m *model) (*item, error) {
	for end := time.Now().Add(looks); ; time.Sleep(looks / 20) {
		r, err := conn.RequestName(ownName, dbus.NameFlagDoNotQueue)
		switch {
		case err != nil:
			return nil, err
		case r == dbus.RequestNameReplyPrimaryOwner:
		case time.Now().After(end): // the one that has become this program may just be going
			return nil, errOther
		default:
			continue
		}
		break
	}
	t := &item{m: m, conn: conn, name: fmt.Sprintf("%s-%d-1", itemFace, os.Getpid()), quit: make(chan struct{}), revision: 1}
	t.sight, t.lines = t.seen()
	click := func(int32, int32) *dbus.Error { return nil } // the desktop opens the menu, because ItemIsMenu says so
	for _, e := range []struct {
		path, face string
		methods    map[string]any
	}{
		{itemPath, itemFace, map[string]any{"ContextMenu": click, "Activate": click, "SecondaryActivate": click, "Scroll": func(int32, string) *dbus.Error { return nil }}},
		{itemPath, propsFace, properties(itemFace, t.itemProps)},
		{menuPath, menuFace, map[string]any{
			"GetLayout": t.getLayout, "GetGroupProperties": t.getGroupProperties, "GetProperty": t.getProperty,
			"Event": t.event, "EventGroup": t.eventGroup, "AboutToShow": t.aboutToShow, "AboutToShowGroup": t.aboutToShowGroup,
		}},
		{menuPath, propsFace, properties(menuFace, func() map[string]any {
			return map[string]any{"Version": uint32(3), "TextDirection": "ltr", "Status": "normal", "IconThemePath": []string{}}
		})},
	} {
		if err := conn.ExportMethodTable(e.methods, dbus.ObjectPath(e.path), e.face); err != nil {
			return nil, err
		}
	}
	if _, err := conn.RequestName(t.name, dbus.NameFlagDoNotQueue); err != nil {
		return nil, err
	}
	return t, nil
}

// properties are the methods to read the properties of one interface. None of them can be set.
func properties(face string, all func() map[string]any) map[string]any {
	return map[string]any{
		"Get": func(of, name string) (dbus.Variant, *dbus.Error) {
			if v, ok := all()[name]; ok && of == face {
				return dbus.MakeVariant(v), nil
			}
			return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.UnknownProperty", []any{of + " has no " + name})
		},
		"GetAll": func(of string) (map[string]dbus.Variant, *dbus.Error) {
			list := map[string]dbus.Variant{}
			if of == face {
				for name, v := range all() {
					list[name] = dbus.MakeVariant(v)
				}
			}
			return list, nil
		},
		"Set": func(string, string, dbus.Variant) *dbus.Error {
			return dbus.NewError("org.freedesktop.DBus.Error.PropertyReadOnly", []any{"it can only be read"})
		},
	}
}

// pixels is a picture as the protocol wants it: a byte each for alpha, red, green and blue.
type pixels struct {
	Width, Height int32
	Data          []byte
}

var pictures = sync.OnceValue(func() map[string][]pixels {
	list := map[string][]pixels{}
	for _, name := range []string{Idle, Busy, Paused, Lost} {
		for _, size := range sizes { // the panel takes the one that fits
			b, _ := picture(name, size)
			m, err := png.Decode(bytes.NewReader(b))
			if err != nil {
				panic(err) // it was made with this program
			}
			p := pixels{int32(size), int32(size), nil}
			for y := range size {
				for x := range size {
					c := color.NRGBAModel.Convert(m.At(x, y)).(color.NRGBA)
					p.Data = binary.BigEndian.AppendUint32(p.Data, uint32(c.A)<<24|uint32(c.R)<<16|uint32(c.G)<<8|uint32(c.B))
				}
			}
			list[name] = append(list[name], p)
		}
	}
	return list
})

func (t *item) itemProps() map[string]any {
	t.mu.Lock()
	s := t.sight
	t.mu.Unlock()
	return map[string]any{
		"Category": "SystemServices", "Id": "dmc-agent", "Title": "Dev Machines", "Status": "Active", "WindowId": int32(0),
		"IconName": "", "IconThemePath": "", "IconPixmap": pictures()[s.picture],
		"OverlayIconName": "", "OverlayIconPixmap": []pixels{},
		"AttentionIconName": "", "AttentionIconPixmap": []pixels{}, "AttentionMovieName": "",
		"ToolTip": struct {
			Icon        string
			Picture     []pixels
			Title, Text string
		}{"", []pixels{}, s.tip, ""},
		"ItemIsMenu": true, "Menu": dbus.ObjectPath(menuPath),
	}
}

func (t *item) seen() (sight, []Line) {
	s, now := t.m.now(), time.Now()
	lines := Lines(s, Linux, now)
	t.mu.Lock()
	t.offers.number(lines)
	t.mu.Unlock()
	return sight{Picture(s, now), Tip(s, now)}, lines
}

// refresh tells the desktop what is new, and whether the menu has other lines now. When only words in them are other ones, a menu that is
// open stays open.
func (t *item) refresh() (other bool) {
	sight, lines := t.seen()
	t.mu.Lock()
	before, was := t.sight, t.lines
	t.sight, t.lines = sight, lines
	old, now := nodes(was), nodes(lines)
	var changed []node
	other = len(old) != len(now)
	for i := 0; i < len(now) && !other; i++ {
		a, b := old[i], now[i]
		for _, name := range []string{"type", "children-display", "toggle-type", "enabled"} {
			other = other || a.Props[name] != b.Props[name]
		}
		if other = other || a.ID != b.ID; !other && !reflect.DeepEqual(a.Props, b.Props) {
			changed = append(changed, node{b.ID, b.Props})
		}
	}
	if other {
		t.revision++
	}
	revision := t.revision
	t.mu.Unlock()
	if sight.picture != before.picture {
		t.conn.Emit(itemPath, itemFace+".NewIcon")
	}
	if sight.tip != before.tip {
		t.conn.Emit(itemPath, itemFace+".NewToolTip")
	}
	switch {
	case other:
		t.conn.Emit(menuPath, menuFace+".LayoutUpdated", revision, int32(0))
	case changed != nil:
		type removed struct {
			ID    int32
			Names []string
		}
		t.conn.Emit(menuPath, menuFace+".ItemsPropertiesUpdated", changed, []removed{})
	}
	return other
}

// ---- the menu ----

type node struct {
	ID    int32
	Props map[string]dbus.Variant
}

type layout struct {
	ID       int32
	Props    map[string]dbus.Variant
	Children []dbus.Variant // of layout
}

// tree is a line with those behind it. number is its place in its menu.
func tree(l Line, number int32) (layout, int32) {
	n := layout{ID: cmp.Or(l.Number, int32(l.Do)), Props: map[string]dbus.Variant{}, Children: []dbus.Variant{}}
	if l.Do == None {
		n.ID = number
		number++
	}
	set := func(name string, v any) { n.Props[name] = dbus.MakeVariant(v) }
	if l.Rule {
		set("type", "separator")
		return n, number
	}
	set("label", underscores(l.One()))
	if l.Info {
		set("enabled", false)
	}
	if l.Ticks {
		state := int32(0)
		if l.Tick {
			state = 1
		}
		set("toggle-type", "checkmark")
		set("toggle-state", state)
	}
	if l.More != nil {
		set("children-display", "submenu")
		for _, more := range l.More {
			var c layout
			c, number = tree(more, number)
			n.Children = append(n.Children, dbus.MakeVariant(c))
		}
	}
	return n, number
}

// whole is the menu as one line whose number is 0.
func whole(list []Line) layout {
	root := layout{Props: map[string]dbus.Variant{"children-display": dbus.MakeVariant("submenu")}, Children: []dbus.Variant{}}
	number := int32(others)
	for _, l := range list {
		var c layout
		c, number = tree(l, number)
		root.Children = append(root.Children, dbus.MakeVariant(c))
	}
	return root
}

// nodes are all lines of a menu, each before those behind it.
func nodes(list []Line) (all []node) {
	var walk func(l layout)
	walk = func(l layout) {
		all = append(all, node{l.ID, l.Props})
		for _, c := range l.Children {
			walk(c.Value().(layout))
		}
	}
	walk(whole(list))
	return all
}

func (t *item) menu() (list []Line, revision uint32) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lines, t.revision
}

func noLine(id int32) *dbus.Error {
	return dbus.NewError("com.canonical.dbusmenu.Error.UnknownId", []any{fmt.Sprintf("the menu has no line %d", id)})
}

func (t *item) getLayout(parent, depth int32, _ []string) (uint32, layout, *dbus.Error) {
	list, revision := t.menu()
	var find func(l layout) *layout
	find = func(l layout) *layout {
		if l.ID == parent {
			return &l
		}
		for _, c := range l.Children {
			if f := find(c.Value().(layout)); f != nil {
				return f
			}
		}
		return nil
	}
	found := find(whole(list))
	if found == nil {
		return 0, layout{Props: map[string]dbus.Variant{}, Children: []dbus.Variant{}}, noLine(parent)
	}
	return revision, cut(*found, depth), nil
}

// cut leaves so many levels below a line; less than zero: all.
func cut(l layout, depth int32) layout {
	children := []dbus.Variant{}
	if depth != 0 {
		for _, c := range l.Children {
			children = append(children, dbus.MakeVariant(cut(c.Value().(layout), depth-1)))
		}
	}
	l.Children = children
	return l
}

func (t *item) getGroupProperties(ids []int32, _ []string) ([]node, *dbus.Error) {
	list, _ := t.menu()
	found := []node{}
	for _, n := range nodes(list) {
		if len(ids) == 0 || has(ids, n.ID) {
			found = append(found, n)
		}
	}
	return found, nil
}

func has(ids []int32, id int32) bool {
	for _, i := range ids {
		if i == id {
			return true
		}
	}
	return false
}

func (t *item) getProperty(id int32, name string) (dbus.Variant, *dbus.Error) {
	list, _ := t.menu()
	for _, n := range nodes(list) {
		if v, ok := n.Props[name]; ok && n.ID == id {
			return v, nil
		}
	}
	return dbus.Variant{}, noLine(id)
}

func (t *item) event(id int32, what string, _ dbus.Variant, _ uint32) *dbus.Error {
	t.mu.Lock()
	version := t.offers.version(id)
	t.mu.Unlock()
	if what != "clicked" || id <= 0 || id >= others && version == "" {
		return nil
	}
	a := Action(id)
	if version != "" {
		a = Update
	}
	if a == Quit {
		t.once.Do(func() { close(t.quit) })
		return nil
	}
	go func() { // the desktop waits for the answer
		t.m.do(a, version)
		t.refresh()
	}()
	return nil
}

type happened struct {
	ID   int32
	What string
	Data dbus.Variant
	Time uint32
}

func (t *item) eventGroup(list []happened) ([]int32, *dbus.Error) {
	for _, e := range list {
		t.event(e.ID, e.What, e.Data, e.Time)
	}
	return []int32{}, nil
}

func (t *item) aboutToShow(id int32) (bool, *dbus.Error) {
	if id != 0 {
		return false, nil
	}
	t.m.look()
	t.m.ask(0)
	return t.refresh(), nil
}

func (t *item) aboutToShowGroup(ids []int32) (update, wrong []int32, _ *dbus.Error) {
	update = []int32{}
	for _, id := range ids {
		if other, _ := t.aboutToShow(id); other {
			update = append(update, id)
		}
	}
	return update, []int32{}, nil
}

// ---- the desktop ----

// register tells the desktop of the icon when there is a new one, and tells whether something shows it. was is the one that knows it.
func (t *item) register(ctx context.Context, was string) (owner string, shown bool) {
	ctx, stop := context.WithTimeout(ctx, looks)
	defer stop()
	if t.conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.GetNameOwner", 0, watcherName).Store(&owner) != nil {
		return "", false
	}
	watcher := t.conn.Object(watcherName, watcherPath)
	if owner != was && watcher.CallWithContext(ctx, watcherName+".RegisterStatusNotifierItem", dbus.FlagNoAutoStart, t.name).Err != nil {
		return "", false // the next look tries again
	}
	var v dbus.Variant
	if err := watcher.CallWithContext(ctx, propsFace+".Get", dbus.FlagNoAutoStart, watcherName, "IsStatusNotifierHostRegistered").Store(&v); err != nil {
		return owner, true // it does not say it
	}
	host, ok := v.Value().(bool)
	return owner, host || !ok
}
