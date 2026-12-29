package corebridge

import (
	"image"
	"time"
)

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

// WindowState encoding values for HeadlessConfig.State and SetWindowState.
const (
	WindowStateNormal     uint8 = 0
	WindowStateMaximized  uint8 = 1
	WindowStateFullScreen uint8 = 2
	WindowStateMinimized  uint8 = 3
)

// EdgeInsets is a pure-value four-edge inset descriptor in logical pixels.
type EdgeInsets struct {
	Top, Right, Bottom, Left float32
}

// WindowInsets is a pure-value pair of display safe area and keyboard insets.
type WindowInsets struct {
	SafeArea EdgeInsets
	Keyboard EdgeInsets
}

// PointerPhase encoding values for PointerInput.Phase. Value 0 is invalid.
const (
	PointerPhaseMove   uint8 = 1
	PointerPhaseDown   uint8 = 2
	PointerPhaseUp     uint8 = 3
	PointerPhaseEnter  uint8 = 4
	PointerPhaseLeave  uint8 = 5
	PointerPhaseCancel uint8 = 6
)

// PointerType encoding values for PointerInput.Type. Value 0 is invalid.
const (
	PointerTypeMouse uint8 = 1
	PointerTypeTouch uint8 = 2
	PointerTypePen   uint8 = 3
)

// PointerButton encoding values for PointerInput.Button.
const (
	PointerButtonNone      uint8 = 0
	PointerButtonPrimary   uint8 = 1
	PointerButtonSecondary uint8 = 2
	PointerButtonMiddle    uint8 = 3
	PointerButtonBack      uint8 = 4
	PointerButtonForward   uint8 = 5
)

// PointerButtons bitmask values for PointerInput.Buttons.
const (
	PointerButtonsNone      uint8 = 0
	PointerButtonsPrimary   uint8 = 1 << 0
	PointerButtonsSecondary uint8 = 1 << 1
	PointerButtonsMiddle    uint8 = 1 << 2
	PointerButtonsBack      uint8 = 1 << 3
	PointerButtonsForward   uint8 = 1 << 4
)

// Modifier bitmask values for PointerInput.Modifiers.
const (
	ModifierNone    uint8 = 0
	ModifierShift   uint8 = 1 << 0
	ModifierControl uint8 = 1 << 1
	ModifierAlt     uint8 = 1 << 2
	ModifierCommand uint8 = 1 << 3
)

// PointerInput carries pure-value unified pointer input from dev drivers to core.
type PointerInput struct {
	Phase     uint8
	Type      uint8
	Primary   bool
	Button    uint8
	Buttons   uint8
	Eraser    bool
	Modifiers uint8
	PointerID int
	Clicks    int
	PositionX float32
	PositionY float32
	Pressure  float32
	TiltX     float32
	TiltY     float32
	Twist     float32
	ContactW  float32
	ContactH  float32
}

// KeyInput carries pure-value keyboard input from dev drivers to core.
type KeyInput struct {
	Key       string
	Text      string
	Modifiers uint8
	Repeat    bool
}

// WheelInput carries pure-value wheel input from dev drivers to core.
type WheelInput struct {
	PositionX, PositionY float32
	DeltaX, DeltaY       float32
	Modifiers            uint8
}

// InspectScroll holds read-only scroll metrics for node inspection.
type InspectScroll struct {
	OffsetX, OffsetY              float32
	MinX, MinY, MaxX, MaxY        float32
	ViewportWidth, ViewportHeight float32
	ContentWidth, ContentHeight   float32
}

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
	Focusable   bool
	Focused     bool
	Bounds      Rect
	ClipRect    Rect
	VisibleRect Rect
	Style       InspectStyle
	Text        *InspectText
	Scroll      *InspectScroll
	ChildCount  int
}

// TriState encoding values for AccessibilityNode.Checked.
const (
	TriStateUnset uint8 = 0
	TriStateFalse uint8 = 1
	TriStateTrue  uint8 = 2
	TriStateMixed uint8 = 3
)

// PopupKind encoding values for AccessibilityNode.HasPopup.
const (
	PopupNone    uint8 = 0
	PopupMenu    uint8 = 1
	PopupListbox uint8 = 2
	PopupDialog  uint8 = 3
)

// SortDirection encoding values for AccessibilityNode.SortDirection.
const (
	SortNone       uint8 = 0
	SortAscending  uint8 = 1
	SortDescending uint8 = 2
)

// LivePoliteness encoding values for AccessibilityNode.Live and Announcement.Politeness.
const (
	LiveUnset     uint8 = 0
	LiveOff       uint8 = 1
	LivePolite    uint8 = 2
	LiveAssertive uint8 = 3
)

// SemanticOrientation encoding values for AccessibilityNode.Orientation.
const (
	OrientationUnset      uint8 = 0
	OrientationHorizontal uint8 = 1
	OrientationVertical   uint8 = 2
)

