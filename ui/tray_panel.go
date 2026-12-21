package ui

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	defaultTrayPanelWidth          float32 = 320
	defaultTrayPanelHeight         float32 = 420
	defaultTrayPanelMinHeight      float32 = 1
	defaultTrayPanelMaxHeight      float32 = 640
	defaultTrayPanelWorkAreaRatio  float32 = 0.8
	trayPanelFitHeightEpsilon      float32 = 0.5
	trayPanelFitMaxResizesPerBurst         = 4
	maxPendingFitHeights                   = 16
	trayPanelFitPendingTTL                 = 200 * time.Millisecond
)

// TrayPanelOptions configures a popup panel attached to a Tray.
type TrayPanelOptions struct {
	// Width and Height set the panel's logical dimensions (default 320x420 if <= 0).
	// When FitContent is true, Height is ignored and panel height tracks the
	// content's natural height clamped to [MinHeight, MaxHeight] and the target
	// display's usable work area.
	Width, Height float32
	// FitContent sizes the panel's height automatically to fit Root's content
	// at Width, using MinHeight and MaxHeight as logical height bounds.
	FitContent bool
	// MinHeight and MaxHeight bound panel height when FitContent is true.
	// Non-positive MinHeight defaults to 1; non-positive MaxHeight defaults to
	// 80% of the target display's work area height (or 640 when unknown).
	MinHeight, MaxHeight float32
	// Root supplies the View rendered inside the panel. Its window runtime is
	// created lazily on first open and preserved while hidden.
	Root View
	// KeepOpenOnDeactivate disables automatic hiding when the panel loses focus
	// (clicking outside). Default false hides the panel on deactivation.
	KeepOpenOnDeactivate bool
	// OnOpenChange runs on the UI thread when the panel transitions between open
	// and closed.
	OnOpenChange func(open bool)
}

type pendingFitHeight struct {
	height float32
	at     time.Time
}

type trayShowPhase uint8

const (
	trayShowIdle trayShowPhase = iota
	trayShowPendingOpen
	trayShowPendingRefit
	trayShowOpening
)

type trayCloseSettlement struct {
	closeGen uint64
	plan     teardownPlan
}

type trayPanel struct {
	tray                  *Tray
	id                    string
	opts                  TrayPanelOptions
	rt                    *windowRuntime
	plat                  platform.TrayPanel
	open                  bool
	destroyed             bool
	openGen               uint64
	closeGen              uint64
	fitHeight             float32
	fitWidth              float32
	fitWorkAreaH          float32
	fitHeadlessWorkAreaH  float32
	fitConstrained        bool
	fitConstrainedHeight  float32
	fitConstrainedContent float32
	fitApplyingSize       bool
	fitApplySawResized    bool
	fitBurstCount         int
	fitOscillationLocked  bool
	fitAnchor             *platform.TrayAnchor
	fitPendingHeights     []pendingFitHeight
	showPhase             trayShowPhase
	pendingClose          *trayCloseSettlement
	transitionDepth       int
}

func isFinite32(v float32) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}

func normalizeTrayPanelOptions(opts TrayPanelOptions) (TrayPanelOptions, error) {
	if opts.Root == nil {
		return TrayPanelOptions{}, errors.New("panel has no Root")
	}
	if !isFinite32(opts.Width) || !isFinite32(opts.Height) || !isFinite32(opts.MinHeight) || !isFinite32(opts.MaxHeight) {
		return TrayPanelOptions{}, errors.New("panel dimensions must be finite")
	}
	if opts.MinHeight < 0 || opts.MaxHeight < 0 {
		return TrayPanelOptions{}, errors.New("panel MinHeight and MaxHeight must be non-negative")
	}
	if opts.MinHeight > 0 && opts.MaxHeight > 0 && opts.MinHeight > opts.MaxHeight {
		return TrayPanelOptions{}, errors.New("panel MinHeight exceeds MaxHeight")
	}
	if opts.Width <= 0 {
		opts.Width = defaultTrayPanelWidth
	}
	if !opts.FitContent && opts.Height <= 0 {
		opts.Height = defaultTrayPanelHeight
	}
	return opts, nil
}

func resolveTrayPanelFitBounds(opts TrayPanelOptions, workAreaH float32) (minH, maxH float32) {
	// Align integer bounds with math.Ceil so fractional MinHeight/MaxHeight values
	// never diverge from integer-grid backends such as Wayland (ceilTrayPanelDimension).
	minH = float32(math.Ceil(float64(max(defaultTrayPanelMinHeight, opts.MinHeight))))
	maxH = opts.MaxHeight
	if maxH <= 0 {
		if workAreaH > 0 {
			maxH = max(1, float32(math.Floor(float64(workAreaH*defaultTrayPanelWorkAreaRatio))))
		} else {
			maxH = defaultTrayPanelMaxHeight
		}
	} else {
		maxH = float32(math.Ceil(float64(maxH)))
	}
	if workAreaH > 0 {
		// Reserves 2*DefaultTrayPanelGap (8 px), which covers DesktopTrayPanelGap
		// (6 px) on edge-docked panels with at least 2 px spare opposite margin.
		usable := max(1, float32(math.Floor(float64(workAreaH-2*platform.DefaultTrayPanelGap))))
		maxH = min(maxH, usable)
	}
	if minH > maxH {
		minH = maxH
	}
	return minH, maxH
}

func snapTrayPanelFitHeight(measured, minH, maxH float32) float32 {
	lo := float32(math.Ceil(float64(minH)))
	hi := max(lo, float32(math.Ceil(float64(maxH))))
	if !isFinite32(measured) || measured <= 0 {
		return lo
	}
	return clampf(float32(math.Ceil(float64(measured))), lo, hi)
}

