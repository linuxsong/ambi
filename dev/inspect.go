package dev

import (
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/corebridge"
)

// Overflow describes the resolved overflow clipping or scrolling mode of a node.
type Overflow uint8

const (
	// OverflowVisible renders overflowing content without clipping.
	OverflowVisible Overflow = iota
	// OverflowHidden clips overflowing content without enabling scrolling.
	OverflowHidden
	// OverflowScroll clips overflowing content and enables scrolling.
	OverflowScroll
)

// Direction describes the resolved layout flow direction of a container node.
type Direction uint8

const (
	// DirectionRow lays out children horizontally in reading order.
	DirectionRow Direction = iota
	// DirectionColumn lays out children vertically top-to-bottom.
	DirectionColumn
	// DirectionRowReverse lays out children horizontally in reverse order.
	DirectionRowReverse
	// DirectionColumnReverse lays out children vertically bottom-to-top.
	DirectionColumnReverse
	// DirectionGrid lays out children using CSS Grid rules.
	DirectionGrid
)

// InspectStyle holds resolved read-only visual style properties for a node.
type InspectStyle struct {
	Background       core.ResolvedColor
	BorderColor      core.ResolvedColor
	BorderWidths     [4]float32 // top, right, bottom, left
	CornerRadii      [4]float32 // top-left, top-right, bottom-right, bottom-left
	Opacity          float32
	EffectiveOpacity float32
	OverflowX        Overflow
	OverflowY        Overflow
	Direction        Direction
	GapX             float32
	GapY             float32
	FlexGrow         float32
	FlexShrink       float32
	Elevation        core.Elevation
	Cursor           core.Cursor
}

// InspectText holds read-only text metrics and content for a text node.
// Content is always empty with Redacted set to true for secure password fields.
type InspectText struct {
	Content    string
	Redacted   bool
	Lines      int
	LineHeight float32
	FontSize   float32
	Truncated  bool
}

// InspectScroll holds read-only scroll state for a scroll container node.
type InspectScroll struct {
	Offset      core.Point
	Min         core.Point
	Max         core.Point
	Viewport    core.Size
	ContentSize core.Size
}

// InspectInfo is the 5-dimensional read-only inspection snapshot for a node.
type InspectInfo struct {
	NodeID      core.NodeID
	ExplicitID  string
	Key         string
	Path        string
	Role        core.SemanticRole
	Hidden      bool
	Disabled    bool
	Private     bool
	Focusable   bool
	Focused     bool
	Bounds      core.Rect
	ClipRect    core.Rect
	VisibleRect core.Rect
	Style       InspectStyle
	Text        *InspectText
	Scroll      *InspectScroll
	ChildCount  int
}

// Inspect looks up a node by explicit ID (or disambiguated ID when
// WithAllowDuplicateIDs is enabled) and returns its read-only snapshot.
func Inspect(h *Headless, id string) (InspectInfo, error) {
	if h.isNil() {
		return InspectInfo{}, errNilHeadless
	}
	info, err := h.handle.Inspect(id)
	if err != nil {
		return InspectInfo{}, err
	}
	return fromBridgeInspectInfo(info), nil
}

// InspectPath looks up a node by canonical path and returns its read-only
// snapshot.
func InspectPath(h *Headless, path string) (InspectInfo, error) {
	if h.isNil() {
		return InspectInfo{}, errNilHeadless
	}
	info, err := h.handle.InspectPath(path)
	if err != nil {
		return InspectInfo{}, err
	}
	return fromBridgeInspectInfo(info), nil
}

