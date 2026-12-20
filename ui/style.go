package ui

// Style setters below are the single source of truth for the chained style
// API. `go generate` copies every exported *Style method that returns *Style
// onto each element type (see internal/gen/stylegen), so Div, Text and the
// controls share identical names and semantics.

//go:generate go run ../internal/gen/stylegen -out style_gen.go

import (
	"math"
	"time"
	"unique"

	"github.com/linuxsong/ambi/internal/layout"
)

// Align is used for align-items, align-self, align-content,
// justify-content and text alignment.
type Align uint8

// Alignment values, as in CSS. Stretch and Baseline are for the align-*
// properties; SpaceBetween, SpaceAround and SpaceEvenly for
// justify-content and align-content; TextAlign uses Start, Center and End.
const (
	alignUnset Align = iota
	Start
	End
	Center
	Stretch
	Baseline
	SpaceBetween
	SpaceAround
	SpaceEvenly
)

// Weight is a font weight (CSS numeric scale).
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

// OverflowWrap controls whether an otherwise unbreakable word wraps when it
// overflows the line width.
type OverflowWrap uint8

const (
	// OverflowWrapNormal breaks lines only at normal break opportunities; long
	// words overflow.
	OverflowWrapNormal OverflowWrap = iota
	// OverflowWrapAnywhere breaks an overflowing word at grapheme boundaries
	// and counts those splits when computing min-content width.
	OverflowWrapAnywhere
	// OverflowWrapBreakWord breaks an overflowing word at grapheme boundaries,
	// while keeping words whole when computing min-content width.
	OverflowWrapBreakWord
)

// TextRole identifies a semantic typographic role resolved from Theme.
type TextRole uint8

const (
	// TextRoleInherit inherits typography from the parent element or clears
	// a lower-layer TextRole declaration.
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
	// ElevationNone clears any inherited or default elevation (equivalent to flat).
	ElevationNone Elevation = iota
	// ElevationRaised is for subtle raised cards and interactive surfaces.
	ElevationRaised
	// ElevationFloating is for anchored popovers, menus, selects, and toasts.
	ElevationFloating
	// ElevationModal is for top-level dialogs and edge sheets. It expresses visual
	// surface depth only and does not affect platform z-order or input modality.
	ElevationModal
)

// ControlSize selects the local density tier for controls within a subtree.
// ControlSizeInherit inherits the enclosing density; the window root resolves
// to ControlSizeRegular.
type ControlSize uint8

const (
	// ControlSizeInherit inherits the enclosing ancestor's density (default).
	ControlSizeInherit ControlSize = iota
	// ControlSizeCompact uses a denser height, padding, and font size for toolbars,
	// inspectors, and compact panels.
	ControlSizeCompact
	// ControlSizeRegular uses the standard Theme control dimensions.
	ControlSizeRegular
	// ControlSizeLarge uses a taller height, roomier padding, and slightly larger
	// font size for prominent forms and touch-oriented views.
	ControlSizeLarge
)

// Cursor is a pointer shape shown while hovering an element.
type Cursor uint8

// Pointer shapes. CursorResizeEW and CursorResizeNS are horizontal and
// vertical resize arrows, for splitters. CursorGrab and CursorGrabbing are
// an open and a closed hand, for panning: set CursorGrab and switch to
// CursorGrabbing in ActiveStyle. X11 has no hand cursors in its cursor
// font and shows a pointing hand and a four-way arrow instead.
const (
	CursorDefault Cursor = iota
	CursorPointer
	CursorText
	CursorResizeEW
	CursorResizeNS
	CursorGrab
	CursorGrabbing
)

// UnderlineStyle is the line drawn under text.
type UnderlineStyle uint8

// Styles for text underlines.
const (
	UnderlineNone UnderlineStyle = iota
	UnderlineSolid
	UnderlineDotted
	UnderlineDashed
)

type lengthKind uint8

const (
	lenAuto lengthKind = iota
	lenPx
	lenPercent
)

type length struct {
	kind lengthKind
	v    float32
}

func px(v float32) length      { return length{lenPx, v} }
func percent(v float32) length { return length{lenPercent, v} }

type flexDirection uint8

const (
	dirRow flexDirection = iota
	dirColumn
	dirRowReverse
	dirColumnReverse
	dirGrid
)

type overflowMode uint8

const (
	overflowVisible overflowMode = iota
	overflowHidden
	overflowScroll
)

// ScrollbarVisibility controls whether a scroll container draws the
// scrollbar of an axis. It never changes whether or how far the axis
// scrolls, nor the layout: scrollbars are drawn over the content.
type ScrollbarVisibility uint8

const (
	// ScrollbarVisibilityAutomatic follows the system preference: always
	// visible, or shown while scrolling and hidden when idle.
	ScrollbarVisibilityAutomatic ScrollbarVisibility = iota
	// ScrollbarVisibilityHidden draws no scrollbar. The content still
	// scrolls by wheel, keyboard, code, Agents and assistive technologies.
	ScrollbarVisibilityHidden
	// ScrollbarVisibilityVisible keeps an overflowing axis's scrollbar
	// visible even when the system hides idle scrollbars. Use it only
	// where a permanent position cue matters: it overrides the user's
	// system preference.
	ScrollbarVisibilityVisible
)

const (
	scrollbarVisibilityYMask = 3 << (2 * scrollbarVertical)
	scrollbarVisibilityXMask = 3 << (2 * scrollbarHorizontal)
)

// Bits of Style.set[0]; one per independently overridable hot property.
// Keep paintCompatible allowlist, paintBindingAllowed and motionBits in set[0]
// so fast paths inspect one word and virtualized rows with set[1] == 0 skip
// rare-band merging in Style.apply.
const (
	sDisplay uint64 = 1 << iota
	sDirection
	sWrap
	sGapX
	sGapY
	sPadTop
	sPadRight
	sPadBottom
	sPadLeft
	sMarTop
	sMarRight
	sMarBottom
	sMarLeft
	sWidth
	sHeight
	sMinW
	sMinH
	sMaxW
	sMaxH
	sGrow
	sShrink
	sBasis
	sAlignItems
	sAlignSelf
	sAlignContent
	sJustify
	sAbsolute
	sInsetTop
	sInsetRight
	sInsetBottom
	sInsetLeft
	sOverflowX
	sOverflowY
	sBg
	sUnderline
	sBorderC
	sOpacity
	sTextColor
	sFontSize
	sWeight
	sTextAlign
	sLineHeight
	sMaxLines
	sTruncate
	sCursor
	sTransition
	sEase
	sLayoutAnim
	sEnter
	sExit
	sLayoutKey
	sLang
	sEffectOrigin
	sScaleEffect
	sRotationEffect
	sDelay
	sEnterTiming
	sExitTiming
	sLayoutDirection
	sScrollbarVisibility // bit 59
	sDefaultBg           // bit 60: internal flat surface fallback (never sets sBg); bits 61..63 are free in set[0]
)

// Bits of Style.set[1], partitioned into four 16-bit themed bands so
// parallel worklines can extend disjoint bands without bit collisions:
//
//	bits  0..15: edges and logical edge declarations
//	bits 16..31: layout rare extensions (bit 16 sControlSize; bits 17..27 grid)
//	bits 32..47: paint rare extensions
//	bits 48..63: text rare extensions (bits 48..49: fontFamily, overflowWrap; bit 50: textScaleFixed; bit 51: textRole)
const (
	sPadStart uint64 = 1 << iota // bit 0
	sPadEnd
	sMarStart
	sMarEnd
	sBorderStart
	sBorderEnd
	sInsetStart
	sInsetEnd
	sBorderTop // bit 8
	sBorderRight
	sBorderBottom
	sBorderLeft
)

// Layout rare extension bits in Style.set[1] (bits 16..31).
// Bit 16 is sControlSize; bits 17..27 are CSS Grid properties.
const (
	sControlSize     uint64 = 1 << (16 + iota) // bit 16
	sGridColumns                               // bit 17 (shared by GridColumnCount)
	sGridRows                                  // bit 18
	sGridColumn                                // bit 19 (shared by GridColumnAuto)
	sGridRow                                   // bit 20 (shared by GridRowAuto)
	sGridColumnSpan                            // bit 21
	sGridRowSpan                               // bit 22
	sJustifyItems                              // bit 23
	sJustifySelf                               // bit 24
	sGridAutoRows                              // bit 25
	sGridAutoFlow                              // bit 26
	sGridAutoColumns                           // bit 27
)

const (
	set1EdgesBandMask  uint64 = 0xffff
	set1LayoutBandMask uint64 = 0xffff << 16
	set1PaintBandMask  uint64 = 0xffff << 32
	set1TextBandMask   uint64 = 0xffff << 48

	// Logical edge declarations survive refinements until the complete style
	// is resolved against the box and its containing block.
	sLogicalEdges = sPadStart | sPadEnd | sMarStart | sMarEnd | sBorderStart | sBorderEnd | sInsetStart | sInsetEnd
	sBorderSides  = sBorderTop | sBorderRight | sBorderBottom | sBorderLeft
	sGridBits     = sGridColumns | sGridRows | sGridColumn | sGridRow | sGridColumnSpan | sGridRowSpan |
		sJustifyItems | sJustifySelf | sGridAutoRows | sGridAutoFlow | sGridAutoColumns
	layoutRareBits = sLogicalEdges | sControlSize | sGridBits
)

// Paint rare extension bits in Style.set[1] (bits 32..47).
// Bit 32 is sShadow; bits 33..40 belong to ADR-057 corner radii;
// bits 41..45 are reserved for ADR-091 stage 2; bit 46 is reserved for
// ADR-091 stage 3; bit 47 is sElevation (ADR-101).
const (
	sShadow            uint64 = 1 << (32 + iota) // bit 32
	sRadiusTopLeft                               // bit 33
	sRadiusTopRight                              // bit 34
	sRadiusBottomRight                           // bit 35
	sRadiusBottomLeft                            // bit 36
	sRadiusTopStart                              // bit 37
	sRadiusTopEnd                                // bit 38
	sRadiusBottomEnd                             // bit 39
	sRadiusBottomStart                           // bit 40
	sElevation         uint64 = 1 << 47          // bit 47 (ADR-101)
)