// SetPanel attaches, replaces, or removes (nil) the tray's popup panel.
// Invalid options keep the current panel unchanged, report to OnError, and
// return the error. Must be called on the UI thread.
func (t *Tray) SetPanel(opts *TrayPanelOptions) error {
	if t == nil {
		return nil
	}
	if !t.app.checkCanMutateLifecycle("Tray.SetPanel") {
		return nil
	}
	if opts != nil && t.app.closingOrFatal() {
		err := errors.New("ui: Tray.SetPanel: application is quitting")
		t.app.reportError(err)
		return err
	}
	var normalized TrayPanelOptions
	if opts != nil {
		var err error
		normalized, err = normalizeTrayPanelOptions(*opts)
		if err != nil {
			err = fmt.Errorf("ui: Tray.SetPanel: %w", err)
			t.app.reportError(err)
			return err
		}
	}
	if t.closed {
		return nil
	}
	old := t.panel
	if opts == nil {
		t.opts.Panel = nil
		t.panel = nil
	} else {
		copied := normalized
		t.opts.Panel = &copied
		t.panel = &trayPanel{
			tray: t,
			id:   t.id + "/panel",
			opts: copied,
		}
	}
	// Update platform state and detach the previous panel before calling
	// destroy(), so any re-entrant OpenPanel/SetPanel inside OnOpenChange(false)
	// sees the new panel rather than reviving or overwriting the old one.
	t.update()
	if old != nil {
		old.destroy()
	}
	return nil
}

// OpenPanel shows and focuses the tray's popup panel. Calling it while already
// open re-aligns and focuses the panel without firing OnOpenChange again. It is
// a no-op when no panel is configured or the tray is closed.
func (t *Tray) OpenPanel() {
	if t == nil {
		return
	}
	if !t.app.checkCanMutateLifecycle("Tray.OpenPanel") {
		return
	}
	if t.closed || t.panel == nil {
		return
	}
	t.panel.openAt(t.activeAnchor)
}

// ClosePanel hides the tray's popup panel while preserving its View and
// element state. It is a no-op when closed or without a panel.
func (t *Tray) ClosePanel() {
	if t == nil {
		return
	}
	if !t.app.checkCanMutateLifecycle("Tray.ClosePanel") {
		return
	}
	if t.closed || t.panel == nil {
		return
	}
	t.panel.close()
}

// TogglePanel opens the tray's popup panel when closed and closes it when open.
func (t *Tray) TogglePanel() {
	if t == nil {
		return
	}
	if !t.app.checkCanMutateLifecycle("Tray.TogglePanel") {
		return
	}
	t.togglePanelAt(t.activeAnchor)
}

func (t *Tray) togglePanelAt(anchor *platform.TrayAnchor) {
	if t.closed || t.panel == nil {
		return
	}
	if t.panel.open {
		t.panel.close()
		return
	}
	if t.panel.showPhase == trayShowPendingOpen {
		t.panel.cancelPendingOpen()
		return
	}
	t.panel.openAt(anchor)
}

// PanelOpen reports whether the tray's popup panel is currently open.
func (t *Tray) PanelOpen() bool {
	return !t.closed && t.panel != nil && t.panel.open
}

// SetPanelSize changes the popup panel's logical dimensions and re-anchors it.
// Non-positive dimensions fall back to the default size. When FitContent is
// enabled, height is ignored and only width is updated before re-fitting height.
func (t *Tray) SetPanelSize(width, height float32) {
	if t.closed || t.panel == nil {
		return
	}
	p := t.panel
	if !isFinite32(width) || width <= 0 {
		width = defaultTrayPanelWidth
	}
	if p.opts.FitContent {
		p.opts.Width = width
		if t.opts.Panel != nil {
			t.opts.Panel.Width = width
		}
		p.resetFitLimits()
		if p.rt == nil || p.rt.closed {
			return
		}
		if !p.open {
			if width != p.rt.width {
				if p.plat != nil {
					p.applyFittedSize(width, p.rt.height)
					p.rt.needsFrame = true
					p.rt.metricInvalidated()
				} else {
					p.rt.width = width
					p.rt.invalidateWindowViews(true, false)
					p.rt.needsFrame = true
					p.rt.metricInvalidated()
				}
			}
			return
		}
		if width != p.rt.width {
			p.applyFittedSize(width, p.rt.height)
		}
		p.rt.markDirty()
		return
	}
	if !isFinite32(height) || height <= 0 {
		height = defaultTrayPanelHeight
	}
	p.opts.Width, p.opts.Height = width, height
	if t.opts.Panel != nil {
		t.opts.Panel.Width, t.opts.Panel.Height = width, height
	}
	if p.rt == nil || p.rt.closed {
		return
	}
	if p.plat != nil {
		p.plat.SetContentSize(width, height)
		return
	}
	if p.open {
		(*platformHandler)(p.rt).Resized(width, height, p.rt.scale)
		return
	}
	// While hidden, keep the panel frozen with zero frame scheduling and lay out
	// at the updated size on next open.
	if width != p.rt.width || height != p.rt.height {
		p.rt.width, p.rt.height = width, height
		p.rt.invalidateWindowViews(true, false)
		p.rt.needsFrame = true
		p.rt.metricInvalidated()
	}
}

func (p *trayPanel) refreshFitWorkArea(anchor *platform.TrayAnchor) bool {
	if p == nil || p.destroyed || !p.opts.FitContent {
		return false
	}
	var nextH float32
	if wa, ok := p.plat.(platform.TrayPanelWorkArea); ok {
		if _, h, ok := wa.WorkAreaSize(anchor); ok && isFinite32(h) && h > 0 {
			nextH = h
		}
	} else if p.plat == nil {
		nextH = p.fitHeadlessWorkAreaH
	}
	if nextH == p.fitWorkAreaH {
		return false
	}
	p.fitWorkAreaH = nextH
	return true
}

func (p *trayPanel) fitLayoutSpec() fitPanelLayout {
	if p == nil || p.destroyed || !p.opts.FitContent {
		return fitPanelLayout{}
	}
	if p.fitConstrained || p.fitOscillationLocked {
		return fitPanelLayout{enabled: true}
	}
	minH, maxH := resolveTrayPanelFitBounds(p.opts, p.fitWorkAreaH)
	return fitPanelLayout{enabled: true, active: true, minH: minH, maxH: maxH}
}

