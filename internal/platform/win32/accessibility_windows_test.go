//go:build windows

package win32

import (
	"bytes"
	"errors"
	"log"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/accesskit"
	"golang.org/x/sys/windows"
)

type fakeWinAnnouncement struct {
	message   string
	assertive bool
}

type fakeAccessKitBridge struct {
	publishes            bool
	pending              bool
	pendingFn            func() bool
	roots                []*platform.AXNode
	scales               []float64
	focused              []bool
	announcements        []fakeWinAnnouncement
	flushedAnnouncements []fakeWinAnnouncement
	clearCalls           int
	updates              int
	closes               int
	invalidate           bool
	onWMGetObj           func(wParam, lParam uintptr) (uintptr, bool)
	updateGuard          func()
}

func (f *fakeAccessKitBridge) Publishes() bool { return f.publishes }
func (f *fakeAccessKitBridge) Pending() bool {
	if f.pendingFn != nil {
		return f.pendingFn()
	}
	return f.pending
}
func (f *fakeAccessKitBridge) SetRoot(r *platform.AXNode) {
	f.roots = append(f.roots, r)
}
func (f *fakeAccessKitBridge) Invalidate() bool   { return f.invalidate }
func (f *fakeAccessKitBridge) SetScale(s float64) { f.scales = append(f.scales, s) }
func (f *fakeAccessKitBridge) SetFocused(v bool)  { f.focused = append(f.focused, v) }
func (f *fakeAccessKitBridge) Announce(message string, assertive bool) {
	f.announcements = append(f.announcements, fakeWinAnnouncement{message: message, assertive: assertive})
}
func (f *fakeAccessKitBridge) ClearAnnouncements() {
	f.clearCalls++
	f.announcements = nil
	f.pending = false
}
func (f *fakeAccessKitBridge) Close() { f.closes++; f.publishes = false }
func (f *fakeAccessKitBridge) Update() {
	if f.updateGuard != nil {
		f.updateGuard()
	}
	if len(f.announcements) > 0 {
		f.flushedAnnouncements = append(f.flushedAnnouncements, f.announcements...)
		f.announcements = nil
	}
	f.updates++
}
func (f *fakeAccessKitBridge) HandleWMGetObject(wParam, lParam uintptr) (uintptr, bool) {
	if f.onWMGetObj != nil {
		return f.onWMGetObj(wParam, lParam)
	}
	return 0, false
}

func TestAccessibilityFlushDeferredUntilUIBusyZero(t *testing.T) {
	scheduled := 0
	p := &plat{
		windows: make(map[uintptr]*window),
		postAX: func() bool {
			scheduled++
			return true
		},
	}
	bridge := &fakeAccessKitBridge{publishes: true}
	w := &window{
		p:     p,
		dpi:   96,
		ready: true,
		ax:    &accessKitWindow{adapter: bridge},
	}
	p.order = []*window{w}

	bridge.updateGuard = func() {
		if p.uiBusy != 0 {
			t.Errorf("adapter.Update called while uiBusy=%d, want 0", p.uiBusy)
		}
		if w.inFrame {
			t.Error("adapter.Update called while inFrame=true")
		}
	}

	root := &platform.AXNode{ID: "win", Role: "window", Label: "Test", Checked: -1}

	// Staging during uiBusy > 0 must not flush or schedule synchronously and must be blocked if flushAccessibility runs early.
	p.enterUI()
	w.inFrame = true
	w.SetAccessibility(root)
	p.flushAccessibility()
	if bridge.updates != 0 || !w.ax.updateNeeded || scheduled != 0 {
		t.Fatalf("flushed/scheduled while busy: updates=%d updateNeeded=%v scheduled=%d", bridge.updates, w.ax.updateNeeded, scheduled)
	}

	// Still blocked while uiBusy > 0 even after inFrame clears (e.g. inside runPosted or nested Handler).
	w.inFrame = false
	p.flushAccessibility()
	if bridge.updates != 0 || !w.ax.updateNeeded || scheduled != 0 {
		t.Fatalf("flushed/scheduled while uiBusy=1: updates=%d updateNeeded=%v scheduled=%d", bridge.updates, w.ax.updateNeeded, scheduled)
	}

	// Leaving the outermost UI section drops uiBusy to 0 and automatically schedules wmAmbiAX.
	p.leaveUI()
	if scheduled != 1 || !p.axFlushPosted {
		t.Fatalf("leaveUI did not schedule wmAmbiAX: scheduled=%d posted=%v", scheduled, p.axFlushPosted)
	}

	// Simulated top-level wmAmbiAX dispatch runs flush and delivers staged state.
	p.axFlushPosted = false
	p.flushAccessibility()
	if bridge.updates != 1 || w.ax.updateNeeded || len(bridge.roots) != 1 || bridge.roots[0] != root {
		t.Fatalf("top-level flush failed: updates=%d updateNeeded=%v roots=%d", bridge.updates, w.ax.updateNeeded, len(bridge.roots))
	}
}

func TestAccessibilityFlushReentrancyReschedulesOnExit(t *testing.T) {
	scheduled := 0
	p := &plat{
		windows: make(map[uintptr]*window),
		postAX: func() bool {
			scheduled++
			return true
		},
	}
	bridge := &fakeAccessKitBridge{publishes: true}
	w := &window{
		p:     p,
		dpi:   96,
		ready: true,
		ax:    &accessKitWindow{adapter: bridge},
	}
	p.order = []*window{w}

	root1 := &platform.AXNode{ID: "win", Role: "window", Label: "First", Checked: -1}
	root2 := &platform.AXNode{ID: "win", Role: "window", Label: "Second", Checked: -1}

	reentered := false
	bridge.updateGuard = func() {
		if reentered {
			return
		}
		reentered = true
		// Simulate a COM STA message pump reentering during UiaRaiseAutomationEvent:
		// new tree/focus updates and an early wmAmbiAX dispatch arrive while axFlushing == true.
		w.ime.focused = true
		w.syncAccessibilityFocus()
		w.SetAccessibility(root2)
		p.flushAccessibility()
		if bridge.updates != 0 {
			t.Errorf("nested flushAccessibility ran adapter.Update during axFlushing: updates=%d", bridge.updates)
		}
		if scheduled != 0 {
			t.Errorf("nested scheduleAccessibilityFlush posted wmAmbiAX mid-flush: scheduled=%d", scheduled)
		}
	}

	w.ax.root, w.ax.rootChanged, w.ax.updateNeeded = root1, true, true
	p.flushAccessibility()
	if !reentered {
		t.Fatal("reentrancy hook did not run")
	}
	if bridge.updates != 1 {
		t.Fatalf("outer flush ran %d updates, want 1", bridge.updates)
	}
	if !w.ax.updateNeeded || scheduled != 1 || !p.axFlushPosted {
		t.Fatalf("outer flush exit did not reschedule dirty state: updateNeeded=%v scheduled=%d posted=%v",
			w.ax.updateNeeded, scheduled, p.axFlushPosted)
	}

	// Next top-level wmAmbiAX drains the deferred root2 and focus update.
	p.axFlushPosted = false
	p.flushAccessibility()
	if bridge.updates != 2 || w.ax.updateNeeded || len(bridge.roots) != 2 || bridge.roots[1] != root2 {
		t.Fatalf("second flush failed: updates=%d updateNeeded=%v roots=%d", bridge.updates, w.ax.updateNeeded, len(bridge.roots))
	}
	if len(bridge.focused) != 1 || !bridge.focused[0] {
		t.Fatalf("deferred focus not delivered: %v", bridge.focused)
	}

	// Also verify adapter.Pending() alone keeps updateNeeded set and reschedules on exit.
	scheduled = 0
	bridge.pending = true
	w.ax.updateNeeded = true
	p.flushAccessibility()
	if !w.ax.updateNeeded || scheduled != 1 {
		t.Fatalf("adapter.Pending() did not trigger exit reschedule: updateNeeded=%v scheduled=%d", w.ax.updateNeeded, scheduled)
	}
	bridge.pending = false
	p.axFlushPosted = false
	p.flushAccessibility()
	if w.ax.updateNeeded {
		t.Fatal("updateNeeded remained true after pending cleared")
	}
}

