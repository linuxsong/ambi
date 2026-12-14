// Ported from Taffy (MIT), commit 0064bd5, src/style/mod.rs, src/style/flex.rs,
// src/style/dimension.rs and src/style/available_space.rs.

package layout

import (
	"fmt"
	"math"
)

// NodeID identifies a node in a [Tree]. A live node keeps its ID until
// [Tree.Remove] or [Tree.Reset]; a removed ID may be reused by a later node.
type NodeID uint32

// AvailableKind is the kind of an [AvailableSpace] constraint.
type AvailableKind uint8

const (
	// AvailableDefinite is a definite amount of space (in Value).
	AvailableDefinite AvailableKind = iota
	// AvailableMinContent sizes content under a min-content constraint.
	AvailableMinContent
	// AvailableMaxContent sizes content under a max-content constraint.
	AvailableMaxContent
)

// AvailableSpace is the amount of space available to a node in one axis.
// The zero value is Definite(0).
type AvailableSpace struct {
	Kind  AvailableKind
	Value float32 // only meaningful for AvailableDefinite
}

// Definite returns a definite available space of v logical pixels.
func Definite(v float32) AvailableSpace { return AvailableSpace{Kind: AvailableDefinite, Value: v} }

// MinContent returns a min-content available space constraint.
func MinContent() AvailableSpace { return AvailableSpace{Kind: AvailableMinContent} }

// MaxContent returns a max-content available space constraint.
func MaxContent() AvailableSpace { return AvailableSpace{Kind: AvailableMaxContent} }

// IsDefinite reports whether the space is a definite amount.
func (a AvailableSpace) IsDefinite() bool { return a.Kind == AvailableDefinite }

// DimKind is the kind of a [Dimension].
type DimKind uint8

const (
	// DimAuto is the CSS `auto` keyword. It is the zero value.
	DimAuto DimKind = iota
	// DimLength is a length in logical pixels.
	DimLength
	// DimPercent is a percentage of the relevant containing size, stored as a
	// fraction (0.5 means 50%).
	DimPercent
)

// Dimension is a CSS length-percentage-auto value. The zero value is auto.
//
// Some properties do not accept every kind: padding, border and gap must be a
// length or a percentage (auto is rejected as invalid input).
type Dimension struct {
	Kind  DimKind
	Value float32
}

// Auto returns the `auto` dimension.
func Auto() Dimension { return Dimension{Kind: DimAuto} }

// Length returns a length of v logical pixels.
func Length(v float32) Dimension { return Dimension{Kind: DimLength, Value: v} }

// Percent returns a percentage dimension; fraction 0.5 means 50%.
func Percent(fraction float32) Dimension { return Dimension{Kind: DimPercent, Value: fraction} }

// IsAuto reports whether d is auto.
func (d Dimension) IsAuto() bool { return d.Kind == DimAuto }

// Size is a pair of values for the horizontal (Width) and vertical (Height)
// axes.
type Size[T any] struct{ Width, Height T }

// Rect holds a value for each of the four edges of a box.
type Rect[T any] struct{ Left, Right, Top, Bottom T }

// Point is a pair of values for the horizontal (X) and vertical (Y) axes.
type Point[T any] struct{ X, Y T }

// Line holds start and end values along one axis.
type Line[T any] struct{ Start, End T }

// Display controls whether a node generates a box.
type Display uint8

const (
	// DisplayFlex lays the node's children out with flexbox (the default).
	DisplayFlex Display = iota
	// DisplayNone hides the node and its descendants: they get a zero layout.
	DisplayNone
	// DisplayGrid lays the node's children out with CSS Grid.
	DisplayGrid
)

// Position controls whether a node takes part in the flex layout of its
// parent.
type Position uint8

const (
	// PositionRelative lays the node out in flow; Inset offsets it visually
	// without affecting siblings. It is the default. Every node is a
	// containing block for its absolutely positioned children.
	PositionRelative Position = iota
	// PositionAbsolute takes the node out of flow and positions it against
	// its parent's padding box using Inset.
	PositionAbsolute
)

// Direction is the inline base direction (CSS `direction`).
type Direction uint8

const (
	// DirectionLTR is left-to-right (the default).
	DirectionLTR Direction = iota
	// DirectionRTL is right-to-left.
	DirectionRTL
)

// FlexDirection is the main axis of a flex container.
type FlexDirection uint8

const (
	// FlexDirectionRow lays items out horizontally (the default).
	FlexDirectionRow FlexDirection = iota
	// FlexDirectionColumn lays items out vertically.
	FlexDirectionColumn
	// FlexDirectionRowReverse lays items out horizontally in reverse order.
	FlexDirectionRowReverse
	// FlexDirectionColumnReverse lays items out vertically in reverse order.
	FlexDirectionColumnReverse
)

