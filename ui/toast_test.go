package ui

import (
	"testing"
	"time"
)

func TestToastTimersIsolatedByWindow(t *testing.T) {
	for _, manual := range []bool{false, true} {
		h := NewHeadless(emptyView(), HeadlessOptions{Width: 400, Height: 300, ManualClock: manual})
		h.do(func() {
			check := func(step string, want int) {
				t.Helper()
				if got := h.app.pendingAfterTimerCount(); got != want {
					t.Errorf("manual=%t %s: pending timers = %d, want %d", manual, step, got, want)
				}
			}
			root := &Cx{w: h.w, view: h.w.root}
			other := h.app.OpenWindow(WindowOptions{}, emptyView())
			cx := &Cx{w: other.rt, view: other.rt.root}
			long := Toast{Text: "long", Duration: 24 * time.Hour}
			keep := root.Toast(long)
			for range 100 {
				cx.DismissToast(cx.Toast(long))
			}
			check("dismissed", 1)
			for range toastMax + 1 {
				cx.Toast(long)
			}
			check("evicted", 1+toastMax)
			other.Close()
			check("second window closed", 1)
			root.DismissToast(keep)
			check("first window dismissed", 0)
		})
		h.Close()
	}
}

func TestToastDismissCancelsHoverRecheck(t *testing.T) {
	h := NewHeadless(emptyView(), HeadlessOptions{Width: 400, Height: 300, ManualClock: true})
	defer h.Close()
	var id string
	h.do(func() { id = (&Cx{w: h.w, view: h.w.root}).Toast(Toast{Text: "hover"}) })
	if err := h.Hover(id); err != nil {
		t.Fatal(err)
	}
	h.Advance(toastDefault)
	h.Advance(toastRecheck)
	h.do(func() {
		if got := h.app.pendingAfterTimerCount(); got != 1 {
			t.Errorf("pending timers during hover = %d, want 1", got)
		}
		(&Cx{w: h.w, view: h.w.root}).DismissToast(id)
		if got := h.app.pendingAfterTimerCount(); got != 0 {
			t.Errorf("pending timers after dismiss = %d, want 0", got)
		}
	})
}
