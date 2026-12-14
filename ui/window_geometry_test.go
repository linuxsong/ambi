package ui

import (
	"encoding/json"
	"fmt"
	"image"
	"math"
	"slices"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

type geomTestWindow struct {
	fakeWindow
	w, h, scale float32
	normalW     float32
	normalH     float32
	state       platform.WindowState
	placement   string

	acceptRequests  bool
	setSizeCalls    []Size
	maximizeCalls   []bool
	fullScreenCalls []bool
	onActivate      func()
	activateCalls   int
	handler         platform.Handler
}

func (w *geomTestWindow) Activate() {
	w.activateCalls++
	if w.onActivate != nil {
		w.onActivate()
	}
}

func (w *geomTestWindow) Size() (float32, float32, float32) {
	if w.scale <= 0 {
		return w.w, w.h, 1
	}
	return w.w, w.h, w.scale
}

func (w *geomTestWindow) SetSize(width, height float32) {
	w.setSizeCalls = append(w.setSizeCalls, Size{Width: width, Height: height})
	if w.acceptRequests && w.state == platform.WindowStateNormal {
		w.w, w.h = width, height
		w.normalW, w.normalH = width, height
		if w.handler != nil {
			w.handler.Resized(w.w, w.h, w.scale)
		}
	}
}

func (w *geomTestWindow) NormalSize() (float32, float32) { return w.normalW, w.normalH }
func (w *geomTestWindow) State() platform.WindowState    { return w.state }
func (w *geomTestWindow) Placement() string              { return w.placement }

func (w *geomTestWindow) SetMaximized(maximized bool) {
	w.maximizeCalls = append(w.maximizeCalls, maximized)
	if !w.acceptRequests {
		return
	}
	next := platform.WindowStateNormal
	if maximized {
		next = platform.WindowStateMaximized
	}
	if w.state != next {
		w.state = next
		if w.handler != nil {
			w.handler.StateChanged()
		}
	}
}

func (w *geomTestWindow) SetFullScreen(fullScreen bool) {
	w.fullScreenCalls = append(w.fullScreenCalls, fullScreen)
	if !w.acceptRequests {
		return
	}
	next := platform.WindowStateNormal
	if fullScreen {
		next = platform.WindowStateFullScreen
	}
	if w.state != next {
		w.state = next
		if w.handler != nil {
			w.handler.StateChanged()
		}
	}
}

func (w *geomTestWindow) Close() {
	if w.handler != nil {
		w.handler.Closed()
	}
}

type geomTestPlatform struct {
	menuTestPlatform
	next   platform.Window
	posted []func()
	quits  int
}

func (p *geomTestPlatform) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	p.options, p.handler = opts, h
	if gw, ok := p.next.(*geomTestWindow); ok {
		gw.handler = h
		if gw.w <= 0 {
			gw.w = opts.Width
		}
		if gw.h <= 0 {
			gw.h = opts.Height
		}
		if gw.normalW <= 0 {
			gw.normalW = gw.w
		}
		if gw.normalH <= 0 {
			gw.normalH = gw.h
		}
		if gw.scale <= 0 {
			gw.scale = 1
		}
	}
	return p.next, nil
}

func (p *geomTestPlatform) Post(fn func()) { p.posted = append(p.posted, fn) }
func (p *geomTestPlatform) Quit()          { p.quits++ }

func (p *geomTestPlatform) drain() {
	for len(p.posted) > 0 {
		q := p.posted
		p.posted = nil
		for _, fn := range q {
			fn()
		}
	}
}

var winGeomObsCounts [8]int

type windowStateObservedComp struct {
	ComponentBase
	Observed
	slot int
}

func (c *windowStateObservedComp) Build(cx *Cx) Element {
	if !cx.w.rechecking && c.slot >= 0 && c.slot < len(winGeomObsCounts) {
		winGeomObsCounts[c.slot]++
	}
	return Text(cx.WindowState().String()).ID("obs-state")
}

type windowActiveObservedComp struct {
	ComponentBase
	Observed
	slot int
}

func (c *windowActiveObservedComp) Build(cx *Cx) Element {
	if !cx.w.rechecking && c.slot >= 0 && c.slot < len(winGeomObsCounts) {
		winGeomObsCounts[c.slot]++
	}
	return Text(fmt.Sprintf("%v", cx.WindowActive())).ID("obs-active")
}

func TestWindowStateTransitionsAndCooperativeHeadless(t *testing.T) {
	geomChanges := 0
	var lastState WindowState
	root := newView(func(cx *Cx) Element {
		return Text(cx.WindowState().String()).ID("state")
	})
	h := NewHeadless(root, HeadlessOptions{
		Width: 800, Height: 600,
		verifyIncremental: true,
		OnGeometryChange: func(cx *Cx) {
			geomChanges++
			lastState = cx.Window().State()
		},
	})
	defer h.Close()
	noErrors(t, h)

	if geomChanges != 0 {
		t.Fatalf("initial open fired OnGeometryChange %d times", geomChanges)
	}
	var stBefore, stAfterSync WindowState
	h.do(func() {
		stBefore = h.Window().State()
		// Requests return immediately without mutating state synchronously.
		h.Window().SetMaximized(true)
		stAfterSync = h.Window().State()
	})
	if stBefore != WindowStateNormal {
		t.Fatalf("initial state = %v, want normal", stBefore)
	}
	if stAfterSync != WindowStateNormal {
		t.Fatalf("SetMaximized mutated state synchronously: %v", stAfterSync)
	}
	// Next pump applies the queued request.
	var st WindowState
	h.do(func() { st = h.Window().State() })
	if st != WindowStateMaximized {
		t.Fatalf("after pump state = %v, want maximized", st)
	}
	if presentedNode(h, "state").text != "maximized" || geomChanges != 1 || lastState != WindowStateMaximized {
		t.Fatalf("maximized: text=%q changes=%d last=%v", presentedNode(h, "state").text, geomChanges, lastState)
	}

	// Idempotent maximize does not emit another notification.
	h.do(func() { h.Window().SetMaximized(true) })
	if geomChanges != 1 {
		t.Fatalf("idempotent SetMaximized(true) fired OnGeometryChange: %d", geomChanges)
	}

	// Entering and leaving full screen returns to pre-fullscreen state (Maximized).
	h.do(func() { h.Window().SetFullScreen(true) })
	h.do(func() { st = h.Window().State() })
	if st != WindowStateFullScreen {
		t.Fatalf("state = %v, want fullscreen", st)
	}
	if geomChanges != 2 || presentedNode(h, "state").text != "fullscreen" {
		t.Fatalf("fullscreen: text=%q changes=%d", presentedNode(h, "state").text, geomChanges)
	}

	// ToggleMaximize while full screen leaves full screen unchanged.
	h.do(func() { h.Window().ToggleMaximize() })
	h.do(func() { st = h.Window().State() })
	if st != WindowStateFullScreen {
		t.Fatalf("ToggleMaximize left fullscreen: %v", st)
	}
	if geomChanges != 2 {
		t.Fatalf("ignored ToggleMaximize fired OnGeometryChange: %d", geomChanges)
	}

	// Minimize from full screen remembers full screen for Activate and Geometry.
	h.do(func() { h.Window().Minimize() })
	var g WindowGeometry
	h.do(func() {
		st = h.Window().State()
		g = h.Window().Geometry()
		// Requests while minimized are ignored.
		h.Window().SetMaximized(true)
		h.Window().SetFullScreen(false)
		h.Window().ToggleMaximize()
	})
	if st != WindowStateMinimized {
		t.Fatalf("state = %v, want minimized", st)
	}
	if g.State != WindowStateFullScreen {
		t.Fatalf("minimized Geometry().State = %v, want fullscreen", g.State)
	}
	h.do(func() { st = h.Window().State() })
	if st != WindowStateMinimized {
		t.Fatalf("minimized window changed state: %v", st)
	}
	if geomChanges != 3 {
		t.Fatalf("ignored requests while minimized fired OnGeometryChange: %d", geomChanges)
	}

	// Activate restores minimized window back to full screen.
	h.do(func() { h.Window().Activate() })
	h.do(func() { st = h.Window().State() })
	if st != WindowStateFullScreen {
		t.Fatalf("Activate restored state = %v, want fullscreen", st)
	}
	if geomChanges != 4 {
		t.Fatalf("Activate restore geomChanges = %d, want 4", geomChanges)
	}

	// Leaving full screen restores Maximized.
	h.do(func() { h.Window().SetFullScreen(false) })
	h.do(func() { st = h.Window().State() })
	if st != WindowStateMaximized {
		t.Fatalf("exit fullscreen state = %v, want maximized", st)
	}
	if geomChanges != 5 {
		t.Fatalf("exit fullscreen geomChanges = %d, want 5", geomChanges)
	}

	// Hide from Maximized preserves Maximized; requests while hidden are ignored.
	h.do(func() {
		h.Window().Hide()
		h.Window().SetMaximized(false)
		h.Window().SetFullScreen(true)
		h.Window().Minimize()
	})
	h.do(func() {
		st = h.Window().State()
		h.Window().Activate()
	})
	if st != WindowStateMaximized {
		t.Fatalf("hidden window changed state: %v", st)
	}
	if geomChanges != 5 {
		t.Fatalf("hide/activate while maximized changed geometry count: %d", geomChanges)
	}

	// Hide from FullScreen exits full screen to Normal (ADR-066 §4.4).
	h.SetWindowState(WindowStateFullScreen)
	if geomChanges != 6 {
		t.Fatalf("SetWindowState(FullScreen) geomChanges = %d, want 6", geomChanges)
	}
	h.do(func() { h.Window().Hide() })
	h.do(func() {
		st = h.Window().State()
		h.Window().Activate()
	})
	if st != WindowStateNormal {
		t.Fatalf("Hide from fullscreen state = %v, want normal", st)
	}
	if geomChanges != 7 {
		t.Fatalf("Hide from fullscreen geomChanges = %d, want 7", geomChanges)
	}

	// Same-tick opposing requests fold to no net change and zero notifications.
	h.do(func() {
		h.Window().SetMaximized(true)
		h.Window().SetMaximized(false)
	})
	h.do(func() { st = h.Window().State() })
	if st != WindowStateNormal {
		t.Fatalf("folded state = %v, want normal", st)
	}
	if geomChanges != 7 {
		t.Fatalf("folded no-op fired OnGeometryChange: %d", geomChanges)
	}

	// ToggleMaximize toggles Normal <-> Maximized.
	h.do(func() { h.Window().ToggleMaximize() })
	h.do(func() { st = h.Window().State() })
	if st != WindowStateMaximized {
		t.Fatalf("ToggleMaximize state = %v, want maximized", st)
	}
	h.do(func() { h.Window().ToggleMaximize() })
	h.do(func() { st = h.Window().State() })
	if st != WindowStateNormal {
		t.Fatalf("second ToggleMaximize state = %v, want normal", st)
	}

	// FixedSize window ignores maximize requests but allows full screen and minimize.
	var fixedWin *Window
	h.Run(func(a *App) {
		fixedWin = a.OpenWindow(WindowOptions{
			Width: 500, Height: 400, FixedSize: true,
			Geometry: WindowGeometry{State: WindowStateMaximized},
		}, newView(func(*Cx) Element { return Div() }))
	})
	h.do(func() {
		st = fixedWin.State()
		fixedWin.SetMaximized(true)
		fixedWin.ToggleMaximize()
	})
	if st != WindowStateNormal {
		t.Fatalf("FixedSize initial state = %v, want normal", st)
	}
	h.do(func() { st = fixedWin.State() })
	if st != WindowStateNormal {
		t.Fatalf("FixedSize allowed maximize: %v", st)
	}
	noErrors(t, h)
}

