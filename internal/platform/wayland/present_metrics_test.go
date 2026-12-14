//go:build linux && !android && (amd64 || arm64) && ambi_metrics

package wayland

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type waylandFeedbackRecorder struct {
	*testPresentHandler
	feedbacks []platform.PresentationFeedback
}

func (r *waylandFeedbackRecorder) Presented(fb platform.PresentationFeedback) {
	r.feedbacks = append(r.feedbacks, fb)
}

func TestWaylandPresentationBinderFeedbackAndCleanup(t *testing.T) {
	mc := newMockWaylandClient()
	p, w, base := newTestWaylandWindow(mc)
	rec := &waylandFeedbackRecorder{testPresentHandler: base}
	w.handler = rec

	p.presentationClockID = 1
	p.hasPresentationClockID = true
	p.clockNow = func(int32) (int64, error) { return 10_000_000_000, nil }

	target := w.Target()
	if target.Binder == nil {
		t.Fatal("expected non-nil PresentationBinder when wp_presentation is available")
	}

	// 1. Presented frame propagates FrameID, PresentedAt, RefreshInterval.
	target.Binder.PrepareAcquire(101)
	pf1 := w.PreparePresent()
	pf1.BeforePresent()

	findLastFeedbackProxy := func() uintptr {
		mc.mu.Lock()
		defer mc.mu.Unlock()
		var last uintptr
		for _, call := range mc.calls {
			if call.iface == "new" && call.proxy == p.presentationWrapper && call.op == 1 {
				last = call.ret
			}
		}
		return last
	}
	fb1 := findLastFeedbackProxy()
	if fb1 == 0 {
		t.Fatal("expected wp_presentation_feedback proxy creation")
	}
	mc.enqueue(fb1, 0, 40)
	mc.enqueue(fb1, 1, 0, 10, 2_000_000, 8_333_333, 0, 0, 0)
	if p.client.dispatchQueuePending(p.display, p.feedbackQueue) < 0 {
		t.Fatal("dispatchQueuePending failed")
	}
	w.CompletePresent(pf1, true)
	if len(rec.feedbacks) != 1 || rec.feedbacks[0].FrameID != 101 || rec.feedbacks[0].Discarded ||
		rec.feedbacks[0].RefreshInterval != 8_333_333*time.Nanosecond || rec.feedbacks[0].PresentedAt.IsZero() {
		t.Fatalf("unexpected presented feedback: %+v", rec.feedbacks)
	}

	// 2. Discarded frame reports Discarded=true with FrameID.
	target.Binder.PrepareAcquire(102)
	pf2 := w.PreparePresent()
	pf2.BeforePresent()
	fb2 := findLastFeedbackProxy()
	mc.enqueue(fb2, 2)
	if p.client.dispatchQueuePending(p.display, p.feedbackQueue) < 0 {
		t.Fatal("dispatchQueuePending failed for discarded frame")
	}
	w.CompletePresent(pf2, true)
	if len(rec.feedbacks) != 2 || rec.feedbacks[1].FrameID != 102 || !rec.feedbacks[1].Discarded {
		t.Fatalf("unexpected discarded feedback: %+v", rec.feedbacks)
	}

	// 3. CompletePresent(..., false) destroys unpresented feedback proxy and clears pending frameID.
	target.Binder.PrepareAcquire(103)
	pf3 := w.PreparePresent()
	pf3.BeforePresent()
	fb3 := findLastFeedbackProxy()
	w.CompletePresent(pf3, false)
	if len(w.feedback) != 0 {
		t.Fatalf("expected w.feedback cleared after CompletePresent(_, false), got %v", w.feedback)
	}
	if _, exists := p.feedbackTokens[fb3]; exists {
		t.Fatalf("feedback proxy %d remained in feedbackTokens after aborted present", fb3)
	}
	// Late event on cancelled fb3 must not deliver frame 103.
	mc.enqueue(fb3, 1, 0, 10, 2_000_000, 8_333_333, 0, 0, 0)
	_ = p.client.dispatchQueuePending(p.display, p.feedbackQueue)
	if len(rec.feedbacks) != 2 {
		t.Fatalf("aborted feedback leaked into handler: %+v", rec.feedbacks)
	}

	// 4. Tray panel and absent wp_presentation isolate Binder to nil.
	w.panel = &trayPanel{}
	if got := w.Target().Binder; got != nil {
		t.Fatalf("tray panel Target().Binder = %#v, want nil", got)
	}
	w.panel = nil
	p.presentation = 0
	if got := w.Target().Binder; got != nil {
		t.Fatalf("Target().Binder without wp_presentation = %#v, want nil", got)
	}
}

func TestWaylandConcurrentSubmitCancelIsolation(t *testing.T) {
	mc := newMockWaylandClient()
	p, w, base := newTestWaylandWindow(mc)
	rec := &waylandFeedbackRecorder{testPresentHandler: base}
	w.handler = rec

	p.presentationClockID = 1
	p.hasPresentationClockID = true
	p.clockNow = func(int32) (int64, error) { return 20_000_000_000, nil }

	target := w.Target()
	if target.Binder == nil {
		t.Fatal("expected non-nil PresentationBinder")
	}

	// Simulate interleaved threaded submissions:
	// 1. UI prepares submission A (201) -> render thread binds & runs BeforePresent for A.
	pfA := w.PreparePresent()
	target.Binder.PrepareAcquire(201)
	pfA.BeforePresent()

	// 2. Render thread immediately starts submission B (202) and stores pending=202 BEFORE
	// submission A's CompletePresent(pfA, false) reaches the UI thread.
	pfB := w.PreparePresent()
	target.Binder.PrepareAcquire(202)

	// 3. Stale receipt CompletePresent(pfA, false) arrives on UI thread.
	w.CompletePresent(pfA, false)

	// Submission B's pending binding (202) and CancelAcquire(201) must remain intact.
	target.Binder.CancelAcquire(201)
	pfB.BeforePresent()

	mc.mu.Lock()
	var fbB uintptr
	for _, call := range mc.calls {
		if call.iface == "new" && call.proxy == p.presentationWrapper && call.op == 1 {
			fbB = call.ret
		}
	}
	mc.mu.Unlock()
	if fbB == 0 {
		t.Fatal("expected feedback proxy for submission B")
	}
	mc.enqueue(fbB, 0, 40)
	mc.enqueue(fbB, 1, 0, 20, 4_000_000, 8_333_333, 0, 0, 0)
	if p.client.dispatchQueuePending(p.display, p.feedbackQueue) < 0 {
		t.Fatal("dispatchQueuePending failed")
	}
	w.CompletePresent(pfB, true)
	if len(rec.feedbacks) != 1 || rec.feedbacks[0].FrameID != 202 || rec.feedbacks[0].Discarded {
		t.Fatalf("submission B feedback corrupted by interleaved cancel of A: %+v", rec.feedbacks)
	}
}