func TestAccessibilityClosedSynchronouslyInRetireBeforeFinishDestroy(t *testing.T) {
	p := &plat{windows: make(map[uintptr]*window)}
	bridge := &fakeAccessKitBridge{publishes: true}
	w := &window{
		p:     p,
		hwnd:  0, // zero HWND avoids invoking UiaReturnRawElementProvider on a synthetic test window
		dpi:   96,
		ready: true,
		ax:    &accessKitWindow{adapter: bridge, activated: true},
	}
	p.order = []*window{w}

	// Simulate ADR-040 stage 2 DeferredDestroy holding DestroyWindow past retire().
	release := w.HoldDestroy()
	if release == nil {
		t.Fatal("HoldDestroy returned nil")
	}
	w.retire()
	if bridge.closes != 1 || w.ax != nil || w.PublishesAccessibility() {
		t.Fatalf("retire did not synchronously close accessibility: closes=%d ax=%v publishes=%v",
			bridge.closes, w.ax, w.PublishesAccessibility())
	}
	if w.destroyed {
		t.Fatal("window unexpectedly destroyed while HoldDestroy is held")
	}
	// Idempotent closeAccessibility and release.
	w.closeAccessibility()
	if bridge.closes != 1 {
		t.Fatalf("closeAccessibility closed bridge %d times, want 1", bridge.closes)
	}
	release()
}

func TestAccessibilityFocusRules(t *testing.T) {
	p := &plat{windows: make(map[uintptr]*window)}
	bridge := &fakeAccessKitBridge{publishes: true}
	w := &window{
		p:     p,
		dpi:   96,
		ready: true,
		ax:    &accessKitWindow{adapter: bridge},
	}
	p.order = []*window{w}

	if w.axFocused() {
		t.Fatal("unfocused window reported axFocused=true")
	}
	w.ime.focused = true
	if !w.axFocused() {
		t.Fatal("focused framework HWND reported axFocused=false")
	}
	w.setAccessibilityMenuLoop(true)
	if w.axFocused() {
		t.Fatal("window in native menu loop reported axFocused=true")
	}
	w.setAccessibilityMenuLoop(false)
	if !w.axFocused() {
		t.Fatal("window after native menu loop reported axFocused=false")
	}
	w.inSizeMove = true
	if w.axFocused() {
		t.Fatal("window in size-move loop reported axFocused=true")
	}
	w.inSizeMove = false
	p.flushAccessibility()
	if len(bridge.focused) != 1 || !bridge.focused[0] {
		t.Fatalf("flushed focus = %v, want [true]", bridge.focused)
	}
}

func TestAccessibilityFlushNilRootAndPlaceholderNoSpin(t *testing.T) {
	scheduled := 0
	p := &plat{
		windows: make(map[uintptr]*window),
		postAX: func() bool {
			scheduled++
			return true
		},
	}
	var currentRoot *platform.AXNode
	var dirty bool
	bridge := &fakeAccessKitBridge{publishes: true}
	bridge.pendingFn = func() bool {
		return dirty && currentRoot != nil
	}
	bridge.updateGuard = func() {
		if len(bridge.roots) > 0 {
			currentRoot = bridge.roots[len(bridge.roots)-1]
		}
		if currentRoot != nil {
			dirty = false
		}
	}
	w := &window{
		p:     p,
		dpi:   96,
		ready: true,
		ax:    &accessKitWindow{adapter: bridge, activated: true},
	}
	p.order = []*window{w}

	// Placeholder scale change (root == nil, dirty == true): flush completes
	// without rescheduling wmAmbiAX.
	dirty = true
	w.dpi = 144
	w.accessibilityScaleChanged()
	if scheduled != 1 {
		t.Fatalf("initial scale change scheduled=%d, want 1", scheduled)
	}
	scheduled = 0
	p.axFlushPosted = false
	p.flushAccessibility()
	if scheduled != 0 || w.ax.updateNeeded || p.axFlushPosted {
		t.Fatalf("Placeholder scale flush spun wmAmbiAX: scheduled=%d updateNeeded=%v posted=%v",
			scheduled, w.ax.updateNeeded, p.axFlushPosted)
	}

	// SetAccessibility(nil) on an active window also leaves dirty==true with
	// currentRoot==nil and must not spin wmAmbiAX.
	dirty = true
	w.SetAccessibility(nil)
	scheduled = 0
	p.axFlushPosted = false
	p.flushAccessibility()
	if scheduled != 0 || w.ax.updateNeeded || p.axFlushPosted {
		t.Fatalf("nil-root flush spun wmAmbiAX: scheduled=%d updateNeeded=%v posted=%v",
			scheduled, w.ax.updateNeeded, p.axFlushPosted)
	}
}

