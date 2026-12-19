//go:build darwin && !ios && arm64 && ambi_metrics

package darwin

import (
	"os"
	"path/filepath"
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
	useDefaultAccessibility(t)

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

	// 1. Missing library degrades cleanly without emitting external events.
	t.Run("MissingLibraryDegrades", func(t *testing.T) {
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

	// 2. Synthetic window verifies zero events at idle and NoteExternalEvent
	// on lazy activation even when libaccesskit.dylib is not installed.
	t.Run("ActivateNotesExternalEvent", func(t *testing.T) {
		onAnyMain(t, func() {
			a := &app{}
			h := &darwinAccessKitTestHandler{darwinLifecycleStubHandler: &darwinLifecycleStubHandler{}}
			w := &window{
				app:       a,
				h:         h,
				ready:     true,
				scale:     1,
				accessKit: &accessKitWindow{adapter: &accesskit.Adapter{}},
			}
			before := axEvents.Load()
			w.rescheduleAccessKitIfPending()
			if got := axEvents.Load() - before; got != 0 {
				t.Errorf("idle window emitted %d external AX events, want 0", got)
			}

			w.activateAccessKit()
			if got := axEvents.Load() - before; got != 1 {
				t.Errorf("activateAccessKit emitted %d external AX events, want 1", got)
			}

			w.closed = true
			w.activateAccessKit()
			if got := axEvents.Load() - before; got != 1 {
				t.Errorf("closed activateAccessKit emitted extra events: got %d, want 1", got)
			}
		})
	})

	// 3. With a real AccessKit library, verify zero events before external
	// queries, exactly 1 event on first lazy activation, and continued
	// reporting on subsequent external queries.
	t.Run("LiveAdapterProbes", func(t *testing.T) {
		onAnyMain(t, func() {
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
			if got := axEvents.Load() - before; got < 3 || pubChanged != 1 {
				t.Errorf("subsequent external probes: axEvents=%d pubChanged=%d, want >=3 and 1",
					got, pubChanged)
			}
		})
	})

	if got := otherEvents.Load(); got != 0 {
		t.Errorf("unexpected non-AX external events recorded: %d", got)
	}
}
