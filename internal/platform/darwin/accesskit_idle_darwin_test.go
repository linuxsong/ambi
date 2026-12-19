//go:build darwin && !ios && arm64

package darwin

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform/accesskit"
)

func TestAccessKitMissingLibraryDegradesSafely(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	useDefaultAccessibility(t)
	t.Setenv("AMBI_ACCESSKIT_LIB", filepath.Join(t.TempDir(), "missing-libaccesskit.dylib"))

	onAnyMain(t, func() {
		if lib := loadWindowAccessKit(); lib != nil {
			t.Errorf("loadWindowAccessKit() = %v, want nil when library is missing", lib)
		}
	})
}

func TestAccessKitIdleZeroWakeupsWithoutExternalProbe(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	if err := registerClasses(); err != nil {
		t.Fatalf("registerClasses: %v", err)
	}
	useDefaultAccessibility(t)

	onAnyMain(t, func() {
		a := &app{}
		pubChanged := 0
		h := &darwinAccessKitTestHandler{
			darwinLifecycleStubHandler: &darwinLifecycleStubHandler{},
			onPubChanged: func() {
				pubChanged++
			},
		}
		w := &window{
			app:       a,
			h:         h,
			ready:     true,
			scale:     1,
			accessKit: &accessKitWindow{adapter: &accesskit.Adapter{}},
		}

		// With no external accessibility query, AccessKit stays inactive and
		// posts no wakeups to the UI queue.
		if w.PublishesAccessibility() {
			t.Error("PublishesAccessibility() = true before any external query")
		}
		w.rescheduleAccessKitIfPending()
		a.mu.Lock()
		queued := len(a.queue)
		a.mu.Unlock()
		if queued != 0 || pubChanged != 0 {
			t.Errorf("idle AccessKit state queued=%d pubChanged=%d, want 0/0", queued, pubChanged)
		}

		// Explicit lazy activation notifies the handler once and keeps the
		// idle queue quiet when no frame is pending.
		w.activateAccessKit()
		a.mu.Lock()
		queued = len(a.queue)
		a.mu.Unlock()
		if pubChanged != 1 || queued != 0 {
			t.Errorf("after activateAccessKit: pubChanged=%d queued=%d, want 1/0", pubChanged, queued)
		}

		// Closed windows ignore activation safely.
		w.closed = true
		w.activateAccessKit()
		if pubChanged != 1 {
			t.Errorf("closed window activateAccessKit triggered handler: pubChanged=%d, want 1", pubChanged)
		}

		// When the pinned AccessKit dylib is available, verify the live
		// NSView + adapter path stays quiet with zero external queries until
		// the first accessibilityChildren probe arrives.
		lib := loadWindowAccessKit()
		if lib == nil {
			if os.Getenv("AMBI_ACCESSKIT_LIB") != "" || os.Getenv("AMBI_GUI_TESTS") == "1" {
				t.Error("loadWindowAccessKit returned nil when AccessKit library is expected")
			}
			return
		}
		var nsApp, nsWin, view objc.ID
		rect := nsRect{Size: nsSize{W: 200, H: 120}}
		withPool(func() {
			nsApp = send(class("NSApplication"), "sharedApplication")
			nsWin = send(send(class("NSWindow"), "alloc"), "initWithContentRect:styleMask:backing:defer:",
				rect, uint64(styleTitled), uint64(backingBuffered), false)
			send(nsWin, "setReleasedWhenClosed:", false)
			view = send(send(objc.ID(clsAccessKitView), "alloc"), "initWithFrame:", rect)
			send(nsWin, "setContentView:", view)
			send(nsWin, "makeFirstResponder:", view)
		})
		liveApp := &app{nsApp: nsApp}
		livePub := 0
		liveH := &darwinAccessKitTestHandler{
			darwinLifecycleStubHandler: &darwinLifecycleStubHandler{},
			onPubChanged: func() {
				livePub++
			},
		}
		liveWin := &window{
			app:           liveApp,
			h:             liveH,
			nsWindow:      nsWin,
			view:          view,
			hidden:        true,
			ready:         true,
			scale:         1,
			focusReported: true,
			accessKit:     &accessKitWindow{},
		}
		viewWindows[view] = liveWin
		liveWin.accessKit.adapter = lib.NewAdapter(uintptr(view), false, 1, liveH, liveApp.Post, liveWin.activateAccessKit)
		defer func() {
			liveWin.closed = true
			liveWin.accessKit.adapter.Close()
			delete(viewWindows, view)
			withPool(func() {
				send(nsWin, "setContentView:", objc.ID(0))
				send(view, "release")
				send(nsWin, "close")
				send(nsWin, "release")
			})
		}()

		liveWin.flushAccessKit()
		liveApp.mu.Lock()
		liveQueued := len(liveApp.queue)
		liveApp.mu.Unlock()
		if liveWin.PublishesAccessibility() || livePub != 0 || liveQueued != 0 {
			t.Errorf("unprobed live adapter: publishes=%v pubChanged=%d queued=%d, want false/0/0",
				liveWin.PublishesAccessibility(), livePub, liveQueued)
		}

		// First external probe lazily activates once.
		_ = send(view, "accessibilityChildren")
		if !liveWin.PublishesAccessibility() || livePub != 1 {
			t.Errorf("after first accessibilityChildren probe: publishes=%v pubChanged=%d, want true/1",
				liveWin.PublishesAccessibility(), livePub)
		}
	})
}
