package layout

import (
	"fmt"
	"math"
	"testing"
)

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

func asymmetricOverflowBorder() Rect[Dimension] {
	return Rect[Dimension]{
		Left:   Length(2),
		Right:  Length(5),
		Top:    Length(3),
		Bottom: Length(7),
	}
}

func expectedBorderPhys(b Rect[Dimension], scale float32) Rect[float64] {
	if scale == 0 {
		return Rect[float64]{
			Left:   float64(b.Left.Value),
			Right:  float64(b.Right.Value),
			Top:    float64(b.Top.Value),
			Bottom: float64(b.Bottom.Value),
		}
	}
	q := func(v float32) float64 {
		p, _ := quantizePhysBorderEdge(float64(v) * float64(scale))
		return p
	}
	return Rect[float64]{
		Left:   q(b.Left.Value),
		Right:  q(b.Right.Value),
		Top:    q(b.Top.Value),
		Bottom: q(b.Bottom.Value),
	}
}

// geometricOverflowOracle computes the expected scrollable overflow rectangle
// of root directly from the cumulative border-box coordinates of every listed
// visible descendant in root's unrounded coordinate space, independent of
// computeScrollableOverflowContribution.
func geometricOverflowOracle(tree *Tree, root NodeID, boxes []NodeID) Rect[float64] {
	rootNode := &tree.nodes[root]
	ru := &rootNode.unrounded
	rootRTL := rootNode.style.Direction.isRTL()
	rootIsScroll := rootNode.style.Overflow.X.isScrollContainer() || rootNode.style.Overflow.Y.isScrollContainer()

	originX := ru.border.Left
	if rootRTL {
		originX = ru.size.Width - ru.border.Right
	}
	originY := ru.border.Top

	var out Rect[float64]
	for _, id := range boxes {
		var absX, absY float64
		for cur := id; cur != root; cur = tree.nodes[cur].parent {
			absX += tree.nodes[cur].unrounded.location.X
			absY += tree.nodes[cur].unrounded.location.Y
		}
		sz := tree.nodes[id].unrounded.size
		x0, x1 := absX, absX+sz.Width
		y0, y1 := absY, absY+sz.Height

		var inlineStart, inlineEnd float64
		if rootRTL {
			inlineStart = originX - x1
			inlineEnd = originX - x0
		} else {
			inlineStart = x0 - originX
			inlineEnd = x1 - originX
		}
		blockStart := y0 - originY
		blockEnd := y1 - originY
		if rootIsScroll {
			inlineStart = f64Min(0, inlineStart)
			inlineEnd = f64Max(0, inlineEnd)
			blockStart = f64Min(0, blockStart)
			blockEnd = f64Max(0, blockEnd)
		}
		out = rectUnion(out, Rect[float64]{
			Left:   inlineStart,
			Right:  inlineEnd,
			Top:    blockStart,
			Bottom: blockEnd,
		})
	}
	return out
}

