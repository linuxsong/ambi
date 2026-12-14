package ui

import (
	"image"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type pendingWebCaptures struct {
	fakeThreadedWindow
	callbacks []func(platform.HostImage)
}

func (w *pendingWebCaptures) CaptureHost(_ string, done func(platform.HostImage)) {
	w.callbacks = append(w.callbacks, done)
}

func TestWebViewScreenshotCancelsTimeoutAfterLastCapture(t *testing.T) {
	a := newApp(nil, nil)
	a.clock = new(time.Time)
	host := &pendingWebCaptures{}
	w := &windowRuntime{app: a, plat: host}
	f := &frame{
		scene: &scene.Scene{
			Quads: make([]scene.Quad, 2),
			Cmds:  []scene.Cmd{{Kind: scene.CmdQuads, End: 2}},
		},
		webShots: []webShot{{id: "one", capture: true}, {id: "two", quad: 1, capture: true}},
	}
	calls := 0
	w.screenshotFrame(f, func(shot *frame) {
		calls++
		if got := a.pendingAfterTimerCount(); got != 0 {
			t.Errorf("pending timers at completion = %d, want 0", got)
		}
		if len(shot.scene.Images) != 1 {
			t.Errorf("captured images = %d, want 1", len(shot.scene.Images))
		}
	})
	host.callbacks[0](platform.HostImage{Pixels: image.NewRGBA(image.Rect(0, 0, 2, 2))})
	if got := a.pendingAfterTimerCount(); got != 1 || calls != 0 {
		t.Fatalf("after first capture: timers = %d, calls = %d, want 1, 0", got, calls)
	}
	host.callbacks[1](platform.HostImage{})
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}
