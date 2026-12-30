//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
	"golang.org/x/sys/unix"
)

type modalMockCall struct {
	iface string
	proxy uintptr
	op    uint32
	flags uint32
	args  []uintptr
}

type modalMockClient struct {
	nextID atomic.Uintptr

	mu          sync.Mutex
	proxyIface  map[uintptr]string
	listenerIDs map[uintptr]uintptr
	destroyed   map[uintptr]bool
	flushed     int
	calls       []modalMockCall
}

func newModalMockClient() *modalMockClient {
	m := &modalMockClient{
		proxyIface: map[uintptr]string{
			1: "wl_display",
			2: "wl_compositor",
			3: "xdg_wm_base",
			4: "zxdg_exporter_v2",
			5: "xdg_activation_v1",
			6: "wl_seat",
		},
		listenerIDs: make(map[uintptr]uintptr),
		destroyed:   make(map[uintptr]bool),
	}
	m.nextID.Store(100)
	return m
}

func (m *modalMockClient) client() *client {
	return &client{
		version: func(proxy uintptr) uint32 {
			m.mu.Lock()
			defer m.mu.Unlock()
			switch m.proxyIface[proxy] {
			case "zxdg_exporter_v2", "zxdg_exported_v2", "xdg_activation_v1", "xdg_activation_token_v1":
				return 1
			default:
				return 7
			}
		},
		marshal: func(proxy uintptr, op uint32, iface *wlInterface, _, flags uint32, args *uintptr) uintptr {
			m.mu.Lock()
			srcIface := m.proxyIface[proxy]
			var ret uintptr
			if iface != nil {
				ret = m.nextID.Add(1)
				if iface.name != nil {
					m.proxyIface[ret] = nativeString(uintptr(unsafe.Pointer(iface.name)))
				}
			}
			argc := 0
			switch srcIface {
			case "xdg_toplevel":
				switch op {
				case 1, 11: // set_parent(parent), set_fullscreen(output)
					argc = 1
				case 4: // show_window_menu(seat, serial, x, y)
					argc = 4
				case 5, 7, 8: // move(seat, serial), set_max_size, set_min_size
					argc = 2
				case 6: // resize(seat, serial, edges)
					argc = 3
				}
			case "zxdg_exporter_v2":
				if op == 1 { // export_toplevel(id, surface)
					argc = 2
				}
			case "xdg_activation_token_v1":
				if op == 0 || op == 2 { // set_serial(serial, seat) or set_surface(surface)
					argc = 2
					if op == 2 {
						argc = 1
					}
				}
			}
			var copied []uintptr
			if args != nil && argc > 0 {
				copied = slices.Clone(unsafe.Slice(args, argc))
			}
			if flags == 1 {
				m.destroyed[proxy] = true
			}
			m.calls = append(m.calls, modalMockCall{
				iface: srcIface, proxy: proxy, op: op, flags: flags, args: copied,
			})
			m.mu.Unlock()
			return ret
		},
		addDispatcher: func(proxy, _, _, data uintptr) int32 {
			m.mu.Lock()
			m.listenerIDs[proxy] = data
			m.mu.Unlock()
			return 0
		},
		destroyProxy: func(proxy uintptr) {
			m.mu.Lock()
			m.destroyed[proxy] = true
			m.mu.Unlock()
		},
		flush: func(uintptr) int32 {
			m.mu.Lock()
			m.flushed++
			m.mu.Unlock()
			return 0
		},
	}
}

func (m *modalMockClient) emitString(proxy uintptr, op uint32, text string) {
	m.mu.Lock()
	id := m.listenerIDs[proxy]
	m.mu.Unlock()
	if id == 0 {
		return
	}
	fn, ok := listeners.Load(id)
	if !ok {
		return
	}
	b := append([]byte(text), 0)
	// Keep b pinned for synchronous listener execution.
	ptr := uintptr(unsafe.Pointer(&b[0]))
	fn.(listener)(op, []uintptr{ptr})
	_ = b
}

func (m *modalMockClient) takeCalls() []modalMockCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := slices.Clone(m.calls)
	m.calls = nil
	return out
}

func (m *modalMockClient) pumpPosted(p *Platform) {
	for {
		p.mu.Lock()
		q := p.posted
		p.posted = nil
		if p.wake[0] >= 0 && len(q) > 0 {
			p.drainWakeLocked()
		}
		p.mu.Unlock()
		if len(q) == 0 {
			return
		}
		for _, fn := range q {
			fn()
		}
	}
}

type modalMockHandler struct {
	platform.Handler
	closed     int
	titleChg   int
	pointerCnt int
}

