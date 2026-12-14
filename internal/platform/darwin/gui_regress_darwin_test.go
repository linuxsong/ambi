//go:build darwin && !ios && arm64

package darwin

import (
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

// Edit menu role items target the responder chain. The content view answers
// them as key chords.
func TestGUIEditActionsReachContentView(t *testing.T) {
	requireGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi edit actions", Width: 360, Height: 200, Hidden: true}, rec)
	item := func(action string) objc.ID {
		it := send(send(class("NSMenuItem"), "alloc"), "initWithTitle:action:keyEquivalent:", nsString(action), sel(action), nsString(""))
		return send(it, "autorelease")
	}
	validates := func(r objc.ID, it objc.ID) bool {
		return sendBool(r, "respondsToSelector:", sel("validateMenuItem:")) && sendBool(r, "validateMenuItem:", it)
	}
	var performed, enabled []bool
	onMain(t, func() {
		send(w.nsWindow, "makeFirstResponder:", w.view)
		for _, a := range []string{"undo:", "redo:", "cut:", "copy:", "paste:", "selectAll:"} {
			performed = append(performed, sendBool(w.view, "tryToPerform:with:", sel(a), item(a)))
			enabled = append(enabled, validates(w.view, item(a)))
		}
	})
	want := []platform.KeyEvent{
		{Down: true, Key: "z", Mods: platform.ModCmd},
		{Down: true, Key: "z", Mods: platform.ModCmd | platform.ModShift},
		{Down: true, Key: "x", Mods: platform.ModCmd},
		{Down: true, Key: "c", Mods: platform.ModCmd},
		{Down: true, Key: "v", Mods: platform.ModCmd},
		{Down: true, Key: "a", Mods: platform.ModCmd},
	}
	for i := range performed {
		if !performed[i] || !enabled[i] {
			t.Errorf("action %d: performed=%v enabled=%v", i, performed[i], enabled[i])
		}
	}
	rec.get(func() {
		if len(rec.keys) != len(want) {
			t.Fatalf("edit actions delivered keys %+v, want %+v", rec.keys, want)
		}
		for i := range want {
			if rec.keys[i] != want[i] {
				t.Errorf("key %d = %+v, want %+v", i, rec.keys[i], want[i])
			}
		}
		rec.keys = nil
	})
}

// The view's display link does not fire while the window is miniaturized;
// RequestFrame must still produce a frame (D021: the ui commits frames while
// occluded and retries the picture later).
func TestGUIFramesWhileMiniaturized(t *testing.T) {
	requireVisibleGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi minimized frames", Width: 200, Height: 120}, rec)
	var occlusionAllocs float64
	onMain(t, func() {
		occlusionAllocs = testing.AllocsPerRun(100, func() { w.Occluded() })
	})
	if occlusionAllocs != 0 {
		t.Errorf("Occluded allocated %g times per call", occlusionAllocs)
	}
	defer onMain(t, func() {
		if w.nsWindow != 0 {
			send(w.nsWindow, "deminiaturize:", objc.ID(0))
		}
	})
	onMain(t, func() { send(w.nsWindow, "miniaturize:", objc.ID(0)) })
	deadline := time.Now().Add(3 * time.Second)
	var mini bool
	for !mini && time.Now().Before(deadline) {
		onMain(t, func() { mini = sendBool(w.nsWindow, "isMiniaturized") })
		time.Sleep(20 * time.Millisecond)
	}
	if !mini {
		t.Skip("window could not be miniaturized")
	}
	waitFor(t, "minimized occlusion state", 2*time.Second, func() (ok bool) {
		onMain(t, func() { ok = w.Occluded() })
		return
	})
	var before int
	rec.get(func() { before = rec.frames })
	onMain(t, w.RequestFrame)
	waitFor(t, "a frame while miniaturized", 2*time.Second, func() (ok bool) {
		rec.get(func() { ok = rec.frames > before })
		return
	})
	onMain(t, func() {
		rec.get(func() { before = rec.frames })
		send(w.nsWindow, "deminiaturize:", objc.ID(0))
	})
	waitFor(t, "a frame from native restore notifications", 3*time.Second, func() (ok bool) {
		rec.get(func() { ok = rec.frames > before })
		return
	})
}

// CoreGraphics bindings for rendering layers offscreen (UI thread only).
var (
	cgOnce           sync.Once
	cgColorSpaceRGB  func() uintptr
	cgBitmapCreate   func(data unsafe.Pointer, w, h, bitsPerComponent, bytesPerRow, space uintptr, info uint32) uintptr
	cgSetFillColor   func(ctx uintptr, r, g, b, a float64)
	cgFillRect       func(ctx uintptr, r nsRect)
	cgBitmapImage    func(ctx uintptr) uintptr
	cgBitmapData     func(ctx uintptr) unsafe.Pointer
	cgContextRelease func(ctx uintptr)
	cgImageRelease   func(img uintptr)
	cgColorSpaceFree func(cs uintptr)
)

func loadCG() {
	cgOnce.Do(func() {
		cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			panic(err)
		}
		purego.RegisterLibFunc(&cgColorSpaceRGB, cg, "CGColorSpaceCreateDeviceRGB")
		purego.RegisterLibFunc(&cgBitmapCreate, cg, "CGBitmapContextCreate")
		purego.RegisterLibFunc(&cgSetFillColor, cg, "CGContextSetRGBFillColor")
		purego.RegisterLibFunc(&cgFillRect, cg, "CGContextFillRect")
		purego.RegisterLibFunc(&cgBitmapImage, cg, "CGBitmapContextCreateImage")
		purego.RegisterLibFunc(&cgBitmapData, cg, "CGBitmapContextGetData")
		purego.RegisterLibFunc(&cgContextRelease, cg, "CGContextRelease")
		purego.RegisterLibFunc(&cgImageRelease, cg, "CGImageRelease")
		purego.RegisterLibFunc(&cgColorSpaceFree, cg, "CGColorSpaceRelease")
	})
}

