package ui

import (
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// TitleBarStyle selects how the title bar and the content share the top
// of a window.
type TitleBarStyle uint8

const (
	// TitleBarStandard keeps the system title bar above the content.
	TitleBarStandard TitleBarStyle = iota
	// TitleBarOverlay extends the content into the title bar on macOS,
	// Windows, and X11 with a compatible window manager. Read
	// Cx.TitleBarArea to adapt the layout to the actual window.
	TitleBarOverlay
)

// TitleBarHeightOption selects a platform-defined overlay title bar height.
type TitleBarHeightOption uint8

const (
	// TitleBarHeightStandard uses the platform's usual title bar height.
	TitleBarHeightStandard TitleBarHeightOption = iota
	// TitleBarHeightTall makes room for tabs or a toolbar.
	TitleBarHeightTall
)

// TitleBarArea describes the part of the title bar shared with the content
// in logical pixels. A zero area means the content starts below the title
// bar or there is no title bar.
type TitleBarArea struct {
	Height     float32
	LeftInset  float32 // space to reserve at the physical left for window controls
	RightInset float32 // space to reserve at the physical right for window controls
}

// TitleBarArea returns the title bar band at the top of the content. It is
// zero for standard windows, platforms without overlay, and macOS full
// screen. Views reading it in Render or a component's Build render again
// when the area changes; handlers read the current area without subscribing.
func (cx *Cx) TitleBarArea() TitleBarArea {
	w := cx.w
	if cx.trackDeps {
		if e := w.views[cx.view]; e != nil {
			e.windowDeps |= viewDepTitleBarArea
		}
	}
	cx.recordSkipDep(skipDepTitleBarArea)
	return w.titleBar.area()
}

// MovesWindow extends window dragging to this element and descendants
// that have no press handler of their own. In an overlay window empty places
// within the title bar band already move the window. Title bar click
// gestures work here too. On Windows the system handles dragging and
// double-clicking the drag region. The marker has no effect without an overlay.
func (d *DivElement) MovesWindow() *DivElement {
	d.flags |= divMovesWindow
	return d
}

// Minimize asks the window system to minimize the window and returns
// immediately. Activate restores it. Already minimized, hidden, active modal,
// and modal-blocked windows are left as they are, as are full-screen macOS
// windows. In Headless mode the request takes effect on the next message pump
// and notifies state subscribers; Web, Android and iOS have no window backend yet.
func (w *Window) Minimize() {
	if w == nil || w.rt == nil {
		return
	}
	rt := w.rt
	if rt.closed || rt.isActiveModal() || rt.isModalBlocked() {
		return
	}
	if rt.plat != nil {
		rt.plat.Minimize()
	} else if rt.app.plat == nil {
		rt.headlessTitleBar().minimizes++
		rt.queueHeadlessStateReq(headlessReqMinimize)
	}
}

// ToggleMaximize asks the window system to maximize or restore the window
// and returns immediately. On macOS it toggles zoom, leaving full-screen
// windows as they are. FixedSize, Dialog, Utility, hidden and minimized
// windows are left as they are. In Headless mode the request takes effect on
// the next message pump and notifies state subscribers; Web, Android and iOS
// have no window backend yet.
func (w *Window) ToggleMaximize() {
	if w == nil || w.rt == nil {
		return
	}
	rt := w.rt
	if rt.closed || !rt.canMaximize() {
		return
	}
	if rt.plat != nil {
		rt.plat.ToggleMaximize()
	} else if rt.app.plat == nil {
		rt.headlessTitleBar().toggles++
		rt.queueHeadlessStateReq(headlessReqToggleMaximize)
	}
}

type titleBarState struct {
	window          platform.TitleBarWindow
	directionWindow platform.TitleBarDirectionWindow
	direction       LayoutDirection
	report          TitleBarArea
	standardHeight  float32
	drawn           [2][]platform.WindowControl
	controlStyle    platform.WindowControlStyle
	decoration      platform.WindowDecoration
	native          [2]Size
	zoomed          bool

	moveStart    Point
	moveArmed    bool
	movePressSeq uint64
	firstPress   time.Time

	placed [2]platform.Rect
}

func (t *titleBarState) area() TitleBarArea {
	if t == nil {
		return TitleBarArea{}
	}
	return t.report
}

func (t *titleBarState) height() float32 {
	if t == nil {
		return 0
	}
	return max(t.report.Height, t.standardHeight)
}

func (w *windowRuntime) setTitleBar(win platform.TitleBarWindow) {
	if ht, ok := win.(*headlessTitleBar); ok && w.winState.value == WindowStateMaximized {
		ht.maximized = true
	}
	directionWindow, _ := win.(platform.TitleBarDirectionWindow)
	w.titleBar = &titleBarState{window: win, directionWindow: directionWindow}
	w.syncTitleBarDirection()
	w.titleBarChanged()
}

func (w *windowRuntime) syncTitleBarDirection() bool {
	if t := w.titleBar; t.directionWindow != nil {
		if direction := w.resolvedDirection(); direction != t.direction {
			t.direction = direction
			t.directionWindow.SetTitleBarDirection(direction == LayoutDirectionRightToLeft)
			return true
		}
	}
	return false
}

func (w *windowRuntime) titleBarChanged() {
	if w.refreshTitleBar() {
		w.markDirty()
	}
}

// refreshTitleBar invalidates the inputs consumed by the next build pass.
func (w *windowRuntime) refreshTitleBar() bool {
	t := w.titleBar
	if t == nil || w.closed {
		return false
	}
	area := TitleBarArea(t.window.TitleBarArea())
	var standardHeight float32
	if standard, ok := t.window.(platform.StandardTitleBarWindow); ok {
		standardHeight = standard.StandardTitleBarHeight()
	}
	var decoration platform.WindowDecoration
	if window, ok := t.window.(platform.WindowDecorationWindow); ok {
		decoration = window.WindowDecoration()
	}
	left, right, style := t.window.DrawnControls()
	if w.winState.value == WindowStateFullScreen {
		// Some backends keep the overlay in full screen even though they
		// ignore maximize. Keep the reported insets in step with the slots.
		withoutMaximize := func(controls []platform.WindowControl, inset *float32) []platform.WindowControl {
			if !slices.Contains(controls, platform.WindowControlMaximize) {
				return controls
			}
			visible := slices.DeleteFunc(slices.Clone(controls), func(c platform.WindowControl) bool {
				return c == platform.WindowControlMaximize
			})
			*inset = max(0, *inset-float32(len(controls)-len(visible))*style.ButtonWidth())
			return visible
		}
		left = withoutMaximize(left, &area.LeftInset)
		right = withoutMaximize(right, &area.RightInset)
	}
	nativeLeft, nativeRight := t.window.NativeControlBounds()
	native := [2]Size{{nativeLeft.W, nativeLeft.H}, {nativeRight.W, nativeRight.H}}
	zoomed := t.window.Maximized()
	if _, ok := w.plat.(platform.GeometryWindow); ok {
		zoomed = w.winState.value == WindowStateMaximized
	}
	areaChanged := area != t.report
	contentChanged := standardHeight != t.standardHeight
	if !areaChanged && !contentChanged && native == t.native && zoomed == t.zoomed &&
		style == t.controlStyle && decoration == t.decoration &&
		slices.Equal(left, t.drawn[0]) && slices.Equal(right, t.drawn[1]) {
		return false
	}
	t.report, t.native, t.zoomed = area, native, zoomed
	t.standardHeight, t.controlStyle, t.decoration = standardHeight, style, decoration
	t.drawn[0] = append(t.drawn[0][:0], left...)
	t.drawn[1] = append(t.drawn[1][:0], right...)
	if t.height() <= 0 {
		t.moveArmed = false
	}
	t.firstPress = time.Time{}
	// Heights, drawn controls, decorations and native placeholder sizes are build input.
	// Rebuild from cached output where Render did not read the area.
	w.layoutVersion++
	if areaChanged || contentChanged {
		for _, e := range w.views {
			switch {
			case areaChanged && e.windowDeps&viewDepTitleBarArea != 0:
				w.dirtyViewBy(e, causeTitleBar)
			case contentChanged && e.windowDeps&viewDepWindowSize != 0:
				w.dirtyViewBy(e, causeWindowSize)
			}
		}
	}
	return true
}