func (*modalMockHandler) CloseRequested() bool              { return true }
func (h *modalMockHandler) Closed()                         { h.closed++ }
func (*modalMockHandler) VisibilityChanged(bool)            {}
func (*modalMockHandler) Resized(float32, float32, float32) {}
func (*modalMockHandler) Moved()                            {}
func (*modalMockHandler) StateChanged()                     {}
func (h *modalMockHandler) TitleBarChanged()                { h.titleChg++ }
func (*modalMockHandler) FocusChanged(bool)                 {}
func (*modalMockHandler) WindowRegionAt(float32, float32) platform.WindowRegion {
	return platform.WindowRegionClient
}
func (h *modalMockHandler) Pointer(platform.PointerEvent)   { h.pointerCnt++ }
func (*modalMockHandler) Scroll(platform.ScrollEvent)       {}
func (*modalMockHandler) Key(platform.KeyEvent) bool        { return false }
func (*modalMockHandler) Text(string)                       {}
func (*modalMockHandler) Preedit(platform.PreeditEvent)     {}
func (*modalMockHandler) IMECommit(platform.IMECommitEvent) {}
func (*modalMockHandler) ReplaceText(int, int, string)      {}
func (*modalMockHandler) SelectText(int, int)               {}
func (*modalMockHandler) TextState() (platform.TextState, bool) {
	return platform.TextState{}, false
}
func (*modalMockHandler) TextRect(int, int) (float32, float32, float32, float32, bool) {
	return 0, 0, 0, 0, false
}
func (*modalMockHandler) TextIndexAt(float32, float32) int { return -1 }
func (*modalMockHandler) AXAction(string, string)          {}
func (*modalMockHandler) HostEvent(string, any)            {}
func (*modalMockHandler) Frame(platform.FrameInfo)         {}

func newModalMockPlatform(t *testing.T, mc *modalMockClient) *Platform {
	t.Helper()
	var wake [2]int
	if err := unix.Pipe2(wake[:], unix.O_NONBLOCK|unix.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		unix.Close(wake[0])
		unix.Close(wake[1])
	})
	p := &Platform{
		client:          mc.client(),
		display:         1,
		compositor:      2,
		shell:           3,
		activationState: activationState{activationManager: 5},
		xdgForeignState: xdgForeignState{xdgExporter: 4, xdgExporterID: 9},
		globals:         map[uint32]string{9: "zxdg_exporter_v2"},
		outputs:         make(map[uintptr]*output),
		windows:         make(map[uintptr]*window),
		proxies:         make(map[uintptr]struct{}),
		tokens:          make(map[uintptr]uintptr),
		input:           &input{},
		wake:            wake,
	}
	p.input.p = p
	p.Services = linuxdesktop.New("wayland", p.Post)
	p.Services.ResolveParentWindow = p.resolvePortalParentWindow
	return p
}

