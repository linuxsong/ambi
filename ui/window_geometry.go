package ui

import (
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/internal/platform"
)

// WindowState is the presentation state of a window.
type WindowState uint8

const (
	// WindowStateNormal is a regular floating window.
	WindowStateNormal WindowState = iota
	// WindowStateMaximized is a maximized window (zoomed on macOS).
	WindowStateMaximized
	// WindowStateFullScreen is a full-screen window.
	WindowStateFullScreen
	// WindowStateMinimized is a minimized window. Wayland never reports this state.
	WindowStateMinimized
)

// String returns "normal", "maximized", "fullscreen" or "minimized".
func (s WindowState) String() string {
	switch s {
	case WindowStateNormal:
		return "normal"
	case WindowStateMaximized:
		return "maximized"
	case WindowStateFullScreen:
		return "fullscreen"
	case WindowStateMinimized:
		return "minimized"
	default:
		return fmt.Sprintf("WindowState(%d)", uint8(s))
	}
}

// WindowGeometry is a comparable, serializable snapshot of a window's normal
// content size, restoration state and platform-specific placement.
type WindowGeometry struct {
	// Size is the normal content size in logical pixels. A zero axis uses
	// WindowOptions.Width or Height when restoring.
	Size Size
	// State is the presentation state to restore into; WindowStateMinimized
	// is never written by Window.Geometry or MarshalText and is ignored on open.
	State WindowState
	// placement holds opaque backend-tagged platform data (position, display);
	// stored as a string so WindowGeometry stays comparable with ==.
	placement string
}

const windowGeometryVersion = "v1"

// MarshalText encodes g into a versioned single-line text representation
// suitable for JSON string fields and settings files. WindowStateMinimized
// is normalized to WindowStateNormal.
func (g WindowGeometry) MarshalText() ([]byte, error) {
	if !isNonNegFinite32(g.Size.Width) || !isNonNegFinite32(g.Size.Height) {
		return nil, errors.New("ui: window geometry: size must be finite and non-negative")
	}
	state := g.State
	if state == WindowStateMinimized {
		state = WindowStateNormal
	}
	var stateText string
	switch state {
	case WindowStateNormal:
		stateText = "normal"
	case WindowStateMaximized:
		stateText = "maximized"
	case WindowStateFullScreen:
		stateText = "fullscreen"
	default:
		return nil, fmt.Errorf("ui: window geometry: invalid state %d", uint8(g.State))
	}
	var b strings.Builder
	b.Grow(48 + len(g.placement)*4/3)
	b.WriteString(windowGeometryVersion)
	b.WriteString(" w=")
	b.WriteString(strconv.FormatFloat(float64(g.Size.Width), 'g', -1, 32))
	b.WriteString(" h=")
	b.WriteString(strconv.FormatFloat(float64(g.Size.Height), 'g', -1, 32))
	b.WriteString(" state=")
	b.WriteString(stateText)
	if g.placement != "" {
		b.WriteString(" placement=")
		b.WriteString(base64.RawURLEncoding.EncodeToString([]byte(g.placement)))
	}
	return []byte(b.String()), nil
}

// UnmarshalText decodes text produced by MarshalText. Unknown fields are
// skipped; unknown versions, invalid states (including minimized) and
// malformed tokens return an error without modifying g.
func (g *WindowGeometry) UnmarshalText(text []byte) error {
	fields := strings.Fields(string(text))
	if len(fields) == 0 {
		return errors.New("ui: window geometry: empty text")
	}
	if fields[0] != windowGeometryVersion {
		return fmt.Errorf("ui: window geometry: unsupported version %q", fields[0])
	}
	var out WindowGeometry
	for _, tok := range fields[1:] {
		key, val, ok := strings.Cut(tok, "=")
		if !ok || key == "" {
			return fmt.Errorf("ui: window geometry: malformed field %q", tok)
		}
		switch key {
		case "w":
			v, err := parseNonNegFinite32(val)
			if err != nil {
				return fmt.Errorf("ui: window geometry: invalid width %q: %w", val, err)
			}
			out.Size.Width = v
		case "h":
			v, err := parseNonNegFinite32(val)
			if err != nil {
				return fmt.Errorf("ui: window geometry: invalid height %q: %w", val, err)
			}
			out.Size.Height = v
		case "state":
			switch val {
			case "normal":
				out.State = WindowStateNormal
			case "maximized":
				out.State = WindowStateMaximized
			case "fullscreen":
				out.State = WindowStateFullScreen
			default:
				return fmt.Errorf("ui: window geometry: invalid state %q", val)
			}
		case "placement":
			raw, err := base64.RawURLEncoding.DecodeString(val)
			if err != nil {
				return fmt.Errorf("ui: window geometry: invalid placement: %w", err)
			}
			out.placement = string(raw)
		default:
			// Unknown fields are skipped for forward compatibility.
		}
	}
	*g = out
	return nil
}

