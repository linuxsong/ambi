//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"cmp"
	"math"
	"slices"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/unix"
)

const callbackLimit = 250 * time.Millisecond
const logicalInterval = time.Second / 60

// A callback belongs to the last presentation, independently of whether the
// application wants another frame. Never commit just to arm a callback.
type framePacing struct {
	configured, suspended, stalled bool
	pending, repaint, reset        bool
	callbackDue, logicalDue        time.Time
	lastNoCommit                   time.Time
	interval                       time.Duration
}

func (f *framePacing) effectiveInterval() time.Duration {
	if f.interval > 0 {
		return f.interval
	}
	return logicalInterval
}

func (f *framePacing) noCommitDeadline() time.Time {
	if f.lastNoCommit.IsZero() {
		return time.Time{}
	}
	return f.lastNoCommit.Add(f.effectiveInterval())
}

func (f *framePacing) allowed() bool { return f.configured && !f.suspended && !f.stalled }
func (f *framePacing) request(now time.Time) {
	if !f.pending {
		f.pending = true
		f.logicalDue = now.Add(logicalInterval)
	}
}
func (f *framePacing) configure(now time.Time, suspended bool) {
	was := f.allowed()
	f.configured, f.suspended = true, suspended
	f.recover(now)
	if was && !f.allowed() {
		f.reset = true
	}
	if !was && f.allowed() {
		if !f.callbackDue.IsZero() {
			f.callbackDue = now.Add(callbackLimit)
		}
		f.lastNoCommit = time.Time{}
		f.repaint = true
	}
}
func (f *framePacing) recover(now time.Time) {
	if !f.configured || f.suspended {
		return
	}
	if f.stalled {
		f.stalled = false
		f.repaint = true
		if !f.callbackDue.IsZero() {
			f.callbackDue = now.Add(callbackLimit)
		}
	}
}
func (f *framePacing) done(now time.Time) {
	f.callbackDue = time.Time{}
	f.lastNoCommit = time.Time{}
	f.recover(now)
}
func (f *framePacing) unmap() {
	f.configured, f.suspended, f.stalled, f.repaint = false, false, false, false
	f.callbackDue = time.Time{}
	f.lastNoCommit = time.Time{}
	f.reset = true
}
func (f *framePacing) callbackDeadline() time.Time {
	if f.allowed() {
		return f.callbackDue
	}
	return time.Time{}
}
func (f *framePacing) next(now time.Time) time.Time {
	if f.repaint && f.allowed() {
		return now
	}
	if f.pending {
		if !f.allowed() {
			return f.logicalDue
		}
		if f.callbackDue.IsZero() {
			if due := f.noCommitDeadline(); !due.IsZero() && now.Before(due) {
				return due
			}
			return now
		}
	}
	return f.callbackDeadline()
}
func (f *framePacing) deliver(now time.Time) bool {
	if due := f.callbackDeadline(); !due.IsZero() && !now.Before(due) {
		f.stalled, f.reset = true, true
		if f.pending {
			f.logicalDue = now
		}
	}
	if f.allowed() {
		if !f.repaint {
			if !f.pending || !f.callbackDue.IsZero() {
				return false
			}
			if due := f.noCommitDeadline(); !due.IsZero() && now.Before(due) {
				return false
			}
		}
	} else if !f.pending || now.Before(f.logicalDue) {
		return false
	}
	f.pending, f.repaint = false, false
	if f.allowed() && f.callbackDue.IsZero() {
		f.lastNoCommit = now
	}
	return true
}

type output struct {
	id, version                            uint32
	scale, refresh, nextScale, nextRefresh int32
	xdgOutput                              uintptr
	entry                                  wlOutputEntry
}

func (p *Platform) nextOutputGen() uint64 {
	p.outputGenSeq++
	return p.outputGenSeq
}

func (p *Platform) addOutput(id, version uint32) {
	proxy := p.bind(id, "wl_output", version)
	if proxy == 0 {
		return
	}
	ver := p.client.version(proxy)
	o := &output{
		id:        id,
		version:   ver,
		scale:     1,
		nextScale: 1,
		entry:     newWLOutputEntry(id, ver, p.nextOutputGen()),
	}
	p.outputs[proxy] = o
	p.listen(proxy, func(op uint32, a []uintptr) {
		p.handleWLOutputEvent(proxy, o, op, a)
	})
	p.bindXDGOutput(proxy, o)
}

