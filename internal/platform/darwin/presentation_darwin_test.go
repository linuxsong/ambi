//go:build darwin && !ios && arm64 && ambi_metrics

package darwin

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

type feedbackRecorder struct {
	recorder
	fbMu      sync.Mutex
	feedbacks []platform.PresentationFeedback
}

func (r *feedbackRecorder) Presented(fb platform.PresentationFeedback) {
	r.fbMu.Lock()
	r.feedbacks = append(r.feedbacks, fb)
	r.fbMu.Unlock()
}

func (r *feedbackRecorder) snapshotFeedbacks() []platform.PresentationFeedback {
	r.fbMu.Lock()
	out := append([]platform.PresentationFeedback(nil), r.feedbacks...)
	r.fbMu.Unlock()
	return out
}

func TestDarwinPresentationLifecycleAndPanelIsolation(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	if err := registerClasses(); err != nil {
		t.Fatalf("registerClasses: %v", err)
	}
	ensureMetalLayerSlots()

	// Verify AmbiMetalLayer is registered as a CAMetalLayer subclass.
	withPool(func() {
		layer := send(objc.ID(clsMetalLayer), "layer")
		if layer == 0 || !sendBool(layer, "isKindOfClass:", class("CAMetalLayer")) {
			t.Fatalf("AmbiMetalLayer %#x is not a CAMetalLayer subclass", layer)
		}
	})

	rec := &feedbackRecorder{}
	a := &app{}
	w := &window{
		app:    a,
		h:      rec,
		layer:  0xDEAD01,
		ready:  true,
		closed: false,
	}
	tok := allocateWindowToken()
	w.token = tok
	w.binder = &layerBinder{windowToken: tok}
	metalLayerBinders.register(uintptr(w.layer), w.binder)
	registerFeedbackApp(tok, a)
	tokenWindows[tok] = w
	t.Cleanup(func() {
		delete(tokenWindows, tok)
		metalLayerBinders.unregister(uintptr(w.layer))
		unregisterFeedbackApp(tok)
	})

	if target := w.Target(); target.Binder != w.binder {
		t.Fatalf("regular window Binder = %v, want %v", target.Binder, w.binder)
	}
	if lookupFeedbackApp(tok) != a {
		t.Fatalf("lookupFeedbackApp(%d) mismatch", tok)
	}

	// Simulate panel window isolation: Binder must be untyped nil.
	pw := &window{
		app:    a,
		h:      rec,
		layer:  0xDEAD02,
		panel:  &trayPanel{},
		binder: &layerBinder{windowToken: 999},
	}
	if target := pw.Target(); target.Binder != nil {
		t.Fatalf("panel window Binder = %#v, want untyped nil", target.Binder)
	}

	// Simulate close + finalize cleanup even when renderAbandoned is set.
	a.MarkRenderThreadAbandoned()
	w.closed = true
	w.unregisterPresentation()
	if target := w.Target(); target.Binder != nil {
		t.Fatalf("closed window Binder = %#v, want nil", target.Binder)
	}
	w.destroyPending = true
	w.finalize()

	if !w.destroyed || w.token != 0 {
		t.Fatalf("expected destroyed window with cleared token, got destroyed=%v token=%d", w.destroyed, w.token)
	}
	if metalLayerBinders.lookup(uintptr(w.layer)) != nil || lookupFeedbackApp(tok) != nil {
		t.Fatal("window presentation registries were not cleaned up in finalize")
	}

	// Late dispatch after teardown/finalize must be safely ignored without UAF.
	a.dispatchPresentationFeedback(tok, platform.PresentationFeedback{
		FrameID:     1,
		PresentedAt: time.Now(),
	})
	if len(rec.snapshotFeedbacks()) != 0 {
		t.Fatal("late dispatch after close delivered feedback to handler")
	}
}

