//go:build !ambi_dev && !race

package core

import "testing"

func TestColorResolveZeroAllocs(t *testing.T) {
	th := DarkTheme()
	cyclic := DarkTheme()
	cyclic.Surface = ColorBackground
	cyclic.Background = ColorSurface

	lit := RGB(0x336699)
	allocs := testing.AllocsPerRun(100, func() {
		_ = lit.Resolve(th)
		_ = ColorAccent.Resolve(th)
		_ = ColorDanger.WithAlpha(0.5).Resolve(th)
		_ = ColorBorder.ScaleAlpha(0.7).Resolve(nil)
		_ = ColorSurface.Resolve(cyclic)
		_ = ColorSelectionInactive.Resolve(th)
	})
	if allocs != 0 {
		t.Fatalf("Color.Resolve allocated %v allocs/op, want 0", allocs)
	}
}

func TestEmptyStyleBuildZeroAllocs(t *testing.T) {
	s := NewStyle().Padding(8).Build()
	allocs := testing.AllocsPerRun(100, func() {
		_ = NewStyle().Build()
		_ = NewStyle().Apply(Style{}).Build()
		_ = StyleWhen(false, s)
	})
	if allocs != 0 {
		t.Fatalf("empty Style build allocated %v allocs/op, want 0", allocs)
	}
}

func TestStyleChainTwoSlotsZeroAllocs(t *testing.T) {
	s1 := NewStyle().Padding(4).Background(ColorSurface).Build()
	s2 := NewStyle().Gap(8).TextColor(ColorText).Build()

	allocs := testing.AllocsPerRun(100, func() {
		var c1, c2 styleChain
		c1.appendStyle(Style{})
		c1.appendStyle(s1)
		c1.appendStyle(s2)
		c2.appendSpec(s1.spec)
		c2.appendSpec(s2.spec)
		var dst resolvedStyle
		c1.foldCore(&dst)
		_ = c1.equal(c2)
	})
	if allocs != 0 {
		t.Fatalf("2-slot styleChain allocated %v allocs/op, want 0", allocs)
	}
}

func TestPreparePartStyleEmptyZeroAllocs(t *testing.T) {
	allocs := testing.AllocsPerRun(100, func() {
		_ = PreparePartStyle(PartStyle{}, PartStyle{}, PartSelected|PartNoSelectedBaseHover)
	})
	if allocs != 0 {
		t.Fatalf("empty PreparePartStyle allocated %v allocs/op, want 0", allocs)
	}
}
