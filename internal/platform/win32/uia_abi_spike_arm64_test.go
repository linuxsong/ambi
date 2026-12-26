//go:build windows && arm64

package win32

import (
	"encoding/binary"
	"math"
	"runtime"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform/win32/internal/uiaabitest"
)

func checkUIAStage0ArchLayout(t *testing.T) {
	t.Helper()
	if unsafe.Sizeof(uiaARM64Frame{}) != 64 {
		t.Fatalf("uiaARM64Frame size = %d, want 64", unsafe.Sizeof(uiaARM64Frame{}))
	}
}

func makeARM64Sentinels() uiaabitest.SentinelState {
	var s uiaabitest.SentinelState
	for i := range s.GPR {
		s.GPR[i] = 0x1900_0000_0000_0001 + uint64(i)*0x0101_0101_0101_0101
	}
	for i := range s.FPR {
		s.FPR[i] = 0xD800_0000_0000_0001 + uint64(i)*0x0011_2233_4455_6677
	}
	return s
}

func assertARM64SentinelsUnchanged(t *testing.T, label string, before, after uiaabitest.SentinelState) {
	t.Helper()
	mismatch := false
	for i := range before.GPR {
		if after.GPR[i] != before.GPR[i] {
			t.Errorf("%s clobbered R%d: got %#x want %#x", label, 19+i, after.GPR[i], before.GPR[i])
			mismatch = true
		}
	}
	for i := range before.FPR {
		if after.FPR[i] != before.FPR[i] {
			t.Errorf("%s clobbered D%d: got %#x want %#x", label, 8+i, after.FPR[i], before.FPR[i])
			mismatch = true
		}
	}
	if mismatch {
		t.FailNow()
	}
}

func runUIAStage0ArchStubChecks(t *testing.T, base, rBase uintptr, node *uiaSpikeNode, rng *uiaSpikeRange) {
	t.Helper()
	before := makeARM64Sentinels()
	var after uiaabitest.SentinelState
	hit := new(uintptr)
	trOut := new(uintptr)
	attrOut := new(uintptr)
	v := new(uiaVariant)
	v.vt = uiaVariantTypeR8
	binary.LittleEndian.PutUint64(v.data[:8], math.Float64bits(64.5))

	var pinner runtime.Pinner
	pinner.Pin(hit)
	pinner.Pin(trOut)
	pinner.Pin(attrOut)
	pinner.Pin(v)
	defer pinner.Unpin()

	// 1. ElementProviderFromPoint(X0=this, D0=x, D1=y, X1=out)
	fragRoot := base + uintptr(uiaSlotFragmentRoot)*unsafe.Sizeof(uintptr(0))
	hr := uiaabitest.CallWithSentinels(uiaVtblMethod(fragRoot, uiaProviderElemFromPt),
		fragRoot, uintptr(unsafe.Pointer(hit)), 0, 0, 0, 123.5, -456.25, &before, &after)
	if *hit != 0 {
		uiaNodeReleaseBase(uiaNodeBase(*hit, uiaSlotFragment))
	}
	assertARM64SentinelsUnchanged(t, "ElementProviderFromPoint", before, after)
	if hr != 0 || *hit == 0 || node.lastElemPtX != 123.5 || node.lastElemPtY != -456.25 {
		t.Fatalf("ARM64 ElementProviderFromPoint: hr=%#x hit=%#x pt=(%v,%v)", hr, *hit, node.lastElemPtX, node.lastElemPtY)
	}

	// 2. IRangeValueProvider::SetValue(X0=this, D0=val)
	rangeVal := base + uintptr(uiaSlotRangeValue)*unsafe.Sizeof(uintptr(0))
	const wantVal = 3.141592653589793
	after = uiaabitest.SentinelState{}
	hr = uiaabitest.CallWithSentinels(uiaVtblMethod(rangeVal, uiaProviderRangeSet),
		rangeVal, 0, 0, 0, 0, wantVal, 0, &before, &after)
	assertARM64SentinelsUnchanged(t, "RangeValue.SetValue", before, after)
	if hr != 0 || node.lastRangeVal != wantVal {
		t.Fatalf("ARM64 RangeValue.SetValue: hr=%#x got=%.17g", hr, node.lastRangeVal)
	}

	// 3. ITextProvider::RangeFromPoint(X0=this, D0=pt.x, D1=pt.y, X1=out)
	textObj := base + uintptr(uiaSlotTextProvider2)*unsafe.Sizeof(uintptr(0))
	after = uiaabitest.SentinelState{}
	hr = uiaabitest.CallWithSentinels(uiaVtblMethod(textObj, uiaProviderTRFromPt),
		textObj, uintptr(unsafe.Pointer(trOut)), 0, 0, 0, 27.25, 91.75, &before, &after)
	if *trOut != 0 {
		uiaRangeReleaseBase(*trOut)
	}
	assertARM64SentinelsUnchanged(t, "TextProvider.RangeFromPoint", before, after)
	if hr != 0 || *trOut == 0 || node.lastTRPtX != 27.25 || node.lastTRPtY != 91.75 {
		t.Fatalf("ARM64 RangeFromPoint: hr=%#x out=%#x pt=(%v,%v)", hr, *trOut, node.lastTRPtX, node.lastTRPtY)
	}

	// 4. ITextRangeProvider::FindAttribute(X0=this, W1=attrID, X2=&VARIANT, W3=backward, X4=out)
	after = uiaabitest.SentinelState{}
	hr = uiaabitest.CallWithSentinels(uiaVtblMethod(rBase, uiaProviderTRFindAttr),
		rBase, uintptr(uint32(uiaAttrForeground)), uintptr(unsafe.Pointer(v)), 1, uintptr(unsafe.Pointer(attrOut)),
		0, 0, &before, &after)
	if *attrOut != 0 {
		uiaRangeReleaseBase(*attrOut)
	}
	assertARM64SentinelsUnchanged(t, "TextRange.FindAttribute", before, after)
	if hr != 0 || *attrOut == 0 || rng.lastAttrID != uiaAttrForeground || !rng.lastBackward || rng.lastAttrVar.vt != uiaVariantTypeR8 {
		t.Fatalf("ARM64 FindAttribute: hr=%#x out=%#x attr=%d bw=%v vt=%d",
			hr, *attrOut, rng.lastAttrID, rng.lastBackward, rng.lastAttrVar.vt)
	}
}
