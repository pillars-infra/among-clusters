package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode/utf16"
	"unsafe"

	"github.com/re8ch/among-clusters/internal/desktop"
	"golang.org/x/sys/windows"
)

var (
	user32                   = windows.NewLazySystemDLL("user32.dll")
	registerClassEx          = user32.NewProc("RegisterClassExW")
	createWindowEx           = user32.NewProc("CreateWindowExW")
	defWindowProc            = user32.NewProc("DefWindowProcW")
	destroyWindow            = user32.NewProc("DestroyWindow")
	findWindow               = user32.NewProc("FindWindowW")
	getMessage               = user32.NewProc("GetMessageW")
	dispatchMessage          = user32.NewProc("DispatchMessageW")
	postMessage              = user32.NewProc("PostMessageW")
	postQuitMessage          = user32.NewProc("PostQuitMessage")
	registerWindowMessage    = user32.NewProc("RegisterWindowMessageW")
	setTimer                 = user32.NewProc("SetTimer")
	setForegroundWindow      = user32.NewProc("SetForegroundWindow")
	allowSetForegroundWindow = user32.NewProc("AllowSetForegroundWindow")
	getCursorPos             = user32.NewProc("GetCursorPos")
	getSystemMetrics         = user32.NewProc("GetSystemMetrics")
	loadImage                = user32.NewProc("LoadImageW")
	createPopupMenu          = user32.NewProc("CreatePopupMenu")
	appendMenu               = user32.NewProc("AppendMenuW")
	destroyMenu              = user32.NewProc("DestroyMenu")
	trackPopupMenu           = user32.NewProc("TrackPopupMenuEx")
	endMenu                  = user32.NewProc("EndMenu")
	openClipboard            = user32.NewProc("OpenClipboard")
	closeClipboard           = user32.NewProc("CloseClipboard")
	emptyClipboard           = user32.NewProc("EmptyClipboard")
	getClipboardData         = user32.NewProc("GetClipboardData")
	setClipboardData         = user32.NewProc("SetClipboardData")

	kernel32                 = windows.NewLazySystemDLL("kernel32.dll")
	getModuleHandle          = kernel32.NewProc("GetModuleHandleW")
	globalAlloc              = kernel32.NewProc("GlobalAlloc")
	globalFree               = kernel32.NewProc("GlobalFree")
	globalLock               = kernel32.NewProc("GlobalLock")
	globalUnlock             = kernel32.NewProc("GlobalUnlock")
	globalSize               = kernel32.NewProc("GlobalSize")
	getUserDefaultUILanguage = kernel32.NewProc("GetUserDefaultUILanguage")

	shell32          = windows.NewLazySystemDLL("shell32.dll")
	shellNotifyIcon  = shell32.NewProc("Shell_NotifyIconW")
	notifyIconGetPos = shell32.NewProc("Shell_NotifyIconGetRect")
)

const (
	className = "PillarsNotificationIcon"

	wmClose       = 0x0010
	wmDestroy     = 0x0002
	wmEndSession  = 0x0016
	wmContextMenu = 0x007B
	wmTimer       = 0x0113
	wmUser        = 0x0400
	wmLater       = 0x8000 + 1 // run what is in tray.queue
	wmIcon        = 0x8000 + 2 // the owner used the icon
	wmOpen        = 0x8000 + 3 // Pillars was opened again
)

// iconData is NOTIFYICONDATAW.
type iconData struct {
	Size                       uint32
	Window                     windows.HWND
	ID, Flags, CallbackMessage uint32
	Icon                       uintptr
	Tip                        [128]uint16
	State, StateMask           uint32
	Info                       [256]uint16
	Version                    uint32
	InfoTitle                  [64]uint16
	InfoFlags                  uint32
	Item                       windows.GUID
	BalloonIcon                uintptr
}

type point struct{ X, Y int32 }

