//go:build windows

package win32

import (
	"errors"
	"math"
	"reflect"
	"slices"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var _ platform.TraySupport = (*plat)(nil)

// Notification area and popup menu constants.
const (
	nimAdd              = 0x0
	nimModify           = 0x1
	nimDelete           = 0x2
	nimSetVersion       = 0x4
	nifMessage          = 0x1
	nifIcon             = 0x2
	nifTip              = 0x4
	nifShowTip          = 0x80
	notifyIconVersion4  = 4
	ninSelect           = 0x400 // WM_USER
	ninKeySelect        = 0x401
	tpmRightButton      = 0x2
	tpmRightAlign       = 0x8
	tpmNoNotify         = 0x80
	tpmReturnCommand    = 0x100
	trayTooltipCapacity = 128 // szTip, with the terminating NUL
)

// notifyIconData is NOTIFYICONDATAW.
type notifyIconData struct {
	size            uint32
	window          uintptr
	id              uint32
	flags           uint32
	callbackMessage uint32
	icon            uintptr
	tip             [trayTooltipCapacity]uint16
	state           uint32
	stateMask       uint32
	info            [256]uint16
	version         uint32 // a union with uTimeout
	infoTitle       [64]uint16
	infoFlags       uint32
	guidItem        windows.GUID
	balloonIcon     uintptr
}

// tray is a notification area icon of the helper window, which receives
// its notifications (wmAmbiTray, NOTIFYICON_VERSION_4).
type tray struct {
	p         *plat
	h         platform.TrayHandler
	id        uint32
	spec      platform.TraySpec
	icon      uintptr // HICON
	iconSize  int32
	iconLight bool // the template icon is tinted for a light taskbar
	added     bool // the notification area has the icon
	closed    bool
	// keyActivated is when Activated returned for the last NIN_KEYSELECT.
	keyActivated        time.Time
	panel               *trayPanel
	lastEventPt         point
	hasLastEvent        bool
	lastAnchor          platform.TrayAnchor
	lastAnchorIn        win32AnchorInput
	hasLastAnchor       bool
	suppressToggleUntil time.Time
}

// NewTray implements platform.TraySupport. The icon is drawn at the
// small icon size of the helper window's DPI; a template icon is tinted
// to the taskbar's theme. Without a taskbar (Explorer not running) the
// icon is added once one is created.
func (p *plat) NewTray(spec platform.TraySpec, h platform.TrayHandler) (platform.Tray, error) {
	if h == nil {
		return nil, errors.New("win32: NewTray without a handler")
	}
	if !p.running || p.isDead() || p.shuttingDown || p.quit.Load() {
		return nil, errors.New("win32: NewTray called outside Run")
	}
	if !p.onUIThread() {
		return nil, errors.New("win32: NewTray called off the UI thread")
	}
	if p.helper == 0 {
		return nil, errors.New("win32: NewTray called before Run")
	}
	if err := findProcs(trayProcs); err != nil {
		return nil, err
	}
	if p.taskbarCreated == 0 {
		p.taskbarCreated = uint32(call(procRegisterWindowMessageW, uintptr(unsafe.Pointer(utf16Ptr("TaskbarCreated")))))
		// An elevated process gets these from Explorer only if it allows
		// them.
		call(procChangeWindowMessageFilterEx, p.helper, uintptr(p.taskbarCreated), msgfltAllow, 0)
		call(procChangeWindowMessageFilterEx, p.helper, wmAmbiTray, msgfltAllow, 0)
	}
	p.nextTrayID++
	t := &tray{p: p, h: h, id: p.nextTrayID}
	t.setSpec(spec)
	t.sync(true)
	p.trays = append(p.trays, t)
	return t, nil
}

// TrayAvailable implements platform.TraySupport: Windows always has a
// notification area.
func (p *plat) TrayAvailable() bool { return true }

func (t *tray) setSpec(spec platform.TraySpec) {
	spec.Menu = cloneMenuItems(spec.Menu)
	t.spec = spec
}

func cloneMenuItems(items []platform.MenuItem) []platform.MenuItem {
	items = slices.Clone(items)
	for i := range items {
		items[i].Items = cloneMenuItems(items[i].Items)
	}
	return items
}

// Update implements platform.Tray. A menu that is shown keeps its items.
func (t *tray) Update(spec platform.TraySpec) {
	if t.closed {
		return
	}
	t.setSpec(spec)
	t.sync(true)
}

// Close implements platform.Tray. It also closes the tray's menu.
func (t *tray) Close() {
	if t.closed {
		return
	}
	t.closed = true
	if t.panel != nil {
		t.panel.detachOwner()
	}
	t.clearSuppressToggle()
	p := t.p
	if p.menuTray == t {
		call(procEndMenu)
	}
	if t.added {
		t.notify(nimDelete)
		t.added = false
	}
	if t.icon != 0 {
		call(procDestroyIcon, t.icon)
		t.icon = 0
	}
	p.trays = slices.DeleteFunc(p.trays, func(o *tray) bool { return o == t })
}

// sync adds or modifies the icon, first drawing it again when the image
// is new or its size or tint changed.
func (t *tray) sync(newImage bool) {
	size := systemMetric(smCXSmIcon, dpiForWindow(t.p.helper))
	light := t.spec.Template && lightTaskbar()
	var old uintptr
	if newImage || size != t.iconSize || light != t.iconLight {
		old, t.icon, t.iconSize, t.iconLight = t.icon, 0, size, light
		if color, mask, ok := iconBitmaps(t.spec.Icon, int(size), t.spec.Template, light); ok {
			t.icon = call(procCreateIcon, 0, uintptr(size), uintptr(size), 1, 32,
				uintptr(unsafe.Pointer(&mask[0])), uintptr(unsafe.Pointer(&color[0])))
		}
	}
	switch {
	case t.added:
		t.notify(nimModify)
	case t.notify(nimAdd):
		t.added = true
	default:
		// TaskbarCreated also comes when the taskbar kept the icons (a
		// DPI change), and then the icon exists already.
		t.added = t.notify(nimModify)
	}
	if old != 0 {
		call(procDestroyIcon, old)
	}
}

func (t *tray) notify(message uintptr) bool {
	d := notifyIconData{
		window:          t.p.helper,
		id:              t.id,
		flags:           nifMessage | nifIcon | nifTip | nifShowTip,
		callbackMessage: wmAmbiTray,
		icon:            t.icon,
	}
	d.size = uint32(unsafe.Sizeof(d))
	copy(d.tip[:], truncateUTF16(t.spec.Tooltip, trayTooltipCapacity-1))
	if call(procShellNotifyIconW, message, uintptr(unsafe.Pointer(&d))) == 0 {
		return false
	}
	if message == nimAdd {
		d.version = notifyIconVersion4
		call(procShellNotifyIconW, nimSetVersion, uintptr(unsafe.Pointer(&d)))
	}
	return true
}

// lightTaskbar reports whether the taskbar uses the light theme ("Choose
// your default Windows mode"); it is dark when the setting is missing.
func lightTaskbar() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, personalizeKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue("SystemUsesLightTheme")
	return err == nil && v != 0
}