func isNonNegFinite32(v float32) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0) && v >= 0
}

func isFinitePos32(v float32) bool {
	return isNonNegFinite32(v) && v > 0
}

func windowScaleValue(v float32) float32 {
	if isFinitePos32(v) {
		return v
	}
	return 1
}

func parseNonNegFinite32(s string) (float32, error) {
	f, err := strconv.ParseFloat(s, 32)
	if err != nil {
		return 0, err
	}
	v := float32(f)
	if !isNonNegFinite32(v) {
		return 0, errors.New("value must be finite and non-negative")
	}
	return v, nil
}

func normalizeRestorableState(s WindowState) WindowState {
	switch s {
	case WindowStateMaximized, WindowStateFullScreen:
		return s
	default:
		return WindowStateNormal
	}
}

func normalizeInitialWindowState(opts WindowOptions) WindowState {
	s := normalizeRestorableState(opts.Geometry.State)
	if (opts.FixedSize || opts.Kind == WindowKindDialog || opts.Kind == WindowKindUtility) && s == WindowStateMaximized {
		s = WindowStateNormal
	}
	if (opts.Kind == WindowKindDialog || opts.Kind == WindowKindUtility) && s == WindowStateFullScreen {
		s = WindowStateNormal
	}
	return s
}

// ActiveWindow returns the currently active ordinary window, or nil when the
// application is inactive, no ordinary window is active, or only a tray popup
// panel has focus.
func (a *App) ActiveWindow() *Window {
	for _, w := range a.windows {
		if w.winActive.value && !w.closed && !w.hidden {
			return w.handle
		}
	}
	return nil
}

// Size returns the current logical content size of the window. While minimized
// it returns the size from before minimization. It matches Cx.WindowSize without
// registering a view dependency.
func (w *Window) Size() Size { return w.rt.windowLogicalSize() }

// Scale returns the window's current physical-to-logical scale factor (always
// finite and > 0 on a live window; returns 1 when unavailable, detached, or
// closed). It matches Cx.WindowScale without registering a view dependency.
func (w *Window) Scale() float32 {
	if w == nil || w.rt == nil || w.rt.detached || w.rt.closed {
		return 1
	}
	return windowScaleValue(w.rt.scale)
}

// SetSize requests a new logical content size while the window is in
// WindowStateNormal, keeping the top-left corner fixed and clamping to
// [MinWidth/MinHeight, MaxWidth/MaxHeight]. Requests while maximized, full
// screen, minimized or closed are ignored. Platforms and tiling window managers
// may ignore the request; wait for resize notifications for the actual size.
func (w *Window) SetSize(size Size) {
	if w == nil || w.rt == nil {
		return
	}
	rt := w.rt
	if rt.closed || rt.winState.value != WindowStateNormal {
		return
	}
	if !isNonNegFinite32(size.Width) || !isNonNegFinite32(size.Height) || size.Width <= 0 || size.Height <= 0 {
		return
	}
	cw, ch := platform.ClampContentSize(size.Width, size.Height, rt.minWidth, rt.minHeight, rt.maxWidth, rt.maxHeight)
	if cw <= 0 || ch <= 0 {
		return
	}
	if rt.plat != nil {
		if gw, ok := rt.plat.(platform.GeometryWindow); ok {
			gw.SetSize(cw, ch)
		}
		return
	}
	if rt.app.plat == nil {
		if rt.titleBar != nil {
			ch += rt.titleBar.standardHeight
		}
		(*platformHandler)(rt).Resized(cw, ch, rt.scale)
	}
}