const (
	sRadiusPhys    = sRadiusTopLeft | sRadiusTopRight | sRadiusBottomRight | sRadiusBottomLeft
	sRadiusLogical = sRadiusTopStart | sRadiusTopEnd | sRadiusBottomEnd | sRadiusBottomStart
	// paintRareBits intentionally excludes sRadiusPhys: physical radii live hot
	// in Style.radii with zero interning or handle indirection.
	paintRareBits = sShadow | sRadiusLogical | sElevation
)

// Text rare extension bits in Style.set[1] (bits 48..63).
const (
	sFontFamily     uint64 = 1 << 48 // bit 48 (shared by Mono)
	sOverflowWrap   uint64 = 1 << 49 // bit 49
	sTextScaleFixed uint64 = 1 << 50 // bit 50 (ADR-086 TextScaleFixed)
	sTextRole       uint64 = 1 << 51 // bit 51 (ADR-102)
)

const textRareBits = sFontFamily | sOverflowWrap | sTextScaleFixed | sTextRole

// effectBits are the bits in Style.set[0] whose values live in Style.motion.effect.
const effectBits = sEffectOrigin | sScaleEffect | sRotationEffect

// motionBits are the bits in Style.set[0] whose values may live in Style.motion:
// sEase when the curve is custom.
const motionBits = effectBits | sEase | sEnterTiming | sExitTiming | sEnter | sExit | sLayoutKey

const (
	sPadding = sPadTop | sPadRight | sPadBottom | sPadLeft
	sMargin  = sMarTop | sMarRight | sMarBottom | sMarLeft
	sInset   = sInsetTop | sInsetRight | sInsetBottom | sInsetLeft
)

// Style is a set of CSS-like properties. Only properties that were set take
// effect, so a Style can also be used as a refinement (hover, focus, ...).
// All lengths are logical pixels.
type Style struct {
	set [2]uint64 // [0]: hot core bits; [1]: edges and themed extension bands

	// Hot layout core.
	hidden              bool
	direction           flexDirection
	wrap                bool
	layoutDirection     LayoutDirection
	alignItems          Align
	alignSelf           Align
	alignCont           Align
	justify             Align
	absolute            bool
	overflowX           overflowMode
	overflowY           overflowMode
	scrollbarVisibility uint8 // two bits per axis: zero is undeclared, otherwise visibility + 1
	gapX, gapY          float32
	padding             [4]float32 // top, right, bottom, left
	margin              [4]float32
	width               length
	height              length
	minW, minH          length
	maxW, maxH          length
	basis               length
	grow                float32
	shrink              float32
	inset               [4]length // kept hot for high-cardinality virtualized row positioning

	// Hot paint core.
	bg      Color
	borderW [4]float32 // top, right, bottom, left
	borderC Color
	radii   [4]float32 // top-left, top-right, bottom-right, bottom-left
	opacity float32

	// Hot text core (lineHeight placed right after fontSize so maxLines aligns
	// at an 8 B boundary without padding; 2 B trailing padding after
	// overflowWrap holds reserved ADR-086 textScaleFixed @274 and textRole @275,
	// keeping Style at 312 B).
	textColor      Color
	fontSize       float32
	lineHeight     float32
	maxLines       int
	weight         Weight
	lang           langID   // 0 for the preferred languages
	fontFamily     familyID // 0 for the default family
	textAlign      Align
	truncate       bool
	underline      UnderlineStyle
	overflowWrap   OverflowWrap
	textScaleFixed bool     // @274 ADR-086 fixed text scaling opt-out
	textRole       TextRole // @275 ADR-102 semantic text role

	// Hot interaction and transition core (leaves 2 B trailing padding before cold handles).
	transition float32 // seconds
	delay      float32 // seconds
	cursor     Cursor
	ease       easePreset

	// Cold canonicalized rare groups. For every group, fields of unset bits are
	// zero and a zero handle means all corresponding bits use zero values,
	// preserving Go value equality without custom equal() hooks.
	motion     unique.Handle[motionStyle]
	layoutRare unique.Handle[layoutRareStyle]
	paintRare  unique.Handle[paintRareStyle]
}

// motionStyle is the rarely set part of Style about effects, animation timings,
// enter/exit motion, and shared layout keys.
type motionStyle struct {
	effect      effectStyle
	ease        Easing // a custom Ease: Style.ease is easeCustom
	enter, exit Timing // EnterTiming, ExitTiming
	enterMotion Motion // Enter
	exitMotion  Motion // Exit
	layoutKey   string // AnimateLayoutAs
}

// effectStyle holds the effects, which only painting reads.
type effectStyle struct {
	scale            float32 // ScaleEffect
	rotation         float32 // RotationEffect, radians
	originX, originY float32 // EffectOrigin
}

// layoutRareStyle holds sparsely set layout declarations kept out of the hot
// Style struct: logical edges resolved into physical edges once complete, and
// CSS Grid container and item properties (88 B aligned).
type layoutRareStyle struct {
	paddingLogical  [2]float32
	marginLogical   [2]float32
	borderLogical   [2]float32
	insetLogical    [2]length
	gridColumns     layout.GridTemplateTrackList
	gridRows        layout.GridTemplateTrackList
	gridAutoRows    layout.GridTrackSizingList
	gridAutoColumns layout.GridTrackSizingList
	// gridColumn and gridRow use 1-based encoding: 0 is auto (zero value does
	// not intern a handle), index+1 is 0-based track index, -1 is invalid.
	gridColumn     int16
	gridRow        int16
	gridColumnSpan int16
	gridRowSpan    int16
	gridAutoFlow   GridAutoFlow
	justifyItems   Align
	justifySelf    Align
	controlSize    ControlSize
}

// paintRareStyle holds sparsely set paint declarations kept out of the hot
// Style struct (52 B aligned).
type paintRareStyle struct {
	shadow       BoxShadow
	radiiLogical [4]float32 // top-start, top-end, bottom-end, bottom-start
	elevation    Elevation
}

// motionValues returns the values of s's motion bits.
func (s *Style) motionValues() motionStyle {
	if s.motion == (unique.Handle[motionStyle]{}) {
		return motionStyle{}
	}
	return s.motion.Value()
}

// setMotion stores m, whose fields of unset bits must be zero.
func (s *Style) setMotion(m motionStyle) {
	if m == (motionStyle{}) {
		s.motion = unique.Handle[motionStyle]{}
	} else {
		s.motion = unique.Make(m)
	}
}

// keep zeroes the values of set[0] bits not in set0.
func (m motionStyle) keep(set0 uint64) motionStyle {
	if set0&sScaleEffect == 0 {
		m.effect.scale = 0
	}
	if set0&sRotationEffect == 0 {
		m.effect.rotation = 0
	}
	if set0&sEffectOrigin == 0 {
		m.effect.originX, m.effect.originY = 0, 0
	}
	if set0&sEase == 0 {
		m.ease = Easing{}
	}
	if set0&sEnterTiming == 0 {
		m.enter = Timing{}
	}
	if set0&sExitTiming == 0 {
		m.exit = Timing{}
	}
	if set0&sEnter == 0 {
		m.enterMotion = Motion{}
	}
	if set0&sExit == 0 {
		m.exitMotion = Motion{}
	}
	if set0&sLayoutKey == 0 {
		m.layoutKey = ""
	}
	return m
}

// layoutRareValues returns the values of s's rare layout bits.
func (s *Style) layoutRareValues() layoutRareStyle {
	if s.layoutRare == (unique.Handle[layoutRareStyle]{}) {
		return layoutRareStyle{}
	}
	return s.layoutRare.Value()
}

// setLayoutRare stores r, whose fields of unset bits must be zero.
func (s *Style) setLayoutRare(r layoutRareStyle) {
	if r == (layoutRareStyle{}) {
		s.layoutRare = unique.Handle[layoutRareStyle]{}
	} else {
		s.layoutRare = unique.Make(r)
	}
}

// paintRareValues returns the values of s's rare paint bits.
func (s *Style) paintRareValues() paintRareStyle {
	if s.paintRare == (unique.Handle[paintRareStyle]{}) {
		return paintRareStyle{}
	}
	return s.paintRare.Value()
}

// setPaintRare stores p, whose fields of unset bits must be zero.
func (s *Style) setPaintRare(p paintRareStyle) {
	if p == (paintRareStyle{}) {
		s.paintRare = unique.Handle[paintRareStyle]{}
	} else {
		s.paintRare = unique.Make(p)
	}
}

// shadowValue returns s's Shadow or the zero value if unset.
func (s *Style) shadowValue() BoxShadow {
	if s.set[1]&sShadow == 0 {
		return BoxShadow{}
	}
	return s.paintRareValues().shadow
}

// elevationValue returns s's Elevation or ElevationNone if unset.
func (s *Style) elevationValue() Elevation {
	if s.set[1]&sElevation == 0 {
		return ElevationNone
	}
	return s.paintRareValues().elevation
}

// controlSizeValue returns s's ControlSize or ControlSizeInherit if unset.
func (s *Style) controlSizeValue() ControlSize {
	if s == nil || s.set[1]&sControlSize == 0 {
		return ControlSizeInherit
	}
	return s.layoutRareValues().controlSize
}

// enterMotion returns s's Enter motion or the zero value if unset.
func (s *Style) enterMotion() Motion {
	if s.set[0]&sEnter == 0 {
		return Motion{}
	}
	return s.motionValues().enterMotion
}

// exitMotion returns s's Exit motion or the zero value if unset.
func (s *Style) exitMotion() Motion {
	if s.set[0]&sExit == 0 {
		return Motion{}
	}
	return s.motionValues().exitMotion
}

// layoutKeyValue returns s's AnimateLayoutAs key or "" if unset.
func (s *Style) layoutKeyValue() string {
	if s.set[0]&sLayoutKey == 0 {
		return ""
	}
	return s.motionValues().layoutKey
}

