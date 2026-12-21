package corebridge

import "time"

// Rect is a pure-value rectangle in logical coordinates.
type Rect struct {
	X, Y, Width, Height float32
}

// Point is a pure-value coordinate pair in logical coordinates.
type Point struct {
	X, Y float32
}

// Size is a pure-value extent in logical coordinates.
type Size struct {
	Width, Height float32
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

// Announcement mirrors a single live-region accessibility announcement.
type Announcement struct {
	Text       string
	Politeness uint8
}

// PointerEvent is a pure-value mirror of ADR-085 unified pointer events.
type PointerEvent struct {
	Kind        uint8
	PointerID   int64
	PointerType uint8
	X           float32
	Y           float32
	LocalX      float32
	LocalY      float32
	Button      uint8
	Buttons     uint8
	Modifiers   uint8
	ClickCount  int
	DeltaX      float32
	DeltaY      float32
	Timestamp   time.Duration
}

// AXNodeSnapshot is a read-only pure-value mirror of internal/platform.AXNode
// so ambi/core and ambi/dev can expose accessibility trees without leaking
// internal/platform types.
//
// Bounds mirrors platform.AXNode.{X, Y, W, H}.
type AXNodeSnapshot struct {
	ID                      string
	Role                    string
	Label                   string
	Value                   string
	ValueText               string
	Min, Max                *float64
	Bounds                  Rect
	ShiftX                  float32
	ShiftY                  float32
	Scroller                bool
	Checked                 int8
	Disabled                bool
	ReadOnly                bool
	Focused                 bool
	Selected                bool
	Secure                  bool
	Description             string
	Modal                   bool
	Busy                    bool
	Placeholder             string
	Required                bool
	Invalid                 bool
	Orientation             string
	SortDirection           string
	Editable                bool
	Multiline               bool
	HighlightableSuggestion bool
	Live                    string
	LiveAtomic              bool
	ActiveDescendantID      string
	Expanded                *bool
	HasPopup                string
	Level                   int
	Index                   *int
	Count                   *int
	GridView                bool
	Multiselectable         bool
	RowCount                *int
	ColumnCount             *int
	RowIndex                *int
	ColumnIndex             *int
	Actions                 []string
	Children                []AXNodeSnapshot
}

// InspectStyle holds resolved pure-value visual box style fields for node
// inspection.
type InspectStyle struct {
	Background       ColorRGBA
	BorderColor      ColorRGBA
	BorderWidth      float32
	CornerRadii      [4]float32
	Opacity          float32
	EffectiveOpacity float32
	Overflow         uint8
	Direction        uint8
	Gap              float32
	Flex             float32
	Elevation        float32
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

// InspectScroll holds read-only scroll container geometry and flags for node
// inspection.
type InspectScroll struct {
	Offset        Point
	Min           Point
	Max           Point
	Viewport      Size
	ContentSize   Size
	PlainScroller bool
	StickBottom   bool
	CanScrollX    bool
	CanScrollY    bool
}

// InspectInfo is the 5-dimensional read-only inspection snapshot for a node,
// decoupled from internal RenderNode storage.
type InspectInfo struct {
	NodeID      uint64
	ExplicitID  string
	Key         string
	Path        string
	Role        uint16
	Hidden      bool
	Disabled    bool
	Private     bool
	Bounds      Rect
	ClipRect    Rect
	VisibleRect Rect
	Style       InspectStyle
	Text        *InspectText
	Scroll      *InspectScroll
	ChildCount  int
}
