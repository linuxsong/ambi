//go:build linux && !android && (amd64 || arm64) && !ambi_metrics

package wayland

import (
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

type offBuildHandlerSpy struct {
	*testPresentHandler
	presentedCalls int
}

func (s *offBuildHandlerSpy) Presented(platform.PresentationFeedback) {
	s.presentedCalls++
}

func TestWaylandDefaultBuildPreservesOutputClockAndOmitsMetrics(t *testing.T) {
	if unsafe.Sizeof(windowPresentationMetrics{}) != 0 || unsafe.Sizeof(framePresentationMetrics{}) != 0 {
		t.Fatalf("expected zero-sized metrics embeds under !ambi_metrics, got window=%d frame=%d",
			unsafe.Sizeof(windowPresentationMetrics{}), unsafe.Sizeof(framePresentationMetrics{}))
	}

	mc := newMockWaylandClient()
	p, w, base := newTestWaylandWindow(mc)
	spy := &offBuildHandlerSpy{testPresentHandler: base}
	w.handler = spy

	p.presentationClockID = 1
	p.hasPresentationClockID = true
	p.clockNow = func(int32) (int64, error) { return 10_000_000_000, nil }

	if got := w.Target().Binder; got != nil {
		t.Fatalf("default !ambi_metrics Target().Binder = %#v, want nil", got)
	}

	// Presented feedback still updates outputClock interval/lastPresented without invoking ADR-080 PresentationHandler.
	pf1 := w.PreparePresent()
	if pf1 == nil {
		t.Fatal("PreparePresent returned nil")
	}
	pf1.BeforePresent()

	findLastFeedback := func() uintptr {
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
	fb1 := findLastFeedback()
	if fb1 == 0 {
		t.Fatal("default build must still register wp_presentation_feedback for outputClock")
	}
	mc.enqueue(fb1, 0, 40)
	mc.enqueue(fb1, 1, 0, 10, 2_000_000, 8_333_333, 0, 0, 0)
	if p.client.dispatchQueuePending(p.display, p.feedbackQueue) < 0 {
		t.Fatal("dispatchQueuePending failed for presented")
	}
	w.CompletePresent(pf1, true)
	if w.clock.interval != 8_333_333*time.Nanosecond || w.clock.lastPresented.IsZero() {
		t.Fatalf("default !ambi_metrics failed to update outputClock: interval=%v lastPresented=%v",
			w.clock.interval, w.clock.lastPresented)
	}
	if spy.presentedCalls != 0 {
		t.Fatalf("default !ambi_metrics must not deliver PresentationHandler callbacks, got %d", spy.presentedCalls)
	}

	// Discarded feedback resets outputClock prediction without calling PresentationHandler.
	pf2 := w.PreparePresent()
	pf2.BeforePresent()
	fb2 := findLastFeedback()
	if fb2 == 0 {
		t.Fatal("expected second wp_presentation_feedback proxy")
	}
	mc.enqueue(fb2, 2)
	if p.client.dispatchQueuePending(p.display, p.feedbackQueue) < 0 {
		t.Fatal("dispatchQueuePending failed for discarded")
	}
	w.CompletePresent(pf2, true)
	if !w.clock.reset || !w.clock.lastPresented.IsZero() {
		t.Fatalf("default !ambi_metrics discarded failed to reset outputClock: reset=%v lastPresented=%v",
			w.clock.reset, w.clock.lastPresented)
	}
	if spy.presentedCalls != 0 {
		t.Fatalf("default !ambi_metrics must not deliver discarded callbacks, got %d", spy.presentedCalls)
	}
}
