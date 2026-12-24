//go:build js && wasm

package web

import (
	"math"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	frameIdle uint8 = iota
	frameScheduled
	frameDeferredHidden
)

// Window implements platform.Window, platform.BufferSizer, and
// platform.Occlusion for the single OffscreenCanvas in a Worker session.
type Window struct {
	plat    *Platform
	handler platform.Handler

	// Presentation and identity state (SSOT row 4, UI thread only).
	closed          bool
	shown           bool
	reportedFocused bool
	title           string
	cursor          platform.Cursor

	// Frame scheduling state machine (SSOT row 5, UI thread only).
	frameState         uint8
	rafTicket          uint64
	pendingResumeFrame bool
	lastFrameTarget    time.Time
	hasRAFAnchor       bool
	rafAnchorTime      time.Time
	rafAnchorTsMs      float64
}

var (
	_ platform.Window      = (*Window)(nil)
	_ platform.BufferSizer = (*Window)(nil)
	_ platform.Occlusion   = (*Window)(nil)
)

func (w *Window) canPresent() bool {
	return !w.closed && w.shown && w.plat.latestGeom.docVisible
}

func (w *Window) scheduleRAF() {
	w.frameState = frameScheduled
	w.rafTicket++
	w.plat.callHostSafe("requestRAF", w.rafTicket)
}

func (w *Window) syncFocus() {
	if w.closed {
		return
	}
	want := w.shown && w.plat.latestGeom.focused
	if want == w.reportedFocused {
		return
	}
	w.reportedFocused = want
	w.handler.FocusChanged(want)
}

func (w *Window) resolveFrameTarget(tsMs float64, now time.Time, reset bool) time.Time {
	if math.IsNaN(tsMs) || math.IsInf(tsMs, 0) || tsMs <= 0 {
		if reset {
			w.hasRAFAnchor = false
		}
		return w.clampFrameTarget(now, reset)
	}
	if !w.hasRAFAnchor || reset {
		w.reanchorRAF(now, tsMs)
	}
	deltaMs := tsMs - w.rafAnchorTsMs
	if math.IsNaN(deltaMs) || math.IsInf(deltaMs, 0) || math.Abs(deltaMs) > 1e12 {
		w.reanchorRAF(now, tsMs)
		return w.clampFrameTarget(now, reset)
	}
	target := w.rafAnchorTime.Add(time.Duration(deltaMs * float64(time.Millisecond)))
	return w.clampFrameTarget(target, reset)
}

func (w *Window) reanchorRAF(now time.Time, tsMs float64) {
	w.hasRAFAnchor = true
	w.rafAnchorTime = now
	w.rafAnchorTsMs = tsMs
}

func (w *Window) clampFrameTarget(target time.Time, reset bool) time.Time {
	if !reset && !w.lastFrameTarget.IsZero() && target.Before(w.lastFrameTarget) {
		return w.lastFrameTarget
	}
	return target
}

// Target returns the single browser OffscreenCanvas surface target.
func (w *Window) Target() platform.SurfaceTarget {
	return platform.SurfaceTarget{
		Kind:     platform.SurfaceCanvas,
		CanvasID: DefaultCanvasID,
	}
}

// Size returns the latest logical content size and scale factor.
func (w *Window) Size() (width, height, scale float32) {
	g := w.plat.latestGeom
	return g.width, g.height, g.scale
}

// BufferSize returns the latest drawable size in physical pixels in [1, 16384].
func (w *Window) BufferSize() (width, height int) {
	g := w.plat.latestGeom
	return g.physW, g.physH
}

// Occluded reports whether the browser document is currently hidden/suspended
// for an open window. It is orthogonal to Hide/Activate.
func (w *Window) Occluded() bool {
	return !w.closed && !w.plat.latestGeom.docVisible
}

// SetTitle updates the browser document title.
func (w *Window) SetTitle(title string) {
	if w.closed || w.title == title {
		return
	}
	w.title = title
	w.plat.callHostSafe("setTitle", title)
}