func TestWindowStateViewMemoAndObserved(t *testing.T) {
	clear(winGeomObsCounts[:])
	var rootRenders, stateViewRenders, plainViewRenders, memoStateBuilds, memoPlainBuilds int
	var handlerState WindowState

	stateView := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			stateViewRenders++
		}
		return Text("view:" + cx.WindowState().String()).ID("state-view")
	})
	plainView := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			plainViewRenders++
		}
		return Button("read-btn", "Read").OnClick(func(cx *Cx) {
			handlerState = cx.WindowState()
		})
	})
	root := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			rootRenders++
		}
		return Div().ID("root").Column().Child(
			Embed(stateView),
			Embed(plainView),
			Memo("memo-state", func(cx *Cx) Element {
				if !cx.w.rechecking {
					memoStateBuilds++
				}
				return Text("memo:" + cx.WindowState().String()).ID("memo-state")
			}),
			Memo("memo-plain", func(cx *Cx) Element {
				if !cx.w.rechecking {
					memoPlainBuilds++
				}
				return Text("plain").ID("memo-plain")
			}),
			&windowStateObservedComp{slot: 0},
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Detached appContext returns WindowStateNormal without panicking.
	var detachedState WindowState
	h.Run(func(a *App) {
		acx := &Cx{w: a.appContext()}
		detachedState = acx.WindowState()
	})
	if detachedState != WindowStateNormal {
		t.Fatalf("detached WindowState() = %v, want normal", detachedState)
	}

	// Reading WindowState in a click handler must not subscribe plainView.
	if err := h.Click("root/read-btn"); err != nil {
		t.Fatal(err)
	}
	if handlerState != WindowStateNormal {
		t.Fatalf("handlerState = %v, want normal", handlerState)
	}

	// Plain parent rerender skips Memo & Observed without polluting root windowDeps or subscriptions.
	h.Run(func(*App) { h.w.invalidate(root) })
	if memoStateBuilds != 1 || memoPlainBuilds != 1 || winGeomObsCounts[0] != 1 {
		t.Fatalf("plain rerender rebuilt skip slots: memoState=%d memoPlain=%d obs=%d",
			memoStateBuilds, memoPlainBuilds, winGeomObsCounts[0])
	}
	var rootDeps, plainDeps viewWindowDeps
	var rootReader, plainReader *valueReader
	h.do(func() {
		rootDeps = h.w.views[root].windowDeps
		plainDeps = h.w.views[plainView].windowDeps
		rootReader = h.w.values.readers[valueReaderKey{view: root, phase: valueRender}]
		plainReader = h.w.values.readers[valueReaderKey{view: plainView, phase: valueRender}]
	})
	if rootDeps != 0 || plainDeps != 0 {
		t.Fatalf("unexpected windowDeps after skip: root=%#x plain=%#x", rootDeps, plainDeps)
	}
	if rootReader != nil || plainReader != nil {
		t.Fatalf("unexpected value readers on non-subscribing views: root=%v plain=%v", rootReader, plainReader)
	}

	// Changing state rebuilds only state-reading view/Memo/Observed, leaving parent root untouched.
	rootBefore := rootRenders
	plainBefore := plainViewRenders
	if plainBefore != 2 {
		t.Fatalf("plainViewRenders after click = %d, want 2", plainBefore)
	}
	h.SetWindowState(WindowStateMaximized)
	if stateViewRenders != 2 || memoStateBuilds != 2 || winGeomObsCounts[0] != 2 {
		t.Fatalf("state change missed subscribers: view=%d memo=%d obs=%d",
			stateViewRenders, memoStateBuilds, winGeomObsCounts[0])
	}
	if rootRenders != rootBefore || plainViewRenders != plainBefore || memoPlainBuilds != 1 {
		t.Fatalf("state change rebuilt unrelated views/memos: root=%d (want %d) plainView=%d (want %d) memoPlain=%d",
			rootRenders, rootBefore, plainViewRenders, plainBefore, memoPlainBuilds)
	}
	if presentedNode(h, "root/state-view").text != "view:maximized" ||
		presentedNode(h, "root/memo-state").text != "memo:maximized" ||
		presentedNode(h, "root/obs-state").text != "maximized" {
		t.Fatalf("unexpected texts after maximize: view=%q memo=%q obs=%q",
			presentedNode(h, "root/state-view").text,
			presentedNode(h, "root/memo-state").text,
			presentedNode(h, "root/obs-state").text)
	}

	h.SetWindowState(WindowStateFullScreen)
	if stateViewRenders != 3 || memoStateBuilds != 3 || winGeomObsCounts[0] != 3 ||
		rootRenders != rootBefore || plainViewRenders != plainBefore || memoPlainBuilds != 1 {
		t.Fatalf("fullscreen counts: root=%d (want %d) stateView=%d memoState=%d obs=%d plainView=%d (want %d) memoPlain=%d",
			rootRenders, rootBefore, stateViewRenders, memoStateBuilds, winGeomObsCounts[0], plainViewRenders, plainBefore, memoPlainBuilds)
	}
	noErrors(t, h)
}

func TestWindowStateTitleBarSync(t *testing.T) {
	sim := &headlessTitleBar{
		right: []platform.WindowControl{platform.WindowControlMaximize, platform.WindowControlClose},
	}
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			Div().Row().Height(40).Child(Div().Grow(1), WindowControlsRight()),
		)
	})
	h := NewHeadless(root, HeadlessOptions{
		Width: 500, Height: 300,
		TitleBar: TitleBarOverlay, PlaceWindowControls: true,
		TitleBarArea: TitleBarArea{Height: 40}, titleBar: sim,
		Geometry:          WindowGeometry{State: WindowStateMaximized},
		verifyIncremental: true,
	})
	defer h.Close()
	noErrors(t, h)

	if n := h.Find("window-controls-right/maximize"); n == nil || n.Label != "Restore" {
		t.Fatalf("initial maximized caption = %+v, want Restore", n)
	}
	h.do(func() { h.Window().SetMaximized(false) })
	if n := h.Find("window-controls-right/maximize"); n == nil || n.Label != "Maximize" {
		t.Fatalf("restored caption = %+v, want Maximize", n)
	}
	h.SetWindowState(WindowStateMaximized)
	if n := h.Find("window-controls-right/maximize"); n == nil || n.Label != "Restore" {
		t.Fatalf("SetWindowState(Maximized) caption = %+v, want Restore", n)
	}
	noErrors(t, h)
}