// FlexWrap controls whether flex items wrap onto multiple lines.
type FlexWrap uint8

const (
	// FlexNoWrap keeps all items on a single line (the default).
	FlexNoWrap FlexWrap = iota
	// FlexWrapWrap wraps items onto multiple lines.
	FlexWrapWrap
	// FlexWrapReverse wraps items onto multiple lines in reverse cross order.
	FlexWrapReverse
)

// Overflow is the CSS overflow mode of one axis. Only its layout effects are
// implemented: non-visible overflow makes the automatic minimum size of a
// flex item zero, and Scroll reserves ScrollbarWidth for a scrollbar.
type Overflow uint8

const (
	// OverflowVisible lets content overflow (the default).
	OverflowVisible Overflow = iota
	// OverflowClip clips content but keeps a content-based minimum size.
	OverflowClip
	// OverflowHidden clips content; the item's automatic minimum size is 0.
	OverflowHidden
	// OverflowScroll is like Hidden and reserves space for a scrollbar.
	OverflowScroll
)

// BoxSizing selects which box the size properties apply to.
type BoxSizing uint8

const (
	// BorderBox sizes include padding and border (the default).
	BorderBox BoxSizing = iota
	// ContentBox sizes exclude padding and border.
	ContentBox
)

// Style is the set of CSS properties understood by the layout engine.
//
// The zero Style is not the CSS initial style: build styles from
// [DefaultStyle], which sets FlexShrink to 1 and margin, padding, border and
// gap to zero lengths. (A zero Dimension is auto, which is invalid for
// padding, border and gap and makes margins auto.)
// ToolbarItemKind classifies a direct child of a flex toolbar container.
type ToolbarItemKind uint8

const (
	// ToolbarItemFixed stays visible in the toolbar and participates in normal flex layout.
	ToolbarItemFixed ToolbarItemKind = iota
	// ToolbarItemCollapsible can be collapsed to the overflow menu when main-axis space is tight.
	ToolbarItemCollapsible
	// ToolbarItemDivider separates toolbar groups; leading, trailing, and consecutive visible dividers collapse.
	ToolbarItemDivider
	// ToolbarItemSpacer pushes subsequent items apart; collapsed spacers do not emit extra gaps.
	ToolbarItemSpacer
	// ToolbarItemOverflow marks the overflow trigger button reserved only when collapsing or always-shown.
	ToolbarItemOverflow
)

func (k ToolbarItemKind) valid() bool {
	return k <= ToolbarItemOverflow
}

type Style struct {
	Display  Display
	Position Position
	// Direction is the inline base direction. It is an addition to the v0
	// API surface, kept because the ported algorithm and its fixtures are
	// direction-aware.
	Direction Direction
	BoxSizing BoxSizing

	// Overflow per axis. A scrollbar for an axis with OverflowScroll takes
	// ScrollbarWidth logical pixels from the opposite axis.
	Overflow Point[Overflow]
	// ToolbarOverflow enables single-line flex toolbar priority collapsing.
	ToolbarOverflow bool
	// ToolbarAlwaysShowOverflow reserves the ToolbarItemOverflow child even
	// when all collapsible items fit on the main axis.
	ToolbarAlwaysShowOverflow bool
	ScrollbarWidth            float32

	// Inset is the CSS top/right/bottom/left offset. It shifts relative
	// nodes and positions absolute ones. Auto means unset.
	Inset Rect[Dimension]

	// Size, MinSize and MaxSize. Auto means no constraint for MaxSize and an
	// automatic (content-based) minimum for MinSize.
	Size, MinSize, MaxSize Size[Dimension]
	// AspectRatio is width / height; 0 means none.
	AspectRatio float32

	// Margin supports auto. Padding and Border must be lengths or
	// percentages. Percentages on all four edges resolve against the
	// containing block's width.
	Margin          Rect[Dimension]
	Padding, Border Rect[Dimension]
	// Gap between items and lines: Width is the column gap, Height the row
	// gap.
	Gap Size[Dimension]

	FlexDirection FlexDirection
	FlexWrap      FlexWrap
	// AlignItems zero value is `normal` (behaves as stretch).
	AlignItems AlignItems
	// AlignSelf zero value is `auto` (use the parent's AlignItems).
	AlignSelf AlignSelf
	// JustifyItems zero value is `normal` (grid inline alignment).
	JustifyItems AlignItems
	// JustifySelf zero value is `auto` (use the parent's JustifyItems).
	JustifySelf AlignSelf
	// AlignContent zero value is `normal` (behaves as stretch).
	AlignContent AlignContent
	// JustifyContent zero value is `normal` (behaves as flex-start).
	JustifyContent JustifyContent

	FlexGrow float32
	// FlexShrink is 1 in [DefaultStyle]; the zero Style has 0.
	FlexShrink float32
	FlexBasis  Dimension

	// CSS Grid container and item properties.
	GridAutoFlow        GridAutoFlow
	ToolbarItemKind     ToolbarItemKind
	GridRow             Line[GridPlacement]
	GridColumn          Line[GridPlacement]
	ToolbarPriority     int32
	GridTemplateRows    GridTemplateTrackList
	GridTemplateColumns GridTemplateTrackList
	GridAutoRows        GridTrackSizingList
	GridAutoColumns     GridTrackSizingList
}

