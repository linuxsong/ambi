package ui

import (
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func (w *windowRuntime) occluded() bool {
	o, ok := w.plat.(platform.Occlusion)
	return ok && o.Occluded()
}

func (w *windowRuntime) takeVisualFrameRequest() bool {
	own := w.ownFrameAsked
	w.ownFrameAsked = false
	return own
}

func (w *windowRuntime) requestVisualFrame() {
	if !w.ownFrameAsked && !w.frozenTrayPanel() {
		w.ownFrameAsked = true
		if !w.needsFrame {
			w.requestPlatformFrame()
		}
	}
}

func (w *windowRuntime) wakeVisual() {
	w.resumeScrollbars()
	w.resumeDelayWake()
	w.resumeThrottledAnimation()
	w.app.reconcileAnimatedWakes()
	if w.visualStale && !w.platHidden && !w.closed {
		if _, ok := w.plat.(platform.Occlusion); ok {
			w.startOcclusionRetries()
			w.requestVisualFrame()
		}
	}
	w.resumeFrameCallbacks()
}

func (w *windowRuntime) visualPresented() {
	if w.visualStale {
		w.visualStale = false
		w.stopOcclusionRetries()
	}
}

func (w *windowRuntime) stopOcclusionRetries() {
	if w.cancelOcclusionRetry != nil {
		w.cancelOcclusionRetry()
		w.cancelOcclusionRetry = nil
	}
}

var occlusionRetryOffsets = [...]time.Duration{
	100 * time.Millisecond, 250 * time.Millisecond, 500 * time.Millisecond, time.Second,
}

func (w *windowRuntime) startOcclusionRetries() {
	w.stopOcclusionRetries()
	start := w.app.now()
	var schedule func(int)
	schedule = func(i int) {
		delay := start.Add(occlusionRetryOffsets[i]).Sub(w.app.now())
		w.cancelOcclusionRetry = w.app.after(delay, func() {
			w.cancelOcclusionRetry = nil
			if i+1 < len(occlusionRetryOffsets) {
				schedule(i + 1)
			}
			w.requestVisualFrame()
		})
	}
	schedule(0)
}

func (w *windowRuntime) noteOccluded(ownFrame bool) {
	w.visualStale = true
	w.frameSched.resetLink()
	if w.occluded() {
		w.resumeDelayWake()
		w.app.reconcileAnimatedWakes()
	}
	if w.closed || w.platHidden {
		return
	}
	if _, ok := w.plat.(platform.Occlusion); ok {
		// A check racing with drawable acquisition must not re-arm itself.
		if !ownFrame && w.cancelOcclusionRetry == nil {
			w.startOcclusionRetries()
		}
		return
	}
	if w.retryPending || w.plat == nil {
		return
	}
	w.retryPending = true
	w.app.after(250*time.Millisecond, func() {
		w.retryPending = false
		if !w.closed && w.visualStale && !w.platHidden && !w.frozenTrayPanel() {
			w.requestPlatformFrame()
		}
	})
}