func (p *Platform) handleWLOutputEvent(proxy uintptr, o *output, op uint32, a []uintptr) {
	if p.outputs[proxy] != o {
		return
	}
	wlChanged := false
	switch op {
	case 0:
		wlChanged = o.entry.applyGeometry(nativeString(a[5]), nativeString(a[6]), int32(a[7]))
	case 1:
		flags := uint32(a[0])
		wlChanged = o.entry.applyMode(flags, int32(a[1]), int32(a[2]), int32(a[3]))
		if flags&1 != 0 {
			o.nextRefresh = int32(a[3])
		}
	case 2:
		p.commitWLOutput(proxy, o)
		return
	case 3:
		factor := max(1, int32(a[0]))
		o.nextScale = factor
		wlChanged = o.entry.applyScale(factor)
	case 4:
		o.entry.applyName(nativeString(a[0]))
	case 5:
		o.entry.applyDescription(nativeString(a[0]))
	}
	if o.version <= 1 && wlChanged {
		p.commitWLOutput(proxy, o)
	}
}

func (p *Platform) bindXDGOutput(proxy uintptr, o *output) {
	if p.outputManager == 0 || o == nil || o.xdgOutput != 0 {
		return
	}
	gen := o.entry.gen
	xo := p.create(p.outputManager, 1, "zxdg_output_v1", 0, proxy)
	if xo == 0 {
		return
	}
	o.xdgOutput = xo
	if p.client != nil && p.client.version != nil {
		if ver := p.client.version(xo); ver > 0 {
			o.entry.xdgVersion = ver
		}
	}
	p.listen(xo, func(op uint32, a []uintptr) {
		p.handleXDGOutputEvent(proxy, o, gen, op, a)
	})
}

func (p *Platform) handleXDGOutputEvent(proxy uintptr, o *output, gen uint64, op uint32, a []uintptr) {
	cur := p.outputs[proxy]
	if cur != o || cur.entry.gen != gen {
		return
	}
	xdgChanged := false
	switch op {
	case 1:
		xdgChanged = o.entry.applyXDGLogicalSize(int32(a[0]), int32(a[1]))
	case 2:
		// Always commit only XDG state on xdg_output.done so both strict v3
		// compositors and transitional v3 compositors that still send done stay idempotent.
		p.commitXDGOutput(o)
		return
	case 3:
		xdgChanged = o.entry.applyXDGName(nativeString(a[0]))
	case 4:
		xdgChanged = o.entry.applyXDGDescription(nativeString(a[0]))
	}
	if o.version <= 1 && o.entry.xdgVersion >= 3 && xdgChanged {
		p.commitXDGOutput(o)
	}
}

func (p *Platform) commitWLOutput(proxy uintptr, o *output) {
	clockChanged := o.scale != o.nextScale || o.refresh != o.nextRefresh
	metaChanged := o.entry.commitWL()
	if o.entry.xdgVersion >= 3 {
		metaChanged = o.entry.commitXDG() || metaChanged
	}
	if clockChanged {
		o.scale, o.refresh = o.nextScale, o.nextRefresh
	}
	if metaChanged {
		p.displayDirty = true
		platform.NoteExternalEvent(platform.ExternalEventSystemPref)
	}
	if !clockChanged {
		return
	}
	for _, w := range p.windows {
		if w.outputs[proxy] {
			w.outputClockChanged()
		}
	}
}

func (p *Platform) commitXDGOutput(o *output) {
	if !o.entry.commitXDG() {
		return
	}
	p.displayDirty = true
	platform.NoteExternalEvent(platform.ExternalEventSystemPref)
}

// Displays implements platform.DisplayManager with logical sizes from
// zxdg_output_v1 when available and transform-aware wl_output fallback otherwise.
func (p *Platform) Displays() []platform.DisplayInfo {
	if p == nil || len(p.outputs) == 0 {
		return nil
	}
	entries := make([]wlOutputEntry, 0, len(p.outputs))
	for _, o := range p.outputs {
		entries = append(entries, o.entry)
	}
	return wlNormalizeOutputDisplays(entries)
}

