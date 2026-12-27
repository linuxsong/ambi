package dev

import (
	"errors"
	"time"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/corebridge"
)

var errNilHeadless = errors.New("dev: headless handle is nil")

type headlessConfig struct {
	cfg corebridge.HeadlessConfig
}

// HeadlessOption configures a Headless window created by NewHeadless or
// NewHeadlessApp.
type HeadlessOption func(*headlessConfig)

// WithRoot sets the root element rendered by the headless window.
func WithRoot(root core.Element) HeadlessOption {
	return func(c *headlessConfig) {
		c.cfg.Root = root
	}
}

// WithSize sets the logical viewport width and height in device-independent
// pixels. Non-positive or non-finite values fall back to 640x480.
func WithSize(width, height float32) HeadlessOption {
	return func(c *headlessConfig) {
		c.cfg.Width = width
		c.cfg.Height = height
	}
}

// WithScale sets the display scale factor. Non-positive or non-finite values
// fall back to 1.0.
func WithScale(scale float32) HeadlessOption {
	return func(c *headlessConfig) {
		c.cfg.Scale = scale
	}
}

// WithManualClock enables deterministic manual clock mode starting at the Unix
// epoch.
func WithManualClock() HeadlessOption {
	return func(c *headlessConfig) {
		c.cfg.ManualClock = true
	}
}

// WithLocale configures the preferred BCP 47 locale tag for text shaping and
// layout.
func WithLocale(tag string) HeadlessOption {
	return func(c *headlessConfig) {
		c.cfg.Locale = tag
	}
}

// WithDirection sets the window's base inline layout direction.
func WithDirection(dir core.LayoutDirection) HeadlessOption {
	return func(c *headlessConfig) {
		c.cfg.Direction = mapConfigDirection(dir)
	}
}

// WithVerifyIncremental explicitly enables or disables the incremental
// equivalence oracle, overriding AMBI_VERIFY_INCREMENTAL for this headless
// window without mutating process-global environment variables.
func WithVerifyIncremental(enabled bool) HeadlessOption {
	return func(c *headlessConfig) {
		c.cfg.VerifyIncremental = enabled
		c.cfg.VerifyIncrementalSet = true
	}
}

// WithAllowDuplicateIDs controls whether duplicate explicit .ID() values among
// active non-hidden nodes in the same scope are allowed. It defaults to false
// so tests fail deterministically on ambiguous IDs.
func WithAllowDuplicateIDs(allow bool) HeadlessOption {
	return func(c *headlessConfig) {
		c.cfg.AllowDuplicateIDs = allow
	}
}

func mapConfigDirection(dir core.LayoutDirection) uint8 {
	switch dir {
	case core.LayoutDirectionLeftToRight:
		return corebridge.LayoutDirectionLeftToRight
	case core.LayoutDirectionRightToLeft:
		return corebridge.LayoutDirectionRightToLeft
	default:
		return corebridge.LayoutDirectionAutomatic
	}
}

func applyOptions(hc *headlessConfig, opts []HeadlessOption) {
	for _, opt := range opts {
		if opt != nil {
			opt(hc)
		}
	}
}

// FrameCounters records monotonic frame pipeline counters for a Headless window.
type FrameCounters struct {
	Renders            uint64
	Layouts            uint64
	Paints             uint64
	PathRasterizations uint64
}

// Headless drives a core window without creating a native OS window.
type Headless struct {
	handle corebridge.HeadlessHandle
}

// NewHeadless creates a headless window owning a newly created *core.App and
// renders its initial frame before returning. The default viewport is 640x480
// at 1.0x scale.
func NewHeadless(root core.Element, opts ...HeadlessOption) *Headless {
	var hc headlessConfig
	hc.cfg.Root = root
	applyOptions(&hc, opts)
	h := &Headless{handle: corebridge.NewHeadless(hc.cfg)}
	ensureSoftwareScreenshotFactory(corebridge.AppBridge(h.App()))
	return h
}

// NewHeadlessApp creates a headless window attached to an existing *core.App
// and renders its initial frame before returning. Close does not destroy app.
// It panics if app is nil or already closed. Use WithRoot to supply the root
// element.
func NewHeadlessApp(app *core.App, opts ...HeadlessOption) *Headless {
	if app == nil {
		panic("dev: NewHeadlessApp requires a non-nil *core.App")
	}
	var hc headlessConfig
	hc.cfg.App = app
	applyOptions(&hc, opts)
	h := &Headless{handle: corebridge.NewHeadless(hc.cfg)}
	ensureSoftwareScreenshotFactory(corebridge.AppBridge(h.App()))
	return h
}

func (h *Headless) isNil() bool {
	return h == nil || h.handle == nil
}

// Close closes the headless window and releases its resources. Close is
// idempotent and safe to call on nil or zero-value receivers. It destroys the
// *core.App only when created by NewHeadless, never when supplied to
// NewHeadlessApp.
func (h *Headless) Close() {
	if h.isNil() {
		return
	}
	h.handle.Close()
}

// App returns the *core.App associated with this headless window, or nil for a
// nil or zero-value receiver.
func (h *Headless) App() *core.App {
	if h.isNil() {
		return nil
	}
	app, _ := h.handle.App().(*core.App)
	return app
}