func (p *trayPanel) setFitAnchor(anchor *platform.TrayAnchor) {
	if anchor == nil {
		p.fitAnchor = nil
		return
	}
	copied := *anchor
	p.fitAnchor = &copied
}

func (p *trayPanel) resetFitLimits() {
	p.fitConstrained = false
	p.fitConstrainedHeight = 0
	p.fitConstrainedContent = 0
	p.fitOscillationLocked = false
	p.fitBurstCount = 0
	p.fitPendingHeights = nil
}

func (p *trayPanel) now() time.Time {
	if p != nil && p.tray != nil && p.tray.app != nil {
		return p.tray.app.now()
	}
	return time.Now()
}

func (p *trayPanel) prunePendingFitHeights(now time.Time) {
	if len(p.fitPendingHeights) == 0 {
		return
	}
	keep := 0
	for _, entry := range p.fitPendingHeights {
		if now.Sub(entry.at) <= trayPanelFitPendingTTL {
			p.fitPendingHeights[keep] = entry
			keep++
		}
	}
	if keep == 0 {
		p.fitPendingHeights = nil
		return
	}
	clear(p.fitPendingHeights[keep:])
	p.fitPendingHeights = p.fitPendingHeights[:keep]
}

func (p *trayPanel) recordPendingFitHeight(height float32) {
	if p.plat == nil || !p.opts.FitContent || !isFinite32(height) || height <= 0 {
		return
	}
	now := p.now()
	p.prunePendingFitHeights(now)
	if n := len(p.fitPendingHeights); n > 0 && absDiff(p.fitPendingHeights[n-1].height, height) <= trayPanelFitHeightEpsilon {
		p.fitPendingHeights[n-1].at = now
		return
	}
	entry := pendingFitHeight{height: height, at: now}
	if len(p.fitPendingHeights) >= maxPendingFitHeights {
		copy(p.fitPendingHeights, p.fitPendingHeights[1:])
		p.fitPendingHeights[len(p.fitPendingHeights)-1] = entry
		return
	}
	p.fitPendingHeights = append(p.fitPendingHeights, entry)
}

func (p *trayPanel) consumePendingFitHeight(height float32, staleOnly bool) (matched, morePending bool) {
	p.prunePendingFitHeights(p.now())
	for i := range p.fitPendingHeights {
		if absDiff(height, p.fitPendingHeights[i].height) <= trayPanelFitHeightEpsilon {
			morePending = i < len(p.fitPendingHeights)-1
			if staleOnly && !morePending {
				return false, false
			}
			rest := p.fitPendingHeights[i+1:]
			if len(rest) == 0 {
				p.fitPendingHeights = nil
			} else {
				copy(p.fitPendingHeights, rest)
				clear(p.fitPendingHeights[len(rest):])
				p.fitPendingHeights = p.fitPendingHeights[:len(rest)]
			}
			return true, morePending
		}
	}
	return false, false
}

func (p *trayPanel) discardStaleFitResize(height float32) bool {
	if p == nil || p.destroyed || !p.opts.FitContent || !p.open {
		return false
	}
	matched, _ := p.consumePendingFitHeight(height, true)
	return matched
}

func (p *trayPanel) ackFitResize(height float32) {
	if p == nil || p.destroyed || !p.opts.FitContent || !p.open {
		return
	}
	p.consumePendingFitHeight(height, false)
}

func (p *trayPanel) expectsAsyncResizeReceipts() bool {
	if p == nil || p.plat == nil {
		return false
	}
	if async, ok := p.plat.(platform.TrayPanelAsyncResize); ok && async.AsyncResizeReceipts() {
		return true
	}
	return false
}

func (p *trayPanel) applyFittedSize(width, height float32) {
	if p == nil || p.destroyed || p.rt == nil || p.rt.closed {
		return
	}
	w := p.rt
	prevApplying := p.fitApplyingSize
	prevSawResized := p.fitApplySawResized
	p.fitApplyingSize = true
	p.fitApplySawResized = false
	defer func() {
		p.fitApplyingSize = prevApplying
		p.fitApplySawResized = prevSawResized
	}()
	if p.plat != nil {
		prevW, prevH := w.width, w.height
		if anchored, ok := p.plat.(platform.TrayPanelAnchoredSizing); ok {
			anchored.SetContentSizeAt(width, height, p.fitAnchor)
		} else {
			p.plat.SetContentSize(width, height)
		}
		if p.destroyed || w.closed {
			return
		}
		sawSync := p.fitApplySawResized
		sizeRequested := width != prevW || absDiff(height, prevH) > trayPanelFitHeightEpsilon
		// Hidden pre-show sizing (!p.open) never enqueues async receipts. In
		// open state, record pending heights when the backend declares delayed
		// asynchronous configure receipts (X11/Wayland hybrid model) or did not
		// emit Resized synchronously; true synchronous backends (darwin/win32)
		// stay out of fitPendingHeights.
		if p.open && sizeRequested && (p.expectsAsyncResizeReceipts() || !sawSync) {
			p.recordPendingFitHeight(height)
		}
		if !sawSync {
			// Hidden panels or deferred-configure backends do not emit Resized
			// synchronously from SetContentSize; keep runtime dimensions aligned.
			pw, ph, ps := p.plat.Size()
			if pw > 0 && ph > 0 {
				if ps <= 0 {
					ps = w.scale
				}
				(*platformHandler)(w).Resized(pw, ph, ps)
			}
		}
		return
	}
	(*platformHandler)(w).Resized(width, height, w.scale)
}

