package core

// Align is used for align-items, align-self, align-content, justify-content, and text alignment.
type Align uint8

const (
	_ Align = iota // unset
	// Start aligns to the start edge.
	Start
	// End aligns to the end edge.
	End
	// Center aligns to the center.
	Center
	// Stretch fills the cross axis.
	Stretch
	// Baseline aligns flex or grid items along their text baseline.
	Baseline
	// SpaceBetween distributes items evenly with edge items flush to the ends.
	SpaceBetween
	// SpaceAround distributes items with equal space around each item.
	SpaceAround
	// SpaceEvenly distributes items with equal spacing everywhere.
	SpaceEvenly
)

// Weight is a CSS numeric font weight.
type Weight uint16

// Common font weights.
const (
	Thin       Weight = 100
	ExtraLight Weight = 200
	Light      Weight = 300
	Regular    Weight = 400
	Medium     Weight = 500
	Semibold   Weight = 600
	Bold       Weight = 700
	ExtraBold  Weight = 800
	Heavy      Weight = 900
)

// OverflowWrap controls whether an otherwise unbreakable word wraps when overflowing the line width.
type OverflowWrap uint8

const (
	// OverflowWrapNormal breaks lines only at normal break opportunities.
	OverflowWrapNormal OverflowWrap = iota
	// OverflowWrapAnywhere breaks overflowing words at grapheme boundaries and counts those splits in min-content width.
	OverflowWrapAnywhere
	// OverflowWrapBreakWord breaks overflowing words at grapheme boundaries while keeping words whole in min-content width.
	OverflowWrapBreakWord
)

// TextRole identifies a semantic typographic role resolved from Theme.
type TextRole uint8

const (
	// TextRoleInherit inherits typography from the parent or clears a lower-layer TextRole declaration.
	TextRoleInherit TextRole = iota
	// TextRoleDisplay is for hero headlines and large numeric metrics.
	TextRoleDisplay
	// TextRoleTitleLarge is for prominent page headers.
	TextRoleTitleLarge
	// TextRoleTitle is for dialog, sheet, and panel titles.
	TextRoleTitle
	// TextRoleHeadline is for card, empty-state, and section titles.
	TextRoleHeadline
	// TextRoleBodyStrong is for emphasized body text and form labels.
	TextRoleBodyStrong
	// TextRoleBody is for standard running text and controls.
	TextRoleBody
	// TextRoleCaption is for table headers, tooltips, helper notes, and metadata.
	TextRoleCaption
)

// Elevation describes the semantic visual depth of a surface above its backdrop.
type Elevation uint8

const (
	// ElevationNone clears any inherited or default elevation.
	ElevationNone Elevation = iota
	// ElevationRaised is for subtle raised cards and interactive surfaces.
	ElevationRaised
	// ElevationFloating is for anchored popovers, menus, selects, and toasts.
	ElevationFloating
	// ElevationModal is for top-level dialogs and edge sheets.
	ElevationModal
)

// ControlSize selects the density tier for controls via App.SetControlSize,
// WithControlSize, and (*Cx).ControlSize.
type ControlSize uint8

const (
	// ControlSizeInherit inherits the enclosing scope's density (App default resolves to ControlSizeRegular).
	ControlSizeInherit ControlSize = iota
	// ControlSizeCompact uses denser dimensions for toolbars and inspectors.
	ControlSizeCompact
	// ControlSizeRegular uses the standard Theme control dimensions.
	ControlSizeRegular
	// ControlSizeLarge uses roomier dimensions for prominent forms and touch UIs.
	ControlSizeLarge
)

// Cursor is a pointer shape shown while hovering an element.
type Cursor uint8

// Standard pointer shapes.
const (
	CursorDefault Cursor = iota
	CursorPointer
	CursorText
	CursorResizeEW
	CursorResizeNS
	CursorGrab
	CursorGrabbing
)

// UnderlineStyle is the line style drawn under text.
type UnderlineStyle uint8

// Text underline styles.
const (
	UnderlineNone UnderlineStyle = iota
	UnderlineSolid
	UnderlineDotted
	UnderlineDashed
	UnderlineWavy
)

// LayoutDirection controls the inline writing direction of horizontal UI layout.
type LayoutDirection uint8

const (
	// LayoutDirectionAutomatic inherits the enclosing direction; at the App root
	// it follows the effective Locale's preferred language direction.
	LayoutDirectionAutomatic LayoutDirection = iota
	// LayoutDirectionLeftToRight places the start edge on the left.
	LayoutDirectionLeftToRight
	// LayoutDirectionRightToLeft places the start edge on the right.
	LayoutDirectionRightToLeft
)

// ScrollbarVisibility controls whether a scroll container draws the scrollbar of an axis.
type ScrollbarVisibility uint8

const (
	// ScrollbarVisibilityAutomatic follows the system preference.
	ScrollbarVisibilityAutomatic ScrollbarVisibility = iota
	// ScrollbarVisibilityHidden draws no scrollbar while keeping scrolling functional.
	ScrollbarVisibilityHidden
	// ScrollbarVisibilityVisible keeps an overflowing axis's scrollbar visible.
	ScrollbarVisibilityVisible
)

// BoxShadow describes a CSS box-shadow value using the unified Color type.
type BoxShadow struct {
	Offset       Point
	Blur, Spread float32
	Color        Color
}

const maxShadowMetric float32 = 1e6

func clampShadowSigned(v float32) float32 {
	v = normFiniteZero(v)
	if v > maxShadowMetric {
		return maxShadowMetric
	}
	if v < -maxShadowMetric {
		return -maxShadowMetric
	}
	return v
}

func sanitizeBoxShadow(sh BoxShadow) BoxShadow {
	sh.Offset.X = clampShadowSigned(sh.Offset.X)
	sh.Offset.Y = clampShadowSigned(sh.Offset.Y)
	if !isFinite(sh.Blur) || sh.Blur <= 0 {
		sh.Blur = 0
	} else if sh.Blur > maxShadowMetric {
		sh.Blur = maxShadowMetric
	}
	sh.Spread = clampShadowSigned(sh.Spread)
	sh.Color = sanitizeColor(sh.Color)
	return sh
}