func TestScrollableOverflowNestedChildBorderAllPaths(t *testing.T) {
	t.Parallel()
	border := asymmetricOverflowBorder()
	const (
		rootW, rootH   = float32(100), float32(50)
		childW, childH = float32(100), float32(50)
		innerW, innerH = float32(120), float32(60)
	)

	paths := []struct {
		name  string
		build func(tree *Tree, dir Direction) NodeID
	}{
		{
			name: "flex_in_flow",
			build: func(tree *Tree, dir Direction) NodeID {
				grandStyle := DefaultStyle()
				grandStyle.FlexShrink = 0
				grandStyle.Size = lengthSize(innerW, innerH)
				grand := tree.NewLeaf(grandStyle, nil)

				childStyle := DefaultStyle()
				childStyle.Direction = dir
				childStyle.FlexShrink = 0
				childStyle.Size = lengthSize(childW, childH)
				childStyle.Border = border
				child := tree.NewNode(childStyle, grand)

				rootStyle := DefaultStyle()
				rootStyle.Direction = dir
				rootStyle.Size = lengthSize(rootW, rootH)
				rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
				return tree.NewNode(rootStyle, child)
			},
		},
		{
			name: "grid_in_flow",
			build: func(tree *Tree, dir Direction) NodeID {
				grandStyle := DefaultStyle()
				grandStyle.FlexShrink = 0
				grandStyle.Size = lengthSize(innerW, innerH)
				grand := tree.NewLeaf(grandStyle, nil)

				childStyle := DefaultStyle()
				childStyle.Direction = dir
				childStyle.Size = lengthSize(childW, childH)
				childStyle.Border = border
				child := tree.NewNode(childStyle, grand)

				rootStyle := DefaultStyle()
				rootStyle.Display = DisplayGrid
				rootStyle.Direction = dir
				rootStyle.Size = lengthSize(rootW, rootH)
				rootStyle.GridTemplateColumns = NewGridTemplateTracks(GridTemplateSingle(TrackLength(childW)))
				rootStyle.GridTemplateRows = NewGridTemplateTracks(GridTemplateSingle(TrackLength(childH)))
				rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
				return tree.NewNode(rootStyle, child)
			},
		},
		{
			name: "oof_absolute",
			build: func(tree *Tree, dir Direction) NodeID {
				grandStyle := DefaultStyle()
				grandStyle.FlexShrink = 0
				grandStyle.Size = lengthSize(innerW, innerH)
				grand := tree.NewLeaf(grandStyle, nil)

				childStyle := DefaultStyle()
				childStyle.Position = PositionAbsolute
				childStyle.Direction = dir
				childStyle.Size = lengthSize(childW, childH)
				childStyle.Border = border
				if dir.isRTL() {
					childStyle.Inset = Rect[Dimension]{Left: Auto(), Right: Length(0), Top: Length(0), Bottom: Auto()}
				} else {
					childStyle.Inset = Rect[Dimension]{Left: Length(0), Right: Auto(), Top: Length(0), Bottom: Auto()}
				}
				child := tree.NewNode(childStyle, grand)

				rootStyle := DefaultStyle()
				rootStyle.Direction = dir
				rootStyle.Size = lengthSize(rootW, rootH)
				rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
				return tree.NewNode(rootStyle, child)
			},
		},
		{
			name: "measured_leaf",
			build: func(tree *Tree, dir Direction) NodeID {
				leafStyle := DefaultStyle()
				leafStyle.Direction = dir
				leafStyle.FlexShrink = 0
				leafStyle.Size = lengthSize(childW, childH)
				leafStyle.Border = border
				leaf := tree.NewLeaf(leafStyle, MeasureFunc(func(Size[float32], Size[AvailableSpace]) Size[float32] {
					return Size[float32]{Width: innerW, Height: innerH}
				}))

				rootStyle := DefaultStyle()
				rootStyle.Direction = dir
				rootStyle.Size = lengthSize(rootW, rootH)
				rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
				return tree.NewNode(rootStyle, leaf)
			},
		},
	}

	for _, p := range paths {
		for _, dir := range []Direction{DirectionLTR, DirectionRTL} {
			for _, scale := range []float32{0, 1, 1.75} {
				name := fmt.Sprintf("%s/dir=%v/scale=%v", p.name, dir, scale)
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					tree := NewTree()
					root := p.build(tree, dir)
					opts := Options{RoundingScale: scale}
					avail := definiteAvailable(rootW, rootH)
					mustCompute(t, tree, root, avail, opts)
					compareFreshLayout(t, tree, root, avail, opts)

					effScale := float64(scale)
					if effScale == 0 {
						effScale = 1
					}
					bPhys := expectedBorderPhys(border, scale)
					startBorderX := bPhys.Left
					if dir.isRTL() {
						startBorderX = bPhys.Right
					}
					wantRightPhys := float64(innerW)*effScale + startBorderX
					wantBottomPhys := float64(innerH)*effScale + bPhys.Top

					l := tree.Layout(root)
					if scale == 0 {
						wantCW, wantCH := float32(wantRightPhys), float32(wantBottomPhys)
						wantSW, wantSH := wantCW-rootW, wantCH-rootH
						if l.ContentSize.Width != wantCW || l.ContentSize.Height != wantCH {
							t.Fatalf("ContentSize = %+v, want (%v, %v)", l.ContentSize, wantCW, wantCH)
						}
						if l.ScrollWidth() != wantSW || l.ScrollHeight() != wantSH {
							t.Fatalf("Scroll = (%v, %v), want (%v, %v)", l.ScrollWidth(), l.ScrollHeight(), wantSW, wantSH)
						}
						if l.OverflowInlineStart != 0 || l.OverflowBlockStart != 0 {
							t.Fatalf("start overflow = (%v, %v), want (0, 0)", l.OverflowInlineStart, l.OverflowBlockStart)
						}
						return
					}

					geom := mustPhysicalGeometry(t, tree, root)
					spW := geom.ScrollportBox.X1 - geom.ScrollportBox.X0
					spH := geom.ScrollportBox.Y1 - geom.ScrollportBox.Y0
					wantContentW := int32(wantRightPhys)
					wantContentH := int32(wantBottomPhys)
					wantScrollMaxX := wantContentW - spW
					wantScrollMaxY := wantContentH - spH
					if geom.ContentSize.Width != wantContentW || geom.ContentSize.Height != wantContentH {
						t.Fatalf("PhysicalGeometry.ContentSize = %+v, want (%d, %d)", geom.ContentSize, wantContentW, wantContentH)
					}
					if geom.ScrollMax.X != wantScrollMaxX || geom.ScrollMax.Y != wantScrollMaxY {
						t.Fatalf("PhysicalGeometry.ScrollMax = %+v, want (%d, %d)", geom.ScrollMax, wantScrollMaxX, wantScrollMaxY)
					}
					if geom.ScrollMin != (Point[int32]{}) {
						t.Fatalf("PhysicalGeometry.ScrollMin = %+v, want zero", geom.ScrollMin)
					}
					wantLogicalCW := float32(wantContentW) / scale
					wantLogicalCH := float32(wantContentH) / scale
					wantLogicalSW := float32(wantScrollMaxX) / scale
					wantLogicalSH := float32(wantScrollMaxY) / scale
					if l.ContentSize.Width != wantLogicalCW || l.ContentSize.Height != wantLogicalCH {
						t.Fatalf("Layout.ContentSize = %+v, want (%v, %v)", l.ContentSize, wantLogicalCW, wantLogicalCH)
					}
					if l.ScrollWidth() != wantLogicalSW || l.ScrollHeight() != wantLogicalSH {
						t.Fatalf("Layout.Scroll = (%v, %v), want (%v, %v)", l.ScrollWidth(), l.ScrollHeight(), wantLogicalSW, wantLogicalSH)
					}
				})
			}
		}
	}
}

