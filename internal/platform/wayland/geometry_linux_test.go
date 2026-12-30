//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/unix"
)

type geomMockCall struct {
	iface string
	proxy uintptr
	op    uint32
	args  []int32
}

type geomMockClient struct {
	nextID atomic.Uintptr

	mu          sync.Mutex
	proxyIface  map[uintptr]string
	listenerIDs map[uintptr]uintptr
	calls       []geomMockCall
	versions    map[string]uint32
}

func newGeomMockClient() *geomMockClient {
	m := &geomMockClient{
		proxyIface:  map[uintptr]string{1: "wl_display", 2: "wl_compositor", 3: "xdg_wm_base"},
		listenerIDs: make(map[uintptr]uintptr),
		versions:    map[string]uint32{"wl_surface": 6, "xdg_wm_base": 7, "xdg_surface": 7, "xdg_toplevel": 7},
	}
	m.nextID.Store(100)
	return m
}

func (m *geomMockClient) client() *client {
	return &client{
		version: func(proxy uintptr) uint32 {
			m.mu.Lock()
			iface := m.proxyIface[proxy]
			v := m.versions[iface]
			m.mu.Unlock()
			if v == 0 {
				return 7
			}
			return v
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
				case 4: // show_window_menu(seat, serial, x, y)
					argc = 4
				case 7, 8: // set_max_size(w, h), set_min_size(w, h)
					argc = 2
				case 11: // set_fullscreen(output)
					argc = 1
				}
			case "xdg_surface":
				switch op {
				case 3: // set_window_geometry
					argc = 4
				case 4: // ack_configure
					argc = 1
				}
			}
			var copied []int32
			if args != nil && argc > 0 {
				raw := unsafe.Slice(args, argc)
				copied = make([]int32, argc)
				for i, v := range raw {
					copied[i] = int32(v)
				}
			}
			if flags != 1 {
				m.calls = append(m.calls, geomMockCall{
					iface: srcIface, proxy: proxy, op: op, args: copied,
				})
			}
			m.mu.Unlock()
			return ret
		},
		addDispatcher: func(proxy, _, _, userData uintptr) int32 {
			m.mu.Lock()
			m.listenerIDs[proxy] = userData
			m.mu.Unlock()
			return 0
		},
		destroyProxy: func(proxy uintptr) {
			m.mu.Lock()
			delete(m.listenerIDs, proxy)
			delete(m.proxyIface, proxy)
			m.mu.Unlock()
		},
	}
}

func (m *geomMockClient) emit(proxy uintptr, op uint32, args ...uintptr) {
	m.mu.Lock()
	id := m.listenerIDs[proxy]
	m.mu.Unlock()
	if id == 0 {
		return
	}
	if fn, ok := listeners.Load(id); ok {
		fn.(listener)(op, args)
	}
}

func (m *geomMockClient) takeCalls() []geomMockCall {
	m.mu.Lock()
	out := slices.Clone(m.calls)
	m.calls = nil
	m.mu.Unlock()
	return out
}

type geomHandlerRecorder struct {
	platform.Handler
	resizes         [][3]float32
	stateChanges    int
	titleBarChanges int
	visibilities    []bool
	events          []string
}

func (r *geomHandlerRecorder) Frame(platform.FrameInfo) {}
func (r *geomHandlerRecorder) Resized(w, h, s float32) {
	r.resizes = append(r.resizes, [3]float32{w, h, s})
	r.events = append(r.events, "resize")
}
func (r *geomHandlerRecorder) StateChanged() {
	r.stateChanges++
	r.events = append(r.events, "state")
}
func (r *geomHandlerRecorder) Moved() {}
func (r *geomHandlerRecorder) TitleBarChanged() {
	r.titleBarChanges++
	r.events = append(r.events, "titlebar")
}
func (r *geomHandlerRecorder) VisibilityChanged(v bool) {
	r.visibilities = append(r.visibilities, v)
	if v {
		r.events = append(r.events, "vis:true")
	} else {
		r.events = append(r.events, "vis:false")
	}
}
func (r *geomHandlerRecorder) WindowRegionAt(_, _ float32) platform.WindowRegion {
	return platform.WindowRegionClient
}
func (r *geomHandlerRecorder) Pointer(platform.PointerEvent)     {}
func (r *geomHandlerRecorder) Scroll(platform.ScrollEvent)       {}
func (r *geomHandlerRecorder) Key(platform.KeyEvent) bool        { return false }
func (r *geomHandlerRecorder) Text(string)                       {}
func (r *geomHandlerRecorder) Preedit(platform.PreeditEvent)     {}
func (r *geomHandlerRecorder) IMECommit(platform.IMECommitEvent) {}
func (r *geomHandlerRecorder) ReplaceText(int, int, string)      {}
func (r *geomHandlerRecorder) SelectText(int, int)               {}
func (r *geomHandlerRecorder) TextState() (platform.TextState, bool) {
	return platform.TextState{}, false
}
func (r *geomHandlerRecorder) TextRect(int, int) (float32, float32, float32, float32, bool) {
	return 0, 0, 0, 0, false
}
func (r *geomHandlerRecorder) TextIndexAt(float32, float32) int { return -1 }
func (r *geomHandlerRecorder) FocusChanged(bool)                {}
func (r *geomHandlerRecorder) CloseRequested() bool             { return true }
func (r *geomHandlerRecorder) Closed()                          {}
func (r *geomHandlerRecorder) AXAction(string, string)          {}
func (r *geomHandlerRecorder) HostEvent(string, any)            {}

func newGeomMockPlatform(mc *geomMockClient, ssd bool) *Platform {
	p := &Platform{
		client:         mc.client(),
		display:        1,
		compositor:     2,
		shell:          3,
		globals:        make(map[uint32]string),
		outputs:        make(map[uintptr]*output),
		windows:        make(map[uintptr]*window),
		proxies:        make(map[uintptr]struct{}),
		tokens:         make(map[uintptr]uintptr),
		feedbackTokens: make(map[uintptr]uintptr),
		wake:           [2]int{-1, -1},
	}
	if ssd {
		p.decorations = 4
	}
	p.input = &input{p: p, seats: make(map[uint32]*inputSeat)}
	return p
}

func emitToplevelConfigure(mc *geomMockClient, w *window, serial uint32, width, height int32, states ...uint32) {
	type wlArr struct {
		size, alloc uintptr
		data        *uint32
	}
	var arr wlArr
	if len(states) > 0 {
		arr = wlArr{size: uintptr(len(states) * 4), alloc: uintptr(len(states) * 4), data: &states[0]}
	}
	mc.emit(w.top, 0, uintptr(width), uintptr(height), uintptr(unsafe.Pointer(&arr)))
	mc.emit(w.xdg, 0, uintptr(serial))
}

func emitToplevelBounds(mc *geomMockClient, w *window, bw, bh int32) {
	mc.emit(w.top, 2, uintptr(bw), uintptr(bh))
}

func emitToplevelCaps(mc *geomMockClient, w *window, caps ...uint32) {
	type wlArr struct {
		size, alloc uintptr
		data        *uint32
	}
	var arr wlArr
	if len(caps) > 0 {
		arr = wlArr{size: uintptr(len(caps) * 4), alloc: uintptr(len(caps) * 4), data: &caps[0]}
	}
	mc.emit(w.top, 3, uintptr(unsafe.Pointer(&arr)))
}

func presentMockFrame(t *testing.T, w *window) {
	t.Helper()
	w.pacing.pending, w.pacing.repaint = false, false
	pf := w.PreparePresent()
	if pf == nil {
		t.Fatal("PreparePresent returned nil")
	}
	pf.BeforePresent()
	w.CompletePresent(pf, true)
}

func TestWaylandGeometrySizeLimitsAndCSD(t *testing.T) {
	mc := newGeomMockClient()
	p := newGeomMockPlatform(mc, false) // CSD mode

	// 1. Single-axis MaxHeight with CSD adds StandardTitleBarHeight(); MaxWidth=0 stays 0.
	h := &geomHandlerRecorder{}
	pw, err := p.NewWindow(platform.WindowOptions{
		Title: "csd-maxh", Width: 600, Height: 400,
		MinWidth: 300, MinHeight: 0,
		MaxWidth: 0, MaxHeight: 700,
		Resizable: true,
	}, h)
	if err != nil {
		t.Fatal(err)
	}
	w := pw.(*window)
	if w.Placement() != "" {
		t.Fatalf("Placement() = %q, want empty", w.Placement())
	}
	calls := mc.takeCalls()
	bar := int32(platform.LinuxTitleBarStandardHeight)
	if !slices.ContainsFunc(calls, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 8 && slices.Equal(c.args, []int32{300, 0})
	}) {
		t.Fatalf("missing set_min_size(300, 0) in %+v", calls)
	}
	if !slices.ContainsFunc(calls, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 7 && slices.Equal(c.args, []int32{0, 700 + bar})
	}) {
		t.Fatalf("missing set_max_size(0, %d) in %+v", 700+bar, calls)
	}
	// Commit happened after size limits.
	if calls[len(calls)-1].iface != "wl_surface" || calls[len(calls)-1].op != 6 {
		t.Fatalf("last initial call = %+v, want wl_surface.commit", calls[len(calls)-1])
	}

	// 2. Resizable without MaxWidth/MaxHeight omits set_max_size.
	mc2 := newGeomMockClient()
	p2 := newGeomMockPlatform(mc2, true) // SSD mode
	pw2, err := p2.NewWindow(platform.WindowOptions{
		Title: "ssd-nomax", Width: 500, Height: 400,
		MinWidth: 200, MinHeight: 150, Resizable: true,
	}, &geomHandlerRecorder{})
	if err != nil {
		t.Fatal(err)
	}
	w2 := pw2.(*window)
	calls2 := mc2.takeCalls()
	if slices.ContainsFunc(calls2, func(c geomMockCall) bool { return c.iface == "xdg_toplevel" && c.op == 7 }) {
		t.Fatalf("unexpected set_max_size when MaxWidth/MaxHeight unset: %+v", calls2)
	}
	if !slices.ContainsFunc(calls2, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 8 && slices.Equal(c.args, []int32{200, 150})
	}) {
		t.Fatalf("SSD set_min_size wrong: %+v", calls2)
	}

	// 3. Max < Min raises Max to Min cleanly.
	pw3, err := p2.NewWindow(platform.WindowOptions{
		Title: "ssd-max-lt-min", Width: 300, Height: 300,
		MinWidth: 400, MinHeight: 350, MaxWidth: 250, MaxHeight: 200, Resizable: true,
	}, &geomHandlerRecorder{})
	if err != nil {
		t.Fatal(err)
	}
	w3 := pw3.(*window)
	calls3 := mc2.takeCalls()
	if !slices.ContainsFunc(calls3, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 7 && slices.Equal(c.args, []int32{400, 350})
	}) {
		t.Fatalf("Max < Min was not raised to Min in set_max_size: %+v", calls3)
	}
	nw, nh := w3.NormalSize()
	if nw != 400 || nh != 350 {
		t.Fatalf("clamped initial NormalSize = %vx%v, want 400x350", nw, nh)
	}
	_ = w
	_ = w2
}