func TestAccessibilityHandleWMGetObjectCloseDuringActivateReturnsTrue(t *testing.T) {
	p := &plat{windows: make(map[uintptr]*window)}
	bridge := &fakeAccessKitBridge{}
	w := &window{
		p:     p,
		hwnd:  0, // zero HWND keeps synthetic unit test off native UIA DLL
		dpi:   96,
		ready: true,
		ax:    &accessKitWindow{adapter: bridge},
	}
	p.order = []*window{w}

	bridge.onWMGetObj = func(_, _ uintptr) (uintptr, bool) {
		w.ax.activated = true
		w.retire()
		// Even if a mock/native adapter returned a non-zero LRESULT, win32 must
		// suppress it once the window closed reentrantly and report handled (0, true)
		// for root WM_GETOBJECT(-25) so DefWindowProcW does not re-attach a provider (D4622).
		return 0x4242, true
	}

	lres, ok := w.handleWMGetObject(0, ^uintptr(24))
	if !ok || lres != 0 {
		t.Fatalf("handleWMGetObject(root) returned (%#x, %v) after reentrant retire, want (0, true)", lres, ok)
	}
	if !w.closed || w.ax != nil || bridge.closes != 1 {
		t.Fatalf("post-reentrant-close state: closed=%v ax=%v closes=%d", w.closed, w.ax, bridge.closes)
	}

	// Non-root lParam (e.g. OBJID_CLIENT = -4) still returns (0, false) on reentrant close.
	bridge2 := &fakeAccessKitBridge{}
	w2 := &window{p: p, hwnd: 0, dpi: 96, ready: true, ax: &accessKitWindow{adapter: bridge2}}
	p.order = []*window{w2}
	bridge2.onWMGetObj = func(_, _ uintptr) (uintptr, bool) {
		w2.retire()
		return 0x4242, true
	}
	if lres2, ok2 := w2.handleWMGetObject(0, ^uintptr(3)); ok2 || lres2 != 0 {
		t.Fatalf("handleWMGetObject(non-root) returned (%#x, %v) after reentrant retire, want (0, false)", lres2, ok2)
	}
}