func (p *trayPanel) prepareFitBeforeShow() {
	if p == nil || p.destroyed || p.rt == nil || p.rt.closed || !p.opts.FitContent {
		return
	}
	w := p.rt
	wasOpen, openGen, closeGen := p.open, p.openGen, p.closeGen
	for range trayPanelFitMaxResizesPerBurst + 1 {
		if p.destroyed || w.closed || p.open != wasOpen || p.openGen != openGen || p.closeGen != closeGen ||
			p.tray == nil || p.tray.closed || p.tray.panel != p || p.fitConstrained || p.fitOscillationLocked ||
			!w.canProduceSyncFrame() {
			break
		}
		if w.presented != nil && !w.needsFrame && !w.app.values.hasPendingDerived() &&
			p.fitWidth == w.width &&
			w.presented.fitHeight > 0 && absDiff(w.presented.fitHeight, w.height) <= trayPanelFitHeightEpsilon {
			break
		}
		w.paintOnly, w.paintIDs = false, nil
		w.animOnly, w.repaint = false, false
		w.needsFrame = true
		w.metricInvalidated()
		w.produceFrame(true)
		if !p.open && !p.destroyed && !w.closed && (wasOpen || p.closeGen != closeGen) {
			// A callback inside produceFrame() closed the panel before the outer
			// commit() finished; re-freeze scheduling and clear any TextInput
			// re-synced by commit().
			w.freezeTrayPanelScheduling()
			break
		}
	}
}

func (p *trayPanel) handleFitResize(targetH float32) bool {
	if p == nil || p.destroyed || p.rt == nil || p.rt.closed || !p.opts.FitContent {
		return false
	}
	w := p.rt
	if p.fitBurstCount >= trayPanelFitMaxResizesPerBurst {
		p.fitOscillationLocked = true
		err := errors.New("ui: tray panel FitContent height did not stabilize; keeping current height")
		if w.building || w.interPass != nil || w.inProduceFrame() {
			w.deferError(err)
		} else {
			w.app.reportError(err)
		}
		return false
	}
	p.fitBurstCount++
	prevW, prevH := w.width, w.height
	needs := w.needsFrame
	p.applyFittedSize(p.opts.Width, targetH)
	if p.destroyed || w.closed {
		w.needsFrame = false
		return false
	}
	w.needsFrame = needs
	if absDiff(w.height, targetH) > trayPanelFitHeightEpsilon {
		p.fitConstrained = true
		p.fitConstrainedHeight = w.height
		p.fitConstrainedContent = targetH
		p.fitPendingHeights = nil
		return false
	}
	p.fitHeight = w.height
	p.fitWidth = w.width
	return absDiff(w.height, prevH) > trayPanelFitHeightEpsilon || absDiff(w.width, prevW) > trayPanelFitHeightEpsilon
}

func (p *trayPanel) noteExternalResize(width, height float32) {
	if p == nil || p.destroyed || !p.opts.FitContent || !p.open {
		return
	}
	matched, morePending := p.consumePendingFitHeight(height, false)
	if matched && (morePending || p.fitHeight <= 0 || absDiff(height, p.fitHeight) <= trayPanelFitHeightEpsilon) {
		return
	}
	if p.fitHeight > 0 && absDiff(height, p.fitHeight) > trayPanelFitHeightEpsilon {
		p.fitConstrained = true
		p.fitConstrainedHeight = height
		p.fitConstrainedContent = p.fitHeight
		p.fitPendingHeights = nil
	}
}

func (p *trayPanel) noteCommittedFitHeight(f *frame) {
	if p == nil || p.destroyed || p.rt == nil || p.rt.closed || !p.opts.FitContent || f == nil || f.repainted {
		return
	}
	w := p.rt
	if p.fitConstrained || p.fitOscillationLocked {
		return
	}
	if f.fitHeight > 0 && absDiff(f.fitHeight, w.height) <= trayPanelFitHeightEpsilon {
		p.fitWidth = w.width
		p.fitHeight = w.height
		if !w.needsFrame && !w.app.values.hasPendingDerived() {
			p.fitBurstCount = 0
		}
		return
	}
	if f.fitHeight > 0 && absDiff(f.fitHeight, w.height) > trayPanelFitHeightEpsilon && p.open {
		w.markDirty()
	}
}

func (p *trayPanel) ensureRuntime() bool {
	if p.rt != nil && !p.rt.closed {
		return true
	}
	a := p.tray.app
	if a.closingOrFatal() {
		return false
	}
	initW, initH := p.opts.Width, p.opts.Height
	if p.opts.FitContent {
		minH, maxH := resolveTrayPanelFitBounds(p.opts, p.fitWorkAreaH)
		initH = clampf(defaultTrayPanelHeight, minH, maxH)
	}
	w := newWindowRuntime(a, p.id, WindowOptions{
		Title:  p.tray.opts.Tooltip,
		Width:  initW,
		Height: initH,
		Hidden: true,
	}, p.opts.Root)
	w.trayPanel = p
	w.handle = nil
	if frameMetricsEnabled {
		a.profileWindow(w)
	}

	if a.plat != nil {
		tps, ok := a.plat.(platform.TrayPanelSupport)
		if !ok {
			w.closed = true
			w.clearComponentLifecycleOnClose()
			a.reportError(fmt.Errorf("ui: open tray panel: %w", platform.ErrUnsupported))
			return false
		}
		pp, err := tps.NewTrayPanel(p.tray.plat, platform.TrayPanelOptions{
			Width:      w.width,
			Height:     w.height,
			Appearance: a.resolvedWindowAppearance(),
		}, (*platformHandler)(w))
		if err != nil {
			w.closed = true
			w.clearComponentLifecycleOnClose()
			a.reportError(fmt.Errorf("ui: open tray panel: %w", err))
			return false
		}
		w.plat = pp
		p.plat = pp
		w.width, w.height, w.scale = pp.Size()
		w.updateBufferSize()
		w.logWindowSize()
		if a.executor != nil && a.executor.deferConfigure() {
			if req, ok := pp.(platform.InlinePresentationRequirement); ok && req.RequiresInlinePresentation() {
				a.fallbackToInline()
			}
		}
		if a.gpu != nil {
			a.beginWindowSurfaceOpen(w, pp.Target())
		}
	}
	p.rt = w
	w.syncFitPanelLayout()
	return true
}

func (p *trayPanel) openAt(anchor *platform.TrayAnchor) {
	p.openAtImpl(anchor, false)
}