func TestWaylandGeometryStateTransitionsFullScreenAndBounds(t *testing.T) {
	mc := newGeomMockClient()
	p := newGeomMockPlatform(mc, false) // CSD
	h := &geomHandlerRecorder{}
	pw, err := p.NewWindow(platform.WindowOptions{
		Title: "fs-bounds", Width: 800, Height: 600,
		MinWidth: 300, MinHeight: 200, MaxWidth: 1000, MaxHeight: 800, Resizable: true,
	}, h)
	if err != nil {
		t.Fatal(err)
	}
	w := pw.(*window)
	bar := int32(platform.LinuxTitleBarStandardHeight)
	mc.takeCalls()

	// Initial configure with configure_bounds smaller than initial 800x647 clamps to bounds.
	emitToplevelBounds(mc, w, 760, 580)
	emitToplevelCaps(mc, w, 1, 2, 3, 4)       // window_menu, maximize, fullscreen, minimize
	emitToplevelConfigure(mc, w, 10, 0, 0, 4) // activated only, client picks size
	nw, nh := w.NormalSize()
	if nw != 760 || nh != 580-float32(bar) {
		t.Fatalf("bounds-clamped NormalSize = %vx%v, want 760x%d", nw, nh, 580-bar)
	}
	sw, sh, _ := w.Size()
	if sw != 760 || sh != 580 {
		t.Fatalf("bounds-clamped Size() = %vx%v, want 760x580", sw, sh)
	}

	// SetSize respects [Min, Max] and configure_bounds.
	w.SetSize(900, 400) // boundsWidth=760 clamps width to 760
	nw, nh = w.NormalSize()
	if nw != 760 || nh != 400 {
		t.Fatalf("SetSize NormalSize = %vx%v, want 760x400", nw, nh)
	}

	// Maximize saves 760x400 normal size; compositor sizes surface to 1280x800.
	mc.takeCalls()
	w.SetMaximized(true)
	if calls := mc.takeCalls(); !slices.ContainsFunc(calls, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 9
	}) {
		t.Fatalf("SetMaximized(true) did not send set_maximized: %+v", calls)
	}
	emitToplevelConfigure(mc, w, 11, 1280, 800, 1, 4)
	if w.State() != platform.WindowStateMaximized || !w.Maximized() || h.stateChanges != 1 {
		t.Fatalf("after maximize: state=%v maximized=%v changes=%d", w.State(), w.Maximized(), h.stateChanges)
	}
	if nw, nh = w.NormalSize(); nw != 760 || nh != 400 {
		t.Fatalf("Maximized NormalSize = %vx%v, want 760x400", nw, nh)
	}

	// Enter FullScreen from Maximized: suspends set_max_size(0,0) and commits BEFORE set_fullscreen(null).
	// Also test natural deferral while an in-flight frame & pending ack from Maximized configure drain!
	pfMax := w.PreparePresent()
	if pfMax == nil {
		t.Fatal("PreparePresent returned nil")
	}
	mc.takeCalls()
	w.SetFullScreen(true)
	// Because inFlightPresents==1 and ackPending==true, set_fullscreen is deferred until CompletePresent finishes.
	if calls := mc.takeCalls(); slices.ContainsFunc(calls, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 11
	}) {
		t.Fatalf("SetFullScreen(true) sent set_fullscreen prematurely during in-flight present: %+v", calls)
	}
	pfMax.BeforePresent()
	w.CompletePresent(pfMax, true)
	calls := mc.takeCalls()
	idxMax := slices.IndexFunc(calls, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 7 && slices.Equal(c.args, []int32{0, 0})
	})
	idxCommit := slices.IndexFunc(calls, func(c geomMockCall) bool {
		return c.iface == "wl_surface" && c.op == 6
	})
	idxFS := slices.IndexFunc(calls, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 11 && slices.Equal(c.args, []int32{0})
	})
	if idxMax < 0 || idxCommit <= idxMax || idxFS <= idxCommit {
		t.Fatalf("expected set_max_size(0,0) -> wl_surface.commit -> set_fullscreen(null), got %+v", calls)
	}

	// Compositor configures FullScreen 1280x800: CSD StandardTitleBarHeight drops to 0!
	emitToplevelConfigure(mc, w, 12, 1280, 800, 1, 2, 4)
	if w.State() != platform.WindowStateFullScreen || w.Maximized() || w.StandardTitleBarHeight() != 0 {
		t.Fatalf("in FullScreen: state=%v maximized=%v bar=%v", w.State(), w.Maximized(), w.StandardTitleBarHeight())
	}
	if left, right, _ := w.DrawnControls(); len(left) != 0 || len(right) != 0 {
		t.Fatalf("in FullScreen DrawnControls = %v / %v, want empty", left, right)
	}
	if nw, nh = w.NormalSize(); nw != 760 || nh != 400 {
		t.Fatalf("FullScreen NormalSize = %vx%v, want 760x400", nw, nh)
	}
	// ToggleMaximize while FullScreen is ignored.
	mc.takeCalls()
	w.ToggleMaximize()
	if calls := mc.takeCalls(); len(calls) != 0 {
		t.Fatalf("ToggleMaximize while fullscreen sent %+v", calls)
	}

	// Exit FullScreen back to Maximized -> StandardTitleBarHeight restores to 47, limits restored.
	w.SetFullScreen(false)
	if calls := mc.takeCalls(); !slices.ContainsFunc(calls, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 12
	}) {
		t.Fatalf("SetFullScreen(false) did not send unset_fullscreen: %+v", calls)
	}
	emitToplevelConfigure(mc, w, 13, 1280, 800, 1, 4)
	if w.State() != platform.WindowStateMaximized || !w.Maximized() || w.StandardTitleBarHeight() != float32(bar) {
		t.Fatalf("after exit FullScreen: state=%v maximized=%v bar=%v", w.State(), w.Maximized(), w.StandardTitleBarHeight())
	}
	if calls := mc.takeCalls(); !slices.ContainsFunc(calls, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 7 && slices.Equal(c.args, []int32{1000, 800 + bar})
	}) {
		t.Fatalf("exiting FullScreen did not restore set_max_size(1000, %d): %+v", 800+bar, calls)
	}

	// Unmaximize with configure(0, 0, [activated]) restores NormalSize 760x400 (+ bar).
	w.SetMaximized(false)
	emitToplevelConfigure(mc, w, 14, 0, 0, 4)
	if w.State() != platform.WindowStateNormal {
		t.Fatalf("after unset_maximized: state=%v, want Normal", w.State())
	}
	sw, sh, _ = w.Size()
	if sw != 760 || sh != 400+float32(bar) {
		t.Fatalf("restored Size() = %vx%v, want 760x%d", sw, sh, 400+bar)
	}
}