func TestWindowStatePlatformFallbackAndRejection(t *testing.T) {
	// 1. Platform without GeometryWindow reports Normal and ignores geometry requests.
	plainPlat := &geomTestPlatform{next: &fakeWindow{}}
	plainApp := newApp(plainPlat, nil)
	plainChanges := 0
	plainWin := plainApp.OpenWindow(WindowOptions{
		Width: 700, Height: 500,
		Geometry:         WindowGeometry{State: WindowStateMaximized, placement: "macos:ignored"},
		OnGeometryChange: func(*Cx) { plainChanges++ },
	}, newView(func(*Cx) Element { return Div() }))
	if plainWin.State() != WindowStateNormal {
		t.Fatalf("fallback platform state = %v, want normal", plainWin.State())
	}
	if g := plainWin.Geometry(); g.placement != "" {
		t.Fatalf("fallback platform Geometry().placement = %q, want empty", g.placement)
	}
	plainWin.SetMaximized(true)
	plainWin.SetFullScreen(true)
	plainWin.SetSize(Size{Width: 900, Height: 600})
	plainPlat.drain()
	if plainWin.State() != WindowStateNormal || plainChanges != 0 {
		t.Fatalf("fallback platform mutated state=%v changes=%d", plainWin.State(), plainChanges)
	}

	// 2. Platform with GeometryWindow that clears placement (e.g. Wayland/foreign tag) discards it cleanly.
	waylandWin := &geomTestWindow{w: 700, h: 500, normalW: 700, normalH: 500, state: platform.WindowStateMaximized}
	plat := &geomTestPlatform{next: waylandWin}
	app := newApp(plat, nil)
	waylandAppWin := app.OpenWindow(WindowOptions{
		Width: 700, Height: 500,
		Geometry: WindowGeometry{State: WindowStateMaximized, placement: "macos:foreign"},
	}, newView(func(*Cx) Element { return Div() }))
	if g := waylandAppWin.Geometry(); g.State != WindowStateMaximized || g.placement != "" {
		t.Fatalf("cleared placement Geometry() = %+v, want Maximized / empty placement", g)
	}

	// 3. Platform implementing GeometryWindow that rejects requests emits no notification.
	rejectWin := &geomTestWindow{w: 800, h: 600, normalW: 800, normalH: 600, placement: "test:10,20"}
	plat.next = rejectWin
	changes := 0
	win := app.OpenWindow(WindowOptions{
		Width: 800, Height: 600,
		OnGeometryChange: func(*Cx) { changes++ },
	}, newView(func(*Cx) Element { return Div() }))
	win.SetMaximized(true)
	win.SetFullScreen(true)
	win.SetSize(Size{Width: 900, Height: 650})
	plat.drain()
	if len(rejectWin.maximizeCalls) != 1 || len(rejectWin.fullScreenCalls) != 1 || len(rejectWin.setSizeCalls) != 1 {
		t.Fatalf("requests not forwarded: max=%v fs=%v size=%v",
			rejectWin.maximizeCalls, rejectWin.fullScreenCalls, rejectWin.setSizeCalls)
	}
	if win.State() != WindowStateNormal || changes != 0 {
		t.Fatalf("rejected requests fired notification: state=%v changes=%d", win.State(), changes)
	}

	// 3. When platform reports state + placement changes, Geometry() reflects them.
	rejectWin.acceptRequests = true
	rejectWin.placement = "test:100,200"
	rejectWin.handler.Moved()
	win.SetMaximized(true)
	plat.drain()
	if win.State() != WindowStateMaximized || changes != 1 {
		t.Fatalf("accepted state+move: state=%v changes=%d, want maximized / 1", win.State(), changes)
	}
	if g := win.Geometry(); g.State != WindowStateMaximized || g.placement != "test:100,200" || g.Size != (Size{800, 600}) {
		t.Fatalf("platform Geometry() = %+v", g)
	}

	// 4. Same-size/scale Resized after GeometryWindow.NormalSize updates syncs Geometry() and fires OnGeometryChange.
	gw := &geomTestWindow{w: 800, h: 600, scale: 1, normalW: 800, normalH: 600}
	plat.next = gw
	gChanges := 0
	gWin := app.OpenWindow(WindowOptions{
		Width: 800, Height: 600,
		OnGeometryChange: func(*Cx) { gChanges++ },
	}, newView(func(*Cx) Element { return Div() }))
	gw.handler.Resized(800, 600, 1)
	plat.drain()
	beforeG := gChanges
	gw.normalW, gw.normalH = 920, 640
	gw.handler.Resized(800, 600, 1)
	plat.drain()
	if gChanges != beforeG+1 {
		t.Fatalf("same-size NormalSize update fired OnGeometryChange %d times, want %d", gChanges, beforeG+1)
	}
	if g := gWin.Geometry(); g.Size != (Size{920, 640}) {
		t.Fatalf("Geometry().Size after same-size Resized = %+v, want 920x640", g.Size)
	}
	// Repeating Resized with identical NormalSize and placement stays idempotent.
	gw.handler.Resized(800, 600, 1)
	plat.drain()
	if gChanges != beforeG+1 {
		t.Fatalf("idempotent same-size Resized fired OnGeometryChange %d times, want %d", gChanges, beforeG+1)
	}
	// Same-size Resized after updated placement syncs Geometry() and fires OnGeometryChange.
	gw.placement = "x11:v1 x=10 y=20 w=920 h=640"
	gw.handler.Resized(800, 600, 1)
	plat.drain()
	if gChanges != beforeG+2 || gWin.Geometry().placement != "x11:v1 x=10 y=20 w=920 h=640" {
		t.Fatalf("same-size Resized placement update: changes=%d geom=%+v", gChanges, gWin.Geometry())
	}

	// 5. Hidden reveal (VisibilityChanged(true)) syncs fresh placement/NormalSize and notifies once when changed.
	visWin := &geomTestWindow{w: 700, h: 500, scale: 1, normalW: 700, normalH: 500}
	plat.next = visWin
	visChanges := 0
	visAppWin := app.OpenWindow(WindowOptions{
		Width: 700, Height: 500, Hidden: true,
		OnGeometryChange: func(*Cx) { visChanges++ },
	}, newView(func(*Cx) Element { return Div() }))
	if got := visAppWin.Geometry(); got.placement != "" {
		t.Fatalf("hidden initial Geometry().placement = %q, want empty", got.placement)
	}
	visWin.placement = "darwin:v1 x=40 y=50 w=700 h=500"
	visWin.normalW, visWin.normalH = 680, 480
	visWin.handler.VisibilityChanged(true)
	plat.drain()
	if visChanges != 1 {
		t.Fatalf("VisibilityChanged(true) with new placement changes = %d, want 1", visChanges)
	}
	if got := visAppWin.Geometry(); got.placement != "darwin:v1 x=40 y=50 w=700 h=500" || got.Size != (Size{680, 480}) {
		t.Fatalf("revealed Geometry() = %+v", got)
	}
	visWin.handler.VisibilityChanged(true)
	plat.drain()
	if visChanges != 1 {
		t.Fatalf("idempotent VisibilityChanged(true) triggered changes=%d, want 1", visChanges)
	}

	// 6. Scale-only Resized (width/height unchanged, scale changed) syncs fresh placement and fires OnGeometryChange.
	scaleWin := &geomTestWindow{w: 700, h: 500, scale: 1, normalW: 700, normalH: 500, placement: "win32:v1 old"}
	plat.next = scaleWin
	scaleChanges := 0
	scaleAppWin := app.OpenWindow(WindowOptions{
		Width: 700, Height: 500,
		OnGeometryChange: func(*Cx) { scaleChanges++ },
	}, newView(func(*Cx) Element { return Div() }))
	scaleWin.handler.Resized(700, 500, 1)
	plat.drain()
	beforeScaleChanges := scaleChanges
	scaleWin.placement = "win32:v1 dpi=192"
	scaleWin.handler.Resized(700, 500, 2)
	plat.drain()
	if scaleChanges != beforeScaleChanges+1 || scaleAppWin.Geometry().placement != "win32:v1 dpi=192" {
		t.Fatalf("scale-only Resized did not sync placement: changes=%d geom=%+v", scaleChanges, scaleAppWin.Geometry())
	}

	// 7. Non-finite initial WindowOptions dimensions sanitize to 640x480 default instead of NaN/Inf.
	nanWin := &geomTestWindow{scale: 1}
	plat.next = nanWin
	nanAppWin := app.OpenWindow(WindowOptions{
		Width: float32(math.NaN()), Height: float32(math.Inf(1)),
	}, newView(func(*Cx) Element { return Div() }))
	if got := nanAppWin.Geometry().Size; got != (Size{Width: 640, Height: 480}) {
		t.Fatalf("NaN/Inf OpenWindow Geometry().Size = %+v, want 640x480", got)
	}

	// 8. Reentrant Hide() or Close() inside parent's plat.Activate() does not unhide hidden children.
	for _, reentrantClose := range []bool{false, true} {
		parentPlatWin := &geomTestWindow{w: 600, h: 400, scale: 1}
		childPlatWin := &geomTestWindow{w: 240, h: 160, scale: 1}
		plat.next = parentPlatWin
		parentWin := app.OpenWindow(WindowOptions{Width: 600, Height: 400}, newView(func(*Cx) Element { return Div() }))
		plat.next = childPlatWin
		childWin := app.OpenWindow(WindowOptions{Width: 240, Height: 160, Parent: parentWin, Kind: WindowKindUtility}, newView(func(*Cx) Element { return Div() }))
		parentWin.Hide()
		if parentWin.Visible() || childWin.Visible() {
			t.Fatalf("parent/child should both be hidden before Activate: parent=%v child=%v", parentWin.Visible(), childWin.Visible())
		}
		childActivateBefore := childPlatWin.activateCalls
		parentPlatWin.onActivate = func() {
			if reentrantClose {
				parentWin.Close()
			} else {
				parentWin.Hide()
			}
		}
		parentWin.Activate()
		if childWin.Visible() || childPlatWin.activateCalls != childActivateBefore {
			t.Fatalf("reentrant close=%v inside Activate restored hidden child: childVisible=%v activates=%d->%d",
				reentrantClose, childWin.Visible(), childActivateBefore, childPlatWin.activateCalls)
		}
	}

	// 9. Reentrant Hide()/Close() inside child restoration stops descendants/siblings and skips outer parent Activate() (P1-2).
	for _, tc := range []struct {
		name         string
		action       string // "hideParent", "closeParent", "hideSelfOnly"
		wantSibling  bool
		wantParentAc int
	}{
		{name: "hideParent", action: "hideParent", wantSibling: false, wantParentAc: 1},
		{name: "closeParent", action: "closeParent", wantSibling: false, wantParentAc: 1},
		{name: "hideSelfOnly", action: "hideSelfOnly", wantSibling: true, wantParentAc: 2},
	} {
		parentPlat := &geomTestWindow{w: 640, h: 480, scale: 1}
		c1Plat := &geomTestWindow{w: 300, h: 200, scale: 1}
		gc1Plat := &geomTestWindow{w: 180, h: 120, scale: 1}
		c2Plat := &geomTestWindow{w: 280, h: 180, scale: 1}
		plat.next = parentPlat
		parent := app.OpenWindow(WindowOptions{Width: 640, Height: 480}, newView(func(*Cx) Element { return Div() }))
		plat.next = c1Plat
		c1 := app.OpenWindow(WindowOptions{Width: 300, Height: 200, Parent: parent, Kind: WindowKindUtility}, newView(func(*Cx) Element { return Div() }))
		plat.next = gc1Plat
		gc1 := app.OpenWindow(WindowOptions{Width: 180, Height: 120, Parent: c1, Kind: WindowKindUtility}, newView(func(*Cx) Element { return Div() }))
		plat.next = c2Plat
		c2 := app.OpenWindow(WindowOptions{Width: 280, Height: 180, Parent: parent, Kind: WindowKindUtility}, newView(func(*Cx) Element { return Div() }))
		parent.Hide()
		parentPlat.activateCalls = 0
		c1Plat.activateCalls = 0
		gc1Plat.activateCalls = 0
		c2Plat.activateCalls = 0
		c1Plat.onActivate = func() {
			switch tc.action {
			case "hideParent":
				parent.Hide()
			case "closeParent":
				parent.Close()
			case "hideSelfOnly":
				c1.Hide()
			}
		}
		parent.Activate()
		if gc1.Visible() || gc1Plat.activateCalls != 0 {
			t.Fatalf("%s: hidden grandchild revived: visible=%v activates=%d", tc.name, gc1.Visible(), gc1Plat.activateCalls)
		}
		if c2.Visible() != tc.wantSibling || (tc.wantSibling && c2Plat.activateCalls != 1) || (!tc.wantSibling && c2Plat.activateCalls != 0) {
			t.Fatalf("%s: sibling c2 visible=%v (want %v) activates=%d", tc.name, c2.Visible(), tc.wantSibling, c2Plat.activateCalls)
		}
		if parentPlat.activateCalls != tc.wantParentAc {
			t.Fatalf("%s: parent Activate calls = %d, want %d", tc.name, parentPlat.activateCalls, tc.wantParentAc)
		}
		parent.Close()
	}

	// If the only hidden child hides itself inside Activate() with no sibling restored, outer parent Activate() is skipped too.
	{
		parentPlat := &geomTestWindow{w: 640, h: 480, scale: 1}
		c1Plat := &geomTestWindow{w: 300, h: 200, scale: 1}
		gc1Plat := &geomTestWindow{w: 180, h: 120, scale: 1}
		plat.next = parentPlat
		parent := app.OpenWindow(WindowOptions{Width: 640, Height: 480}, newView(func(*Cx) Element { return Div() }))
		plat.next = c1Plat
		c1 := app.OpenWindow(WindowOptions{Width: 300, Height: 200, Parent: parent, Kind: WindowKindUtility}, newView(func(*Cx) Element { return Div() }))
		plat.next = gc1Plat
		_ = app.OpenWindow(WindowOptions{Width: 180, Height: 120, Parent: c1, Kind: WindowKindUtility}, newView(func(*Cx) Element { return Div() }))
		parent.Hide()
		parentPlat.activateCalls = 0
		c1Plat.onActivate = func() { c1.Hide() }
		parent.Activate()
		if parentPlat.activateCalls != 1 || gc1Plat.activateCalls != 0 {
			t.Fatalf("single self-hiding child: parentActivates=%d (want 1), gcActivates=%d (want 0)",
				parentPlat.activateCalls, gc1Plat.activateCalls)
		}
		parent.Close()
	}

	// If a restored child survives its own Activate() only for its descendant restoration to hide that child
	// (leaving the whole branch hidden while keeping parent alive), outer parent Activate() is skipped too (P2-1).
	{
		parentPlat := &geomTestWindow{w: 640, h: 480, scale: 1}
		c1Plat := &geomTestWindow{w: 300, h: 200, scale: 1}
		gc1Plat := &geomTestWindow{w: 180, h: 120, scale: 1}
		plat.next = parentPlat
		parent := app.OpenWindow(WindowOptions{Width: 640, Height: 480}, newView(func(*Cx) Element { return Div() }))
		plat.next = c1Plat
		c1 := app.OpenWindow(WindowOptions{Width: 300, Height: 200, Parent: parent, Kind: WindowKindUtility}, newView(func(*Cx) Element { return Div() }))
		plat.next = gc1Plat
		gc1 := app.OpenWindow(WindowOptions{Width: 180, Height: 120, Parent: c1, Kind: WindowKindUtility}, newView(func(*Cx) Element { return Div() }))
		parent.Hide()
		parentPlat.activateCalls = 0
		gc1Plat.onActivate = func() { c1.Hide() }
		parent.Activate()
		if !parent.Visible() || c1.Visible() || gc1.Visible() || parentPlat.activateCalls != 1 {
			t.Fatalf("descendant-hidden branch: parentVis=%v c1Vis=%v gc1Vis=%v parentActivates=%d (want 1)",
				parent.Visible(), c1.Visible(), gc1.Visible(), parentPlat.activateCalls)
		}
		parent.Close()
	}

	// 10. Two-phase placement sync in ui: empty before first show/aborted first Activate,
	// VisibilityChanged(false) syncs distinct updated frozen placement, and OnClosed preserves it (P2-3).
	{
		tp := &geomTestWindow{w: 500, h: 360, normalW: 500, normalH: 360, scale: 1}
		plat.next = tp
		var closedGeom WindowGeometry
		var tw *Window
		tw = app.OpenWindow(WindowOptions{
			Width:    500,
			Height:   360,
			Hidden:   true,
			Geometry: WindowGeometry{Size: Size{Width: 500, Height: 360}, placement: "x11:v1 x=10 y=20 w=500 h=360"},
			OnClosed: func() { closedGeom = tw.Geometry() },
		}, newView(func(*Cx) Element { return Div() }))
		if got := tw.Geometry().placement; got != "" {
			t.Fatalf("Hidden before first show ui Geometry().placement = %q, want empty", got)
		}
		// Aborted first Activate leaves placement empty.
		tp.onActivate = func() { tw.Hide() }
		tw.Activate()
		if got := tw.Geometry().placement; got != "" {
			t.Fatalf("aborted first Activate ui Geometry().placement = %q, want empty", got)
		}
		// Completed show populates placement; Stage-2 Hide updates & freezes a distinct value via VisibilityChanged(false).
		tp.onActivate = func() {
			tp.placement = "x11:v1 x=111 y=222 w=500 h=360"
			tp.handler.VisibilityChanged(true)
		}
		tw.Activate()
		if got := tw.Geometry().placement; got != "x11:v1 x=111 y=222 w=500 h=360" {
			t.Fatalf("after first show placement = %q, want shown placement", got)
		}
		tp.onActivate = nil
		tw.Hide()
		tp.placement = "x11:v1 x=333 y=444 w=500 h=360"
		tp.handler.VisibilityChanged(false)
		if got := tw.Geometry().placement; got != "x11:v1 x=333 y=444 w=500 h=360" {
			t.Fatalf("stage-2 hidden ui Geometry().placement = %q, want updated frozen placement", got)
		}
		tw.Close()
		if closedGeom.placement != "x11:v1 x=333 y=444 w=500 h=360" {
			t.Fatalf("OnClosed placement = %q, want updated frozen placement", closedGeom.placement)
		}
	}
}