func TestAccessibilityFlushTriStateAndQueryReschedule(t *testing.T) {
	t.Run("mock-tristate-adapter", func(t *testing.T) {
		var scheduled int
		p := &plat{
			windows: make(map[uintptr]*window),
			postAX: func() bool {
				scheduled++
				return true
			},
		}
		const (
			stateInactive = iota
			statePlaceholder
			stateActive
		)
		var (
			currentRoot *platform.AXNode
			dirty       bool
			rustState   = stateInactive
			builds      int
		)
		bridge := &fakeAccessKitBridge{
			pendingFn: func() bool {
				return rustState != stateInactive && dirty && currentRoot != nil
			},
			onWMGetObj: func(_, _ uintptr) (uintptr, bool) {
				switch rustState {
				case stateInactive:
					if dirty && currentRoot != nil {
						dirty = false
						builds++
						rustState = stateActive
					} else {
						rustState = statePlaceholder
					}
				}
				return 0x4242, true
			},
			updateGuard: func() {
				if rustState == stateInactive || !dirty || currentRoot == nil {
					return
				}
				dirty = false
				builds++
				rustState = stateActive
			},
		}
		w := &window{
			p:     p,
			dpi:   96,
			ready: true,
			ax: &accessKitWindow{adapter: &triStateFlushAdapterBridge{
				fakeAccessKitBridge: bridge,
				onRoot: func(r *platform.AXNode) {
					currentRoot = r
					dirty = true
				},
			}, activated: true},
		}
		p.order = []*window{w}

		// 1. Initial empty WM_GETOBJECT enters State::Placeholder (publishes=true, Pending=false).
		bridge.publishes = true
		if _, ok := w.handleWMGetObject(0, ^uintptr(24)); !ok || rustState != statePlaceholder || bridge.Pending() || builds != 0 {
			t.Fatalf("initial WM_GETOBJECT unexpected: ok=%v rustState=%d pending=%v builds=%d",
				ok, rustState, bridge.Pending(), builds)
		}

		// 2. Placeholder scale change without root stays in Placeholder and does not spin.
		w.dpi = 144
		dirty = true
		w.accessibilityScaleChanged()
		scheduled = 0
		p.axFlushPosted = false
		p.flushAccessibility()
		if scheduled != 0 || w.ax.updateNeeded || p.axFlushPosted || bridge.Pending() || rustState != statePlaceholder || builds != 0 {
			t.Fatalf("Placeholder scale flush spun: scheduled=%d updateNeeded=%v posted=%v pending=%v state=%d builds=%d",
				scheduled, w.ax.updateNeeded, p.axFlushPosted, bridge.Pending(), rustState, builds)
		}

		// 3. First SetAccessibility(root1) posts once; flushAccessibility promotes Placeholder -> Active
		// directly in Update() without requiring a second WM_GETOBJECT and without spinning.
		w.SetAccessibility(&platform.AXNode{ID: "win", Role: "window", Label: "Root1", Checked: -1})
		if scheduled != 1 || !p.axFlushPosted {
			t.Fatalf("first SetAccessibility scheduled=%d posted=%v, want (1, true)", scheduled, p.axFlushPosted)
		}
		scheduled = 0
		p.axFlushPosted = false
		p.flushAccessibility()
		if scheduled != 0 || w.ax.updateNeeded || p.axFlushPosted || bridge.Pending() || rustState != stateActive || builds != 1 {
			t.Fatalf("Placeholder promotion mismatch: scheduled=%d updateNeeded=%v posted=%v pending=%v state=%d builds=%d",
				scheduled, w.ax.updateNeeded, p.axFlushPosted, bridge.Pending(), rustState, builds)
		}

		// 4. SetAccessibility(nil) while Active does not spin wmAmbiAX.
		w.SetAccessibility(nil)
		scheduled = 0
		p.axFlushPosted = false
		p.flushAccessibility()
		if scheduled != 0 || w.ax.updateNeeded || p.axFlushPosted || bridge.Pending() || builds != 1 {
			t.Fatalf("nil-root flush spun: scheduled=%d updateNeeded=%v posted=%v pending=%v builds=%d",
				scheduled, w.ax.updateNeeded, p.axFlushPosted, bridge.Pending(), builds)
		}

		// 5. Re-populating delivers the new tree without another WM_GETOBJECT.
		w.SetAccessibility(&platform.AXNode{ID: "win", Role: "window", Label: "Root2", Checked: -1})
		scheduled = 0
		p.axFlushPosted = false
		p.flushAccessibility()
		if scheduled != 0 || w.ax.updateNeeded || p.axFlushPosted || bridge.Pending() || builds != 2 {
			t.Fatalf("follow-up flush mismatch: scheduled=%d updateNeeded=%v posted=%v pending=%v builds=%d",
				scheduled, w.ax.updateNeeded, p.axFlushPosted, bridge.Pending(), builds)
		}
	})

	t.Run("wm-getobject-reschedules-pending", func(t *testing.T) {
		var scheduled int
		p := &plat{
			windows: make(map[uintptr]*window),
			postAX: func() bool {
				scheduled++
				return true
			},
		}
		var pending bool
		bridge := &fakeAccessKitBridge{
			pendingFn: func() bool { return pending },
		}
		w := &window{
			p:     p,
			dpi:   96,
			ready: true,
			ax:    &accessKitWindow{adapter: bridge},
		}
		p.order = []*window{w}

		bridge.onWMGetObj = func(_, _ uintptr) (uintptr, bool) {
			bridge.publishes = true
			pending = true
			return 0x4242, true
		}
		if lres, ok := w.handleWMGetObject(0, ^uintptr(24)); !ok || lres != 0x4242 {
			t.Fatalf("handleWMGetObject = (%#x, %v), want (0x4242, true)", lres, ok)
		}
		if scheduled != 1 || !p.axFlushPosted || !w.ax.updateNeeded {
			t.Fatalf("handleWMGetObject did not reschedule Pending(): scheduled=%d posted=%v updateNeeded=%v",
				scheduled, p.axFlushPosted, w.ax.updateNeeded)
		}
	})

	if os.Getenv("AMBI_GUI_TESTS") != "1" && loadWindowAccessKit() == nil {
		return
	}

	t.Run("real-accesskit-dll", func(t *testing.T) {
		t.Setenv("AMBI_WIN32_UIA", "")
		t.Setenv("AMBI_ACCESSKIT", "1")
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		if err := findProcs(requiredProcs); err != nil {
			t.Fatalf("findProcs(requiredProcs): %v", err)
		}
		inst := call(procGetModuleHandleW, 0)
		if err := registerClasses(inst); err != nil {
			t.Fatalf("registerClasses: %v", err)
		}

		var scheduled int
		p := &plat{
			instance: inst,
			windows:  make(map[uintptr]*window),
			running:  true,
			postAX: func() bool {
				scheduled++
				return true
			},
		}
		p.setThread(windows.GetCurrentThreadId())
		if !active.CompareAndSwap(nil, p) {
			t.Fatal("another win32 plat was unexpectedly active")
		}
		if err := p.initCOM(); err != nil {
			p.setThread(0)
			active.CompareAndSwap(p, nil)
			t.Fatalf("initCOM: %v", err)
		}

		newRealAXWindow := func(h platform.Handler) (*window, uintptr) {
			w := &window{p: p, h: h, dpi: 96, hidden: true}
			p.creating = w
			hwnd, _, err := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(classWindow)), 0, wsPopup,
				0, 0, 16, 16, 0, 0, inst, 0)
			p.creating = nil
			if hwnd == 0 {
				p.shutdown()
				t.Fatalf("CreateWindowExW: %v", err)
			}
			w.ready = true
			p.order = append(p.order, w)
			w.initAccessibility()
			if w.ax == nil {
				p.shutdown()
				t.Fatal("loadWindowAccessKit failed; real accesskit.dll is required under AMBI_GUI_TESTS=1")
			}
			if _, isUIA := w.ax.adapter.(*uiaBridge); isUIA {
				p.shutdown()
				t.Fatal("real-accesskit-dll unexpectedly initialized native *uiaBridge")
			}
			return w, hwnd
		}

		wClean, hwndClean := newRealAXWindow(&recorder{})
		var textLinesCalls int
		var reentered bool
		var wReenter *window
		hReenter := &axTextLinesRecorder{
			recorder: &recorder{},
			onTextLines: func(id string) (platform.AccessibleText, bool) {
				textLinesCalls++
				if !reentered {
					reentered = true
					wReenter.ax.adapter.SetRoot(nil)
				}
				return platform.AccessibleText{
					ID:   id,
					Text: "abc",
					Lines: []platform.TextLine{
						{ID: 1, Start: 0, End: 3, Width: 24, Height: 14, Clusters: []int{1, 1, 1}, WordStarts: []int{0}},
					},
				}, true
			},
		}
		wReenter, hwndReenter := newRealAXWindow(hReenter)

		defer func() {
			if !p.dead {
				p.shutdown()
			}
			if call(procIsWindow, hwndClean) != 0 {
				call(procDestroyWindow, hwndClean)
			}
			if call(procIsWindow, hwndReenter) != 0 {
				call(procDestroyWindow, hwndReenter)
			}
		}()

		// Part A: Clean Placeholder -> first SetAccessibility + flushAccessibility
		// directly promotes to State::Active without a second WM_GETOBJECT or spinning.
		_, _ = wClean.handleWMGetObject(0, ^uintptr(24))
		if !wClean.PublishesAccessibility() || wClean.ax.adapter.Pending() {
			t.Fatalf("wClean after initial WM_GETOBJECT: publishes=%v pending=%v",
				wClean.PublishesAccessibility(), wClean.ax.adapter.Pending())
		}
		scheduled = 0
		p.axFlushPosted = false
		wClean.SetAccessibility(&platform.AXNode{
			ID: "win", Role: "window", Label: "Root1", Checked: -1,
			Children: []*platform.AXNode{
				{ID: "btn", Role: "button", Label: "OK", Checked: -1},
			},
		})
		if scheduled != 1 || !p.axFlushPosted {
			t.Fatalf("wClean first SetAccessibility scheduled=%d posted=%v, want (1, true)", scheduled, p.axFlushPosted)
		}
		scheduled = 0
		p.axFlushPosted = false
		p.flushAccessibility()
		if scheduled != 0 || wClean.ax.updateNeeded || p.axFlushPosted || wClean.ax.adapter.Pending() {
			t.Fatalf("wClean Placeholder flush spun or stayed pending: scheduled=%d updateNeeded=%v posted=%v pending=%v",
				scheduled, wClean.ax.updateNeeded, p.axFlushPosted, wClean.ax.adapter.Pending())
		}

		// Part B: Placeholder first-frame TextLines reentrant SetRoot(nil) resets mapper
		// cleanly to blank Placeholder without spinning, and next SetAccessibility promotes Active.
		_, _ = wReenter.handleWMGetObject(0, ^uintptr(24))
		if !wReenter.PublishesAccessibility() || wReenter.ax.adapter.Pending() {
			t.Fatalf("wReenter initial Placeholder state mismatch: publishes=%v pending=%v",
				wReenter.PublishesAccessibility(), wReenter.ax.adapter.Pending())
		}
		textTree := func(label string) *platform.AXNode {
			return &platform.AXNode{
				ID: "win", Role: "window", Label: label, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "notes", Role: "textfield", Label: "Notes", Value: "abc", Checked: -1, Focused: true},
				},
			}
		}

		scheduled = 0
		p.axFlushPosted = false
		wReenter.SetAccessibility(textTree("First"))
		if scheduled != 1 || !p.axFlushPosted {
			t.Fatalf("wReenter first SetAccessibility scheduled=%d posted=%v, want (1, true)", scheduled, p.axFlushPosted)
		}
		scheduled = 0
		p.axFlushPosted = false
		p.flushAccessibility()
		if !reentered || textLinesCalls != 1 {
			t.Fatalf("TextLines reentrancy hook did not run once: reentered=%v calls=%d", reentered, textLinesCalls)
		}
		if scheduled != 0 || wReenter.ax.updateNeeded || p.axFlushPosted || wReenter.ax.adapter.Pending() || wReenter.ax.adapter.Invalidate() {
			t.Fatalf("reentrant SetRoot(nil) did not reset blank Placeholder cleanly: scheduled=%d updateNeeded=%v posted=%v pending=%v editor=%v",
				scheduled, wReenter.ax.updateNeeded, p.axFlushPosted, wReenter.ax.adapter.Pending(), wReenter.ax.adapter.Invalidate())
		}

		// Next SetAccessibility promotes from Placeholder directly to Active without a second WM_GETOBJECT.
		wReenter.SetAccessibility(textTree("Second"))
		if scheduled != 1 || !p.axFlushPosted {
			t.Fatalf("wReenter second SetAccessibility scheduled=%d posted=%v, want (1, true)", scheduled, p.axFlushPosted)
		}
		scheduled = 0
		p.axFlushPosted = false
		p.flushAccessibility()
		if textLinesCalls != 2 || scheduled != 0 || wReenter.ax.updateNeeded || p.axFlushPosted || wReenter.ax.adapter.Pending() || !wReenter.ax.adapter.Invalidate() {
			t.Fatalf("recovery promotion to Active failed: textLines=%d scheduled=%d updateNeeded=%v posted=%v pending=%v editor=%v",
				textLinesCalls, scheduled, wReenter.ax.updateNeeded, p.axFlushPosted, wReenter.ax.adapter.Pending(), wReenter.ax.adapter.Invalidate())
		}

		// Active nil-root flush also does not spin.
		wReenter.SetAccessibility(nil)
		scheduled = 0
		p.axFlushPosted = false
		p.flushAccessibility()
		if scheduled != 0 || wReenter.ax.updateNeeded || p.axFlushPosted || wReenter.ax.adapter.Pending() {
			t.Fatalf("nil-root Active flush spun: scheduled=%d updateNeeded=%v posted=%v pending=%v",
				scheduled, wReenter.ax.updateNeeded, p.axFlushPosted, wReenter.ax.adapter.Pending())
		}
		p.shutdown()
	})
}