func TestWaylandGeometryCapabilitiesInitialStateAndHide(t *testing.T) {
	mc := newGeomMockClient()
	p := newGeomMockPlatform(mc, true) // SSD

	// 1. Hidden: true + State: FullScreen does NOT commit at NewWindow, stays Normal until Activate.
	h := &geomHandlerRecorder{}
	pw, err := p.NewWindow(platform.WindowOptions{
		Title: "hidden-fs", Width: 640, Height: 480,
		Resizable: false, Hidden: true, State: platform.WindowStateFullScreen,
	}, h)
	if err != nil {
		t.Fatal(err)
	}
	w := pw.(*window)
	if w.State() != platform.WindowStateNormal {
		t.Fatalf("hidden initial State() = %v, want Normal", w.State())
	}
	calls := mc.takeCalls()
	if slices.ContainsFunc(calls, func(c geomMockCall) bool {
		return (c.iface == "wl_surface" && c.op == 6) || (c.iface == "xdg_toplevel" && (c.op == 9 || c.op == 11))
	}) {
		t.Fatalf("hidden window issued premature commit or state request: %+v", calls)
	}

	// First Activate commits with set_fullscreen(null) and suspended min/max (0,0).
	w.Activate()
	calls = mc.takeCalls()
	idxFS := slices.IndexFunc(calls, func(c geomMockCall) bool { return c.iface == "xdg_toplevel" && c.op == 11 })
	idxCommit := slices.IndexFunc(calls, func(c geomMockCall) bool { return c.iface == "wl_surface" && c.op == 6 })
	if idxFS < 0 || idxCommit <= idxFS {
		t.Fatalf("Activate did not send set_fullscreen before initial commit: %+v", calls)
	}
	emitToplevelConfigure(mc, w, 1, 1280, 800, 2, 4)
	if w.State() != platform.WindowStateFullScreen {
		t.Fatalf("after initial fullscreen configure, State() = %v", w.State())
	}

	// Hide from FullScreen exits fullscreen to Normal immediately and restores normal size.
	w.Hide()
	if w.State() != platform.WindowStateNormal {
		t.Fatalf("after Hide from FullScreen, State() = %v, want Normal", w.State())
	}
	if sw, sh, _ := w.Size(); sw != 640 || sh != 480 {
		t.Fatalf("after Hide from FullScreen, Size() = %vx%v, want 640x480", sw, sh)
	}

	// Simulate unmapSync completion then Activate -> remaps as Normal (no set_fullscreen/set_maximized).
	if w.unmapSync != 0 {
		mc.emit(w.unmapSync, 0)
	}
	mc.takeCalls()
	w.Activate()
	calls = mc.takeCalls()
	if slices.ContainsFunc(calls, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && (c.op == 9 || c.op == 11)
	}) {
		t.Fatalf("remap after FullScreen Hide unexpectedly requested state: %+v", calls)
	}

	// 2. wm_capabilities disables unsupported requests; tiled SetSize emits no Resized.
	pw2, err := p.NewWindow(platform.WindowOptions{
		Title: "caps-tiled", Width: 640, Height: 480, Resizable: true,
	}, &geomHandlerRecorder{})
	if err != nil {
		t.Fatal(err)
	}
	w2 := pw2.(*window)
	h2 := w2.handler.(*geomHandlerRecorder)
	emitToplevelCaps(mc, w2)                                  // empty capabilities -> nothing supported
	emitToplevelConfigure(mc, w2, 2, 640, 800, 4, 5, 6, 7, 8) // all 4 tiled edges
	mc.takeCalls()
	w2.SetMaximized(true)
	w2.ToggleMaximize()
	w2.SetFullScreen(true)
	w2.Minimize()
	w2.pressSeat, w2.pressSerial = 9, 10
	w2.TitleBarGesture(platform.TitleBarSecondaryClick, 10, 10)
	if got := mc.takeCalls(); len(got) != 0 {
		t.Fatalf("disallowed capabilities still sent requests: %+v", got)
	}
	resizesBefore := len(h2.resizes)
	w2.SetSize(400, 300)
	if len(h2.resizes) != resizesBefore {
		t.Fatalf("tiled SetSize emitted Resized: %+v", h2.resizes)
	}

	// 3. Hide from Maximized preserves Maximized and re-sends set_maximized on remap.
	pw3, err := p.NewWindow(platform.WindowOptions{
		Title: "hide-max", Width: 600, Height: 400, Resizable: true,
		State: platform.WindowStateMaximized,
	}, &geomHandlerRecorder{})
	if err != nil {
		t.Fatal(err)
	}
	w3 := pw3.(*window)
	calls3 := mc.takeCalls()
	if !slices.ContainsFunc(calls3, func(c geomMockCall) bool { return c.iface == "xdg_toplevel" && c.op == 9 }) {
		t.Fatalf("initial Maximized missing set_maximized: %+v", calls3)
	}
	emitToplevelConfigure(mc, w3, 3, 1280, 800, 1, 4)
	if w3.State() != platform.WindowStateMaximized {
		t.Fatalf("initial State() = %v, want Maximized", w3.State())
	}
	w3.Hide()
	if w3.State() != platform.WindowStateMaximized {
		t.Fatalf("Hide from Maximized mutated State() to %v", w3.State())
	}
	if w3.unmapSync != 0 {
		mc.emit(w3.unmapSync, 0)
	}
	mc.takeCalls()
	w3.Activate()
	calls3 = mc.takeCalls()
	if !slices.ContainsFunc(calls3, func(c geomMockCall) bool { return c.iface == "xdg_toplevel" && c.op == 9 }) {
		t.Fatalf("remap after Hide from Maximized did not resend set_maximized: %+v", calls3)
	}

	// 4. Rejected runtime SetFullScreen on FixedSize restores fixed min/max + wl_surface.commit after bounded timeout.
	pw4, err := p.NewWindow(platform.WindowOptions{
		Title: "fs-reject", Width: 500, Height: 300, Resizable: false,
	}, &geomHandlerRecorder{})
	if err != nil {
		t.Fatal(err)
	}
	w4 := pw4.(*window)
	emitToplevelConfigure(mc, w4, 1, 500, 300, 4)
	presentMockFrame(t, w4)
	// Repeated reconcileSizeLimits(false) with unchanged fixed dimensions does not spam set_max_size.
	mc.takeCalls()
	w4.reconcileSizeLimits(false)
	if dup := mc.takeCalls(); slices.ContainsFunc(dup, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 7
	}) {
		t.Fatalf("unchanged fixed-size reconcileSizeLimits() emitted redundant set_max_size: %+v", dup)
	}
	mc.takeCalls()
	w4.SetFullScreen(true)
	if w4.fs.phase != wlFSEnterSent || !w4.fs.limitsRelaxed || w4.fs.deadline.IsZero() {
		t.Fatalf("expected wlFSEnterSent with relaxed limits and bounded deadline, got %+v", w4.fs)
	}
	if due := w4.nextFrame(); due.IsZero() || !due.Equal(w4.fs.deadline) {
		t.Fatalf("nextFrame() = %v, want fullscreen deadline %v", due, w4.fs.deadline)
	}
	// An unrelated configure before timeout completes does not drop limit relaxation early.
	emitToplevelConfigure(mc, w4, 2, 500, 300, 4)
	if !w4.fs.limitsRelaxed {
		t.Fatal("stale non-fullscreen configure cleared fs.limitsRelaxed before timeout")
	}
	// Before deadline passes, tick does not restore limits yet.
	w4.tick(w4.fs.deadline.Add(-time.Millisecond))
	if !w4.fs.limitsRelaxed {
		t.Fatal("fullscreen timeout expired prematurely")
	}
	mc.takeCalls()
	w4.tick(w4.fs.deadline)
	if !w4.fs.deadline.IsZero() || w4.fs.limitsRelaxed || w4.fs.phase != wlFSEnterSent {
		t.Fatalf("fullscreen timeout state unexpected: %+v", w4.fs)
	}
	calls4 := mc.takeCalls()
	idxRestoreMax := slices.IndexFunc(calls4, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 7 && slices.Equal(c.args, []int32{500, 300})
	})
	idxRestoreCommit := slices.IndexFunc(calls4, func(c geomMockCall) bool {
		return c.iface == "wl_surface" && c.op == 6
	})
	if idxRestoreMax < 0 || idxRestoreCommit <= idxRestoreMax {
		t.Fatalf("rejected fullscreen did not restore set_max_size(500,300) followed by wl_surface.commit: %+v", calls4)
	}
	// Timeout ended enter debouncing so SetFullScreen(true) can re-attempt, and SetFullScreen(false) still sends unset_fullscreen.
	mc.takeCalls()
	w4.SetFullScreen(false)
	if got := mc.takeCalls(); !slices.ContainsFunc(got, func(c geomMockCall) bool { return c.iface == "xdg_toplevel" && c.op == 12 }) {
		t.Fatalf("SetFullScreen(false) after fullscreen timeout omitted unset_fullscreen: %+v", got)
	}
	// When fullscreen timeout expires while a frame is in flight, pure limit commit defers to CompletePresent.
	w4.SetFullScreen(true)
	pf4 := w4.PreparePresent()
	mc.takeCalls()
	w4.tick(w4.fs.deadline)
	if w4.fs.limitsRelaxed || w4.desiredLimits() == w4.sentLimits || w4.sentLimits != w4.committedLimits {
		t.Fatalf("expected Strategy I deferred limit write after timeout during in-flight present: fs=%+v desired=%+v sent=%+v committed=%+v",
			w4.fs, w4.desiredLimits(), w4.sentLimits, w4.committedLimits)
	}
	if got := mc.takeCalls(); slices.ContainsFunc(got, func(c geomMockCall) bool {
		return (c.iface == "xdg_toplevel" && (c.op == 7 || c.op == 8)) || (c.iface == "wl_surface" && c.op == 6)
	}) {
		t.Fatalf("fullscreen timeout wrote protocol/commit while present in flight: %+v", got)
	}
	w4.CompletePresent(pf4, false)
	if w4.sentLimits != w4.committedLimits {
		t.Fatalf("CompletePresent did not flush deferred limits: sent=%+v committed=%+v", w4.sentLimits, w4.committedLimits)
	}
	if got := mc.takeCalls(); !slices.ContainsFunc(got, func(c geomMockCall) bool { return c.iface == "wl_surface" && c.op == 6 }) {
		t.Fatalf("CompletePresent did not emit wl_surface.commit for deferred limits: %+v", got)
	}

	// 5. No-geometry configure on idle window acks + commits immediately without starving SetFullScreen.
	// Also test MinWidth/MinHeight-only window clears min limits with commit before set_fullscreen(null).
	pw5, err := p.NewWindow(platform.WindowOptions{
		Title: "idle-minonly", Width: 600, Height: 400,
		MinWidth: 300, MinHeight: 200, Resizable: true,
	}, &geomHandlerRecorder{})
	if err != nil {
		t.Fatal(err)
	}
	w5 := pw5.(*window)
	emitToplevelConfigure(mc, w5, 10, 600, 400, 4) // initial configure (acked immediately)
	presentMockFrame(t, w5)
	mc.takeCalls()
	// Activation-only configure (same size 600x400, no chrome change) while idle -> ack + commit immediately.
	emitToplevelConfigure(mc, w5, 11, 600, 400)
	if w5.hasPendingAck() {
		t.Fatal("no-geometry configure left pending ack on idle window")
	}
	calls5 := mc.takeCalls()
	idxAck5 := slices.IndexFunc(calls5, func(c geomMockCall) bool {
		return c.iface == "xdg_surface" && c.op == 4 && slices.Equal(c.args, []int32{11})
	})
	idxCom5 := slices.IndexFunc(calls5, func(c geomMockCall) bool {
		return c.iface == "wl_surface" && c.op == 6
	})
	if idxAck5 < 0 || idxCom5 <= idxAck5 {
		t.Fatalf("idle no-geometry configure did not ack_configure(11) + commit: %+v", calls5)
	}
	// Directly calling SetFullScreen(true) on min-only window must send set_min_size(0,0) -> commit -> set_fullscreen(null).
	w5.SetFullScreen(true)
	calls5 = mc.takeCalls()
	iMin0 := slices.IndexFunc(calls5, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 8 && slices.Equal(c.args, []int32{0, 0})
	})
	iCom5 := slices.IndexFunc(calls5, func(c geomMockCall) bool {
		return c.iface == "wl_surface" && c.op == 6
	})
	iFS5 := slices.IndexFunc(calls5, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 11
	})
	if iMin0 < 0 || iCom5 <= iMin0 || iFS5 <= iCom5 {
		t.Fatalf("min-only SetFullScreen did not send set_min_size(0,0)->commit->set_fullscreen: %+v", calls5)
	}
	// Transitional flip-flop SetFullScreen(true)->SetFullScreen(false) before configure sends unset_fullscreen + restores min limits!
	w5.SetFullScreen(false)
	calls5 = mc.takeCalls()
	if !slices.ContainsFunc(calls5, func(c geomMockCall) bool { return c.iface == "xdg_toplevel" && c.op == 12 }) ||
		!slices.ContainsFunc(calls5, func(c geomMockCall) bool {
			return c.iface == "xdg_toplevel" && c.op == 8 && slices.Equal(c.args, []int32{300, 200})
		}) ||
		!slices.ContainsFunc(calls5, func(c geomMockCall) bool { return c.iface == "wl_surface" && c.op == 6 }) {
		t.Fatalf("transitional SetFullScreen(false) did not send unset_fullscreen + min restore + commit: %+v", calls5)
	}
	// P1-1: out-of-order confirm for the stale SetFullScreen(true) does NOT clear wlFSExitSent;
	// subsequent SetFullScreen(true) re-sends set_fullscreen.
	emitToplevelConfigure(mc, w5, 12, 1280, 800, 2, 4)
	if w5.fs.phase != wlFSExitSent || !w5.current.fullscreen {
		t.Fatalf("stale confirm(fullscreen) cleared fs.phase=%v fullscreen=%v", w5.fs.phase, w5.current.fullscreen)
	}
	mc.takeCalls()
	w5.SetFullScreen(true)
	if w5.fs.phase != wlFSEnterQueued {
		t.Fatalf("SetFullScreen(true) with unpresented configure 12 did not queue wlFSEnterQueued: fs=%+v", w5.fs)
	}
	presentMockFrame(t, w5)
	calls5 = mc.takeCalls()
	if !slices.ContainsFunc(calls5, func(c geomMockCall) bool { return c.iface == "xdg_toplevel" && c.op == 11 }) ||
		w5.fs.phase != wlFSEnterSent || !w5.fs.limitsRelaxed {
		t.Fatalf("CompletePresent after queued SetFullScreen(true) did not send set_fullscreen: fs=%+v calls=%+v",
			w5.fs, calls5)
	}
	// Stale Normal configure while wlFSEnterSent must keep limitsRelaxed until FS confirms.
	emitToplevelConfigure(mc, w5, 13, 600, 400, 4)
	if !w5.fs.limitsRelaxed || w5.fs.phase != wlFSEnterSent {
		t.Fatalf("stale Normal configure dropped relaxed limits while wlFSEnterSent: fs=%+v", w5.fs)
	}
	// Confirm fullscreen entry cleanly (wlFSIdle), then flip SetFullScreen(false)->SetFullScreen(true).
	emitToplevelConfigure(mc, w5, 14, 1280, 800, 2, 4)
	if w5.fs.phase != wlFSIdle {
		t.Fatalf("confirmed FullScreen left fs.phase=%v", w5.fs.phase)
	}
	mc.takeCalls()
	w5.SetFullScreen(false)
	w5.SetFullScreen(true)
	calls5 = mc.takeCalls()
	iUnFS := slices.IndexFunc(calls5, func(c geomMockCall) bool { return c.iface == "xdg_toplevel" && c.op == 12 })
	iReFS := slices.IndexFunc(calls5, func(c geomMockCall) bool { return c.iface == "xdg_toplevel" && c.op == 11 })
	if iUnFS < 0 || iReFS <= iUnFS {
		t.Fatalf("fullscreen flip-flop did not send unset_fullscreen then set_fullscreen: %+v", calls5)
	}
	w5.SetFullScreen(false)
	emitToplevelConfigure(mc, w5, 15, 600, 400, 4)
	presentMockFrame(t, w5)

	// P1-2: geometry configure sets pendingBufferSeq; a follow-up matching configure (17)
	// before a new matching buffer is presented does NOT reuse old 600x400 buffer.
	emitToplevelConfigure(mc, w5, 16, 700, 460, 4)
	mc.takeCalls()
	emitToplevelConfigure(mc, w5, 17, 700, 460)
	if !w5.hasPendingAck() || w5.pendingBufferSeq == 0 {
		t.Fatalf("follow-up configure after geometry change dropped buffer wait: pendingAck=%v pendingBufSeq=%d",
			w5.hasPendingAck(), w5.pendingBufferSeq)
	}
	if calls := mc.takeCalls(); slices.ContainsFunc(calls, func(c geomMockCall) bool { return c.iface == "wl_surface" && c.op == 6 }) {
		t.Fatalf("bufferless configure prematurely committed before geometry frame presented: %+v", calls)
	}
	presentMockFrame(t, w5)
	if w5.hasPendingAck() || w5.pendingBufferSeq != 0 {
		t.Fatalf("CompletePresent(17) did not clear pending flags: pendingAck=%v pendingBufSeq=%d",
			w5.hasPendingAck(), w5.pendingBufferSeq)
	}

	// P1-2: geometry configure -> PreparePresent(18) -> bufferless configure(19) while present is in flight ->
	// CompletePresent(18) updates committedFrame to 720x480 and flushes ack(19)+commit.
	emitToplevelConfigure(mc, w5, 18, 720, 480, 4)
	pf18 := w5.PreparePresent()
	mc.takeCalls()
	emitToplevelConfigure(mc, w5, 19, 720, 480)
	if !w5.hasPendingAck() || w5.pendingBufferSeq == 0 {
		t.Fatalf("bufferless configure during geometry present: pendingAck=%v pendingBufSeq=%d",
			w5.hasPendingAck(), w5.pendingBufferSeq)
	}
	pf18.BeforePresent()
	w5.CompletePresent(pf18, true)
	if w5.hasPendingAck() || w5.pendingBufferSeq != 0 {
		t.Fatalf("CompletePresent(18) did not flush 19: pendingAck=%v pendingBufSeq=%d",
			w5.hasPendingAck(), w5.pendingBufferSeq)
	}
	calls5 = mc.takeCalls()
	if !slices.ContainsFunc(calls5, func(c geomMockCall) bool {
		return c.iface == "xdg_surface" && c.op == 4 && slices.Equal(c.args, []int32{19})
	}) || !slices.ContainsFunc(calls5, func(c geomMockCall) bool { return c.iface == "wl_surface" && c.op == 6 }) {
		t.Fatalf("CompletePresent(18) did not flush ack(19)+commit: %+v", calls5)
	}

	// Idle bufferless configure during in-flight present flushes cleanly in CompletePresent.
	pfNoBuf := w5.PreparePresent()
	mc.takeCalls()
	emitToplevelConfigure(mc, w5, 20, 720, 480)
	if !w5.hasPendingAck() {
		t.Fatal("no-geometry configure during present did not leave pending ack")
	}
	w5.CompletePresent(pfNoBuf, true)
	if w5.hasPendingAck() || w5.pendingBufferSeq != 0 {
		t.Fatalf("CompletePresent did not flush configure 20: pendingAck=%v pendingBufSeq=%d",
			w5.hasPendingAck(), w5.pendingBufferSeq)
	}
	calls5 = mc.takeCalls()
	if !slices.ContainsFunc(calls5, func(c geomMockCall) bool {
		return c.iface == "xdg_surface" && c.op == 4 && slices.Equal(c.args, []int32{20})
	}) || !slices.ContainsFunc(calls5, func(c geomMockCall) bool { return c.iface == "wl_surface" && c.op == 6 }) {
		t.Fatalf("CompletePresent did not flush deferred no-buffer ack+commit: %+v", calls5)
	}

	// 6. Transitional SetMaximized flip-flops & Dialog/Utility maximize blocking.
	mc.takeCalls()
	w5.SetMaximized(true)
	w5.SetMaximized(false)
	calls5 = mc.takeCalls()
	iMax := slices.IndexFunc(calls5, func(c geomMockCall) bool { return c.iface == "xdg_toplevel" && c.op == 9 })
	iUnMax := slices.IndexFunc(calls5, func(c geomMockCall) bool { return c.iface == "xdg_toplevel" && c.op == 10 })
	if iMax < 0 || iUnMax <= iMax {
		t.Fatalf("SetMaximized(true)->(false) before configure failed: %+v", calls5)
	}
	// Settle the transitional SetMaximized(false), then enter a settled Maximized state.
	emitToplevelConfigure(mc, w5, 21, 720, 480, 4)
	w5.SetMaximized(true)
	emitToplevelConfigure(mc, w5, 22, 1280, 800, 1, 4) // actually maximized
	mc.takeCalls()
	w5.SetMaximized(false)
	w5.SetMaximized(true)
	calls5 = mc.takeCalls()
	iUnMax2 := slices.IndexFunc(calls5, func(c geomMockCall) bool { return c.iface == "xdg_toplevel" && c.op == 10 })
	iReMax2 := slices.IndexFunc(calls5, func(c geomMockCall) bool { return c.iface == "xdg_toplevel" && c.op == 9 })
	if iUnMax2 < 0 || iReMax2 <= iUnMax2 {
		t.Fatalf("Maximized flip-flop SetMaximized(false)->(true) failed: %+v", calls5)
	}
	pwDlg, err := p.NewWindow(platform.WindowOptions{
		Title: "dlg", Width: 300, Height: 200, Resizable: true, Kind: platform.WindowKindDialog,
	}, &geomHandlerRecorder{})
	if err != nil {
		t.Fatal(err)
	}
	wDlg := pwDlg.(*window)
	mc.takeCalls()
	wDlg.SetMaximized(true)
	wDlg.ToggleMaximize()
	if got := mc.takeCalls(); len(got) != 0 {
		t.Fatalf("Dialog allowed maximize/ToggleMaximize: %+v", got)
	}

	// 7. Hide while Maximized with ONLY queued wlFSEnterQueued preserves Maximized.
	// Contrast: Hide with on-wire wlFSEnterSent emits unset_fullscreen and reverts to Normal.
	pw6, err := p.NewWindow(platform.WindowOptions{
		Title: "queued-fs-hide", Width: 600, Height: 400, MinWidth: 200, MaxWidth: 900,
		Resizable: true, State: platform.WindowStateMaximized,
	}, &geomHandlerRecorder{})
	if err != nil {
		t.Fatal(err)
	}
	w6 := pw6.(*window)
	emitToplevelConfigure(mc, w6, 20, 1280, 800, 1, 4)
	presentMockFrame(t, w6)
	pf6 := w6.PreparePresent()
	mc.takeCalls()
	w6.SetFullScreen(true) // queued (wlFSEnterQueued), NOT sent on wire
	w6.Hide()
	calls6 := mc.takeCalls()
	if w6.State() != platform.WindowStateMaximized || w6.fs.phase != wlFSIdle || w6.fs.limitsRelaxed {
		t.Fatalf("Hide with queued-only fullscreen mutated state=%v fs=%+v", w6.State(), w6.fs)
	}
	if slices.ContainsFunc(calls6, func(c geomMockCall) bool { return c.iface == "xdg_toplevel" && (c.op == 10 || c.op == 12) }) {
		t.Fatalf("Hide with queued-only fullscreen sent unset_maximized/unset_fullscreen: %+v", calls6)
	}
	w6.CompletePresent(pf6, true)
	if w6.unmapSync != 0 {
		mc.emit(w6.unmapSync, 0)
	}
	mc.takeCalls()
	w6.Activate()
	if got := mc.takeCalls(); !slices.ContainsFunc(got, func(c geomMockCall) bool { return c.iface == "xdg_toplevel" && c.op == 9 }) {
		t.Fatalf("remap after Hide with queued fullscreen lost Maximized: %+v", got)
	}

	emitToplevelConfigure(mc, w6, 21, 1280, 800, 1, 4)
	presentMockFrame(t, w6)
	mc.takeCalls()
	w6.SetFullScreen(true) // sent on wire immediately (wlFSEnterSent), before configure confirms
	w6.Hide()
	calls6 = mc.takeCalls()
	if w6.State() != platform.WindowStateNormal {
		t.Fatalf("Hide with on-wire wlFSEnterSent did not revert State to Normal, got %v", w6.State())
	}
	if !slices.ContainsFunc(calls6, func(c geomMockCall) bool { return c.iface == "xdg_toplevel" && c.op == 12 }) {
		t.Fatalf("Hide with on-wire wlFSEnterSent did not send unset_fullscreen: %+v", calls6)
	}
}

