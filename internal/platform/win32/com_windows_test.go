//go:build windows

package win32

import (
	"runtime"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestCOMHandler(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	iid := windows.GUID{Data1: 0x1f00}
	other := windows.GUID{Data1: 0x1f01}
	var gotA, gotB uintptr
	invoke := func(a, b uintptr) uint32 {
		gotA, gotB = a, b
		return hrNoInterface
	}
	obj, err := newCOMHandler(iid, invoke)
	if err != nil {
		t.Fatal(err)
	}
	native := (*comHandler)(addrPointer(uintptr(obj)))
	slot, vtable := native.slot, native.vtable
	for _, id := range []windows.GUID{iidIUnknown, iid} {
		var out comObject
		if hr := obj.call(unknownQueryInterface, uintptr(unsafe.Pointer(&id)), uintptr(unsafe.Pointer(&out))); hr != 0 || out != obj {
			t.Fatalf("QueryInterface(%v): HRESULT %#x, got %#x, want %#x", id, hr, out, obj)
		}
		if n := out.call(unknownRelease); n != 1 {
			t.Fatalf("release of QueryInterface reference: count %d, want 1", n)
		}
	}
	out := obj
	if hr := obj.call(unknownQueryInterface, uintptr(unsafe.Pointer(&other)), uintptr(unsafe.Pointer(&out))); hr != hrNoInterface || out != 0 {
		t.Fatalf("QueryInterface(other): HRESULT %#x, out %#x", hr, out)
	}
	if hr := obj.call(unknownQueryInterface, uintptr(unsafe.Pointer(&iid)), 0); hr != hrPointer {
		t.Fatalf("QueryInterface(nil out): HRESULT %#x", hr)
	}
	out = obj
	if hr := obj.call(unknownQueryInterface, 0, uintptr(unsafe.Pointer(&out))); hr != hrPointer || out != 0 {
		t.Fatalf("QueryInterface(nil IID): HRESULT %#x, out %#x", hr, out)
	}
	if n := obj.call(unknownAddRef); n != 2 {
		t.Fatalf("AddRef: count %d, want 2", n)
	}
	if hr := obj.call(3, 0x12345, 0x6789a); hr != hrNoInterface || gotA != 0x12345 || gotB != 0x6789a {
		t.Fatalf("Invoke: HRESULT %#x, arguments %#x %#x", hr, gotA, gotB)
	}
	if n := obj.call(unknownRelease); n != 1 {
		t.Fatalf("Release: count %d, want 1", n)
	}
	if n := obj.call(unknownRelease); n != 0 || comHandlerPool.get(slot) != nil {
		t.Fatalf("final Release: count %d, slot %d is still set: %t", n, slot, comHandlerPool.get(slot) != nil)
	}
	replacement, err := newCOMHandler(other, func(a, b uintptr) uint32 { return uint32(a + b) })
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.release()
	reused := (*comHandler)(addrPointer(uintptr(replacement)))
	if reused.slot != slot || reused.vtable != vtable {
		t.Fatalf("replacement used slot %d and vtable %#x, want %d and %#x", reused.slot, reused.vtable, slot, vtable)
	}
	if hr := replacement.call(3, 3, 5); hr != 8 {
		t.Fatalf("replacement Invoke: %#x, want 8", hr)
	}
}

type testDMTarget struct {
	statuses     []uint32
	interactions []uint32
	updates      int
}

func (f *testDMTarget) dmStatusChanged(_ comObject, current, previous uint32) {
	f.statuses = append(f.statuses, current, previous)
}

func (f *testDMTarget) dmContentUpdated(_, _ comObject) {
	f.updates++
}

func (f *testDMTarget) dmInteraction(interaction uint32) {
	f.interactions = append(f.interactions, interaction)
}

func TestDMCOMHandler(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	target := &testDMTarget{}
	obj, err := newDMHandler(target)
	if err != nil {
		t.Fatal(err)
	}
	native := (*dmCOMHandler)(addrPointer(uintptr(obj)))
	slot := native.slot
	wantSub := comObject(uintptr(obj) + dmInteractionOffset)

	var out comObject
	for _, id := range []windows.GUID{iidIUnknown, iidDirectManipulationViewportEventHandler} {
		if hr := obj.call(unknownQueryInterface, uintptr(unsafe.Pointer(&id)), uintptr(unsafe.Pointer(&out))); hr != 0 || out != obj {
			t.Fatalf("QueryInterface(viewport %v): HRESULT %#x, out %#x, want %#x", id, hr, out, obj)
		}
		if n := out.call(unknownRelease); n != 1 {
			t.Fatalf("release viewport ref: count %d, want 1", n)
		}
	}

	if hr := obj.call(unknownQueryInterface, uintptr(unsafe.Pointer(&iidDirectManipulationInteractionEventHandler)), uintptr(unsafe.Pointer(&out))); hr != 0 || out != wantSub {
		t.Fatalf("QueryInterface(interaction): HRESULT %#x, out %#x, want %#x", hr, out, wantSub)
	}
	if subIUnknown := out.query(&iidIUnknown); subIUnknown != obj {
		t.Fatalf("sub-interface QueryInterface(IUnknown) = %#x, want primary %#x", subIUnknown, obj)
	} else {
		subIUnknown.call(unknownRelease)
	}

	// Dispatch callbacks through both vtables.
	obj.call(3, 0, uintptr(dmStatusRunning), uintptr(dmStatusEnabled))
	obj.call(4, 0)
	obj.call(5, 0, 0x1234)
	out.call(3, 0, uintptr(dmInteractionBegin))

	if len(target.statuses) != 2 || target.statuses[0] != dmStatusRunning || target.statuses[1] != dmStatusEnabled {
		t.Fatalf("statuses = %v", target.statuses)
	}
	if target.updates != 1 {
		t.Fatalf("updates = %d, want 1", target.updates)
	}
	if len(target.interactions) != 1 || target.interactions[0] != dmInteractionBegin {
		t.Fatalf("interactions = %v", target.interactions)
	}

	other := windows.GUID{Data1: 0x1f99}
	bad := obj
	if hr := out.call(unknownQueryInterface, uintptr(unsafe.Pointer(&other)), uintptr(unsafe.Pointer(&bad))); hr != hrNoInterface || bad != 0 {
		t.Fatalf("QueryInterface(other): HRESULT %#x, out %#x", hr, bad)
	}

	dmDisconnectHandler(obj)
	out.call(3, 0, uintptr(dmInteractionEnd))
	if len(target.interactions) != 1 {
		t.Fatalf("disconnected interaction still fired: %v", target.interactions)
	}

	if n := out.call(unknownRelease); n != 1 {
		t.Fatalf("release sub-interface: count %d, want 1", n)
	}
	if n := obj.call(unknownRelease); n != 0 || dmHandlerPool.get(slot) != nil {
		t.Fatalf("final release: count %d, slot set: %t", n, dmHandlerPool.get(slot) != nil)
	}

	// Zero-count Release on any COM callback wrapper must never underflow.
	var zeroDM dmCOMHandler
	if got := dmRelease(&zeroDM); got != 0 || zeroDM.refs.load() != 0 {
		t.Fatalf("zero-count dmRelease = %d refs=%d, want 0/0", got, zeroDM.refs.load())
	}
}
