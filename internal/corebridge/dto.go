package corebridge

// Overflow encoding values for InspectStyle.OverflowX and InspectStyle.OverflowY.
// This 3-value contract intentionally differs from the 4-value
// internal/layout.Overflow enum (which includes OverflowClip); ambi/core must
// map explicitly and must never perform a raw integer cast.
const (
	OverflowVisible uint8 = 0
	OverflowHidden  uint8 = 1
	OverflowScroll  uint8 = 2
)

// Direction encoding values for InspectStyle.Direction.
const (
	DirectionRow           uint8 = 0
	DirectionColumn        uint8 = 1
	DirectionRowReverse    uint8 = 2
	DirectionColumnReverse uint8 = 3
	DirectionGrid          uint8 = 4
)

// LayoutDirection encoding values for HeadlessConfig.Direction.
const (
	LayoutDirectionAutomatic   uint8 = 0
	LayoutDirectionLeftToRight uint8 = 1
	LayoutDirectionRightToLeft uint8 = 2
)

// Rect is a pure-value rectangle in logical coordinates.
type Rect struct {
	X, Y, Width, Height float32
}

// ColorRGBA is a pure-value straight-alpha RGBA color.
type ColorRGBA struct {
	R, G, B, A float32
}

// FrameCounters records monotonic frame pipeline counters for headless tests.
type FrameCounters struct {
	Renders            uint64
	Layouts            uint64
	Paints             uint64
	PathRasterizations uint64
}

// InspectStyle holds resolved pure-value visual box style fields for node
// inspection.
//
// Field encodings and corner orders:
//   - BorderWidths: top, right, bottom, left
//   - CornerRadii: top-left, top-right, bottom-right, bottom-left
//   - OverflowX, OverflowY: OverflowVisible (0), OverflowHidden (1), OverflowScroll (2)
//   - Direction: DirectionRow (0), DirectionColumn (1), DirectionRowReverse (2),
//     DirectionColumnReverse (3), DirectionGrid (4)
//   - Elevation: 0=None, 1=Raised, 2=Floating, 3=Modal
//   - Cursor: 0=Default, 1=Pointer, 2=Text, 3=ResizeEW, 4=ResizeNS, 5=Grab, 6=Grabbing
type InspectStyle struct {
	Background       ColorRGBA
	BorderColor      ColorRGBA
	BorderWidths     [4]float32
	CornerRadii      [4]float32
	Opacity          float32
	EffectiveOpacity float32
	OverflowX        uint8
	OverflowY        uint8
	Direction        uint8
	GapX             float32
	GapY             float32
	FlexGrow         float32
	FlexShrink       float32
	Elevation        uint8
	Cursor           uint8
}

// InspectText holds read-only text metrics and redacted content for node
// inspection. Content is always empty with Redacted set to true for secure
// password fields.
type InspectText struct {
	Content    string
	Redacted   bool
	Lines      int
	LineHeight float32
	FontSize   float32
	Truncated  bool
}

// InspectInfo is the 5-dimensional read-only inspection snapshot for a node,
// decoupled from internal RenderNode storage.
type InspectInfo struct {
	NodeID      uint64
	ExplicitID  string
	Key         string
	Path        string
	Role        string
	Hidden      bool
	Disabled    bool
	Private     bool
	Bounds      Rect
	ClipRect    Rect
	VisibleRect Rect
	Style       InspectStyle
	Text        *InspectText
	ChildCount  int
}
