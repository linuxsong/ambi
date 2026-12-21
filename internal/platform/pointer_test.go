package platform

import "testing"

func TestPointerContractValuesAndHelpers(t *testing.T) {
	// PointerPhase numeric values must preserve 1..5 order.
	if PointerMove != 1 || PointerDown != 2 || PointerUp != 3 || PointerLeave != 4 || PointerCancel != 5 {
		t.Fatalf("unexpected PointerPhase values: move=%d down=%d up=%d leave=%d cancel=%d",
			PointerMove, PointerDown, PointerUp, PointerLeave, PointerCancel)
	}
	if PointerMouse != 0 || PointerTouch != 1 || PointerPen != 2 {
		t.Fatalf("unexpected PointerType values: mouse=%d touch=%d pen=%d",
			PointerMouse, PointerTouch, PointerPen)
	}
	if PointerButtonNone != 0 || PointerButtonCount != 5 {
		t.Fatalf("unexpected PointerButton base/count: none=%d count=%d", PointerButtonNone, PointerButtonCount)
	}

	buttons := []struct {
		btn  PointerButton
		mask PointerButtons
		idx  int
	}{
		{PointerButtonPrimary, PointerButtonsPrimary, 0},
		{PointerButtonSecondary, PointerButtonsSecondary, 1},
		{PointerButtonMiddle, PointerButtonsMiddle, 2},
		{PointerButtonBack, PointerButtonsBack, 3},
		{PointerButtonForward, PointerButtonsForward, 4},
	}
	var all PointerButtons
	for _, tc := range buttons {
		mask, ok := tc.btn.Mask()
		if !ok || mask != tc.mask {
			t.Fatalf("button %d Mask() = (%#x, %v), want (%#x, true)", tc.btn, mask, ok, tc.mask)
		}
		idx, ok := tc.btn.Index()
		if !ok || idx != tc.idx {
			t.Fatalf("button %d Index() = (%d, %v), want (%d, true)", tc.btn, idx, ok, tc.idx)
		}
		if !mask.Has(tc.btn) {
			t.Fatalf("mask %#x missing Has(%d)", mask, tc.btn)
		}
		all |= mask
	}
	for _, tc := range buttons {
		if !all.Has(tc.btn) {
			t.Fatalf("combined mask %#x missing Has(%d)", all, tc.btn)
		}
	}

	for _, invalid := range []PointerButton{PointerButtonNone, PointerButtonForward + 1, 255} {
		if m, ok := invalid.Mask(); ok || m != 0 {
			t.Fatalf("invalid button %d Mask() = (%#x, %v), want (0, false)", invalid, m, ok)
		}
		if idx, ok := invalid.Index(); ok || idx != -1 {
			t.Fatalf("invalid button %d Index() = (%d, %v), want (-1, false)", invalid, idx, ok)
		}
		if all.Has(invalid) {
			t.Fatalf("combined mask %#x reported Has(%d)", all, invalid)
		}
	}
}