// State returns the window's last reported presentation state. Platforms that
// do not implement geometry state reporting always return WindowStateNormal.
// Wayland never reports WindowStateMinimized.
func (w *Window) State() WindowState { return w.rt.winState.value }

// SetMaximized asks the window system to maximize (true) or restore (false)
// the window and returns immediately. Requests on closed, hidden or minimized
// windows (or maximizing a FixedSize window) leave the state unchanged.
// Platforms may ignore the request; State and Cx.WindowState reflect the actual
// platform state.
func (w *Window) SetMaximized(maximized bool) {
	if w == nil || w.rt == nil {
		return
	}
	rt := w.rt
	if rt.closed || rt.hidden || rt.winState.value == WindowStateMinimized {
		return
	}
	if maximized && !rt.canMaximize() {
		return
	}
	if rt.plat != nil {
		if gw, ok := rt.plat.(platform.GeometryWindow); ok {
			gw.SetMaximized(maximized)
		}
		return
	}
	if rt.app.plat == nil {
		rt.requestHeadlessMaximized(maximized)
	}
}

// SetFullScreen asks the window system to enter (true) or leave (false) full
// screen and returns immediately. Leaving full screen returns to the state
// before entering full screen. Requests on closed, hidden or minimized windows
// (and entering full screen on Dialog, Utility, or modal-blocked windows) leave
// the state unchanged. Platforms may ignore the request; State and
// Cx.WindowState reflect the actual platform state.
func (w *Window) SetFullScreen(fullScreen bool) {
	if w == nil || w.rt == nil {
		return
	}
	rt := w.rt
	if rt.closed || rt.hidden || rt.winState.value == WindowStateMinimized {
		return
	}
	if fullScreen && (rt.kind == WindowKindDialog || rt.kind == WindowKindUtility || rt.isModalBlocked()) {
		return
	}
	if rt.plat != nil {
		if gw, ok := rt.plat.(platform.GeometryWindow); ok {
			gw.SetFullScreen(fullScreen)
		}
		return
	}
	if rt.app.plat == nil {
		rt.requestHeadlessFullScreen(fullScreen)
	}
}

// Geometry returns a snapshot of the window's normal content size, restorable
// state (never WindowStateMinimized) and opaque platform placement. It remains
// valid after Close so applications can save it inside WindowOptions.OnClosed.
func (w *Window) Geometry() WindowGeometry {
	rt := w.rt
	state := rt.winState.value
	if state == WindowStateMinimized {
		state = rt.restoreState
	}
	state = normalizeRestorableState(state)
	return WindowGeometry{
		Size:      Size{Width: rt.normalWidth, Height: rt.normalHeight},
		State:     state,
		placement: rt.placement,
	}
}

// Active reports whether the window currently owns keyboard/foreground focus.
// Closed and hidden windows always return false. It does not register a view
// dependency; use Cx.WindowActive in Render or component Build.
func (w *Window) Active() bool {
	return !w.rt.closed && !w.rt.hidden && w.rt.winActive.value
}

// WindowStateSource returns a read-only observable source of the window's
// presentation state, suitable for Derive, TextFrom, and BackgroundFrom/TextColorFrom.
// Reading from a nil or detached window returns WindowStateNormal.
func (w *Window) WindowStateSource() ReadSource[WindowState] {
	if w == nil || w.rt == nil || w.rt.detached {
		return readOnlyValue[WindowState]{}
	}
	return readOnlyValue[WindowState]{v: &w.rt.winState}
}

