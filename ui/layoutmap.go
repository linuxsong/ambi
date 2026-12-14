package ui

import "github.com/linuxsong/ambi/internal/layout"

func toDim(l length) layout.Dimension {
	switch l.kind {
	case lenPx:
		return layout.Length(l.v)
	case lenPercent:
		return layout.Percent(l.v)
	}
	return layout.Auto()
}

func toAlignItems(a Align) layout.AlignItems {
	switch a {
	case Start:
		return layout.AlignItemsFlexStart
	case End:
		return layout.AlignItemsFlexEnd
	case Center:
		return layout.AlignItemsCenter
	case Stretch:
		return layout.AlignItemsStretch
	case Baseline:
		return layout.AlignItemsBaseline
	}
	return layout.AlignItemsNormal
}

func toAlignSelf(a Align) layout.AlignSelf {
	switch a {
	case Start:
		return layout.AlignSelfFlexStart
	case End:
		return layout.AlignSelfFlexEnd
	case Center:
		return layout.AlignSelfCenter
	case Stretch:
		return layout.AlignSelfStretch
	case Baseline:
		return layout.AlignSelfBaseline
	}
	return layout.AlignSelfAuto
}

func toAlignContent(a Align) layout.AlignContent {
	switch a {
	case Start:
		return layout.AlignContentFlexStart
	case End:
		return layout.AlignContentFlexEnd
	case Center:
		return layout.AlignContentCenter
	case Stretch:
		return layout.AlignContentStretch
	case SpaceBetween:
		return layout.AlignContentSpaceBetween
	case SpaceAround:
		return layout.AlignContentSpaceAround
	case SpaceEvenly:
		return layout.AlignContentSpaceEvenly
	}
	return layout.AlignContentNormal
}

func toOverflow(o overflowMode) layout.Overflow {
	switch o {
	case overflowHidden:
		return layout.OverflowHidden
	case overflowScroll:
		return layout.OverflowScroll
	}
	return layout.OverflowVisible
}

// toLayoutStyle converts the layout-relevant part of a Style.
func toLayoutStyle(s *Style, direction LayoutDirection) layout.Style {
	ls := layout.DefaultStyle()
	if direction == LayoutDirectionRightToLeft {
		ls.Direction = layout.DirectionRTL
	}
	if s.hidden {
		ls.Display = layout.DisplayNone
	} else if s.direction == dirGrid {
		ls.Display = layout.DisplayGrid
	}
	switch s.direction {
	case dirColumn:
		ls.FlexDirection = layout.FlexDirectionColumn
	case dirRowReverse:
		ls.FlexDirection = layout.FlexDirectionRowReverse
	case dirColumnReverse:
		ls.FlexDirection = layout.FlexDirectionColumnReverse
	}
	if s.wrap {
		ls.FlexWrap = layout.FlexWrapWrap
	}
	ls.Gap = layout.Size[layout.Dimension]{Width: layout.Length(s.gapX), Height: layout.Length(s.gapY)}
	ls.Padding = layout.Rect[layout.Dimension]{
		Top: layout.Length(s.padding[0]), Right: layout.Length(s.padding[1]),
		Bottom: layout.Length(s.padding[2]), Left: layout.Length(s.padding[3]),
	}
	ls.Margin = layout.Rect[layout.Dimension]{
		Top: layout.Length(s.margin[0]), Right: layout.Length(s.margin[1]),
		Bottom: layout.Length(s.margin[2]), Left: layout.Length(s.margin[3]),
	}
	if s.borderW != ([4]float32{}) {
		ls.Border = layout.Rect[layout.Dimension]{
			Top: layout.Length(s.borderW[0]), Right: layout.Length(s.borderW[1]),
			Bottom: layout.Length(s.borderW[2]), Left: layout.Length(s.borderW[3]),
		}
	}
	ls.Size = layout.Size[layout.Dimension]{Width: toDim(s.width), Height: toDim(s.height)}
	ls.MinSize = layout.Size[layout.Dimension]{Width: toDim(s.minW), Height: toDim(s.minH)}
	ls.MaxSize = layout.Size[layout.Dimension]{Width: toDim(s.maxW), Height: toDim(s.maxH)}
	ls.FlexGrow = s.grow
	if s.set[0]&sShrink != 0 {
		ls.FlexShrink = s.shrink
	}
	ls.FlexBasis = toDim(s.basis)
	ls.AlignItems = toAlignItems(s.alignItems)
	ls.AlignSelf = toAlignSelf(s.alignSelf)
	ls.AlignContent = toAlignContent(s.alignCont)
	ls.JustifyContent = layout.JustifyContent(toAlignContent(s.justify))
	if s.justify == Stretch && s.direction != dirGrid {
		ls.JustifyContent = layout.JustifyContentNormal
	}
	if s.set[1]&sGridBits != 0 {
		lv := s.layoutRareValues()
		ls.GridTemplateColumns = lv.gridColumns
		ls.GridTemplateRows = lv.gridRows
		ls.GridAutoRows = lv.gridAutoRows
		ls.GridAutoColumns = lv.gridAutoColumns
		ls.GridAutoFlow = layout.GridAutoFlow(lv.gridAutoFlow)
		ls.JustifyItems = toAlignItems(lv.justifyItems)
		ls.JustifySelf = toAlignSelf(lv.justifySelf)
		if lv.gridColumn > 0 {
			ls.GridColumn.Start = layout.GridPlacementLine(lv.gridColumn)
		} else if lv.gridColumn < 0 {
			ls.GridColumn.Start = layout.GridPlacementLine(0) // fails layout validation
		}
		if lv.gridColumnSpan > 0 {
			ls.GridColumn.End = layout.GridPlacementSpan(uint16(lv.gridColumnSpan))
		} else if lv.gridColumnSpan < 0 {
			ls.GridColumn.End = layout.GridPlacementSpan(0) // fails layout validation
		}
		if lv.gridRow > 0 {
			ls.GridRow.Start = layout.GridPlacementLine(lv.gridRow)
		} else if lv.gridRow < 0 {
			ls.GridRow.Start = layout.GridPlacementLine(0) // fails layout validation
		}
		if lv.gridRowSpan > 0 {
			ls.GridRow.End = layout.GridPlacementSpan(uint16(lv.gridRowSpan))
		} else if lv.gridRowSpan < 0 {
			ls.GridRow.End = layout.GridPlacementSpan(0) // fails layout validation
		}
	}
	if s.absolute {
		ls.Position = layout.PositionAbsolute
	}
	ls.Inset = layout.Rect[layout.Dimension]{
		Top: toDim(s.inset[0]), Right: toDim(s.inset[1]), Bottom: toDim(s.inset[2]), Left: toDim(s.inset[3]),
	}
	ls.Overflow = layout.Point[layout.Overflow]{X: toOverflow(s.overflowX), Y: toOverflow(s.overflowY)}
	return ls
}