// effects returns the values of s's effect bits.
func (s *Style) effects() effectStyle {
	if s.set[0]&effectBits == 0 {
		return effectStyle{}
	}
	return s.motionValues().effect
}

// setEffects stores e, whose fields of unset bits must be zero.
func (s *Style) setEffects(e effectStyle) {
	m := s.motionValues()
	m.effect = e
	s.setMotion(m)
}

// easing returns s's Ease.
func (s *Style) easing() Easing {
	if s.ease == easeCustom {
		return s.motionValues().ease
	}
	return easingPresets[s.ease]
}

// effectTransform returns s's ScaleEffect and RotationEffect: 1 and 0
// when unset.
func (s *Style) effectTransform() (scale, rotation float32) {
	if s.set[0]&(sScaleEffect|sRotationEffect) == 0 {
		return 1, 0
	}
	e := s.effects()
	scale = 1
	if s.set[0]&sScaleEffect != 0 {
		scale = e.scale
	}
	return scale, e.rotation
}

// effectOrigin returns s's EffectOrigin, by default the center.
func (s *Style) effectOrigin() (x, y float32) {
	if s.set[0]&sEffectOrigin == 0 {
		return 0.5, 0.5
	}
	e := s.effects()
	return e.originX, e.originY
}

// BoxShadow describes a CSS box-shadow value.
type BoxShadow struct {
	Offset       Point
	Blur, Spread float32
	Color        Color
}

// Hidden removes the element from layout and painting (display: none).
func (s *Style) Hidden(hidden bool) *Style { s.hidden = hidden; s.set[0] |= sDisplay; return s }

// Row lays children out horizontally (flex-direction: row, the default).
func (s *Style) Row() *Style { s.direction = dirRow; s.set[0] |= sDirection; return s }

// Column lays children out vertically (flex-direction: column).
func (s *Style) Column() *Style { s.direction = dirColumn; s.set[0] |= sDirection; return s }

// RowReverse is flex-direction: row-reverse.
func (s *Style) RowReverse() *Style { s.direction = dirRowReverse; s.set[0] |= sDirection; return s }

// ColumnReverse is flex-direction: column-reverse.
func (s *Style) ColumnReverse() *Style {
	s.direction = dirColumnReverse
	s.set[0] |= sDirection
	return s
}

// Grid lays children out with CSS Grid. Row, Column, RowReverse, ColumnReverse
// and Grid are mutually exclusive; the last call wins.
//
//stylegen:only=DivElement
func (s *Style) Grid() *Style {
	s.direction = dirGrid
	s.set[0] |= sDirection
	return s
}

// GridColumns sets the explicit column tracks of a grid container. Calling with
// no tracks clears any previously declared column tracks.
//
//stylegen:only=DivElement
func (s *Style) GridColumns(tracks ...GridTrack) *Style {
	l := s.layoutRareValues()
	l.gridColumns = buildGridTemplateTracks("GridColumns", tracks)
	s.setLayoutRare(l)
	s.set[1] |= sGridColumns
	return s
}

// GridRows sets the explicit row tracks of a grid container. Calling with no
// tracks clears any previously declared row tracks.
//
//stylegen:only=DivElement
func (s *Style) GridRows(tracks ...GridTrack) *Style {
	l := s.layoutRareValues()
	l.gridRows = buildGridTemplateTracks("GridRows", tracks)
	s.setLayoutRare(l)
	s.set[1] |= sGridRows
	return s
}

// GridColumnCount sets n equal-width columns (n × minmax(0, 1fr)), independent
// of child content width. n <= 0 or n > 10000 reports a frame build error.
//
//stylegen:only=DivElement
func (s *Style) GridColumnCount(n int) *Style {
	l := s.layoutRareValues()
	l.gridColumns = buildGridColumnCount(n)
	s.setLayoutRare(l)
	s.set[1] |= sGridColumns
	return s
}

// GridAutoRows sets the track size for implicitly created grid rows.
// TrackRepeat* values are rejected as a frame build error.
//
//stylegen:only=DivElement
func (s *Style) GridAutoRows(track GridTrack) *Style {
	l := s.layoutRareValues()
	l.gridAutoRows = buildGridAutoTrack("GridAutoRows", track)
	s.setLayoutRare(l)
	s.set[1] |= sGridAutoRows
	return s
}

// GridAutoColumns sets the track size for implicitly created grid columns.
// TrackRepeat* values are rejected as a frame build error.
//
//stylegen:only=DivElement
func (s *Style) GridAutoColumns(track GridTrack) *Style {
	l := s.layoutRareValues()
	l.gridAutoColumns = buildGridAutoTrack("GridAutoColumns", track)
	s.setLayoutRare(l)
	s.set[1] |= sGridAutoColumns
	return s
}

// GridAutoFlow sets how auto-placed items fill a grid container.
//
//stylegen:only=DivElement
func (s *Style) GridAutoFlow(flow GridAutoFlow) *Style {
	l := s.layoutRareValues()
	l.gridAutoFlow = flow
	s.setLayoutRare(l)
	s.set[1] |= sGridAutoFlow
	return s
}

// JustifyItems sets how children of a grid container are aligned on the inline axis.
// Baseline behaves as Start on the inline axis.
//
//stylegen:only=DivElement
func (s *Style) JustifyItems(a Align) *Style {
	l := s.layoutRareValues()
	l.justifyItems = a
	s.setLayoutRare(l)
	s.set[1] |= sJustifyItems
	return s
}

// GridColumn places the element at 0-based column index from the start edge of
// its grid container (ignored outside a grid). Negative or out-of-range indexes
// report a frame build error; use GridColumnAuto to restore automatic placement.
func (s *Style) GridColumn(index int) *Style {
	l := s.layoutRareValues()
	l.gridColumn = encodeGridLine(index)
	s.setLayoutRare(l)
	s.set[1] |= sGridColumn
	return s
}

// GridRow places the element at 0-based row index from the top edge of its grid
// container (ignored outside a grid). Negative or out-of-range indexes report a
// frame build error; use GridRowAuto to restore automatic placement.
func (s *Style) GridRow(index int) *Style {
	l := s.layoutRareValues()
	l.gridRow = encodeGridLine(index)
	s.setLayoutRare(l)
	s.set[1] |= sGridRow
	return s
}

// GridColumnAuto restores automatic column placement for the element, overriding
// any earlier GridColumn declaration.
func (s *Style) GridColumnAuto() *Style {
	l := s.layoutRareValues()
	l.gridColumn = 0
	s.setLayoutRare(l)
	s.set[1] |= sGridColumn
	return s
}

// GridRowAuto restores automatic row placement for the element, overriding any
// earlier GridRow declaration.
func (s *Style) GridRowAuto() *Style {
	l := s.layoutRareValues()
	l.gridRow = 0
	s.setLayoutRare(l)
	s.set[1] |= sGridRow
	return s
}

// GridColumnSpan makes the element span n columns in its grid container
// (ignored outside a grid). n <= 0 or n > 10000 reports a frame build error.
func (s *Style) GridColumnSpan(n int) *Style {
	l := s.layoutRareValues()
	l.gridColumnSpan = encodeGridSpan(n)
	s.setLayoutRare(l)
	s.set[1] |= sGridColumnSpan
	return s
}

// GridRowSpan makes the element span n rows in its grid container (ignored
// outside a grid). n <= 0 or n > 10000 reports a frame build error.
func (s *Style) GridRowSpan(n int) *Style {
	l := s.layoutRareValues()
	l.gridRowSpan = encodeGridSpan(n)
	s.setLayoutRare(l)
	s.set[1] |= sGridRowSpan
	return s
}

// JustifySelf overrides the grid container's JustifyItems for this element on
// the inline axis (ignored outside a grid). Baseline behaves as Start.
func (s *Style) JustifySelf(a Align) *Style {
	l := s.layoutRareValues()
	l.justifySelf = a
	s.setLayoutRare(l)
	s.set[1] |= sJustifySelf
	return s
}

// LayoutDirection sets the writing direction of this box and its children.
// LayoutDirectionAutomatic restores the direction inherited from its parent.
func (s *Style) LayoutDirection(d LayoutDirection) *Style {
	s.layoutDirection = d
	s.set[0] |= sLayoutDirection
	return s
}

// ControlSize sets the local control density for this element, its subtree,
// and derived popup layers. ControlSizeInherit restores inheritance from the
// enclosing ancestor (resolving to ControlSizeRegular at the window root).
//
// In state styles (such as HoverStyle), switching ControlSize (including back
// to ControlSizeInherit) updates the element's subtree and derived popup
// layers. Built-in leaf controls resolve their own geometry during lowering
// from their base style and inherited context (like TextScaleFixed).
func (s *Style) ControlSize(size ControlSize) *Style {
	if size > ControlSizeLarge {
		size = ControlSizeInherit
	}
	l := s.layoutRareValues()
	l.controlSize = size
	s.setLayoutRare(l)
	s.set[1] |= sControlSize
	return s
}

// FlexWrap lets children wrap onto multiple lines (flex-wrap: wrap).
func (s *Style) FlexWrap() *Style { s.wrap = true; s.set[0] |= sWrap; return s }

// Gap sets the space between children in both directions.
//
//stylegen:skip=PopoverElement
func (s *Style) Gap(v float32) *Style { s.gapX, s.gapY = v, v; s.set[0] |= sGapX | sGapY; return s }

// GapX sets the horizontal space between children (column-gap).
func (s *Style) GapX(v float32) *Style { s.gapX = v; s.set[0] |= sGapX; return s }

// GapY sets the vertical space between children (row-gap).
func (s *Style) GapY(v float32) *Style { s.gapY = v; s.set[0] |= sGapY; return s }

// Padding sets padding on all sides.
func (s *Style) Padding(v float32) *Style {
	s.padding = [4]float32{v, v, v, v}
	s.set[0] |= sPadding
	return s
}

// PaddingX sets left and right padding.
func (s *Style) PaddingX(v float32) *Style {
	s.padding[1], s.padding[3] = v, v
	s.set[0] |= sPadRight | sPadLeft
	return s
}