func TestWindowGeometryTextAndJSON(t *testing.T) {
	// Zero value round-trip.
	var zero WindowGeometry
	raw, err := zero.MarshalText()
	if err != nil {
		t.Fatalf("MarshalText(zero): %v", err)
	}
	var gotZero WindowGeometry
	if err := gotZero.UnmarshalText(raw); err != nil || gotZero != zero {
		t.Fatalf("zero round-trip: err=%v got=%+v want=%+v", err, gotZero, zero)
	}

	// Non-zero values including opaque placement with spaces and special chars.
	cases := []WindowGeometry{
		{Size: Size{Width: 1024, Height: 768}, State: WindowStateNormal},
		{Size: Size{Width: 1280.5, Height: 720.25}, State: WindowStateMaximized, placement: "macos:disp-1 10,20 1280x720"},
		{Size: Size{Width: 900, Height: 600}, State: WindowStateFullScreen, placement: "win32:\\\\.\\DISPLAY1\t0,0"},
	}
	for _, want := range cases {
		txt, err := want.MarshalText()
		if err != nil {
			t.Fatalf("MarshalText(%+v): %v", want, err)
		}
		var got WindowGeometry
		if err := got.UnmarshalText(txt); err != nil {
			t.Fatalf("UnmarshalText(%q): %v", txt, err)
		}
		if got != want {
			t.Fatalf("round-trip %q: got %+v, want %+v", txt, got, want)
		}
	}

	// JSON marshals as a single string and round-trips inside a settings struct.
	type settings struct {
		Window WindowGeometry `json:"window"`
	}
	in := settings{Window: cases[1]}
	js, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var rawMap map[string]string
	if err := json.Unmarshal(js, &rawMap); err != nil {
		t.Fatalf("JSON window field is not a string (%s): %v", js, err)
	}
	var out settings
	if err := json.Unmarshal(js, &out); err != nil || out != in {
		t.Fatalf("json round-trip: err=%v out=%+v in=%+v", err, out, in)
	}

	// Minimized is normalized to normal on MarshalText and rejected on UnmarshalText.
	minGeom := WindowGeometry{Size: Size{Width: 640, Height: 480}, State: WindowStateMinimized}
	minText, err := minGeom.MarshalText()
	if err != nil {
		t.Fatalf("MarshalText(minimized): %v", err)
	}
	var restoredMin WindowGeometry
	if err := restoredMin.UnmarshalText(minText); err != nil || restoredMin.State != WindowStateNormal {
		t.Fatalf("minimized marshal/unmarshal: err=%v got=%+v", err, restoredMin)
	}

	// Unknown fields are skipped for forward compatibility.
	var withExtra WindowGeometry
	if err := withExtra.UnmarshalText([]byte("v1 w=800 h=600 future=123 state=maximized extra=abc")); err != nil {
		t.Fatalf("unknown fields failed: %v", err)
	}
	if withExtra.Size != (Size{800, 600}) || withExtra.State != WindowStateMaximized {
		t.Fatalf("withExtra = %+v", withExtra)
	}

	// Invalid texts return errors and leave receiver unmodified.
	badInputs := []string{
		"",
		"   ",
		"v2 w=800 h=600 state=normal",
		"v1 brokenfield",
		"v1 =100",
		"v1 w=-10 h=600 state=normal",
		"v1 w=NaN h=600 state=normal",
		"v1 w=Inf h=600 state=normal",
		"v1 w=800 h=abc state=normal",
		"v1 w=800 h=600 state=minimized",
		"v1 w=800 h=600 state=bogus",
		"v1 w=800 h=600 state=normal placement=***bad***",
	}
	sentinel := WindowGeometry{Size: Size{Width: 333, Height: 222}, State: WindowStateMaximized, placement: "keep"}
	for _, bad := range badInputs {
		g := sentinel
		if err := g.UnmarshalText([]byte(bad)); err == nil {
			t.Errorf("UnmarshalText(%q) succeeded: %+v", bad, g)
		} else if g != sentinel {
			t.Errorf("UnmarshalText(%q) mutated receiver on error: got %+v", bad, g)
		}
	}

	// MarshalText rejects negative, non-finite sizes and invalid state values.
	badGeoms := []WindowGeometry{
		{Size: Size{Width: -1, Height: 100}},
		{Size: Size{Width: float32(math.NaN()), Height: 100}},
		{Size: Size{Width: 100, Height: float32(math.Inf(1))}},
		{Size: Size{Width: 100, Height: 100}, State: WindowState(99)},
	}
	for _, bg := range badGeoms {
		if b, err := bg.MarshalText(); err == nil {
			t.Errorf("MarshalText(%+v) succeeded: %q", bg, b)
		}
	}
}

