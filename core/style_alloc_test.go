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

func TestHoverFuncAllocsBudget(t *testing.T) {
	if allocs := testing.AllocsPerRun(100, func() {
		_ = NewStyle().HoverFunc(nil).Build()
	}); allocs != 0 {
		t.Fatalf("HoverFunc(nil) allocated %v allocs/op, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(100, func() {
		_ = NewStyle().HoverFunc(func(*StyleBuilder) {}).Build()
	}); allocs > 1 {
		t.Fatalf("empty HoverFunc allocated %v allocs/op, want <= 1", allocs)
	}
	if allocs := testing.AllocsPerRun(100, func() {
		_ = NewStyle().HoverFunc(func(s *StyleBuilder) {
			s.Background(RGB(0x112233))
		}).Build()
	}); allocs > 4 {
		t.Fatalf("non-empty HoverFunc allocated %v allocs/op, want <= 4", allocs)
	}
}

func TestPaintCompatibleSemanticShadowZeroAllocs(t *testing.T) {
	dark := DarkTheme()
	a := NewStyle().Shadow(BoxShadow{Offset: Point{Y: 2}, Blur: 6, Color: ColorBorder.ScaleAlpha(0.8)}).Build().spec.core
	b := NewStyle().Shadow(BoxShadow{Offset: Point{Y: 2}, Blur: 6, Color: dark.Border.ScaleAlpha(0.8).Resolve(dark).Color()}).Build().spec.core
	allocs := testing.AllocsPerRun(100, func() {
		if !paintCompatible(&a, &b, dark) {
			t.Fatal("semantic shadow and matching literal shadow must be paintCompatible")
		}
	})
	if allocs != 0 {
		t.Fatalf("paintCompatible semantic shadow allocated %v allocs/op, want 0", allocs)
	}
}

func TestResolveElevationZeroAllocs(t *testing.T) {
	light := LightTheme()
	dark := DarkTheme()
	hc := LightTheme()
	hc.HighContrast = true

	plain := NewStyle().Elevation(ElevationModal).Build().spec.core
	withExplicit := NewStyle().Elevation(ElevationFloating).Background(ColorSurface).Build().spec.core
	withDefBg := NewStyle().DefaultBackground(ColorSurface).Elevation(ElevationRaised).Build().spec.core
	withSemShadow := NewStyle().Elevation(ElevationFloating).Shadow(BoxShadow{
		Offset: Point{Y: 2}, Blur: 6, Color: ColorBorder.ScaleAlpha(0.5),
	}).Build().spec.core
	flat := NewStyle().DefaultBackground(ColorSurface).Build().spec.core

	allocs := testing.AllocsPerRun(100, func() {
		_ = resolveElevation(&plain, light)
		_ = resolveElevation(&plain, dark)
		_ = resolveElevation(&plain, hc)
		_ = resolveElevation(&withExplicit, dark)
		_ = resolveElevation(&withDefBg, dark)
		_ = resolveElevation(&withSemShadow, dark)
		_ = resolveElevation(&flat, light)
	})
	if allocs != 0 {
		t.Fatalf("resolveElevation allocated %v allocs/op, want 0", allocs)
	}
}