// PaddingY sets top and bottom padding.
func (s *Style) PaddingY(v float32) *Style {
	s.padding[0], s.padding[2] = v, v
	s.set[0] |= sPadTop | sPadBottom
	return s
}

// PaddingTop sets top padding.
func (s *Style) PaddingTop(v float32) *Style { s.padding[0] = v; s.set[0] |= sPadTop; return s }

// PaddingRight sets right padding.
func (s *Style) PaddingRight(v float32) *Style { s.padding[1] = v; s.set[0] |= sPadRight; return s }

// PaddingBottom sets bottom padding.
func (s *Style) PaddingBottom(v float32) *Style { s.padding[2] = v; s.set[0] |= sPadBottom; return s }

// PaddingLeft sets left padding.
func (s *Style) PaddingLeft(v float32) *Style { s.padding[3] = v; s.set[0] |= sPadLeft; return s }

// PaddingStart sets the padding on the logical start side of this box.
func (s *Style) PaddingStart(v float32) *Style {
	l := s.layoutRareValues()
	l.paddingLogical[0] = v
	s.setLayoutRare(l)
	s.set[1] |= sPadStart
	return s
}

// PaddingEnd sets the padding on the logical end side of this box.
func (s *Style) PaddingEnd(v float32) *Style {
	l := s.layoutRareValues()
	l.paddingLogical[1] = v
	s.setLayoutRare(l)
	s.set[1] |= sPadEnd
	return s
}

// Margin sets margin on all sides.
func (s *Style) Margin(v float32) *Style {
	s.margin = [4]float32{v, v, v, v}
	s.set[0] |= sMargin
	return s
}

// MarginX sets left and right margin.
func (s *Style) MarginX(v float32) *Style {
	s.margin[1], s.margin[3] = v, v
	s.set[0] |= sMarRight | sMarLeft
	return s
}

// MarginY sets top and bottom margin.
func (s *Style) MarginY(v float32) *Style {
	s.margin[0], s.margin[2] = v, v
	s.set[0] |= sMarTop | sMarBottom
	return s
}

// MarginTop sets top margin.
func (s *Style) MarginTop(v float32) *Style { s.margin[0] = v; s.set[0] |= sMarTop; return s }

// MarginRight sets right margin.
func (s *Style) MarginRight(v float32) *Style { s.margin[1] = v; s.set[0] |= sMarRight; return s }

// MarginBottom sets bottom margin.
func (s *Style) MarginBottom(v float32) *Style { s.margin[2] = v; s.set[0] |= sMarBottom; return s }

// MarginLeft sets left margin.
func (s *Style) MarginLeft(v float32) *Style { s.margin[3] = v; s.set[0] |= sMarLeft; return s }

// MarginStart sets the margin on the logical start side of this box.
func (s *Style) MarginStart(v float32) *Style {
	l := s.layoutRareValues()
	l.marginLogical[0] = v
	s.setLayoutRare(l)
	s.set[1] |= sMarStart
	return s
}

// MarginEnd sets the margin on the logical end side of this box.
func (s *Style) MarginEnd(v float32) *Style {
	l := s.layoutRareValues()
	l.marginLogical[1] = v
	s.setLayoutRare(l)
	s.set[1] |= sMarEnd
	return s
}

// Width sets a fixed width.
func (s *Style) Width(v float32) *Style { s.width = px(v); s.set[0] |= sWidth; return s }

// Height sets a fixed height.
func (s *Style) Height(v float32) *Style { s.height = px(v); s.set[0] |= sHeight; return s }

// WidthAuto restores automatic width sizing (CSS width: auto), overriding any
// earlier fixed or percentage width declaration.
func (s *Style) WidthAuto() *Style { s.width = length{}; s.set[0] |= sWidth; return s }

// HeightAuto restores automatic height sizing (CSS height: auto), overriding
// any earlier fixed or percentage height declaration.
func (s *Style) HeightAuto() *Style { s.height = length{}; s.set[0] |= sHeight; return s }

// Size sets a fixed width and height.
func (s *Style) Size(v float32) *Style {
	s.width, s.height = px(v), px(v)
	s.set[0] |= sWidth | sHeight
	return s
}

// WidthPercent sets the width as a percentage (0-100) of the parent.
func (s *Style) WidthPercent(p float32) *Style {
	s.width = percent(p / 100)
	s.set[0] |= sWidth
	return s
}

// HeightPercent sets the height as a percentage (0-100) of the parent.
func (s *Style) HeightPercent(p float32) *Style {
	s.height = percent(p / 100)
	s.set[0] |= sHeight
	return s
}

// WidthFull makes the element as wide as its parent's content box.
func (s *Style) WidthFull() *Style { return s.WidthPercent(100) }

// HeightFull makes the element as tall as its parent's content box.
func (s *Style) HeightFull() *Style { return s.HeightPercent(100) }

// SizeFull fills the parent's content box.
func (s *Style) SizeFull() *Style { return s.WidthPercent(100).HeightPercent(100) }

// MinWidth sets the minimum width.
func (s *Style) MinWidth(v float32) *Style { s.minW = px(v); s.set[0] |= sMinW; return s }

// MinHeight sets the minimum height.
func (s *Style) MinHeight(v float32) *Style { s.minH = px(v); s.set[0] |= sMinH; return s }

// MaxWidth sets the maximum width.
func (s *Style) MaxWidth(v float32) *Style { s.maxW = px(v); s.set[0] |= sMaxW; return s }

// MaxHeight sets the maximum height.
func (s *Style) MaxHeight(v float32) *Style { s.maxH = px(v); s.set[0] |= sMaxH; return s }

// MaxWidthNone removes any maximum width limit (CSS max-width: none),
// overriding earlier MaxWidth declarations such as control defaults.
func (s *Style) MaxWidthNone() *Style { s.maxW = length{}; s.set[0] |= sMaxW; return s }

// MaxHeightNone removes any maximum height limit (CSS max-height: none),
// overriding earlier MaxHeight declarations such as control defaults.
func (s *Style) MaxHeightNone() *Style { s.maxH = length{}; s.set[0] |= sMaxH; return s }

// Grow sets flex-grow.
func (s *Style) Grow(v float32) *Style { s.grow = v; s.set[0] |= sGrow; return s }

// Shrink sets flex-shrink (default 1).
func (s *Style) Shrink(v float32) *Style { s.shrink = v; s.set[0] |= sShrink; return s }

// Basis sets flex-basis.
func (s *Style) Basis(v float32) *Style { s.basis = px(v); s.set[0] |= sBasis; return s }

// Flex1 is flex: 1 1 0 — share the remaining space equally.
func (s *Style) Flex1() *Style {
	s.grow, s.shrink, s.basis = 1, 1, px(0)
	s.set[0] |= sGrow | sShrink | sBasis
	return s
}

// AlignItems sets how children are aligned on the cross axis.
func (s *Style) AlignItems(a Align) *Style { s.alignItems = a; s.set[0] |= sAlignItems; return s }

// AlignSelf overrides the parent's AlignItems for this element.
func (s *Style) AlignSelf(a Align) *Style { s.alignSelf = a; s.set[0] |= sAlignSelf; return s }

// AlignContent sets how wrapped lines are distributed on the cross axis.
func (s *Style) AlignContent(a Align) *Style { s.alignCont = a; s.set[0] |= sAlignContent; return s }

// JustifyContent sets how children are distributed on the main axis.
func (s *Style) JustifyContent(a Align) *Style { s.justify = a; s.set[0] |= sJustify; return s }

// Absolute takes the element out of flow; position it with Inset/Top/...
// relative to the parent's padding box.
func (s *Style) Absolute() *Style { s.absolute = true; s.set[0] |= sAbsolute; return s }

// Inset sets top, right, bottom and left offsets.
func (s *Style) Inset(v float32) *Style {
	s.inset = [4]length{px(v), px(v), px(v), px(v)}
	s.set[0] |= sInset
	return s
}

// Top sets the top offset of an absolutely positioned element.
func (s *Style) Top(v float32) *Style { s.inset[0] = px(v); s.set[0] |= sInsetTop; return s }

// Right sets the right offset of an absolutely positioned element.
func (s *Style) Right(v float32) *Style { s.inset[1] = px(v); s.set[0] |= sInsetRight; return s }

// Bottom sets the bottom offset of an absolutely positioned element.
func (s *Style) Bottom(v float32) *Style { s.inset[2] = px(v); s.set[0] |= sInsetBottom; return s }

// Left sets the left offset of an absolutely positioned element.
func (s *Style) Left(v float32) *Style { s.inset[3] = px(v); s.set[0] |= sInsetLeft; return s }

// TopPercent sets the top offset of an absolutely positioned element as
// a percentage (0-100) of the height of the parent's padding box.
func (s *Style) TopPercent(p float32) *Style {
	s.inset[0] = percent(p / 100)
	s.set[0] |= sInsetTop
	return s
}

// RightPercent sets the right offset of an absolutely positioned element as
// a percentage (0-100) of the width of the parent's padding box.
func (s *Style) RightPercent(p float32) *Style {
	s.inset[1] = percent(p / 100)
	s.set[0] |= sInsetRight
	return s
}

// BottomPercent sets the bottom offset of an absolutely positioned element as
// a percentage (0-100) of the height of the parent's padding box.
func (s *Style) BottomPercent(p float32) *Style {
	s.inset[2] = percent(p / 100)
	s.set[0] |= sInsetBottom
	return s
}

// LeftPercent sets the left offset of an absolutely positioned element as
// a percentage (0-100) of the width of the parent's padding box.
func (s *Style) LeftPercent(p float32) *Style {
	s.inset[3] = percent(p / 100)
	s.set[0] |= sInsetLeft
	return s
}

// InsetStart sets the offset from the start side of the containing block.
func (s *Style) InsetStart(v float32) *Style {
	l := s.layoutRareValues()
	l.insetLogical[0] = px(v)
	s.setLayoutRare(l)
	s.set[1] |= sInsetStart
	return s
}

