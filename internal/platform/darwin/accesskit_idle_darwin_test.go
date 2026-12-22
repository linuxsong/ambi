//go:build darwin && !ios && arm64

package darwin

import (
	"bytes"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/accesskit"
)

func TestAccessKitMissingLibraryDegradesSafely(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	origLog := log.Writer()
	var logBuf bytes.Buffer
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origLog) })

	missingLib := filepath.Join(t.TempDir(), "missing-libaccesskit.dylib")
	t.Setenv("AMBI_ACCESSKIT_LIB", missingLib)

	for _, tc := range []struct {
		name     string
		unset    bool
		envValue string
		wantLog  bool
	}{
		{name: "default_unset", unset: true, wantLog: false},
		{name: "explicit_disabled", envValue: "0", wantLog: false},
		{name: "explicit_enabled_missing", envValue: "1", wantLog: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.unset {
				useDefaultAccessibility(t)
			} else {
				t.Setenv("AMBI_ACCESSKIT", tc.envValue)
			}
			logBuf.Reset()
			accessKitFallbackOnce = sync.Once{}
			onAnyMain(t, func() {
				if lib := loadWindowAccessKit(); lib != nil {
					t.Errorf("loadWindowAccessKit() = %v, want nil", lib)
				}
			})
			gotLog := strings.Contains(logBuf.String(), "darwin: AccessKit unavailable")
			if gotLog != tc.wantLog {
				t.Errorf("%s: fallback log emitted=%v, want %v (log=%q)", tc.name, gotLog, tc.wantLog, logBuf.String())
			}
		})
	}
}

// TestAccessKitIdleZeroWakeupsWithoutExternalProbe exercises the synthetic
// AccessKit window state without loading libaccesskit.dylib, creating an
// NSWindow, or mutating AMBI_ACCESSKIT.
func TestAccessKitIdleZeroWakeupsWithoutExternalProbe(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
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
	})
}

// TestGUIAccessKitIdleZeroWakeupsWithoutExternalProbe verifies on a real
// Hidden NSWindow with the pinned AccessKit dylib that an unprobed window
// stays inactive with zero queued wakeups until the first external query.
func TestGUIAccessKitIdleZeroWakeupsWithoutExternalProbe(t *testing.T) {
	requireGUIAccessKit(t)

	pubChanged := 0
	h := &darwinAccessKitTestHandler{
		darwinLifecycleStubHandler: &darwinLifecycleStubHandler{},
		onPubChanged: func() {
			pubChanged++
		},
	}
	var w *window
	onMain(t, func() {
		pw, err := gui.NewWindow(platform.WindowOptions{Title: "AccessKit idle check", Width: 200, Height: 120, Hidden: true}, h)
		if err != nil {
			t.Errorf("NewWindow: %v", err)
			return
		}
		w = pw.(*window)
	})
	if w == nil {
		return
	}
	t.Cleanup(func() { onMain(t, w.Close) })

	onMain(t, func() {
		if w.accessKit == nil {
			t.Error("expected live AccessKit backend on window")
			return
		}
		// Flush any startup focus staging before checking steady-state idle.
		w.flushAccessKit()
		w.app.mu.Lock()
		beforeQueue := len(w.app.queue)
		w.app.mu.Unlock()

		w.rescheduleAccessKitIfPending()
		w.flushAccessKit()
		w.app.mu.Lock()
		afterQueue := len(w.app.queue)
		w.app.mu.Unlock()

		if w.PublishesAccessibility() || pubChanged != 0 || afterQueue != beforeQueue {
			t.Errorf("unprobed live window: publishes=%v pubChanged=%d queueDelta=%d, want false/0/0",
				w.PublishesAccessibility(), pubChanged, afterQueue-beforeQueue)
		}

		// First external probe lazily activates once.
		_ = send(w.view, "accessibilityChildren")
		if !w.PublishesAccessibility() || pubChanged != 1 {
			t.Errorf("after first accessibilityChildren probe: publishes=%v pubChanged=%d, want true/1",
				w.PublishesAccessibility(), pubChanged)
		}
	})
}