func (p *plat) syncTrays() {
	for _, t := range p.trays {
		t.sync(false)
	}
}

// taskbarRestarted handles TaskbarCreated: Explorer started again and
// lost the icons.
func (p *plat) taskbarRestarted() {
	for _, t := range p.trays {
		t.added = false
	}
	p.syncTrays()
}

func (t *tray) setPanel(p *trayPanel) {
	t.panel = p
	t.clearSuppressToggle()
}

func (t *tray) clearSuppressToggle() {
	t.suppressToggleUntil = time.Time{}
}

func (t *tray) armSuppressToggle(d time.Duration) {
	if d <= 0 {
		return
	}
	t.suppressToggleUntil = time.Now().Add(d)
}

func (t *tray) shouldSuppressToggle(now time.Time) bool {
	if t.suppressToggleUntil.IsZero() {
		return false
	}
	until := t.suppressToggleUntil
	t.clearSuppressToggle()
	hidden := t.panel == nil || t.panel.hidden
	return shouldConsumeWin32SuppressToggle(now, until, hidden)
}

// trayEvent handles wmAmbiTray: the low word of lParam is the event, the
// high word the icon, and wParam holds the anchor point in screen
// coordinates.
func (p *plat) trayEvent(wParam, lParam uintptr) {
	event, id := uint16(lParam), uint16(lParam>>16)
	i := slices.IndexFunc(p.trays, func(t *tray) bool { return uint16(t.id) == id })
	if i < 0 {
		return
	}
	t := p.trays[i]
	x, y := int32(int16(wParam)), int32(int16(wParam>>16))
	t.lastEventPt = point{x, y}
	t.hasLastEvent = true
	switch event {
	case ninSelect, ninKeySelect:
		if !t.spec.Activate {
			t.showMenu(x, y)
			return
		}
		// Enter on the icon reports NIN_KEYSELECT twice: a repeat within
		// the double-click time is dropped.
		if event == ninKeySelect {
			if time.Since(t.keyActivated) < time.Duration(call(procGetDoubleClickTime))*time.Millisecond {
				return
			}
			defer func() { t.keyActivated = time.Now() }()
		}
		if t.shouldSuppressToggle(time.Now()) {
			return
		}
		if ah, ok := t.h.(platform.TrayAnchorHandler); ok {
			t.p.enterUI()
			ah.ActivatedAt(t.anchorFromEvent(x, y))
			t.p.leaveUI()
		} else {
			t.p.enterUI()
			t.h.Activated()
			t.p.leaveUI()
		}
	case wmContextMenu:
		t.showMenu(x, y)
	}
}