// tray is the icon in the notification area and the hidden window behind it.
type tray struct {
	app    *desktop.App
	window windows.HWND
	icons  map[desktop.Mark]uintptr
	mark   desktop.Mark
	title  string
	shown  bool // Windows has the icon
	open   bool // the menu is open
	life   context.Context
	end    context.CancelFunc

	taskbarCreated uintptr
	mu             sync.Mutex
	queue          []func()
}

func text16(text string) *uint16 {
	pointer, err := windows.UTF16PtrFromString(strings.ReplaceAll(text, "\x00", " "))
	if err != nil {
		panic(err) // there is no NUL left
	}
	return pointer
}

func newTray() (*tray, error) {
	s := &tray{icons: map[desktop.Mark]uintptr{}}
	s.life, s.end = context.WithCancel(context.Background())
	instance, _, _ := getModuleHandle.Call(0)
	const width, height = 49, 50 // SM_CXSMICON, SM_CYSMICON
	w, _, _ := getSystemMetrics.Call(width)
	h, _, _ := getSystemMetrics.Call(height)
	for _, mark := range desktop.Marks {
		s.icons[mark], _, _ = loadImage.Call(instance, uintptr(unsafe.Pointer(text16(strings.ToUpper(string(mark))))), 1, w, h, 0) // IMAGE_ICON
	}
	class := struct {
		Size, Style                        uint32
		Procedure                          uintptr
		ClassExtra, WindowExtra            int32
		Instance, Icon, Cursor, Background uintptr
		Menu, Name                         *uint16
		SmallIcon                          uintptr
	}{Procedure: windows.NewCallback(s.message), Instance: instance, Name: text16(className)}
	class.Size = uint32(unsafe.Sizeof(class))
	if atom, _, err := registerClassEx.Call(uintptr(unsafe.Pointer(&class))); atom == 0 {
		return nil, fmt.Errorf("register the window class: %w", err)
	}
	s.taskbarCreated, _, _ = registerWindowMessage.Call(uintptr(unsafe.Pointer(text16("TaskbarCreated"))))
	// It is never shown. A message-only window would miss TaskbarCreated.
	window, _, err := createWindowEx.Call(0, uintptr(unsafe.Pointer(class.Name)), uintptr(unsafe.Pointer(text16("Pillars"))), 0, 0, 0, 0, 0, 0, 0, instance, 0)
	if window == 0 {
		return nil, fmt.Errorf("create the window: %w", err)
	}
	s.window = windows.HWND(window)
	setTimer.Call(window, 1, 3000, 0)
	return s, nil
}

func (s *tray) loop() {
	var message struct {
		Window         windows.HWND
		Message        uint32
		WParam, LParam uintptr
		Time           uint32
		Point          point
		Private        uint32
	}
	for {
		if result, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0); int32(result) <= 0 {
			return
		}
		dispatchMessage.Call(uintptr(unsafe.Pointer(&message)))
	}
}

func (s *tray) message(window windows.HWND, message uint32, wparam, lparam uintptr) uintptr {
	switch message {
	case wmLater:
		s.mu.Lock()
		queue := s.queue
		s.queue = nil
		s.mu.Unlock()
		for _, do := range queue {
			do()
		}
		return 0
	case wmIcon: // as of NOTIFYICON_VERSION_4
		switch uint32(lparam & 0xffff) {
		case wmContextMenu, wmUser, wmUser + 1: // right click, click, keyboard
			s.menu(point{int32(int16(wparam & 0xffff)), int32(int16(wparam >> 16 & 0xffff))})
		case wmUser + 5: // the notice was clicked
			s.popUp()
		}
		return 0
	case wmOpen:
		s.popUp()
		return 0
	case wmTimer:
		if s.app != nil {
			s.app.Refresh()
		}
		return 0
	case wmClose: // the installer asks for this before it replaces the program
		s.Quit()
		return 0
	case wmEndSession:
		if wparam != 0 && s.app != nil {
			s.app.Stop() // Windows ends the program right after this
		}
		return 0
	case wmDestroy:
		postQuitMessage.Call(0)
		return 0
	}
	if uintptr(message) == s.taskbarCreated && s.taskbarCreated != 0 { // Explorer restarted
		s.shown = false
		s.Show(s.mark, s.title)
		return 0
	}
	result, _, _ := defWindowProc.Call(uintptr(window), uintptr(message), wparam, lparam)
	return result
}