type axTextLinesRecorder struct {
	*recorder
	onTextLines func(string) (platform.AccessibleText, bool)
}

func (r *axTextLinesRecorder) TextLines(id string) (platform.AccessibleText, bool) {
	if r.onTextLines != nil {
		return r.onTextLines(id)
	}
	return platform.AccessibleText{}, false
}

type triStateFlushAdapterBridge struct {
	*fakeAccessKitBridge
	onRoot func(*platform.AXNode)
}

func (b *triStateFlushAdapterBridge) SetRoot(r *platform.AXNode) {
	b.fakeAccessKitBridge.SetRoot(r)
	if b.onRoot != nil {
		b.onRoot(r)
	}
}

func TestAccessibilityAnnounceUiaGatingAndSafePoint(t *testing.T) {
	origListening := uiaClientsListening
	defer func() { uiaClientsListening = origListening }()

	listening := false
	uiaClientsListening = func() bool { return listening }

	scheduled := 0
	p := &plat{
		windows: make(map[uintptr]*window),
		postAX: func() bool {
			scheduled++
			return true
		},
	}
	bridge := &fakeAccessKitBridge{publishes: true}
	w := &window{
		p:     p,
		dpi:   96,
		ready: true,
		ax:    &accessKitWindow{adapter: bridge},
	}
	p.order = []*window{w}

	// No UIA listeners: zero-allocation skip even if adapter.Publishes() is true.
	allocs := testing.AllocsPerRun(100, func() {
		if res := w.Announce("Muted", false); res != platform.AnnounceNoListener {
			t.Fatalf("no-listener Announce = %v, want AnnounceNoListener", res)
		}
	})
	if allocs != 0 || len(bridge.announcements) != 0 || scheduled != 0 {
		t.Fatalf("no-listener allocs=%v announcements=%d scheduled=%d", allocs, len(bridge.announcements), scheduled)
	}

	// Listening true, but adapter missing -> AnnounceUnsupported.
	listening = true
	noAX := &window{p: p, dpi: 96, ready: true}
	if res := noAX.Announce("No adapter", false); res != platform.AnnounceUnsupported {
		t.Fatalf("nil-ax Announce = %v, want AnnounceUnsupported", res)
	}

	// Listening true, but adapter not yet activated -> AnnounceNoListener.
	bridge.publishes = false
	if res := w.Announce("Inactive", false); res != platform.AnnounceNoListener {
		t.Fatalf("inactive-ax Announce = %v, want AnnounceNoListener", res)
	}

	// Hidden or closed -> AnnounceNoListener.
	bridge.publishes = true
	w.hidden = true
	if res := w.Announce("Hidden", false); res != platform.AnnounceNoListener {
		t.Fatalf("hidden Announce = %v, want AnnounceNoListener", res)
	}
	w.hidden = false

	// Listening & active during uiBusy > 0: queues on bridge and flushes at uiBusy == 0 safe point.
	p.enterUI()
	if res := w.Announce("Safe queued", true); res != platform.AnnounceDelivered {
		t.Fatalf("active Announce = %v, want AnnounceDelivered", res)
	}
	if len(bridge.announcements) != 1 || bridge.announcements[0] != (fakeWinAnnouncement{"Safe queued", true}) {
		t.Fatalf("bridge announcements = %+v", bridge.announcements)
	}
	if bridge.updates != 0 || scheduled != 0 || !w.ax.updateNeeded {
		t.Fatalf("flushed prematurely during uiBusy=1: updates=%d scheduled=%d updateNeeded=%v", bridge.updates, scheduled, w.ax.updateNeeded)
	}
	p.leaveUI()
	if scheduled != 1 || !p.axFlushPosted {
		t.Fatalf("leaveUI did not schedule wmAmbiAX: scheduled=%d posted=%v", scheduled, p.axFlushPosted)
	}

	// First safe-point flush; if Pending() remains true (e.g. same-text second step), reschedules next flush.
	bridge.pending = true
	p.axFlushPosted = false
	scheduled = 0
	p.flushAccessibility()
	if bridge.updates != 1 || !w.ax.updateNeeded || scheduled != 1 {
		t.Fatalf("post-step1 flush: updates=%d updateNeeded=%v scheduled=%d", bridge.updates, w.ax.updateNeeded, scheduled)
	}
	bridge.pending = false
	p.axFlushPosted = false
	scheduled = 0
	p.flushAccessibility()
	if bridge.updates != 2 || w.ax.updateNeeded || scheduled != 0 {
		t.Fatalf("post-step2 flush: updates=%d updateNeeded=%v scheduled=%d", bridge.updates, w.ax.updateNeeded, scheduled)
	}

	// Same-callback Announce followed by Hide drops pending announcements while
	// still flushing staged semantic tree and focus updates.
	bridge.flushedAnnouncements = nil
	bridge.roots = nil
	bridge.focused = nil
	p.enterUI()
	if res := w.Announce("Drop on hide", false); res != platform.AnnounceDelivered {
		t.Fatalf("pre-hide Announce = %v, want AnnounceDelivered", res)
	}
	hiddenRoot := &platform.AXNode{ID: "win", Role: "window", Label: "Hidden", Checked: -1}
	w.SetAccessibility(hiddenRoot)
	w.syncAccessibilityFocus()
	w.hidden = true
	w.clearAccessibilityAnnouncements()
	p.leaveUI()
	p.axFlushPosted = false
	p.flushAccessibility()
	if len(bridge.flushedAnnouncements) != 0 || bridge.clearCalls == 0 {
		t.Fatalf("hidden flush leaked announcements=%+v clears=%d", bridge.flushedAnnouncements, bridge.clearCalls)
	}
	if len(bridge.roots) != 1 || bridge.roots[0] != hiddenRoot || len(bridge.focused) != 1 {
		t.Fatalf("hidden flush skipped tree/focus: roots=%d focused=%v", len(bridge.roots), bridge.focused)
	}

	// Same-text repeat re-emit step encountering Hide before second safe point
	// must be dropped and not emitted when wmAmbiAX runs while hidden.
	w.hidden = false
	bridge.flushedAnnouncements = nil
	bridge.roots = nil
	bridge.updates = 0
	p.enterUI()
	if res := w.Announce("Repeat", true); res != platform.AnnounceDelivered {
		t.Fatalf("repeat Announce = %v, want AnnounceDelivered", res)
	}
	bridge.pending = true // simulate clear step leaving step-2 re-emit pending
	p.leaveUI()
	p.axFlushPosted = false
	scheduled = 0
	p.flushAccessibility() // step 1 runs while visible
	if !w.ax.updateNeeded || scheduled != 1 {
		t.Fatalf("step 1 did not schedule step 2: updateNeeded=%v scheduled=%d", w.ax.updateNeeded, scheduled)
	}
	// Window hides before step 2 runs; enqueue a replacement step as if queued for step 2
	// and stage a normal tree update to confirm tree flushes without the repeat step.
	bridge.flushedAnnouncements = nil
	bridge.announcements = []fakeWinAnnouncement{{message: "Repeat", assertive: true}}
	w.hidden = true
	w.clearAccessibilityAnnouncements()
	step2Root := &platform.AXNode{ID: "win", Role: "window", Label: "AfterHide", Checked: -1}
	w.SetAccessibility(step2Root)
	p.axFlushPosted = false
	p.flushAccessibility()
	if len(bridge.flushedAnnouncements) != 0 || w.ax.updateNeeded {
		t.Fatalf("step 2 leaked after Hide: flushed=%+v updateNeeded=%v", bridge.flushedAnnouncements, w.ax.updateNeeded)
	}
	if len(bridge.roots) != 1 || bridge.roots[0] != step2Root {
		t.Fatalf("hidden step 2 skipped normal root update: roots=%+v", bridge.roots)
	}
}