// RequestFrame schedules one Handler.Frame callback on the next Worker rAF
// when presentable, or defers until the window becomes presentable again.
func (w *Window) RequestFrame() {
	if w.closed {
		return
	}
	if w.canPresent() {
		if w.frameState == frameIdle {
			w.scheduleRAF()
		}
		return
	}
	if w.frameState == frameIdle {
		w.frameState = frameDeferredHidden
	}
}

// SetCursor updates the CSS cursor style on the main-thread canvas.
func (w *Window) SetCursor(c platform.Cursor) {
	if w.closed || w.cursor == c {
		return
	}
	w.cursor = c
	w.plat.callHostSafe("setCursor", CursorCSS(c))
}

// SetTextInput is a no-op in stage 1B-1.
func (w *Window) SetTextInput(*platform.TextInput) {}

// CommitsCompositionOnBlur reports false in stage 1B-1.
func (w *Window) CommitsCompositionOnBlur() bool { return false }

// SetKeyCapture is a no-op in stage 1B-1.
func (w *Window) SetKeyCapture(bool) {}

// PublishesAccessibility reports false in stage 1B-1.
func (w *Window) PublishesAccessibility() bool { return false }

// SetAccessibility is a no-op in stage 1B-1.
func (w *Window) SetAccessibility(*platform.AXNode) {}

// SyncHosts is a no-op in stage 1B-1.
func (w *Window) SyncHosts([]platform.HostSpec) {}

// HostCommand returns platform.ErrUnsupported in stage 1B-1.
func (w *Window) HostCommand(string, any) error { return platform.ErrUnsupported }

// HostSnapshot returns a zero HostImage in stage 1B-1.
func (w *Window) HostSnapshot(string) platform.HostImage { return platform.HostImage{} }

// Activate shows a hidden window, focuses the canvas, schedules a frame only
// when deferred work or a resume frame is pending while docVisible, and reports
// VisibilityChanged(true) followed by focus synchronization.
func (w *Window) Activate() {
	if w.closed {
		return
	}
	if w.shown {
		w.plat.callHostSafe("focus")
		return
	}
	w.shown = true
	needFrame := w.plat.latestGeom.docVisible && (w.frameState == frameDeferredHidden || w.pendingResumeFrame)
	w.plat.callHostSafe("setVisible", true)
	w.plat.callHostSafe("focus")
	if needFrame && w.frameState != frameScheduled {
		w.scheduleRAF()
	}
	w.handler.VisibilityChanged(true)
	if !w.closed {
		w.syncFocus()
	}
}

// Hide hides the canvas without changing Occluded(), cancels any scheduled rAF,
// and reports VisibilityChanged(false) followed by focus synchronization.
func (w *Window) Hide() {
	if w.closed || !w.shown {
		return
	}
	w.shown = false
	if w.frameState == frameScheduled {
		w.rafTicket++
		w.frameState = frameDeferredHidden
		w.plat.callHostSafe("cancelRAF")
	}
	w.plat.callHostSafe("setVisible", false)
	w.handler.VisibilityChanged(false)
	if !w.closed {
		w.syncFocus()
	}
}

// Minimize is a no-op on Web.
func (w *Window) Minimize() {}

// ToggleMaximize is a no-op in stage 1B-1.
func (w *Window) ToggleMaximize() {}

// Close marks the window closed, cancels pending rAF, hides the canvas, clears
// the active window slot, and calls Handler.Closed exactly once.
func (w *Window) Close() {
	if w.closed {
		return
	}
	w.closed = true
	w.pendingResumeFrame = false
	w.frameState = frameIdle
	w.rafTicket++
	w.plat.callHostSafe("cancelRAF")
	w.plat.callHostSafe("setVisible", false)
	if w.plat.win == w {
		w.plat.win = nil
	}
	w.handler.Closed()
}