// contentsAtVisualTop renders, offscreen, a layer with the given geometry
// flip and contents gravity holding contents smaller than its bounds (as
// the last drawable is while live resize grows the window), and reports
// whether the contents appear at the visual top or bottom edge.
func contentsAtVisualTop(flipped bool, gravity objc.ID) (top, bottom bool) {
	const size, inner = 100, 50
	cs := cgColorSpaceRGB()
	defer cgColorSpaceFree(cs)
	const premultipliedLast = 1 // kCGImageAlphaPremultipliedLast
	src := cgBitmapCreate(nil, inner, inner, 8, inner*4, cs, premultipliedLast)
	defer cgContextRelease(src)
	cgSetFillColor(src, 1, 0, 0, 1)
	cgFillRect(src, nsRect{Size: nsSize{W: inner, H: inner}})
	img := cgBitmapImage(src)
	defer cgImageRelease(img)
	withPool(func() {
		// An unflipped container stands in for the window's layer tree.
		container := send(class("CALayer"), "layer")
		send(container, "setBounds:", nsRect{Size: nsSize{W: size, H: size}})
		layer := send(class("CALayer"), "layer")
		send(layer, "setFrame:", nsRect{Size: nsSize{W: size, H: size}})
		send(layer, "setGeometryFlipped:", flipped)
		send(layer, "setContents:", objc.ID(img))
		send(layer, "setContentsGravity:", gravity)
		send(container, "addSublayer:", layer)
		out := cgBitmapCreate(nil, size, size, 8, size*4, cs, premultipliedLast)
		defer cgContextRelease(out)
		send(container, "renderInContext:", objc.ID(out))
		// Bitmap memory starts with the visual top row.
		px := unsafe.Slice((*byte)(cgBitmapData(out)), size*size*4)
		red := func(row int) bool { return px[(row*size+10)*4] > 128 }
		top, bottom = red(10), red(size-10)
	})
	return top, bottom
}