func TestAccessibilityEnvPrecedence(t *testing.T) {
	origListening := uiaClientsListening
	defer func() { uiaClientsListening = origListening }()
	uiaClientsListening = func() bool { return true }

	missingLib := t.TempDir() + `\missing-accesskit.dll`
	cases := []struct {
		name      string
		a11y      string
		accessKit string
		uia       string
	}{
		{name: "a11y_0_alone", a11y: "0"},
		{name: "a11y_0_overrides_uia_1", a11y: "0", uia: "1"},
		{name: "a11y_0_overrides_accesskit_1", a11y: "0", accessKit: "1"},
		{name: "a11y_0_overrides_uia_and_accesskit_1", a11y: "0", accessKit: "1", uia: "1"},
		{name: "accesskit_0_compat_overrides_uia_1", accessKit: "0", uia: "1"},
		{name: "a11y_1_keeps_accesskit_0_compat", a11y: "1", accessKit: "0", uia: "1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AMBI_A11Y", tc.a11y)
			t.Setenv("AMBI_ACCESSKIT", tc.accessKit)
			t.Setenv("AMBI_WIN32_UIA", tc.uia)
			t.Setenv("AMBI_ACCESSKIT_LIB", missingLib)
			if lib := loadWindowAccessKit(); lib != nil {
				t.Fatalf("loadWindowAccessKit() = %v, want nil", lib)
			}
			w := &window{p: &plat{windows: make(map[uintptr]*window)}, hwnd: 1, dpi: 96, ready: true}
			w.initAccessibility()
			if w.ax != nil || w.PublishesAccessibility() {
				t.Fatalf("initAccessibility created ax=%v publishes=%v, want nil/false", w.ax, w.PublishesAccessibility())
			}
			w.SetAccessibility(&platform.AXNode{Role: "window"})
			if got := w.Announce("Muted", false); got != platform.AnnounceUnsupported {
				t.Fatalf("Announce = %v, want AnnounceUnsupported", got)
			}
		})
	}

	t.Run("a11y_1_allows_uia_1", func(t *testing.T) {
		t.Setenv("AMBI_A11Y", "1")
		t.Setenv("AMBI_ACCESSKIT", "")
		t.Setenv("AMBI_WIN32_UIA", "1")
		t.Setenv("AMBI_ACCESSKIT_LIB", missingLib)
		w := &window{p: &plat{windows: make(map[uintptr]*window)}, hwnd: 1, dpi: 96, ready: true}
		w.initAccessibility()
		if w.ax == nil || w.ax.adapter == nil {
			t.Fatal("AMBI_A11Y=1 + AMBI_WIN32_UIA=1 did not initialize UIA bridge")
		}
		if _, ok := w.ax.adapter.(*uiaBridge); !ok {
			t.Fatalf("adapter type = %T, want *uiaBridge", w.ax.adapter)
		}
	})

	t.Run("uia_1_overrides_accesskit_1_and_skips_bundle_load", func(t *testing.T) {
		origDisabled := accessKitDisabledByBundle
		origLoad := loadAccessKitLibrary
		t.Cleanup(func() {
			accessKitDisabledByBundle = origDisabled
			loadAccessKitLibrary = origLoad
		})
		disabledCalls, loadCalls := 0, 0
		accessKitDisabledByBundle = func() bool {
			disabledCalls++
			return true
		}
		loadAccessKitLibrary = func() (*accesskit.Library, error) {
			loadCalls++
			return nil, errors.New("should not be called")
		}
		t.Setenv("AMBI_A11Y", "")
		t.Setenv("AMBI_ACCESSKIT", "1")
		t.Setenv("AMBI_WIN32_UIA", "1")
		w := &window{p: &plat{windows: make(map[uintptr]*window)}, hwnd: 1, dpi: 96, ready: true}
		w.initAccessibility()
		if w.ax == nil || w.ax.adapter == nil {
			t.Fatal("AMBI_WIN32_UIA=1 + AMBI_ACCESSKIT=1 did not initialize UIA bridge")
		}
		if _, ok := w.ax.adapter.(*uiaBridge); !ok {
			t.Fatalf("adapter type = %T, want *uiaBridge", w.ax.adapter)
		}
		if disabledCalls != 0 || loadCalls != 0 {
			t.Fatalf("native UIA path called AccessKit hooks: disabled=%d load=%d", disabledCalls, loadCalls)
		}
	})

	t.Run("accesskit_1_fail_closed_and_logs_once", func(t *testing.T) {
		cases := []struct {
			name        string
			accessKit   string
			win32UIA    string
			bundledOff  bool
			loadErr     error
			wantLogText string
		}{
			{
				name:        "explicit_accesskit_disabled_by_bundle",
				accessKit:   "1",
				bundledOff:  true,
				wantLogText: "win32: AccessKit unavailable: " + accesskit.ErrDisabled.Error(),
			},
			{
				name:        "explicit_accesskit_overrides_uia_0_disabled_by_bundle",
				accessKit:   "1",
				win32UIA:    "0",
				bundledOff:  true,
				wantLogText: "win32: AccessKit unavailable: " + accesskit.ErrDisabled.Error(),
			},
			{
				name:        "explicit_accesskit_load_error",
				accessKit:   "1",
				loadErr:     errors.New("synthetic missing dll"),
				wantLogText: "win32: AccessKit unavailable: synthetic missing dll",
			},
			{
				name:       "default_disabled_by_bundle_silent",
				bundledOff: true,
			},
			{
				name:        "default_load_error_logs_once",
				loadErr:     errors.New("synthetic default missing dll"),
				wantLogText: "win32: AccessKit unavailable: synthetic default missing dll",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				origDisabled := accessKitDisabledByBundle
				origLoad := loadAccessKitLibrary
				origLogOut := log.Writer()
				accessKitUnavailableOnce = sync.Once{}
				var logBuf bytes.Buffer
				log.SetOutput(&logBuf)
				t.Cleanup(func() {
					accessKitDisabledByBundle = origDisabled
					loadAccessKitLibrary = origLoad
					log.SetOutput(origLogOut)
					accessKitUnavailableOnce = sync.Once{}
				})
				loadCalls := 0
				accessKitDisabledByBundle = func() bool { return tc.bundledOff }
				loadAccessKitLibrary = func() (*accesskit.Library, error) {
					loadCalls++
					return nil, tc.loadErr
				}
				t.Setenv("AMBI_A11Y", "")
				t.Setenv("AMBI_ACCESSKIT", tc.accessKit)
				t.Setenv("AMBI_WIN32_UIA", tc.win32UIA)

				for range 2 {
					w := &window{p: &plat{windows: make(map[uintptr]*window)}, hwnd: 1, dpi: 96, ready: true}
					w.initAccessibility()
					if w.ax != nil || w.PublishesAccessibility() {
						t.Fatalf("expected fail-closed nil adapter, got ax=%v publishes=%v", w.ax, w.PublishesAccessibility())
					}
				}
				wantLoadCalls := 2
				if tc.bundledOff {
					wantLoadCalls = 0
				}
				if loadCalls != wantLoadCalls {
					t.Fatalf("loadCalls = %d, want %d", loadCalls, wantLoadCalls)
				}
				logged := logBuf.String()
				if tc.wantLogText == "" {
					if logged != "" {
						t.Fatalf("expected silent disabled-by-bundle default, got log %q", logged)
					}
					return
				}
				if count := strings.Count(logged, tc.wantLogText); count != 1 {
					t.Fatalf("log count for %q = %d, want 1; full log=%q", tc.wantLogText, count, logged)
				}
			})
		}
	})
}