// WatchDisplays implements platform.DisplayManager. Passing nil stops notifying
// and is idempotent.
func (p *Platform) WatchDisplays(changed func()) {
	if p == nil {
		return
	}
	p.watchDisplays = changed
	if changed == nil {
		p.displayDirty = false
	}
}

func (p *Platform) flushDisplayChanges() {
	if p == nil || !p.displayDirty || p.isShuttingDown() || p.ffiTripped() {
		return
	}
	p.displayDirty = false
	wins := make([]*window, 0, len(p.windows))
	for _, w := range p.windows {
		wins = append(wins, w)
	}
	slices.SortFunc(wins, func(a, b *window) int {
		return cmp.Compare(a.surface, b.surface)
	})
	hasWatcher := p.watchDisplays != nil
	for _, w := range wins {
		if p.ffiTripped() {
			return
		}
		w.refreshDisplayOwnership(!hasWatcher)
		if p.ffiTripped() {
			return
		}
	}
	if p.ffiTripped() {
		return
	}
	if hasWatcher {
		p.watchDisplays()
	}
}

type outputClock struct {
	output        uintptr
	interval      time.Duration
	lastPresented time.Time
	lastTarget    time.Time
	reset         bool
}

func (c *outputClock) resetPrediction() {
	c.reset = true
	c.lastPresented = time.Time{}
	c.lastTarget = time.Time{}
}

func (c *outputClock) changeOutputs(entered map[uintptr]bool, all map[uintptr]*output) {
	c.resetPrediction()
	c.output, c.interval = 0, 0
	if len(entered) != 1 {
		return
	}
	for proxy := range entered {
		c.output = proxy
		if o := all[proxy]; o != nil && o.refresh > 0 {
			c.interval = time.Second * 1000 / time.Duration(o.refresh)
		}
	}
}
func (c *outputClock) presented(proxy uintptr, refresh uint32, entered map[uintptr]bool) {
	c.presentedAt(proxy, refresh, time.Time{}, entered)
}
func (c *outputClock) presentedAt(proxy uintptr, refresh uint32, at time.Time, entered map[uintptr]bool) {
	if !entered[proxy] || proxy == 0 {
		return
	}
	d := time.Duration(refresh)
	if c.output != proxy || d != c.interval {
		c.resetPrediction()
		c.output, c.interval = proxy, d
	}
	// A zero refresh explicitly means the next refresh cannot be predicted.
	if d != 0 && !at.IsZero() {
		c.lastPresented = at
	}
}
func (c *outputClock) discarded() { c.resetPrediction() }
func (c *outputClock) nextTarget(now time.Time) time.Time {
	if c.lastPresented.IsZero() || c.interval <= 0 {
		return time.Time{}
	}
	target := c.lastPresented.Add(c.interval)
	if !target.After(now) {
		steps := now.Sub(c.lastPresented)/c.interval + 1
		target = c.lastPresented.Add(steps * c.interval)
	}
	if !c.lastTarget.IsZero() && target.Before(c.lastTarget) {
		target = c.lastTarget
	}
	c.lastTarget = target
	return target
}

func readPosixClock(clockID int32) (int64, error) {
	var ts unix.Timespec
	if err := unix.ClockGettime(clockID, &ts); err != nil {
		return 0, err
	}
	return ts.Nano(), nil
}

func presentationTime(now time.Time, clockID int32, secHi, secLo, nsec uint32, readClock func(int32) (int64, error)) (time.Time, bool) {
	if nsec >= 1_000_000_000 {
		return time.Time{}, false
	}
	sec := uint64(secHi)<<32 | uint64(secLo)
	if sec > math.MaxInt64/1_000_000_000-1 {
		return time.Time{}, false
	}
	if readClock == nil {
		readClock = readPosixClock
	}
	curNS, err := readClock(clockID)
	if err != nil {
		return time.Time{}, false
	}
	tsNS := int64(sec)*1_000_000_000 + int64(nsec)
	return now.Add(time.Duration(tsNS - curNS)), true
}