func fromBridgeInspectInfo(info corebridge.InspectInfo) InspectInfo {
	return InspectInfo{
		NodeID:      core.NodeID(info.NodeID),
		ExplicitID:  info.ExplicitID,
		Key:         info.Key,
		Path:        info.Path,
		Role:        core.SemanticRole(info.Role),
		Hidden:      info.Hidden,
		Disabled:    info.Disabled,
		Private:     info.Private,
		Focusable:   info.Focusable,
		Focused:     info.Focused,
		Bounds:      fromBridgeRect(info.Bounds),
		ClipRect:    fromBridgeRect(info.ClipRect),
		VisibleRect: fromBridgeRect(info.VisibleRect),
		Style:       fromBridgeInspectStyle(info.Style),
		Text:        fromBridgeInspectText(info.Text),
		Scroll:      fromBridgeInspectScroll(info.Scroll),
		ChildCount:  info.ChildCount,
	}
}

func fromBridgeInspectStyle(s corebridge.InspectStyle) InspectStyle {
	return InspectStyle{
		Background:       fromBridgeColor(s.Background),
		BorderColor:      fromBridgeColor(s.BorderColor),
		BorderWidths:     s.BorderWidths,
		CornerRadii:      s.CornerRadii,
		Opacity:          s.Opacity,
		EffectiveOpacity: s.EffectiveOpacity,
		OverflowX:        mapOverflow(s.OverflowX),
		OverflowY:        mapOverflow(s.OverflowY),
		Direction:        mapDirection(s.Direction),
		GapX:             s.GapX,
		GapY:             s.GapY,
		FlexGrow:         s.FlexGrow,
		FlexShrink:       s.FlexShrink,
		Elevation:        mapElevation(s.Elevation),
		Cursor:           mapCursor(s.Cursor),
	}
}

func fromBridgeInspectText(t *corebridge.InspectText) *InspectText {
	if t == nil {
		return nil
	}
	return &InspectText{
		Content:    t.Content,
		Redacted:   t.Redacted,
		Lines:      t.Lines,
		LineHeight: t.LineHeight,
		FontSize:   t.FontSize,
		Truncated:  t.Truncated,
	}
}

func fromBridgeInspectScroll(s *corebridge.InspectScroll) *InspectScroll {
	if s == nil {
		return nil
	}
	return &InspectScroll{
		Offset:      core.Point{X: s.OffsetX, Y: s.OffsetY},
		Min:         core.Point{X: s.MinX, Y: s.MinY},
		Max:         core.Point{X: s.MaxX, Y: s.MaxY},
		Viewport:    core.Size{Width: s.ViewportWidth, Height: s.ViewportHeight},
		ContentSize: core.Size{Width: s.ContentWidth, Height: s.ContentHeight},
	}
}

func fromBridgeRect(r corebridge.Rect) core.Rect {
	return core.Rect{X: r.X, Y: r.Y, Width: r.Width, Height: r.Height}
}

func fromBridgeColor(c corebridge.ColorRGBA) core.ResolvedColor {
	return core.ResolvedColor{R: c.R, G: c.G, B: c.B, A: c.A}
}

func mapOverflow(v uint8) Overflow {
	switch v {
	case corebridge.OverflowHidden:
		return OverflowHidden
	case corebridge.OverflowScroll:
		return OverflowScroll
	default:
		return OverflowVisible
	}
}

func mapDirection(v uint8) Direction {
	switch v {
	case corebridge.DirectionColumn:
		return DirectionColumn
	case corebridge.DirectionRowReverse:
		return DirectionRowReverse
	case corebridge.DirectionColumnReverse:
		return DirectionColumnReverse
	case corebridge.DirectionGrid:
		return DirectionGrid
	default:
		return DirectionRow
	}
}

func mapElevation(v uint8) core.Elevation {
	switch v {
	case 1:
		return core.ElevationRaised
	case 2:
		return core.ElevationFloating
	case 3:
		return core.ElevationModal
	default:
		return core.ElevationNone
	}
}

func mapCursor(v uint8) core.Cursor {
	switch v {
	case 1:
		return core.CursorPointer
	case 2:
		return core.CursorText
	case 3:
		return core.CursorResizeEW
	case 4:
		return core.CursorResizeNS
	case 5:
		return core.CursorGrab
	case 6:
		return core.CursorGrabbing
	default:
		return core.CursorDefault
	}
}
