//go:build darwin && !ios && arm64

package darwin

import (
	"errors"
	"image"
	"image/draw"
	"time"
	"unsafe"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

var _ platform.TraySupport = (*app)(nil)

// trayTargets maps AmbiPlatformTrayTarget instances to their open trays
// (main thread only).
var trayTargets = map[objc.ID]*tray{}

const (
	trayIconHeight = 18 // points

	statusItemVariableLength = float64(-1) // NSVariableStatusItemLength

	eventTypeLeftMouseDown  = 1 // NSEventTypeLeftMouseDown
	eventTypeLeftMouseUp    = 2 // NSEventTypeLeftMouseUp
	eventTypeRightMouseDown = 3 // NSEventTypeRightMouseDown
	eventTypeRightMouseUp   = 4 // NSEventTypeRightMouseUp

	trayMouseUpMask     = uint64(1<<eventTypeLeftMouseUp | 1<<eventTypeRightMouseUp)
	trayPanelActionMask = uint64(1<<eventTypeLeftMouseDown | 1<<eventTypeRightMouseUp)

	traySuppressToggleWindow = 250 * time.Millisecond

	imageOnly      = uint64(1) // NSImageOnly
	imageLeft      = uint64(2) // NSImageLeft
	controlStateOn = int64(1)  // NSControlStateValueOn
)

// tray implements platform.Tray with an NSStatusItem. Main thread only.
type tray struct {
	app                    *app
	h                      platform.TrayHandler
	item                   objc.ID // NSStatusItem, retained
	target                 objc.ID // AmbiPlatformTrayTarget, retained
	menu                   objc.ID // NSMenu, retained; Update replaces its items
	panel                  *trayPanel
	suppressToggleUntil    time.Time
	suppressToggleEventNum int64
	suppressToggleHasEvent bool
	activate               bool
	closed                 bool
}

// NewTray implements platform.TraySupport.
func (a *app) NewTray(spec platform.TraySpec, h platform.TrayHandler) (platform.Tray, error) {
	assertMain("NewTray")
	if h == nil {
		return nil, errors.New("darwin: NewTray requires a handler")
	}
	if a.shuttingDown {
		return nil, errors.New("darwin: NewTray called during shutdown")
	}
	t := &tray{app: a, h: h}
	withPool(func() {
		bar := send(class("NSStatusBar"), "systemStatusBar")
		t.item = send(send(bar, "statusItemWithLength:", statusItemVariableLength), "retain")
		t.target = send(objc.ID(clsTrayTarget), "new")
		t.menu = send(send(class("NSMenu"), "alloc"), "initWithTitle:", nsString(""))
		send(t.menu, "setAutoenablesItems:", false)
		button := send(t.item, "button")
		send(button, "setTarget:", t.target)
		send(button, "sendActionOn:", trayMouseUpMask)
		t.update(spec)
	})
	trayTargets[t.target] = t
	a.trackTray(t)
	return t, nil
}

// TrayAvailable implements platform.TraySupport: the menu bar always shows
// status items.
func (a *app) TrayAvailable() bool {
	assertMain("TrayAvailable")
	return true
}

// Update implements platform.Tray.
func (t *tray) Update(spec platform.TraySpec) {
	assertMain("Tray.Update")
	if t.closed {
		return
	}
	withPool(func() { t.update(spec) })
}

func (t *tray) update(spec platform.TraySpec) {
	button := send(t.item, "button")
	send(button, "setImage:", trayImage(spec.Icon, spec.Template))
	send(button, "setTitle:", nsString(spec.Title))
	position := imageOnly
	if spec.Title != "" {
		position = imageLeft
	}
	send(button, "setImagePosition:", position)
	var tip objc.ID
	if spec.Tooltip != "" {
		tip = nsString(spec.Tooltip)
	}
	send(button, "setToolTip:", tip)

	// The menu keeps its identity, so an open menu updates in place.
	send(t.menu, "removeAllItems")
	t.addItems(t.menu, spec.Menu)
	t.activate = spec.Activate
	if t.activate {
		send(t.item, "setMenu:", objc.ID(0))
		send(button, "setAction:", sel("trayClicked:"))
		return
	}
	// With a menu, AppKit opens it on any click and sends no action.
	send(button, "setAction:", objc.SEL(0))
	send(t.item, "setMenu:", t.attachableMenu())
}

// attachableMenu returns the menu, or nil while it is empty.
func (t *tray) attachableMenu() objc.ID {
	if send(t.menu, "numberOfItems") == 0 {
		return 0
	}
	return t.menu
}

// addItems appends items to menu. Action items report to the tray target
// with their ID as the represented object. Leaf items apply Key equivalents
// through parseKeyEquivalent; parent submenu items and Role are ignored.
func (t *tray) addItems(menu objc.ID, items []platform.MenuItem) {
	for _, it := range items {
		if it.Separator {
			send(menu, "addItem:", send(class("NSMenuItem"), "separatorItem"))
			continue
		}
		keyEq, mask, hasKey := "", uint64(0), false
		if it.Items == nil && it.Key != "" {
			keyEq, mask, hasKey = parseKeyEquivalent(it.Key)
		}
		item := send(send(class("NSMenuItem"), "alloc"), "initWithTitle:action:keyEquivalent:",
			nsString(it.Title), objc.SEL(0), nsString(keyEq))
		if hasKey {
			send(item, "setKeyEquivalentModifierMask:", mask)
		}
		if it.Items != nil {
			sub := send(send(class("NSMenu"), "alloc"), "initWithTitle:", nsString(it.Title))
			send(sub, "setAutoenablesItems:", false)
			t.addItems(sub, it.Items)
			send(item, "setSubmenu:", sub)
			send(sub, "release")
		} else {
			send(item, "setTarget:", t.target)
			send(item, "setAction:", sel("trayItemSelected:"))
			send(item, "setRepresentedObject:", nsString(it.ID))
		}
		send(item, "setEnabled:", !it.Disabled)
		// AppKit has no built-in radio dot on-state image; both checkbox and
		// radio items use NSControlStateValueOn.
		if it.Checked {
			send(item, "setState:", controlStateOn)
		}
		send(menu, "addItem:", item)
		send(item, "release")
	}
}

// setPanel attaches or detaches a tray popup panel and switches button click
// delivery between mouse-down (panel toggle without resignKey/reopen race) and
// standard mouse-up.
func (t *tray) setPanel(p *trayPanel) {
	t.panel = p
	t.clearSuppressToggle()
	if t.closed || t.item == 0 {
		return
	}
	mask := trayMouseUpMask
	if p != nil {
		mask = trayPanelActionMask
	}
	send(send(t.item, "button"), "sendActionOn:", mask)
}

func (t *tray) clearSuppressToggle() {
	t.suppressToggleUntil = time.Time{}
	t.suppressToggleEventNum = 0
	t.suppressToggleHasEvent = false
}

func (t *tray) armSuppressToggle(event objc.ID) {
	t.suppressToggleUntil = time.Now().Add(traySuppressToggleWindow)
	if event != 0 {
		t.suppressToggleEventNum = int64(send(event, "eventNumber"))
		t.suppressToggleHasEvent = true
	} else {
		t.suppressToggleEventNum = 0
		t.suppressToggleHasEvent = false
	}
}

func shouldConsumeSuppressToggle(now time.Time, until time.Time, hasEvent bool, armedNum, evNum int64, matchEventNum bool) bool {
	if until.IsZero() || now.After(until) {
		return false
	}
	if !hasEvent || !matchEventNum {
		return true
	}
	return evNum == armedNum
}

func (t *tray) shouldSuppressToggle(event objc.ID) bool {
	if t.suppressToggleUntil.IsZero() {
		return false
	}
	until, hasEvent, armedNum := t.suppressToggleUntil, t.suppressToggleHasEvent, t.suppressToggleEventNum
	t.clearSuppressToggle()
	// Only suppress when the panel actually hid on resignKey.
	if t.panel == nil || !t.panel.hidden {
		return false
	}
	var evNum int64
	matchNum := false
	if event != 0 {
		evNum = int64(send(event, "eventNumber"))
		matchNum = true
	}
	return shouldConsumeSuppressToggle(time.Now(), until, hasEvent, armedNum, evNum, matchNum)
}

// openMenuNow attaches the tray menu, runs modal tracking via performClick:,
// and detaches the menu once tracking returns.
func (t *tray) openMenuNow() {
	if t.closed || !t.activate || t.attachableMenu() == 0 {
		return
	}
	if t.app != nil {
		t.app.enterCallback()
		defer t.app.leaveCallback()
	}
	// performClick: tracks the attached menu before it returns.
	send(t.item, "setMenu:", t.menu)
	send(send(t.item, "button"), "performClick:", objc.ID(0))
	if !t.closed && t.activate {
		send(t.item, "setMenu:", objc.ID(0))
	}
}

func isMouseDownEvent(event objc.ID) bool {
	if event == 0 {
		return false
	}
	switch send(event, "type") {
	case eventTypeLeftMouseDown, eventTypeRightMouseDown:
		return true
	}
	return false
}

// clicked handles the button's action in Activate mode, given the current
// event. A right click or Control-click on the button opens the menu;
// anything else, including a press without a mouse event on the button
// (accessibility), activates.
func (t *tray) clicked(event objc.ID) {
	if !t.isMenuClick(event) {
		if t.shouldSuppressToggle(event) {
			return
		}
		if ah, ok := t.h.(platform.TrayAnchorHandler); ok {
			ah.ActivatedAt(t.anchor())
		} else {
			t.h.Activated()
		}
		return
	}
	t.clearSuppressToggle()
	if mo, ok := t.h.(platform.TrayMenuOpeningHandler); ok {
		mo.MenuOpening()
	}
	if t.closed || (t.app != nil && (t.app.shuttingDown || t.app.dead.Load())) || t.attachableMenu() == 0 {
		return
	}
	// When triggered from mouseDown (Ctrl+LeftMouseDown in panel-attached mode),
	// schedule menu tracking in NSDefaultRunLoopMode so the button finishes
	// trackMouse: before performClick: enters nested menu tracking.
	if isMouseDownEvent(event) {
		send(t.target, "performSelector:withObject:afterDelay:", sel("trayOpenMenu:"), objc.ID(0), float64(0))
		return
	}
	t.openMenuNow()
}

func (t *tray) isMenuClick(event objc.ID) bool {
	if event == 0 || send(event, "window") != send(send(t.item, "button"), "window") {
		return false
	}
	switch send(event, "type") {
	case eventTypeRightMouseDown, eventTypeRightMouseUp:
		return true
	case eventTypeLeftMouseDown, eventTypeLeftMouseUp:
		return uint64(send(event, "modifierFlags"))&flagControl != 0
	}
	return false
}

// itemSelected handles a menu item's action.
func (t *tray) itemSelected(item objc.ID) {
	if sendBool(item, "isEnabled") {
		t.h.MenuSelected(goString(send(item, "representedObject")))
	}
}

// Close implements platform.Tray. AppKit may still be using the native
// objects (Close from a handler, or posted while the menu is open), so they
// are released once the run loop is back in its default mode, outside menu
// tracking; menu items that outlive the menu no longer point to the target.
func (t *tray) Close() {
	assertMain("Tray.Close")
	if t.closed {
		return
	}
	t.closed = true
	if t.app != nil {
		t.app.untrackTray(t)
	}
	if t.panel != nil {
		t.panel.detachOwner()
	}
	t.clearSuppressToggle()
	delete(trayTargets, t.target)
	releaseIDs := make([]objc.ID, 0, 3)
	withPool(func() {
		send(class("NSObject"), "cancelPreviousPerformRequestsWithTarget:selector:object:", t.target, sel("trayOpenMenu:"), objc.ID(0))
		send(t.menu, "cancelTrackingWithoutAnimation")
		clearTargets(t.menu)
		button := send(t.item, "button")
		send(button, "setTarget:", objc.ID(0))
		send(button, "setAction:", objc.SEL(0))
		send(t.item, "setMenu:", objc.ID(0))
		if t.item != 0 {
			send(send(class("NSStatusBar"), "systemStatusBar"), "removeStatusItem:", t.item)
		}
		for _, obj := range []objc.ID{t.menu, t.item, t.target} {
			if obj != 0 {
				releaseIDs = append(releaseIDs, obj)
			}
		}
		t.menu, t.item, t.target = 0, 0, 0
		if len(releaseIDs) > 0 {
			if t.app != nil && t.app.running {
				t.app.scheduleRelease(releaseIDs...)
			} else {
				for _, obj := range releaseIDs {
					send(obj, "release")
				}
			}
		}
	})
}

func clearTargets(menu objc.ID) {
	n := int64(send(menu, "numberOfItems"))
	for i := int64(0); i < n; i++ {
		item := send(menu, "itemAtIndex:", i)
		send(item, "setTarget:", objc.ID(0))
		if sub := send(item, "submenu"); sub != 0 {
			clearTargets(sub)
		}
	}
}

// trayImage returns an autoreleased NSImage of img, trayIconHeight points
// high, whose bitmap keeps all pixels of img (36 px high is sharp on Retina
// displays), or nil without an image.
func trayImage(img image.Image, template bool) objc.ID {
	if img == nil || img.Bounds().Empty() {
		return 0
	}
	b := img.Bounds()
	rgba := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(rgba, rgba.Rect, img, b.Min, draw.Src)
	// The default bitmap format is premultiplied RGBA, like image.RGBA.
	rep := msgBitmapRep(send(class("NSBitmapImageRep"), "alloc"),
		sel("initWithBitmapDataPlanes:pixelsWide:pixelsHigh:bitsPerSample:samplesPerPixel:hasAlpha:isPlanar:colorSpaceName:bytesPerRow:bitsPerPixel:"),
		0, int64(b.Dx()), int64(b.Dy()), 8, 4, true, false, nsString("NSDeviceRGBColorSpace"), int64(rgba.Stride), 32)
	if rep == 0 {
		return 0
	}
	send(rep, "autorelease")
	copy(unsafe.Slice((*byte)(msgPtr(rep, sel("bitmapData"))), len(rgba.Pix)), rgba.Pix)
	// Go images are sRGB.
	if srgb := send(rep, "bitmapImageRepByRetaggingWithColorSpace:", send(class("NSColorSpace"), "sRGBColorSpace")); srgb != 0 {
		rep = srgb
	}
	size := nsSize{W: trayIconHeight * float64(b.Dx()) / float64(b.Dy()), H: trayIconHeight}
	send(rep, "setSize:", size)
	nsImage := send(send(class("NSImage"), "alloc"), "initWithSize:", size)
	send(nsImage, "addRepresentation:", rep)
	send(nsImage, "setTemplate:", template)
	return send(nsImage, "autorelease")
}
