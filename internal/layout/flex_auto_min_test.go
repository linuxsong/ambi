package layout

import (
	"math"
	"testing"
)

func TestFlexAutoMinOnDemand(t *testing.T) {
	t.Run("upper bound at or below padding plus border shortcuts", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			size float32
			pad  float32
		}{
			{"zero size and zero pb", 0, 0},
			{"size below padding border", 6, 5},
			{"size equal padding border", 10, 5},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tree := NewTree()
				var calls int
				leafStyle := DefaultStyle()
				leafStyle.Size.Width = Length(tc.size)
				leafStyle.Padding = edges(Length(tc.pad))
				leaf := tree.NewLeaf(leafStyle, MeasureFunc(func(known Size[float32], avail Size[AvailableSpace]) Size[float32] {
					if availableMinContent(avail.Width) {
						calls++
					}
					return Size[float32]{Width: 40, Height: 20}
				}))
				rootStyle := DefaultStyle()
				rootStyle.Size = lengthSize(20, 40)
				root := tree.NewNode(rootStyle, leaf)
				mustCompute(t, tree, root, definiteAvailable(20, 40), Options{})
				if !layoutCheckEnabled && calls != 0 {
					t.Fatalf("min-content probed %d times, want 0", calls)
				}
				l := tree.Layout(leaf)
				if want := tc.pad * 2; l.Size.Width < want {
					t.Fatalf("width = %v, want >= %v", l.Size.Width, want)
				}
			})
		}
	})

	t.Run("hypothetical main skips probe when transferred min exceeds upper bound", func(t *testing.T) {
		tree := NewTree()
		var minProbes int
		leafStyle := DefaultStyle()
		leafStyle.Size.Width = Length(30)
		leafStyle.MinSize.Height = Length(25)
		leafStyle.AspectRatio = 2 // transferred min width = 50 >= upper bound 30
		leaf := tree.NewLeaf(leafStyle, MeasureFunc(func(_ Size[float32], avail Size[AvailableSpace]) Size[float32] {
			if avail.Width.Kind == AvailableMinContent {
				minProbes++
			}
			return Size[float32]{Width: 100, Height: 20}
		}))
		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(200, 100)
		root := tree.NewNode(rootStyle, leaf)
		mustCompute(t, tree, root, definiteAvailable(200, 100), Options{})
		if !layoutCheckEnabled && minProbes != 0 {
			t.Fatalf("min-content probed %d times, want 0", minProbes)
		}
		if got := tree.Layout(leaf).Size.Width; got != 50 {
			t.Fatalf("width = %v, want 50", got)
		}
	})

	t.Run("hypothetical main resolves on demand when flex basis is smaller than upper bound", func(t *testing.T) {
		// Definite flexBasis < upper bound (MaxSize) triggers use point 1 resolution.
		tree := NewTree()
		var minProbes int
		leafStyle := DefaultStyle()
		leafStyle.FlexBasis = Length(20)
		leafStyle.MaxSize.Width = Length(80)
		leafStyle.FlexShrink = 0
		leaf := tree.NewLeaf(leafStyle, MeasureFunc(func(_ Size[float32], avail Size[AvailableSpace]) Size[float32] {
			if avail.Width.Kind == AvailableMinContent {
				minProbes++
			}
			return Size[float32]{Width: 45, Height: 12}
		}))
		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(200, 100)
		root := tree.NewNode(rootStyle, leaf)
		mustCompute(t, tree, root, definiteAvailable(200, 100), Options{})
		if !layoutCheckEnabled && minProbes != 1 {
			t.Fatalf("min-content probed %d times, want 1", minProbes)
		}
		if got := tree.Layout(leaf).Size.Width; got != 45 {
			t.Fatalf("width = %v, want 45", got)
		}
	})

	t.Run("signed zero flexBasis against zero upper bound preserves exact max", func(t *testing.T) {
		tree := NewTree()
		leafStyle := DefaultStyle()
		leafStyle.MaxSize.Width = Length(0)
		leafStyle.FlexBasis = Length(float32(math.Copysign(0, -1)))
		leaf := tree.NewLeaf(leafStyle, fixedMeasure(20, 10))
		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(100, 100)
		root := tree.NewNode(rootStyle, leaf)
		mustCompute(t, tree, root, definiteAvailable(100, 100), Options{})
		if got := tree.Layout(leaf).Size.Width; math.Float32bits(got) != 0 {
			t.Fatalf("width bits = 0x%08x, want +0.0 (0x00000000)", math.Float32bits(got))
		}
	})

	t.Run("auto size without maxSize probes immediately", func(t *testing.T) {
		tree := NewTree()
		var minProbes int
		leaf := tree.NewLeaf(DefaultStyle(), MeasureFunc(func(_ Size[float32], avail Size[AvailableSpace]) Size[float32] {
			if avail.Width.Kind == AvailableMinContent {
				minProbes++
			}
			return Size[float32]{Width: 32, Height: 16}
		}))
		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(100, 100)
		root := tree.NewNode(rootStyle, leaf)
		mustCompute(t, tree, root, definiteAvailable(100, 100), Options{})
		if minProbes == 0 {
			t.Fatal("expected immediate min-content probe when upper bound is infinite")
		}
	})

	t.Run("container intrinsic main size branches skip or resolve exactly once", func(t *testing.T) {
		for _, tc := range []struct {
			name          string
			itemStyle     func() Style
			wantProbes    int
			wantContainer float32
		}{
			{
				name: "case A shrink zero sets knownMin above upper bound",
				itemStyle: func() Style {
					s := DefaultStyle()
					s.Size.Width = Length(60)
					s.FlexShrink = 0
					return s
				},
				wantProbes:    0,
				wantContainer: 60,
			},
			{
				name: "case B fixed cell non-growing skips min-content",
				itemStyle: func() Style {
					s := DefaultStyle()
					s.Size.Width = Length(80)
					return s
				},
				wantProbes:    0,
				wantContainer: 80,
			},
			{
				name: "case C growing fixed item skips min-content",
				itemStyle: func() Style {
					s := DefaultStyle()
					s.Size.Width = Length(50)
					s.FlexGrow = 1
					return s
				},
				wantProbes:    0,
				wantContainer: 50,
			},
			{
				name: "max-content with definite width and tighter definite max resolves once when needed",
				itemStyle: func() Style {
					s := DefaultStyle()
					s.FlexBasis = Length(30)
					s.MaxSize.Width = Length(70)
					s.FlexGrow = 1
					return s
				},
				wantProbes:    1,
				wantContainer: 45,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tree := NewTree()
				var probes int
				item := tree.NewLeaf(tc.itemStyle(), MeasureFunc(func(_ Size[float32], avail Size[AvailableSpace]) Size[float32] {
					if avail.Width.Kind == AvailableMinContent {
						probes++
					}
					return Size[float32]{Width: 45, Height: 20}
				}))
				// Parent sizes under MaxContent, triggering determineContainerMainSize.
				container := tree.NewNode(DefaultStyle(), item)
				mustCompute(t, tree, container, Size[AvailableSpace]{Width: MaxContent(), Height: Definite(100)}, Options{})
				if !layoutCheckEnabled && probes != tc.wantProbes {
					t.Fatalf("min-content probes = %d, want %d", probes, tc.wantProbes)
				}
				if got := tree.Layout(container).Size.Width; got != tc.wantContainer {
					t.Fatalf("container width = %v, want %v", got, tc.wantContainer)
				}
			})
		}

		// Case where container sizing hits Branch 1 directly (stylePreferred >= maxMainSize >= minMainSize).
		tree := NewTree()
		var probes int
		s := DefaultStyle()
		s.Size.Width = Length(80)
		s.MaxSize.Width = Length(60)
		s.FlexGrow = 0
		item := tree.NewLeaf(s, MeasureFunc(func(_ Size[float32], avail Size[AvailableSpace]) Size[float32] {
			if avail.Width.Kind == AvailableMinContent {
				probes++
			}
			return Size[float32]{Width: 25, Height: 20}
		}))
		container := tree.NewNode(DefaultStyle(), item)
		mustCompute(t, tree, container, Size[AvailableSpace]{Width: MaxContent(), Height: Definite(100)}, Options{})
		if !layoutCheckEnabled && probes != 0 {
			t.Fatalf("branch1 min-content probes = %d, want 0", probes)
		}
		if got := tree.Layout(container).Size.Width; got != 60 {
			t.Fatalf("branch1 container width = %v, want 60", got)
		}
	})

	t.Run("container intrinsic sizing resolves auto min when max equals upper bound without preferred size", func(t *testing.T) {
		tree := NewTree()
		var probes int
		s := DefaultStyle()
		s.FlexBasis = Length(60)
		s.MaxSize.Width = Length(60)
		s.FlexGrow = 0
		s.FlexShrink = 1
		item := tree.NewLeaf(s, MeasureFunc(func(_ Size[float32], avail Size[AvailableSpace]) Size[float32] {
			if avail.Width.Kind == AvailableMinContent {
				probes++
			}
			return Size[float32]{Width: 42, Height: 20}
		}))
		container := tree.NewNode(DefaultStyle(), item)
		mustCompute(t, tree, container, Size[AvailableSpace]{Width: MaxContent(), Height: Definite(100)}, Options{})
		if !layoutCheckEnabled && probes != 1 {
			t.Fatalf("min-content probes = %d, want 1", probes)
		}
		if got := tree.Layout(container).Size.Width; got != 42 {
			t.Fatalf("container width = %v, want 42", got)
		}
	})

	t.Run("resolveFlexibleLengths skips when non-shrinking and resolves once across freeze iterations", func(t *testing.T) {
		// Growing: target >= flexBasis >= upper bound -> skip.
		tree := NewTree()
		var growProbes int
		s := DefaultStyle()
		s.Size.Width = Length(50)
		s.FlexGrow = 1
		item := tree.NewLeaf(s, MeasureFunc(func(_ Size[float32], avail Size[AvailableSpace]) Size[float32] {
			if avail.Width.Kind == AvailableMinContent {
				growProbes++
			}
			return Size[float32]{Width: 40, Height: 10}
		}))
		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(200, 40)
		root := tree.NewNode(rootStyle, item)
		mustCompute(t, tree, root, definiteAvailable(200, 40), Options{})
		if !layoutCheckEnabled && growProbes != 0 {
			t.Fatalf("growing item min-content probes = %d, want 0", growProbes)
		}

		// Shrinking multi-iteration freeze loop: target < upper bound resolves once.
		tree2 := NewTree()
		var probeA, probeB int
		sa := DefaultStyle()
		sa.Size.Width = Length(120)
		sa.FlexShrink = 1
		a := tree2.NewLeaf(sa, MeasureFunc(func(_ Size[float32], avail Size[AvailableSpace]) Size[float32] {
			if avail.Width.Kind == AvailableMinContent {
				probeA++
			}
			return Size[float32]{Width: 80, Height: 10}
		}))
		sb := DefaultStyle()
		sb.Size.Width = Length(120)
		sb.FlexShrink = 1
		b := tree2.NewLeaf(sb, MeasureFunc(func(_ Size[float32], avail Size[AvailableSpace]) Size[float32] {
			if avail.Width.Kind == AvailableMinContent {
				probeB++
			}
			return Size[float32]{Width: 30, Height: 10}
		}))
		rootStyle2 := DefaultStyle()
		rootStyle2.Size = lengthSize(150, 40)
		root2 := tree2.NewNode(rootStyle2, a, b)
		mustCompute(t, tree2, root2, definiteAvailable(150, 40), Options{})
		if !layoutCheckEnabled && (probeA != 1 || probeB != 1) {
			t.Fatalf("shrinking freeze probes = (%d, %d), want (1, 1)", probeA, probeB)
		}
		if gotA, gotB := tree2.Layout(a).Size.Width, tree2.Layout(b).Size.Width; gotA != 80 || gotB != 70 {
			t.Fatalf("shrinking sizes = (%v, %v), want (80, 70)", gotA, gotB)
		}
	})

	t.Run("persistent incremental revalidate transitions between skipped and shrunk", func(t *testing.T) {
		tree := NewTree()
		var leafMinW float32 = 90
		var leafProbes int
		leafStyle := DefaultStyle()
		leafStyle.Size.Width = Length(100)
		leaf := tree.NewLeaf(leafStyle, MeasureFunc(func(known Size[float32], avail Size[AvailableSpace]) Size[float32] {
			if avail.Width.Kind == AvailableMinContent {
				leafProbes++
				return Size[float32]{Width: leafMinW, Height: 20}
			}
			w := float32(100)
			if known.Width == known.Width {
				w = known.Width
			}
			return Size[float32]{Width: w, Height: 20}
		}))
		siblingStyle := DefaultStyle()
		siblingStyle.Size.Width = Length(50)
		sibling := tree.NewLeaf(siblingStyle, fixedMeasure(50, 20))
		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(200, 50)
		root := tree.NewNode(rootStyle, leaf, sibling)
		avail := definiteAvailable(200, 50)

		// Frame 1: fits without shrinking -> 0 min-content probes.
		mustCompute(t, tree, root, avail, Options{RoundingScale: 2})
		if !layoutCheckEnabled && leafProbes != 0 {
			t.Fatalf("frame 1 probes = %d, want 0", leafProbes)
		}
		compareFreshLayout(t, tree, root, avail, Options{RoundingScale: 2})

		// Frame 2: leaf content min-content changes while not shrinking; MarkDirty + revalidate.
		leafMinW = 95
		tree.MarkDirty(leaf)
		mustCompute(t, tree, root, avail, Options{RoundingScale: 2})
		if !layoutCheckEnabled && leafProbes != 0 {
			t.Fatalf("frame 2 probes = %d, want 0", leafProbes)
		}
		compareFreshLayout(t, tree, root, avail, Options{RoundingScale: 2})

		// Frame 3: shrink sibling grows -> leaf must shrink and resolve on demand.
		siblingStyle.Size.Width = Length(130)
		tree.SetStyle(sibling, siblingStyle)
		mustCompute(t, tree, root, avail, Options{RoundingScale: 2})
		if !layoutCheckEnabled && leafProbes != 1 {
			t.Fatalf("frame 3 probes = %d, want 1", leafProbes)
		}
		compareFreshLayout(t, tree, root, avail, Options{RoundingScale: 2})

		// Frame 4: back to non-shrinking -> root recomputes and skips probing again.
		before := leafProbes
		siblingStyle.Size.Width = Length(40)
		tree.SetStyle(sibling, siblingStyle)
		mustCompute(t, tree, root, avail, Options{RoundingScale: 2})
		if !layoutCheckEnabled && leafProbes != before {
			t.Fatalf("frame 4 non-shrinking probed min-content (%d -> %d)", before, leafProbes)
		}
		compareFreshLayout(t, tree, root, avail, Options{RoundingScale: 2})

		// Frame 5: MarkDirty on leaf while non-shrinking still skips probing.
		before = leafProbes
		leafMinW = 88
		tree.MarkDirty(leaf)
		mustCompute(t, tree, root, avail, Options{RoundingScale: 2})
		if !layoutCheckEnabled && leafProbes != before {
			t.Fatalf("frame 5 non-shrinking MarkDirty probed min-content (%d -> %d)", before, leafProbes)
		}
		compareFreshLayout(t, tree, root, avail, Options{RoundingScale: 2})
	})
}

func availableMinContent(a AvailableSpace) bool {
	return a.Kind == AvailableMinContent
}