func (s *tray) Later(do func()) {
	s.mu.Lock()
	s.queue = append(s.queue, do)
	s.mu.Unlock()
	postMessage.Call(uintptr(s.window), wmLater, 0, 0)
}

func (s *tray) notify(action uintptr, data *iconData) bool {
	data.Size, data.Window, data.ID = uint32(unsafe.Sizeof(*data)), s.window, 1
	result, _, _ := shellNotifyIcon.Call(action, uintptr(unsafe.Pointer(data)))
	return result != 0
}

func fill(field []uint16, text string) {
	units := utf16.Encode([]rune(text))
	if len(units) >= len(field) {
		units = units[:len(field)-1]
	}
	copy(field, units)
}

const (
	nimAdd, nimModify, nimDelete, nimSetVersion         = 0, 1, 2, 4
	nifMessage, nifIcon, nifTip, nifInfo, nifShowTip    = 1, 2, 4, 0x10, 0x80
	iconInfo, iconWarning, iconRespectQuiet, iconFourth = 1, 2, 0x80, 4
)

func (s *tray) Show(mark desktop.Mark, title string) {
	if s.shown && s.mark == mark && s.title == title {
		return
	}
	s.mark, s.title = mark, title
	data := iconData{Flags: nifMessage | nifIcon | nifTip | nifShowTip, CallbackMessage: wmIcon, Icon: s.icons[mark]}
	fill(data.Tip[:], "Pillars: "+title)
	if s.shown {
		s.notify(nimModify, &data)
		return
	}
	// This fails while Windows is still starting. The timer then tries again.
	if s.shown = s.notify(nimAdd, &data); s.shown {
		s.notify(nimSetVersion, &iconData{Version: iconFourth})
	}
}

func (s *tray) Tell(text string, problem bool) {
	data := iconData{Flags: nifInfo, InfoFlags: iconInfo | iconRespectQuiet}
	if problem {
		data.InfoFlags = iconWarning | iconRespectQuiet
	}
	fill(data.Info[:], text)
	fill(data.InfoTitle[:], "Pillars")
	s.notify(nimModify, &data)
}

func (s *tray) Quit() {
	if s.open {
		endMenu.Call()
	}
	destroyWindow.Call(uintptr(s.window))
}

func (s *tray) close() {
	s.notify(nimDelete, &iconData{})
	s.end()
}

// popUp opens the menu at the icon, or at the pointer if Windows hides the icon.
func (s *tray) popUp() {
	identifier := struct {
		Size   uint32
		Window windows.HWND
		ID     uint32
		Item   windows.GUID
	}{Window: s.window, ID: 1}
	identifier.Size = uint32(unsafe.Sizeof(identifier))
	var place windows.Rect
	at := point{}
	if result, _, _ := notifyIconGetPos.Call(uintptr(unsafe.Pointer(&identifier)), uintptr(unsafe.Pointer(&place))); result == 0 && place.Right > place.Left {
		at = point{(place.Left + place.Right) / 2, place.Top}
	} else {
		getCursorPos.Call(uintptr(unsafe.Pointer(&at)))
	}
	s.menu(at)
}

func (s *tray) menu(at point) {
	if s.open || s.app == nil {
		return
	}
	var actions []func()
	menu, err := s.build(s.app.Items(), &actions)
	if err != nil {
		return
	}
	defer destroyMenu.Call(menu)
	s.open = true
	// Without this the menu stays when the owner clicks elsewhere.
	setForegroundWindow.Call(uintptr(s.window))
	const returnChoice, silent, rightButton, bottom = 0x100, 0x80, 0x2, 0x20
	choice, _, _ := trackPopupMenu.Call(menu, returnChoice|silent|rightButton|bottom, uintptr(at.X), uintptr(at.Y), uintptr(s.window), 0)
	s.open = false
	postMessage.Call(uintptr(s.window), 0, 0, 0) // as Microsoft's documentation asks
	if choice > 0 && int(choice) <= len(actions) {
		actions[choice-1]()
	}
}