func (p *trayPanel) beginTransition() {
	if p == nil {
		return
	}
	p.transitionDepth++
}

func (p *trayPanel) endTransition(completed bool) {
	if p == nil || p.transitionDepth <= 0 {
		return
	}
	p.transitionDepth--
	if p.transitionDepth != 0 || p.destroyed || p.rt == nil || p.rt.closed {
		return
	}
	w := p.rt
	if !completed {
		// Panic unwind: only schedule async waiter check when waiters exist
		// so zero-value nil-Platform spy tests keep their original panic intact.
		if len(w.waiters) > 0 && p.tray != nil && p.tray.app != nil {
			p.tray.app.post(func() {
				if !w.closed {
					w.resolveWaiters()
				}
			})
		}
		return
	}
	// Only settle pending global Derived when the panel has finished
	// closing into frozen idle outside any input/frame/commit phase.
	if w.frozenTrayPanel() && p.pendingClose == nil &&
		!w.inInputDispatch() && !w.inProduceFrame() && !w.building &&
		w.commitPhase == phaseIdle &&
		w.app != nil && w.app.values != nil && w.app.values.hasPendingDerived() {
		w.stabilizeDerived()
	}
	if !w.closed {
		w.resolveWaiters()
	}
	// If the panel froze while an outer input/frame/pendingClose still
	// gates waiters and that outer callback later panics (e.g.
	// ClosePanel(); panic()), schedule one bounded async waiter check
	// without changing abortInputDispatch's existing panic contract.
	if !w.closed && w.frozenTrayPanel() && len(w.waiters) > 0 && w.waiterGated() &&
		p.tray != nil && p.tray.app != nil {
		p.tray.app.post(func() {
			if !w.closed {
				w.resolveWaiters()
			}
		})
	}
}

func (p *trayPanel) withTransition(fn func()) {
	if p == nil {
		fn()
		return
	}
	p.beginTransition()
	completed := false
	defer func() {
		p.endTransition(completed)
	}()
	fn()
	completed = true
}

func (p *trayPanel) openAtImpl(anchor *platform.TrayAnchor, forceRefit bool) {
	p.withTransition(func() {
		p.openAtBody(anchor, forceRefit)
	})
}

func (p *trayPanel) openAtBody(anchor *platform.TrayAnchor, forceRefit bool) {
	if p.destroyed || p.tray.closed || p.tray.panel != p || p.tray.app.closingOrFatal() {
		p.showPhase = trayShowIdle
		return
	}
	if appModal := p.tray.app.activeAppModal(); appModal != nil {
		p.showPhase = trayShowIdle
		if p.open {
			p.close()
		} else {
			p.settlePendingCloseForModal()
		}
		if top := p.tray.app.topmostModalTarget(appModal); top != nil && !top.closed && !top.hidden && top.handle != nil {
			top.handle.Activate()
		}
		return
	}
	p.setFitAnchor(anchor)
	if p.showPhase == trayShowOpening {
		return
	}
	if p.open {
		p.pendingClose = nil
		if p.opts.FitContent && p.rt != nil && !p.rt.closed {
			workAreaChanged := p.refreshFitWorkArea(anchor)
			wasLimited := p.fitConstrained || p.fitOscillationLocked
			if forceRefit || p.showPhase == trayShowPendingRefit || workAreaChanged || wasLimited {
				if !p.rt.canProduceSyncFrame() {
					p.showPhase = trayShowPendingRefit
					p.rt.deferInputOrFrame()
					return
				}
				openGen, closeGen := p.openGen, p.closeGen
				p.resetFitLimits()
				// Set needsFrame without markDirty/RequestFrame so macOS
				// handleResize cannot synchronously re-enter deliverFrame
				// while prepareFitBeforeShow is building a frame.
				p.rt.needsFrame = true
				p.rt.metricInvalidated()
				p.runPrepareFitBeforeShow()
				if !p.open || p.openGen != openGen || p.closeGen != closeGen || p.destroyed || p.tray.closed || p.tray.panel != p || p.rt == nil || p.rt.closed {
					return
				}
				if p.rt.needsFrame || p.rt.app.values.hasPendingDerived() {
					if !p.rt.canProduceSyncFrame() {
						p.showPhase = trayShowPendingRefit
						p.rt.deferInputOrFrame()
						return
					}
					wasDirty := p.rt.needsFrame
					p.rt.markDirty()
					if wasDirty {
						p.rt.requestPlatformFrame()
					}
				}
			}
		}
		p.showPhase = trayShowIdle
		if p.plat != nil {
			p.plat.ShowAtTray(anchor)
		} else if p.rt != nil {
			p.tray.app.activateHeadlessRuntime(p.rt)
		}
		return
	}
	if p.opts.FitContent && p.refreshFitWorkArea(anchor) && p.rt != nil {
		p.rt.needsFrame = true
		p.rt.metricInvalidated()
	}
	if !p.ensureRuntime() {
		return
	}
	if p.opts.FitContent {
		if p.pendingClose != nil && p.rt != nil && !p.rt.closed {
			if !p.rt.canProduceSyncFrame() || !p.rt.canSettleTrayCloseNow() {
				p.showPhase = trayShowPendingOpen
				p.rt.deferInputOrFrame()
				return
			}
			openGen, closeGen := p.openGen, p.closeGen
			p.rt.drainPendingTrayCloses()
			if p.open || p.openGen != openGen || p.closeGen != closeGen || p.destroyed || p.tray.closed || p.tray.panel != p || p.rt == nil || p.rt.closed {
				return
			}
			if modal := p.tray.app.activeAppModal(); modal != nil {
				p.stopOpeningForModal(modal)
				return
			}
		}
		if p.refreshFitWorkArea(anchor) && p.rt != nil {
			p.rt.needsFrame = true
			p.rt.metricInvalidated()
		}
		if (p.fitConstrained || p.fitOscillationLocked) && p.rt != nil {
			p.rt.needsFrame = true
			p.rt.metricInvalidated()
		}
		if p.rt != nil && !p.rt.closed && !p.rt.canProduceSyncFrame() {
			p.showPhase = trayShowPendingOpen
			p.rt.deferInputOrFrame()
			return
		}
		openGen, closeGen := p.openGen, p.closeGen
		p.resetFitLimits()
		p.runPrepareFitBeforeShow()
		if p.open || p.openGen != openGen || p.closeGen != closeGen || p.destroyed || p.tray.closed || p.tray.panel != p || p.rt == nil || p.rt.closed {
			return
		}
		if !p.rt.canProduceSyncFrame() {
			p.showPhase = trayShowPendingOpen
			p.rt.deferInputOrFrame()
			return
		}
	}
	w := p.rt
	// Pre-show layout can open an application modal from OnSizeChange.
	// syncModalState cannot close a panel that is still being measured.
	if modal := w.app.activeAppModal(); modal != nil {
		p.stopOpeningForModal(modal)
		return
	}
	p.showPhase = trayShowIdle
	if p.pendingClose != nil && !w.closed {
		if !w.canSettleTrayCloseNow() {
			p.showPhase = trayShowPendingOpen
			w.deferInputOrFrame()
			return
		}
		settlement := p.pendingClose
		p.pendingClose = nil
		openGen, closeGen := p.openGen, p.closeGen
		if w.trayPanelClosingGen(settlement.closeGen) {
			w.deliverFrozenTrayClosePlan(settlement.closeGen, settlement.plan)
		}
		if p.open || p.openGen != openGen || p.closeGen != closeGen || p.destroyed || p.tray.closed || p.tray.panel != p || p.rt == nil || w.closed {
			return
		}
		if modal := w.app.activeAppModal(); modal != nil {
			if w.trayPanelClosingGen(settlement.closeGen) {
				p.pendingClose = &trayCloseSettlement{closeGen: settlement.closeGen}
			}
			p.stopOpeningForModal(modal)
			return
		}
	}
	w.pendingModalDismiss = false
	p.open = true
	p.openGen++
	openGen := p.openGen
	w.hidden = false
	w.platHidden = false
	if p.plat != nil {
		p.plat.ShowAtTray(anchor)
	} else {
		p.tray.app.activateHeadlessRuntime(w)
	}
	if !p.open || p.openGen != openGen || p.destroyed || p.tray.closed || p.tray.panel != p || w.closed {
		return
	}
	if w.presented == nil || w.presented.animating || w.needsFrame || w.visualStale || w.animating || len(w.animViews) > 0 || w.app.values.hasPendingDerived() {
		if len(w.animViews) > 0 || w.plat != nil && (w.animating || w.presented != nil && w.presented.animating) {
			w.stepAnimation()
		}
		if w.presented == nil || w.needsFrame || w.presented.animating || w.animating || len(w.animViews) > 0 || w.app.values.hasPendingDerived() {
			wasDirty := w.needsFrame
			w.markDirty()
			if wasDirty {
				w.requestPlatformFrame()
			}
		} else if w.visualStale {
			w.requestPlatformFrame()
		}
	}
	w.resumeScrollbars()
	w.resumeDelayWake()
	w.app.reconcileAnimatedWakes()
	if !w.visualStale {
		w.resumeFrameCallbacks()
	} else {
		w.drainPendingFrameCallbacks()
		w.pruneFrameCallbacks()
		w.frameCallbacks.paused = false
	}
	if w.plat != nil && w.presented != nil {
		w.syncTextInput(w.presented)
	}
	if p.opts.OnOpenChange != nil {
		p.opts.OnOpenChange(true)
		p.tray.app.invalidateRoots()
	}
}

