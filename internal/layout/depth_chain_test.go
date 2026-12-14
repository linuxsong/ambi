package layout

import "testing"

type depthChainLeaf struct {
	inner Leaf
	calls int
}

func (l *depthChainLeaf) Measure(known Size[float32], available Size[AvailableSpace]) Size[float32] {
	l.calls++
	return l.inner.Measure(known, available)
}

func (l *depthChainLeaf) Baselines(content Size[float32]) LeafBaselines {
	return l.inner.Baselines(content)
}

// TestDepthChainMeasures pins the property that leaf Measure call counts stay
// bounded by a constant independent of container nesting depth (ADR-097 §1.3).
// Lower counts are an improvement: tighten the bounds.
func TestDepthChainMeasures(t *testing.T) {
	depths := []int{1, 2, 3, 4, 6, 8, 10}
	chains := []struct {
		name     string
		styleAt  func(depthIndex int) Style
		wantD1   int
		wantDeep int
	}{
		{
			name: "row",
			styleAt: func(int) Style {
				return DefaultStyle()
			},
			wantD1:   3,
			wantDeep: 3,
		},
		{
			name: "grow_row",
			styleAt: func(int) Style {
				s := DefaultStyle()
				s.FlexGrow = 1
				return s
			},
			wantD1:   3,
			wantDeep: 3,
		},
		{
			name: "column",
			styleAt: func(int) Style {
				s := DefaultStyle()
				s.FlexDirection = FlexDirectionColumn
				return s
			},
			wantD1:   9,
			wantDeep: 9,
		},
		{
			name: "alternating",
			styleAt: func(depthIndex int) Style {
				s := DefaultStyle()
				if depthIndex%2 == 1 {
					s.FlexDirection = FlexDirectionColumn
				}
				return s
			},
			wantD1:   3,
			wantDeep: 11,
		},
	}

	avail := definiteAvailable(1280, 800)
	runChain := func(leaf Leaf, d int, styleAt func(int) Style) int {
		tree := NewTree()
		probe := &depthChainLeaf{inner: leaf}
		cur := tree.NewLeaf(DefaultStyle(), probe)
		for layer := 0; layer < d; layer++ {
			cur = tree.NewNode(styleAt(layer), cur)
		}
		rootStyle := DefaultStyle()
		rootStyle.Size = lengthSize(1280, 800)
		root := tree.NewNode(rootStyle, cur)
		mustCompute(t, tree, root, avail, Options{})
		return probe.calls
	}

	for _, ch := range chains {
		t.Run(ch.name, func(t *testing.T) {
			counts := make([]int, len(depths))
			for i, d := range depths {
				leaf := &coldText{natural: 140, lineHeight: 24}
				counts[i] = runChain(leaf, d, ch.styleAt)
			}
			t.Logf("%s depths %v -> measure calls %v", ch.name, depths, counts)
			if layoutCheckEnabled {
				return
			}
			if counts[0] > ch.wantD1 {
				t.Errorf("%s d=1 calls = %d, want <= %d", ch.name, counts[0], ch.wantD1)
			}
			for i, d := range depths[1:] {
				got := counts[i+1]
				if got > ch.wantDeep {
					t.Errorf("%s d=%d calls = %d, want <= %d", ch.name, d, got, ch.wantDeep)
				}
				if got > counts[1] {
					t.Errorf("%s d=%d calls = %d grew beyond d=%d (%d)", ch.name, d, got, depths[1], counts[1])
				}
			}
		})
	}
}
