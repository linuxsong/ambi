package core

import "github.com/linuxsong/ambi/internal/platform"

// WindowState is the presentation state of a window.
type WindowState uint8

const (
	WindowStateNormal WindowState = iota
	WindowStateMaximized
	WindowStateFullScreen
	WindowStateMinimized
)

// String returns a human-readable name for s.
func (s WindowState) String() string {
	switch s {
	case WindowStateNormal:
		return "Normal"
	case WindowStateMaximized:
		return "Maximized"
	case WindowStateFullScreen:
		return "FullScreen"
	case WindowStateMinimized:
		return "Minimized"
	default:
		return "WindowState(unknown)"
	}
}

func normalizeWindowState(raw uint8) WindowState {
	if s := WindowState(raw); s <= WindowStateMinimized {
		return s
	}
	return WindowStateNormal
}

// windowMeta holds per-window metadata, lifecycle callbacks, and size constraints.
// Per ADR-066 §4.8, headless windows never cache a synthetic normal size.
type windowMeta struct {
	title              string
	minSize            Size
	maxSize            Size
	headlessState      WindowState
	lastReportedActive bool
	onActiveChange     func(cx *Cx, active bool)
	onCloseRequest     func(cx *Cx) bool
	onClosed           func()
}

// Title returns the window's title, or "" for a nil or closed window.
func (w *Window) Title() string {
	if w == nil || w.closed {
		return ""
	}
	return w.meta.title
}

func (w *Window) checkMetaWriteEntry(op string) bool {
	if w == nil {
		return false
	}
	w.app.checkUIThread(op)
	if w.closed {
		return false
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, op)
	return true
}

// SetTitle updates the window title on the UI thread.
func (w *Window) SetTitle(title string) {
	if !w.checkMetaWriteEntry("Window.SetTitle") {
		return
	}
	pw, permit := w.acquireWindowOutbound()
	if permit == outboundAborted {
		return
	}
	if w.meta.title == title {
		return
	}
	w.meta.title = title
	if permit == outboundNative {
		pw.SetTitle(title)
	}
}

func (w *Window) livePipeline() *framePipeline {
	if w == nil || w.closed {
		return nil
	}
	return w.pipeline
}

// Size returns the window's current logical content size, or Size{} for a nil
// or closed window.
func (w *Window) Size() Size {
	p := w.livePipeline()
	if p == nil {
		return Size{}
	}
	return Size{Width: p.viewWidth, Height: p.viewHeight}
}

// Scale returns the window's current display scale factor, or 1 for a nil or
// closed window.
func (w *Window) Scale() float32 {
	p := w.livePipeline()
	if p == nil {
		return 1
	}
	return normalizeScale(p.viewScale)
}

// MinSize returns the normalized minimum logical content size, or Size{} for a
// nil or closed window.
func (w *Window) MinSize() Size {
	if w == nil || w.closed {
		return Size{}
	}
	return w.meta.minSize
}

// MaxSize returns the normalized maximum logical content size, or Size{} for a
// nil or closed window.
func (w *Window) MaxSize() Size {
	if w == nil || w.closed {
		return Size{}
	}
	return w.meta.maxSize
}

func (w *Window) currentWindowState() WindowState {
	pw, permit := w.acquireWindowOutbound()
	switch permit {
	case outboundAborted:
		return WindowStateNormal
	case outboundNative:
		if gw, ok := pw.(platform.GeometryWindow); ok {
			return normalizeWindowState(uint8(gw.State()))
		}
		return WindowStateNormal
	default:
		return w.meta.headlessState
	}
}

func (w *Window) applyHeadlessViewportSize(width, height float32) bool {
	p := w.pipeline
	if p == nil || !(width > 0) || !isFinite(width) || !(height > 0) || !isFinite(height) {
		return false
	}
	if p.viewWidth == width && p.viewHeight == height {
		return false
	}
	p.viewWidth = width
	p.viewHeight = height
	if root := p.tree.rootNode(); root != nil {
		p.tree.markDirty(root, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	}
	p.tree.sem.dirty = true
	p.render.visualStale = true
	w.markCursorDirty()
	w.wakeIfNeedsNextFrame()
	return true
}

// SetMinSize updates the minimum logical content size while preserving the
// current maximum size constraint.
func (w *Window) SetMinSize(minSize Size) {
	if !w.checkMetaWriteEntry("Window.SetMinSize") {
		return
	}
	w.applySizeLimits(minSize, w.meta.maxSize)
}

// SetMaxSize updates the maximum logical content size while preserving the
// current minimum size constraint.
func (w *Window) SetMaxSize(maxSize Size) {
	if !w.checkMetaWriteEntry("Window.SetMaxSize") {
		return
	}
	w.applySizeLimits(w.meta.minSize, maxSize)
}

// SetSizeLimits updates normalized min/max logical content size constraints.
// On headless windows in WindowStateNormal, the current viewport is clamped
// immediately without caching a synthetic normal size (ADR-066 §4.8).
func (w *Window) SetSizeLimits(minSize, maxSize Size) {
	if !w.checkMetaWriteEntry("Window.SetSizeLimits") {
		return
	}
	w.applySizeLimits(minSize, maxSize)
}

func (w *Window) applySizeLimits(minSize, maxSize Size) {
	pw, permit := w.acquireWindowOutbound()
	if permit == outboundAborted {
		return
	}
	minW, minH, maxW, maxH := platform.NormalizeSizeLimits(minSize.Width, minSize.Height, maxSize.Width, maxSize.Height)
	nextMin := Size{Width: minW, Height: minH}
	nextMax := Size{Width: maxW, Height: maxH}
	if w.meta.minSize == nextMin && w.meta.maxSize == nextMax {
		return
	}
	w.meta.minSize = nextMin
	w.meta.maxSize = nextMax
	if permit == outboundNative {
		if slw, ok := pw.(platform.SizeLimitsWindow); ok {
			slw.SetSizeLimits(minW, minH, maxW, maxH)
		}
		return
	}
	if w.meta.headlessState == WindowStateNormal && w.pipeline != nil {
		cw, ch := platform.ClampContentSize(w.pipeline.viewWidth, w.pipeline.viewHeight, minW, minH, maxW, maxH)
		w.applyHeadlessViewportSize(cw, ch)
	}
}

// SetSize requests a new logical content size while in WindowStateNormal.
// Non-positive or non-finite dimensions are ignored as a whole.
func (w *Window) SetSize(size Size) {
	if !w.checkMetaWriteEntry("Window.SetSize") {
		return
	}
	pw, permit := w.acquireWindowOutbound()
	if permit == outboundAborted {
		return
	}
	if !(size.Width > 0) || !isFinite(size.Width) || !(size.Height > 0) || !isFinite(size.Height) {
		return
	}
	if w.currentWindowState() != WindowStateNormal {
		return
	}
	if !ffiOutboundAllowed() {
		return
	}
	cw, ch := platform.ClampContentSize(
		size.Width, size.Height,
		w.meta.minSize.Width, w.meta.minSize.Height,
		w.meta.maxSize.Width, w.meta.maxSize.Height,
	)
	if permit == outboundNative {
		if gw, ok := pw.(platform.GeometryWindow); ok {
			gw.SetSize(cw, ch)
		}
		return
	}
	w.applyHeadlessViewportSize(cw, ch)
}

func (w *Window) setHeadlessWindowState(state WindowState) {
	if !w.checkMetaWriteEntry("Window.SetWindowState") {
		return
	}
	if state > WindowStateMinimized {
		return
	}
	w.meta.headlessState = state
}