func (w *windowRuntime) trayPanelClosingGen(gen uint64) bool {
	if w == nil || w.closed {
		return false
	}
	if p := w.trayPanel; p != nil {
		if p.open || p.destroyed || p.closeGen != gen || p.tray == nil || p.tray.closed || p.tray.panel != p {
			return false
		}
	}
	return true
}

func (p *trayPanel) cancelPendingOpen() {
	if p == nil || p.showPhase != trayShowPendingOpen {
		return
	}
	p.showPhase = trayShowIdle
	if p.pendingClose != nil && !p.destroyed && !p.open && p.rt != nil && !p.rt.closed {
		p.rt.deferInputOrFrame()
	}
}

func (p *trayPanel) runPrepareFitBeforeShow() {
	p.showPhase = trayShowOpening
	defer func() {
		if p.showPhase == trayShowOpening {
			p.showPhase = trayShowIdle
		}
	}()
	p.prepareFitBeforeShow()
}

func (p *trayPanel) settlePendingCloseForModal() {
	p.showPhase = trayShowIdle
	if p.pendingClose == nil || p.rt == nil || p.rt.closed {
		return
	}
	if p.rt.canProduceSyncFrame() && p.rt.canSettleTrayCloseNow() {
		p.rt.drainPendingTrayCloses()
	} else {
		p.rt.deferInputOrFrame()
	}
}

func (p *trayPanel) stopOpeningForModal(modal *windowRuntime) {
	w := p.rt
	p.showPhase = trayShowIdle
	if p.pendingClose != nil && w != nil && !w.closed {
		p.settlePendingCloseForModal()
	} else if w != nil && !w.closed {
		w.freezeTrayPanelScheduling()
	}
	if w != nil && !w.closed {
		w.bounceModalBlock(w.app.topmostModalTarget(modal), false)
	}
}

func (p *trayPanel) close() {
	p.withTransition(p.closeBody)
}

func (p *trayPanel) closeBody() {
	if p.destroyed {
		return
	}
	if p.showPhase == trayShowPendingOpen {
		p.cancelPendingOpen()
		if !p.open {
			return
		}
	}
	gen, settlement, ok := p.freezeForClosePhaseA()
	if !ok {
		return
	}
	p.finishClosePhaseB(gen, settlement)
}