func (w *window) Occluded() bool { return w.hidden || !w.pacing.allowed() }
func (w *window) RequestFrame() {
	if !w.closed && (w.panel == nil || !w.hidden) {
		w.pacing.request(time.Now())
	}
}
func (w *window) resumeInput() { w.pacing.recover(time.Now()) }
func (w *window) pacingInterval() time.Duration {
	if w.clock.interval > 0 {
		return w.clock.interval
	}
	return logicalInterval
}

func (w *window) nextFrame() time.Time {
	if w.closed || (w.panel != nil && w.hidden) {
		return time.Time{}
	}
	w.pacing.interval = w.pacingInterval()
	var due time.Time
	// One-frame drain under Strategy I: pause scheduling another present while an
	// in-flight frame prevents atomic protocol/limit writes from executing.
	if w.inFlightPresents == 0 || !w.hasPendingProtocolWork() {
		due = w.pacing.next(time.Now())
	} else {
		// Callback timeouts must still revoke permits during a drain.
		due = w.pacing.callbackDeadline()
	}
	if !w.fs.deadline.IsZero() && (due.IsZero() || w.fs.deadline.Before(due)) {
		due = w.fs.deadline
	}
	return due
}

// Revoke the UI's async render permit even when no frame was requested.
// A cancelled present may have been the only copy of the latest content.
func (w *window) revokePresentation() {
	w.clock.resetPrediction()
	w.clock.reset, w.pacing.reset = false, false
	w.deliverFrame(platform.FrameInfo{ContentLost: true, ResetPrediction: true})
}

func (w *window) tick(now time.Time) {
	if w.closed || (w.panel != nil && w.hidden) {
		return
	}
	if !w.fs.deadline.IsZero() && !now.Before(w.fs.deadline) {
		w.expireFullscreenTimeout()
	}
	if w.inFlightPresents > 0 && w.hasPendingProtocolWork() {
		if due := w.pacing.callbackDeadline(); due.IsZero() || now.Before(due) {
			return
		}
	}
	wasAllowed := w.pacing.allowed()
	w.pacing.interval = w.pacingInterval()
	deliver := w.pacing.deliver(now)
	if w.pacing.reset {
		// A callback can expire even with no frame pending. Keep the reset
		// on the clock until the next frame reaches the handler.
		w.clock.resetPrediction()
		w.pacing.reset = false
	}
	if wasAllowed && !w.pacing.allowed() && w.inFlightPresents > 0 {
		w.revokePresentation()
		return
	}
	if !deliver {
		return
	}
	info := platform.FrameInfo{
		Interval:        w.clock.interval,
		ResetPrediction: w.clock.reset,
	}
	if !w.Occluded() {
		info.Target = w.clock.nextTarget(now)
		info.ContentLost = w.contentLost
		w.contentLost = false
	}
	if platform.MeasureFrameSignal {
		info.Signal = now
	}
	w.clock.reset = false
	w.deliverFrame(info)
}

func (w *window) deliverFrame(info platform.FrameInfo) {
	w.handler.Frame(info)
	if w.PublishesAccessibility() {
		w.accessibility.adapter.Update()
	}
}

type waylandPresentFrame struct {
	w               *window
	xdg             uintptr
	viewport        uintptr
	surface         uintptr
	surfaceWrapper  uintptr
	presentation    uintptr
	width, height   int32
	bufferScale     uintptr
	sendScale       bool
	ackPending      bool
	configureSerial uint32
	configureSeq    uint64
	frameGen        uint64
	snap            wlFrameSnapshot
	limits          wlSizeLimits

	callbackProxy atomic.Uintptr
	framePresentationFeedback
	ran atomic.Bool
}

func (w *window) initPresentationFrameState(f *waylandPresentFrame) {
	pres := w.p.presentationWrapper
	if pres == 0 {
		pres = w.p.presentation
	}
	f.presentation = pres
}