// DefaultStyle returns the CSS initial style: display flex, position
// relative, auto sizes and flex-basis, zero margin/padding/border/gap,
// flex-grow 0 and flex-shrink 1.
func DefaultStyle() Style {
	zero := Length(0)
	return Style{
		Margin:     Rect[Dimension]{Left: zero, Right: zero, Top: zero, Bottom: zero},
		Padding:    Rect[Dimension]{Left: zero, Right: zero, Top: zero, Bottom: zero},
		Border:     Rect[Dimension]{Left: zero, Right: zero, Top: zero, Bottom: zero},
		Gap:        Size[Dimension]{Width: zero, Height: zero},
		FlexShrink: 1,
	}
}

// aspectRatioOpt returns the style's aspect ratio as an option.
func (s *Style) aspectRatioOpt() optF32 {
	if s.AspectRatio == 0 {
		return none
	}
	return some(s.AspectRatio)
}

// isScrollContainer reports whether the overflow mode makes a scroll container.
func (o Overflow) isScrollContainer() bool { return o == OverflowHidden || o == OverflowScroll }

// maybeIntoAutomaticMinSize returns 0 if the overflow mode makes the automatic
// minimum size of a flex item zero, else none.
func (o Overflow) maybeIntoAutomaticMinSize() optF32 {
	if o.isScrollContainer() {
		return some(0)
	}
	return none
}

func (d FlexDirection) isRow() bool    { return d == FlexDirectionRow || d == FlexDirectionRowReverse }
func (d FlexDirection) isColumn() bool { return !d.isRow() }
func (d FlexDirection) isReverse() bool {
	return d == FlexDirectionRowReverse || d == FlexDirectionColumnReverse
}

// mainAxisIsRequestedAxis reports whether the main axis is the axis requested
// by a single-axis size computation.
func (d FlexDirection) mainAxisIsRequestedAxis(axis requestedAxis) bool {
	switch axis {
	case requestedAxisHorizontal:
		return d.isRow()
	case requestedAxisVertical:
		return d.isColumn()
	}
	return false
}

func (d FlexDirection) mainAxis() absoluteAxis {
	if d.isRow() {
		return absoluteAxisHorizontal
	}
	return absoluteAxisVertical
}

func (d FlexDirection) crossAxis() absoluteAxis {
	if d.isRow() {
		return absoluteAxisVertical
	}
	return absoluteAxisHorizontal
}

func (w FlexWrap) isMultiLine() bool { return w != FlexNoWrap }
func (w FlexWrap) isReverse() bool   { return w == FlexWrapReverse }

func (d Direction) isRTL() bool { return d == DirectionRTL }

