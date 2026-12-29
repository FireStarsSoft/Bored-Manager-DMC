package tray

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The messages of this program to its own window.
const (
	msgIcon = wmApp + 1 + iota // from the icon
	msgLook                    // something may be new
	msgEnd
)

// screen is what everybody can see. A test has its own.
type screen struct {
	notify func(what uint32, d *notifyIconData) bool
	size   func() int
	menu   func(window windows.HWND, menu windows.Handle, x, y int32) Action
	ask    func(window windows.HWND, question string) (yes bool)
}

func realScreen() screen {
	return screen{
		notify: func(what uint32, d *notifyIconData) bool {
			ok, _, _ := procShellNotifyIcon.Call(uintptr(what), uintptr(unsafe.Pointer(d)))
			return ok != 0
		},
		size: wantedSize,
		menu: func(window windows.HWND, menu windows.Handle, x, y int32) Action {
			flags := uintptr(tpmRightButton | tpmBottomAlign | tpmNoNotify | tpmReturnCmd)
			if left, _, _ := procGetSystemMetrics.Call(smMenuDropAlignment); left != 0 {
				flags |= tpmRightAlign
			}
			// Without these two a click elsewhere does not close the menu.
			procSetForegroundWindow.Call(uintptr(window))
			a, _, _ := procTrackPopupMenuEx.Call(uintptr(menu), flags, uintptr(x), uintptr(y), uintptr(window), 0)
			procPostMessage.Call(uintptr(window), wmNull, 0, 0)
			return Action(int32(a))
		},
		ask: func(window windows.HWND, question string) bool {
			const flags = windows.MB_OKCANCEL | windows.MB_ICONWARNING | windows.MB_DEFBUTTON2 | windows.MB_SETFOREGROUND
			a, _ := windows.MessageBox(window, text(question), text("Quit dmc-agent?"), flags)
			return a == 1 // OK
		},
	}
}

// face is the icon and its window, which nobody sees. All of it belongs to the thread that runs [face.show]; others only post messages.
type face struct {
	m      *model
	screen screen
	quit   bool // the user has said so

	window  windows.HWND
	taskbar uint32 // the message that there is a new taskbar
	icon    windows.Handle
	last    sight
	there   bool // the icon
	busy    bool // the menu or a question is open
	gone    bool
}

type sight struct {
	picture string
	size    int
	tip     string
}

// faces are the windows of this process, for the one function that Windows calls for all.
var faces sync.Map

var windowProc = sync.OnceValue(func() uintptr {
	return windows.NewCallback(func(window windows.HWND, what uint32, w, l uintptr) uintptr {
		if f, ok := faces.Load(window); ok && f.(*face).takes(what, w, l) {
			return 0
		}
		r, _, _ := procDefWindowProc.Call(uintptr(window), uintptr(what), w, l)
		return r
	})
})

// open makes the window. It is an ordinary one that is not shown: one that is only for messages does not hear of a new taskbar.
func (f *face) open() error {
	var here windows.Handle
	if err := windows.GetModuleHandleEx(0, nil, &here); err != nil {
		return err
	}
	name := text("dmc-agent-tray")
	class := wndClassEx{proc: windowProc(), instance: here, className: name}
	class.size = uint32(unsafe.Sizeof(class))
	if a, _, err := procRegisterClassEx.Call(uintptr(unsafe.Pointer(&class))); a == 0 && !errors.Is(err, windows.ERROR_CLASS_ALREADY_EXISTS) {
		return fmt.Errorf("cannot make a window: %w", err)
	}
	bar, _, _ := procRegisterWindowMessage.Call(uintptr(unsafe.Pointer(text("TaskbarCreated"))))
	f.taskbar = uint32(bar)
	h, _, err := procCreateWindowEx.Call(0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(text("dmc-agent"))), 0, 0, 0, 0, 0, 0, 0, uintptr(here), 0)
	if h == 0 {
		return fmt.Errorf("cannot make a window: %w", err)
	}
	f.window = windows.HWND(h)
	faces.Store(f.window, f)
	return nil
}

