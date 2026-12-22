//go:build darwin && !ios && arm64

package darwin

import (
	"math"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	styleFullSizeContentView = 1 << 15

	titleVisibilityHidden = 1 // NSWindowTitleHidden
	toolbarStyleUnified   = 3 // NSWindowToolbarStyleUnified
	titleBarSeparatorNone = 1 // NSTitlebarSeparatorStyleNone
	layoutRightToLeft     = 1 // NSUserInterfaceLayoutDirectionRightToLeft

	titleBarLayoutContext = uintptr(1) // distinct from the firstResponder observer
	titleBarLayoutKey     = "contentLayoutRect"
	titleBarFrameChanged  = "NSViewFrameDidChangeNotification"
)

type overlayTitleBar struct {
	customHeight   float64
	placesControls bool

	area      platform.TitleBarArea
	bounds    [2]platform.Rect // default native group in content coordinates
	placement [2]platform.Rect // last app-placed rects, kept through full screen
	buttons   [3]titleBarButton
	side      int // 0 for left, 1 for right
	zoomed    bool

	frameNotification objc.ID
	observingLayout   bool
	refreshQueued     bool
	updating          bool
	mouseDown         objc.ID // retained while the primary press is in progress
}

type titleBarButton struct {
	view, parent objc.ID
	// natural uses a top-left origin, with X measured from the physical
	// edge on this side of the window. applied is in parent coordinates.
	natural, applied nsRect
}

var _ platform.TitleBarWindow = (*window)(nil)

func (w *window) configureOverlay(opts platform.WindowOptions) {
	bar := &overlayTitleBar{placesControls: opts.PlaceWindowControls}
	w.titleBar = bar
	send(w.nsWindow, "setTitlebarAppearsTransparent:", true)
	send(w.nsWindow, "setTitleVisibility:", int64(titleVisibilityHidden))
	if opts.TitleBarCustomHeight > 0 && !math.IsInf(float64(opts.TitleBarCustomHeight), 0) {
		bar.customHeight = float64(opts.TitleBarCustomHeight)
	} else if opts.TitleBarHeight == platform.TitleBarHeightTall {
		toolbar := send(send(class("NSToolbar"), "alloc"), "initWithIdentifier:", nsString("AmbiOverlayTitleBar"))
		send(w.nsWindow, "setToolbar:", toolbar)
		send(w.nsWindow, "setToolbarStyle:", int64(toolbarStyleUnified))
		send(w.nsWindow, "setTitlebarSeparatorStyle:", int64(titleBarSeparatorNone))
		send(toolbar, "release")
	}
}

func (w *window) startTitleBarObservation() {
	bar := w.titleBar
	if bar == nil || bar.observingLayout {
		return
	}
	bar.frameNotification = send(nsString(titleBarFrameChanged), "retain")
	send(w.nsWindow, "addObserver:forKeyPath:options:context:", w.delegate,
		nsString(titleBarLayoutKey), uint64(0), titleBarLayoutContext)
	bar.observingLayout = true
	w.updateTitleBar()
}

func (w *window) endTitleBarObservation() {
	bar := w.titleBar
	if bar == nil {
		return
	}
	w.saveTitleBarMouseDown(0)
	if bar.observingLayout && w.nsWindow != 0 && w.delegate != 0 {
		send(w.nsWindow, "removeObserver:forKeyPath:context:", w.delegate, nsString(titleBarLayoutKey), titleBarLayoutContext)
	}
	bar.observingLayout = false
	if bar.frameNotification != 0 {
		center := send(class("NSNotificationCenter"), "defaultCenter")
		send(center, "removeObserver:name:object:", w.delegate, bar.frameNotification, objc.ID(0))
	}
	for i := range bar.buttons {
		if bar.buttons[i].view != 0 {
			send(bar.buttons[i].view, "release")
			bar.buttons[i].view = 0
		}
	}
	if bar.frameNotification != 0 {
		send(bar.frameNotification, "release")
		bar.frameNotification = 0
	}
	w.titleBar = nil
}

func (w *window) scheduleTitleBarUpdate() {
	bar := w.titleBar
	if bar == nil || !w.live() || bar.updating || bar.refreshQueued {
		return
	}
	bar.refreshQueued = true
	w.app.Post(func() {
		bar.refreshQueued = false
		w.updateTitleBar()
	})
}

func (w *window) updateTitleBar() {
	bar := w.titleBar
	if bar == nil || w.closed || bar.updating {
		return
	}
	oldArea, oldBounds, oldZoomed := bar.area, bar.bounds, bar.zoomed
	bar.updating = true
	bar.area, bar.bounds = platform.TitleBarArea{}, [2]platform.Rect{}
	bar.zoomed = false
	if w.phase == phaseIdle && !w.inFullScreen() {
		w.layoutTitleBar(bar)
		bar.zoomed = w.currentState() == platform.WindowStateMaximized
	}
	bar.updating = false
	if w.live() && (bar.area != oldArea || bar.bounds != oldBounds || bar.zoomed != oldZoomed) {
		w.h.TitleBarChanged()
	}
}

