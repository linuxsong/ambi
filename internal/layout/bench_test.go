package layout

import "testing"

// BenchmarkRebuildAndCompute measures a per-frame rebuild and layout of a
// log-viewer-like tree: a column of 500 rows, each with a fixed-width
// timestamp, a wrapping message and an absolutely positioned badge.
func BenchmarkRebuildAndCompute(b *testing.B) {
	tree := NewTree()
	short, long := wrapMeasure(3, nil), wrapMeasure(25, nil)
	rows := make([]NodeID, 500)

	stamp := DefaultStyle()
	stamp.Size.Width = Length(80)
	stamp.FlexShrink = 0
	msg := DefaultStyle()
	msg.FlexGrow = 1
	msg.FlexBasis = Length(0)
	badge := DefaultStyle()
	badge.Position = PositionAbsolute
	badge.Inset = Rect[Dimension]{Right: Length(4), Top: Length(4), Left: Auto(), Bottom: Auto()}
	badge.Size = lengthSize(8, 8)
	row := DefaultStyle()
	row.Gap.Width = Length(8)
	row.Padding = edges(Length(4))
	root := DefaultStyle()
	root.FlexDirection = FlexDirectionColumn
	root.Size.Width = Percent(100)
	root.Overflow.Y = OverflowScroll
	root.ScrollbarWidth = 12

	b.ReportAllocs()
	for b.Loop() {
		tree.Reset()
		for i := range rows {
			rows[i] = tree.NewNode(row,
				tree.NewLeaf(stamp, short),
				tree.NewLeaf(msg, long),
				tree.NewLeaf(badge, nil))
		}
		id := tree.NewNode(root, rows...)
		if err := tree.Compute(id, definiteAvailable(800, 600), Options{RoundingScale: 2}); err != nil {
			b.Fatal(err)
		}
	}
}