// validate reports the first invalid value of the style, if any.
func (s *Style) validate() error {
	switch {
	case s.Display > DisplayGrid:
		return fmt.Errorf("invalid Display %d", s.Display)
	case s.Position > PositionAbsolute:
		return fmt.Errorf("invalid Position %d", s.Position)
	case s.Direction > DirectionRTL:
		return fmt.Errorf("invalid Direction %d", s.Direction)
	case s.BoxSizing > ContentBox:
		return fmt.Errorf("invalid BoxSizing %d", s.BoxSizing)
	case s.Overflow.X > OverflowScroll || s.Overflow.Y > OverflowScroll:
		return fmt.Errorf("invalid Overflow %v", s.Overflow)
	case s.FlexDirection > FlexDirectionColumnReverse:
		return fmt.Errorf("invalid FlexDirection %d", s.FlexDirection)
	case s.FlexWrap > FlexWrapReverse:
		return fmt.Errorf("invalid FlexWrap %d", s.FlexWrap)
	case !s.AlignItems.valid():
		return fmt.Errorf("invalid AlignItems %d", s.AlignItems)
	case !s.AlignSelf.valid():
		return fmt.Errorf("invalid AlignSelf %d", s.AlignSelf)
	case !s.JustifyItems.valid():
		return fmt.Errorf("invalid JustifyItems %d", s.JustifyItems)
	case !s.JustifySelf.valid():
		return fmt.Errorf("invalid JustifySelf %d", s.JustifySelf)
	case !s.AlignContent.valid():
		return fmt.Errorf("invalid AlignContent %d", s.AlignContent)
	case !s.JustifyContent.valid():
		return fmt.Errorf("invalid JustifyContent %d", s.JustifyContent)
	case !s.GridAutoFlow.valid():
		return fmt.Errorf("invalid GridAutoFlow %d", s.GridAutoFlow)
	case !s.ToolbarItemKind.valid():
		return fmt.Errorf("invalid ToolbarItemKind %d", s.ToolbarItemKind)
	}
	for _, c := range [...]struct {
		name string
		v    float32
	}{
		{"ScrollbarWidth", s.ScrollbarWidth},
		{"AspectRatio", s.AspectRatio},
		{"FlexGrow", s.FlexGrow},
		{"FlexShrink", s.FlexShrink},
	} {
		f := float64(c.v)
		if math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
			return fmt.Errorf("%s must be finite and non-negative (got %v)", c.name, c.v)
		}
	}
	// Dimensions: insets and margins may be auto or negative; sizes and
	// flex-basis may be auto but not negative; padding, border and gap must
	// be non-negative lengths or percentages.
	var err error
	check := func(name string, d Dimension, allowAuto, allowNegative bool) {
		if err == nil && !d.valid(allowAuto, allowNegative) {
			err = d.invalidError(name, allowAuto, allowNegative)
		}
	}
	check("Inset.Left", s.Inset.Left, true, true)
	check("Inset.Right", s.Inset.Right, true, true)
	check("Inset.Top", s.Inset.Top, true, true)
	check("Inset.Bottom", s.Inset.Bottom, true, true)
	check("Size.Width", s.Size.Width, true, false)
	check("Size.Height", s.Size.Height, true, false)
	check("MinSize.Width", s.MinSize.Width, true, false)
	check("MinSize.Height", s.MinSize.Height, true, false)
	check("MaxSize.Width", s.MaxSize.Width, true, false)
	check("MaxSize.Height", s.MaxSize.Height, true, false)
	check("Margin.Left", s.Margin.Left, true, true)
	check("Margin.Right", s.Margin.Right, true, true)
	check("Margin.Top", s.Margin.Top, true, true)
	check("Margin.Bottom", s.Margin.Bottom, true, true)
	check("Padding.Left", s.Padding.Left, false, false)
	check("Padding.Right", s.Padding.Right, false, false)
	check("Padding.Top", s.Padding.Top, false, false)
	check("Padding.Bottom", s.Padding.Bottom, false, false)
	check("Border.Left", s.Border.Left, false, false)
	check("Border.Right", s.Border.Right, false, false)
	check("Border.Top", s.Border.Top, false, false)
	check("Border.Bottom", s.Border.Bottom, false, false)
	check("Gap.Width", s.Gap.Width, false, false)
	check("Gap.Height", s.Gap.Height, false, false)
	check("FlexBasis", s.FlexBasis, true, false)
	for _, fn := range [...]func() error{
		func() error { return s.GridRow.Start.validate("GridRow.Start") },
		func() error { return s.GridRow.End.validate("GridRow.End") },
		func() error { return s.GridColumn.Start.validate("GridColumn.Start") },
		func() error { return s.GridColumn.End.validate("GridColumn.End") },
		func() error { return s.GridTemplateRows.validate("GridTemplateRows") },
		func() error { return s.GridTemplateColumns.validate("GridTemplateColumns") },
		func() error { return s.GridAutoRows.validate("GridAutoRows") },
		func() error { return s.GridAutoColumns.validate("GridAutoColumns") },
	} {
		if err == nil {
			err = fn()
		}
	}
	return err
}

// valid reports whether d is an acceptable value for a property.
func (d Dimension) valid(allowAuto, allowNegative bool) bool {
	switch d.Kind {
	case DimAuto:
		return allowAuto
	case DimLength, DimPercent:
		v := float64(d.Value)
		return !math.IsNaN(v) && !math.IsInf(v, 0) && (allowNegative || v >= 0)
	}
	return false
}

// invalidError describes why d is not valid for the named property.
func (d Dimension) invalidError(name string, allowAuto, allowNegative bool) error {
	switch d.Kind {
	case DimAuto:
		return fmt.Errorf("%s is auto; it must be a length or percentage (build styles from DefaultStyle)", name)
	case DimLength, DimPercent:
		v := float64(d.Value)
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("%s is not finite (got %v)", name, d.Value)
		}
		return fmt.Errorf("%s is negative (got %v)", name, d.Value)
	}
	return fmt.Errorf("%s has invalid kind %d", name, d.Kind)
}

// validate reports whether the available space is usable.
func (a AvailableSpace) validate() error {
	switch a.Kind {
	case AvailableDefinite:
		v := float64(a.Value)
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("definite available space is not finite (got %v); use MaxContent for unbounded space", a.Value)
		}
	case AvailableMinContent, AvailableMaxContent:
	default:
		return fmt.Errorf("invalid available space kind %d", a.Kind)
	}
	return nil
}