// InsetStartPercent sets the offset from the start side of the containing block as a percentage (0-100) of its width.
func (s *Style) InsetStartPercent(v float32) *Style {
	l := s.layoutRareValues()
	l.insetLogical[0] = percent(v / 100)
	s.setLayoutRare(l)
	s.set[1] |= sInsetStart
	return s
}

// InsetEnd sets the offset from the end side of the containing block.
func (s *Style) InsetEnd(v float32) *Style {
	l := s.layoutRareValues()
	l.insetLogical[1] = px(v)
	s.setLayoutRare(l)
	s.set[1] |= sInsetEnd
	return s
}

// InsetEndPercent sets the offset from the end side of the containing block as a percentage (0-100) of its width.
func (s *Style) InsetEndPercent(v float32) *Style {
	l := s.layoutRareValues()
	l.insetLogical[1] = percent(v / 100)
	s.setLayoutRare(l)
	s.set[1] |= sInsetEnd
	return s
}

// OverflowHidden clips children, and overflowing Text/Rich content, to the padding box.
func (s *Style) OverflowHidden() *Style {
	s.overflowX, s.overflowY = overflowHidden, overflowHidden
	s.set[0] |= sOverflowX | sOverflowY
	return s
}

// OverflowYScroll clips children and scrolls vertically.
func (s *Style) OverflowYScroll() *Style {
	s.overflowX, s.overflowY = overflowHidden, overflowScroll
	s.set[0] |= sOverflowX | sOverflowY
	return s
}

// OverflowXScroll clips children and scrolls horizontally.
func (s *Style) OverflowXScroll() *Style {
	s.overflowX, s.overflowY = overflowScroll, overflowHidden
	s.set[0] |= sOverflowX | sOverflowY
	return s
}

// OverflowScroll clips children and scrolls in both directions.
func (s *Style) OverflowScroll() *Style {
	s.overflowX, s.overflowY = overflowScroll, overflowScroll
	s.set[0] |= sOverflowX | sOverflowY
	return s
}

// ScrollbarVisibility sets the scrollbar visibility on both axes.
func (s *Style) ScrollbarVisibility(v ScrollbarVisibility) *Style {
	return s.ScrollbarVisibilityX(v).ScrollbarVisibilityY(v)
}

// ScrollbarVisibilityX sets the horizontal scrollbar visibility.
func (s *Style) ScrollbarVisibilityX(v ScrollbarVisibility) *Style {
	return s.setScrollbarVisibility(scrollbarHorizontal, v)
}

// ScrollbarVisibilityY sets the vertical scrollbar visibility.
func (s *Style) ScrollbarVisibilityY(v ScrollbarVisibility) *Style {
	return s.setScrollbarVisibility(scrollbarVertical, v)
}

func (s *Style) setScrollbarVisibility(axis scrollbarAxis, v ScrollbarVisibility) *Style {
	if v > ScrollbarVisibilityVisible {
		v = ScrollbarVisibilityAutomatic
	}
	shift := 2 * axis
	s.scrollbarVisibility = s.scrollbarVisibility&^(3<<shift) | uint8(v+1)<<shift
	s.set[0] |= sScrollbarVisibility
	return s
}

func (s *Style) scrollbarVisibilityAt(axis scrollbarAxis) ScrollbarVisibility {
	encoded := s.scrollbarVisibility >> (2 * axis) & 3
	if encoded == 0 {
		return ScrollbarVisibilityAutomatic
	}
	return ScrollbarVisibility(encoded - 1)
}

// Background sets the background color.
func (s *Style) Background(c Color) *Style { s.bg = c; s.set[0] |= sBg; return s }

// defaultBg sets an internal flat surface fallback color without occupying
// the caller's explicit sBg declaration bit (ADR-101 three-tier surface bg).
func (s *Style) defaultBg(c Color) *Style {
	if s.set[0]&sBg == 0 {
		s.bg = c
	}
	s.set[0] |= sDefaultBg
	return s
}

// Border sets a uniform inside border.
func (s *Style) Border(width float32, c Color) *Style {
	return s.BorderWidth(width).BorderColor(c)
}

// BorderColor sets only the border color.
func (s *Style) BorderColor(c Color) *Style { s.borderC = c; s.set[0] |= sBorderC; return s }

// BorderWidth sets only the border width.
func (s *Style) BorderWidth(w float32) *Style {
	w = max(0, w)
	s.borderW = [4]float32{w, w, w, w}
	s.set[1] |= sBorderSides
	return s
}

// BorderTopWidth sets the top border width.
func (s *Style) BorderTopWidth(v float32) *Style {
	s.borderW[0] = max(0, v)
	s.set[1] |= sBorderTop
	return s
}

// BorderRightWidth sets the right border width.
func (s *Style) BorderRightWidth(v float32) *Style {
	s.borderW[1] = max(0, v)
	s.set[1] |= sBorderRight
	return s
}

// BorderBottomWidth sets the bottom border width.
func (s *Style) BorderBottomWidth(v float32) *Style {
	s.borderW[2] = max(0, v)
	s.set[1] |= sBorderBottom
	return s
}

// BorderLeftWidth sets the left border width.
func (s *Style) BorderLeftWidth(v float32) *Style {
	s.borderW[3] = max(0, v)
	s.set[1] |= sBorderLeft
	return s
}

// BorderStartWidth sets the logical start border width.
func (s *Style) BorderStartWidth(v float32) *Style {
	l := s.layoutRareValues()
	l.borderLogical[0] = max(0, v)
	s.setLayoutRare(l)
	s.set[1] |= sBorderStart
	return s
}

// BorderEndWidth sets the logical end border width.
func (s *Style) BorderEndWidth(v float32) *Style {
	l := s.layoutRareValues()
	l.borderLogical[1] = max(0, v)
	s.setLayoutRare(l)
	s.set[1] |= sBorderEnd
	return s
}

var pillRadius = float32(math.Inf(1))

// sanitizeRadius normalizes non-positive and NaN corner radii to positive 0
// while preserving positive finite values and +Inf (pill/circle), keeping
// Style equality and unique.Handle canonicalization sound.
func sanitizeRadius(r float32) float32 {
	if !(r > 0) {
		return 0
	}
	return r
}

// Radius sets a uniform corner radius on all four physical corners.
// Negative and NaN values are treated as 0; +Inf yields a pill or circle.
func (s *Style) Radius(r float32) *Style {
	r = sanitizeRadius(r)
	s.radii = [4]float32{r, r, r, r}
	s.set[1] |= sRadiusPhys
	return s
}

// RadiusTopLeft sets the top-left corner radius in logical pixels.
func (s *Style) RadiusTopLeft(r float32) *Style {
	s.radii[0] = sanitizeRadius(r)
	s.set[1] |= sRadiusTopLeft
	return s
}

// RadiusTopRight sets the top-right corner radius in logical pixels.
func (s *Style) RadiusTopRight(r float32) *Style {
	s.radii[1] = sanitizeRadius(r)
	s.set[1] |= sRadiusTopRight
	return s
}

// RadiusBottomRight sets the bottom-right corner radius in logical pixels.
func (s *Style) RadiusBottomRight(r float32) *Style {
	s.radii[2] = sanitizeRadius(r)
	s.set[1] |= sRadiusBottomRight
	return s
}

// RadiusBottomLeft sets the bottom-left corner radius in logical pixels.
func (s *Style) RadiusBottomLeft(r float32) *Style {
	s.radii[3] = sanitizeRadius(r)
	s.set[1] |= sRadiusBottomLeft
	return s
}

// RadiusTopStart sets the top-start corner radius, resolved against the box's
// own layout direction (top-left in LTR, top-right in RTL).
func (s *Style) RadiusTopStart(r float32) *Style {
	p := s.paintRareValues()
	p.radiiLogical[0] = sanitizeRadius(r)
	s.setPaintRare(p)
	s.set[1] |= sRadiusTopStart
	return s
}

// RadiusTopEnd sets the top-end corner radius, resolved against the box's own
// layout direction (top-right in LTR, top-left in RTL).
func (s *Style) RadiusTopEnd(r float32) *Style {
	p := s.paintRareValues()
	p.radiiLogical[1] = sanitizeRadius(r)
	s.setPaintRare(p)
	s.set[1] |= sRadiusTopEnd
	return s
}

// RadiusBottomEnd sets the bottom-end corner radius, resolved against the box's
// own layout direction (bottom-right in LTR, bottom-left in RTL).
func (s *Style) RadiusBottomEnd(r float32) *Style {
	p := s.paintRareValues()
	p.radiiLogical[2] = sanitizeRadius(r)
	s.setPaintRare(p)
	s.set[1] |= sRadiusBottomEnd
	return s
}

// RadiusBottomStart sets the bottom-start corner radius, resolved against the
// box's own layout direction (bottom-left in LTR, bottom-right in RTL).
func (s *Style) RadiusBottomStart(r float32) *Style {
	p := s.paintRareValues()
	p.radiiLogical[3] = sanitizeRadius(r)
	s.setPaintRare(p)
	s.set[1] |= sRadiusBottomStart
	return s
}

// Opacity fades the element and its descendants as one composited group (CSS
// opacity). Single-primitive and narrow disjoint subtrees avoid an offscreen
// render target automatically in Scene.PopLayer.
func (s *Style) Opacity(a float32) *Style { s.opacity = a; s.set[0] |= sOpacity; return s }

// ScaleEffect draws the element and its descendants scaled by scale about
// the EffectOrigin: 1 is unscaled, and 0 or less draws nothing; NaN and
// infinite values are taken as 1. It changes painting only: layout, hit
// testing, focus and semantics keep the unscaled box (ContentTransform
// scales those too). It applies after the ContentTransforms of ancestors.
// The value animates with Transition, for example ScaleEffect(0.97) in an
// ActiveStyle. A WebView or a text field other than an Editor cannot be
// drawn scaled: one inside an element with a ScaleEffect other than 1 is a
// build error, though not while the scale animates.
func (s *Style) ScaleEffect(scale float32) *Style {
	e := s.effects()
	e.scale = max(finiteOr(scale, 1), 0)
	s.setEffects(e)
	s.set[0] |= sScaleEffect
	return s
}