func TestWaylandModalValidationAndSetParentProtocol(t *testing.T) {
	mc := newModalMockClient()
	p := newModalMockPlatform(t, mc)
	otherPlat := &Platform{}

	parentPW, err := p.NewWindow(platform.WindowOptions{
		Title: "parent", Width: 640, Height: 480, Resizable: true,
	}, &modalMockHandler{})
	if err != nil {
		t.Fatalf("NewWindow(parent) failed: %v", err)
	}
	parent := parentPW.(*window)
	parent.current.caps = xdgCapabilityMinimize | xdgCapabilityMaximize | xdgCapabilityFullscreen | xdgCapabilityWindowMenu
	parent.current.hasCaps = true

	// 1. Creation option validation.
	for _, tc := range []struct {
		name string
		opts platform.WindowOptions
	}{
		{name: "invalid kind", opts: platform.WindowOptions{Kind: platform.WindowKind(99)}},
		{name: "invalid modality", opts: platform.WindowOptions{Modal: platform.WindowModality(99)}},
		{name: "window modal nil parent", opts: platform.WindowOptions{Modal: platform.WindowModalityWindow}},
		{name: "closed parent", opts: platform.WindowOptions{Parent: &window{p: p, surface: 77, closed: true}}},
		{name: "panel parent", opts: platform.WindowOptions{Parent: &window{p: p, surface: 78, panel: &trayPanel{}}}},
		{name: "foreign parent", opts: platform.WindowOptions{Parent: &window{p: otherPlat, surface: 79}}},
	} {
		if _, err := p.NewWindow(tc.opts, &modalMockHandler{}); err == nil {
			t.Fatalf("%s: expected error, got nil", tc.name)
		}
	}

	// Standalone app-modal Dialog with WindowModalityApplication and nil Parent is allowed.
	appDlgPW, err := p.NewWindow(platform.WindowOptions{
		Title: "app-modal", Width: 300, Height: 200,
		Kind: platform.WindowKindDialog, Modal: platform.WindowModalityApplication,
		State: platform.WindowStateMaximized,
	}, &modalMockHandler{})
	if err != nil {
		t.Fatalf("NewWindow(app-modal) failed: %v", err)
	}
	appDlg := appDlgPW.(*window)
	if appDlg.State() != platform.WindowStateNormal || appDlg.maxIntent != wlMaxNone {
		t.Fatalf("Dialog initial State/maxIntent not normalized: state=%v maxIntent=%v", appDlg.State(), appDlg.maxIntent)
	}

	// 2. Child modal Dialog sets xdg_toplevel.set_parent BEFORE initial wl_surface.commit.
	mc.takeCalls()
	childPW, err := p.NewWindow(platform.WindowOptions{
		Title: "child-dlg", Width: 320, Height: 200, Resizable: true,
		Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
		TitleBar: platform.TitleBarOverlay,
	}, &modalMockHandler{})
	if err != nil {
		t.Fatalf("NewWindow(child) failed: %v", err)
	}
	child := childPW.(*window)
	calls := mc.takeCalls()
	setParentIdx := slices.IndexFunc(calls, func(c modalMockCall) bool {
		return c.iface == "xdg_toplevel" && c.proxy == child.top && c.op == 1 && len(c.args) == 1 && c.args[0] == parent.top
	})
	commitIdx := slices.IndexFunc(calls, func(c modalMockCall) bool {
		return c.iface == "wl_surface" && c.proxy == child.surface && c.op == 6
	})
	if setParentIdx < 0 || commitIdx < 0 || setParentIdx > commitIdx {
		t.Fatalf("set_parent(%d) before commit(%d) failed: calls=%+v", setParentIdx, commitIdx, calls)
	}

	// 3. Dialog & Utility filter out Minimize/Maximize controls in DrawnControls while preserving Close,
	// and modal Regular windows omit Minimize while retaining Maximize and Close.
	p.settings.TitleBar.Layout = "icon:minimize,maximize,close"
	left, right, _ := child.DrawnControls()
	for _, c := range append(slices.Clone(left), right...) {
		if c == platform.WindowControlMinimize || c == platform.WindowControlMaximize {
			t.Fatalf("dialog DrawnControls leaked %v: left=%v right=%v", c, left, right)
		}
	}
	if !slices.Equal(right, []platform.WindowControl{platform.WindowControlClose}) {
		t.Fatalf("dialog DrawnControls right = %v, want [Close]", right)
	}
	modalRegPW, err := p.NewWindow(platform.WindowOptions{
		Title: "modal-regular", Width: 300, Height: 200, Resizable: true,
		Kind: platform.WindowKindRegular, Modal: platform.WindowModalityApplication,
		TitleBar: platform.TitleBarOverlay,
	}, &modalMockHandler{})
	if err != nil {
		t.Fatalf("NewWindow(modal-regular) failed: %v", err)
	}
	modalReg := modalRegPW.(*window)
	_, modalRegRight, _ := modalReg.DrawnControls()
	if !slices.Equal(modalRegRight, []platform.WindowControl{platform.WindowControlMaximize, platform.WindowControlClose}) {
		t.Fatalf("modal Regular DrawnControls right = %v, want [Maximize Close]", modalRegRight)
	}
	modalReg.Close()

	// 4. Strategy I deferred attach when child has inFlightPresents > 0, and single commit syncs committedLimits.
	child.inFlightPresents = 1
	mc.takeCalls()
	parent.hasBuffer = true
	parent.reattachVisibleChildren(true)
	if calls := mc.takeCalls(); len(calls) != 0 {
		t.Fatalf("reattachVisibleChildren wrote protocol while child inFlightPresents=1: %+v", calls)
	}
	if !child.hasPendingProtocolWork() {
		t.Fatal("child.hasPendingProtocolWork() = false while appliedParent cleared under Strategy I")
	}
	child.inFlightPresents = 0
	child.committedLimits = wlSizeLimits{} // force uncommitted sentLimits alongside set_parent
	child.reconcile()
	calls = mc.takeCalls()
	if !slices.ContainsFunc(calls, func(c modalMockCall) bool {
		return c.iface == "xdg_toplevel" && c.proxy == child.top && c.op == 1 && len(c.args) == 1 && c.args[0] == parent.top
	}) {
		t.Fatalf("reconcile() did not re-send set_parent: calls=%+v", calls)
	}
	commitCount := 0
	for _, c := range calls {
		if c.iface == "wl_surface" && c.proxy == child.surface && c.op == 6 {
			commitCount++
		}
	}
	if commitCount != 1 || child.committedLimits != child.sentLimits {
		t.Fatalf("reconcile() commitCount=%d committedLimits==sentLimits:%v, want 1 and true (calls=%+v)",
			commitCount, child.committedLimits == child.sentLimits, calls)
	}

	// 4b. Strategy I unmap detach keeps child.appliedParent non-zero when child.inFlightPresents > 0,
	// so reconcile() sends set_parent(0) once child completes present (protects 3-level chains).
	child.inFlightPresents = 1
	mc.takeCalls()
	parent.detachChildrenParentOnUnmap()
	if calls := mc.takeCalls(); len(calls) != 0 {
		t.Fatalf("detachChildrenParentOnUnmap wrote protocol while child inFlightPresents=1: %+v", calls)
	}
	if child.appliedParent != parent.top {
		t.Fatalf("child.appliedParent = %d, want %d preserved while inFlightPresents=1", child.appliedParent, parent.top)
	}
	parent.hidden = true
	if !child.hasPendingProtocolWork() {
		t.Fatal("child.hasPendingProtocolWork() = false while stale appliedParent awaits reconcile")
	}
	child.inFlightPresents = 0
	child.reconcile()
	if calls := mc.takeCalls(); !slices.ContainsFunc(calls, func(c modalMockCall) bool {
		return c.iface == "xdg_toplevel" && c.proxy == child.top && c.op == 1 && len(c.args) == 1 && c.args[0] == 0
	}) || child.appliedParent != 0 {
		t.Fatalf("deferred set_parent(0) failed: appliedParent=%d calls=%+v", child.appliedParent, calls)
	}
	parent.hidden = false
	parent.reattachVisibleChildren(true)
	mc.takeCalls()

	// 5. Parent Hide() clears child parent before destroying role; Activate() re-binds new parent.top.
	oldParentTop := parent.top
	mc.takeCalls()
	parent.hideSurface()
	calls = mc.takeCalls()
	clearIdx := slices.IndexFunc(calls, func(c modalMockCall) bool {
		return c.iface == "xdg_toplevel" && c.proxy == child.top && c.op == 1 && len(c.args) == 1 && c.args[0] == 0
	})
	destroyIdx := slices.IndexFunc(calls, func(c modalMockCall) bool {
		return c.iface == "xdg_toplevel" && c.proxy == oldParentTop && c.op == 0 && c.flags == 1
	})
	if clearIdx < 0 || destroyIdx < 0 || clearIdx > destroyIdx {
		t.Fatalf("parent Hide must clear child set_parent(0) [%d] before destroy [%d]: calls=%+v", clearIdx, destroyIdx, calls)
	}

	// Complete parent unmapSync callback, then Activate parent.
	parent.p.destroy(parent.unmapSync)
	parent.unmapSync = 0
	mc.takeCalls()
	parent.Activate()
	if parent.top == 0 || parent.top == oldParentTop {
		t.Fatalf("parent Activate did not recreate new xdg_toplevel: new=%d old=%d", parent.top, oldParentTop)
	}
	calls = mc.takeCalls()
	if !slices.ContainsFunc(calls, func(c modalMockCall) bool {
		return c.iface == "xdg_toplevel" && c.proxy == child.top && c.op == 1 && len(c.args) == 1 && c.args[0] == parent.top
	}) {
		t.Fatalf("parent Activate did not re-bind child set_parent(%d): calls=%+v", parent.top, calls)
	}

	// 6. SetModalBlocked & ModalAttention guards + resize cursor reset + activation_linux.go recent serial window fallback.
	parent.current.csd = true
	parent.pressSeat = 6
	parent.pressSerial = 42
	cursorSeat := &inputSeat{
		input:      p.input,
		proxy:      6,
		pointer:    70,
		pointed:    parent,
		xPos:       1,
		yPos:       1,
		seatCursor: seatCursor{cursorDevice: 71},
	}
	p.input.seats = map[uint32]*inputSeat{1: cursorSeat}
	cursorSeat.applyCursor()
	if cursorSeat.appliedShape != edgeCursorShapes[linuxdesktop.ResizeEdgeTopLeft] {
		t.Fatalf("pre-block edge cursor shape = %d, want resize top-left (%d)", cursorSeat.appliedShape, edgeCursorShapes[linuxdesktop.ResizeEdgeTopLeft])
	}
	parent.SetModalBlocked(true)
	if parent.pressSeat != 0 {
		t.Fatalf("SetModalBlocked(true) left pressSeat=%d", parent.pressSeat)
	}
	if edge := parent.resizeEdgeAt(1, 1); edge != linuxdesktop.ResizeEdgeNone {
		t.Fatalf("blocked parent resizeEdgeAt(1, 1) = %v, want ResizeEdgeNone", edge)
	}
	if cursorSeat.appliedShape != platformCursorShape(parent.cursor) {
		t.Fatalf("blocked parent cursor shape = %d, want default (%d)", cursorSeat.appliedShape, platformCursorShape(parent.cursor))
	}
	mc.takeCalls()
	parent.pressSeat = 6
	parent.pressSerial = 42
	parent.BeginMove()
	parent.Minimize()
	parent.ToggleMaximize()
	parent.SetMaximized(true)
	parent.SetFullScreen(true)
	p.settings.TitleBar.DoubleClick = linuxdesktop.TitleBarActionToggleMaximize
	parent.TitleBarGesture(platform.TitleBarDoubleClick, 10, 10)
	if blockedCalls := mc.takeCalls(); len(blockedCalls) != 0 {
		t.Fatalf("modalBlocked parent emitted protocol calls: %+v", blockedCalls)
	}
	// Leaving fullscreen while blocked remains allowed, and pointerChrome forwards clicks without edge resize.
	parent.current.fullscreen = true
	parent.SetFullScreen(false)
	if leaveCalls := mc.takeCalls(); !slices.ContainsFunc(leaveCalls, func(c modalMockCall) bool {
		return c.iface == "xdg_toplevel" && c.proxy == parent.top && c.op == 12
	}) {
		t.Fatalf("SetFullScreen(false) while blocked did not send unset_fullscreen: %+v", leaveCalls)
	}
	parent.current.fullscreen = false
	parent.current.csd = true
	if parent.pointerChrome(6, 55, platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: 1, Y: 1}, platform.WindowRegionMove) {
		t.Fatal("pointerChrome consumed event while modalBlocked")
	}
	parent.ModalAttention()
	parent.SetModalBlocked(false)

	// Verify activation request uses recent.serial.window when focused seat window is nil.
	p.input.seats = map[uint32]*inputSeat{1: {
		proxy:  6,
		serial: inputSerial{value: 77, order: 1, window: parent},
	}}
	mc.takeCalls()
	child.requestActivation()
	actCalls := mc.takeCalls()
	if !slices.ContainsFunc(actCalls, func(c modalMockCall) bool {
		return c.iface == "xdg_activation_token_v1" && c.op == 2 && len(c.args) == 1 && c.args[0] == parent.surface
	}) {
		t.Fatalf("requestActivation without focused window missed serial.window fallback: %+v", actCalls)
	}

	// 7. Closing parent while live child stays open clears child's parent via set_parent(0) BEFORE parent destroy.
	curParentTop := parent.top
	mc.takeCalls()
	parent.Close()
	closeCalls := mc.takeCalls()
	clearIdx = slices.IndexFunc(closeCalls, func(c modalMockCall) bool {
		return c.iface == "xdg_toplevel" && c.proxy == child.top && c.op == 1 && len(c.args) == 1 && c.args[0] == 0
	})
	destroyIdx = slices.IndexFunc(closeCalls, func(c modalMockCall) bool {
		return c.iface == "xdg_toplevel" && c.proxy == curParentTop && c.op == 0 && c.flags == 1
	})
	if clearIdx < 0 || destroyIdx < 0 || clearIdx > destroyIdx {
		t.Fatalf("parent Close must clear child parent (%d) before destroying parent (%d): %+v", clearIdx, destroyIdx, closeCalls)
	}
	if child.parent != nil || len(parent.children) != 0 {
		t.Fatalf("parent/child tree not cleared on Close: child.parent=%v len(parent.children)=%d", child.parent, len(parent.children))
	}
	child.Close()
	appDlg.Close()

	// 8. Creation failure after createRole (viewporter returns 0) must not leak parent.children.
	failMC := newModalMockClient()
	failClient := failMC.client()
	origMarshal := failClient.marshal
	failClient.marshal = func(proxy uintptr, op uint32, iface *wlInterface, version, flags uint32, args *uintptr) uintptr {
		if iface != nil && iface.name != nil && nativeString(uintptr(unsafe.Pointer(iface.name))) == "wp_viewport" {
			return 0
		}
		return origMarshal(proxy, op, iface, version, flags, args)
	}
	pFail := newModalMockPlatform(t, failMC)
	pFail.client = failClient
	parentFailPW, err := pFail.NewWindow(platform.WindowOptions{Title: "owner", Width: 320, Height: 240}, &modalMockHandler{})
	if err != nil {
		t.Fatalf("NewWindow(owner) failed: %v", err)
	}
	parentFail := parentFailPW.(*window)
	pFail.viewporter = 20
	pFail.fractional = 21
	if _, err := pFail.NewWindow(platform.WindowOptions{Title: "child-fail", Width: 200, Height: 120, Parent: parentFail}, &modalMockHandler{}); err == nil {
		t.Fatal("expected NewWindow to fail when wp_viewport creation fails")
	}
	if len(parentFail.children) != 0 {
		t.Fatalf("failed NewWindow leaked parent.children: %d", len(parentFail.children))
	}

	// 9. ShutdownSafety: renderAbandoned skips native set_parent/commit while clearing model links.
	ssMC := newModalMockClient()
	pSS := newModalMockPlatform(t, ssMC)
	ssParentPW, err := pSS.NewWindow(platform.WindowOptions{Title: "ss-parent", Width: 400, Height: 300}, &modalMockHandler{})
	if err != nil {
		t.Fatal(err)
	}
	ssParent := ssParentPW.(*window)
	ssChildPW, err := pSS.NewWindow(platform.WindowOptions{Title: "ss-child", Width: 200, Height: 120, Parent: ssParent}, &modalMockHandler{})
	if err != nil {
		t.Fatal(err)
	}
	ssChild := ssChildPW.(*window)
	pSS.renderAbandoned.Store(true)
	ssMC.takeCalls()
	ssParent.Close()
	if calls := ssMC.takeCalls(); len(calls) != 0 {
		t.Fatalf("ShutdownSafety Close emitted protocol calls: %+v", calls)
	}
	if ssChild.parent != nil || ssChild.appliedParent != 0 || len(ssParent.children) != 0 {
		t.Fatalf("ShutdownSafety Close did not detach tree: parent=%v applied=%d children=%d",
			ssChild.parent, ssChild.appliedParent, len(ssParent.children))
	}
}