func TestScrollableOverflowNestedChildBorderDirectionMatrix(t *testing.T) {
	t.Parallel()
	border := asymmetricOverflowBorder()

	t.Run("two_level_quadrants", func(t *testing.T) {
		t.Parallel()
		for _, parentDir := range []Direction{DirectionLTR, DirectionRTL} {
			for _, childDir := range []Direction{DirectionLTR, DirectionRTL} {
				for _, scale := range []float32{0, 1, 1.75} {
					name := fmt.Sprintf("parent=%v/child=%v/scale=%v", parentDir, childDir, scale)
					t.Run(name, func(t *testing.T) {
						t.Parallel()
						tree := NewTree()

						// Descendant A overflows past the child's inline-start and block-start border edges.
						negChild := DefaultStyle()
						negChild.Position = PositionAbsolute
						negChild.Size = lengthSize(12, 10)
						if childDir.isRTL() {
							negChild.Inset = Rect[Dimension]{Left: Auto(), Right: Length(-14), Top: Length(-11), Bottom: Auto()}
						} else {
							negChild.Inset = Rect[Dimension]{Left: Length(-14), Right: Auto(), Top: Length(-11), Bottom: Auto()}
						}
						descNeg := tree.NewLeaf(negChild, nil)

						// Descendant B overflows past the child's inline-end and block-end border edges.
						posChild := DefaultStyle()
						posChild.Position = PositionAbsolute
						posChild.Size = lengthSize(20, 16)
						if childDir.isRTL() {
							posChild.Inset = Rect[Dimension]{Left: Auto(), Right: Length(105), Top: Length(52), Bottom: Auto()}
						} else {
							posChild.Inset = Rect[Dimension]{Left: Length(105), Right: Auto(), Top: Length(52), Bottom: Auto()}
						}
						descPos := tree.NewLeaf(posChild, nil)

						childStyle := DefaultStyle()
						childStyle.Direction = childDir
						childStyle.FlexShrink = 0
						childStyle.Size = lengthSize(100, 50)
						childStyle.Border = border
						child := tree.NewNode(childStyle, descNeg, descPos)

						rootStyle := DefaultStyle()
						rootStyle.Direction = parentDir
						rootStyle.Size = lengthSize(100, 50)
						rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
						root := tree.NewNode(rootStyle, child)

						opts := Options{RoundingScale: scale}
						avail := definiteAvailable(100, 50)
						mustCompute(t, tree, root, avail, opts)
						compareFreshLayout(t, tree, root, avail, opts)

						want := geometricOverflowOracle(tree, root, []NodeID{child, descNeg, descPos})
						got := tree.nodes[root].unrounded.scrollableOverflowRect
						const eps = 1e-9
						if math.Abs(got.Left-want.Left) > eps ||
							math.Abs(got.Right-want.Right) > eps ||
							math.Abs(got.Top-want.Top) > eps ||
							math.Abs(got.Bottom-want.Bottom) > eps {
							t.Fatalf("unrounded overflow = %+v, oracle want = %+v", got, want)
						}

						if scale == 1 {
							l := tree.Layout(root)
							// Block axis is direction-independent: Top = 3 - 11 = -8, Bottom = 3 + 52 + 16 = 71.
							if l.OverflowBlockStart != -8 || l.ContentSize.Height != 71 || l.ScrollHeight() != 21 {
								t.Fatalf("block overflow = (start=%v, end=%v, scroll=%v), want (-8, 71, 21)",
									l.OverflowBlockStart, l.ContentSize.Height, l.ScrollHeight())
							}
							// Inline axis depends on (parentDir, childDir) and childStartBorder (LTR: 2, RTL: 5):
							// child-local border-box span of descendants:
							//   child LTR: [-14+2, 125+2] = [-12, 127]
							//   child RTL: [-14+5, 125+5] = [-9, 130]
							// Mirrored when parentDir != childDir around size.Width=100:
							//   parent RTL, child LTR: [100-127, 100-(-12)] = [-27, 112]
							//   parent LTR, child RTL: [100-130, 100-(-9)]  = [-30, 109]
							var wantStart, wantEnd float32
							switch {
							case !parentDir.isRTL() && !childDir.isRTL():
								wantStart, wantEnd = -12, 127
							case parentDir.isRTL() && childDir.isRTL():
								wantStart, wantEnd = -9, 130
							case parentDir.isRTL() && !childDir.isRTL():
								wantStart, wantEnd = -27, 112
							default:
								wantStart, wantEnd = -30, 109
							}
							if l.OverflowInlineStart != wantStart || l.ContentSize.Width != wantEnd || l.ScrollWidth() != wantEnd-100 {
								t.Fatalf("inline overflow = (start=%v, end=%v, scroll=%v), want (%v, %v, %v)",
									l.OverflowInlineStart, l.ContentSize.Width, l.ScrollWidth(), wantStart, wantEnd, wantEnd-100)
							}
							geom := mustPhysicalGeometry(t, tree, root)
							if geom.ScrollMin.X != int32(wantStart) || geom.ScrollMin.Y != -8 ||
								geom.ContentSize.Width != int32(wantEnd) || geom.ContentSize.Height != 71 ||
								geom.ScrollMax.X != int32(wantEnd-100) || geom.ScrollMax.Y != 21 {
								t.Fatalf("PhysicalGeometry = %+v", geom)
							}
						}
					})
				}
			}
		}
	})

	t.Run("three_level_nested", func(t *testing.T) {
		t.Parallel()
		chains := []struct {
			name       string
			d0, d1, d2 Direction
		}{
			{name: "ltr_ltr_ltr", d0: DirectionLTR, d1: DirectionLTR, d2: DirectionLTR},
			{name: "rtl_rtl_rtl", d0: DirectionRTL, d1: DirectionRTL, d2: DirectionRTL},
			{name: "ltr_rtl_ltr", d0: DirectionLTR, d1: DirectionRTL, d2: DirectionLTR},
			{name: "rtl_ltr_rtl", d0: DirectionRTL, d1: DirectionLTR, d2: DirectionRTL},
		}
		borderMid2 := Rect[Dimension]{Left: Length(4), Right: Length(6), Top: Length(5), Bottom: Length(2)}
		for _, ch := range chains {
			for _, scale := range []float32{0, 1} {
				t.Run(fmt.Sprintf("%s/scale=%v", ch.name, scale), func(t *testing.T) {
					t.Parallel()
					tree := NewTree()

					negStyle := DefaultStyle()
					negStyle.Position = PositionAbsolute
					negStyle.Size = lengthSize(15, 10)
					if ch.d2.isRTL() {
						negStyle.Inset = Rect[Dimension]{Left: Auto(), Right: Length(-25), Top: Length(-20), Bottom: Auto()}
					} else {
						negStyle.Inset = Rect[Dimension]{Left: Length(-25), Right: Auto(), Top: Length(-20), Bottom: Auto()}
					}
					leafNeg := tree.NewLeaf(negStyle, nil)

					posStyle := DefaultStyle()
					posStyle.Position = PositionAbsolute
					posStyle.Size = lengthSize(25, 20)
					if ch.d2.isRTL() {
						posStyle.Inset = Rect[Dimension]{Left: Auto(), Right: Length(95), Top: Length(45), Bottom: Auto()}
					} else {
						posStyle.Inset = Rect[Dimension]{Left: Length(95), Right: Auto(), Top: Length(45), Bottom: Auto()}
					}
					leafPos := tree.NewLeaf(posStyle, nil)

					mid2Style := DefaultStyle()
					mid2Style.Direction = ch.d2
					mid2Style.FlexShrink = 0
					mid2Style.Size = lengthSize(80, 36)
					mid2Style.Border = borderMid2
					mid2 := tree.NewNode(mid2Style, leafNeg, leafPos)

					mid1Style := DefaultStyle()
					mid1Style.Direction = ch.d1
					mid1Style.FlexShrink = 0
					mid1Style.Size = lengthSize(100, 50)
					mid1Style.Border = border
					mid1 := tree.NewNode(mid1Style, mid2)

					rootStyle := DefaultStyle()
					rootStyle.Direction = ch.d0
					rootStyle.Size = lengthSize(120, 60)
					rootStyle.Border = Rect[Dimension]{Left: Length(1), Right: Length(3), Top: Length(2), Bottom: Length(4)}
					rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
					root := tree.NewNode(rootStyle, mid1)

					opts := Options{RoundingScale: scale}
					avail := definiteAvailable(120, 60)
					mustCompute(t, tree, root, avail, opts)
					compareFreshLayout(t, tree, root, avail, opts)

					want := geometricOverflowOracle(tree, root, []NodeID{mid1, mid2, leafNeg, leafPos})
					got := tree.nodes[root].unrounded.scrollableOverflowRect
					if got != want {
						t.Fatalf("3-level overflow = %+v, oracle want = %+v", got, want)
					}
				})
			}
		}
	})
}