// RotationEffect draws the element and its descendants turned clockwise by
// radians about the EffectOrigin (y points down, as for Canvas Arc); values
// that are not finite are taken as 0. Like ScaleEffect it changes painting
// only, animates with Transition (numerically: from 0 to 2π is a full
// turn) and cannot turn a WebView or a text field other than an Editor.
// The element is drawn offscreen and then composited, which costs a
// texture while it is turned.
func (s *Style) RotationEffect(radians float32) *Style {
	e := s.effects()
	e.rotation = finiteOr(radians, 0)
	s.setEffects(e)
	s.set[0] |= sRotationEffect
	return s
}

// EffectOrigin sets the point that ScaleEffect, RotationEffect and
// Motion.Scale scale and turn about, as fractions of the element's border
// box: (0, 0) is the top left corner, (1, 1) the bottom right, and values
// may lie outside. The default is the center, (0.5, 0.5); NaN and infinite
// values are taken as 0.5.
func (s *Style) EffectOrigin(x, y float32) *Style {
	e := s.effects()
	e.originX, e.originY = finiteOr(x, 0.5), finiteOr(y, 0.5)
	s.setEffects(e)
	s.set[0] |= sEffectOrigin
	return s
}

// finiteOr returns v, or def if v is NaN or infinite.
func finiteOr(v, def float32) float32 {
	if !finite(v) {
		return def
	}
	return v
}

// finite reports whether v is neither NaN nor infinite.
func finite(v float32) bool {
	return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0)
}

// TextColor sets the text color (inherited by descendants).
func (s *Style) TextColor(c Color) *Style { s.textColor = c; s.set[0] |= sTextColor; return s }

// FontSize sets the font size in logical pixels (inherited).
func (s *Style) FontSize(v float32) *Style { s.fontSize = v; s.set[0] |= sFontSize; return s }

// FontWeight sets the font weight (inherited).
func (s *Style) FontWeight(w Weight) *Style { s.weight = w; s.set[0] |= sWeight; return s }

// Bold is FontWeight(Bold).
func (s *Style) Bold() *Style { return s.FontWeight(Bold) }

// FontFamily sets the ordered list of font families to try before system
// fallback (inherited). Passing the zero FontFamily inherits (and clears an
// earlier FontFamily or Mono on this Style); use FontFamilies(FontSansSerif)
// to reset to the default proportional family. Mono is equivalent to
// FontFamily(FontFamilies(FontMonospace)); the later call wins.
func (s *Style) FontFamily(f FontFamily) *Style {
	s.fontFamily = f.id
	if f.id == 0 {
		s.set[1] &^= sFontFamily
	} else {
		s.set[1] |= sFontFamily
	}
	return s
}

// Mono selects the monospace font family (inherited), equivalent to
// FontFamily(FontFamilies(FontMonospace)); the later call wins.
func (s *Style) Mono() *Style {
	s.fontFamily = monoFamilyID()
	s.set[1] |= sFontFamily
	return s
}

// OverflowWrap sets whether an unbreakable word wraps when it overflows the
// line width (inherited).
func (s *Style) OverflowWrap(w OverflowWrap) *Style {
	if w > OverflowWrapBreakWord {
		w = OverflowWrapNormal
	}
	s.overflowWrap = w
	s.set[1] |= sOverflowWrap
	return s
}

// TextScaleFixed controls whether text within this subtree ignores (true) or
// follows (false) system TextScale (inherited). Passing false re-enables
// system text scaling inside a fixed ancestor.
func (s *Style) TextScaleFixed(fixed bool) *Style {
	s.textScaleFixed = fixed
	s.set[1] |= sTextScaleFixed
	return s
}

// TextRole sets the semantic typographic role resolved from Theme (inherited).
// Explicit FontSize, FontWeight/Bold, and LineHeight on the same element
// override the corresponding role fields regardless of call order.
// Passing TextRoleInherit clears any lower-layer TextRole declaration so the
// element inherits typography from its parent (or falls back to the control's
// own default typography layer when one exists).
//
//stylegen:skip=ListElement,GridViewElement,TableElement,TreeElement,TreeTableElement,SplitElement,ImageElement,IconElement,SpinnerElement,ProgressElement,SliderElement,RangeSliderElement,WebViewElement
func (s *Style) TextRole(r TextRole) *Style {
	if r > TextRoleCaption {
		r = TextRoleInherit
	}
	s.textRole = r
	s.set[1] |= sTextRole
	return s
}

// TextAlign aligns lines of text: Start, Center or End (inherited).
func (s *Style) TextAlign(a Align) *Style { s.textAlign = a; s.set[0] |= sTextAlign; return s }

// LineHeight sets the line height as a multiple of the font size (inherited).
func (s *Style) LineHeight(multiple float32) *Style {
	s.lineHeight = multiple
	s.set[0] |= sLineHeight
	return s
}

// MaxLines limits wrapped text to n lines, ending with an ellipsis (inherited).
func (s *Style) MaxLines(n int) *Style { s.maxLines = n; s.set[0] |= sMaxLines; return s }

// Truncate keeps text on one line and ends it with an ellipsis when it does
// not fit (inherited). The full text stays available to Agents and AX.
func (s *Style) Truncate() *Style { s.truncate = true; s.set[0] |= sTruncate; return s }

// Lang sets the language of the element's text as a BCP 47 tag such as
// "ja", "ko", "zh-Hans", "zh-Hant", "zh-HK" or "en" (inherited). Han
// characters shared by Chinese, Japanese and Korean are drawn in the
// convention of the language, and fonts and glyph variants follow it.
// Text without a language uses App.SetLang, else the system's
// preferred languages, so set Lang only where content is in another
// language than the app, such as a Japanese name in a Chinese UI; "" goes
// back to the system's preferred languages. Use TextSpan.Lang for part of a
// rich text.
func (s *Style) Lang(tag string) *Style { s.lang = internLang(tag); s.set[0] |= sLang; return s }

// Underline draws u below each line of a text element, excluding any
// ellipsis. The underline does not inherit from a parent.
//
//stylegen:only=TextElement
func (s *Style) Underline(u UnderlineStyle) *Style {
	s.underline = u
	s.set[0] |= sUnderline
	return s
}

// Cursor sets the pointer shape shown while hovering.
func (s *Style) Cursor(c Cursor) *Style { s.cursor = c; s.set[0] |= sCursor; return s }

// Transition animates changes of background, border and text color,
// opacity, ScaleEffect and RotationEffect over d. It also sets the duration
// of AnimateLayout, Enter and Exit (which default to Theme.DurationMedium,
// 200 ms, when Transition is omitted) and the response of a Spring.
//
// Passing 0 or a negative duration (normalized to 0) explicitly disables
// transitions for this element so property changes snap immediately with zero
// timers—unlike [Timing], where a zero Duration falls back to
// Theme.DurationMedium (see [Timing] and docs/GUIDE.md).
//
// With reduced motion, macOS and iOS keep color and opacity transitions and
// the fades of Enter and Exit. On other platforms animations complete
// immediately.
func (s *Style) Transition(d time.Duration) *Style {
	if d <= 0 {
		s.transition = 0
	} else {
		s.transition = float32(d.Seconds())
	}
	s.set[0] |= sTransition
	return s
}

// Delay postpones the start of the element's animations by d (CSS
// transition-delay): its Transition, the glide of AnimateLayout, Enter and
// Exit. Meanwhile the value stays where it was, and a target that changes
// again starts a new delay from there; a Spring starts at rest. Instant
// changes skip the delay, including those made instant by reduced motion.
// A dragged element's return also skips the delay. Like Transition, a Delay
// in a state style applies to animations into that state. For a staggered
// list, delay row i by time.Duration(i) * step. Negative durations are
// normalized to 0.
func (s *Style) Delay(d time.Duration) *Style {
	if d <= 0 {
		s.delay = 0
	} else {
		s.delay = float32(d.Seconds())
	}
	s.set[0] |= sDelay
	return s
}

// Ease selects the curve of the element's animations: EaseOut (the
// default), EaseIn, EaseInOut, Linear, Spring, or a CubicBezier or
// SpringBounce curve.
func (s *Style) Ease(curve Easing) *Style {
	p := curve.preset()
	if p == easeCustom || s.ease == easeCustom {
		m := s.motionValues()
		m.ease = Easing{}
		if p == easeCustom {
			m.ease = curve
		}
		s.setMotion(m)
	}
	s.ease = p
	s.set[0] |= sEase
	return s
}

// EnterTiming sets the complete timing of Enter, instead of Transition,
// Delay and Ease: fields left zero take Timing's defaults rather than the
// element's.
func (s *Style) EnterTiming(t Timing) *Style {
	m := s.motionValues()
	m.enter = t.normalized()
	s.setMotion(m)
	s.set[0] |= sEnterTiming
	return s
}

// ExitTiming sets the complete timing of Exit, instead of Transition,
// Delay and Ease: fields left zero take Timing's defaults rather than the
// element's.
func (s *Style) ExitTiming(t Timing) *Style {
	m := s.motionValues()
	m.exit = t.normalized()
	s.setMotion(m)
	s.set[0] |= sExitTiming
	return s
}

// normalized returns t with negative durations as 0, which behave the
// same, so that equal timings compare equal.
func (t Timing) normalized() Timing {
	t.Duration, t.Delay = max(t.Duration, 0), max(t.Delay, 0)
	return t
}

// AnimateLayout makes the element (it needs an ID) glide to a new layout
// position and size instead of jumping there: after reordering, insertion
// or removal of siblings, or a size change. Only painting moves; layout,
// hit testing and semantics use the final position at once.
func (s *Style) AnimateLayout() *Style { s.set[0] |= sLayoutAnim; return s }

// AnimateLayoutAs is AnimateLayout following key, unique in the window,
// instead of the element ID: when the element moves to another parent (a
// card moved to another column), it glides from where the element with
// the same key was, above everything else, instead of exiting there and
// entering here.
func (s *Style) AnimateLayoutAs(key string) *Style {
	m := s.motionValues()
	m.layoutKey = key
	s.setMotion(m)
	s.set[0] |= sLayoutAnim | sLayoutKey
	return s
}