func TestGUIMetalLayerPresentationFeedbackAndTrayIsolation(t *testing.T) {
	requireVisibleGUI(t)
	// withPool drains its autorelease pool on the thread that created it;
	// without the lock the goroutine can migrate between new and drain and
	// the cross-thread drain crashes.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	metalLib, err := purego.Dlopen("/System/Library/Frameworks/Metal.framework/Metal", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		skipOrRequireGPU(t, fmt.Errorf("Metal framework unavailable: %w", err))
	}
	var createDevice func() objc.ID
	purego.RegisterLibFunc(&createDevice, metalLib, "MTLCreateSystemDefaultDevice")
	device := createDevice()
	if device == 0 {
		skipOrRequireGPU(t, errors.New("no Metal GPU device available"))
	}
	defer send(device, "release")

	queue := send(device, "newCommandQueue")
	if queue == 0 {
		skipOrRequireGPU(t, errors.New("failed to create Metal command queue"))
	}
	defer send(queue, "release")

	mainRec := &feedbackRecorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi presentation", Width: 240, Height: 180}, &mainRec.recorder)
	var target platform.SurfaceTarget
	onMain(t, func() {
		// Install feedback-aware handler wrapper and configure layer backing size.
		w.h = mainRec
		w.Activate()
		width, height, scale := w.Size()
		target = w.Target()
		send(objc.ID(target.MetalLayer), "setDevice:", device)
		send(objc.ID(target.MetalLayer), "setPixelFormat:", uint64(80)) // MTLPixelFormatBGRA8Unorm
		send(objc.ID(target.MetalLayer), "setFramebufferOnly:", true)
		send(objc.ID(target.MetalLayer), "setDrawableSize:", nsSize{
			W: float64(width * scale),
			H: float64(height * scale),
		})
	})
	if target.Kind != platform.SurfaceMetalLayer || target.MetalLayer == 0 || target.Binder == nil {
		t.Fatalf("unexpected main window target: %+v", target)
	}
	var occlusion uint64
	occDeadline := time.Now().Add(time.Second)
	for time.Now().Before(occDeadline) {
		onMain(t, func() { occlusion = uint64(send(w.nsWindow, "occlusionState")) })
		if occlusion&(1<<1) != 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if occlusion&(1<<1) == 0 {
		t.Skipf("window occluded (occlusionState %#x, screen locked or asleep)", occlusion)
	}
	// Let AppKit flush the newly configured Metal layer into WindowServer before timing frames.
	onMain(t, func() { send(class("CATransaction"), "flush") })
	time.Sleep(30 * time.Millisecond)

	const (
		abortRuns  = presentSlotStaticCap + presentSlotSlowCap + 24
		frameCount = 5
	)
	// First abort > 96 drawables without presentDrawable: and cancel each before
	// autorelease drain deallocates the drawable (mirroring Surface.render's
	// CancelAcquire ordering before releasing an unpresented texture); the
	// global 96-slot pool must remain healthy and collect normal frames afterwards.
	for i := uint64(1); i <= abortRuns; i++ {
		abortID := 10000 + i
		target.Binder.PrepareAcquire(abortID)
		withPool(func() {
			drawable := send(objc.ID(target.MetalLayer), "nextDrawable")
			if drawable == 0 {
				t.Fatalf("abort run %d: nextDrawable returned 0", i)
			}
			target.Binder.CancelAcquire(abortID)
		})
	}

	// The ADR-080 section 10 probe watches the same drawables independently.
	probe := newPresentProbe(filepath.Join(t.TempDir(), "present-probe.csv"))
	presentProbe = probe
	t.Cleanup(func() { presentProbe = nil })
	for i := uint64(1); i <= frameCount; i++ {
		frameID := i
		target.Binder.PrepareAcquire(frameID)
		withPool(func() {
			drawable := send(objc.ID(target.MetalLayer), "nextDrawable")
			if drawable == 0 {
				t.Fatalf("frame %d: nextDrawable returned 0", frameID)
			}
			cb := send(queue, "commandBuffer")
			rpd := send(class("MTLRenderPassDescriptor"), "renderPassDescriptor")
			att := send(send(rpd, "colorAttachments"), "objectAtIndexedSubscript:", uint64(0))
			send(att, "setTexture:", send(drawable, "texture"))
			send(att, "setLoadAction:", uint64(2))  // MTLLoadActionClear
			send(att, "setStoreAction:", uint64(1)) // MTLStoreActionStore
			enc := send(cb, "renderCommandEncoderWithDescriptor:", rpd)
			send(enc, "endEncoding")
			send(cb, "presentDrawable:", drawable)
			send(cb, "commit")
		})
		time.Sleep(16 * time.Millisecond)
	}

	probeRow := func(frameID uint64) (presentProbeRow, bool) {
		probe.mu.Lock()
		defer probe.mu.Unlock()
		i, ok := probe.byFrame[frameID]
		if !ok {
			return presentProbeRow{}, false
		}
		return probe.rows[i], true
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		r, _ := probeRow(frameCount)
		if len(mainRec.snapshotFeedbacks()) >= frameCount && r.presentedSeen && r.feedbackSeen {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	got := mainRec.snapshotFeedbacks()
	if len(got) != frameCount {
		t.Fatalf("received %d presented feedbacks, want %d", len(got), frameCount)
	}
	var validFrames int
	for i, fb := range got {
		wantID := uint64(i + 1)
		if fb.FrameID != wantID {
			t.Fatalf("feedback[%d].FrameID = %d, want %d", i, fb.FrameID, wantID)
		}
		r, ok := probeRow(fb.FrameID)
		if !ok || !r.presentSeen || !r.presentedSeen || !r.feedbackSeen || r.acquireEnd.Before(r.acquireStart) {
			t.Fatalf("frame %d probe row incomplete: %+v", fb.FrameID, r)
		}
		if fb.Discarded != (r.presentedRaw == 0) {
			t.Fatalf("frame %d: Discarded=%v with presentedTime %v", fb.FrameID, fb.Discarded, r.presentedRaw)
		}
		if r.presentedRaw != 0 {
			validFrames++
			if r.readGap <= 0 || r.readGap > 500*time.Nanosecond {
				// Preempted between the probe's clock reads: profile-summary
				// excludes such frames from the 1µs check too.
				t.Logf("frame %d: probe read gap %v, not compared", fb.FrameID, r.readGap)
				continue
			}
			diff := fb.PresentedAt.Sub(r.probePresented)
			if diff < -time.Microsecond || diff > time.Microsecond {
				t.Fatalf("frame %d presentedTime mismatch: fb=%v probe=%v (diff=%v > 1us)", fb.FrameID, fb.PresentedAt, r.probePresented, diff)
			}
			t.Logf("frame %d: delta(fb - probe) = %v (read gap %v), acquire %v, acquire start to screen %v", fb.FrameID, diff,
				r.readGap, r.acquireEnd.Sub(r.acquireStart), r.probePresented.Sub(r.acquireStart))
		}
	}
	if validFrames < 3 {
		t.Fatalf("only %d frames reported non-zero presentedTime, want >= 3", validFrames)
	}
	if err := probe.write(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(probe.path); err != nil || strings.Count(string(data), "\n") < frameCount+1 {
		t.Fatalf("probe CSV: %v\n%s", err, data)
	}

	// Open a tray panel and ensure it does not expose a Binder or inject feedback.
	trayRec := &trayRecorder{}
	tr := openTray(t, platform.TraySpec{Title: "ambi"}, trayRec)
	panelRec := &feedbackRecorder{}
	var panel *trayPanel
	onMain(t, func() {
		pt, err := gui.NewTrayPanel(tr, platform.TrayPanelOptions{Width: 160, Height: 120}, panelRec)
		if err != nil {
			panic(err)
		}
		panel = pt.(*trayPanel)
		tTarget := panel.Target()
		if tTarget.Binder != nil {
			panic("tray panel must have nil PresentationBinder")
		}
		if panel.layer != 0 {
			send(panel.layer, "setDevice:", device)
			send(panel.layer, "setPixelFormat:", uint64(80))
			if d := send(panel.layer, "nextDrawable"); d != 0 {
				cb := send(queue, "commandBuffer")
				send(cb, "presentDrawable:", d)
				send(cb, "commit")
			}
		}
	})
	t.Cleanup(func() { onMain(t, panel.Close) })

	time.Sleep(100 * time.Millisecond)
	if len(panelRec.snapshotFeedbacks()) != 0 {
		t.Fatalf("tray panel received unexpected feedbacks: %+v", panelRec.snapshotFeedbacks())
	}
	if len(mainRec.snapshotFeedbacks()) != frameCount {
		t.Fatalf("tray panel activity polluted main window feedbacks: got %d, want %d",
			len(mainRec.snapshotFeedbacks()), frameCount)
	}
}
