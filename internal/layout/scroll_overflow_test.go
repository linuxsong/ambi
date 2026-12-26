package layout

import "testing"

func TestScrollableOverflowCrossAxisNegativePreservesBothAxes(t *testing.T) {
	t.Parallel()
	tree := NewTree()
	containerStyle := DefaultStyle()
	containerStyle.Display = DisplayFlex
	containerStyle.Size = lengthSize(100, 100)
	containerStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}

	childStyle := DefaultStyle()
	childStyle.Position = PositionAbsolute
	childStyle.Inset = Rect[Dimension]{
		Left:   Length(10),
		Top:    Length(-30),
		Right:  Auto(),
		Bottom: Auto(),
	}
	childStyle.Size = lengthSize(20, 10)
	child := tree.NewNode(childStyle)
	root := tree.NewNode(containerStyle, child)

	mustCompute(t, tree, root, definiteAvailable(100, 100), Options{})
	l := tree.Layout(root)
	if l.ContentSize.Width != 30 {
		t.Fatalf("ContentSize.Width = %v, want 30", l.ContentSize.Width)
	}
	if l.OverflowInlineStart != 0 {
		t.Fatalf("OverflowInlineStart = %v, want 0", l.OverflowInlineStart)
	}
	if l.OverflowBlockStart != -30 {
		t.Fatalf("OverflowBlockStart = %v, want -30", l.OverflowBlockStart)
	}
	compareFreshLayout(t, tree, root, definiteAvailable(100, 100), Options{})
}

func TestScrollableOverflowNegativeInlinePreservesPositiveBlock(t *testing.T) {
	t.Parallel()
	tree := NewTree()
	containerStyle := DefaultStyle()
	containerStyle.Display = DisplayFlex
	containerStyle.Size = lengthSize(100, 100)
	containerStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}

	childStyle := DefaultStyle()
	childStyle.Position = PositionAbsolute
	childStyle.Inset = Rect[Dimension]{
		Left:   Length(-40),
		Top:    Length(20),
		Right:  Auto(),
		Bottom: Auto(),
	}
	childStyle.Size = lengthSize(15, 30)
	child := tree.NewNode(childStyle)
	root := tree.NewNode(containerStyle, child)

	mustCompute(t, tree, root, definiteAvailable(100, 100), Options{})
	l := tree.Layout(root)
	if l.OverflowInlineStart != -40 {
		t.Fatalf("OverflowInlineStart = %v, want -40", l.OverflowInlineStart)
	}
	if l.ContentSize.Height != 50 {
		t.Fatalf("ContentSize.Height = %v, want 50", l.ContentSize.Height)
	}
	if l.OverflowBlockStart != 0 {
		t.Fatalf("OverflowBlockStart = %v, want 0", l.OverflowBlockStart)
	}
	compareFreshLayout(t, tree, root, definiteAvailable(100, 100), Options{})
}

func TestScrollableOverflowZeroWidthKeepsNegativeY(t *testing.T) {
	t.Parallel()
	tree := NewTree()
	containerStyle := DefaultStyle()
	containerStyle.Display = DisplayFlex
	containerStyle.Size = lengthSize(100, 100)
	containerStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}

	childStyle := DefaultStyle()
	childStyle.Position = PositionAbsolute
	childStyle.Inset = Rect[Dimension]{Left: Length(10), Top: Length(-30), Right: Auto(), Bottom: Auto()}
	childStyle.Size = lengthSize(0, 10)
	root := tree.NewNode(containerStyle, tree.NewNode(childStyle))

	mustCompute(t, tree, root, definiteAvailable(100, 100), Options{})
	l := tree.Layout(root)
	if l.OverflowBlockStart != -30 {
		t.Fatalf("OverflowBlockStart = %v, want -30", l.OverflowBlockStart)
	}
	compareFreshLayout(t, tree, root, definiteAvailable(100, 100), Options{})
}

func TestScrollableOverflowZeroHeightKeepsNegativeX(t *testing.T) {
	t.Parallel()
	tree := NewTree()
	containerStyle := DefaultStyle()
	containerStyle.Display = DisplayFlex
	containerStyle.Size = lengthSize(100, 100)
	containerStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}

	childStyle := DefaultStyle()
	childStyle.Position = PositionAbsolute
	childStyle.Inset = Rect[Dimension]{Left: Length(-40), Top: Length(10), Right: Auto(), Bottom: Auto()}
	childStyle.Size = lengthSize(20, 0)
	root := tree.NewNode(containerStyle, tree.NewNode(childStyle))

	mustCompute(t, tree, root, definiteAvailable(100, 100), Options{})
	l := tree.Layout(root)
	if l.OverflowInlineStart != -40 {
		t.Fatalf("OverflowInlineStart = %v, want -40", l.OverflowInlineStart)
	}
	compareFreshLayout(t, tree, root, definiteAvailable(100, 100), Options{})
}