// freezeForClosePhaseA executes the callback-free, outbound-free in-memory
// freeze portion of closing an open tray panel. Callers must hold
// p.beginTransition()/p.endTransition across Phase A -> Phase B.
func (p *trayPanel) freezeForClosePhaseA() (uint64, *trayCloseSettlement, bool) {
	if p == nil || p.destroyed || !p.open {
		return 0, nil, false
	}
	p.open = false
	p.showPhase = trayShowIdle
	p.closeGen++
	gen := p.closeGen
	p.fitPendingHeights = nil
	w := p.rt
	var settlement *trayCloseSettlement
	if w != nil && !w.closed {
		// Mark hidden, stop background timers, and complete Stage 1 pure-memory
		// retirement before HidePanel/callbacks so frozenTrayPanel() is immediately
		// true and stale captures/locks cannot survive into HidePanel().
		w.hidden = true
		w.platHidden = true
		w.pendingModalDismiss = false
		w.invalidatePendingInputsForHide()
		plan := w.retireAllInternal(retireTrayFreeze)
		w.commitModalDirtyOnly(&plan)
		settlement = &trayCloseSettlement{closeGen: gen, plan: plan}
		p.pendingClose = settlement
		w.pauseFrameCallbacks()
		w.stopScrollbarTimer()
		w.stopDelayWakeTimer()
		w.delayWakePending = false
		w.stopOccludedAnimTimer()
		w.animThrottledPending = false
		w.stopOcclusionRetries()
		w.markHostFramesStalePhaseA()
		if w.app != nil && w.app.executor != nil {
			w.app.executor.disallowWindowPresent(w)
		}
	}
	return gen, settlement, true
}

// finishClosePhaseB executes platform HidePanel, deactivation, layer/plan
// settlement, and OnOpenChange(false) outside Phase A.
func (p *trayPanel) finishClosePhaseB(gen uint64, settlement *trayCloseSettlement) {
	if p == nil {
		return
	}
	w := p.rt
	handedOff := false
	defer func() {
		if !handedOff && settlement != nil && p.pendingClose == settlement {
			p.pendingClose = nil
		}
	}()
	if w != nil && !w.closed && w.modalGates&modalGateStaleHost != 0 {
		w.modalGates &^= modalGateStaleHost
		w.invalidateStaleHostFrames()
	}
	if w != nil && w.trayPanelClosingGen(gen) && w.app != nil && w.app.executor != nil {
		w.app.executor.revokeWindow(w)
	}
	if w != nil && w.app != nil {
		w.app.reconcileAnimatedWakes()
	}
	if p.plat != nil && !p.destroyed && !p.open && p.closeGen == gen {
		p.plat.HidePanel()
	}
	if w != nil && w.trayPanelClosingGen(gen) {
		w.setActive(false)
	}
	p.settleClosePhaseB(w, gen, &handedOff)
	if !p.open && p.closeGen == gen && p.opts.OnOpenChange != nil {
		p.opts.OnOpenChange(false)
		if p.tray != nil && p.tray.app != nil && !p.tray.app.quitting {
			p.tray.app.invalidateRoots()
		}
	}
}

func (p *trayPanel) settleClosePhaseB(w *windowRuntime, gen uint64, handedOff *bool) {
	if p.pendingClose == nil || p.pendingClose.closeGen != gen {
		return
	}
	if w == nil || !w.trayPanelClosingGen(gen) {
		p.pendingClose = nil
		return
	}
	if !w.canProduceSyncFrame() || p.showPhase == trayShowPendingOpen {
		// Defer synchronous reset/flush and freeze until the outer
		// input dispatch or produceFrame() exits so resetForTrayPanelCloseWith()
		// can flush dismissed layers and pending state changes cleanly.
		*handedOff = true
		w.deferInputOrFrame()
		return
	}
	cur := p.pendingClose
	p.pendingClose = nil
	*handedOff = true
	w.resetForTrayPanelCloseWith(cur.closeGen, cur.plan)
	if p.pendingClose == nil && p.showPhase != trayShowPendingOpen && w.trayPanelClosingGen(gen) {
		w.freezeTrayPanelScheduling()
	}
}

func (p *trayPanel) destroy() {
	if p == nil || p.destroyed {
		return
	}
	p.destroyed = true
	p.showPhase = trayShowIdle
	p.pendingClose = nil
	wasOpen := p.open
	p.open = false
	if wasOpen {
		p.closeGen++
	}
	p.fitAnchor = nil
	p.fitPendingHeights = nil
	rt, plat := p.rt, p.plat
	p.rt, p.plat = nil, nil
	if rt != nil && p.tray != nil && p.tray.app != nil {
		p.tray.app.trackClosingTrayPanel(rt)
		defer p.tray.app.untrackClosingTrayPanel(rt)
	}
	if plat != nil {
		plat.Close()
	}
	if rt != nil {
		if !rt.closed {
			rt.closeRuntime()
		} else {
			rt.resetPathDerivedCache()
			rt.discardPaths()
		}
	}
	if wasOpen && p.opts.OnOpenChange != nil {
		p.opts.OnOpenChange(false)
		if !p.tray.app.quitting {
			p.tray.app.invalidateRoots()
		}
	}
}

func (w *windowRuntime) resetForTrayPanelClose(closeGen uint64) {
	w.resetForTrayPanelCloseWith(closeGen, w.retireAllInternal(retireTrayFreeze))
}

func (w *windowRuntime) deliverFrozenTrayClosePlan(closeGen uint64, plan teardownPlan) bool {
	w.deliverTeardownHostIMEAndTextInput(&plan, closeGen)
	if !w.trayPanelClosingGen(closeGen) {
		return false
	}
	w.deliverHostLeavePlan(&plan, 0, closeGen)
	if !w.trayPanelClosingGen(closeGen) {
		return false
	}
	w.applyTeardownPaintAndDirty(&plan)
	if !w.trayPanelClosingGen(closeGen) {
		return false
	}
	w.dispatchFrozenHoverLeaves(plan.frozenHoverLeaves, closeGen)
	if !w.trayPanelClosingGen(closeGen) {
		return false
	}
	if plan.hasDragEnd {
		w.dispatchFrozenDragEnd(plan.dragEnd, closeGen, false)
		if !w.trayPanelClosingGen(closeGen) {
			return false
		}
	}
	return true
}