func TestScrollableOverflowNestedChildBorderExactFlushNoPhantomScroll(t *testing.T) {
	t.Parallel()

	t.Run("negative_offset_within_child_start_border_no_false_negative", func(t *testing.T) {
		t.Parallel()
		childBorder := Rect[Dimension]{Left: Length(6), Right: Length(10), Top: Length(8), Bottom: Length(4)}
		for _, parentDir := range []Direction{DirectionLTR, DirectionRTL} {
			for _, childDir := range []Direction{DirectionLTR, DirectionRTL} {
				name := fmt.Sprintf("parent=%v/child=%v", parentDir, childDir)
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					startBorderX := float32(6)
					if childDir.isRTL() {
						startBorderX = 10
					}
					build := func(inlineInset, topInset float32) (*Tree, NodeID) {
						tree := NewTree()
						absStyle := DefaultStyle()
						absStyle.Position = PositionAbsolute
						absStyle.Size = lengthSize(10, 10)
						if childDir.isRTL() {
							absStyle.Inset = Rect[Dimension]{Left: Auto(), Right: Length(inlineInset), Top: Length(topInset), Bottom: Auto()}
						} else {
							absStyle.Inset = Rect[Dimension]{Left: Length(inlineInset), Right: Auto(), Top: Length(topInset), Bottom: Auto()}
						}
						desc := tree.NewLeaf(absStyle, nil)

						childStyle := DefaultStyle()
						childStyle.Direction = childDir
						childStyle.FlexShrink = 0
						childStyle.Size = lengthSize(100, 50)
						childStyle.Border = childBorder
						child := tree.NewNode(childStyle, desc)

						rootStyle := DefaultStyle()
						rootStyle.Direction = parentDir
						rootStyle.Size = lengthSize(100, 50)
						rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
						root := tree.NewNode(rootStyle, child)
						return tree, root
					}

					// Case 1: negative offset stays strictly inside child's start border.
					treeInside, rootInside := build(-(startBorderX - 2), -5)
					mustCompute(t, treeInside, rootInside, definiteAvailable(100, 50), Options{RoundingScale: 1})
					assertZeroPhysicalScroll(t, treeInside, rootInside)
					li := treeInside.Layout(rootInside)
					if li.OverflowInlineStart != 0 || li.OverflowBlockStart != 0 {
						t.Fatalf("inside border start overflow = (%v, %v), want (0, 0)", li.OverflowInlineStart, li.OverflowBlockStart)
					}

					// Case 2: negative offset exceeds child's start border by 3px on both axes.
					treePast, rootPast := build(-(startBorderX + 3), -11)
					mustCompute(t, treePast, rootPast, definiteAvailable(100, 50), Options{RoundingScale: 1})
					lp := treePast.Layout(rootPast)
					gp := mustPhysicalGeometry(t, treePast, rootPast)
					if lp.OverflowBlockStart != -3 || gp.ScrollMin.Y != -3 {
						t.Fatalf("past top border overflow = %v / ScrollMin.Y = %d, want -3", lp.OverflowBlockStart, gp.ScrollMin.Y)
					}
					if parentDir == childDir {
						if lp.OverflowInlineStart != -3 || gp.ScrollMin.X != -3 || lp.ScrollWidth() != 0 {
							t.Fatalf("same-dir past start border: start=%v ScrollMin.X=%d ScrollWidth=%v, want (-3, -3, 0)",
								lp.OverflowInlineStart, gp.ScrollMin.X, lp.ScrollWidth())
						}
					} else {
						// Opposite direction: crossing child's inline-start border overflows
						// the parent's inline-end edge by 3px.
						if lp.OverflowInlineStart != 0 || gp.ScrollMin.X != 0 || lp.ScrollWidth() != 3 || gp.ScrollMax.X != 3 {
							t.Fatalf("opposite-dir past start border: start=%v ScrollMin.X=%d ScrollWidth=%v ScrollMax.X=%d, want (0, 0, 3, 3)",
								lp.OverflowInlineStart, gp.ScrollMin.X, lp.ScrollWidth(), gp.ScrollMax.X)
						}
					}
				})
			}
		}
	})

	t.Run("single_side_start_border_exact_flush", func(t *testing.T) {
		t.Parallel()
		for _, parentDir := range []Direction{DirectionLTR, DirectionRTL} {
			for _, childDir := range []Direction{DirectionLTR, DirectionRTL} {
				for _, scale := range []float32{1, 1.25, 1.5, 1.75} {
					name := fmt.Sprintf("parent=%v/child=%v/scale=%v", parentDir, childDir, scale)
					t.Run(name, func(t *testing.T) {
						t.Parallel()

						// 1. Exact integer physical border (4*scale in {4,5,6,7}) with
						// fixed-size grandchild flush against child's far border edge.
						treeFixed := NewTree()
						grandFixed := DefaultStyle()
						grandFixed.FlexShrink = 0
						grandFixed.Size = lengthSize(96, 46)

						childFixed := DefaultStyle()
						childFixed.Direction = childDir
						childFixed.Size = Size[Dimension]{Width: Percent(100), Height: Percent(100)}
						childFixed.Border.Top = Length(4)
						if childDir.isRTL() {
							childFixed.Border.Right = Length(4)
						} else {
							childFixed.Border.Left = Length(4)
						}

						rootStyle := DefaultStyle()
						rootStyle.Direction = parentDir
						rootStyle.Size = lengthSize(100, 50)
						rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
						rootFixed := treeFixed.NewNode(rootStyle, treeFixed.NewNode(childFixed, treeFixed.NewLeaf(grandFixed, nil)))
						mustCompute(t, treeFixed, rootFixed, definiteAvailable(100, 50), Options{RoundingScale: scale})
						assertZeroPhysicalScroll(t, treeFixed, rootFixed)

						// 2. Fractional logical start border (2px/3px) with Percent(100)
						// child filling padding-box to the zero far border edge.
						treePct := NewTree()
						grandPct := DefaultStyle()
						grandPct.Size = Size[Dimension]{Width: Percent(100), Height: Percent(100)}

						childPct := DefaultStyle()
						childPct.Direction = childDir
						childPct.Size = Size[Dimension]{Width: Percent(100), Height: Percent(100)}
						childPct.Border.Top = Length(3)
						if childDir.isRTL() {
							childPct.Border.Right = Length(2)
						} else {
							childPct.Border.Left = Length(2)
						}
						rootPct := treePct.NewNode(rootStyle, treePct.NewNode(childPct, treePct.NewLeaf(grandPct, nil)))
						mustCompute(t, treePct, rootPct, definiteAvailable(100, 50), Options{RoundingScale: scale})
						assertZeroPhysicalScroll(t, treePct, rootPct)

						// 3. Asymmetric 4-side border with an exact-fit measured leaf child.
						treeLeaf := NewTree()
						leafStyle := DefaultStyle()
						leafStyle.Direction = childDir
						leafStyle.Size = Size[Dimension]{Width: Percent(100), Height: Percent(100)}
						leafStyle.Border = asymmetricOverflowBorder()
						leaf := treeLeaf.NewLeaf(leafStyle, echoAvailable(func(v float32) float32 { return v }))
						rootLeaf := treeLeaf.NewNode(rootStyle, leaf)
						mustCompute(t, treeLeaf, rootLeaf, definiteAvailable(100, 50), Options{RoundingScale: scale})
						assertZeroPhysicalScroll(t, treeLeaf, rootLeaf)
					})
				}
			}
		}
	})
}

