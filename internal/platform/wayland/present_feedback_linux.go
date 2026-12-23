//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type windowPresentationFeedback struct {
	binder presentBinder
}

type framePresentationFeedback struct {
	feedbackProxy atomic.Uintptr
	frameID       atomic.Uint64
}

type presentBinder struct {
	pending atomic.Uint64
}

func (b *presentBinder) PrepareAcquire(frameID uint64) {
	if b == nil {
		return
	}
	b.pending.Store(frameID)
}

func (b *presentBinder) CancelAcquire(submitID uint64) {
	if b == nil || submitID == 0 {
		return
	}
	b.pending.CompareAndSwap(submitID, 0)
}

func (b *presentBinder) takePending() uint64 {
	if b == nil {
		return 0
	}
	return b.pending.Swap(0)
}

func (w *window) targetBinder() platform.PresentationBinder {
	if !w.closed && w.panel == nil && w.p != nil && w.p.presentation != 0 {
		return &w.binder
	}
	return nil
}

func (f *waylandPresentFrame) prepareBeforePresentFeedback(w *window) {
	f.frameID.Store(w.binder.takePending())
}

func (f *waylandPresentFrame) trackFeedbackProxy(fb uintptr) {
	f.feedbackProxy.Store(fb)
}

func (f *waylandPresentFrame) clearFeedbackProxy(fb uintptr) {
	f.feedbackProxy.CompareAndSwap(fb, 0)
}

func (f *waylandPresentFrame) deliverPresentedFeedback(w *window, at time.Time, refresh time.Duration, ok bool) {
	if fid := f.frameID.Load(); fid != 0 && w.panel == nil {
		if ph, hasPH := w.handler.(platform.PresentationHandler); hasPH {
			fb := platform.PresentationFeedback{FrameID: fid, RefreshInterval: refresh}
			if ok {
				fb.PresentedAt = at
			}
			ph.Presented(fb)
		}
	}
}

func (f *waylandPresentFrame) deliverDiscardedFeedback(w *window) {
	if fid := f.frameID.Load(); fid != 0 && w.panel == nil {
		if ph, hasPH := w.handler.(platform.PresentationHandler); hasPH {
			ph.Presented(platform.PresentationFeedback{
				FrameID:   fid,
				Discarded: true,
			})
		}
	}
}

func (w *window) abortPresentationFeedback(f *waylandPresentFrame) {
	if fid := f.frameID.Load(); fid != 0 {
		w.binder.CancelAcquire(fid)
	}
	if fb := f.feedbackProxy.Swap(0); fb != 0 {
		w.p.feedbackMu.Lock()
		if _, ok := w.feedback[fb]; ok {
			delete(w.feedback, fb)
			w.p.destroyFeedbackLocked(fb)
		}
		w.p.feedbackMu.Unlock()
	}
}
