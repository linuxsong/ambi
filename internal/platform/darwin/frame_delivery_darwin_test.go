//go:build darwin && !ios && arm64

package darwin

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestDeliverFrameConsumesPendingResetPrediction(t *testing.T) {
	rec := &recorder{}
	a := &app{pasteboardReads: 1}
	w := &window{
		app:                    a,
		h:                      rec,
		pendingResetPrediction: true,
	}

	// While pasteboardReads > 0, deliverFrame returns early and retains pendingResetPrediction.
	w.deliverFrame(platform.FrameInfo{Interval: 16 * time.Millisecond})
	if !w.pendingResetPrediction {
		t.Fatal("pendingResetPrediction cleared while pasteboardReads > 0")
	}
	if rec.frames != 0 {
		t.Fatalf("Frame delivered while pasteboardReads > 0: frames=%d", rec.frames)
	}

	// Once pasteboardReads returns to 0, deliverFrame sets ResetPrediction and clears the flag.
	a.pasteboardReads = 0
	w.deliverFrame(platform.FrameInfo{Interval: 16 * time.Millisecond})
	if w.pendingResetPrediction {
		t.Fatal("pendingResetPrediction not cleared after Frame delivery")
	}
	if rec.frames != 1 || !rec.info.ResetPrediction {
		t.Fatalf("deliverFrame did not forward ResetPrediction: frames=%d info=%+v", rec.frames, rec.info)
	}

	// Subsequent frame delivery leaves ResetPrediction false.
	w.deliverFrame(platform.FrameInfo{Interval: 16 * time.Millisecond})
	if rec.frames != 2 || rec.info.ResetPrediction {
		t.Fatalf("subsequent deliverFrame kept ResetPrediction=true: frames=%d info=%+v", rec.frames, rec.info)
	}
}