func TestWaylandGeometryRound2Fixes(t *testing.T) {
	// 1. FixedSize FullScreen -> false -> true -> stale confirm(Normal) -> confirm(FullScreen)
	// must NOT clear fs.limitsRelaxed or wlFSEnterSent until FullScreen is confirmed.
	mc := newGeomMockClient()
	p := newGeomMockPlatform(mc, true) // SSD
	pwFix, err := p.NewWindow(platform.WindowOptions{
		Title: "fix-r2", Width: 500, Height: 400, Resizable: false, State: platform.WindowStateFullScreen,
	}, &geomHandlerRecorder{})
	if err != nil {
		t.Fatal(err)
	}
	wFix := pwFix.(*window)
	emitToplevelConfigure(mc, wFix, 1, 1280, 800, 2, 4)
	if !wFix.current.fullscreen || wFix.fs.limitsRelaxed || wFix.fs.phase != wlFSIdle {
		t.Fatalf("initial FixedSize FullScreen settle unexpected: current.fs=%v fs=%+v",
			wFix.current.fullscreen, wFix.fs)
	}
	wFix.SetFullScreen(false)
	wFix.SetFullScreen(true)
	if wFix.fs.phase != wlFSEnterSent {
		t.Fatalf("fs.phase after false->true = %v, want wlFSEnterSent", wFix.fs.phase)
	}
	mc.takeCalls()
	emitToplevelConfigure(mc, wFix, 2, 500, 400, 4) // stale Normal configure for intermediate false
	if wFix.fs.phase != wlFSEnterSent || !wFix.fs.limitsRelaxed {
		t.Fatalf("stale Normal configure broke pending wlFSEnterSent: fs=%+v", wFix.fs)
	}
	if calls := mc.takeCalls(); slices.ContainsFunc(calls, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 8 && slices.Equal(c.args, []int32{500, 400})
	}) {
		t.Fatalf("stale Normal configure prematurely restored FixedSize limits while wlFSEnterSent: %+v", calls)
	}
	emitToplevelConfigure(mc, wFix, 3, 1280, 800, 2, 4)
	if wFix.fs.phase != wlFSIdle || wFix.State() != platform.WindowStateFullScreen || wFix.fs.limitsRelaxed {
		t.Fatalf("final FullScreen settle failed: fs=%+v state=%v", wFix.fs, wFix.State())
	}

	// 2. SetMaximized out-of-order confirm protection:
	// Normal -> SetMaximized(true) -> SetMaximized(false) -> stale confirm(Maximized) -> SetMaximized(true).
	pwMax, err := p.NewWindow(platform.WindowOptions{
		Title: "max-r2", Width: 600, Height: 400, Resizable: true,
	}, &geomHandlerRecorder{})
	if err != nil {
		t.Fatal(err)
	}
	wMax := pwMax.(*window)
	emitToplevelConfigure(mc, wMax, 1, 600, 400, 4)
	wMax.SetMaximized(true)
	wMax.SetMaximized(false)
	emitToplevelConfigure(mc, wMax, 2, 1280, 800, 1, 4) // stale Maximized configure
	if wMax.maxIntent != wlMaxSentExit || !wMax.current.maximized {
		t.Fatalf("stale confirm(Maximized) cleared maxIntent=%v maximized=%v", wMax.maxIntent, wMax.current.maximized)
	}
	mc.takeCalls()
	wMax.SetMaximized(true)
	callsMax := mc.takeCalls()
	if !slices.ContainsFunc(callsMax, func(c geomMockCall) bool { return c.iface == "xdg_toplevel" && c.op == 9 }) ||
		wMax.maxIntent != wlMaxSentEnter {
		t.Fatalf("SetMaximized(true) after stale confirm did not re-send set_maximized: intent=%v calls=%+v",
			wMax.maxIntent, callsMax)
	}

	// 3. SSD same-size Maximized & FullScreen enter/exit (no geometry or chrome change)
	// must ack_configure + commit immediately instead of leaving pending ack stranded.
	pwSSD, err := p.NewWindow(platform.WindowOptions{
		Title: "ssd-same", Width: 1280, Height: 800, MinWidth: 300, MaxWidth: 900, Resizable: true,
	}, &geomHandlerRecorder{})
	if err != nil {
		t.Fatal(err)
	}
	wSSD := pwSSD.(*window)
	emitToplevelConfigure(mc, wSSD, 1, 1280, 800, 4)
	presentMockFrame(t, wSSD)

	mc.takeCalls()
	wSSD.SetMaximized(true)
	emitToplevelConfigure(mc, wSSD, 2, 1280, 800, 1, 4) // same size -> reuse buffer
	callsSSD := mc.takeCalls()
	if wSSD.hasPendingAck() || wSSD.pendingBufferSeq != 0 {
		t.Fatalf("SSD same-size Maximized left pendingAck=%v pendingBufSeq=%d", wSSD.hasPendingAck(), wSSD.pendingBufferSeq)
	}
	if !slices.ContainsFunc(callsSSD, func(c geomMockCall) bool {
		return c.iface == "xdg_surface" && c.op == 4 && slices.Equal(c.args, []int32{2})
	}) || !slices.ContainsFunc(callsSSD, func(c geomMockCall) bool { return c.iface == "wl_surface" && c.op == 6 }) {
		t.Fatalf("SSD same-size Maximized did not ack+commit immediately: %+v", callsSSD)
	}

	wSSD.SetFullScreen(true)
	emitToplevelConfigure(mc, wSSD, 3, 1280, 800, 2, 4) // same size FS
	mc.takeCalls()
	wSSD.SetFullScreen(false)
	emitToplevelConfigure(mc, wSSD, 4, 1280, 800, 4) // same size FS exit restores limits immediately
	callsSSD = mc.takeCalls()
	if wSSD.hasPendingAck() || wSSD.sentLimits != wSSD.committedLimits || wSSD.fs.limitsRelaxed {
		t.Fatalf("SSD same-size FS exit left pendingAck=%v limitsSynced=%v fs=%+v",
			wSSD.hasPendingAck(), wSSD.sentLimits == wSSD.committedLimits, wSSD.fs)
	}
	if !slices.ContainsFunc(callsSSD, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 7 && slices.Equal(c.args, []int32{900, 0})
	}) || !slices.ContainsFunc(callsSSD, func(c geomMockCall) bool {
		return c.iface == "xdg_surface" && c.op == 4 && slices.Equal(c.args, []int32{4})
	}) || !slices.ContainsFunc(callsSSD, func(c geomMockCall) bool { return c.iface == "wl_surface" && c.op == 6 }) {
		t.Fatalf("SSD same-size FS exit did not restore limits + ack + commit immediately: %+v", callsSSD)
	}

	// 4. Hide() during in-flight present (unmapDeferred=true) defers incoming sealed configure
	// while hidden and replays it on Activate() before VisibilityChanged(true).
	hHide := &geomHandlerRecorder{}
	pwHide, err := p.NewWindow(platform.WindowOptions{
		Title: "hide-def", Width: 600, Height: 400, Resizable: true,
	}, hHide)
	if err != nil {
		t.Fatal(err)
	}
	wHide := pwHide.(*window)
	emitToplevelConfigure(mc, wHide, 10, 600, 400, 4)
	presentMockFrame(t, wHide)
	pfHide := wHide.PreparePresent() // inFlightPresents == 1
	wHide.Hide()
	if !wHide.hidden || !wHide.unmapDeferred {
		t.Fatalf("Hide during present: hidden=%v unmapDeferred=%v", wHide.hidden, wHide.unmapDeferred)
	}
	stateBefore := hHide.stateChanges
	resizesBefore := len(hHide.resizes)

	mc.takeCalls()
	emitToplevelConfigure(mc, wHide, 99, 900, 620, 1, 4) // Maximized 900x620 while unmapDeferred
	if !wHide.deferred.hasSerial || wHide.deferred.serial != 99 {
		t.Fatalf("configure during unmapDeferred not deferred: deferred=%+v", wHide.deferred)
	}
	if wHide.State() != platform.WindowStateNormal || hHide.stateChanges != stateBefore || len(hHide.resizes) != resizesBefore {
		t.Fatalf("hidden configure mutated state=%v stateChanges=%d resizes=%d",
			wHide.State(), hHide.stateChanges, len(hHide.resizes))
	}

	hHide.events = nil
	wHide.Activate()
	wHide.CompletePresent(pfHide, true) // finishes old frame after Activate canceled unmapDeferred
	if wHide.deferred.hasSerial || wHide.unmapDeferred {
		t.Fatalf("Activate left deferred flags set: deferred=%+v unmapDeferred=%v",
			wHide.deferred, wHide.unmapDeferred)
	}
	lw, lh, _ := wHide.Size()
	if wHide.State() != platform.WindowStateMaximized || lw != 900 || lh != 620 {
		t.Fatalf("Activate replay failed: state=%v size=%vx%v", wHide.State(), lw, lh)
	}
	iState := slices.Index(hHide.events, "state")
	iResize := slices.Index(hHide.events, "resize")
	iVis := slices.Index(hHide.events, "vis:true")
	if iState < 0 || iResize < 0 || iVis <= iState || iVis <= iResize {
		t.Fatalf("Activate replay event order = %v, want state & resize before vis:true", hHide.events)
	}

	// Contrast: if unmap completes (performUnmap), deferred configure is cleared and unmapSync configures are dropped.
	pfDrop := wHide.PreparePresent()
	wHide.Hide()
	emitToplevelConfigure(mc, wHide, 100, 1000, 700, 4)
	if !wHide.deferred.hasSerial {
		t.Fatal("expected deferred configure before CompletePresent unmaps")
	}
	wHide.CompletePresent(pfDrop, true) // triggers performUnmap -> sets unmapSync != 0, clears deferred
	if wHide.deferred.hasSerial || wHide.unmapSync == 0 {
		t.Fatalf("performUnmap: deferred=%+v unmapSync=%d", wHide.deferred, wHide.unmapSync)
	}
	emitToplevelConfigure(mc, wHide, 101, 1000, 700, 4)
	if wHide.deferred.hasSerial {
		t.Fatal("configure during unmapSync != 0 was unexpectedly deferred instead of dropped")
	}
}