// While live resize enlarges the window, the layer shows the previous,
// smaller drawable until the next frame; it must stay at the top-left like
// the ui's layout, or the content jumps vertically at every resize step.
func TestGUILayerKeepsStaleDrawableAtTopLeft(t *testing.T) {
	requireGUI(t)
	loadCG()
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi gravity", Width: 200, Height: 150, Resizable: true, Hidden: true}, rec)
	var flipped, top, bottom bool
	var gravity string
	onMain(t, func() {
		send(w.nsWindow, "setContentSize:", nsSize{W: 260, H: 190})
		flipped = sendBool(w.layer, "isGeometryFlipped")
		g := send(w.layer, "contentsGravity")
		gravity = goString(g)
		top, bottom = contentsAtVisualTop(flipped, g)
	})
	if !top || bottom {
		t.Errorf("layer (geometryFlipped=%v, contentsGravity=%q) shows undersized contents at the visual top=%v bottom=%v",
			flipped, gravity, top, bottom)
	}
	// The oracle itself: an unflipped layer with "topLeft" is the textbook case.
	var ctlTop bool
	onMain(t, func() { ctlTop, _ = contentsAtVisualTop(false, nsString("topLeft")) })
	if !ctlTop {
		t.Fatal("offscreen rendering oracle broken: unflipped topLeft contents not at the top")
	}
}

// Menu key equivalents must fire on the chord they were declared with and
// not on its unshifted sibling: AppKit matches printable equivalents by the
// produced character and ignores the Shift bit, so "mod-shift-n" used to
// fire on Command-N (shadowing a "mod-n" item) and never on Command-Shift-N.
func TestGUIMenuShiftedKeyEquivalents(t *testing.T) {
	requireGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi menu keys", Width: 200, Height: 100, Hidden: true}, rec)
	defer onMain(t, func() { gui.SetMenus(nil, nil) })
	// Events as AppKit delivers them on the US layout: characters (and
	// charactersIgnoringModifiers) include the effect of Shift.
	events := []struct {
		name  string
		code  uint16
		chars string
		flags uint64
		want  string
	}{
		{"cmd-shift-n", 45, "N", flagCommand | flagShift, "shift-n"},
		{"cmd-n", 45, "n", flagCommand, "n"},
		{"cmd-shift-/", 44, "?", flagCommand | flagShift, "shift-slash"},
		{"cmd-/", 44, "/", flagCommand, "slash"},
		{"cmd-shift-1", 18, "!", flagCommand | flagShift, "shift-1"},
		{"cmd-1", 18, "1", flagCommand, ""},
		{"cmd-shift-left", 123, "\uF702", flagCommand | flagShift | flagFunction, "shift-left"},
		{"cmd-left", 123, "\uF702", flagCommand | flagFunction, ""},
	}
	var got []string
	onMain(t, func() {
		// Shifted items first: AppKit takes the first matching item.
		gui.SetMenus([]platform.Menu{{Title: "File", Items: []platform.MenuItem{
			{ID: "shift-n", Title: "Shift N", Key: "mod-shift-n"},
			{ID: "shift-slash", Title: "Shift Slash", Key: "mod-shift-/"},
			{ID: "shift-1", Title: "Shift 1", Key: "mod-shift-1"},
			{ID: "shift-left", Title: "Shift Left", Key: "mod-shift-left"},
			{ID: "n", Title: "N", Key: "mod-n"},
			{ID: "slash", Title: "Slash", Key: "mod-/"},
		}}}, func(id string) { got = append(got, id) })
		file := send(send(send(gui.nsApp, "mainMenu"), "itemAtIndex:", int64(0)), "submenu")
		for _, e := range events {
			before := len(got)
			sendBool(file, "performKeyEquivalent:", keyEvent(t, w, evKeyDown, e.code, e.chars, e.flags, false))
			fired := ""
			if len(got) > before {
				fired = got[len(got)-1]
			}
			if fired != e.want {
				t.Errorf("%s fired %q, want %q", e.name, fired, e.want)
			}
		}
	})
}

// Activate orders the window front (key status needs an active app, which
// a locked or background test session may not have).
func TestGUIActivate(t *testing.T) {
	requireVisibleGUI(t)
	w := openWindow(t, platform.WindowOptions{Title: "ambi activate", Width: 200, Height: 100}, &recorder{})
	var visible bool
	onMain(t, func() {
		send(w.nsWindow, "orderOut:", objc.ID(0))
		w.Activate()
		visible = sendBool(w.nsWindow, "isVisible")
	})
	if !visible {
		t.Fatal("window not visible after Activate")
	}
	onMain(t, func() { w.Close(); w.Activate() }) // closed: no-op
}