func TestWindowGeometryRestoreMinimizeAndAfterClose(t *testing.T) {
	saved := WindowGeometry{
		Size:      Size{Width: 960, Height: 540},
		State:     WindowStateMaximized,
		placement: "macos:ignored-in-headless",
	}
	var closedSnap WindowGeometry
	var winRef *Window
	h := NewHeadless(newView(func(*Cx) Element { return Div() }), HeadlessOptions{
		Width: 640, Height: 480,
		Geometry: saved,
		OnClosed: func() {
			closedSnap = winRef.Geometry()
		},
	})
	defer h.Close()
	winRef = h.Window()

	var gotSize Size
	var gotState WindowState
	var gotGeom WindowGeometry
	h.do(func() {
		gotSize = h.Window().Size()
		gotState = h.Window().State()
		gotGeom = h.Window().Geometry()
	})
	if gotSize != (Size{960, 540}) {
		t.Fatalf("restored Size() = %+v, want 960x540", gotSize)
	}
	if gotState != WindowStateMaximized {
		t.Fatalf("restored State() = %v, want maximized", gotState)
	}
	if gotGeom.placement != "" {
		t.Fatalf("headless Geometry().placement = %q, want empty", gotGeom.placement)
	}

	// Resizing while maximized updates current Size() without clobbering normal Geometry().Size.
	h.Resize(1920, 1080, 2)
	h.do(func() {
		gotSize = h.Window().Size()
		gotGeom = h.Window().Geometry()
	})
	if gotSize != (Size{1920, 1080}) {
		t.Fatalf("maximized Size() = %+v, want 1920x1080", gotSize)
	}
	if gotGeom.Size != (Size{960, 540}) || gotGeom.State != WindowStateMaximized {
		t.Fatalf("maximized Geometry() = %+v, want 960x540 maximized", gotGeom)
	}

	// Minimizing keeps prior restorable state (Maximized) in Geometry().
	h.SetWindowState(WindowStateMinimized)
	h.do(func() { gotGeom = h.Window().Geometry() })
	if gotGeom.Size != (Size{960, 540}) || gotGeom.State != WindowStateMaximized {
		t.Fatalf("minimized Geometry() = %+v, want 960x540 maximized", gotGeom)
	}

	// Close preserves last Geometry() inside OnClosed and after Close returns.
	h.do(func() { h.Window().Close() })
	wantSnap := WindowGeometry{Size: Size{Width: 960, Height: 540}, State: WindowStateMaximized}
	if closedSnap != wantSnap {
		t.Fatalf("OnClosed Geometry() = %+v, want %+v", closedSnap, wantSnap)
	}
	if after := winRef.Geometry(); after != wantSnap {
		t.Fatalf("post-Close Geometry() = %+v, want %+v", after, wantSnap)
	}

	// Hidden window with initial Geometry.State applies that state on first Activate.
	hidden := NewHeadless(newView(func(*Cx) Element { return Div() }), HeadlessOptions{
		Hidden:   true,
		Geometry: WindowGeometry{Size: Size{Width: 720, Height: 420}, State: WindowStateMaximized},
	})
	defer hidden.Close()
	var hiddenInit, hiddenActivated WindowState
	hidden.do(func() {
		hiddenInit = hidden.Window().State()
		hidden.Window().Activate()
		hiddenActivated = hidden.Window().State()
	})
	if hiddenInit != WindowStateNormal {
		t.Fatalf("hidden initial state = %v, want normal before first Activate", hiddenInit)
	}
	if hiddenActivated != WindowStateMaximized {
		t.Fatalf("first Activate state = %v, want maximized", hiddenActivated)
	}

	// Passing WindowStateMinimized in WindowOptions.Geometry opens Normal (never restores minimized).
	noMin := NewHeadless(newView(func(*Cx) Element { return Div() }), HeadlessOptions{
		Geometry: WindowGeometry{Size: Size{Width: 700, Height: 500}, State: WindowStateMinimized},
	})
	defer noMin.Close()
	var noMinState WindowState
	noMin.do(func() { noMinState = noMin.Window().State() })
	if noMinState != WindowStateNormal {
		t.Fatalf("Minimized initial option opened as %v, want normal", noMinState)
	}
}

func TestWindowGeometryCloseDuringFrame(t *testing.T) {
	var events []string
	h := NewHeadless(emptyView(), HeadlessOptions{OnGeometryChange: func(cx *Cx) {
		events = append(events, "close")
		cx.Window().Close()
	}})
	defer h.Close()
	h.Run(func(a *App) {
		h.Window().SetSize(Size{Width: 321, Height: 234})
		a.OpenWindow(WindowOptions{}, newView(func(cx *Cx) Element {
			if !cx.w.rechecking {
				events = append(events, "present")
			}
			return Div()
		}))
		// The shifted window must get its first frame in the same pass,
		// before the next batch of posted callbacks.
		a.Post(func() { events = append(events, "post") })
	})
	if !slices.Equal(events, []string{"close", "present", "post"}) || len(h.Windows()) != 1 {
		t.Fatalf("events = %v, windows = %d", events, len(h.Windows()))
	}
	noErrors(t, h)
}

func TestWindowGeometryOnChangeCoalescing(t *testing.T) {
	renders := 0
	geomCalls := 0
	var lastSize Size
	var lastState WindowState
	root := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			renders++
		}
		return Text("static").ID("static")
	})
	h := NewHeadless(root, HeadlessOptions{
		Width: 640, Height: 480,
		OnGeometryChange: func(cx *Cx) {
			geomCalls++
			lastSize = cx.Window().Size()
			lastState = cx.Window().State()
		},
	})
	defer h.Close()

	// Multiple resize + state + move reports in one turn coalesce into a single callback.
	h.do(func() {
		ph := (*platformHandler)(h.w)
		ph.Resized(700, 500, 1)
		ph.Resized(820, 560, 1)
		ph.Moved()
		h.w.applyWindowState(WindowStateMaximized)
		ph.Moved()
	})
	if geomCalls != 1 || lastSize != (Size{820, 560}) || lastState != WindowStateMaximized {
		t.Fatalf("coalesced: calls=%d size=%+v state=%v", geomCalls, lastSize, lastState)
	}

	// Scale-only change does not fire OnGeometryChange.
	h.Resize(820, 560, 2)
	if geomCalls != 1 {
		t.Fatalf("scale-only change fired OnGeometryChange: %d", geomCalls)
	}

	// Move-only reports fire OnGeometryChange without re-rendering any view.
	rendersBefore := renders
	h.do(func() {
		ph := (*platformHandler)(h.w)
		ph.Moved()
		ph.Moved()
	})
	if geomCalls != 2 {
		t.Fatalf("move-only calls = %d, want 2", geomCalls)
	}
	if renders != rendersBefore {
		t.Fatalf("move-only re-rendered static view: before=%d after=%d", rendersBefore, renders)
	}
}