// AccessibilityNode is a pure-value stdlib-only bridge mirror of platform.AXNode.
type AccessibilityNode struct {
	ID                      string
	Role                    string
	Label                   string
	Value                   string
	ValueText               string
	Min, Max                *float64
	Bounds                  Rect
	ShiftX, ShiftY          float32
	Scroller                bool
	Checked                 uint8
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
	Orientation             uint8
	SortDirection           uint8
	Editable                bool
	Multiline               bool
	HighlightableSuggestion bool
	Live                    uint8
	LiveAtomic              bool
	ActiveDescendantID      string
	LabelledBy              []string
	DescribedBy             []string
	Expanded                *bool
	HasPopup                uint8
	Level                   int
	Index, Count            *int
	GridView                bool
	Multiselectable         bool
	RowCount, ColumnCount   *int
	RowIndex, ColumnIndex   *int
	Actions                 []string
	Children                []*AccessibilityNode
}

// Announcement is a pure-value bridge mirror of an imperative accessibility announcement.
type Announcement struct {
	Text       string
	Politeness uint8
}

// ClipboardFileDTO is a pure-value stdlib bridge mirror of a clipboard file
// entry. Local files populate Path; virtual files leave Path empty and carry
// Name, MIMEType, and Data.
type ClipboardFileDTO struct {
	Path     string
	Name     string
	MIMEType string
	Data     []byte
}

// ClipboardDataDTO is a pure-value stdlib bridge mirror of a multi-format
// clipboard payload.
type ClipboardDataDTO struct {
	Text      string
	HasText   bool
	HTML      string
	Image     image.Image
	URLs      []string
	Files     []ClipboardFileDTO
	Custom    map[string][]byte
	Sensitive bool
}

// AppIdentityDTO carries an immutable application identity across the internal
// headless bridge seam.
type AppIdentityDTO struct {
	ID      string
	Name    string
	Version string
}

// SecondInstancePayload carries forwarded arguments and activation metadata
// from a secondary application instance (1:1 mirror of singleinstance.ForwardPayload).
type SecondInstancePayload struct {
	Arguments        []string
	WorkingDirectory string
	URL              string
	ActivationToken  string
}

// NotificationActionDTO is a pure-value bridge mirror of a notification action.
type NotificationActionDTO struct {
	ID                   string
	Label                string
	TextInputPlaceholder string
	Destructive          bool
}

// NotificationDTO is a pure-value bridge mirror of an active headless notification.
type NotificationDTO struct {
	ID           string
	Title        string
	Body         string
	Subtitle     string
	Group        string
	Urgency      uint8
	Presentation uint8
	Silent       bool
	Sound        string
	Icon         image.Image
	Actions      []NotificationActionDTO
}

// NotificationResponseDTO is a pure-value bridge mirror of a notification interaction.
type NotificationResponseDTO struct {
	ID        string
	ActionID  string
	InputText string
	Dismissed bool
}

// OpenedTargetDTO is a pure-value bridge mirror of an outbound shell or share
// request recorded in headless mode (strictly 4 fields, no Anchor).
type OpenedTargetDTO struct {
	Kind string
	URL  string
	Path string
	Data ClipboardDataDTO
}

// ActivationEventDTO is a pure-value bridge mirror of an inbound activation event.
type ActivationEventDTO struct {
	Kind              uint8
	HasVisibleWindows bool
	Files             []any
	URL               string
	Notification      *NotificationResponseDTO
	ShortcutID        string
	Arguments         []string
	WorkingDirectory  string
	ActivationToken   string
}

// Appearance encoding values for SystemPreferencesDTO.Appearance.
const (
	AppearanceLight uint8 = 0
	AppearanceDark  uint8 = 1
)

// HourCycle encoding values for LocaleDTO.HourCycle.
const (
	HourCycleDefault uint8 = 0
	HourCycle12      uint8 = 1
	HourCycle24      uint8 = 2
)

// NumberGroupingKind encoding values for NumberGroupingDTO.Kind.
const (
	NumberGroupingUnset    uint8 = 0
	NumberGroupingDisabled uint8 = 1
	NumberGroupingPattern  uint8 = 2
)

// SystemPreferencesDTO is a pure-value bridge mirror of core.SystemPreferences.
type SystemPreferencesDTO struct {
	Appearance          uint8
	AccentRGBA          [4]float32
	HasAccentColor      bool
	ReducedMotion       bool
	ReducedTransparency bool
	HighContrast        bool
	ForcedColors        bool
	BoldText            bool
	TextScale           float32
	DoubleClickInterval time.Duration
	DragThreshold       float32
	CaretBlinkInterval  time.Duration
	FullKeyboardAccess  bool
	ScreenReaderActive  bool
}

// NumberGroupingDTO is a pure-value bridge mirror of platform.NumberGrouping.
type NumberGroupingDTO struct {
	Kind       uint8
	Sizes      [8]uint8
	Count      uint8
	RepeatLast bool
}

// LocaleDTO is a lossless pure-value bridge mirror of core.Locale, including
// its unexported regional pairing and OS digit-grouping metadata.
type LocaleDTO struct {
	Languages            []string
	RegionalFormat       string
	FirstWeekday         *time.Weekday
	HourCycle            uint8
	DecimalSeparator     string
	GroupingSeparator    string
	SourceRegionalFormat string
	NumberFormatRegion   string
	HasNumberSource      bool
	NumberGrouping       NumberGroupingDTO
}
