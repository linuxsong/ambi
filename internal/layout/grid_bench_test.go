package layout

import "testing"

func buildFormGrid(rows int) (*Tree, NodeID) {
	tree := NewTree()
	rootStyle := DefaultStyle()
	rootStyle.Display = DisplayGrid
	rootStyle.GridTemplateColumns = NewGridTemplateTracks(
		GridTemplateSingle(TrackMaxContent()),
		GridTemplateSingle(TrackFlex(1)),
	)
	rootStyle.Gap = Size[Dimension]{Width: Length(8), Height: Length(4)}

	labelStyle := DefaultStyle()
	inputStyle := DefaultStyle()
	labelMeasure := wrapMeasure(2, nil)
	inputMeasure := wrapMeasure(12, nil)

	children := make([]NodeID, 0, rows*2)
	for i := 0; i < rows; i++ {
		children = append(children,
			tree.NewLeaf(labelStyle, labelMeasure),
			tree.NewLeaf(inputStyle, inputMeasure),
		)
	}
	root := tree.NewNode(rootStyle, children...)
	for i := 0; i < 2; i++ {
		_ = tree.Compute(root, definiteAvailable(800+float32(i)*10, 600), Options{RoundingScale: 1})
	}
	return tree, root
}

func buildFormFlex(rows int) (*Tree, NodeID) {
	tree := NewTree()
	rootStyle := DefaultStyle()
	rootStyle.Display = DisplayFlex
	rootStyle.FlexDirection = FlexDirectionColumn
	rootStyle.Gap.Height = Length(4)

	rowStyle := DefaultStyle()
	rowStyle.Display = DisplayFlex
	rowStyle.Gap.Width = Length(8)

	labelStyle := DefaultStyle()
	labelStyle.FlexShrink = 0
	inputStyle := DefaultStyle()
	inputStyle.FlexGrow = 1
	inputStyle.FlexBasis = Length(0)
	labelMeasure := wrapMeasure(2, nil)
	inputMeasure := wrapMeasure(12, nil)

	rowIDs := make([]NodeID, rows)
	for i := 0; i < rows; i++ {
		rowIDs[i] = tree.NewNode(rowStyle,
			tree.NewLeaf(labelStyle, labelMeasure),
			tree.NewLeaf(inputStyle, inputMeasure),
		)
	}
	root := tree.NewNode(rootStyle, rowIDs...)
	for i := 0; i < 2; i++ {
		_ = tree.Compute(root, definiteAvailable(800+float32(i)*10, 600), Options{RoundingScale: 1})
	}
	return tree, root
}

// BenchmarkGridForm measures laying out a 500-row two-column (max-content, 1fr) form grid.
func BenchmarkGridForm(b *testing.B) {
	tree, root := buildFormGrid(500)
	b.ReportAllocs()
	var step int
	for b.Loop() {
		step++
		if err := tree.Compute(root, definiteAvailable(800+float32(step&1)*10, 600), Options{RoundingScale: 1}); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkFlexForm measures the equivalent 500-row flex form for comparison against BenchmarkGridForm.
func BenchmarkFlexForm(b *testing.B) {
	tree, root := buildFormFlex(500)
	b.ReportAllocs()
	var step int
	for b.Loop() {
		step++
		if err := tree.Compute(root, definiteAvailable(800+float32(step&1)*10, 600), Options{RoundingScale: 1}); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkGridCards measures laying out 400 cards in a 4-column (4 x 1fr) card grid.
func BenchmarkGridCards(b *testing.B) {
	tree := NewTree()
	rootStyle := DefaultStyle()
	rootStyle.Display = DisplayGrid
	rootStyle.GridTemplateColumns = NewGridTemplateTracks(
		GridTemplateRepeat(RepeatCount(4), TrackFlex(1)),
	)
	rootStyle.Gap = Size[Dimension]{Width: Length(12), Height: Length(12)}

	cardStyle := DefaultStyle()
	cardStyle.Size.Height = Length(120)
	cards := make([]NodeID, 400)
	for i := range cards {
		cards[i] = tree.NewLeaf(cardStyle, nil)
	}
	root := tree.NewNode(rootStyle, cards...)
	for i := 0; i < 2; i++ {
		_ = tree.Compute(root, definiteAvailable(1000+float32(i)*20, 800), Options{RoundingScale: 1})
	}

	b.ReportAllocs()
	var step int
	for b.Loop() {
		step++
		if err := tree.Compute(root, definiteAvailable(1000+float32(step&1)*20, 800), Options{RoundingScale: 1}); err != nil {
			b.Fatal(err)
		}
	}
}
