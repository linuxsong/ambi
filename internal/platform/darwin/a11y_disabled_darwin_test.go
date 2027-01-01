//go:build darwin && !ios && arm64

package darwin

import (
	"bytes"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

type a11yDisabledHandler struct {
	recorder
	pubChanges int
}

func (h *a11yDisabledHandler) AccessibilityPublicationChanged() {
	h.pubChanges++
}

func TestAccessibilityEnvDisabledUnit(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	origLog := log.Writer()
	var logBuf bytes.Buffer
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origLog) })

	missingLib := filepath.Join(t.TempDir(), "missing.dylib")
	cases := []struct {
		name         string
		a11y         string
		accessKit    string
		wantDisabled bool
	}{
		{name: "a11y_0_alone", a11y: "0", wantDisabled: true},
		{name: "a11y_0_overrides_accesskit_1", a11y: "0", accessKit: "1", wantDisabled: true},
		{name: "accesskit_0_does_not_disable_native", accessKit: "0", wantDisabled: false},
		{name: "a11y_1_keeps_native_enabled", a11y: "1", wantDisabled: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AMBI_A11Y", tc.a11y)
			t.Setenv("AMBI_ACCESSKIT", tc.accessKit)
			t.Setenv("AMBI_ACCESSKIT_LIB", missingLib)
			logBuf.Reset()
			accessKitFallbackOnce = sync.Once{}

			if got := accessibilityDisabled(); got != tc.wantDisabled {
				t.Fatalf("accessibilityDisabled() = %v, want %v", got, tc.wantDisabled)
			}
			if tc.wantDisabled {
				if lib := loadWindowAccessKit(); lib != nil {
					t.Fatalf("loadWindowAccessKit() = %v, want nil", lib)
				}
				if strings.Contains(logBuf.String(), "darwin: AccessKit unavailable") {
					t.Fatalf("unexpected fallback log when AMBI_A11Y=0: %q", logBuf.String())
				}
			}
		})
	}

	onAnyMain(t, func() {
		fakeView := objc.ID(0x10000dead)
		h := &a11yDisabledHandler{}
		w := &window{
			app:       &app{voiceOverEnabled: true},
			h:         h,
			ready:     true,
			view:      fakeView,
			ax:        axState{disabled: true},
			accessKit: &accessKitWindow{},
		}
		viewWindows[fakeView] = w
		defer delete(viewWindows, fakeView)

		if w.PublishesAccessibility() {
			mainFail("PublishesAccessibility() = true when ax.disabled")
		}
		root := &platform.AXNode{Role: "window", Children: []*platform.AXNode{{ID: "btn", Role: "button", Checked: -1}}}
		w.SetAccessibility(root)
		if w.ax.root != nil || w.ax.updateNeeded || w.accessKit.root != nil {
			mainFatalf("SetAccessibility mutated state while disabled: axRoot=%v dirty=%v kitRoot=%v",
				w.ax.root, w.ax.updateNeeded, w.accessKit.root)
		}
		w.scheduleAXFlush()
		w.flushAX()
		w.ensureAXActive()
		if w.ax.active || w.ax.updateNeeded || w.ax.posted || h.pubChanges != 0 {
			mainFatalf("AX activation leaked while disabled: active=%v dirty=%v posted=%v pubChanges=%d",
				w.ax.active, w.ax.updateNeeded, w.ax.posted, h.pubChanges)
		}
		if got := nativeAXViewWindow(fakeView); got != nil {
			mainFatalf("nativeAXViewWindow = %v, want nil", got)
		}
		if w.nativeAXLive() {
			mainFail("nativeAXLive() = true when ax.disabled")
		}
		if axViewChildren(fakeView, 0) != 0 || axViewFocused(fakeView, 0) != 0 || axViewHitTest(fakeView, 0, nsPoint{}) != 0 {
			mainFail("axView* callbacks did not short-circuit to 0 when ax.disabled")
		}
		w.publishAX(root)
		if w.ax.installed || w.ax.gen != 0 {
			mainFatalf("publishAX ran while disabled: installed=%v gen=%d", w.ax.installed, w.ax.gen)
		}
		w.notifyWebHostsAXChanged()
		if w.accessKit.hostsChanged {
			mainFail("notifyWebHostsAXChanged mutated hostsChanged while disabled")
		}

		// Even if internal fields were pre-populated, disabled gates still block frames, actions, and text notifications.
		w.ax.active = true
		w.ax.nodes = map[axKey]*axInfo{{id: "field"}: {classKind: axClassTextField}}
		w.refreshAXFrames()
		if _, ok := w.axLiveNode(axActionTarget{key: axKey{id: "field"}, elemID: 1}, "press"); ok {
			mainFail("axLiveNode returned ok=true while disabled")
		}
		w.axTextSelected("field")

		// No listener takes precedence over AMBI_A11Y=0 with zero allocations (ADR-104 / Win32 parity).
		w.app.voiceOverEnabled = false
		offAllocs := testing.AllocsPerRun(100, func() {
			if got := w.Announce("Muted", false); got != platform.AnnounceNoListener {
				mainFatalf("VoiceOver-off disabled Announce = %v, want AnnounceNoListener", got)
			}
		})
		if offAllocs != 0 {
			mainFatalf("VoiceOver-off disabled Announce allocs = %v, want 0", offAllocs)
		}

		// With a listener active, AMBI_A11Y=0 returns AnnounceUnsupported with zero allocations.
		w.app.voiceOverEnabled = true
		allocs := testing.AllocsPerRun(100, func() {
			if got := w.Announce("Muted", false); got != platform.AnnounceUnsupported {
				mainFatalf("Announce = %v, want AnnounceUnsupported", got)
			}
		})
		if allocs != 0 {
			mainFatalf("disabled Announce allocs = %v, want 0", allocs)
		}
		w.hidden = true
		if got := w.Announce("Hidden", false); got != platform.AnnounceNoListener {
			mainFatalf("hidden disabled Announce = %v, want AnnounceNoListener", got)
		}
	})
}