func TestWindowGeometryStructSizes(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 || frameMetricsEnabled {
		t.Skip("size guard targets normal 64-bit builds")
	}
	if got := unsafe.Sizeof(skipEnvSnapshot{}); got != 56 {
		t.Fatalf("skipEnvSnapshot size = %d, want 56", got)
	}
	if got := unsafe.Sizeof(viewEntry{}); got > 128 {
		t.Fatalf("viewEntry size = %d, unexpectedly exceeded 128 B", got)
	}
	if got := unsafe.Sizeof(measureSignature{}); got > 120 {
		t.Fatalf("measureSignature size = %d, want <= 120 B", got)
	}
	if got := unsafe.Sizeof(nodeSlot{}); got > 200 {
		t.Fatalf("nodeSlot size = %d, want <= 200 B", got)
	}
	if skipDepTheme >= 1<<6 {
		t.Fatalf("skipDepFlags exceeded 6 bits: skipDepTheme=%#x", skipDepTheme)
	}
	if viewDepMenuBar >= 1<<4 {
		t.Fatalf("viewWindowDeps exceeded 4 bits: viewDepMenuBar=%#x", viewDepMenuBar)
	}
}

func TestWindowSetSizeLimitsAndStates(t *testing.T) {
	changes := 0
	h := NewHeadless(newView(func(*Cx) Element { return Div() }), HeadlessOptions{
		Width: 800, Height: 600,
		MinWidth: 400, MinHeight: 300,
		MaxWidth: 1000, MaxHeight: 700,
		OnGeometryChange: func(*Cx) { changes++ },
	})
	defer h.Close()

	// Normal SetSize clamps to [Min, Max].
	h.do(func() { h.Window().SetSize(Size{Width: 200, Height: 900}) })
	var gotSize Size
	var gotGeom WindowGeometry
	h.do(func() {
		gotSize = h.Window().Size()
		gotGeom = h.Window().Geometry()
	})
	if gotSize != (Size{400, 700}) {
		t.Fatalf("clamped SetSize = %+v, want 400x700", gotSize)
	}
	if gotGeom.Size != (Size{400, 700}) {
		t.Fatalf("normal Geometry().Size = %+v, want 400x700", gotGeom.Size)
	}
	if changes != 1 {
		t.Fatalf("SetSize changes = %d, want 1", changes)
	}

	// Same clamped size produces no extra notification.
	h.do(func() { h.Window().SetSize(Size{Width: 100, Height: 1200}) })
	if changes != 1 {
		t.Fatalf("same-clamped SetSize fired OnGeometryChange: %d", changes)
	}

	// Non-positive and non-finite sizes are ignored.
	h.do(func() {
		h.Window().SetSize(Size{Width: 0, Height: 500})
		h.Window().SetSize(Size{Width: -50, Height: 500})
		h.Window().SetSize(Size{Width: float32(math.NaN()), Height: 500})
	})
	h.do(func() { gotSize = h.Window().Size() })
	if gotSize != (Size{400, 700}) {
		t.Fatalf("invalid SetSize mutated size: %+v", gotSize)
	}

	// Maximized, FullScreen and Minimized ignore SetSize and keep normal size.
	for _, st := range []WindowState{WindowStateMaximized, WindowStateFullScreen, WindowStateMinimized} {
		h.SetWindowState(st)
		var gotState WindowState
		h.do(func() {
			h.Window().SetSize(Size{Width: 600, Height: 500})
			gotState = h.Window().State()
			gotGeom = h.Window().Geometry()
		})
		if gotState != st {
			t.Fatalf("SetSize in %v changed state to %v", st, gotState)
		}
		if gotGeom.Size != (Size{400, 700}) {
			t.Fatalf("SetSize in %v mutated normal size: %+v", st, gotGeom.Size)
		}
	}

	// Hidden Normal window still accepts SetSize.
	h.SetWindowState(WindowStateNormal)
	h.do(func() {
		h.Window().Hide()
		h.Window().SetSize(Size{Width: 640, Height: 480})
		gotSize = h.Window().Size()
	})
	if gotSize != (Size{640, 480}) {
		t.Fatalf("hidden SetSize = %+v, want 640x480", gotSize)
	}

	// FixedSize still allows programmatic SetSize clamped to [Min, Max].
	var fixed *Window
	var fixedSize Size
	h.Run(func(a *App) {
		fixed = a.OpenWindow(WindowOptions{
			Width: 500, Height: 400, MinWidth: 300, MaxWidth: 700, FixedSize: true,
		}, newView(func(*Cx) Element { return Div() }))
		fixed.SetSize(Size{Width: 900, Height: 450})
		fixedSize = fixed.Size()
	})
	if fixedSize != (Size{700, 450}) {
		t.Fatalf("FixedSize SetSize = %+v, want 700x450", fixedSize)
	}

	// Closed window ignores SetSize.
	h.do(func() {
		h.Window().Close()
		h.Window().SetSize(Size{Width: 500, Height: 500})
		gotGeom = h.Window().Geometry()
	})
	if gotGeom.Size != (Size{640, 480}) {
		t.Fatalf("closed SetSize mutated size: %+v", gotGeom.Size)
	}
}

func TestWindowMaxSizeClampingAndPlatformOptions(t *testing.T) {
	// Single-axis MaxWidth, Max < Min raised to Min, negative limits ignored.
	h := NewHeadless(newView(func(*Cx) Element { return Div() }), HeadlessOptions{
		Width: 1600, Height: 1200,
		MinWidth: 500, MinHeight: 600,
		MaxWidth: 900, MaxHeight: 400, // MaxHeight < MinHeight -> effective 600
	})
	defer h.Close()
	var gotSize Size
	h.do(func() { gotSize = h.Window().Size() })
	if gotSize != (Size{900, 600}) {
		t.Fatalf("initial clamped size = %+v, want 900x600", gotSize)
	}

	// Single-axis MaxHeight only, Geometry.Size overrides Width/Height and is clamped.
	single := NewHeadless(newView(func(*Cx) Element { return Div() }), HeadlessOptions{
		Width: 800, Height: 600,
		MaxHeight: 500,
		MinWidth:  -20, MaxWidth: -10, // negatives treated as unset
		Geometry: WindowGeometry{Size: Size{Width: 1400, Height: 900}},
	})
	defer single.Close()
	single.do(func() { gotSize = single.Window().Size() })
	if gotSize != (Size{1400, 500}) {
		t.Fatalf("single-axis clamped geometry = %+v, want 1400x500", gotSize)
	}

	// Platform receives normalized limits, clamped initial size, state and placement.
	gw := &geomTestWindow{}
	plat := &geomTestPlatform{next: gw}
	app := newApp(plat, nil)
	app.OpenWindow(WindowOptions{
		Width: 1200, Height: 900,
		MinWidth: 500, MinHeight: 400,
		MaxWidth: 300, MaxHeight: 700, // MaxWidth raised to 500
		Geometry: WindowGeometry{
			Size:      Size{Width: 1000, Height: 850},
			State:     WindowStateMaximized,
			placement: "x11:10,20",
		},
	}, newView(func(*Cx) Element { return Div() }))
	if plat.options.MinWidth != 500 || plat.options.MinHeight != 400 ||
		plat.options.MaxWidth != 500 || plat.options.MaxHeight != 700 {
		t.Fatalf("normalized platform limits = min(%v,%v) max(%v,%v)",
			plat.options.MinWidth, plat.options.MinHeight, plat.options.MaxWidth, plat.options.MaxHeight)
	}
	if plat.options.Width != 500 || plat.options.Height != 700 {
		t.Fatalf("clamped platform size = %vx%v, want 500x700", plat.options.Width, plat.options.Height)
	}
	if plat.options.State != platform.WindowStateMaximized || plat.options.Placement != "x11:10,20" {
		t.Fatalf("platform state/placement = %v / %q", plat.options.State, plat.options.Placement)
	}
}

