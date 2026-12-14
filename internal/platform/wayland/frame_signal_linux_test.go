//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type frameSignalHandler struct {
	platform.Handler
	frames []platform.FrameInfo
}

func (h *frameSignalHandler) Frame(info platform.FrameInfo) {
	h.frames = append(h.frames, info)
}

func TestFrameSignal(t *testing.T) {
	h := &frameSignalHandler{}
	w := &window{handler: h}
	now := time.Unix(100, 0)
	w.pacing.configure(now, false)
	w.RequestFrame()
	w.pacing.repaint = false
	w.pacing.callbackDue = now.Add(callbackLimit)
	w.tick(now)
	if len(h.frames) != 0 {
		t.Fatalf("delivered a frame before the callback: %+v", h.frames)
	}
	w.pacing.done(now.Add(time.Millisecond))
	dispatched := now.Add(3 * time.Millisecond)
	w.tick(dispatched)
	want := time.Time{}
	if platform.MeasureFrameSignal {
		want = dispatched
	}
	if len(h.frames) != 1 || !h.frames[0].Signal.Equal(want) {
		t.Fatalf("delivered %+v, want one frame with signal %v", h.frames, want)
	}
}