func TestScrollableOverflowNestedChildBorderAxisIsolation(t *testing.T) {
	t.Parallel()
	border := asymmetricOverflowBorder()

	cases := []struct {
		name           string
		childOverflow  Point[Overflow]
		wantPropagateX bool
		wantPropagateY bool
	}{
		{
			name:           "clip_x_visible_y",
			childOverflow:  Point[Overflow]{X: OverflowClip, Y: OverflowVisible},
			wantPropagateX: false,
			wantPropagateY: true,
		},
		{
			name:           "visible_x_clip_y",
			childOverflow:  Point[Overflow]{X: OverflowVisible, Y: OverflowClip},
			wantPropagateX: true,
			wantPropagateY: false,
		},
		{
			name:           "hidden_x_visible_y",
			childOverflow:  Point[Overflow]{X: OverflowHidden, Y: OverflowVisible},
			wantPropagateX: false,
			wantPropagateY: false,
		},
		{
			name:           "visible_x_hidden_y",
			childOverflow:  Point[Overflow]{X: OverflowVisible, Y: OverflowHidden},
			wantPropagateX: false,
			wantPropagateY: false,
		},
		{
			name:           "scroll_x_visible_y",
			childOverflow:  Point[Overflow]{X: OverflowScroll, Y: OverflowVisible},
			wantPropagateX: false,
			wantPropagateY: false,
		},
		{
			name:           "visible_x_scroll_y",
			childOverflow:  Point[Overflow]{X: OverflowVisible, Y: OverflowScroll},
			wantPropagateX: false,
			wantPropagateY: false,
		},
	}

	for _, tc := range cases {
		for _, parentDir := range []Direction{DirectionLTR, DirectionRTL} {
			for _, childDir := range []Direction{DirectionLTR, DirectionRTL} {
				name := fmt.Sprintf("%s/parent=%v/child=%v", tc.name, parentDir, childDir)
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					tree := NewTree()

					negDesc := DefaultStyle()
					negDesc.Position = PositionAbsolute
					negDesc.Size = lengthSize(10, 10)
					if childDir.isRTL() {
						negDesc.Inset = Rect[Dimension]{Left: Auto(), Right: Length(-15), Top: Length(-10), Bottom: Auto()}
					} else {
						negDesc.Inset = Rect[Dimension]{Left: Length(-15), Right: Auto(), Top: Length(-10), Bottom: Auto()}
					}
					posDesc := DefaultStyle()
					posDesc.Position = PositionAbsolute
					posDesc.Size = lengthSize(20, 20)
					if childDir.isRTL() {
						posDesc.Inset = Rect[Dimension]{Left: Auto(), Right: Length(110), Top: Length(55), Bottom: Auto()}
					} else {
						posDesc.Inset = Rect[Dimension]{Left: Length(110), Right: Auto(), Top: Length(55), Bottom: Auto()}
					}

					childStyle := DefaultStyle()
					childStyle.Direction = childDir
					childStyle.FlexShrink = 0
					childStyle.Size = lengthSize(100, 50)
					childStyle.Border = border
					childStyle.Overflow = tc.childOverflow
					child := tree.NewNode(childStyle, tree.NewLeaf(negDesc, nil), tree.NewLeaf(posDesc, nil))

					rootStyle := DefaultStyle()
					rootStyle.Direction = parentDir
					rootStyle.Size = lengthSize(100, 50)
					rootStyle.Overflow = Point[Overflow]{X: OverflowScroll, Y: OverflowScroll}
					root := tree.NewNode(rootStyle, child)

					mustCompute(t, tree, root, definiteAvailable(100, 50), Options{RoundingScale: 1})
					compareFreshLayout(t, tree, root, definiteAvailable(100, 50), Options{RoundingScale: 1})
					l := tree.Layout(root)

					wantStartX, wantEndX := float32(0), float32(100)
					if tc.wantPropagateX {
						startBorder := float32(2)
						if childDir.isRTL() {
							startBorder = 5
						}
						ovLeft := -15 + startBorder
						ovRight := 130 + startBorder
						if parentDir != childDir {
							ovLeft, ovRight = 100-ovRight, 100-ovLeft
						}
						wantStartX = ovLeft
						wantEndX = ovRight
					}
					wantStartY, wantEndY := float32(0), float32(50)
					if tc.wantPropagateY {
						// Border.Top = 3: [-10+3, 75+3] = [-7, 78]
						wantStartY, wantEndY = -7, 78
					}
					if l.OverflowInlineStart != wantStartX || l.ContentSize.Width != wantEndX ||
						l.OverflowBlockStart != wantStartY || l.ContentSize.Height != wantEndY {
						t.Fatalf("root overflow = (x:[%v,%v] y:[%v,%v]), want (x:[%v,%v] y:[%v,%v])",
							l.OverflowInlineStart, l.ContentSize.Width, l.OverflowBlockStart, l.ContentSize.Height,
							wantStartX, wantEndX, wantStartY, wantEndY)
					}
				})
			}
		}
	}
}