func TestWindowActiveMultiWindowAndTrayPanelIsolation(t *testing.T) {
	var events []string
	var w1Active, w2Active, panelActive bool

	v1 := newView(func(cx *Cx) Element {
		w1Active = cx.WindowActive()
		return Text(fmt.Sprintf("w1:%v", w1Active)).ID("w1")
	})
	v2 := newView(func(cx *Cx) Element {
		w2Active = cx.WindowActive()
		return Text(fmt.Sprintf("w2:%v", w2Active)).ID("w2")
	})
	panelView := newView(func(cx *Cx) Element {
		panelActive = cx.WindowActive()
		return Text(fmt.Sprintf("panel:%v", panelActive)).ID("panel")
	})

	h := NewHeadless(v1, HeadlessOptions{
		Title:             "One",
		verifyIncremental: true,
		OnActiveChange: func(cx *Cx) {
			events = append(events, fmt.Sprintf("w1:%v", cx.Window().Active()))
		},
	})
	defer h.Close()

	var w2 *Window
	var tray *Tray
	var initActive *Window
	var trayErr error
	h.Run(func(a *App) {
		initActive = a.ActiveWindow()
		w2 = a.OpenWindow(WindowOptions{
			Title: "Two",
			OnActiveChange: func(cx *Cx) {
				events = append(events, fmt.Sprintf("w2:%v", cx.Window().Active()))
			},
		}, v2)
		tray, trayErr = a.NewTray(TrayOptions{
			Icon:    image.NewRGBA(image.Rect(0, 0, 16, 16)),
			Tooltip: "Status",
			Panel:   &TrayPanelOptions{Width: 240, Height: 160, Root: panelView},
		})
	})
	if initActive != nil {
		t.Fatalf("initial ActiveWindow() = %v, want nil", initActive)
	}
	if trayErr != nil {
		t.Fatalf("NewTray: %v", trayErr)
	}
	ws := h.Windows()
	if len(ws) != 2 {
		t.Fatalf("window count = %d, want 2", len(ws))
	}
	h2 := ws[1]

	// Activate w1, then duplicate activate is deduplicated.
	h.SetWindowActive(true)
	h.SetWindowActive(true)
	var activeWin *Window
	var a1, a2 bool
	h.Run(func(a *App) {
		activeWin = a.ActiveWindow()
		a1 = h.Window().Active()
		a2 = w2.Active()
	})
	if activeWin != h.Window() || !a1 || a2 {
		t.Fatalf("after w1 active: active=%v w1=%v w2=%v", activeWin, a1, a2)
	}
	if !w1Active || w2Active {
		t.Fatalf("view active flags: w1=%v w2=%v", w1Active, w2Active)
	}

	// Switch to w2: w1 blurs strictly before w2 focuses.
	h2.SetWindowActive(true)
	h.Run(func(a *App) {
		activeWin = a.ActiveWindow()
		a1 = h.Window().Active()
		a2 = w2.Active()
	})
	if activeWin != w2 || a1 || !a2 {
		t.Fatalf("after w2 active: active=%v w1=%v w2=%v", activeWin, a1, a2)
	}
	wantOrder := []string{"w1:true", "w1:false", "w2:true"}
	if !slices.Equal(events, wantOrder) {
		t.Fatalf("active event order = %v, want %v", events, wantOrder)
	}

	// Opening tray popup panel blurs w2, makes App.ActiveWindow() nil, while panel sees Cx.WindowActive() == true.
	h.Run(func(a *App) { tray.OpenPanel() })
	h.Settle()
	h.Run(func(a *App) {
		activeWin = a.ActiveWindow()
		a1 = h.Window().Active()
		a2 = w2.Active()
	})
	if activeWin != nil {
		t.Fatalf("ActiveWindow() while tray panel focused = %v, want nil", activeWin)
	}
	if a1 || a2 {
		t.Fatalf("ordinary windows still active while tray panel open: w1=%v w2=%v", a1, a2)
	}
	if !panelActive {
		t.Fatal("tray panel view did not observe Cx.WindowActive() == true")
	}

	// Closing tray panel leaves App.ActiveWindow() nil and updates panel view.
	h.Run(func(a *App) { tray.ClosePanel() })
	h.Settle()
	if panelActive {
		t.Fatal("tray panel view still observed Cx.WindowActive() == true after close")
	}

	// Activating w1 then deactivating simulates app going to background.
	h.SetWindowActive(true)
	h.SetWindowActive(false)
	h.SetWindowActive(false) // deduplicated
	h.Run(func(a *App) {
		activeWin = a.ActiveWindow()
		a1 = h.Window().Active()
	})
	if activeWin != nil || a1 {
		t.Fatalf("background app: active=%v w1=%v", activeWin, a1)
	}

	// Hide and Close clear Active() and App.ActiveWindow().
	h2.SetWindowActive(true)
	h.Run(func(a *App) { w2.Hide() })
	h.Run(func(a *App) {
		a2 = w2.Active()
		activeWin = a.ActiveWindow()
	})
	if a2 || activeWin != nil {
		t.Fatalf("hidden w2: active=%v app=%v", a2, activeWin)
	}
	h.Run(func(a *App) {
		w2.Activate()
		a2 = w2.Active()
		activeWin = a.ActiveWindow()
	})
	if !a2 || activeWin != w2 {
		t.Fatalf("re-activated w2: active=%v app=%v", a2, activeWin)
	}
	h.Run(func(a *App) {
		w2.Close()
		a2 = w2.Active()
		activeWin = a.ActiveWindow()
	})
	if a2 || activeWin != nil {
		t.Fatalf("closed w2: active=%v app=%v", a2, activeWin)
	}
	noErrors(t, h)
}

func TestHeadlessActivationBlur(t *testing.T) {
	var text string
	h := NewHeadless(newView(func(*Cx) Element {
		return Div().Child(Editor("q", text).Width(300).Complete(wordCompleter("AND")).
			OnChange(func(_ *Cx, s string) { text = s }))
	}), HeadlessOptions{TitleBar: TitleBarOverlay, TitleBarArea: TitleBarArea{Height: 32}})
	defer h.Close()
	h.Run(func(a *App) { a.OpenWindow(WindowOptions{}, emptyView()) })
	next := h.Windows()[1]
	h.SetWindowActive(true)
	h.Focus("q")
	h.Type("a")
	if rowsOf(h, "q") == nil {
		t.Fatal("completion did not open")
	}
	h.do(func() { h.w.titleBar.moveArmed = true })
	next.SetWindowActive(true)
	var armed bool
	h.do(func() { armed = h.w.titleBar.moveArmed })
	if armed || rowsOf(h, "q") != nil || h.Active() || !next.Active() {
		t.Fatalf("after blur: armed %t, rows %v, active %t/%t", armed, rowsOf(h, "q"), h.Active(), next.Active())
	}
	noErrors(t, h)
}

func TestHeadlessActivationReentry(t *testing.T) {
	for _, action := range []string{"close source", "close target", "hide target", "activate third"} {
		t.Run(action, func(t *testing.T) {
			var target, third *Window
			h := NewHeadless(emptyView(), HeadlessOptions{OnActiveChange: func(cx *Cx) {
				if cx.Window().Active() {
					return
				}
				switch action {
				case "close source":
					cx.Window().Close()
				case "close target":
					target.Close()
				case "hide target":
					target.Hide()
				case "activate third":
					third.Activate()
				}
			}})
			defer h.Close()
			h.Run(func(a *App) {
				target = a.OpenWindow(WindowOptions{}, emptyView())
				third = a.OpenWindow(WindowOptions{}, emptyView())
			})
			ws := h.Windows()
			h.SetWindowActive(true)
			ws[1].SetWindowActive(true)
			if h.Active() || ws[1].Active() != (action == "close source") || ws[2].Active() != (action == "activate third") {
				t.Fatalf("active windows: %t %t %t", h.Active(), ws[1].Active(), ws[2].Active())
			}
			noErrors(t, h)
		})
	}
}

func TestWindowActiveViewMemoAndObserved(t *testing.T) {
	clear(winGeomObsCounts[:])
	var rootRenders, activeViewRenders, plainViewRenders, memoActiveBuilds, memoPlainBuilds int
	var handlerActive bool

	activeView := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			activeViewRenders++
		}
		return Text(fmt.Sprintf("view:%v", cx.WindowActive())).ID("active-view")
	})
	plainView := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			plainViewRenders++
		}
		return Button("read-active", "Read").OnClick(func(cx *Cx) {
			handlerActive = cx.WindowActive()
		})
	})
	root := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			rootRenders++
		}
		return Div().ID("root").Column().Child(
			Embed(activeView),
			Embed(plainView),
			Memo("memo-active", func(cx *Cx) Element {
				if !cx.w.rechecking {
					memoActiveBuilds++
				}
				return Text(fmt.Sprintf("memo:%v", cx.WindowActive())).ID("memo-active")
			}),
			Memo("memo-plain", func(cx *Cx) Element {
				if !cx.w.rechecking {
					memoPlainBuilds++
				}
				return Text("plain").ID("memo-plain")
			}),
			&windowActiveObservedComp{slot: 1},
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Detached appContext returns false.
	var detachedActive bool
	h.Run(func(a *App) {
		acx := &Cx{w: a.appContext()}
		detachedActive = acx.WindowActive()
	})
	if detachedActive {
		t.Fatal("detached WindowActive() = true, want false")
	}

	// Handler read does not subscribe plainView.
	if err := h.Click("root/read-active"); err != nil {
		t.Fatal(err)
	}
	if handlerActive {
		t.Fatal("initial handlerActive = true, want false")
	}

	// Plain parent rerender skips Memo/Observed without polluting root windowDeps or subscriptions.
	h.Run(func(*App) { h.w.invalidate(root) })
	if memoActiveBuilds != 1 || memoPlainBuilds != 1 || winGeomObsCounts[1] != 1 {
		t.Fatalf("plain rerender rebuilt skip slots: memoActive=%d memoPlain=%d obs=%d",
			memoActiveBuilds, memoPlainBuilds, winGeomObsCounts[1])
	}
	var rootDeps, plainDeps viewWindowDeps
	var rootReader, plainReader *valueReader
	h.do(func() {
		rootDeps = h.w.views[root].windowDeps
		plainDeps = h.w.views[plainView].windowDeps
		rootReader = h.w.values.readers[valueReaderKey{view: root, phase: valueRender}]
		plainReader = h.w.values.readers[valueReaderKey{view: plainView, phase: valueRender}]
	})
	if rootDeps != 0 || plainDeps != 0 {
		t.Fatalf("unexpected windowDeps after skip: root=%#x plain=%#x", rootDeps, plainDeps)
	}
	if rootReader != nil || plainReader != nil {
		t.Fatalf("unexpected value readers on non-subscribing views: root=%v plain=%v", rootReader, plainReader)
	}

	// Gaining active status rebuilds only active subscribers, leaving parent root untouched.
	rootBefore := rootRenders
	plainBefore := plainViewRenders
	if plainBefore != 2 {
		t.Fatalf("plainViewRenders after click = %d, want 2", plainBefore)
	}
	h.SetWindowActive(true)
	if activeViewRenders != 2 || memoActiveBuilds != 2 || winGeomObsCounts[1] != 2 {
		t.Fatalf("activate missed subscribers: view=%d memo=%d obs=%d",
			activeViewRenders, memoActiveBuilds, winGeomObsCounts[1])
	}
	if rootRenders != rootBefore || plainViewRenders != plainBefore || memoPlainBuilds != 1 {
		t.Fatalf("activate rebuilt unrelated views/memos: root=%d (want %d) plainView=%d (want %d) memoPlain=%d",
			rootRenders, rootBefore, plainViewRenders, plainBefore, memoPlainBuilds)
	}
	if presentedNode(h, "root/active-view").text != "view:true" ||
		presentedNode(h, "root/memo-active").text != "memo:true" ||
		presentedNode(h, "root/obs-active").text != "true" {
		t.Fatalf("unexpected texts after activate: view=%q memo=%q obs=%q",
			presentedNode(h, "root/active-view").text,
			presentedNode(h, "root/memo-active").text,
			presentedNode(h, "root/obs-active").text)
	}

	// Losing active status rebuilds only active subscribers again.
	h.SetWindowActive(false)
	if activeViewRenders != 3 || memoActiveBuilds != 3 || winGeomObsCounts[1] != 3 ||
		rootRenders != rootBefore || plainViewRenders != plainBefore || memoPlainBuilds != 1 {
		t.Fatalf("deactivate counts: root=%d (want %d) activeView=%d memoActive=%d obs=%d plainView=%d (want %d) memoPlain=%d",
			rootRenders, rootBefore, activeViewRenders, memoActiveBuilds, winGeomObsCounts[1], plainViewRenders, plainBefore, memoPlainBuilds)
	}
	noErrors(t, h)
}