// Window returns the underlying *core.Window, or nil for a nil or zero-value
// receiver.
func (h *Headless) Window() *core.Window {
	if h.isNil() {
		return nil
	}
	win, _ := h.handle.Window().(*core.Window)
	return win
}

// Run invokes fn with the window's *core.App (if fn is non-nil), drains queued
// microtasks, and runs a frame if any dirty work exists. Passing nil behaves
// like Frame. For a nil or zero-value receiver, Run returns immediately without
// invoking fn.
func (h *Headless) Run(fn func(app *core.App)) {
	if h.isNil() {
		return
	}
	if fn == nil {
		h.handle.Run(nil)
		return
	}
	h.handle.Run(func(app any) {
		a, _ := app.(*core.App)
		fn(a)
	})
}

// Frame drains queued microtasks and executes a frame if any dirty work exists.
func (h *Headless) Frame() {
	if h.isNil() {
		return
	}
	h.handle.Frame()
}

// Settle repeatedly drains queued microtasks and executes Frame until the
// window has no pending post work, lifecycle work, frame work, drainable input,
// or in-flight window-bound async work (Cx.Task and Resource[T]), up to a
// bounded frame limit (64 frames) and async wait timeout (5s default). On
// timeout, Settle records a window diagnostic error and returns without
// canceling background tasks. Unlike Frame, Settle panics with a lifecycle
// error when called inside a non-settleable context (such as Batch, pointer
// dispatch, Window.Run, post callback, or OnError).
func (h *Headless) Settle() {
	if h.isNil() {
		return
	}
	h.handle.Settle()
}

// Advance moves the headless window's manual clock forward by d, executing due
// timers in chronological order and settling frame work at each boundary.
// It is a safe no-op for nil, zero-value, closed, or non-manual-clock windows.
// Under manual clock mode, a negative d records an ErrInvalidInput error without
// advancing the clock.
func (h *Headless) Advance(d time.Duration) {
	if h.isNil() {
		return
	}
	h.handle.Advance(d)
}

// Animating reports whether this headless window currently has active visible
// frame-clock animation consumers. It returns false for nil, zero-value, closed,
// or hidden windows, and does not count pending Cx.After timers.
func (h *Headless) Animating() bool {
	if h.isNil() {
		return false
	}
	return h.handle.Animating()
}

// FocusedNode returns the currently committed focused NodeID for this window,
// or 0 for nil, zero-value, closed, or unfocused windows.
func (h *Headless) FocusedNode() core.NodeID {
	if h.isNil() {
		return 0
	}
	return core.NodeID(h.handle.FocusedNode())
}

// FocusVisible reports whether the committed focus ring is currently visible.
func (h *Headless) FocusVisible() bool {
	if h.isNil() {
		return false
	}
	return h.handle.FocusVisible()
}

// ModalActive reports whether the window currently has an active independent
// modal overlay. It returns false for nil, zero-value, or closed windows.
func (h *Headless) ModalActive() bool {
	if h.isNil() {
		return false
	}
	return h.handle.ModalActive()
}

// Focus queues a programmatic focus request (with focusVisible=true) without
// automatically running a frame. Call Frame or Settle to commit the transition.
func (h *Headless) Focus(id core.NodeID) {
	if h.isNil() {
		return
	}
	h.handle.Focus(uint64(id))
}

// Blur queues an explicit focus clear request without automatically running a
// frame. Call Frame or Settle to commit the transition.
func (h *Headless) Blur() {
	if h.isNil() {
		return
	}
	h.handle.Blur()
}

// Resize updates the logical viewport dimensions and scale factor and renders a
// frame when any positive finite value changes.
func (h *Headless) Resize(width, height, scale float32) {
	if h.isNil() {
		return
	}
	h.handle.Resize(width, height, scale)
}

// Errors returns accumulated diagnostic errors, including duplicate ID errors
// and the most recent incremental verification mismatch. After Close, it
// continues returning the snapshot recorded before shutdown.
func (h *Headless) Errors() []error {
	if h.isNil() {
		return nil
	}
	return h.handle.Errors()
}

// EnableManualClock switches this headless window to manual clock mode.
func (h *Headless) EnableManualClock() {
	if h.isNil() {
		return
	}
	h.handle.EnableManualClock()
}

// HitTest returns the topmost visible node at pt in window logical coordinates.
// It returns (0, false) for nil, zero-value, or closed windows, non-finite
// coordinates, and misses.
func (h *Headless) HitTest(pt core.Point) (core.NodeID, bool) {
	if h.isNil() {
		return 0, false
	}
	id, ok := h.handle.HitTest(pt.X, pt.Y)
	return core.NodeID(id), ok
}

// Counters returns the monotonic frame pipeline counters recorded for this
// headless window.
func (h *Headless) Counters() FrameCounters {
	if h.isNil() {
		return FrameCounters{}
	}
	c := h.handle.Counters()
	return FrameCounters{
		Renders:            c.Renders,
		Layouts:            c.Layouts,
		Paints:             c.Paints,
		PathRasterizations: c.PathRasterizations,
	}
}

// VerifyIncremental compares the current settled frame against a clean full
// rebuild oracle. It returns an error when h is nil, zero-value, closed, has
// unsettled work, or diverges from the oracle.
func (h *Headless) VerifyIncremental() error {
	if h.isNil() {
		return errNilHeadless
	}
	return h.handle.VerifyIncremental()
}