func TestWaylandGeometryHardenedStateMachine(t *testing.T) {
	mc := newGeomMockClient()
	p := newGeomMockPlatform(mc, true) // SSD

	// 1. Old buffer size mismatch refuses bufferless ACK on new configure even if a repeat configure preserves that size.
	pw, err := p.NewWindow(platform.WindowOptions{
		Title: "buf-gate", Width: 600, Height: 400, MinWidth: 200, MaxWidth: 900, Resizable: true,
	}, &geomHandlerRecorder{})
	if err != nil {
		t.Fatal(err)
	}
	w := pw.(*window)
	emitToplevelConfigure(mc, w, 1, 600, 400, 4)
	presentMockFrame(t, w) // committedFrame = 600x400
	mc.takeCalls()
	emitToplevelConfigure(mc, w, 2, 750, 500, 4) // new size; old 600x400 buffer invalid
	emitToplevelConfigure(mc, w, 3, 750, 500, 4) // repeated configure with same target size 750x500
	if !w.hasPendingAck() {
		t.Fatal("configure 3 dropped pending ack despite uncommitted 750x500 buffer")
	}
	if calls := mc.takeCalls(); slices.ContainsFunc(calls, func(c geomMockCall) bool {
		return (c.iface == "xdg_surface" && c.op == 4) || (c.iface == "wl_surface" && c.op == 6)
	}) {
		t.Fatalf("mismatched committedFrame emitted bufferless ack/commit: %+v", calls)
	}

	// 2. Retry after BeforePresent already sent ack_configure(3) + CompletePresent(false) must NOT re-send it,
	// and succeeding retry f2 settles pending ack + unconsumed flag so pure limit commits work again.
	f1 := w.PreparePresent()
	f1.BeforePresent() // sends ack_configure(3)
	mc.takeCalls()
	w.CompletePresent(f1, false)
	if !w.hasPendingAck() || !w.hasUnconsumedAck() || w.committedFrame.valid {
		t.Fatalf("failed post-BeforePresent did not keep pending/unconsumed state or invalidate committedFrame: pending=%v unconsumed=%v valid=%v",
			w.hasPendingAck(), w.hasUnconsumedAck(), w.committedFrame.valid)
	}
	f2 := w.PreparePresent()
	mc.takeCalls()
	f2.BeforePresent()
	if dupAck := mc.takeCalls(); slices.ContainsFunc(dupAck, func(c geomMockCall) bool {
		return c.iface == "xdg_surface" && c.op == 4
	}) {
		t.Fatalf("retry BeforePresent re-sent ack_configure for already-acked serial 3: %+v", dupAck)
	}
	w.CompletePresent(f2, true)
	if w.hasPendingAck() || w.hasUnconsumedAck() || !w.committedFrame.valid {
		t.Fatalf("successful retry did not settle ack state: pending=%v unconsumed=%v valid=%v",
			w.hasPendingAck(), w.hasUnconsumedAck(), w.committedFrame.valid)
	}

	// 3. Stale frame completing out-of-order (or across roleGen) does not regress committedFrame or limits.
	fOld := w.PreparePresent() // 750x500, frameGen N
	fOld.BeforePresent()
	emitToplevelConfigure(mc, w, 4, 820, 540, 4)
	fNew := w.PreparePresent() // 820x540, frameGen N+1
	fNew.BeforePresent()
	w.CompletePresent(fNew, true)
	w.CompletePresent(fOld, true) // older frame finishes last!
	if w.committedFrame.width != 820 || w.committedFrame.height != 540 {
		t.Fatalf("out-of-order CompletePresent regressed committedFrame to %dx%d", w.committedFrame.width, w.committedFrame.height)
	}
	if w.hasPendingAck() {
		t.Fatal("out-of-order old CompletePresent corrupted settledSeq for configure 4")
	}

	// 4. Partial xdg_toplevel.configure (unsealed) during unmapDeferred must NOT replay as deferred on Activate().
	hDef := &geomHandlerRecorder{}
	pwDef, err := p.NewWindow(platform.WindowOptions{
		Title: "partial-def", Width: 600, Height: 400, Resizable: true,
	}, hDef)
	if err != nil {
		t.Fatal(err)
	}
	wDef := pwDef.(*window)
	emitToplevelConfigure(mc, wDef, 1, 600, 400, 4)
	presentMockFrame(t, wDef)
	pfPartial := wDef.PreparePresent()
	wDef.Hide()
	// Emit xdg_toplevel.configure(950, 620, [maximized, activated]) WITHOUT sealing xdg_surface.configure.
	type wlArr struct {
		size, alloc uintptr
		data        *uint32
	}
	states := []uint32{1, 4}
	arr := wlArr{size: uintptr(len(states) * 4), alloc: uintptr(len(states) * 4), data: &states[0]}
	mc.emit(wDef.top, 0, 950, 620, uintptr(unsafe.Pointer(&arr)))
	wDef.Activate()
	wDef.CompletePresent(pfPartial, true)
	if lw, lh, _ := wDef.Size(); lw != 600 || lh != 400 || wDef.State() != platform.WindowStateNormal {
		t.Fatalf("unsealed staged configure leaked during Hide/Activate: size=%vx%v state=%v", lw, lh, wDef.State())
	}

	// 5. Partial tiling (1..3 edges) keeps State() == Normal, ignores SetSize, and preserves NormalSize.
	hTile := &geomHandlerRecorder{}
	pwTile, err := p.NewWindow(platform.WindowOptions{
		Title: "partial-tile", Width: 620, Height: 410, Resizable: true,
	}, hTile)
	if err != nil {
		t.Fatal(err)
	}
	wTile := pwTile.(*window)
	emitToplevelConfigure(mc, wTile, 1, 620, 410, 4)
	// Tile on Left + Top (states 5, 7) with compositor-assigned size 640x800.
	emitToplevelConfigure(mc, wTile, 2, 640, 800, 4, 5, 7)
	if wTile.State() != platform.WindowStateNormal {
		t.Fatalf("partially tiled State() = %v, want Normal", wTile.State())
	}
	if nw, nh := wTile.NormalSize(); nw != 620 || nh != 410 {
		t.Fatalf("partially tiled altered NormalSize to %vx%v, want 620x410", nw, nh)
	}
	resBefore := len(hTile.resizes)
	wTile.SetSize(480, 320)
	if len(hTile.resizes) != resBefore || wTile.width != 640 || wTile.height != 800 {
		t.Fatalf("partially tiled SetSize mutated window: resizes %d->%d size %dx%d",
			resBefore, len(hTile.resizes), wTile.width, wTile.height)
	}
	if nw, nh := wTile.NormalSize(); nw != 620 || nh != 410 {
		t.Fatalf("partially tiled SetSize altered NormalSize to %vx%v, want 620x410", nw, nh)
	}
	// Untile with compositor size (0,0) restores preserved NormalSize 620x410.
	emitToplevelConfigure(mc, wTile, 3, 0, 0, 4)
	if lw, lh, _ := wTile.Size(); lw != 620 || lh != 410 {
		t.Fatalf("untiled restore Size() = %vx%v, want 620x410", lw, lh)
	}

	// 6. P1-6: configure_bounds + wm_capabilities sealed by xdg_surface.configure WITHOUT xdg_toplevel.configure
	// (!hasToplevel) must NOT clamp normal window geometry down to bounds; real 0x0 toplevel configure DOES clamp.
	emitToplevelBounds(mc, wTile, 500, 400)
	emitToplevelCaps(mc, wTile, 2, 3)
	mc.emit(wTile.xdg, 0, 4) // sealing ConfigureNotify without xdg_toplevel.configure
	if lw, lh, _ := wTile.Size(); lw != 620 || lh != 410 {
		t.Fatalf("non-toplevel configure clamped size to %vx%v, want 620x410", lw, lh)
	}
	if nw, nh := wTile.NormalSize(); nw != 620 || nh != 410 {
		t.Fatalf("non-toplevel configure altered NormalSize to %vx%v, want 620x410", nw, nh)
	}
	emitToplevelConfigure(mc, wTile, 5, 0, 0, 4) // hasToplevel=true with 0x0 applies configure_bounds
	if lw, lh, _ := wTile.Size(); lw != 500 || lh != 400 {
		t.Fatalf("toplevel 0x0 configure did not apply configure_bounds: size=%vx%v, want 500x400", lw, lh)
	}

	// 7. P1-7 & P1-3: Hidden:true window receiving zxdg_toplevel_decoration_v1.configure(CSD) and wm_capabilities
	// before Activate() retains and applies both at initialCommit(), emitting TitleBarChanged and updated size.
	hHid := &geomHandlerRecorder{}
	pwHid, err := p.NewWindow(platform.WindowOptions{
		Title: "hidden-pre-role", Width: 500, Height: 300, MaxWidth: 700, MaxHeight: 400,
		Resizable: true, Hidden: true, State: platform.WindowStateMaximized,
	}, hHid)
	if err != nil {
		t.Fatal(err)
	}
	wHid := pwHid.(*window)
	if wHid.decoration == 0 {
		t.Fatal("Hidden:true SSD mock platform did not create decoration object")
	}
	// Compositor declares CSD mode (1) and Minimize-only capability (4, omitting Maximize 3) before Activate().
	mc.emit(wHid.decoration, 0, 1)
	emitToplevelCaps(mc, wHid, 4)
	mc.takeCalls()
	wHid.Activate()
	hidCalls := mc.takeCalls()
	if slices.ContainsFunc(hidCalls, func(c geomMockCall) bool { return c.iface == "xdg_toplevel" && c.op == 9 }) {
		t.Fatalf("Hidden pre-role caps without maximize still emitted set_maximized: %+v", hidCalls)
	}
	wantMaxH := int32(400) + int32(platform.LinuxTitleBarStandardHeight)
	if !slices.ContainsFunc(hidCalls, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 7 && len(c.args) == 2 && c.args[0] == 700 && c.args[1] == wantMaxH
	}) {
		t.Fatalf("Hidden pre-role CSD switch did not emit set_max_size(700,%d): %+v", wantMaxH, hidCalls)
	}
	if gotBar := wHid.StandardTitleBarHeight(); gotBar != platform.LinuxTitleBarStandardHeight {
		t.Fatalf("StandardTitleBarHeight() after Hidden CSD = %v, want %v", gotBar, platform.LinuxTitleBarStandardHeight)
	}
	wantSurfH := float32(300) + platform.LinuxTitleBarStandardHeight
	if lw, lh, _ := wHid.Size(); lw != 500 || lh != wantSurfH {
		t.Fatalf("Hidden CSD Size() = %vx%v, want 500x%v", lw, lh, wantSurfH)
	}
	if hHid.titleBarChanges < 1 || len(hHid.resizes) < 1 || hHid.resizes[len(hHid.resizes)-1][1] != wantSurfH {
		t.Fatalf("Hidden CSD initialCommit omitted TitleBarChanged/Resized: titleBar=%d resizes=%+v", hHid.titleBarChanges, hHid.resizes)
	}
	if nw, nh := wHid.NormalSize(); nw != 500 || nh != 300 {
		t.Fatalf("Hidden CSD NormalSize() = %vx%v, want 500x300", nw, nh)
	}
	wHid.Minimize()
	if minCalls := mc.takeCalls(); !slices.ContainsFunc(minCalls, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 13
	}) {
		t.Fatalf("Hidden pre-role minimize cap was dropped: %+v", minCalls)
	}

	// 8. P1-2: Metadata-only xdg_surface.configure while unmapDeferred must preserve prior deferred.hasToplevel.
	pwMeta, err := p.NewWindow(platform.WindowOptions{
		Title: "deferred-meta", Width: 600, Height: 400, Resizable: true,
	}, &geomHandlerRecorder{})
	if err != nil {
		t.Fatal(err)
	}
	wMeta := pwMeta.(*window)
	emitToplevelConfigure(mc, wMeta, 1, 600, 400, 4)
	presentMockFrame(t, wMeta)
	emitToplevelConfigure(mc, wMeta, 2, 1280, 760, 1, 4) // maximized
	presentMockFrame(t, wMeta)
	pfMeta := wMeta.PreparePresent()
	wMeta.Hide() // unmapDeferred == true
	// Deliver unmaximize (0x0, hasToplevel=true), followed by metadata-only configure_bounds + caps + xdg_surface.configure.
	emitToplevelConfigure(mc, wMeta, 3, 0, 0, 4)
	emitToplevelBounds(mc, wMeta, 520, 360)
	emitToplevelCaps(mc, wMeta, 2, 3, 4)
	mc.emit(wMeta.xdg, 0, 4)
	if !wMeta.deferred.hasToplevel || wMeta.deferred.boundsW != 520 || wMeta.deferred.boundsH != 360 || wMeta.deferred.serial != 4 {
		t.Fatalf("metadata-only seal clobbered deferred toplevel: %+v", wMeta.deferred)
	}
	wMeta.Activate()
	wMeta.CompletePresent(pfMeta, true)
	if lw, lh, _ := wMeta.Size(); lw != 520 || lh != 360 || wMeta.State() != platform.WindowStateNormal {
		t.Fatalf("replayed deferred unmaximize+bounds failed: size=%vx%v state=%v", lw, lh, wMeta.State())
	}

	// 9. P1-4: Rapid SetFullScreen true -> false -> true while restored min limits sit unsent/uncommitted
	// in sentLimits must not take the no-commit fast path and leave min limits staged.
	pwFS, err := p.NewWindow(platform.WindowOptions{
		Title: "fs-sent-limits", Width: 600, Height: 400, MinWidth: 300, Resizable: true,
	}, &geomHandlerRecorder{})
	if err != nil {
		t.Fatal(err)
	}
	wFS := pwFS.(*window)
	emitToplevelConfigure(mc, wFS, 1, 600, 400, 4)
	presentMockFrame(t, wFS)
	wFS.SetFullScreen(true)                        // commits set_min_size(0,0), sent=committed={set:true}
	emitToplevelConfigure(mc, wFS, 2, 650, 420, 4) // pending ack -> canCommitPureLimits() == false
	wFS.SetFullScreen(false)                       // queues set_min_size(300,0) in sentLimits without commit
	mc.takeCalls()
	wFS.SetFullScreen(true)
	fsReCalls := mc.takeCalls()
	if slices.ContainsFunc(fsReCalls, func(c geomMockCall) bool { return c.iface == "xdg_toplevel" && c.op == 11 }) {
		t.Fatalf("rapid SetFullScreen(true) bypassed limit reconciliation with dirty sentLimits: %+v", fsReCalls)
	}
	presentMockFrame(t, wFS) // consumes configure 2 -> reconcile fires
	advCalls := mc.takeCalls()
	if !slices.ContainsFunc(advCalls, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 8 && len(c.args) == 2 && c.args[0] == 0 && c.args[1] == 0
	}) || !slices.ContainsFunc(advCalls, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 11
	}) {
		t.Fatalf("reconcile did not clear staged min limits before set_fullscreen: %+v", advCalls)
	}

	// 10. Strategy I under inFlightPresents > 0 + rapid SetFullScreen(false)->(true):
	// queued transitions while a frame is in flight emit NO protocol writes until CompletePresent
	// drains inFlightPresents to 0, then reconcile() keeps limits cleanly aligned and submits atomically.
	fInFlight := wFS.PreparePresent() // captures f.limits={set:true} while inFlightPresents=1
	mc.takeCalls()
	wFS.SetFullScreen(false)
	wFS.SetFullScreen(true)
	if directCalls := mc.takeCalls(); len(directCalls) != 0 {
		t.Fatalf("Strategy I leaked protocol writes while inFlightPresents==1: %+v", directCalls)
	}
	fInFlight.BeforePresent()
	mc.takeCalls()
	wFS.CompletePresent(fInFlight, true)
	if wFS.inFlightPresents != 0 || wFS.sentLimits != wFS.committedLimits || wFS.desiredLimits() != wFS.sentLimits {
		t.Fatalf("CompletePresent reconcile mismatch: inFlight=%d desired=%+v sent=%+v committed=%+v",
			wFS.inFlightPresents, wFS.desiredLimits(), wFS.sentLimits, wFS.committedLimits)
	}

	// 11. Continuous animation with Strategy I 1-frame drain (breaks 1<->2 pipeline starvation):
	// While continuous animation drives RequestFrame() -> tick() -> PreparePresent(), changing
	// window limits/fullscreen during inFlightPresents==1 pauses releasing the next frame instead
	// of letting pipelining oscillate 1<->2 forever, drains to 0 via CompletePresent, reconciles
	// limits + commit + set_fullscreen atomically, and resumes animation frames immediately after.
	frames := 0
	var wAnim *window
	hookAnim := &animFrameHookHandler{
		geomHandlerRecorder: &geomHandlerRecorder{},
		onFrame: func() {
			frames++
			wAnim.RequestFrame()
		},
	}
	pwAnim, err := p.NewWindow(platform.WindowOptions{
		Title: "anim-drain", Width: 500, Height: 350, MinWidth: 250, Resizable: true,
	}, hookAnim)
	if err != nil {
		t.Fatal(err)
	}
	wAnim = pwAnim.(*window)
	emitToplevelConfigure(mc, wAnim, 1, 500, 350, 4)
	presentMockFrame(t, wAnim) // establishes committed frame with MinWidth=250
	wAnim.pacing.done(time.Now())
	wAnim.RequestFrame()

	t0 := time.Now()
	wAnim.tick(t0) // delivers Frame 1 and requests next animation frame
	if frames != 1 {
		t.Fatalf("initial animation tick frames = %d, want 1", frames)
	}
	pfAnim1 := wAnim.PreparePresent() // inFlightPresents == 1
	mc.takeCalls()

	// Mid-animation limit change (SetFullScreen relaxes MinWidth=250 -> 0): Strategy I holds wire writes.
	wAnim.SetFullScreen(true)
	if midCalls := mc.takeCalls(); len(midCalls) != 0 {
		t.Fatalf("Strategy I wrote protocol calls during in-flight animation frame: %+v", midCalls)
	}
	if due := wAnim.nextFrame(); !due.IsZero() && !due.After(time.Now()) {
		t.Fatalf("nextFrame returned immediate due %v during 1-frame drain, would busy-spin", due)
	}
	// Animation tick while inFlightPresents == 1 MUST pause releasing frame 2 (drain to 0).
	wAnim.tick(t0.Add(logicalInterval))
	if frames != 1 || wAnim.inFlightPresents != 1 {
		t.Fatalf("pacing did not drain during pending protocol work: frames=%d inFlight=%d",
			frames, wAnim.inFlightPresents)
	}

	// Drain in-flight frame 1 -> CompletePresent drops inFlightPresents to 0 -> reconcile() fires atomically!
	pfAnim1.BeforePresent()
	mc.takeCalls()
	wAnim.CompletePresent(pfAnim1, true)
	drainCalls := mc.takeCalls()
	minIdx := slices.IndexFunc(drainCalls, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 8 && len(c.args) == 2 && c.args[0] == 0 && c.args[1] == 0
	})
	commitIdx, fsIdx := -1, -1
	if minIdx >= 0 {
		if rel := slices.IndexFunc(drainCalls[minIdx+1:], func(c geomMockCall) bool {
			return c.iface == "wl_surface" && c.op == 6
		}); rel >= 0 {
			commitIdx = minIdx + 1 + rel
		}
	}
	if commitIdx >= 0 {
		if rel := slices.IndexFunc(drainCalls[commitIdx+1:], func(c geomMockCall) bool {
			return c.iface == "xdg_toplevel" && c.op == 11
		}); rel >= 0 {
			fsIdx = commitIdx + 1 + rel
		}
	}
	if minIdx < 0 || commitIdx <= minIdx || fsIdx <= commitIdx {
		t.Fatalf("post-drain reconcile missing set_min_size(0,0)->commit->set_fullscreen: minIdx=%d commitIdx=%d fsIdx=%d calls=%+v",
			minIdx, commitIdx, fsIdx, drainCalls)
	}

	// Animation MUST immediately resume without permanent starvation once protocol work drained!
	wAnim.pacing.done(t0.Add(2 * logicalInterval))
	if due := wAnim.nextFrame(); due.IsZero() {
		t.Fatal("nextFrame returned zero after drain; animation starved")
	}
	wAnim.tick(t0.Add(2 * logicalInterval))
	if frames != 2 {
		t.Fatalf("animation starved after 1-frame drain: frames=%d, want 2", frames)
	}
	pfAnim2 := wAnim.PreparePresent()
	wAnim.CompletePresent(pfAnim2, true)
	wAnim.pacing.done(t0.Add(3 * logicalInterval))
	wAnim.tick(t0.Add(3 * logicalInterval))
	if frames != 3 {
		t.Fatalf("animation failed to sustain frames post-drain: frames=%d, want 3", frames)
	}
}