// build makes the Windows menu. Item number n runs actions[n-1].
func (s *tray) build(items []desktop.Item, actions *[]func()) (uintptr, error) {
	menu, _, err := createPopupMenu.Call()
	if menu == 0 {
		return 0, err
	}
	const grayed, checked, popup, line = 0x1, 0x8, 0x10, 0x800
	for _, item := range items {
		var flags, id uintptr
		switch {
		case item.Separator:
			flags = line
		case item.Items != nil:
			child, err := s.build(item.Items, actions)
			if err != nil {
				destroyMenu.Call(menu)
				return 0, err
			}
			flags, id = popup, child
		case item.Do == nil:
			flags = grayed
		default:
			*actions = append(*actions, item.Do)
			id = uintptr(len(*actions))
			if item.Checked {
				flags = checked
			}
		}
		// An ampersand would underline the next letter, and a tab would start a column.
		title := strings.NewReplacer("&", "&&", "\t", " ").Replace(item.Title)
		if ok, _, err := appendMenu.Call(menu, flags, id, uintptr(unsafe.Pointer(text16(title)))); ok == 0 {
			destroyMenu.Call(menu)
			return 0, fmt.Errorf("add %q to the menu: %w", item.Title, err)
		}
	}
	return menu, nil
}

const unicodeText = 13 // CF_UNICODETEXT

func (s *tray) clipboard(use func() error) error {
	// Another program may hold the clipboard for a moment.
	for attempt := 0; ; attempt++ {
		if ok, _, err := openClipboard.Call(uintptr(s.window)); ok != 0 {
			break
		} else if attempt == 10 {
			return err
		}
		windows.SleepEx(20, false)
	}
	defer closeClipboard.Call()
	return use()
}

func (s *tray) Copy(text string) error {
	return s.clipboard(func() error {
		units, err := windows.UTF16FromString(text)
		if err != nil {
			return err
		}
		memory, _, err := globalAlloc.Call(2, uintptr(len(units)*2)) // GMEM_MOVEABLE
		if memory == 0 {
			return err
		}
		place, _, err := globalLock.Call(memory)
		if place == 0 {
			globalFree.Call(memory)
			return err
		}
		copy(unsafe.Slice((*uint16)(pointerTo(place)), len(units)), units)
		globalUnlock.Call(memory)
		emptyClipboard.Call()
		if ok, _, err := setClipboardData.Call(unicodeText, memory); ok == 0 {
			globalFree.Call(memory)
			return err
		}
		return nil // the memory now belongs to Windows
	})
}

func (s *tray) Copied() (text string) {
	_ = s.clipboard(func() error {
		memory, _, err := getClipboardData.Call(unicodeText)
		if memory == 0 {
			return err
		}
		size, _, _ := globalSize.Call(memory)
		place, _, err := globalLock.Call(memory)
		if place == 0 {
			return err
		}
		defer globalUnlock.Call(memory)
		text = windows.UTF16ToString(unsafe.Slice((*uint16)(pointerTo(place)), size/2))
		return nil
	})
	return text
}

// pointerTo turns an address that Windows returned into a pointer. The memory is
// not Go's, so the garbage collector never moves it.
func pointerTo(address uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&address)) }

// showRunning asks the Pillars that already runs to open its menu.
func showRunning() error {
	for range 50 { // it may still be starting
		if window, _, _ := findWindow.Call(uintptr(unsafe.Pointer(text16(className))), 0); window != 0 {
			var process uint32
			_, _ = windows.GetWindowThreadProcessId(windows.HWND(window), &process)
			allowSetForegroundWindow.Call(uintptr(process))
			postMessage.Call(window, wmOpen, 0, 0)
			return nil
		}
		windows.SleepEx(100, false)
	}
	return errors.New("Pillars is already running but does not answer")
}