// PreparePresent implements platform.PresentationController on the UI thread.
func (w *window) PreparePresent() platform.PresentationFrame {
	if w.closed || w.destroyed || w.Occluded() {
		return nil
	}
	surfWrap := w.surfaceWrapper
	if surfWrap == 0 {
		surfWrap = w.surface
	}
	sendScale := w.p.client.version != nil && w.p.client.version(w.surface) >= 3
	bufferScale := uintptr(w.scale)
	if w.viewport != 0 {
		bufferScale = 1
	}
	w.inFlightPresents++
	w.frameGen++
	f := &waylandPresentFrame{
		w:               w,
		xdg:             w.xdg,
		viewport:        w.viewport,
		surface:         w.surface,
		surfaceWrapper:  surfWrap,
		width:           w.width,
		height:          w.height,
		bufferScale:     bufferScale,
		sendScale:       sendScale,
		ackPending:      w.hasPendingAck(),
		configureSerial: w.current.serial,
		configureSeq:    w.configureSeq,
		frameGen:        w.frameGen,
		snap:            w.currentFrameSnapshot(),
		limits:          w.sentLimits,
	}
	w.initPresentationFrameState(f)
	return f
}

// BeforePresent applies double-buffered surface state and registers feedback
// on the dedicated feedbackQueue immediately before Mesa commits. Safe on the
// render thread.
func (f *waylandPresentFrame) BeforePresent() {
	w := f.w
	p := w.p
	f.prepareBeforePresentFeedback(w)
	if f.xdg != 0 {
		if f.ackPending {
			p.feedbackMu.Lock()
			needAck := !w.acked.valid || w.acked.serial != f.configureSerial
			if needAck {
				w.acked = wlAckState{serial: f.configureSerial, valid: true}
			}
			p.feedbackMu.Unlock()
			if needAck {
				p.send(f.xdg, 4, uintptr(f.configureSerial))
			}
		}
		p.send(f.xdg, 3, 0, 0, uintptr(f.width), uintptr(f.height))
	}
	if f.viewport != 0 {
		p.send(f.viewport, 2, uintptr(f.width), uintptr(f.height))
	}
	if f.sendScale {
		p.send(f.surface, 8, f.bufferScale)
	}
	p.feedbackMu.Lock()
	if !w.feedbackDisabled {
		if w.callback == 0 {
			if cb := p.createFeedback(f.surfaceWrapper, 3, "wl_callback", 0); cb != 0 {
				if p.listenFeedbackLocked(cb, func(_ uint32, _ []uintptr) {
					p.feedbackMu.Lock()
					matched := w.callback == cb
					if matched {
						w.callback = 0
						p.destroyFeedbackLocked(cb)
					}
					p.feedbackMu.Unlock()
					if matched && !w.closed {
						w.pacing.done(time.Now())
					}
				}) {
					w.callback = cb
					f.callbackProxy.Store(cb)
				} else {
					p.destroyFeedbackLocked(cb)
				}
			}
		}
		f.registerPresentationFeedbackLocked(w, p)
	}
	p.feedbackMu.Unlock()
	f.ran.Store(true)
}

// registerPresentationFeedbackLocked registers wp_presentation_feedback under
// p.feedbackMu to update outputClock timing and forward per-frame presentation
// feedback.
func (f *waylandPresentFrame) registerPresentationFeedbackLocked(w *window, p *Platform) {
	if f.presentation == 0 {
		return
	}
	fb := p.createFeedback(f.presentation, 1, "wp_presentation_feedback", f.surface, 0)
	if fb == 0 {
		return
	}
	var syncOutput uintptr
	if p.listenFeedbackLocked(fb, func(op uint32, a []uintptr) {
		switch op {
		case 0:
			syncOutput = a[0]
			return
		case 1:
			if !w.closed {
				var (
					at time.Time
					ok bool
				)
				if p.hasPresentationClockID {
					at, ok = presentationTime(time.Now(), p.presentationClockID, uint32(a[0]), uint32(a[1]), uint32(a[2]), p.clockNow)
				}
				refresh := time.Duration(uint32(a[3])) * time.Nanosecond
				phase := at
				if w.Occluded() {
					// Late feedback is still measurable, but cannot seed a new phase.
					phase = time.Time{}
				}
				w.clock.presentedAt(syncOutput, uint32(a[3]), phase, w.outputs)
				f.deliverPresentedFeedback(w, at, refresh, ok)
			}
		case 2:
			if !w.closed {
				w.clock.discarded()
				f.deliverDiscardedFeedback(w)
			}
		}
		f.clearFeedbackProxy(fb)
		p.feedbackMu.Lock()
		if _, ok := w.feedback[fb]; ok {
			delete(w.feedback, fb)
			p.destroyFeedbackLocked(fb)
		}
		p.feedbackMu.Unlock()
	}) {
		f.trackFeedbackProxy(fb)
		w.feedback[fb] = true
	} else {
		p.destroyFeedbackLocked(fb)
	}
}