// WindowActiveSource returns a read-only observable source reporting whether
// the window is currently active, suitable for Derive, TextFrom, and
// BackgroundFrom/TextColorFrom. Reading from a nil or detached window returns false.
func (w *Window) WindowActiveSource() ReadSource[bool] {
	if w == nil || w.rt == nil || w.rt.detached {
		return readOnlyValue[bool]{}
	}
	return readOnlyValue[bool]{v: &w.rt.winActive}
}

// WindowState returns the presentation state of the context's window. A view
// whose Render, or a component Build in that view (including Memo and Observed
// boundaries), reads WindowState updates only that subscriber when the state
// changes. Handlers read the current state without subscribing. An
// application-level context without a window returns WindowStateNormal.
func (cx *Cx) WindowState() WindowState {
	if cx == nil || cx.w == nil || cx.w.detached {
		return WindowStateNormal
	}
	return cx.w.winState.Get(cx)
}

// WindowActive reports whether the context's window is currently active. A view
// whose Render, or a component Build in that view (including Memo and Observed
// boundaries), reads WindowActive updates only that subscriber when the window
// gains or loses active status. Handlers read the current value without
// subscribing. An application-level context without a window returns false.
func (cx *Cx) WindowActive() bool {
	if cx == nil || cx.w == nil || cx.w.detached {
		return false
	}
	return cx.w.winActive.Get(cx)
}

func (w *windowRuntime) syncGeometryFromPlatform() {
	gw, ok := w.plat.(platform.GeometryWindow)
	if !ok {
		return
	}
	if nw, nh := gw.NormalSize(); isNonNegFinite32(nw) && isNonNegFinite32(nh) && nw > 0 && nh > 0 {
		w.normalWidth, w.normalHeight = nw, nh
	}
	w.placement = gw.Placement()
}

func (w *windowRuntime) syncPlatformGeometryAndMark() {
	if _, ok := w.plat.(platform.GeometryWindow); !ok {
		return
	}
	prevW, prevH, prevPl := w.normalWidth, w.normalHeight, w.placement
	w.syncGeometryFromPlatform()
	if w.normalWidth != prevW || w.normalHeight != prevH || w.placement != prevPl {
		w.markGeometryChanged()
	}
}

func (w *windowRuntime) syncNormalSizeFromResize() {
	if _, ok := w.plat.(platform.GeometryWindow); ok {
		w.syncGeometryFromPlatform()
		return
	}
	if w.winState.value == WindowStateNormal {
		sz := w.windowLogicalSize()
		w.normalWidth, w.normalHeight = sz.Width, sz.Height
	}
}

func (w *windowRuntime) stateChanged() {
	if w.closed {
		return
	}
	gw, ok := w.plat.(platform.GeometryWindow)
	if !ok {
		return
	}
	w.syncGeometryFromPlatform()
	w.applyWindowState(WindowState(gw.State()))
}

func (w *windowRuntime) moved() {
	if w.closed {
		return
	}
	if _, ok := w.plat.(platform.GeometryWindow); ok {
		w.syncGeometryFromPlatform()
	}
	w.markGeometryChanged()
}

func (w *windowRuntime) applyWindowState(next WindowState) {
	if w.closed || w.rechecking || next > WindowStateMinimized || next == w.winState.value {
		return
	}
	old := w.winState.value
	if next == WindowStateMinimized {
		w.restoreState = normalizeRestorableState(old)
	} else {
		w.restoreState = normalizeRestorableState(next)
	}
	if next == WindowStateFullScreen && old != WindowStateFullScreen && old != WindowStateMinimized {
		if old == WindowStateMaximized {
			w.preFullScreenState = WindowStateMaximized
		} else {
			w.preFullScreenState = WindowStateNormal
		}
	} else if next == WindowStateNormal || next == WindowStateMaximized {
		w.preFullScreenState = next
	}
	w.winState.setWithCause(next, causeWindowState)
	if w.titleBar != nil {
		if ht, ok := w.titleBar.window.(*headlessTitleBar); ok {
			ht.maximized = next == WindowStateMaximized
		}
		if w.refreshTitleBar() {
			w.markDirty()
		}
	}
	w.markGeometryChanged()
}