// show has the icon until somebody posts msgEnd or says Quit. ready is called with a function that posts, which any goroutine may use.
func (f *face) show(ready func(post func(what uint32))) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := f.open(); err != nil {
		return err
	}
	window := f.window
	defer faces.Delete(window)
	ready(func(what uint32) { procPostMessage.Call(uintptr(window), uintptr(what), 0, 0) })
	var m message
	for {
		switch r, _, err := procGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0); int32(r) {
		case 0:
			return nil
		case -1:
			return err
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
}

// takes is what the window does with a message.
func (f *face) takes(what uint32, w, l uintptr) bool {
	switch what {
	case msgIcon:
		switch uint32(l & 0xffff) {
		case wmMouseMove: // somebody may open the menu next
			go f.m.ask(againIn)
		case ninSelect, ninKeySelect, wmContextMenu:
			f.menu(int32(int16(w)), int32(int16(w>>16)))
		}
	case msgLook, wmDisplayChange, wmDpiChanged, wmSettingChange:
		f.refresh()
		return what == msgLook
	case f.taskbar:
		f.there = false
		f.refresh()
	case msgEnd:
		f.end()
	case wmDestroy:
		f.leave() // somebody else may have closed the window
		procPostQuitMessage.Call(0)
	default:
		return false
	}
	return true
}

// refresh makes the icon say what was seen last. When there is no taskbar, the next look tries again.
func (f *face) refresh() {
	if f.gone {
		return
	}
	s := f.m.now()
	at := time.Now()
	n := sight{Picture(s, at), f.screen.size(), Tip(s, at)}
	if f.there && n == f.last {
		return
	}
	png, size := picture(n.picture, n.size)
	icon, err := newIcon(png, size)
	if err != nil {
		f.m.o.Say("cannot make the icon: " + err.Error())
		return
	}
	d := f.data()
	d.flags, d.callback, d.icon = nifMessage|nifIcon|nifTip|nifShowTip, msgIcon, icon
	tip, _ := windows.UTF16FromString(n.tip)
	copy(d.tip[:len(d.tip)-1], tip)
	// It may be there although Windows has said that it is not: when the taskbar was slow. Without the version no click opens the menu.
	before := f.there
	if f.there = f.screen.notify(nimModify, d) || f.screen.notify(nimAdd, d); f.there && !before {
		v := f.data()
		v.version = version4
		f.there = f.screen.notify(nimSetVersion, v)
	}
	if f.icon != 0 {
		procDestroyIcon.Call(uintptr(f.icon))
	}
	f.icon, f.last = icon, n
}

func (f *face) data() *notifyIconData {
	d := &notifyIconData{window: f.window, id: 1}
	d.size = uint32(unsafe.Sizeof(*d))
	return d
}

func (f *face) menu(x, y int32) {
	if f.busy || f.gone {
		return
	}
	f.busy = true
	defer func() { f.busy = false }()
	lines := Lines(f.m.now(), Windows, time.Now())
	menu, err := newMenu(lines)
	if err != nil {
		f.m.o.Say(err.Error())
		return
	}
	a := f.screen.menu(f.window, menu, x, y)
	procDestroyMenu.Call(uintptr(menu))
	switch {
	case f.gone || a == None:
	case a == Quit:
		f.m.look()
		q := Question(f.m.now().Status, f.m.o.JobTimes)
		if q == "" || f.screen.ask(f.window, q) && !f.gone {
			f.quit = true
			f.end()
		}
	default:
		window := f.window
		go func() {
			f.m.do(a, chosen(lines, a))
			procPostMessage.Call(uintptr(window), msgLook, 0, 0)
		}()
	}
}

// end takes the icon away, and with the window a menu or a question that is open.
func (f *face) end() {
	if f.gone {
		return
	}
	f.leave()
	procEndMenu.Call()
	procDestroyWindow.Call(uintptr(f.window))
}

// leave takes the icon away. Without its window it would stay there, and do nothing.
func (f *face) leave() {
	if f.gone {
		return
	}
	f.gone = true
	f.screen.notify(nimDelete, f.data())
	if f.icon != 0 {
		procDestroyIcon.Call(uintptr(f.icon))
	}
}