// Enter animates the element (it needs an ID) in when it appears inside an
// element that was already shown: from m (Fade, or an offset such as
// Motion{Y: 8}) to its normal look. Elements present in the first frame
// do not animate in.
func (s *Style) Enter(m Motion) *Style {
	mv := s.motionValues()
	mv.enterMotion = m
	s.setMotion(mv)
	s.set[0] |= sEnter
	return s
}

// Exit animates the element (it needs an ID) out when it is removed or
// hidden: a painted copy of its last frame moves to m and fades away. The
// copy is inert: it does not take input or focus and is not in the
// semantic tree.
func (s *Style) Exit(m Motion) *Style {
	mv := s.motionValues()
	mv.exitMotion = m
	s.setMotion(mv)
	s.set[0] |= sExit
	return s
}

var (
	shadowSmPreset = BoxShadow{Offset: Point{Y: 1}, Blur: 2, Color: RGBA(0x000000, 0.12)}
	shadowMdPreset = BoxShadow{Offset: Point{Y: 4}, Blur: 12, Color: RGBA(0x000000, 0.16)}
	shadowLgPreset = BoxShadow{Offset: Point{Y: 12}, Blur: 32, Color: RGBA(0x000000, 0.22)}
)

// Shadow draws a box shadow with the given parameters (CSS box-shadow).
// Passing BoxShadow{} explicitly clears any inherited or previously set shadow
// (equivalent to CSS box-shadow: none) while keeping the declaration bit set.
func (s *Style) Shadow(sh BoxShadow) *Style {
	p := s.paintRareValues()
	p.shadow = sh
	s.setPaintRare(p)
	s.set[1] |= sShadow
	return s
}

// Elevation sets the semantic visual depth of a surface above its backdrop,
// coordinating shadow, dark-mode tonal surface brightening, and 1 px
// visual-only inner highlight or high-contrast outline according to Theme
// without altering layout box dimensions.
//
// Passing ElevationNone explicitly clears any inherited or default elevation
// (equivalent to flat, falling back to any built-in surface color) while
// keeping the declaration bit set. Explicit Background/BackgroundFrom overrides the surface fill
// color, explicit Shadow (including Shadow(BoxShadow{})) overrides the shadow,
// and any active border suppresses the elevation inner highlight.
//
//stylegen:skip=SpinnerElement,ProgressElement,IconElement,SliderElement,RangeSliderElement
func (s *Style) Elevation(level Elevation) *Style {
	if level > ElevationModal {
		level = ElevationNone
	}
	p := s.paintRareValues()
	p.elevation = level
	s.setPaintRare(p)
	s.set[1] |= sElevation
	return s
}

// apply copies every property set in r onto s.
func (s *Style) apply(r *Style) {
	if m1 := r.set[1]; m1 != 0 {
		if m1&sBorderSides != 0 {
			if m1&sBorderSides == sBorderSides {
				s.borderW = r.borderW
			} else {
				for i := range 4 {
					if m1&(sBorderTop<<i) != 0 {
						s.borderW[i] = r.borderW[i]
					}
				}
			}
		}
		if m1&sRadiusPhys != 0 {
			if m1&sRadiusPhys == sRadiusPhys {
				s.radii = r.radii
			} else {
				for i := range 4 {
					if m1&(sRadiusTopLeft<<i) != 0 {
						s.radii[i] = r.radii[i]
					}
				}
			}
		}
		if m1&layoutRareBits != 0 && s.layoutRare != r.layoutRare {
			if s.layoutRare == (unique.Handle[layoutRareStyle]{}) {
				s.layoutRare = r.layoutRare // r's fields of unset bits are zero
			} else {
				v, rv := s.layoutRareValues(), r.layoutRareValues()
				if m1&sLogicalEdges != 0 {
					for i := range 2 {
						if m1&(sPadStart<<i) != 0 {
							v.paddingLogical[i] = rv.paddingLogical[i]
						}
						if m1&(sMarStart<<i) != 0 {
							v.marginLogical[i] = rv.marginLogical[i]
						}
						if m1&(sBorderStart<<i) != 0 {
							v.borderLogical[i] = rv.borderLogical[i]
						}
						if m1&(sInsetStart<<i) != 0 {
							v.insetLogical[i] = rv.insetLogical[i]
						}
					}
				}
				if m1&sGridBits != 0 {
					if m1&sGridColumns != 0 {
						v.gridColumns = rv.gridColumns
					}
					if m1&sGridRows != 0 {
						v.gridRows = rv.gridRows
					}
					if m1&sGridAutoRows != 0 {
						v.gridAutoRows = rv.gridAutoRows
					}
					if m1&sGridAutoColumns != 0 {
						v.gridAutoColumns = rv.gridAutoColumns
					}
					if m1&sGridColumn != 0 {
						v.gridColumn = rv.gridColumn
					}
					if m1&sGridRow != 0 {
						v.gridRow = rv.gridRow
					}
					if m1&sGridColumnSpan != 0 {
						v.gridColumnSpan = rv.gridColumnSpan
					}
					if m1&sGridRowSpan != 0 {
						v.gridRowSpan = rv.gridRowSpan
					}
					if m1&sGridAutoFlow != 0 {
						v.gridAutoFlow = rv.gridAutoFlow
					}
					if m1&sJustifyItems != 0 {
						v.justifyItems = rv.justifyItems
					}
					if m1&sJustifySelf != 0 {
						v.justifySelf = rv.justifySelf
					}
				}
				if m1&sControlSize != 0 {
					v.controlSize = rv.controlSize
				}
				s.setLayoutRare(v)
			}
		}
		if m1&paintRareBits != 0 && s.paintRare != r.paintRare {
			if s.paintRare == (unique.Handle[paintRareStyle]{}) {
				s.paintRare = r.paintRare // r's fields of unset bits are zero
			} else {
				v, rv := s.paintRareValues(), r.paintRareValues()
				if m1&sShadow != 0 {
					v.shadow = rv.shadow
				}
				if m1&sElevation != 0 {
					v.elevation = rv.elevation
				}
				if m1&sRadiusLogical != 0 {
					for i := range 4 {
						if m1&(sRadiusTopStart<<i) != 0 {
							v.radiiLogical[i] = rv.radiiLogical[i]
						}
					}
				}
				s.setPaintRare(v)
			}
		}
		if m1&textRareBits != 0 {
			if m1&sFontFamily != 0 {
				s.fontFamily = r.fontFamily
			}
			if m1&sOverflowWrap != 0 {
				s.overflowWrap = r.overflowWrap
			}
			if m1&sTextScaleFixed != 0 {
				s.textScaleFixed = r.textScaleFixed
			}
			if m1&sTextRole != 0 {
				s.textRole = r.textRole
			}
		}
		s.set[1] |= m1
	}
	m := r.set[0]
	if m == 0 {
		return
	}
	if m&sDisplay != 0 {
		s.hidden = r.hidden
	}
	if m&sDirection != 0 {
		s.direction = r.direction
	}
	if m&sWrap != 0 {
		s.wrap = r.wrap
	}
	if m&sGapX != 0 {
		s.gapX = r.gapX
	}
	if m&sGapY != 0 {
		s.gapY = r.gapY
	}
	for i, bit := range [4]uint64{sPadTop, sPadRight, sPadBottom, sPadLeft} {
		if m&bit != 0 {
			s.padding[i] = r.padding[i]
		}
	}
	for i, bit := range [4]uint64{sMarTop, sMarRight, sMarBottom, sMarLeft} {
		if m&bit != 0 {
			s.margin[i] = r.margin[i]
		}
	}
	for i, bit := range [4]uint64{sInsetTop, sInsetRight, sInsetBottom, sInsetLeft} {
		if m&bit != 0 {
			s.inset[i] = r.inset[i]
		}
	}
	if m&sWidth != 0 {
		s.width = r.width
	}
	if m&sHeight != 0 {
		s.height = r.height
	}
	if m&sMinW != 0 {
		s.minW = r.minW
	}
	if m&sMinH != 0 {
		s.minH = r.minH
	}
	if m&sMaxW != 0 {
		s.maxW = r.maxW
	}
	if m&sMaxH != 0 {
		s.maxH = r.maxH
	}
	if m&sGrow != 0 {
		s.grow = r.grow
	}
	if m&sShrink != 0 {
		s.shrink = r.shrink
	}
	if m&sBasis != 0 {
		s.basis = r.basis
	}
	if m&sAlignItems != 0 {
		s.alignItems = r.alignItems
	}
	if m&sAlignSelf != 0 {
		s.alignSelf = r.alignSelf
	}
	if m&sAlignContent != 0 {
		s.alignCont = r.alignCont
	}
	if m&sJustify != 0 {
		s.justify = r.justify
	}
	if m&sAbsolute != 0 {
		s.absolute = r.absolute
	}
	if m&sOverflowX != 0 {
		s.overflowX = r.overflowX
	}
	if m&sOverflowY != 0 {
		s.overflowY = r.overflowY
	}
	if m&sScrollbarVisibility != 0 {
		if r.scrollbarVisibility&scrollbarVisibilityXMask != 0 {
			s.scrollbarVisibility = s.scrollbarVisibility&^scrollbarVisibilityXMask | r.scrollbarVisibility&scrollbarVisibilityXMask
		}
		if r.scrollbarVisibility&scrollbarVisibilityYMask != 0 {
			s.scrollbarVisibility = s.scrollbarVisibility&^scrollbarVisibilityYMask | r.scrollbarVisibility&scrollbarVisibilityYMask
		}
	}
	if m&sBg != 0 {
		s.bg = r.bg
	} else if m&sDefaultBg != 0 && s.set[0]&sBg == 0 {
		s.bg = r.bg
	}
	if m&sLayoutDirection != 0 {
		s.layoutDirection = r.layoutDirection
	}
	if m&sBorderC != 0 {
		s.borderC = r.borderC
	}
	if m&sOpacity != 0 {
		s.opacity = r.opacity
	}
	if m&sTextColor != 0 {
		s.textColor = r.textColor
	}
	if m&sFontSize != 0 {
		s.fontSize = r.fontSize
	}
	if m&sWeight != 0 {
		s.weight = r.weight
	}
	if m&sTextAlign != 0 {
		s.textAlign = r.textAlign
	}
	if m&sLineHeight != 0 {
		s.lineHeight = r.lineHeight
	}
	if m&sMaxLines != 0 {
		s.maxLines = r.maxLines
	}
	if m&sTruncate != 0 {
		s.truncate = r.truncate
	}
	if m&sUnderline != 0 {
		s.underline = r.underline
	}
	if m&sCursor != 0 {
		s.cursor = r.cursor
	}
	if m&sTransition != 0 {
		s.transition = r.transition
	}
	if m&sDelay != 0 {
		s.delay = r.delay
	}
	if m&sEase != 0 {
		s.ease = r.ease
	}
	if m&sLang != 0 {
		s.lang = r.lang
	}
	if m&motionBits != 0 && s.motion != r.motion {
		if s.motion == (unique.Handle[motionStyle]{}) {
			s.motion = r.motion // r's fields of unset bits are zero
		} else {
			v, rv := s.motionValues(), r.motionValues()
			if m&sScaleEffect != 0 {
				v.effect.scale = rv.effect.scale
			}
			if m&sRotationEffect != 0 {
				v.effect.rotation = rv.effect.rotation
			}
			if m&sEffectOrigin != 0 {
				v.effect.originX, v.effect.originY = rv.effect.originX, rv.effect.originY
			}
			if m&sEase != 0 {
				v.ease = rv.ease
			}
			if m&sEnterTiming != 0 {
				v.enter = rv.enter
			}
			if m&sExitTiming != 0 {
				v.exit = rv.exit
			}
			if m&sEnter != 0 {
				v.enterMotion = rv.enterMotion
			}
			if m&sExit != 0 {
				v.exitMotion = rv.exitMotion
			}
			if m&sLayoutKey != 0 {
				v.layoutKey = rv.layoutKey
			}
			s.setMotion(v)
		}
	}
	s.set[0] |= m
}