type animFrameHookHandler struct {
	*geomHandlerRecorder
	onFrame func()
}

func (h *animFrameHookHandler) Frame(info platform.FrameInfo) {
	h.geomHandlerRecorder.Frame(info)
	if h.onFrame != nil {
		h.onFrame()
	}
}

// TestWaylandGeometryStrategyIAndNativeWake covers D2572 P1-1/P1-2/P2-1 invariants:
//   - 2->1->0 multi-frame Strategy I drain driven through native p.iterate() + wl_callback feedbackQueue;
//   - Hide() while fullscreen with in-flight presents queues exit cleanly without wire writes, handles
//     Activate() cancellation including SetFullScreen(true)->SetFullScreen(false) reenter flip-flop;
//   - wlFSExitQueued preserves pending exit across late fullscreen=true configure and false->true->false.
func TestWaylandGeometryStrategyIAndNativeWake(t *testing.T) {
	mc := newGeomMockClient()
	type queuedEv struct {
		proxy uintptr
		op    uint32
		args  []uintptr
	}
	var (
		qMu        sync.Mutex
		wrappers   = make(map[uintptr]uintptr)
		proxyQueue = make(map[uintptr]uintptr)
		queues     = make(map[uintptr][]queuedEv)
	)
	var dpyPipe, wake [2]int
	if err := unix.Pipe2(dpyPipe[:], unix.O_NONBLOCK|unix.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	defer unix.Close(dpyPipe[0])
	defer unix.Close(dpyPipe[1])
	if err := unix.Pipe2(wake[:], unix.O_NONBLOCK|unix.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	defer unix.Close(wake[0])
	defer unix.Close(wake[1])

	baseClient := mc.client()
	c := &client{
		version: func(proxy uintptr) uint32 {
			qMu.Lock()
			if target, ok := wrappers[proxy]; ok {
				proxy = target
			}
			qMu.Unlock()
			return baseClient.version(proxy)
		},
		marshal: func(proxy uintptr, op uint32, iface *wlInterface, version, flags uint32, args *uintptr) uintptr {
			origProxy := proxy
			qMu.Lock()
			if target, ok := wrappers[proxy]; ok {
				proxy = target
			}
			qMu.Unlock()
			ret := baseClient.marshal(proxy, op, iface, version, flags, args)
			if ret != 0 && iface != nil {
				qMu.Lock()
				if q := proxyQueue[origProxy]; q != 0 {
					proxyQueue[ret] = q
				}
				qMu.Unlock()
			}
			return ret
		},
		addDispatcher: baseClient.addDispatcher,
		destroyProxy: func(proxy uintptr) {
			qMu.Lock()
			delete(proxyQueue, proxy)
			qMu.Unlock()
			baseClient.destroyProxy(proxy)
		},
		createQueue: func(uintptr) uintptr {
			q := mc.nextID.Add(1)
			qMu.Lock()
			queues[q] = nil
			qMu.Unlock()
			return q
		},
		destroyQueue: func(q uintptr) {
			qMu.Lock()
			delete(queues, q)
			qMu.Unlock()
		},
		dispatchQueuePending: func(_ uintptr, q uintptr) int32 {
			qMu.Lock()
			evs := queues[q]
			queues[q] = nil
			qMu.Unlock()
			for _, ev := range evs {
				mc.emit(ev.proxy, ev.op, ev.args...)
			}
			return 0
		},
		createWrapper: func(target uintptr) uintptr {
			wProxy := mc.nextID.Add(1)
			qMu.Lock()
			wrappers[wProxy] = target
			qMu.Unlock()
			return wProxy
		},
		destroyWrapper: func(wProxy uintptr) {
			qMu.Lock()
			delete(wrappers, wProxy)
			delete(proxyQueue, wProxy)
			qMu.Unlock()
		},
		setQueue: func(proxy, q uintptr) {
			qMu.Lock()
			proxyQueue[proxy] = q
			qMu.Unlock()
		},
		fd:              func(uintptr) int32 { return int32(dpyPipe[0]) },
		dispatchPending: func(uintptr) int32 { return 0 },
		prepareRead:     func(uintptr) int32 { return 0 },
		prepareReadQueue: func(uintptr, uintptr) int32 {
			return 0
		},
		cancelRead: func(uintptr) {},
		flush:      func(uintptr) int32 { return 0 },
		readEvents: func(uintptr) int32 {
			var b [64]byte
			_, _ = unix.Read(dpyPipe[0], b[:])
			return 0
		},
		displayError: func(uintptr) int32 { return 0 },
	}
	enqueueFeedback := func(proxy uintptr, op uint32, args ...uintptr) {
		qMu.Lock()
		q := proxyQueue[proxy]
		if q != 0 {
			queues[q] = append(queues[q], queuedEv{proxy: proxy, op: op, args: args})
		}
		qMu.Unlock()
		if q == 0 {
			t.Fatalf("enqueueFeedback: proxy %d has no queue", proxy)
		}
	}

	p := &Platform{
		client:         c,
		display:        1,
		compositor:     2,
		shell:          3,
		decorations:    4,
		globals:        make(map[uint32]string),
		outputs:        make(map[uintptr]*output),
		windows:        make(map[uintptr]*window),
		proxies:        make(map[uintptr]struct{}),
		tokens:         make(map[uintptr]uintptr),
		feedbackTokens: make(map[uintptr]uintptr),
		wake:           wake,
	}
	p.feedbackQueue = c.createQueue(p.display)
	p.input = &input{p: p, seats: make(map[uint32]*inputSeat)}

	// 1. Multi-frame 2->1->0 Strategy I drain with native p.iterate() + wl_callback wakeup (zero manual pacing.done/tick).
	frames := 0
	var wPipe *window
	hook := &animFrameHookHandler{
		geomHandlerRecorder: &geomHandlerRecorder{},
		onFrame: func() {
			frames++
			wPipe.RequestFrame()
		},
	}
	pw, err := p.NewWindow(platform.WindowOptions{
		Title: "native-2-1-0", Width: 500, Height: 350, MinWidth: 250, Resizable: true,
	}, hook)
	if err != nil {
		t.Fatal(err)
	}
	wPipe = pw.(*window)
	emitToplevelConfigure(mc, wPipe, 1, 500, 350, 4)
	if _, err := unix.Write(dpyPipe[1], []byte{1}); err != nil {
		t.Fatal(err)
	}
	p.iterate() // native tick delivers Frame 1
	if p.err != nil || frames != 1 {
		t.Fatalf("native initial iterate: err=%v frames=%d, want nil/1", p.err, frames)
	}

	pf1 := wPipe.PreparePresent()
	pf1.BeforePresent()
	cb1 := pf1.(*waylandPresentFrame).callbackProxy.Load()
	if cb1 == 0 {
		t.Fatal("pf1.BeforePresent did not register wl_callback on feedbackQueue")
	}
	pf2 := wPipe.PreparePresent()
	pf2.BeforePresent()
	if wPipe.inFlightPresents != 2 {
		t.Fatalf("inFlightPresents = %d, want 2", wPipe.inFlightPresents)
	}

	mc.takeCalls()
	wPipe.SetFullScreen(true)
	if calls := mc.takeCalls(); len(calls) != 0 {
		t.Fatalf("Strategy I wrote wire during inFlightPresents==2: %+v", calls)
	}
	if !wPipe.hasPendingProtocolWork() || !wPipe.nextFrame().IsZero() {
		t.Fatalf("inFlightPresents==2 pending work/nextFrame unexpected: pending=%v next=%v",
			wPipe.hasPendingProtocolWork(), wPipe.nextFrame())
	}

	// Drain 2 -> 1: native wl_callback.done runs via dispatchQueuePending, but inFlight==1 still blocks frame 2 and wire writes.
	enqueueFeedback(cb1, 0)
	wPipe.CompletePresent(pf1, true)
	if wPipe.inFlightPresents != 1 {
		t.Fatalf("after pf1 CompletePresent, inFlightPresents = %d, want 1", wPipe.inFlightPresents)
	}
	if _, err := unix.Write(dpyPipe[1], []byte{1}); err != nil {
		t.Fatal(err)
	}
	p.iterate()
	if p.err != nil || frames != 1 || len(mc.takeCalls()) != 0 || !wPipe.nextFrame().IsZero() {
		t.Fatalf("at inFlightPresents==1 drain violated: err=%v frames=%d next=%v",
			p.err, frames, wPipe.nextFrame())
	}

	// Drain 1 -> 0: CompletePresent(pf2) drains to 0, atomically emits set_min_size(0,0)->commit->set_fullscreen, and enables Frame 2.
	mc.takeCalls()
	wPipe.CompletePresent(pf2, true)
	drainCalls := mc.takeCalls()
	minIdx := slices.IndexFunc(drainCalls, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 8 && len(c.args) == 2 && c.args[0] == 0 && c.args[1] == 0
	})
	commitIdx, fsIdx := -1, -1
	if minIdx >= 0 {
		if rel := slices.IndexFunc(drainCalls[minIdx+1:], func(c geomMockCall) bool {
			return c.iface == "wl_surface" && c.op == 6
		}); rel >= 0 {
			commitIdx = minIdx + 1 + rel
		}
	}
	if commitIdx >= 0 {
		if rel := slices.IndexFunc(drainCalls[commitIdx+1:], func(c geomMockCall) bool {
			return c.iface == "xdg_toplevel" && c.op == 11
		}); rel >= 0 {
			fsIdx = commitIdx + 1 + rel
		}
	}
	if minIdx < 0 || commitIdx <= minIdx || fsIdx <= commitIdx || wPipe.inFlightPresents != 0 || wPipe.fs.phase != wlFSEnterSent {
		t.Fatalf("2->1->0 CompletePresent reconcile mismatch: inFlight=%d fs=%+v calls=%+v",
			wPipe.inFlightPresents, wPipe.fs, drainCalls)
	}
	// Next native p.iterate() wakes immediately without dpyPipe byte because cb1 already cleared callbackDue!
	p.iterate()
	if p.err != nil || frames != 2 {
		t.Fatalf("native post-drain Frame 2 failed: err=%v frames=%d", p.err, frames)
	}
	pf3 := wPipe.PreparePresent()
	pf3.BeforePresent()
	cb3 := pf3.(*waylandPresentFrame).callbackProxy.Load()
	if cb3 == 0 {
		t.Fatal("pf3.BeforePresent did not register new wl_callback")
	}
	wPipe.CompletePresent(pf3, true) // arms callbackDue != 0
	// Native wl_callback.done + dpyPipe readability wakes Frame 3 through dispatchQueuePending -> pacing.done -> tick!
	enqueueFeedback(cb3, 0)
	if _, err := unix.Write(dpyPipe[1], []byte{1}); err != nil {
		t.Fatal(err)
	}
	p.iterate()
	if p.err != nil || frames != 3 {
		t.Fatalf("native wl_callback wake for Frame 3 failed: err=%v frames=%d", p.err, frames)
	}

	// 2. Hide() while FullScreen+Maximized under inFlightPresents>0 MUST NOT emit wire writes.
	p2 := newGeomMockPlatform(mc, true)
	pwH, err := p2.NewWindow(platform.WindowOptions{
		Title: "hide-fs-inflight", Width: 600, Height: 400, MinWidth: 300, Resizable: true,
	}, &geomHandlerRecorder{})
	if err != nil {
		t.Fatal(err)
	}
	wH := pwH.(*window)
	emitToplevelConfigure(mc, wH, 1, 600, 400, 4)
	presentMockFrame(t, wH)
	wH.SetMaximized(true)
	emitToplevelConfigure(mc, wH, 2, 1280, 760, 1, 4)
	presentMockFrame(t, wH)
	wH.SetFullScreen(true)
	emitToplevelConfigure(mc, wH, 3, 1280, 800, 1, 2, 4) // compositor keeps maximized+fullscreen bits
	presentMockFrame(t, wH)

	// 2a: Full Hide completes unmap & destroys role, clearing queued wlFSExitQueued / wlMaxQueuedExit.
	pfH1 := wH.PreparePresent()
	mc.takeCalls()
	wH.Hide()
	if calls := mc.takeCalls(); len(calls) != 0 {
		t.Fatalf("Hide while FullScreen during in-flight present emitted wire calls: %+v", calls)
	}
	if wH.State() != platform.WindowStateNormal || !wH.unmapDeferred || wH.fs.phase != wlFSExitQueued || wH.maxIntent != wlMaxQueuedExit {
		t.Fatalf("Hide while FullScreen in-flight bad state: state=%v unmap=%v fs=%+v max=%v",
			wH.State(), wH.unmapDeferred, wH.fs, wH.maxIntent)
	}
	pfH1.BeforePresent()
	wH.CompletePresent(pfH1, true)
	if wH.fs.phase != wlFSIdle || wH.maxIntent != wlMaxNone || wH.top != 0 {
		t.Fatalf("performUnmap did not clear queued exit state/role: fs=%+v max=%v top=%d",
			wH.fs, wH.maxIntent, wH.top)
	}
	mc.emit(wH.unmapSync, 0)
	mc.takeCalls()
	wH.Activate()
	remCalls := mc.takeCalls()
	if slices.ContainsFunc(remCalls, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && (c.op == 9 || c.op == 11)
	}) {
		t.Fatalf("remap after Hide-from-FullScreen emitted set_maximized/set_fullscreen: %+v", remCalls)
	}

	// Re-enter fullscreen for 2b & 2c.
	emitToplevelConfigure(mc, wH, 10, 600, 400, 4)
	presentMockFrame(t, wH)
	wH.SetFullScreen(true)
	emitToplevelConfigure(mc, wH, 11, 1280, 800, 2, 4)
	presentMockFrame(t, wH)

	// 2b: Hide -> Activate -> SetFullScreen(true) -> SetFullScreen(false) before drain must STILL emit unset_fullscreen!
	pfH2 := wH.PreparePresent()
	mc.takeCalls()
	wH.Hide()
	wH.Activate()
	if calls := mc.takeCalls(); len(calls) != 0 || wH.unmapDeferred || wH.hidden {
		t.Fatalf("Hide->Activate in-flight unexpected wire/state: calls=%+v unmap=%v hidden=%v",
			calls, wH.unmapDeferred, wH.hidden)
	}
	wH.SetFullScreen(true)
	if wH.fs.phase != wlFSReenterQueued || !wH.hasPendingProtocolWork() {
		t.Fatalf("Hide->Activate->SetFullScreen(true) fs=%+v pending=%v, want wlFSReenterQueued/true",
			wH.fs, wH.hasPendingProtocolWork())
	}
	wH.SetFullScreen(false)
	if wH.fs.phase != wlFSExitQueued {
		t.Fatalf("Hide->Activate->SetFullScreen(true)->SetFullScreen(false) fs=%+v, want wlFSExitQueued", wH.fs)
	}
	if calls := mc.takeCalls(); len(calls) != 0 {
		t.Fatalf("in-flight flip-flop emitted wire before CompletePresent: %+v", calls)
	}
	pfH2.BeforePresent()
	mc.takeCalls()
	wH.CompletePresent(pfH2, true)
	callsExit := mc.takeCalls()
	if !slices.ContainsFunc(callsExit, func(c geomMockCall) bool { return c.iface == "xdg_toplevel" && c.op == 12 }) ||
		!slices.ContainsFunc(callsExit, func(c geomMockCall) bool {
			return c.iface == "xdg_toplevel" && c.op == 8 && slices.Equal(c.args, []int32{300, 0})
		}) {
		t.Fatalf("CompletePresent after Hide->Activate->FS(true)->FS(false) missed unset_fullscreen/limits: %+v", callsExit)
	}

	// 2c: Hide -> Activate -> SetFullScreen(true) drains to re-enter fullscreen cleanly.
	emitToplevelConfigure(mc, wH, 12, 600, 400, 4)
	presentMockFrame(t, wH)
	wH.SetFullScreen(true)
	emitToplevelConfigure(mc, wH, 13, 1280, 800, 2, 4)
	presentMockFrame(t, wH)
	pfH3 := wH.PreparePresent()
	wH.Hide()
	wH.Activate()
	wH.SetFullScreen(true)
	if wH.fs.phase != wlFSReenterQueued {
		t.Fatalf("expected wlFSReenterQueued, got %+v", wH.fs)
	}
	pfH3.BeforePresent()
	mc.takeCalls()
	wH.CompletePresent(pfH3, true)
	callsRe := mc.takeCalls()
	if !slices.ContainsFunc(callsRe, func(c geomMockCall) bool { return c.iface == "xdg_toplevel" && c.op == 11 }) ||
		wH.fs.phase != wlFSEnterSent || !wH.fs.limitsRelaxed {
		t.Fatalf("Hide->Activate->SetFullScreen(true) did not re-enter cleanly: fs=%+v calls=%+v", wH.fs, callsRe)
	}
	emitToplevelConfigure(mc, wH, 14, 1280, 800, 2, 4)
	presentMockFrame(t, wH)

	// 3. P1-2: wlFSExitQueued preserves exit across late fullscreen=true configure and same-frame false->true->false.
	// 3a: Late fullscreen=true configure while wlFSExitQueued must NOT wipe wlFSExitQueued.
	pfL1 := wH.PreparePresent()
	wH.SetFullScreen(false) // wlFSExitQueued
	emitToplevelConfigure(mc, wH, 15, 1280, 800, 2, 4)
	if wH.fs.phase != wlFSExitQueued {
		t.Fatalf("late fullscreen=true configure wiped wlFSExitQueued: %+v", wH.fs)
	}
	pfL1.BeforePresent()
	mc.takeCalls()
	wH.CompletePresent(pfL1, true)
	if callsL1 := mc.takeCalls(); !slices.ContainsFunc(callsL1, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 12
	}) {
		t.Fatalf("post-drain unset_fullscreen missing after late fullscreen=true configure: %+v", callsL1)
	}
	emitToplevelConfigure(mc, wH, 16, 600, 400, 4)
	presentMockFrame(t, wH)

	// 3b: Same-frame SetFullScreen(false)->SetFullScreen(true)->SetFullScreen(false) under inFlightPresents==1.
	wH.SetFullScreen(true)
	emitToplevelConfigure(mc, wH, 17, 1280, 800, 2, 4)
	presentMockFrame(t, wH)
	pfL2 := wH.PreparePresent()
	wH.SetFullScreen(false)
	wH.SetFullScreen(true)
	if wH.fs.phase != wlFSIdle {
		t.Fatalf("same-frame false->true while current.fullscreen expected wlFSIdle, got %+v", wH.fs)
	}
	wH.SetFullScreen(false)
	if wH.fs.phase != wlFSExitQueued {
		t.Fatalf("same-frame false->true->false expected wlFSExitQueued, got %+v", wH.fs)
	}
	pfL2.BeforePresent()
	mc.takeCalls()
	wH.CompletePresent(pfL2, true)
	if callsL2 := mc.takeCalls(); !slices.ContainsFunc(callsL2, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 12
	}) {
		t.Fatalf("post-drain unset_fullscreen missing after false->true->false: %+v", callsL2)
	}
	emitToplevelConfigure(mc, wH, 18, 600, 400, 4)
	presentMockFrame(t, wH)

	// 4. Hide() when unset_fullscreen is already on wire (wlFSExitSent):
	// 4a: inFlightPresents==1 keeps wlFSExitSent (no fallback to wlFSExitQueued) across late fullscreen=true configure
	// + Activate(), so SetFullScreen(true) enters wlFSEnterQueued and emits set_fullscreen(null) after drain.
	wH.SetFullScreen(true)
	emitToplevelConfigure(mc, wH, 19, 1280, 800, 2, 4)
	presentMockFrame(t, wH)
	wH.SetFullScreen(false) // inFlightPresents==0 -> sends unset_fullscreen -> wlFSExitSent
	if wH.fs.phase != wlFSExitSent {
		t.Fatalf("SetFullScreen(false) while idle expected wlFSExitSent, got %+v", wH.fs)
	}
	pfExitSent := wH.PreparePresent()
	mc.takeCalls()
	wH.Hide()
	if calls := mc.takeCalls(); len(calls) != 0 || wH.fs.phase != wlFSExitSent || !wH.unmapDeferred {
		t.Fatalf("Hide during wlFSExitSent+inFlight unexpected: calls=%+v fs=%+v unmap=%v",
			calls, wH.fs, wH.unmapDeferred)
	}
	emitToplevelConfigure(mc, wH, 20, 1280, 800, 2, 4) // late fullscreen=true while unmapDeferred
	wH.Activate()
	if wH.fs.phase != wlFSExitSent || wH.unmapDeferred || wH.hidden {
		t.Fatalf("Activate replay with late fullscreen=true broke wlFSExitSent: fs=%+v unmap=%v hidden=%v",
			wH.fs, wH.unmapDeferred, wH.hidden)
	}
	mc.takeCalls()
	wH.SetFullScreen(true)
	if calls := mc.takeCalls(); len(calls) != 0 || wH.fs.phase != wlFSEnterQueued {
		t.Fatalf("SetFullScreen(true) after wlFSExitSent Hide->Activate unexpected: calls=%+v fs=%+v", calls, wH.fs)
	}
	pfExitSent.BeforePresent()
	mc.takeCalls()
	wH.CompletePresent(pfExitSent, true)
	if callsAfter := mc.takeCalls(); !slices.ContainsFunc(callsAfter, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 11
	}) || wH.fs.phase != wlFSEnterSent {
		t.Fatalf("post-drain set_fullscreen missing: fs=%+v calls=%+v", wH.fs, callsAfter)
	}

	// 4b: inFlightPresents==0 while wlFSExitSent -> Hide() must NOT emit a duplicate unset_fullscreen.
	emitToplevelConfigure(mc, wH, 21, 1280, 800, 2, 4)
	presentMockFrame(t, wH)
	mc.takeCalls()
	wH.SetFullScreen(false) // sends 1st unset_fullscreen -> wlFSExitSent
	if calls := mc.takeCalls(); !slices.ContainsFunc(calls, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 12
	}) || wH.fs.phase != wlFSExitSent {
		t.Fatalf("initial SetFullScreen(false) did not enter wlFSExitSent: fs=%+v calls=%+v", wH.fs, calls)
	}
	wH.Hide()
	if hideCalls := mc.takeCalls(); slices.ContainsFunc(hideCalls, func(c geomMockCall) bool {
		return c.iface == "xdg_toplevel" && c.op == 12
	}) || wH.fs.phase != wlFSIdle {
		t.Fatalf("Hide while wlFSExitSent emitted duplicate unset_fullscreen or left dirty phase: fs=%+v calls=%+v",
			wH.fs, hideCalls)
	}
	// Non-destroyRole fallback in performUnmap() clears residual wlFSExitSent cleanly.
	wH.fs = wlFSState{phase: wlFSExitSent}
	wH.performUnmap()
	if wH.fs.phase != wlFSIdle {
		t.Fatalf("performUnmap fallback did not clear wlFSExitSent: %+v", wH.fs)
	}
}