func (w *window) layoutTitleBar(bar *overlayTitleBar) {
	frame := msgRect(w.nsWindow, sel("frame"))
	layout := msgRect(w.nsWindow, sel("contentLayoutRect"))
	height := min(frame.Size.H, max(frame.Size.H-layout.Size.H, bar.customHeight))
	if height <= 0 {
		return
	}
	bar.area.Height = float32(height)
	width := msgRect(w.view, sel("bounds")).Size.W
	side := 0
	if send(w.nsWindow, "windowTitlebarLayoutDirection") == layoutRightToLeft {
		side = 1
	}
	var group nsRect
	for i := range bar.buttons {
		// NSWindowCloseButton, NSWindowMiniaturizeButton, NSWindowZoomButton.
		view := send(w.nsWindow, "standardWindowButton:", uint64(i))
		button := &bar.buttons[i]
		if view == 0 || sendBool(view, "isHidden") {
			w.watchTitleBarButton(button, 0)
			button.parent = 0
			continue
		}
		w.watchTitleBarButton(button, view)
		parent := send(view, "superview")
		if parent == 0 {
			button.parent = 0
			continue
		}
		nativeFrame := msgRect(view, sel("frame"))
		if parent != button.parent || side != bar.side || nativeFrame != button.applied {
			natural := msgConvRect(w.view, sel("convertRect:fromView:"), nativeFrame, parent)
			if side == 1 {
				natural.Origin.X = width - natural.Origin.X - natural.Size.W
			}
			button.natural, button.parent, button.applied = natural, parent, nsRect{}
		}
		group = unionTitleBarRects(group, button.inContent(width, side))
	}
	bar.side = side
	if group.Size.W <= 0 || group.Size.H <= 0 {
		return
	}

	origin := group.Origin
	if bar.customHeight > 0 {
		origin.Y = max(0, (height-group.Size.H)/2)
	}
	bar.bounds[side] = platform.Rect{X: float32(origin.X), Y: float32(origin.Y), W: float32(group.Size.W), H: float32(group.Size.H)}
	placement := bar.placement[side]
	if bar.placesControls && !placement.Empty() {
		origin.X = float64(placement.X)
		origin.Y = min(max(0, float64(placement.Y)+(float64(placement.H)-group.Size.H)/2), max(0, height-group.Size.H))
	}
	if !bar.placesControls {
		if side == 0 {
			bar.area.LeftInset = float32(group.Origin.X + group.Size.W)
		} else {
			bar.area.RightInset = float32(width - group.Origin.X)
		}
	}
	if !bar.placesControls && bar.customHeight == 0 {
		return
	}
	w.positionTitleBarButtons(bar, group, origin, width)
}

func (w *window) watchTitleBarButton(button *titleBarButton, view objc.ID) {
	if button.view == view {
		return
	}
	center := send(class("NSNotificationCenter"), "defaultCenter")
	name := w.titleBar.frameNotification
	if button.view != 0 {
		send(center, "removeObserver:name:object:", w.delegate, name, button.view)
		send(button.view, "release")
	}
	*button = titleBarButton{view: view}
	if view != 0 {
		send(view, "retain")
		send(view, "setPostsFrameChangedNotifications:", true)
		send(center, "addObserver:selector:name:object:", w.delegate, sel("titleBarFrameChanged:"), name, view)
	}
}

func (button *titleBarButton) inContent(width float64, side int) nsRect {
	frame := button.natural
	if side == 1 {
		frame.Origin.X = width - frame.Origin.X - frame.Size.W
	}
	return frame
}

func unionTitleBarRects(a, b nsRect) nsRect {
	if a.Size.W <= 0 || a.Size.H <= 0 {
		return b
	}
	if b.Size.W <= 0 || b.Size.H <= 0 {
		return a
	}
	x := min(a.Origin.X, b.Origin.X)
	y := min(a.Origin.Y, b.Origin.Y)
	return nsRect{
		Origin: nsPoint{X: x, Y: y},
		Size: nsSize{
			W: max(a.Origin.X+a.Size.W, b.Origin.X+b.Size.W) - x,
			H: max(a.Origin.Y+a.Size.H, b.Origin.Y+b.Size.H) - y,
		},
	}
}

func (w *window) positionTitleBarButtons(bar *overlayTitleBar, group nsRect, origin nsPoint, width float64) {
	root := send(w.view, "superview")
	bottom := origin.Y + group.Size.H
	for i := range bar.buttons {
		button := &bar.buttons[i]
		if button.parent != 0 {
			w.extendTitleBarView(button.parent, root, bottom)
		}
	}
	for i := range bar.buttons {
		button := &bar.buttons[i]
		if button.parent == 0 {
			continue
		}
		frame := button.inContent(width, bar.side)
		frame.Origin.X += origin.X - group.Origin.X
		frame.Origin.Y += origin.Y - group.Origin.Y
		native := msgConvRect(button.parent, sel("convertRect:fromView:"), frame, w.view)
		button.applied = native
		if msgRect(button.view, sel("frame")) != native {
			send(button.view, "setFrame:", native)
		}
	}
}