func TestGUIAccessibilityDisabledAndCompat(t *testing.T) {
	requireGUI(t)
	origLog := log.Writer()
	var logBuf bytes.Buffer
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origLog) })

	missingLib := filepath.Join(t.TempDir(), "missing.dylib")
	cases := []struct {
		name         string
		a11y         string
		accessKit    string
		wantDisabled bool
	}{
		{name: "a11y_0_overrides_accesskit_1", a11y: "0", accessKit: "1", wantDisabled: true},
		{name: "accesskit_0_keeps_native_ax", accessKit: "0", wantDisabled: false},
		{name: "a11y_1_keeps_native_ax", a11y: "1", wantDisabled: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AMBI_A11Y", tc.a11y)
			t.Setenv("AMBI_ACCESSKIT", tc.accessKit)
			t.Setenv("AMBI_ACCESSKIT_LIB", missingLib)
			logBuf.Reset()
			accessKitFallbackOnce = sync.Once{}

			h := &a11yDisabledHandler{}
			var w *window
			onMain(t, func() {
				pw, err := gui.NewWindow(platform.WindowOptions{Title: "A11Y " + tc.name, Width: 240, Height: 160, Hidden: true}, h)
				if err != nil {
					panic(err)
				}
				w = pw.(*window)
			})
			t.Cleanup(func() { onMain(t, w.Close) })
			onMain(t, func() {
				if w.ax.disabled != tc.wantDisabled {
					mainFatalf("w.ax.disabled = %v, want %v", w.ax.disabled, tc.wantDisabled)
				}
				if w.accessKit != nil || w.view.Class() != clsView || w.PublishesAccessibility() {
					mainFatalf("unexpected initial state: accessKit=%v view=%v publishes=%v",
						w.accessKit, w.view.Class(), w.PublishesAccessibility())
				}
				w.SetAccessibility(&platform.AXNode{Role: "window", Children: []*platform.AXNode{
					{ID: "button", Role: "button", Checked: -1, Actions: []string{"press"}},
				}})
				if tc.wantDisabled {
					if send(w.view, "accessibilityChildren") != 0 {
						mainFail("accessibilityChildren returned non-zero when AMBI_A11Y=0")
					}
					if send(w.view, "accessibilityFocusedUIElement") != 0 {
						mainFail("accessibilityFocusedUIElement returned non-zero when AMBI_A11Y=0")
					}
					if axViewHitTest(w.view, sel("accessibilityHitTest:"), nsPoint{}) != 0 {
						mainFail("axViewHitTest returned non-zero when AMBI_A11Y=0")
					}
					if w.PublishesAccessibility() || w.ax.active || h.pubChanges != 0 {
						mainFatalf("AMBI_A11Y=0 activated native AX: publishes=%v active=%v pubChanges=%d",
							w.PublishesAccessibility(), w.ax.active, h.pubChanges)
					}
					origVO := gui.voiceOverEnabled
					defer func() {
						gui.voiceOverEnabled = origVO
						w.hidden = true
					}()
					if got := w.Announce("Hidden", false); got != platform.AnnounceNoListener {
						mainFatalf("AMBI_A11Y=0 hidden Announce = %v, want AnnounceNoListener", got)
					}
					w.hidden = false
					gui.voiceOverEnabled = false
					if got := w.Announce("Muted", false); got != platform.AnnounceNoListener {
						mainFatalf("AMBI_A11Y=0 VoiceOver-off Announce = %v, want AnnounceNoListener", got)
					}
					gui.voiceOverEnabled = true
					if got := w.Announce("Muted", false); got != platform.AnnounceUnsupported {
						mainFatalf("AMBI_A11Y=0 VoiceOver-on Announce = %v, want AnnounceUnsupported", got)
					}
					return
				}
				kids := axArray(send(w.view, "accessibilityChildren"))
				if !w.PublishesAccessibility() || len(kids) != 1 || kids[0].Class() != clsAXElement {
					mainFatalf("native AX did not activate: publishes=%v kids=%v", w.PublishesAccessibility(), kids)
				}
			})
			if tc.wantDisabled && strings.Contains(logBuf.String(), "darwin: AccessKit unavailable") {
				t.Fatalf("unexpected fallback log when AMBI_A11Y=0: %q", logBuf.String())
			}
		})
	}
}