var trackPopupMenuFn = func(menu, flags uintptr, x, y int32, hwnd uintptr) uintptr {
	return call(procTrackPopupMenuEx, menu, flags, uintptr(x), uintptr(y), hwnd, 0)
}

var postTrayNullFn = func(hwnd uintptr) {
	postMessage(hwnd, wmNull, 0, 0)
}

func (t *tray) canShowMenu() bool {
	if t == nil || t.closed || t.p == nil {
		return false
	}
	p := t.p
	return !p.shuttingDown && !p.quit.Load() && !p.isDead()
}

// showMenu shows the tray menu at (x, y) and reports the chosen item. It
// returns when the menu closes; meanwhile messages, posted functions and
// frames go on. One tray menu is shown at a time: Enter on the icon
// reports NIN_KEYSELECT twice.
func (t *tray) showMenu(x, y int32) {
	p := t.p
	if !t.canShowMenu() {
		return
	}
	t.clearSuppressToggle()
	if mo, ok := t.h.(platform.TrayMenuOpeningHandler); ok {
		p.enterUI()
		mo.MenuOpening()
		p.leaveUI()
	}
	if !t.canShowMenu() || len(t.spec.Menu) == 0 || p.menuTray != nil {
		return
	}
	var ids []string
	items := t.spec.Menu
	menu := newMenu(procCreatePopupMenu, menuEntries(items, &ids, math.MaxInt))
	if menu == 0 {
		return
	}
	defer call(procDestroyMenu, menu)
	flags := uintptr(tpmRightButton | tpmReturnCommand | tpmNoNotify)
	if systemMetric(smMenuDropAlignment, dpiForWindow(p.helper)) != 0 {
		flags |= tpmRightAlign
	}
	// The menu closes on a click elsewhere only if its window is in the
	// foreground; Explorer lets the process take the foreground while it
	// handles the icon's notification.
	call(procSetForegroundWindow, p.helper)
	p.menuTray = t
	command := trackPopupMenuFn(menu, flags, x, y, p.helper)
	p.menuTray = nil
	if !t.canShowMenu() {
		return
	}
	postTrayNullFn(p.helper) // so a second click on the icon opens the menu again
	// TrackPopupMenuEx pumps messages. Keep unrelated tray updates valid,
	// but discard a command from a menu that has since been replaced.
	if command != 0 && command <= uintptr(len(ids)) && reflect.DeepEqual(items, t.spec.Menu) {
		p.enterUI()
		t.h.MenuSelected(ids[command-1])
		p.leaveUI()
	}
}