func TestWindowStateAndActiveSources(t *testing.T) {
	// Nil and detached windows provide safe zero-value sources without panicking.
	var nilWin *Window
	var rootRenders int
	var badgeColor *Derived[Color]
	var stateSummary *Derived[string]

	root := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			rootRenders++
		}
		if badgeColor == nil {
			activeSrc := cx.Window().WindowActiveSource()
			stateSrc := cx.Window().WindowStateSource()
			badgeColor = Derive(func(at ReadContext) Color {
				if activeSrc.Get(at) {
					return RGB(0x112233)
				}
				return RGB(0x445566)
			})
			stateSummary = Derive(func(at ReadContext) string {
				return fmt.Sprintf("%s:%v", stateSrc.Get(at), activeSrc.Get(at))
			})
		}
		return Div().ID("root").Column().Child(
			TextFrom(stateSummary).ID("derived-text"),
			Div().ID("badge").Width(40).Height(20).BackgroundFrom(badgeColor),
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Verify nil/detached safety inside a real frame clock.
	h.do(func() {
		acx := &Cx{w: h.app.appContext()}
		if st := nilWin.WindowStateSource().Get(acx); st != WindowStateNormal {
			t.Fatalf("nil WindowStateSource = %v, want normal", st)
		}
		if act := nilWin.WindowActiveSource().Get(acx); act {
			t.Fatalf("nil WindowActiveSource = true, want false")
		}
		var zeroWin Window
		detachedWin := &Window{rt: h.app.appContext()}
		if st := detachedWin.WindowStateSource().Get(acx); st != WindowStateNormal {
			t.Fatalf("detached WindowStateSource = %v, want normal", st)
		}
		if zeroWin.WindowActiveSource().Get(acx) {
			t.Fatalf("zero WindowActiveSource = true, want false")
		}
	})

	// Verify pure paint-binding repaint on a dedicated window (0 builds, 0 layouts).
	var paintOnlyRenders, paintLayouts0 int
	var paintColor *Derived[Color]
	paintRoot := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			paintOnlyRenders++
		}
		if paintColor == nil {
			actSrc := cx.Window().WindowActiveSource()
			paintColor = Derive(func(at ReadContext) Color {
				if actSrc.Get(at) {
					return RGB(0x112233)
				}
				return RGB(0x445566)
			})
		}
		return Div().ID("paint-root").Width(40).Height(20).BackgroundFrom(paintColor)
	})
	hp := NewHeadless(paintRoot, HeadlessOptions{Width: 100, Height: 60, verifyIncremental: true})
	defer hp.Close()
	noErrors(t, hp)
	var quadFill any
	hp.do(func() {
		paintLayouts0 = hp.w.layouts
		quadFill = hp.w.presented.scene.Quads[0].Fill
	})
	if quadFill != toSceneColor(RGB(0x445566), 1) {
		t.Fatalf("initial paint-only quad fill = %v, want %v", quadFill, toSceneColor(RGB(0x445566), 1))
	}
	paintRenders0 := paintOnlyRenders
	hp.SetWindowActive(true)
	var repainted bool
	var layoutsNow int
	hp.do(func() {
		repainted = hp.w.presented.repainted
		layoutsNow = hp.w.layouts
		quadFill = hp.w.presented.scene.Quads[0].Fill
	})
	if !repainted || layoutsNow != paintLayouts0 || paintOnlyRenders != paintRenders0 {
		t.Fatalf("expected 0-build repaint on WindowActiveSource change: repainted=%v layouts=%d/%d renders=%d/%d",
			repainted, layoutsNow, paintLayouts0, paintOnlyRenders, paintRenders0)
	}
	if quadFill != toSceneColor(RGB(0x112233), 1) {
		t.Fatalf("active paint-only quad fill = %v, want %v", quadFill, toSceneColor(RGB(0x112233), 1))
	}
	noErrors(t, hp)

	if got := presentedNode(h, "root/derived-text").text; got != "normal:false" {
		t.Fatalf("initial derived-text = %q, want normal:false", got)
	}
	var mainQuad any
	h.do(func() { mainQuad = h.w.presented.scene.Quads[0].Fill })
	if mainQuad != toSceneColor(RGB(0x445566), 1) {
		t.Fatalf("initial badge fill = %v, want %v", mainQuad, toSceneColor(RGB(0x445566), 1))
	}
	rendersBefore := rootRenders

	// Activating updates TextFrom and BgFrom without re-rendering root.
	h.SetWindowActive(true)
	if rootRenders != rendersBefore {
		t.Fatalf("root re-rendered on WindowActiveSource change: before=%d after=%d", rendersBefore, rootRenders)
	}
	if got := presentedNode(h, "root/derived-text").text; got != "normal:true" {
		t.Fatalf("active derived-text = %q, want normal:true", got)
	}
	h.do(func() { mainQuad = h.w.presented.scene.Quads[0].Fill })
	if mainQuad != toSceneColor(RGB(0x112233), 1) {
		t.Fatalf("active badge fill = %v, want %v", mainQuad, toSceneColor(RGB(0x112233), 1))
	}

	// Changing window state updates Derived text without re-rendering root.
	h.SetWindowState(WindowStateMaximized)
	if rootRenders != rendersBefore {
		t.Fatalf("root re-rendered on WindowStateSource change: before=%d after=%d", rendersBefore, rootRenders)
	}
	if got := presentedNode(h, "root/derived-text").text; got != "maximized:true" {
		t.Fatalf("maximized derived-text = %q, want maximized:true", got)
	}

	// Cross-window observer sees w2 become inactive when w2 closes.
	var w2 *Window
	var crossText *Derived[string]
	var observerRenders int
	h.Run(func(a *App) {
		w2 = a.OpenWindow(WindowOptions{Title: "Target", Width: 300, Height: 200}, newView(func(*Cx) Element { return Div() }))
		crossText = Derive(func(at ReadContext) string {
			return fmt.Sprintf("%s:%v", w2.WindowStateSource().Get(at), w2.WindowActiveSource().Get(at))
		})
		a.OpenWindow(WindowOptions{Title: "Observer", Width: 300, Height: 200}, newView(func(cx *Cx) Element {
			if !cx.w.rechecking {
				observerRenders++
			}
			return TextFrom(crossText).ID("cross")
		}))
	})
	ws := h.Windows()
	if len(ws) != 3 {
		t.Fatalf("window count = %d, want 3", len(ws))
	}
	h2, hObs := ws[1], ws[2]
	h2.SetWindowActive(true)
	h2.SetWindowState(WindowStateMaximized)
	if got := presentedNode(hObs, "cross").text; got != "maximized:true" {
		t.Fatalf("observer text while w2 active = %q, want maximized:true", got)
	}
	obsBeforeClose := observerRenders
	h.Run(func(*App) { w2.Close() })
	hObs.Settle()
	if got := presentedNode(hObs, "cross").text; got != "maximized:false" {
		t.Fatalf("observer text after w2 close = %q, want maximized:false", got)
	}
	if observerRenders != obsBeforeClose {
		t.Fatalf("observer root re-rendered on TextFrom update: before=%d after=%d", obsBeforeClose, observerRenders)
	}
	noErrors(t, h)
}