func (w *windowRuntime) markGeometryChanged() {
	if w.closed || w.onGeometryChange == nil {
		return
	}
	w.geometryDirty = true
	if !w.geometryFlushQueued {
		w.geometryFlushQueued = true
		w.app.Post(w.runQueuedGeometryChange)
	}
}

func (w *windowRuntime) runQueuedGeometryChange() {
	w.geometryFlushQueued = false
	w.flushGeometryChange()
}

func (w *windowRuntime) flushGeometryChange() {
	if w.closed || !w.geometryDirty {
		return
	}
	w.geometryDirty = false
	if w.onGeometryChange == nil {
		return
	}
	w.onGeometryChange(&Cx{w: w, view: w.root})
}

type headlessStateReq uint8

const (
	headlessReqMinimize headlessStateReq = iota + 1
	headlessReqToggleMaximize
	headlessReqMaximize
	headlessReqUnmaximize
	headlessReqEnterFullScreen
	headlessReqExitFullScreen
)

func (w *windowRuntime) requestHeadlessMaximized(maximized bool) {
	if maximized {
		w.queueHeadlessStateReq(headlessReqMaximize)
	} else {
		w.queueHeadlessStateReq(headlessReqUnmaximize)
	}
}

func (w *windowRuntime) requestHeadlessFullScreen(fullScreen bool) {
	if fullScreen {
		w.queueHeadlessStateReq(headlessReqEnterFullScreen)
	} else {
		w.queueHeadlessStateReq(headlessReqExitFullScreen)
	}
}

func (w *windowRuntime) queueHeadlessStateReq(req headlessStateReq) {
	if w.closed || w.app.plat != nil {
		return
	}
	w.headlessReqs = append(w.headlessReqs, req)
	if !w.headlessReqQueued {
		w.headlessReqQueued = true
		w.app.Post(w.applyHeadlessStateReqs)
	}
}

func (w *windowRuntime) applyHeadlessStateReqs() {
	w.headlessReqQueued = false
	if w.closed || len(w.headlessReqs) == 0 {
		w.headlessReqs = nil
		return
	}
	reqs := w.headlessReqs
	w.headlessReqs = nil
	if w.hidden {
		return
	}
	cur := w.winState.value
	preFS := w.preFullScreenState
	restore := w.restoreState
	for _, req := range reqs {
		switch req {
		case headlessReqMinimize:
			if w.isActiveModal() || w.isModalBlocked() {
				continue
			}
			if cur != WindowStateMinimized {
				restore = normalizeRestorableState(cur)
				cur = WindowStateMinimized
			}
		case headlessReqToggleMaximize:
			if !w.canMaximize() || cur == WindowStateMinimized || cur == WindowStateFullScreen {
				continue
			}
			if cur == WindowStateMaximized {
				cur = WindowStateNormal
				preFS = WindowStateNormal
			} else {
				cur = WindowStateMaximized
				preFS = WindowStateMaximized
			}
		case headlessReqMaximize:
			if !w.canMaximize() || cur == WindowStateMinimized {
				continue
			}
			cur = WindowStateMaximized
			preFS = WindowStateMaximized
		case headlessReqUnmaximize:
			if cur == WindowStateMaximized {
				cur = WindowStateNormal
				preFS = WindowStateNormal
			}
		case headlessReqEnterFullScreen:
			if w.kind == WindowKindDialog || w.kind == WindowKindUtility || w.isModalBlocked() ||
				cur == WindowStateMinimized || cur == WindowStateFullScreen {
				continue
			}
			if cur == WindowStateMaximized {
				preFS = WindowStateMaximized
			} else {
				preFS = WindowStateNormal
			}
			cur = WindowStateFullScreen
		case headlessReqExitFullScreen:
			if cur == WindowStateFullScreen {
				if preFS == WindowStateMaximized {
					cur = WindowStateMaximized
				} else {
					cur = WindowStateNormal
				}
			}
		}
	}
	if cur != w.winState.value {
		w.applyWindowState(cur)
		w.preFullScreenState = preFS
		w.restoreState = restore
	}
}
