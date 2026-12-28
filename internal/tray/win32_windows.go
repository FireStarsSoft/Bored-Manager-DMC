package tray

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

// What x/sys does not have of the functions that an icon needs. The names are those of Windows.
var (
	user32  = windows.NewLazySystemDLL("user32.dll")
	shell32 = windows.NewLazySystemDLL("shell32.dll")

	procRegisterClassEx          = user32.NewProc("RegisterClassExW")
	procCreateWindowEx           = user32.NewProc("CreateWindowExW")
	procDestroyWindow            = user32.NewProc("DestroyWindow")
	procDefWindowProc            = user32.NewProc("DefWindowProcW")
	procGetMessage               = user32.NewProc("GetMessageW")
	procTranslateMessage         = user32.NewProc("TranslateMessage")
	procDispatchMessage          = user32.NewProc("DispatchMessageW")
	procPostMessage              = user32.NewProc("PostMessageW")
	procPostQuitMessage          = user32.NewProc("PostQuitMessage")
	procRegisterWindowMessage    = user32.NewProc("RegisterWindowMessageW")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procGetSystemMetrics         = user32.NewProc("GetSystemMetrics")
	procFindWindow               = user32.NewProc("FindWindowW")
	procGetDpiForWindow          = user32.NewProc("GetDpiForWindow")
	procSetProcessDpiAwareness   = user32.NewProc("SetProcessDpiAwarenessContext")
	procCreateIconFromResourceEx = user32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon              = user32.NewProc("DestroyIcon")
	procCreatePopupMenu          = user32.NewProc("CreatePopupMenu")
	procAppendMenu               = user32.NewProc("AppendMenuW")
	procSetMenuDefaultItem       = user32.NewProc("SetMenuDefaultItem")
	procTrackPopupMenuEx         = user32.NewProc("TrackPopupMenuEx")
	procEndMenu                  = user32.NewProc("EndMenu")
	procDestroyMenu              = user32.NewProc("DestroyMenu")
	procShellNotifyIcon          = shell32.NewProc("Shell_NotifyIconW")
	perMonitor2                  = ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2, which is -4
)

const (
	wmNull          = 0x0000
	wmDestroy       = 0x0002
	wmSettingChange = 0x001A
	wmContextMenu   = 0x007B
	wmDisplayChange = 0x007E
	wmMouseMove     = 0x0200
	wmDpiChanged    = 0x02E0
	wmUser          = 0x0400
	wmApp           = 0x8000
	ninSelect       = wmUser
	ninKeySelect    = wmUser + 1

	nimAdd        = 0
	nimModify     = 1
	nimDelete     = 2
	nimSetVersion = 4
	nifMessage    = 0x01
	nifIcon       = 0x02
	nifTip        = 0x04
	nifShowTip    = 0x80
	version4      = 4

	mfGrayed    = 0x0001
	mfDisabled  = 0x0002
	mfChecked   = 0x0008
	mfPopup     = 0x0010
	mfSeparator = 0x0800

	tpmRightButton = 0x0002
	tpmRightAlign  = 0x0008
	tpmBottomAlign = 0x0020
	tpmNoNotify    = 0x0080
	tpmReturnCmd   = 0x0100

	smMenuDropAlignment = 40
	normalDpi           = 96
)

type wndClassEx struct {
	size, style                        uint32
	proc                               uintptr
	clsExtra, wndExtra                 int32
	instance, icon, cursor, background windows.Handle
	menuName, className                *uint16
	iconSmall                          windows.Handle
}

type message struct {
	window         windows.HWND
	message        uint32
	wParam, lParam uintptr
	time           uint32
	x, y           int32
	private        uint32
}

// notifyIconData is NOTIFYICONDATAW.
type notifyIconData struct {
	size             uint32
	window           windows.HWND
	id, flags        uint32
	callback         uint32
	icon             windows.Handle
	tip              [128]uint16
	state, stateMask uint32
	info             [256]uint16
	version          uint32
	infoTitle        [64]uint16
	infoFlags        uint32
	guid             windows.GUID
	balloonIcon      windows.Handle
}

// text gives a string to Windows. One with a NUL in it is cut there.
func text(s string) *uint16 {
	p, err := windows.UTF16PtrFromString(s)
	if err != nil {
		p = new(uint16)
	}
	return p
}

// newIcon makes an icon of Windows from a PNG.
func newIcon(png []byte, size int) (windows.Handle, error) {
	h, _, err := procCreateIconFromResourceEx.Call(uintptr(unsafe.Pointer(&png[0])), uintptr(len(png)), 1, 0x00030000, uintptr(size), uintptr(size), 0)
	if h == 0 {
		return 0, err
	}
	return windows.Handle(h), nil
}

// wantedSize is how many pixels an icon in the taskbar has. A taskbar on another screen makes it larger or smaller itself.
func wantedSize() int {
	dpi := uintptr(0)
	if bar, _, _ := procFindWindow.Call(uintptr(unsafe.Pointer(text("Shell_TrayWnd"))), 0); bar != 0 && procGetDpiForWindow.Find() == nil {
		dpi, _, _ = procGetDpiForWindow.Call(bar)
	}
	if dpi == 0 {
		dpi = normalDpi
	}
	return 16 * int(dpi) / normalDpi
}

// newMenu makes a menu of Windows. The number of a line in it is its action; the others have none.
func newMenu(list []Line) (windows.Handle, error) {
	h, _, err := procCreatePopupMenu.Call()
	if h == 0 {
		return 0, err
	}
	menu := windows.Handle(h)
	for i, l := range list {
		flags, id, words := uintptr(0), uintptr(l.Do), l.Text
		if l.Right != "" {
			words += "\t" + l.Right
		}
		switch {
		case l.Rule:
			flags = mfSeparator
		case l.Head:
			flags = mfDisabled // but not grey
		case l.Info:
			flags = mfGrayed
		case l.More != nil:
			more, err := newMenu(l.More)
			if err != nil {
				procDestroyMenu.Call(h)
				return 0, err
			}
			flags, id = mfPopup, uintptr(more) // it is destroyed with this one
		}
		if l.Tick {
			flags |= mfChecked
		}
		if ok, _, err := procAppendMenu.Call(h, flags, id, uintptr(unsafe.Pointer(text(ampersands(words))))); ok == 0 {
			procDestroyMenu.Call(h)
			return 0, errors.Join(errors.New("cannot make the menu"), err)
		}
		if l.Head {
			procSetMenuDefaultItem.Call(h, uintptr(i), 1) // which makes it bold
		}
	}
	return menu, nil
}