// CompletePresent implements platform.PresentationController on the UI thread.
func (w *window) CompletePresent(frame platform.PresentationFrame, presented bool) {
	f, ok := frame.(*waylandPresentFrame)
	if !ok || f == nil || f.w != w {
		return
	}
	if w.inFlightPresents > 0 {
		w.inFlightPresents--
	}
	if w.closed {
		if cb := f.callbackProxy.Load(); cb != 0 && !presented {
			w.p.feedbackMu.Lock()
			if w.callback == cb {
				w.p.destroyFeedbackLocked(cb)
				w.callback = 0
			}
			w.p.feedbackMu.Unlock()
		}
		if !presented {
			w.abortPresentationFeedback(f)
		}
		return
	}
	if cb := f.callbackProxy.Load(); cb != 0 {
		w.p.feedbackMu.Lock()
		matched := w.callback == cb
		if !presented && matched {
			w.p.destroyFeedbackLocked(cb)
			w.callback = 0
			matched = false
		}
		w.p.feedbackMu.Unlock()
		if presented && matched {
			w.pacing.callbackDue = time.Now().Add(callbackLimit)
			w.pacing.lastNoCommit = time.Time{}
		}
	}
	if !presented {
		w.abortPresentationFeedback(f)
		if f.ran.Load() && f.snap.roleGen == w.roleGen && f.frameGen >= w.committedFrame.frameGen {
			// Render committed or tore down buffer state without presenting: never
			// assume the previously committed frame can still be reused cleanly.
			w.committedFrame.valid = false
		}
	} else if f.ran.Load() && f.snap.roleGen == w.roleGen {
		if f.frameGen > w.committedFrame.frameGen {
			snap := f.snap
			snap.frameGen = f.frameGen
			w.committedFrame = snap
			if f.limits == w.sentLimits {
				w.committedLimits = f.limits
			} else {
				w.committedLimits = wlSizeLimits{}
			}
		}
		if f.configureSeq > 0 && w.hasAckedSerialFor(f.configureSerial) {
			w.p.feedbackMu.Lock()
			if w.acked.valid && w.acked.serial == f.configureSerial {
				w.acked.consumed = true
			}
			w.p.feedbackMu.Unlock()
			if f.configureSeq > w.settledSeq {
				w.settledSeq = f.configureSeq
			}
			if w.pendingBufferSeq != 0 && f.configureSeq >= w.pendingBufferSeq {
				w.pendingBufferSeq = 0
			}
		}
		if !w.hasBuffer {
			w.hasBuffer = true
			w.afterInitialPresent()
			w.reattachVisibleChildren(true)
			w.armFullscreenDeadline()
		}
	}
	if w.inFlightPresents == 0 && !w.hidden && !w.closed {
		if w.hasPendingAck() {
			if w.canReuseCommittedBuffer() {
				w.sendAck(w.current.serial, true)
				w.p.send(w.surface, 6)
				w.committedLimits = w.sentLimits
				w.settledSeq = w.configureSeq
				w.pendingBufferSeq = 0
			} else {
				w.RequestFrame()
			}
		} else if w.pendingBufferSeq != 0 {
			w.RequestFrame()
		}
		w.reconcile()
	}
	if w.inFlightPresents == 0 && w.unmapDeferred {
		w.unmapDeferred = false
		if w.hidden && !w.closed {
			w.performUnmap()
		}
	}
}
