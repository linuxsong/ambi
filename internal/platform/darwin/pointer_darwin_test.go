//go:build darwin && !ios && arm64

package darwin

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestDarwinOtherButtonMapping(t *testing.T) {
	cases := []struct {
		num  int64
		want platform.PointerButton
		ok   bool
	}{
		{0, platform.PointerButtonNone, false},
		{1, platform.PointerButtonNone, false},
		{2, platform.PointerButtonMiddle, true},
		{3, platform.PointerButtonBack, true},
		{4, platform.PointerButtonForward, true},
		{5, platform.PointerButtonNone, false},
		{-1, platform.PointerButtonNone, false},
	}
	for _, tc := range cases {
		got, ok := darwinOtherButton(tc.num)
		if ok != tc.ok || got != tc.want {
			t.Errorf("darwinOtherButton(%d) = (%v, %v), want (%v, %v)", tc.num, got, ok, tc.want, tc.ok)
		}
	}
}
