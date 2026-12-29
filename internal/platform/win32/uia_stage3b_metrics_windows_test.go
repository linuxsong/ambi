//go:build windows && (amd64 || arm64) && ambi_metrics

package win32

import (
	"runtime"
	"sync/atomic"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWin32UIANativeStage3BMetrics(t *testing.T) {
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	var axCount atomic.Int64
	platform.RegisterExternalEventObserver(func(kind platform.ExternalEventKind) {
		if kind == platform.ExternalEventAccessibility {
			axCount.Add(1)
		}
	})
	t.Cleanup(func() { platform.RegisterExternalEventObserver(nil) })

	prevListen := uiaClientsListening
	uiaClientsListening = func() bool { return true }
	t.Cleanup(func() { uiaClientsListening = prevListen })

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	h := newStage3BTextHandler()
	h.focusID = "ed"
	h.docText = "Metrics text"
	h.textByID["ed"] = platform.AccessibleText{
		ID: "ed", Text: "Metrics text", Anchor: 0, Caret: 7,
		Lines: []platform.TextLine{makeStage3BPlainLine("Metrics text", 10, 10, 120, 20, false)},
	}
	h.unfocusedByID["ed"] = platform.UnfocusedText{Text: "Metrics text"}

	p, w, stop := newUIATestHiddenWindow(t, platform.WindowOptions{
		Title: "Stage3B Metrics", Width: 320, Height: 200, Hidden: true,
	}, h)
	installSkipDisconnectAllGuard(t, p)
	defer stop()

	root := makeStage3BRoot("ed", true)
	b := w.ax.adapter.(*uiaBridge)

	// Unactivated text window: zero allocs, zero text handler calls, zero COM pools.
	allocs := testing.AllocsPerRun(100, func() {
		w.SetAccessibility(root)
		if b.Invalidate() {
			t.Fatal("unactivated Invalidate returned true")
		}
		w.syncAccessibilityFocus()
		p.flushAccessibility()
	})
	if allocs != 0 {
		t.Fatalf("unactivated Stage3B allocs/op = %v, want 0", allocs)
	}
	if len(h.textCalls) != 0 || len(h.unfocCalls) != 0 {
		t.Fatalf("unactivated text handlers invoked: focused=%v unfocused=%v", h.textCalls, h.unfocCalls)
	}
	if uiaNodePool.activeCount() != 0 || uiaTextRangePool.activeCount() != 0 || axCount.Load() != 0 {
		t.Fatalf("unactivated leak/attr: nodes=%d ranges=%d ax=%d",
			uiaNodePool.activeCount(), uiaTextRangePool.activeCount(), axCount.Load())
	}

	// Activate and verify text COM queries attribute ExternalEventAccessibility.
	w.ime.focused = true
	w.syncAccessibilityFocus()
	if err := triggerRealWMGetObject(w.hwnd); err != nil {
		t.Fatalf("triggerRealWMGetObject: %v", err)
	}
	p.flushAccessibility()
	edBase, err := b.ensureCOM(b.tree.nodes[uiaNodeKey{id: "ed"}])
	if err != nil {
		t.Fatalf("ensureCOM(ed): %v", err)
	}
	textObj := uiaSlotCOM(edBase, uiaSlotTextProvider2)

	checkAttr := func(name string, fn func() uint32) {
		t.Helper()
		before := axCount.Load()
		if hr := fn(); hr != 0 {
			t.Fatalf("%s hr=%#x", name, hr)
		}
		if axCount.Load() <= before {
			t.Fatalf("%s did not attribute ExternalEventAccessibility", name)
		}
	}

	var docR uintptr
	checkAttr("DocumentRange", func() uint32 {
		return textObj.call(uiaProvTextDocumentRange, uintptr(unsafe.Pointer(&docR)))
	})
	checkAttr("GetText", func() uint32 {
		var bstr uintptr
		hr := comObject(docR).call(uiaProvRangeGetText, uintptr(uint32(0xFFFFFFFF)), uintptr(unsafe.Pointer(&bstr)))
		if bstr != 0 {
			call(procUiaSysFreeString, bstr)
		}
		return hr
	})
	checkAttr("RangeFromPoint", func() uint32 {
		var r uintptr
		hr := stage3BCallProviderRangeFromPoint(textObj, 20, 20, &r)
		if r != 0 {
			uiaRangeReleaseBase(r)
		}
		return hr
	})
	checkAttr("GetBoundingRectangles", func() uint32 {
		var sa uintptr
		hr := comObject(docR).call(uiaProvRangeGetRects, uintptr(unsafe.Pointer(&sa)))
		if sa != 0 {
			call(procUiaSafeArrayDestroy, sa)
		}
		return hr
	})
	checkAttr("Select", func() uint32 {
		return comObject(docR).call(uiaProvRangeSelect)
	})
	p.runPosted()
	uiaRangeReleaseBase(docR)

	w.Close()
	p.flushPendingDestroys()
	p.flushAccessibility()
	uiaDrainPools(t)
	stop()
	uiaAssertPoolsEmpty(t)
}
