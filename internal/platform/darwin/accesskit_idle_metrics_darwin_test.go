//go:build darwin && !ios && arm64 && ambi_metrics

package darwin

import (
	"bytes"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/accesskit"
)

func TestAccessKitExternalEventNotification(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	if err := registerClasses(); err != nil {
		t.Fatalf("registerClasses: %v", err)
	}
	t.Setenv("AMBI_ACCESSKIT", "1")

	var axEvents atomic.Uint64
	var otherEvents atomic.Uint64
	platform.RegisterExternalEventObserver(func(kind platform.ExternalEventKind) {
		if kind == platform.ExternalEventAccessibility {
			axEvents.Add(1)
			return
		}
		otherEvents.Add(1)
	})
	t.Cleanup(func() { platform.RegisterExternalEventObserver(nil) })

	// 0. Default unset state short-circuits without loading AccessKit,
	// logging degradation, or emitting external accessibility events.
	t.Run("DefaultUnsetShortCircuits", func(t *testing.T) {
		origLog := log.Writer()
		var logBuf bytes.Buffer
		log.SetOutput(&logBuf)
		t.Cleanup(func() { log.SetOutput(origLog) })

		useDefaultAccessibility(t)
		t.Setenv("AMBI_ACCESSKIT_LIB", filepath.Join(t.TempDir(), "missing-libaccesskit.dylib"))
		accessKitFallbackOnce = sync.Once{}
		before := axEvents.Load()
		onAnyMain(t, func() {
			if lib := loadWindowAccessKit(); lib != nil {
				t.Errorf("loadWindowAccessKit() = %v, want nil", lib)
			}
		})
		if got := axEvents.Load() - before; got != 0 {
			t.Errorf("default unset emitted %d external AX events, want 0", got)
		}
		if strings.Contains(logBuf.String(), "darwin: AccessKit unavailable") {
			t.Errorf("default unset logged AccessKit degradation: %q", logBuf.String())
		}
	})

	// 1. Missing library with explicit opt-in degrades cleanly without emitting external events.
	t.Run("MissingLibraryDegrades", func(t *testing.T) {
		t.Setenv("AMBI_ACCESSKIT", "1")
		t.Setenv("AMBI_ACCESSKIT_LIB", filepath.Join(t.TempDir(), "missing-libaccesskit.dylib"))
		before := axEvents.Load()
		onAnyMain(t, func() {
			if lib := loadWindowAccessKit(); lib != nil {
				t.Errorf("loadWindowAccessKit() = %v, want nil", lib)
			}
		})
		if got := axEvents.Load() - before; got != 0 {
			t.Errorf("missing library emitted %d external AX events, want 0", got)
		}
	})

	// 2. Synthetic callback test exercises all three exported AX query entry
	// points without requiring libaccesskit.dylib, including early return on
	// unfocused windows and suppression once closed.
	t.Run("QueryCallbacksNoteExternalEvent", func(t *testing.T) {
		onAnyMain(t, func() {
			const fakeView = objc.ID(1)
			a := &app{}
			h := &darwinAccessKitTestHandler{darwinLifecycleStubHandler: &darwinLifecycleStubHandler{}}
			w := &window{
				app:           a,
				h:             h,
				view:          fakeView,
				ready:         true,
				scale:         1,
				focusReported: false, // avoids sending ObjC messages to fakeView
				accessKit:     &accessKitWindow{adapter: &accesskit.Adapter{}},
			}
			viewWindows[fakeView] = w
			defer delete(viewWindows, fakeView)

			before := axEvents.Load()
			w.rescheduleAccessKitIfPending()
			if got := axEvents.Load() - before; got != 0 {
				t.Errorf("idle window emitted %d external AX events, want 0", got)
			}

			_ = accessKitChildren(fakeView, 0)
			if got := axEvents.Load() - before; got != 1 {
				t.Errorf("accessKitChildren emitted %d external AX events, want 1", got)
			}
			_ = accessKitFocused(fakeView, 0)
			if got := axEvents.Load() - before; got != 2 {
				t.Errorf("accessKitFocused emitted %d external AX events, want 2", got)
			}
			_ = accessKitHitTest(fakeView, 0, nsPoint{})
			if got := axEvents.Load() - before; got != 3 {
				t.Errorf("accessKitHitTest emitted %d external AX events, want 3", got)
			}

			w.closed = true
			_ = accessKitChildren(fakeView, 0)
			_ = accessKitFocused(fakeView, 0)
			_ = accessKitHitTest(fakeView, 0, nsPoint{})
			if got := axEvents.Load() - before; got != 3 {
				t.Errorf("closed window AX queries emitted extra events: got %d, want 3", got)
			}
		})
	})

	// 3. With a real AccessKit library, verify zero events before external
	// queries, exactly 1 event on first lazy activation, and exactly 4 events
	// across 4 total external probes.
	t.Run("LiveAdapterProbes", func(t *testing.T) {
		requireAccessKit(t)
		onAnyMain(t, func() {
			lib := loadWindowAccessKit()
			if lib == nil {
				t.Error("loadWindowAccessKit returned nil after requireAccessKit succeeded")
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
			a := &app{nsApp: nsApp}
			pubChanged := 0
			h := &darwinAccessKitTestHandler{
				darwinLifecycleStubHandler: &darwinLifecycleStubHandler{},
				onPubChanged: func() {
					pubChanged++
				},
			}
			w := &window{
				app:           a,
				h:             h,
				nsWindow:      nsWin,
				view:          view,
				hidden:        true,
				ready:         true,
				scale:         1,
				focusReported: true,
				accessKit:     &accessKitWindow{},
			}
			viewWindows[view] = w
			w.accessKit.adapter = lib.NewAdapter(uintptr(view), false, 1, h, a.Post, w.activateAccessKit)
			defer func() {
				w.closed = true
				w.accessKit.adapter.Close()
				delete(viewWindows, view)
				withPool(func() {
					send(nsWin, "setContentView:", objc.ID(0))
					send(view, "release")
					send(nsWin, "close")
					send(nsWin, "release")
				})
			}()

			before := axEvents.Load()
			w.flushAccessKit()
			if got := axEvents.Load() - before; got != 0 || w.PublishesAccessibility() || pubChanged != 0 {
				t.Errorf("unprobed live window: axEvents=%d publishes=%v pubChanged=%d, want 0/false/0",
					got, w.PublishesAccessibility(), pubChanged)
			}

			_ = send(view, "accessibilityChildren")
			if got := axEvents.Load() - before; got != 1 || !w.PublishesAccessibility() || pubChanged != 1 {
				t.Errorf("first external probe: axEvents=%d publishes=%v pubChanged=%d, want 1/true/1",
					got, w.PublishesAccessibility(), pubChanged)
			}

			// Subsequent probes on an active adapter still notify external AX
			// activity so idlecheck classifies them as external interference.
			_ = send(view, "accessibilityChildren")
			_ = send(view, "accessibilityFocusedUIElement")
			_ = send(view, "accessibilityHitTest:", nsPoint{X: 10, Y: 10})
			if got := axEvents.Load() - before; got != 4 || pubChanged != 1 {
				t.Errorf("subsequent external probes: axEvents=%d pubChanged=%d, want 4 and 1",
					got, pubChanged)
			}
		})
	})

	if got := otherEvents.Load(); got != 0 {
		t.Errorf("unexpected non-AX external events recorded: %d", got)
	}
}