// Extend the native buttons' ancestors toward the content so buttons moved
// below the standard height still take clicks. Stop at the shared frame view.
func (w *window) extendTitleBarView(view, root objc.ID, bottom float64) {
	if view == 0 || view == root || view == w.view {
		return
	}
	parent := send(view, "superview")
	if parent == 0 {
		return
	}
	w.extendTitleBarView(parent, root, bottom)
	frame := msgConvRect(w.view, sel("convertRect:fromView:"), msgRect(view, sel("frame")), parent)
	if bottom > frame.Origin.Y+frame.Size.H {
		frame.Size.H = bottom - frame.Origin.Y
		send(view, "setFrame:", msgConvRect(parent, sel("convertRect:fromView:"), frame, w.view))
	}
}

func (w *window) TitleBarArea() platform.TitleBarArea {
	if w.titleBar != nil {
		return w.titleBar.area
	}
	return platform.TitleBarArea{}
}

func (w *window) NativeControlBounds() (left, right platform.Rect) {
	if w.titleBar != nil {
		return w.titleBar.bounds[0], w.titleBar.bounds[1]
	}
	return platform.Rect{}, platform.Rect{}
}

func (w *window) DrawnControls() (left, right []platform.WindowControl, style platform.WindowControlStyle) {
	return nil, nil, 0 // AppKit draws the controls, so the style is unused.
}

func (w *window) Maximized() bool {
	assertMain("Window.Maximized")
	return w.live() && w.panel == nil && w.currentState() == platform.WindowStateMaximized
}

func (w *window) PlaceControls(left, right platform.Rect) {
	assertMain("Window.PlaceControls")
	if w.titleBar != nil && w.titleBar.placesControls {
		w.titleBar.placement = [2]platform.Rect{left, right}
		w.updateTitleBar()
	}
}

func (w *window) saveTitleBarMouseDown(event objc.ID) {
	if bar := w.titleBar; bar != nil {
		send(event, "retain")
		send(bar.mouseDown, "release")
		bar.mouseDown = event
	}
}

func (w *window) BeginMove() {
	assertMain("Window.BeginMove")
	bar := w.titleBar
	if bar == nil || bar.area.Height <= 0 || bar.mouseDown == 0 || w.hidden || w.modalBlocked || w.actsAsNativeSheet() {
		return
	}
	event := bar.mouseDown
	bar.mouseDown = 0
	w.buttons &^= platform.PointerButtonsPrimary
	defer send(event, "release")
	send(w.nsWindow, "performWindowDragWithEvent:", event)
}

func (w *window) TitleBarGesture(gesture platform.TitleBarGesture, _, _ float32) {
	assertMain("Window.TitleBarGesture")
	if gesture != platform.TitleBarDoubleClick || w.TitleBarArea().Height <= 0 {
		return
	}
	withPool(func() {
		defaults := send(class("NSUserDefaults"), "standardUserDefaults")
		domain := send(defaults, "persistentDomainForName:", nsString("NSGlobalDomain"))
		preference := send(domain, "objectForKey:", nsString("AppleActionOnDoubleClick"))
		if !sendBool(preference, "isKindOfClass:", class("NSString")) {
			preference = 0
		}
		switch goString(preference) {
		case "Minimize":
			w.Minimize()
		case "None":
		default:
			w.ToggleMaximize()
		}
	})
}

func (w *window) canChangeWindowState() bool {
	return w.live() && !w.hidden && w.phase == phaseIdle && !w.inFullScreen() &&
		!sendBool(w.nsWindow, "isMiniaturized")
}

func (w *window) Minimize() {
	assertMain("Window.Minimize")
	if w.canChangeWindowState() && !w.modalBlocked && !w.actsAsNativeSheet() {
		withPool(func() { send(w.nsWindow, "miniaturize:", objc.ID(0)) })
	}
}

func (w *window) ToggleMaximize() {
	assertMain("Window.ToggleMaximize")
	if w.canChangeWindowState() && w.canMaximize() && !w.modalBlocked {
		w.SetMaximized(!w.restoreFrame.valid)
	}
}

func observeWindowValue(self objc.ID, cmd objc.SEL, key, object, change objc.ID, context uintptr) {
	if w := delegateWindow(self); w != nil && w.app != nil {
		a := w.app
		a.enterCallback()
		defer a.leaveCallback()
	}
	if context == titleBarLayoutContext {
		if w := delegateWindow(self); w != nil {
			w.scheduleTitleBarUpdate()
		}
		return
	}
	observeWebFocus(self, cmd, key, object, change, context)
}
