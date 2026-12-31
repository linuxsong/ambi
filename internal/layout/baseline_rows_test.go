package layout

import (
	"runtime"
	"testing"
)

// BenchmarkBaselineRows compares first-baseline and start alignment on the
// same 500-row flex form with two text sizes (ADR-058 §6).
func BenchmarkBaselineRows(b *testing.B) {
	for _, tc := range []struct {
		name  string
		align AlignItems
		wantY float32
	}{
		{"Start", AlignItemsStart, 0},
		{"Baseline", AlignItemsBaseline, 4}, // First baselines at 12 and 16.
	} {
		b.Run(tc.name, func(b *testing.B) {
			tree := NewTree()
			column := DefaultStyle()
			column.FlexDirection = FlexDirectionColumn
			column.Size.Width = Percent(100)
			row := DefaultStyle()
			row.AlignItems = tc.align
			row.Gap.Width = Length(8)
			value := DefaultStyle()
			value.FlexGrow = 1
			small := &coldText{natural: 80, lineHeight: 15}
			large := &coldText{natural: 160, lineHeight: 20}
			rows := make([]NodeID, 500)
			for i := range rows {
				rows[i] = tree.NewNode(row, tree.NewLeaf(DefaultStyle(), small), tree.NewLeaf(value, large))
			}
			root := tree.NewNode(column, rows...)

			compute := func(step int) {
				width := 800 + float32(step&1)*10
				if err := tree.Compute(root, definiteAvailable(width, 600), Options{RoundingScale: 1}); err != nil {
					b.Fatal(err)
				}
			}
			// Warm both widths and check that the text baselines affect placement.
			compute(0)
			compute(1)
			for _, id := range rows {
				if got := tree.Layout(tree.childIDs(id)[0]).Location.Y; got != tc.wantY {
					b.Fatalf("row %d: small text y = %v, want %v", id, got, tc.wantY)
				}
			}

			b.ReportAllocs()
			runtime.GC()
			step := 0
			for b.Loop() {
				compute(step)
				step++
			}
		})
	}
}