// resolveEdges maps logical declarations onto physical edges and corners of a
// private copy, after merging defaults, element declarations and state
// refinements. Logical declarations stay intact on s so exact comparisons
// preserve origin. Insets belong to the containing block; box edges and
// corners use the box's own direction.
func (s *Style) resolveEdges(own, parent LayoutDirection) {
	e := s.set[1] & (sLogicalEdges | sRadiusLogical)
	if e == 0 {
		return
	}
	if e&sLogicalEdges != 0 {
		lv := s.layoutRareValues()
		start, end := 3, 1
		if own == LayoutDirectionRightToLeft {
			start, end = end, start
		}
		for i, side := range [2]int{start, end} {
			if e&(sPadStart<<i) != 0 {
				s.padding[side] = lv.paddingLogical[i]
			}
			if e&(sMarStart<<i) != 0 {
				s.margin[side] = lv.marginLogical[i]
			}
			if e&(sBorderStart<<i) != 0 {
				s.borderW[side] = lv.borderLogical[i]
			}
		}
		if parent != own {
			start, end = end, start
		}
		if e&sInsetStart != 0 {
			s.inset[start] = lv.insetLogical[0]
		}
		if e&sInsetEnd != 0 {
			s.inset[end] = lv.insetLogical[1]
		}
	}
	if e&sRadiusLogical != 0 {
		rv := s.paintRareValues().radiiLogical
		corners := [4]int{0, 1, 2, 3}
		if own == LayoutDirectionRightToLeft {
			corners = [4]int{1, 0, 3, 2}
		}
		for i, c := range corners {
			if e&(sRadiusTopStart<<i) != 0 {
				s.radii[c] = rv[i]
			}
		}
	}
}

// motionOnly returns the animation settings of s (Transition, Delay, Ease,
// AnimateLayout(As), Enter, Exit, their timings, EffectOrigin).
// It returns a value so that callers keep the copy on the stack.
func (s *Style) motionOnly() Style {
	set0 := s.set[0] & (sTransition | sDelay | sEase | sLayoutAnim | sLayoutKey | sEnter | sExit | sEnterTiming | sExitTiming | sEffectOrigin)
	var m Style
	m.set[0] = set0
	if set0&sTransition != 0 {
		m.transition = s.transition
	}
	if set0&sDelay != 0 {
		m.delay = s.delay
	}
	if set0&sEase != 0 {
		m.ease = s.ease
	}
	if set0&motionBits != 0 {
		if set0&motionBits != s.set[0]&motionBits {
			m.setMotion(s.motionValues().keep(set0))
		} else {
			m.motion = s.motion
		}
	}
	return m
}

// textStyle holds a node's resolved inherited text properties.
type textStyle struct {
	color           Color
	size            float32
	lineHeight      float32
	maxLines        int
	weight          Weight
	lang            langID   // 0 for the preferred languages
	family          familyID // 0 for the default family
	align           Align
	truncate        bool
	overflowWrap    OverflowWrap
	layoutDirection LayoutDirection
	overflowWrapSet bool
	fixedTextScale  bool
}

func (t textStyle) effectiveScale(sysScale float32) float32 {
	if t.fixedTextScale || sysScale <= 0 {
		return 1
	}
	return sysScale
}

// resolveThemeFontSize returns th.FontSize when finite and positive, or 14.
func resolveThemeFontSize(th *Theme) float32 {
	if th != nil && th.FontSize > 0 && !nan(th.FontSize) && !math.IsInf(float64(th.FontSize), 0) {
		return th.FontSize
	}
	return 14
}

// resolveTextRole returns the pure logical font size, weight, and line height
// multiplier (0 for default font metrics) for semantic role r under th.
// It never multiplies by TextScale.
func resolveTextRole(r TextRole, th *Theme) (size float32, weight Weight, lineHeight float32, ok bool) {
	base := resolveThemeFontSize(th)
	switch r {
	case TextRoleDisplay:
		return base * 2, Bold, 1.2, true
	case TextRoleTitleLarge:
		return base + 8, Bold, 1.25, true
	case TextRoleTitle:
		return base + 4, Bold, 1.3, true
	case TextRoleHeadline:
		return base + 2, Semibold, 1.35, true
	case TextRoleBodyStrong:
		return base, Semibold, 0, true
	case TextRoleBody:
		return base, Regular, 0, true
	case TextRoleCaption:
		sz := base - 2
		if sz < 11 {
			sz = 11
		}
		if sz > base {
			sz = base
		}
		return sz, Regular, 1.3, true
	default:
		return 0, 0, 0, false
	}
}

// applyBodyDefaults sets the explicit base typography triplet (Size, Weight,
// LineHeight) on a control defaults style so outer TextRoles cannot leak
// weight or line height into the control.
func (s *Style) applyBodyDefaults(th *Theme) *Style {
	return s.applyControlBodyDefaults(th.FontSize)
}

// applyControlBodyDefaults sets the explicit base typography triplet using fontSize.
func (s *Style) applyControlBodyDefaults(fontSize float32) *Style {
	return s.FontSize(fontSize).FontWeight(Regular).LineHeight(0)
}

// clearTypographyDefaults strips base typography fields from a nested
// element's defaults style so it transparently inherits its composite root.
func clearTypographyDefaults(s *Style) {
	if s == nil {
		return
	}
	s.fontSize, s.weight, s.lineHeight = 0, 0, 0
	s.set[0] &^= sFontSize | sWeight | sLineHeight
}

// resolveStaticFontSize returns the logical font size resolved from s and th
// (without TextScale), falling back to th.FontSize when s declares neither a
// finite positive FontSize nor an active TextRole.
func resolveStaticFontSize(s *Style, th *Theme) float32 {
	return resolveStaticFontSizeWithDefault(s, th, resolveThemeFontSize(th))
}

func resolveStaticFontSizeWithDefault(s *Style, th *Theme, fallback float32) float32 {
	if s != nil {
		if s.set[0]&sFontSize != 0 && s.fontSize > 0 && !nan(s.fontSize) && !math.IsInf(float64(s.fontSize), 0) {
			return s.fontSize
		}
		if s.set[1]&sTextRole != 0 && s.textRole != TextRoleInherit {
			if size, _, _, ok := resolveTextRole(s.textRole, th); ok {
				return size
			}
		}
	}
	if fallback > 0 && !nan(fallback) && !math.IsInf(float64(fallback), 0) {
		return fallback
	}
	return resolveThemeFontSize(th)
}

// inherit returns the text style of a child given its own style s and active theme th.
func (t textStyle) inherit(s *Style, th *Theme) textStyle {
	m0, m1 := s.set[0], s.set[1]
	t.layoutDirection = s.layoutDirection.resolve(t.layoutDirection)
	if m1&sTextRole != 0 && s.textRole != TextRoleInherit {
		if size, wt, lh, ok := resolveTextRole(s.textRole, th); ok {
			t.size = size
			t.weight = wt
			t.lineHeight = lh
		}
	}
	if m0&sTextColor != 0 {
		t.color = s.textColor
	}
	if m0&sFontSize != 0 {
		t.size = s.fontSize
	}
	if m0&sWeight != 0 {
		t.weight = s.weight
	}
	if m1&sFontFamily != 0 {
		t.family = s.fontFamily
	}
	if m1&sOverflowWrap != 0 {
		t.overflowWrap = s.overflowWrap
		t.overflowWrapSet = true
	}
	if m1&sTextScaleFixed != 0 {
		t.fixedTextScale = s.textScaleFixed
	}
	if m0&sTextAlign != 0 {
		t.align = s.textAlign
	}
	if m0&sLineHeight != 0 {
		t.lineHeight = s.lineHeight
	}
	if m0&sMaxLines != 0 {
		t.maxLines = s.maxLines
	}
	if m0&sTruncate != 0 {
		t.truncate = s.truncate
	}
	if m0&sLang != 0 {
		t.lang = s.lang
	}
	return t
}