func TestAccessibilitySchedulingAndFlushGates(t *testing.T) {
	t.Run("platform_gate_combinations", func(t *testing.T) {
		var nilPlat *plat
		if nilPlat.atUISafePoint() || nilPlat.canFlushAccessibility() || nilPlat.canScheduleAccessibilityFlush() {
			t.Fatal("nil plat must report false for all accessibility gates")
		}

		cases := []struct {
			name         string
			mutate       func(*plat)
			wantSafe     bool
			wantFlush    bool
			wantSchedule bool
		}{
			{"ready_with_post_hook", nil, true, true, true},
			{"ready_with_helper_only", func(p *plat) { p.postAX = nil; p.helper = 1 }, true, true, true},
			{"no_helper_or_post_hook", func(p *plat) { p.postAX = nil; p.helper = 0 }, true, true, false},
			{"ui_busy", func(p *plat) { p.uiBusy = 1 }, false, false, false},
			{"shutting_down", func(p *plat) { p.shuttingDown = true }, false, false, false},
			{"dead", func(p *plat) { p.dead = true }, false, false, false},
			{"ax_flushing", func(p *plat) { p.axFlushing = true }, true, false, false},
			{"ax_flush_posted", func(p *plat) { p.axFlushPosted = true }, true, true, false},
			{"uia_retry_armed", func(p *plat) { p.uia.retry.armed = true }, true, true, false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				p := &plat{postAX: func() bool { return true }}
				if tc.mutate != nil {
					tc.mutate(p)
				}
				if got := p.atUISafePoint(); got != tc.wantSafe {
					t.Errorf("atUISafePoint() = %v, want %v", got, tc.wantSafe)
				}
				if got := p.canFlushAccessibility(); got != tc.wantFlush {
					t.Errorf("canFlushAccessibility() = %v, want %v", got, tc.wantFlush)
				}
				if got := p.canScheduleAccessibilityFlush(); got != tc.wantSchedule {
					t.Errorf("canScheduleAccessibilityFlush() = %v, want %v", got, tc.wantSchedule)
				}
			})
		}
	})

	t.Run("schedule_source_guard_blocks_direct_calls", func(t *testing.T) {
		var nilPlat *plat
		nilPlat.scheduleAccessibilityFlush()

		blockedCases := []struct {
			name   string
			mutate func(*plat)
		}{
			{"ui_busy", func(p *plat) { p.uiBusy = 1 }},
			{"uia_retry_armed", func(p *plat) { p.uia.retry.armed = true }},
			{"ax_flushing", func(p *plat) { p.axFlushing = true }},
			{"ax_flush_posted", func(p *plat) { p.axFlushPosted = true }},
			{"shutting_down", func(p *plat) { p.shuttingDown = true }},
			{"dead", func(p *plat) { p.dead = true }},
		}
		for _, tc := range blockedCases {
			t.Run(tc.name, func(t *testing.T) {
				posts := 0
				p := &plat{
					postAX: func() bool {
						posts++
						return true
					},
				}
				tc.mutate(p)
				p.scheduleAccessibilityFlush()
				if posts != 0 {
					t.Fatalf("direct scheduleAccessibilityFlush posted %d times under %s, want 0", posts, tc.name)
				}
			})
		}

		posts := 0
		p := &plat{
			postAX: func() bool {
				posts++
				return true
			},
		}
		p.scheduleAccessibilityFlush()
		if posts != 1 || !p.axFlushPosted {
			t.Fatalf("ready scheduleAccessibilityFlush posts=%d axFlushPosted=%v, want (1, true)", posts, p.axFlushPosted)
		}
	})

	t.Run("window_flush_and_handler_query_gates", func(t *testing.T) {
		var nilWin *window
		if nilWin.canFlushAccessibility() || nilWin.canQueryHandlerInUIA() {
			t.Fatal("nil window must report false for accessibility gates")
		}

		cases := []struct {
			name      string
			mutate    func(*window)
			wantFlush bool
			wantQuery bool
		}{
			{"ready", nil, true, true},
			{"ax_flushing_allows_window_flush_blocks_handler_query", func(w *window) { w.p.axFlushing = true }, true, false},
			{"nil_handler_allows_window_flush_blocks_handler_query", func(w *window) { w.h = nil }, true, false},
			{"nil_plat", func(w *window) { w.p = nil }, false, false},
			{"closed", func(w *window) { w.closed = true }, false, false},
			{"in_frame", func(w *window) { w.inFrame = true }, false, false},
			{"ui_busy", func(w *window) { w.p.uiBusy = 1 }, false, false},
			{"shutting_down", func(w *window) { w.p.shuttingDown = true }, false, false},
			{"dead", func(w *window) { w.p.dead = true }, false, false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				w := &window{p: &plat{}, h: &recorder{}}
				if tc.mutate != nil {
					tc.mutate(w)
				}
				if got := w.canFlushAccessibility(); got != tc.wantFlush {
					t.Errorf("canFlushAccessibility() = %v, want %v", got, tc.wantFlush)
				}
				if got := w.canQueryHandlerInUIA(); got != tc.wantQuery {
					t.Errorf("canQueryHandlerInUIA() = %v, want %v", got, tc.wantQuery)
				}
			})
		}
	})

	t.Run("window_flush_blocks_shutdown_dead_and_in_frame", func(t *testing.T) {
		blockedCases := []struct {
			name   string
			mutate func(*window)
		}{
			{"shutting_down", func(w *window) { w.p.shuttingDown = true }},
			{"dead", func(w *window) { w.p.dead = true }},
			{"in_frame", func(w *window) { w.inFrame = true }},
			{"ui_busy", func(w *window) { w.p.uiBusy = 1 }},
			{"closed", func(w *window) { w.closed = true }},
		}
		for _, tc := range blockedCases {
			t.Run(tc.name, func(t *testing.T) {
				bridge := &fakeAccessKitBridge{publishes: true}
				w := &window{
					p:     &plat{},
					dpi:   96,
					ready: true,
					ax:    &accessKitWindow{adapter: bridge, updateNeeded: true},
				}
				tc.mutate(w)
				if blocked := w.flushAccessibility(); blocked || bridge.updates != 0 || !w.ax.updateNeeded {
					t.Fatalf("flushAccessibility under %s = blocked:%v updates:%d updateNeeded:%v, want (false, 0, true)",
						tc.name, blocked, bridge.updates, w.ax.updateNeeded)
				}
			})
		}

		// Per-window flush still runs inside plat.flushAccessibility while p.axFlushing is true.
		bridge := &fakeAccessKitBridge{publishes: true}
		w := &window{
			p:     &plat{axFlushing: true},
			dpi:   96,
			ready: true,
			ax:    &accessKitWindow{adapter: bridge, updateNeeded: true},
		}
		if blocked := w.flushAccessibility(); blocked || bridge.updates != 1 || w.ax.updateNeeded {
			t.Fatalf("flushAccessibility during axFlushing = blocked:%v updates:%d updateNeeded:%v, want (false, 1, false)",
				blocked, bridge.updates, w.ax.updateNeeded)
		}
	})

	t.Run("uia_disconnect_gate_preserves_shutdown_drain", func(t *testing.T) {
		var nilPlat *plat
		if nilPlat.canFlushUIADisconnect(false) || nilPlat.canFlushUIADisconnect(true) {
			t.Fatal("nil plat must block UIA disconnect flush")
		}
		p := &plat{shuttingDown: true}
		if p.canFlushUIADisconnect(false) {
			t.Fatal("canFlushUIADisconnect(false) must be false during shutdown")
		}
		if !p.canFlushUIADisconnect(true) {
			t.Fatal("canFlushUIADisconnect(true) must remain true during shutdown drain")
		}
		p.dead = true
		if p.canFlushUIADisconnect(true) {
			t.Fatal("canFlushUIADisconnect(true) must be false when plat is dead")
		}
		p.dead = false
		p.uiBusy = 1
		if p.canFlushUIADisconnect(true) {
			t.Fatal("canFlushUIADisconnect(true) must be false while uiBusy > 0")
		}
		p.uiBusy = 0
		p.order = []*window{{p: p, inFrame: true}}
		if p.canFlushUIADisconnect(true) {
			t.Fatal("canFlushUIADisconnect(true) must be false while any window is in Frame")
		}
	})
}
