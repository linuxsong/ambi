//go:build windows && amd64

package win32

import (
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform/win32/internal/uiaabitest"
)

func checkUIAStage0ArchLayout(*testing.T) {}

func runUIAStage0ArchStubChecks(t *testing.T, base, _ uintptr, node *uiaSpikeNode, _ *uiaSpikeRange) {
	t.Helper()

	// ElementProviderFromPoint: poison DX/R8, pass floats strictly in XMM1/XMM2.
	fragRoot := base + uintptr(uiaSlotFragmentRoot)*unsafe.Sizeof(uintptr(0))
	var hit uintptr
	hr := uiaabitest.CallElemFromPtPoisoned(uiaVtblMethod(fragRoot, uiaProviderElemFromPt), fragRoot, 123.5, -456.25, &hit)
	if hr != 0 || hit == 0 {
		t.Fatalf("poisoned ElementProviderFromPoint: hr=%#x hit=%#x", hr, hit)
	}
	uiaNodeReleaseBase(uiaNodeBase(hit, uiaSlotFragment))
	if node.lastElemPtX != 123.5 || node.lastElemPtY != -456.25 {
		t.Fatalf("poisoned ElementProviderFromPoint got (%v, %v), want (123.5, -456.25)",
			node.lastElemPtX, node.lastElemPtY)
	}

	// IRangeValueProvider::SetValue: poison DX/R8, pass val strictly in XMM1.
	rangeVal := base + uintptr(uiaSlotRangeValue)*unsafe.Sizeof(uintptr(0))
	const wantVal = 3.141592653589793
	if hr := uiaabitest.CallRangeSetValPoisoned(uiaVtblMethod(rangeVal, uiaProviderRangeSet), rangeVal, wantVal); hr != 0 {
		t.Fatalf("poisoned RangeValue.SetValue: hr=%#x", hr)
	}
	if node.lastRangeVal != wantVal {
		t.Fatalf("poisoned RangeValue.SetValue got %.17g, want %.17g", node.lastRangeVal, wantVal)
	}

	// ITextProvider::RangeFromPoint: null UiaPoint* must return E_INVALIDARG with cleared out.
	textObj := comObject(base + uintptr(uiaSlotTextProvider2)*unsafe.Sizeof(uintptr(0)))
	out := uintptr(0xDEADBEEF)
	if hr := textObj.call(uiaProviderTRFromPt, 0, uintptr(unsafe.Pointer(&out))); hr != uiaEInvalidArg || out != 0 {
		t.Fatalf("RangeFromPoint(nil pt): hr=%#x out=%#x, want E_INVALIDARG/0", hr, out)
	}
}
