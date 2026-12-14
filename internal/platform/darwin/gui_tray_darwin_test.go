//go:build darwin && !ios && arm64

package darwin

import (
	"image"
	"image/color"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

// trayRecorder is a platform.TrayHandler used on the UI thread only.
type trayRecorder struct {
	activated  int
	selected   []string
	onActivate func()
	onSelect   func(id string)
}

func (r *trayRecorder) Activated() {
	r.activated++
	if r.onActivate != nil {
		r.onActivate()
	}
}

func (r *trayRecorder) MenuSelected(id string) {
	r.selected = append(r.selected, id)
	if r.onSelect != nil {
		r.onSelect(id)
	}
}

func openTray(t *testing.T, spec platform.TraySpec, rec *trayRecorder) *tray {
	t.Helper()
	var tr *tray
	onMain(t, func() {
		pt, err := gui.NewTray(spec, rec)
		if err != nil {
			panic(err)
		}
		tr = pt.(*tray)
	})
	t.Cleanup(func() { onMain(t, tr.Close) })
	return tr
}

// trayIcon returns a w×h image with an opaque red pixel at (0, 0) and a
// half-transparent blue one at (1, 0).
func trayIcon(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.SetRGBA(0, 0, color.RGBA{R: 255, A: 255})
	img.SetRGBA(1, 0, color.RGBA{B: 64, A: 128})
	return img
}

var testTrayMenu = []platform.MenuItem{
	{ID: "show", Title: "Show"},
	{ID: "off", Title: "Off", Disabled: true},
	{ID: "check", Title: "Check", Kind: platform.MenuItemCheckbox, Checked: true},
	{ID: "uncheck", Title: "Uncheck", Kind: platform.MenuItemCheckbox},
	{Separator: true},
	{ID: "more", Title: "More", Items: []platform.MenuItem{
		{ID: "more/a", Title: "A", Kind: platform.MenuItemRadio, Checked: true},
		{ID: "more/b", Title: "B", Kind: platform.MenuItemRadio},
		{ID: "more/deep", Title: "Deep", Items: []platform.MenuItem{{ID: "more/deep/x", Title: "X", Kind: platform.MenuItemCheckbox, Checked: true}}},
	}},
	{ID: "quit", Title: "Quit", Key: "mod-q", Role: platform.MenuItemRoleQuit},
}

const testTrayMenuDescription = "Show|Off(disabled)|Check(on)|Uncheck|---|More>[A(on)|B|Deep>[X(on)]]|Quit[q@cmd]"

// describeMenu summarizes a tray menu; submenu parents with a key equivalent
// or action items not wired to the tray target are marked.
func describeMenu(tr *tray, menu objc.ID) string {
	var parts []string
	n := int64(send(menu, "numberOfItems"))
	for i := int64(0); i < n; i++ {
		item := send(menu, "itemAtIndex:", i)
		if sendBool(item, "isSeparatorItem") {
			parts = append(parts, "---")
			continue
		}
		s := goString(send(item, "title"))
		if !sendBool(item, "isEnabled") {
			s += "(disabled)"
		}
		if send(item, "state") == objc.ID(controlStateOn) {
			s += "(on)"
		}
		keq := goString(send(item, "keyEquivalent"))
		if sub := send(item, "submenu"); sub != 0 {
			if keq != "" {
				s += "(miswired)"
			}
			s += ">[" + describeMenu(tr, sub) + "]"
		} else {
			if send(item, "target") != tr.target || objc.SEL(send(item, "action")) != sel("trayItemSelected:") {
				s += "(miswired)"
			}
			if keq != "" {
				s += "[" + formatTrayKeyEq(keq, uint64(send(item, "keyEquivalentModifierMask"))) + "]"
			}
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, "|")
}

func formatTrayKeyEq(keq string, mask uint64) string {
	var mods []string
	if mask&flagControl != 0 {
		mods = append(mods, "ctrl")
	}
	if mask&flagOption != 0 {
		mods = append(mods, "alt")
	}
	if mask&flagShift != 0 {
		mods = append(mods, "shift")
	}
	if mask&flagCommand != 0 {
		mods = append(mods, "cmd")
	}
	if len(mods) == 0 {
		return keq
	}
	return keq + "@" + strings.Join(mods, "+")
}

// whenMenuOpens runs fn through Post once AppKit starts tracking menu (Post
// keeps working inside menu tracking) and returns a function that stops
// watching. A delayed cancelTracking closes the menu if fn does not, so a
// failing test cannot leave the UI thread inside menu tracking.
func whenMenuOpens(menu objc.ID, fn func()) (stop func()) {
	center := send(class("NSNotificationCenter"), "defaultCenter")
	block := objc.NewBlock(func(objc.Block, objc.ID) { gui.Post(fn) })
	token := send(center, "addObserverForName:object:queue:usingBlock:",
		nsString("NSMenuDidBeginTrackingNotification"), menu, objc.ID(0), block)
	block.Release()
	modes := send(class("NSArray"), "arrayWithObject:", nsRunLoopCommonModes)
	send(menu, "performSelector:withObject:afterDelay:inModes:", sel("cancelTracking"), objc.ID(0), float64(3), modes)
	return func() {
		send(center, "removeObserver:", token)
		send(class("NSObject"), "cancelPreviousPerformRequestsWithTarget:selector:object:", menu, sel("cancelTracking"), objc.ID(0))
	}
}

// clickTray clicks the status item button with synthetic mouse events
// dispatched by NSApp: the down event is sent, the up event waits in the
// queue for the button's mouse tracking (it becomes NSApp.currentEvent).
// The status item must be placed (waitTrayPlaced).
func clickTray(tr *tray, down, up, flags uint64) {
	button := send(tr.item, "button")
	win := send(button, "window")
	frame := msgConvRect(button, sel("convertRect:toView:"), msgRect(button, sel("bounds")), 0)
	at := nsPoint{X: frame.Origin.X + frame.Size.W/2, Y: frame.Origin.Y + frame.Size.H/2}
	now := msgF64(send(class("NSProcessInfo"), "processInfo"), sel("systemUptime"))
	event := func(typ uint64) objc.ID {
		return send(class("NSEvent"), "mouseEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:clickCount:pressure:",
			typ, at, flags, now, int64(send(win, "windowNumber")), objc.ID(0), int64(0), int64(1), float32(1))
	}
	send(gui.nsApp, "postEvent:atStart:", event(up), true)
	send(gui.nsApp, "sendEvent:", event(down))
}

// waitTrayPlaced waits until the menu bar has laid out the status item: a
// new one starts in an empty window, where clicks hit nothing.
func waitTrayPlaced(t *testing.T, tr *tray) {
	t.Helper()
	waitFor(t, "status item placed", 5*time.Second, func() (placed bool) {
		onMain(t, func() {
			button := send(tr.item, "button")
			frame := msgConvRect(button, sel("convertRect:toView:"), msgRect(button, sel("bounds")), 0)
			at := nsPoint{X: frame.Origin.X + frame.Size.W/2, Y: frame.Origin.Y + frame.Size.H/2}
			placed = send(send(send(button, "window"), "contentView"), "hitTest:", at) == button
		})
		return placed
	})
}

func TestGUITray(t *testing.T) {
	requireVisibleGUI(t)
	rec := &trayRecorder{}
	tr := openTray(t, platform.TraySpec{Icon: trayIcon(54, 36), Template: true, Title: "ambi",
		Tooltip: "ambi tray", Menu: testTrayMenu}, rec)
	onMain(t, func() {
		if !gui.TrayAvailable() {
			t.Error("TrayAvailable = false")
		}
		button := send(tr.item, "button")
		if send(tr.item, "statusBar") != send(class("NSStatusBar"), "systemStatusBar") ||
			!sendBool(send(button, "window"), "isVisible") {
			t.Error("status item not shown in the system status bar")
		}
		img := send(button, "image")
		if img == 0 {
			t.Error("button has no image")
			return
		}
		if size := msgSize(img, sel("size")); size != (nsSize{W: 27, H: 18}) {
			t.Errorf("image size = %+v, want 27x18 pt", size)
		}
		if !sendBool(img, "isTemplate") {
			t.Error("image is not a template")
		}
		reps := send(img, "representations")
		if n := send(reps, "count"); n != 1 {
			t.Errorf("image has %d representations, want 1", n)
			return
		}
		rep := send(reps, "objectAtIndex:", uint64(0))
		if !sendBool(rep, "isKindOfClass:", class("NSBitmapImageRep")) {
			t.Error("representation is not an NSBitmapImageRep")
			return
		}
		type layout struct{ wide, high, bytesPerRow, bitsPerPixel, samples, format objc.ID }
		got := layout{send(rep, "pixelsWide"), send(rep, "pixelsHigh"), send(rep, "bytesPerRow"),
			send(rep, "bitsPerPixel"), send(rep, "samplesPerPixel"), send(rep, "bitmapFormat")}
		if (got != layout{54, 36, 216, 32, 4, 0}) || !sendBool(rep, "hasAlpha") || sendBool(rep, "isPlanar") {
			t.Errorf("bitmap layout = %+v hasAlpha=%v planar=%v", got, sendBool(rep, "hasAlpha"), sendBool(rep, "isPlanar"))
		}
		if size := msgSize(rep, sel("size")); size != (nsSize{W: 27, H: 18}) {
			t.Errorf("bitmap size = %+v, want 27x18 pt", size)
		}
		if !sendBool(send(rep, "colorSpace"), "isEqual:", send(class("NSColorSpace"), "sRGBColorSpace")) {
			t.Errorf("bitmap color space = %s, want sRGB", goString(send(send(rep, "colorSpace"), "localizedName")))
		}
		pixels := unsafe.Slice((*byte)(msgPtr(rep, sel("bitmapData"))), 8)
		if want := []byte{255, 0, 0, 255, 0, 0, 64, 128}; !slices.Equal(pixels, want) {
			t.Errorf("first pixels = %v, want %v", pixels, want)
		}
		if title := goString(send(button, "title")); title != "ambi" {
			t.Errorf("title = %q", title)
		}
		if pos := send(button, "imagePosition"); pos != objc.ID(imageLeft) {
			t.Errorf("imagePosition = %d, want NSImageLeft", pos)
		}
		if tip := goString(send(button, "toolTip")); tip != "ambi tray" {
			t.Errorf("toolTip = %q", tip)
		}
		if send(tr.item, "menu") != tr.menu || send(button, "action") != 0 {
			t.Error("without Activate the menu should be attached and the button have no action")
		}
		if sendBool(tr.menu, "autoenablesItems") {
			t.Error("menu autoenables items")
		}
		if d := describeMenu(tr, tr.menu); d != testTrayMenuDescription {
			t.Errorf("menu = %s\nwant   %s", d, testTrayMenuDescription)
		}
	})

	onMain(t, func() {
		for _, i := range []int64{0, 1, 2, 3, 6} { // 1 is disabled
			send(tr.menu, "performActionForItemAtIndex:", i)
		}
		more := send(send(tr.menu, "itemAtIndex:", int64(5)), "submenu")
		send(more, "performActionForItemAtIndex:", int64(0))
		send(more, "performActionForItemAtIndex:", int64(1))
		deep := send(send(more, "itemAtIndex:", int64(2)), "submenu")
		send(deep, "performActionForItemAtIndex:", int64(0))
		if want := []string{"show", "check", "uncheck", "quit", "more/a", "more/b", "more/deep/x"}; !slices.Equal(rec.selected, want) {
			t.Errorf("MenuSelected = %v, want %v", rec.selected, want)
		}
		if rec.activated != 0 {
			t.Errorf("Activated %d times without Activate", rec.activated)
		}
	})

	// Any click opens the attached menu, and the button sends no action.
	onMain(t, func() {
		opened := false
		stop := whenMenuOpens(tr.menu, func() {
			opened = true
			send(tr.menu, "cancelTracking")
		})
		send(send(tr.item, "button"), "performClick:", objc.ID(0))
		stop()
		if !opened || rec.activated != 0 {
			t.Errorf("click without Activate: menu opened %v, Activated %d", opened, rec.activated)
		}
	})
}

func TestGUITrayActivate(t *testing.T) {
	requireVisibleGUI(t)
	rec := &trayRecorder{}
	tr := openTray(t, platform.TraySpec{Icon: trayIcon(36, 36), Tooltip: "ambi", Menu: testTrayMenu, Activate: true}, rec)
	onMain(t, func() {
		button := send(tr.item, "button")
		if send(tr.item, "menu") != 0 {
			t.Error("menu attached while idle in Activate mode")
		}
		if send(button, "target") != tr.target || objc.SEL(send(button, "action")) != sel("trayClicked:") {
			t.Error("button not wired to trayClicked:")
		}
		if pos := send(button, "imagePosition"); pos != objc.ID(imageOnly) {
			t.Errorf("imagePosition = %d, want NSImageOnly", pos)
		}
		// Without a mouse event on the button (an accessibility press, the
		// action sent directly) the action activates.
		send(button, "performClick:", objc.ID(0))
		send(tr.target, "trayClicked:", button)
		if rec.activated != 2 || len(rec.selected) != 0 {
			t.Errorf("Activated %d, selected %v; want 2 activations", rec.activated, rec.selected)
		}
	})

	waitTrayPlaced(t, tr)
	onMain(t, func() { clickTray(tr, evLeftDown, evLeftUp, 0) })
	onMain(t, func() {
		if rec.activated != 3 {
			t.Errorf("left click: Activated %d times, want 3", rec.activated)
		}
	})

	// A right click and a Control-click open the menu: attached while it
	// is tracked (performClick: returns after tracking), detached after.
	// The menu can be updated while it is open.
	for _, c := range []struct {
		name            string
		down, up, flags uint64
	}{
		{"right click", evRightDown, evRightUp, 0},
		{"control-click", evLeftDown, evLeftUp, flagControl},
	} {
		var opened, attached bool
		var updated string
		onMain(t, func() {
			stop := whenMenuOpens(tr.menu, func() {
				opened = true
				attached = send(tr.item, "menu") == tr.menu
				tr.Update(platform.TraySpec{Icon: trayIcon(36, 36), Menu: []platform.MenuItem{{ID: "new", Title: "New"}}, Activate: true})
				updated = describeMenu(tr, tr.menu)
				send(tr.menu, "cancelTracking")
			})
			clickTray(tr, c.down, c.up, c.flags)
			stop()
			if !opened {
				t.Errorf("%s: menu not opened before the click returned", c.name)
			}
		})
		onMain(t, func() {
			if !attached || send(tr.item, "menu") != 0 {
				t.Errorf("%s: menu attached while open %v, attached after %v", c.name, attached, send(tr.item, "menu") != 0)
			}
			if updated != "New" {
				t.Errorf("%s: menu updated while open = %q", c.name, updated)
			}
			if rec.activated != 3 || len(rec.selected) != 0 {
				t.Errorf("%s: Activated %d, selected %v", c.name, rec.activated, rec.selected)
			}
			tr.Update(platform.TraySpec{Icon: trayIcon(36, 36), Menu: testTrayMenu, Activate: true})
		})
	}
}

func TestGUITrayUpdate(t *testing.T) {
	requireGUI(t)
	rec := &trayRecorder{}
	tr := openTray(t, platform.TraySpec{Icon: trayIcon(36, 36), Template: true, Title: "ambi", Tooltip: "tip", Menu: testTrayMenu}, rec)
	onMain(t, func() {
		tr.Update(platform.TraySpec{Icon: trayIcon(72, 36), Menu: []platform.MenuItem{
			{ID: "x", Title: "X", Kind: platform.MenuItemRadio, Checked: true},
			{ID: "y", Title: "Y", Kind: platform.MenuItemRadio},
		}, Activate: true})
		button := send(tr.item, "button")
		img := send(button, "image")
		if size := msgSize(img, sel("size")); size != (nsSize{W: 36, H: 18}) || sendBool(img, "isTemplate") {
			t.Errorf("image size %+v template %v, want 36x18 pt, not a template", size, sendBool(img, "isTemplate"))
		}
		if wide := send(send(send(img, "representations"), "objectAtIndex:", uint64(0)), "pixelsWide"); wide != 72 {
			t.Errorf("pixelsWide = %d, want 72", wide)
		}
		if title := goString(send(button, "title")); title != "" || send(button, "imagePosition") != objc.ID(imageOnly) {
			t.Errorf("title %q, imagePosition %d", title, send(button, "imagePosition"))
		}
		if send(button, "toolTip") != 0 {
			t.Errorf("toolTip = %q, want none", goString(send(button, "toolTip")))
		}
		if d := describeMenu(tr, tr.menu); d != "X(on)|Y" {
			t.Errorf("menu = %s", d)
		}
		if send(tr.item, "menu") != 0 || objc.SEL(send(button, "action")) != sel("trayClicked:") {
			t.Error("Activate: menu attached or button action missing")
		}
		send(tr.menu, "performActionForItemAtIndex:", int64(0))

		// Back to a menu-only item; an empty menu is not attached.
		tr.Update(platform.TraySpec{Icon: trayIcon(36, 36), Title: "t"})
		if send(tr.item, "menu") != 0 || send(button, "action") != 0 {
			t.Error("empty menu attached or button action left")
		}
		tr.Update(platform.TraySpec{Icon: trayIcon(36, 36), Title: "t", Menu: testTrayMenu})
		if send(tr.item, "menu") != tr.menu || send(button, "action") != 0 {
			t.Error("menu not attached after leaving Activate mode")
		}
		if !slices.Equal(rec.selected, []string{"x"}) || rec.activated != 0 {
			t.Errorf("selected %v, Activated %d", rec.selected, rec.activated)
		}
	})
}

func TestGUITrayClose(t *testing.T) {
	requireVisibleGUI(t)
	var before int
	var released objc.ID // weak references to the closed trays' native objects
	onMain(t, func() {
		before = len(trayTargets)
		released = send(send(class("NSHashTable"), "weakObjectsHashTable"), "retain")
	})
	defer onMain(t, func() { send(released, "release") })
	watch := func(tr *tray) {
		for _, obj := range []objc.ID{tr.item, tr.menu, tr.target} {
			send(released, "addObject:", obj)
		}
	}

	// Close from inside MenuSelected.
	rec := &trayRecorder{}
	tr := openTray(t, platform.TraySpec{Icon: trayIcon(36, 36), Menu: testTrayMenu, Activate: true}, rec)
	rec.onSelect = func(string) { tr.Close() }
	onMain(t, func() {
		watch(tr)
		item, menu, target := tr.item, tr.menu, tr.target
		send(item, "retain")
		defer send(item, "release")
		send(menu, "performActionForItemAtIndex:", int64(0))
		if sendBool(send(send(item, "button"), "window"), "isVisible") {
			t.Error("status item still shown after Close")
		}
		// Late actions and calls after Close do nothing.
		send(menu, "performActionForItemAtIndex:", int64(0))
		send(target, "trayClicked:", objc.ID(0))
		send(target, "trayItemSelected:", send(menu, "itemAtIndex:", int64(0)))
		tr.Close()
		tr.Update(platform.TraySpec{Title: "closed"})
		if !slices.Equal(rec.selected, []string{"show"}) || rec.activated != 0 {
			t.Errorf("after Close: selected %v, Activated %d", rec.selected, rec.activated)
		}
	})

	// Close from inside Activated.
	rec2 := &trayRecorder{}
	tr2 := openTray(t, platform.TraySpec{Icon: trayIcon(36, 36), Activate: true}, rec2)
	rec2.onActivate = tr2.Close
	onMain(t, func() {
		watch(tr2)
		button := send(tr2.item, "button")
		send(button, "performClick:", objc.ID(0))
		send(button, "performClick:", objc.ID(0))
		if rec2.activated != 1 {
			t.Errorf("Activated %d times, want 1", rec2.activated)
		}
	})

	// Close posted while the menu is open closes the menu; native objects must
	// remain alive throughout tracking and release once on a later DefaultMode turn.
	var watched3 objc.ID
	onMain(t, func() {
		watched3 = send(send(class("NSHashTable"), "weakObjectsHashTable"), "retain")
	})
	defer onMain(t, func() { send(watched3, "release") })
	rec3 := &trayRecorder{}
	tr3 := openTray(t, platform.TraySpec{Icon: trayIcon(36, 36), Menu: testTrayMenu}, rec3)
	var trackingCountAfterClose atomic.Int32
	trackingCountAfterClose.Store(-1)
	onMain(t, func() {
		watch(tr3)
		for _, obj := range []objc.ID{tr3.item, tr3.menu, tr3.target} {
			send(watched3, "addObject:", obj)
		}
		stop := whenMenuOpens(tr3.menu, func() {
			// Both posted closures run inside the same CommonModes drainPosted() turn
			// while performClick: is still inside NSEventTrackingRunLoopMode.
			gui.Post(func() { tr3.Close() })
			gui.Post(func() {
				trackingCountAfterClose.Store(int32(send(send(watched3, "allObjects"), "count")))
			})
		})
		send(send(tr3.item, "button"), "performClick:", objc.ID(0))
		stop()
		if !tr3.closed || len(rec3.selected) != 0 {
			t.Errorf("closed %v, selected %v", tr3.closed, rec3.selected)
		}
		if got := trackingCountAfterClose.Load(); got != 3 {
			t.Errorf("tracking Post watched3 count = %d, want 3 (released inside menu tracking!)", got)
		}
	})

	// The native objects go on a later turn of the default run loop mode.
	waitFor(t, "native objects released", 2*time.Second, func() (gone bool) {
		onMain(t, func() { gone = send(send(released, "allObjects"), "count") == 0 })
		return gone
	})
	onMain(t, func() {
		if n := len(trayTargets); n != before {
			t.Errorf("%d trays registered after Close, want %d", n, before)
		}
	})
}