func TestWaylandXDGForeignExportLifecycle(t *testing.T) {
	mc := newModalMockClient()
	p := newModalMockPlatform(t, mc)
	otherPlat := &Platform{}

	parentPW, err := p.NewWindow(platform.WindowOptions{Title: "owner", Width: 400, Height: 300}, &modalMockHandler{})
	if err != nil {
		t.Fatal(err)
	}
	parent := parentPW.(*window)

	// 1. Nil, invalid, closed, and hidden parent contracts.
	var res linuxdesktop.ParentWindowResult
	var resErr error
	p.resolvePortalParentWindow(context.Background(), nil, func(r linuxdesktop.ParentWindowResult, err error) { res, resErr = r, err })
	if resErr != nil || res.PortalID != "" {
		t.Fatalf("nil parent = %+v, err=%v", res, resErr)
	}

	for _, bad := range []platform.Window{
		&window{p: p, surface: 90, closed: true},
		&window{p: p, surface: 91, panel: &trayPanel{}},
		&window{p: otherPlat, surface: 92},
	} {
		p.resolvePortalParentWindow(context.Background(), bad, func(r linuxdesktop.ParentWindowResult, err error) { res, resErr = r, err })
		if resErr == nil {
			t.Fatalf("invalid parent %v expected error, got nil", bad)
		}
	}

	hiddenWin := &window{p: p, surface: 93, top: 94, initialSent: true, hidden: true}
	p.resolvePortalParentWindow(context.Background(), hiddenWin, func(r linuxdesktop.ParentWindowResult, err error) { res, resErr = r, err })
	if resErr != nil || res.PortalID != "" {
		t.Fatalf("hidden parent = %+v, err=%v", res, resErr)
	}

	// Missing zxdg_exporter_v2 global gracefully omits parent handle.
	savedExporter := p.xdgExporter
	p.xdgExporter = 0
	p.resolvePortalParentWindow(context.Background(), parent, func(r linuxdesktop.ParentWindowResult, err error) { res, resErr = r, err })
	if resErr != nil || res.PortalID != "" {
		t.Fatalf("no xdgExporter = %+v, err=%v", res, resErr)
	}
	p.xdgExporter = savedExporter

	// 2. Successful zxdg_exporter_v2 export + deferred Release destroying zxdg_exported_v2.
	mc.takeCalls()
	doneCalled := false
	p.resolvePortalParentWindow(context.Background(), parent, func(r linuxdesktop.ParentWindowResult, err error) {
		doneCalled = true
		res, resErr = r, err
	})
	if doneCalled {
		t.Fatal("export completed synchronously before handle event")
	}
	calls := mc.takeCalls()
	exportIdx := slices.IndexFunc(calls, func(c modalMockCall) bool {
		return c.iface == "zxdg_exporter_v2" && c.op == 1 && len(c.args) == 2 && c.args[1] == parent.surface
	})
	if exportIdx < 0 || mc.flushed == 0 {
		t.Fatalf("export_toplevel not sent/flushed: calls=%+v flushed=%d", calls, mc.flushed)
	}
	var exportedProxy uintptr
	for proxy, iface := range mc.proxyIface {
		if iface == "zxdg_exported_v2" {
			exportedProxy = proxy
			break
		}
	}
	if exportedProxy == 0 {
		t.Fatal("exported proxy not tracked")
	}

	mc.emitString(exportedProxy, 0, "handle-abc-123")
	if !doneCalled || resErr != nil || res.PortalID != "wayland:handle-abc-123" || res.Release == nil {
		t.Fatalf("export result = %+v, err=%v, doneCalled=%v", res, resErr, doneCalled)
	}
	if len(p.activeExports) != 1 || mc.destroyed[exportedProxy] {
		t.Fatalf("activeExports=%d destroyed=%v while portal open", len(p.activeExports), mc.destroyed[exportedProxy])
	}

	mc.takeCalls()
	res.Release()
	if !mc.destroyed[exportedProxy] || len(p.activeExports) != 0 {
		t.Fatalf("Release did not destroy zxdg_exported_v2: destroyed=%v active=%d", mc.destroyed[exportedProxy], len(p.activeExports))
	}
	// Second Release call is safe no-op.
	res.Release()

	// 3. Compositor timeout safely cleans up in-flight proxy and degrades to empty handle.
	doneCh := make(chan linuxdesktop.ParentWindowResult, 1)
	p.resolvePortalParentWindow(context.Background(), parent, func(r linuxdesktop.ParentWindowResult, err error) {
		if err != nil {
			t.Errorf("timeout returned unexpected error: %v", err)
		}
		doneCh <- r
	})
	deadline := time.Now().Add(2 * time.Second)
	var timedOutRes linuxdesktop.ParentWindowResult
	gotTimeout := false
	for time.Now().Before(deadline) && !gotTimeout {
		mc.pumpPosted(p)
		select {
		case timedOutRes = <-doneCh:
			gotTimeout = true
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
	if !gotTimeout || timedOutRes.PortalID != "" || len(p.pendingExports) != 0 {
		t.Fatalf("timeout cleanup failed: gotTimeout=%v res=%+v pending=%d", gotTimeout, timedOutRes, len(p.pendingExports))
	}

	// 4. Context cancel stops watcher and returns platform.ErrCanceled.
	cancelCtx, cancel := context.WithCancel(context.Background())
	var cancelErr error
	p.resolvePortalParentWindow(cancelCtx, parent, func(_ linuxdesktop.ParentWindowResult, err error) {
		cancelErr = err
	})
	cancel()
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) && cancelErr == nil {
		mc.pumpPosted(p)
		time.Sleep(5 * time.Millisecond)
	}
	if cancelErr != platform.ErrCanceled || len(p.pendingExports) != 0 {
		t.Fatalf("ctx cancel = err:%v pending:%d, want ErrCanceled/0", cancelErr, len(p.pendingExports))
	}

	// 5. Global removal clears xdgExporter and gracefully degrades pending exports (err == nil, empty PortalID),
	// whereas shutdown cancels pending exports with platform.ErrCanceled.
	var globalRemovedRes linuxdesktop.ParentWindowResult
	var globalRemovedErr error
	globalRemovedCalled := false
	p.resolvePortalParentWindow(context.Background(), parent, func(r linuxdesktop.ParentWindowResult, err error) {
		globalRemovedCalled = true
		globalRemovedRes, globalRemovedErr = r, err
	})
	p.registryEvent(1, []uintptr{9})
	if !globalRemovedCalled || p.xdgExporter != 0 || globalRemovedErr != nil || globalRemovedRes.PortalID != "" || len(p.pendingExports) != 0 {
		t.Fatalf("global_remove = called:%v exporter:%d res:%+v err:%v pending:%d",
			globalRemovedCalled, p.xdgExporter, globalRemovedRes, globalRemovedErr, len(p.pendingExports))
	}

	// 6. Parent Close while export is in-flight returns platform.ErrCanceled (never launches orphan chooser);
	// parent Hide while export is in-flight gracefully degrades to empty PortalID without error;
	// shutdown cancels remaining pending exports with ErrCanceled.
	mc = newModalMockClient()
	p2 := newModalMockPlatform(t, mc)
	wHidePW, err := p2.NewWindow(platform.WindowOptions{Title: "owner-hide", Width: 300, Height: 200}, &modalMockHandler{})
	if err != nil {
		t.Fatal(err)
	}
	wHide := wHidePW.(*window)
	var hideRes linuxdesktop.ParentWindowResult
	var hideErr error
	hideCalled := false
	p2.resolvePortalParentWindow(context.Background(), wHide, func(r linuxdesktop.ParentWindowResult, err error) {
		hideCalled = true
		hideRes, hideErr = r, err
	})
	wHide.Hide()
	if !hideCalled || hideErr != nil || hideRes.PortalID != "" || len(p2.pendingExports) != 0 {
		t.Fatalf("parent Hide during export = called:%v res:%+v err:%v pending:%d",
			hideCalled, hideRes, hideErr, len(p2.pendingExports))
	}

	wClosePW, err := p2.NewWindow(platform.WindowOptions{Title: "owner-close", Width: 300, Height: 200}, &modalMockHandler{})
	if err != nil {
		t.Fatal(err)
	}
	wClose := wClosePW.(*window)
	var closeErr error
	var closeRes linuxdesktop.ParentWindowResult
	closeCalled := false
	p2.resolvePortalParentWindow(context.Background(), wClose, func(r linuxdesktop.ParentWindowResult, err error) {
		closeCalled = true
		closeRes, closeErr = r, err
	})
	wClose.Close()
	if !closeCalled || closeErr != platform.ErrCanceled || closeRes.PortalID != "" || len(p2.pendingExports) != 0 {
		t.Fatalf("parent Close during export = called:%v res:%+v err:%v pending:%d, want ErrCanceled",
			closeCalled, closeRes, closeErr, len(p2.pendingExports))
	}

	// End-to-end via Services.OpenFiles: closing parent while export is in-flight cancels
	// the chooser with platform.ErrCanceled instead of spawning an unparented dialog.
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	t.Setenv("PATH", t.TempDir())
	wSvcPW, err := p2.NewWindow(platform.WindowOptions{Title: "owner-svc-close", Width: 300, Height: 200}, &modalMockHandler{})
	if err != nil {
		t.Fatal(err)
	}
	wSvc := wSvcPW.(*window)
	var svcErr error
	p2.Services.OpenFiles(context.Background(), platform.OpenOptions{Parent: wSvc}, func(_ []string, err error) {
		svcErr = err
	})
	wSvc.Close()
	mc.pumpPosted(p2)
	if svcErr != platform.ErrCanceled {
		t.Fatalf("Services.OpenFiles after parent Close during export = %v, want ErrCanceled", svcErr)
	}

	// Late handle event after window is already marked closed also returns ErrCanceled and destroys proxy.
	wLatePW, err := p2.NewWindow(platform.WindowOptions{Title: "owner-late-handle", Width: 300, Height: 200}, &modalMockHandler{})
	if err != nil {
		t.Fatal(err)
	}
	wLate := wLatePW.(*window)
	var lateErr error
	p2.resolvePortalParentWindow(context.Background(), wLate, func(_ linuxdesktop.ParentWindowResult, err error) {
		lateErr = err
	})
	var lateExported uintptr
	for proxy, iface := range mc.proxyIface {
		if iface == "zxdg_exported_v2" && !mc.destroyed[proxy] {
			lateExported = proxy
			break
		}
	}
	wLate.closed = true
	mc.emitString(lateExported, 0, "handle-too-late")
	if lateErr != platform.ErrCanceled || !mc.destroyed[lateExported] || len(p2.activeExports) != 0 {
		t.Fatalf("late handle on closed window = err:%v destroyed:%v active:%d", lateErr, mc.destroyed[lateExported], len(p2.activeExports))
	}
	wLate.closed = false
	wLate.Close()

	wShutPW, err := p2.NewWindow(platform.WindowOptions{Title: "owner-shut", Width: 300, Height: 200}, &modalMockHandler{})
	if err != nil {
		t.Fatal(err)
	}
	wShut := wShutPW.(*window)
	var shutErr error
	p2.resolvePortalParentWindow(context.Background(), wShut, func(_ linuxdesktop.ParentWindowResult, err error) {
		shutErr = err
	})
	p2.cancelPendingExports()
	if shutErr != platform.ErrCanceled || len(p2.pendingExports) != 0 {
		t.Fatalf("shutdown cancelPendingExports = err:%v pending:%d, want ErrCanceled/0", shutErr, len(p2.pendingExports))
	}

	// Active export is revoked when owner window closes.
	w2PW, err := p2.NewWindow(platform.WindowOptions{Title: "owner2", Width: 300, Height: 200}, &modalMockHandler{})
	if err != nil {
		t.Fatal(err)
	}
	w2 := w2PW.(*window)
	var liveRes linuxdesktop.ParentWindowResult
	p2.resolvePortalParentWindow(context.Background(), w2, func(r linuxdesktop.ParentWindowResult, err error) {
		if err != nil {
			t.Fatal(err)
		}
		liveRes = r
	})
	var secondExported uintptr
	for proxy, iface := range mc.proxyIface {
		if iface == "zxdg_exported_v2" && !mc.destroyed[proxy] {
			secondExported = proxy
			break
		}
	}
	mc.emitString(secondExported, 0, "handle-live-close")
	if liveRes.PortalID != "wayland:handle-live-close" || len(p2.activeExports) != 1 {
		t.Fatalf("liveRes=%+v active=%d", liveRes, len(p2.activeExports))
	}
	w2.Close()
	if !mc.destroyed[secondExported] || len(p2.activeExports) != 0 {
		t.Fatalf("window Close did not revoke active export: destroyed=%v active=%d", mc.destroyed[secondExported], len(p2.activeExports))
	}
	liveRes.Release() // idempotent after window Close already revoked it
}

func TestWaylandActivateCancelingDeferredUnmapReattachesChildren(t *testing.T) {
	mc := newModalMockClient()
	p := newModalMockPlatform(t, mc)
	parentPW, err := p.NewWindow(platform.WindowOptions{Title: "parent", Width: 400, Height: 300}, &modalMockHandler{})
	if err != nil {
		t.Fatal(err)
	}
	parent := parentPW.(*window)
	childKeptPW, err := p.NewWindow(platform.WindowOptions{Title: "kept", Width: 150, Height: 120, Parent: parent}, &modalMockHandler{})
	if err != nil {
		t.Fatal(err)
	}
	childLostPW, err := p.NewWindow(platform.WindowOptions{Title: "lost", Width: 150, Height: 120, Parent: parent}, &modalMockHandler{})
	if err != nil {
		t.Fatal(err)
	}
	childKept := childKeptPW.(*window)
	childLost := childLostPW.(*window)

	// Parent hides while an in-flight present defers unmap, so parent.top stays alive.
	parent.inFlightPresents = 1
	parent.hideSurface()
	if !parent.unmapDeferred {
		t.Fatal("expected unmapDeferred=true while inFlightPresents=1")
	}
	// Simulate childLost clearing appliedParent while parent stayed deferred,
	// whereas childKept still points at parent.top.
	childLost.appliedParent = 0
	childKept.appliedParent = parent.top
	mc.takeCalls()

	parent.activateSurface()
	calls := mc.takeCalls()
	if parent.unmapDeferred {
		t.Fatal("activateSurface did not clear unmapDeferred")
	}
	var keptSetParent, lostSetParent int
	for _, c := range calls {
		if c.iface == "xdg_toplevel" && c.op == 1 && len(c.args) == 1 && c.args[0] == parent.top {
			switch c.proxy {
			case childKept.top:
				keptSetParent++
			case childLost.top:
				lostSetParent++
			}
		}
	}
	if keptSetParent != 0 || lostSetParent != 1 || childLost.appliedParent != parent.top {
		t.Fatalf("canceled deferred unmap reattach = (kept:%d lost:%d appliedLost:%d), want (0, 1, %d)",
			keptSetParent, lostSetParent, childLost.appliedParent, parent.top)
	}
}