func TestAccessibilitySemanticDisabledFocusDarwin(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}

	semNode := &platform.AXNode{ID: "sem", Role: "button", Disabled: true, Actions: []string{"focus"}, Checked: -1}
	fp := axActionTarget{
		id:       semNode.ID,
		role:     semNode.Role,
		disabled: true,
		actions:  []string{"focus"},
	}
	if !sameAXActionTarget(fp, semNode, "focus") {
		t.Fatal("sameAXActionTarget(focus) must accept unchanged semantically disabled focus target")
	}
	if sameAXActionTarget(fp, semNode, "press") {
		t.Fatal("sameAXActionTarget(press) must reject Disabled target")
	}
	lostFocus := *semNode
	lostFocus.Actions = nil
	if sameAXActionTarget(fp, &lostFocus, "focus") {
		t.Fatal("sameAXActionTarget(focus) must reject target that lost focus action")
	}
	flipped := *semNode
	flipped.Disabled = false
	if sameAXActionTarget(fp, &flipped, "focus") {
		t.Fatal("sameAXActionTarget(focus) must reject Disabled flip")
	}

	onAnyMain(t, func() {
		a := &app{}
		w := &window{app: a, h: &recorder{}, ready: true}
		fakeEl := objc.ID(0x10000cafe)
		w.ax.active = true
		w.ax.nodes = map[axKey]*axInfo{
			{id: "sem"}: {el: fakeEl, elemID: 42, node: semNode},
		}
		target := axActionTarget{
			key:      axKey{id: "sem"},
			el:       fakeEl,
			elemID:   42,
			id:       "sem",
			role:     "button",
			disabled: true,
			actions:  []string{"focus"},
		}
		if _, ok := w.axLiveNode(target, "focus"); !ok {
			mainFail("axLiveNode(focus) rejected semantically disabled focusable target")
		}
		if _, ok := w.axLiveNode(target, "press"); ok {
			mainFail("axLiveNode(press) accepted Disabled target")
		}

		axRegistry.Lock()
		axRegistry.m[fakeEl] = axRecord{win: w, disabled: true, focus: true, target: target}
		axRegistry.Unlock()
		defer func() {
			axRegistry.Lock()
			delete(axRegistry.m, fakeEl)
			axRegistry.Unlock()
		}()
		queueLen := func() int {
			a.mu.Lock()
			defer a.mu.Unlock()
			return len(a.queue)
		}
		prevPosted := queueLen()
		axSetFocused(fakeEl, 0, true)
		if got := queueLen(); got != prevPosted+1 {
			mainFatalf("axSetFocused(disabled+focus) posted %d callbacks, want %d", got, prevPosted+1)
		}
		axRegistry.Lock()
		axRegistry.m[fakeEl] = axRecord{win: w, disabled: true, focus: false, target: target}
		axRegistry.Unlock()
		axSetFocused(fakeEl, 0, true)
		if got := queueLen(); got != prevPosted+1 {
			mainFatalf("axSetFocused(disabled+no-focus) unexpectedly posted callback: got %d want %d", got, prevPosted+1)
		}
	})
}