func (w *windowRuntime) resetForTrayPanelCloseWith(closeGen uint64, plan teardownPlan) {
	if !w.deliverFrozenTrayClosePlan(closeGen, plan) {
		return
	}
	w.leaveMenuBar()
	if !w.trayPanelClosingGen(closeGen) {
		return
	}
	w.closeFocusedCompletion()
	w.scheduleTooltip("")

	for range 8 {
		if !w.trayPanelClosingGen(closeGen) {
			return
		}
		dismissed := w.dismissAllLayers()
		if !w.trayPanelClosingGen(closeGen) {
			return
		}
		if !dismissed && !w.needsFrame && !w.app.values.hasPendingDerived() {
			break
		}
		if w.presented == nil {
			break
		}
		if !w.canProduceSyncFrame() {
			if p := w.trayPanel; p != nil && !p.destroyed {
				p.pendingClose = &trayCloseSettlement{closeGen: closeGen}
			}
			w.deferInputOrFrame()
			return
		}
		// Flush dismissed layers and pending state changes without presenting while hidden.
		w.produceFrame(true)
	}
}

func (w *windowRuntime) freezeTrayPanelScheduling() {
	w.pendingModalDismiss = false
	w.stopScrollbarTimer()
	w.stopDelayWakeTimer()
	w.delayWakePending = false
	w.stopOccludedAnimTimer()
	w.animThrottledPending = false
	w.app.reconcileAnimatedWakes()
	w.stopOcclusionRetries()
	if w.plat != nil && w.lastTextInput.active {
		w.setPlatTextInput(nil)
		w.lastTextInput = textInputSyncState{}
	}
	w.needsFrame = false
	w.reentrantFrameAsked = false
	w.paintOnly = false
	w.paintIDs = nil
	w.animOnly = false
	w.repaint = false
	w.animBackpressured = false
	// Keep RequestAnimationFrame subscriptions so openAt can invalidate
	// their cached views on the first visible frame.
	w.animating = false
	w.scrollAdvancing = false
	w.scrollbarVisualPending = false
	w.discreteInputPending = false
}

// OpenTrayPanel opens the popup panel attached to tray i.
func (h *Headless) OpenTrayPanel(i int) error {
	var err error
	h.do(func() {
		var t *Tray
		if t, err = h.tray(i); err != nil {
			return
		}
		if t.panel == nil {
			err = errors.New("ui: OpenTrayPanel: tray has no panel")
			return
		}
		t.OpenPanel()
	})
	return err
}

// CloseTrayPanel closes the popup panel attached to tray i.
func (h *Headless) CloseTrayPanel(i int) error {
	var err error
	h.do(func() {
		var t *Tray
		if t, err = h.tray(i); err != nil {
			return
		}
		if t.panel == nil {
			err = errors.New("ui: CloseTrayPanel: tray has no panel")
			return
		}
		t.ClosePanel()
	})
	return err
}

// TrayPanelOpen reports whether the popup panel attached to tray i is open.
func (h *Headless) TrayPanelOpen(i int) (bool, error) {
	var open bool
	var err error
	h.do(func() {
		var t *Tray
		if t, err = h.tray(i); err != nil {
			return
		}
		if t.panel == nil {
			err = errors.New("ui: TrayPanelOpen: tray has no panel")
			return
		}
		open = t.PanelOpen()
	})
	return open, err
}

// DeactivateTrayPanel simulates clicking outside tray i's open popup panel.
func (h *Headless) DeactivateTrayPanel(i int) error {
	var err error
	h.do(func() {
		var t *Tray
		if t, err = h.tray(i); err != nil {
			return
		}
		if t.panel == nil {
			err = errors.New("ui: DeactivateTrayPanel: tray has no panel")
			return
		}
		if !t.panel.open || t.panel.rt == nil || t.panel.rt.closed {
			return
		}
		(*platformHandler)(t.panel.rt).FocusChanged(false)
	})
	return err
}

// SetTrayPanelWorkArea configures a simulated display work area height (in
// logical pixels) for FitContent sizing on tray i's popup panel. Passing 0, 0
// clears the simulated work area.
func (h *Headless) SetTrayPanelWorkArea(i int, width, height float32) error {
	var err error
	h.do(func() {
		if !isFinite32(width) || !isFinite32(height) || width < 0 || height < 0 {
			err = errors.New("ui: SetTrayPanelWorkArea: dimensions must be finite and non-negative")
			return
		}
		var t *Tray
		if t, err = h.tray(i); err != nil {
			return
		}
		if t.panel == nil {
			err = errors.New("ui: SetTrayPanelWorkArea: tray has no panel")
			return
		}
		nextH := height
		if width == 0 || height == 0 {
			nextH = 0
		}
		t.panel.fitHeadlessWorkAreaH = nextH
		if t.panel.refreshFitWorkArea(nil) && t.panel.rt != nil && !t.panel.rt.closed {
			if t.panel.open {
				t.panel.resetFitLimits()
				t.panel.rt.markDirty()
			} else {
				t.panel.rt.needsFrame = true
				t.panel.rt.metricInvalidated()
			}
		}
	})
	return err
}

// TrayPanelWindow returns a Headless handle for driving and inspecting tray i's
// popup panel once its runtime has been created (after opening).
func (h *Headless) TrayPanelWindow(i int) (*Headless, error) {
	var panel *Headless
	var err error
	h.do(func() {
		var t *Tray
		if t, err = h.tray(i); err != nil {
			return
		}
		if t.panel == nil {
			err = errors.New("ui: TrayPanelWindow: tray has no panel")
			return
		}
		if t.panel.rt == nil || t.panel.rt.closed {
			err = errors.New("ui: TrayPanelWindow: tray panel has not been opened")
			return
		}
		panel = &Headless{headlessApp: h.headlessApp, w: t.panel.rt}
	})
	return panel, err
}
