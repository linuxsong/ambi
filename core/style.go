package core

import (
	"unique"

	"github.com/linuxsong/ambi/internal/layout"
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

func px(v float32) length       { return length{kind: lenPx, v: normFiniteZero(v)} }
func nonNegPx(v float32) length { return length{kind: lenPx, v: sanitizeNonNegative(v)} }
func percent(v float32) length  { return length{kind: lenPercent, v: normFiniteZero(v)} }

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

type scrollbarAxis uint8

const (
	scrollbarHorizontal scrollbarAxis = iota
	scrollbarVertical
)

const (
	scrollbarVisibilityXMask = 3 << (2 * scrollbarHorizontal)
	scrollbarVisibilityYMask = 3 << (2 * scrollbarVertical)
)

func normalizeScrollbarVisibility(v ScrollbarVisibility) ScrollbarVisibility {
	switch v {
	case ScrollbarVisibilityAutomatic, ScrollbarVisibilityHidden, ScrollbarVisibilityVisible:
		return v
	default:
		return ScrollbarVisibilityAutomatic
	}
}

func (rs *resolvedStyle) scrollbarVisibilityAt(axis scrollbarAxis) (ScrollbarVisibility, bool) {
	if rs == nil || rs.set[0]&sScrollbarVisibility == 0 {
		return ScrollbarVisibilityAutomatic, false
	}
	shift := 2 * uint8(axis)
	raw := (rs.scrollbarVisibility >> shift) & 3
	if raw == 0 {
		return ScrollbarVisibilityAutomatic, false
	}
	return ScrollbarVisibility(raw - 1), true
}

// colorTokens packs 3 x 5-bit internal semantic token IDs (0..27) into the
// 2-byte alignment gap at @286..287 inside resolvedStyle:
//
//	bits  0..4 : background token
//	bits  5..9 : border color token
//	bits 10..14: text color token
//	bit  15    : reserved (0)
//
// When a slot token != 0, its companion ResolvedColor holds a canonical sentinel:
//
//	G == 0, B == 0
//	R == 0, A == 0 : keep theme token alpha
//	R == 1, A == a : replace alpha with a (Color.WithAlpha)
//	R == 2, A == f : scale alpha by f (Color.ScaleAlpha)
type colorTokens uint16

const (
	colorTokenMask       colorTokens = 0x1f
	bgTokenShift                     = 0
	borderTokenShift                 = 5
	textTokenShift                   = 10
	colorTokenSlotBg     uint8       = bgTokenShift
	colorTokenSlotBorder uint8       = borderTokenShift
	colorTokenSlotText   uint8       = textTokenShift
)

func (ct colorTokens) get(shift uint8) uint8 {
	return uint8((ct >> shift) & colorTokenMask)
}

func (ct colorTokens) with(shift uint8, tok uint8) colorTokens {
	mask := colorTokenMask << shift
	return (ct &^ mask) | ((colorTokens(tok) & colorTokenMask) << shift)
}

func encodeColorSlot(c Color) (ResolvedColor, uint8) {
	if c.token == colorTokenLiteral {
		return literalResolved(c), colorTokenLiteral
	}
	switch c.alphaMode {
	case alphaReplace:
		return ResolvedColor{R: float32(alphaReplace), A: clamp01Finite(c.a)}, c.token
	case alphaScale:
		return ResolvedColor{R: float32(alphaScale), A: clamp01Finite(c.a)}, c.token
	default:
		return ResolvedColor{}, c.token
	}
}

func decodeColorSlot(rc ResolvedColor, tok uint8, th *Theme) ResolvedColor {
	if tok == colorTokenLiteral {
		return rc
	}
	base := resolveTokenColor(th, tok, 0)
	switch rc.R {
	case float32(alphaReplace):
		return applyAlphaMode(base, alphaReplace, rc.A)
	case float32(alphaScale):
		return applyAlphaMode(base, alphaScale, rc.A)
	default:
		return base
	}
}

// Bits of resolvedStyle.set[0]; one per independently overridable hot property.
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
	sDefaultBg           // bit 60: internal flat surface fallback (never sets sBg)
)

const (
	sPadding = sPadTop | sPadRight | sPadBottom | sPadLeft
	sMargin  = sMarTop | sMarRight | sMarBottom | sMarLeft
	sInset   = sInsetTop | sInsetRight | sInsetBottom | sInsetLeft
)

// paintBindingAllowed lists the set[0] bits permitted inside PaintBindings callbacks.
const paintBindingAllowed = sBg | sBorderC | sTextColor | sUnderline | sOpacity | sScaleEffect | sRotationEffect

// Bits of resolvedStyle.set[1], partitioned into four 16-bit bands.
const (
	sPadStart uint64 = 1 << iota
	sPadEnd
	sMarStart
	sMarEnd
	sBorderStart
	sBorderEnd
	sInsetStart
	sInsetEnd
	sBorderTop
	sBorderRight
	sBorderBottom
	sBorderLeft
)

const (
	_ uint64 = 1 << (16 + iota) // reserved former sControlSize bit
	sGridColumns
	sGridRows
	sGridColumn
	sGridRow
	sGridColumnSpan
	sGridRowSpan
	sJustifyItems
	sJustifySelf
	sGridAutoRows
	sGridAutoFlow
	sGridAutoColumns
)

const (
	sLogicalEdges = sPadStart | sPadEnd | sMarStart | sMarEnd | sBorderStart | sBorderEnd | sInsetStart | sInsetEnd
	sBorderSides  = sBorderTop | sBorderRight | sBorderBottom | sBorderLeft
	sGridBits     = sGridColumns | sGridRows | sGridColumn | sGridRow | sGridColumnSpan | sGridRowSpan |
		sJustifyItems | sJustifySelf | sGridAutoRows | sGridAutoFlow | sGridAutoColumns
	layoutRareBits = sLogicalEdges | sGridBits

	// LayoutBuilder defaults to layout.DisplayGrid unless explicit container
	// layout-mode overrides are set; the 5 Grid child-placement bits on set[1]
	// (GridColumn, GridRow, GridColumnSpan, GridRowSpan, JustifySelf) do NOT
	// disable the default Grid container mode.
	lbLayoutOverrideSet0 = sDisplay | sDirection | sWrap | sAlignItems | sAlignContent | sJustify | sGapX | sGapY
	lbLayoutOverrideSet1 = sGridBits &^ (sGridColumn | sGridRow | sGridColumnSpan | sGridRowSpan | sJustifySelf)
)

const (
	sShadow uint64 = 1 << (32 + iota)
	sRadiusTopLeft
	sRadiusTopRight
	sRadiusBottomRight
	sRadiusBottomLeft
	sRadiusTopStart
	sRadiusTopEnd
	sRadiusBottomEnd
	sRadiusBottomStart
)

const (
	sFocusRing uint64 = 1 << 41 // bit 41: StyleBuilder.FocusRing(mode FocusRingMode) (D4726 #2)
	sElevation uint64 = 1 << 47 // bit 47
)

const (
	sRadiusPhys    = sRadiusTopLeft | sRadiusTopRight | sRadiusBottomRight | sRadiusBottomLeft
	sRadiusLogical = sRadiusTopStart | sRadiusTopEnd | sRadiusBottomEnd | sRadiusBottomStart
	paintRareBits  = sShadow | sRadiusLogical | sFocusRing | sElevation
)

const (
	sFontFamily     uint64 = 1 << 48
	sOverflowWrap   uint64 = 1 << 49
	sTextScaleFixed uint64 = 1 << 50
	sTextRole       uint64 = 1 << 51
	textRareBits           = sFontFamily | sOverflowWrap | sTextScaleFixed | sTextRole
)

const (
	effectBits = sEffectOrigin | sScaleEffect | sRotationEffect
	motionBits = effectBits | sEase | sEnterTiming | sExitTiming | sEnter | sExit | sLayoutKey
)

// resolvedStyle is the internal 312-byte canonical style core (comparable, 64-bit layout).
// colorTokens occupies the 2-byte alignment gap at @286..287 so total size stays exactly 312 B.
type resolvedStyle struct {
	set [2]uint64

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
	scrollbarVisibility uint8
	gapX, gapY          float32
	padding             [4]float32
	margin              [4]float32
	width               length
	height              length
	minW, minH          length
	maxW, maxH          length
	basis               length
	grow                float32
	shrink              float32
	inset               [4]length

	// Hot paint core.
	bg      ResolvedColor
	borderW [4]float32
	borderC ResolvedColor
	radii   [4]float32
	opacity float32

	// Hot text core.
	textColor      ResolvedColor
	fontSize       float32
	lineHeight     float32
	maxLines       int
	weight         Weight
	lang           langID
	fontFamily     familyID
	textAlign      Align
	truncate       bool
	underline      UnderlineStyle
	overflowWrap   OverflowWrap
	textScaleFixed bool
	textRole       TextRole

	// Hot interaction and transition core (colorTokens fills the @286..287 padding gap).
	transition  float32
	delay       float32
	cursor      Cursor
	ease        easePreset
	colorTokens colorTokens

	// Cold canonicalized rare groups.
	motion     unique.Handle[motionStyle]
	layoutRare unique.Handle[layoutRareStyle]
	paintRare  unique.Handle[paintRareStyle]
}

type motionStyle struct {
	effect      effectStyle
	ease        Easing
	enter, exit Timing
	enterMotion Motion
	exitMotion  Motion
	layoutKey   string
}

type effectStyle struct {
	scale            float32
	rotation         float32 // radians
	originX, originY float32
}

type layoutRareStyle struct {
	paddingLogical  [2]float32
	marginLogical   [2]float32
	borderLogical   [2]float32
	insetLogical    [2]length
	gridColumns     layout.GridTemplateTrackList
	gridRows        layout.GridTemplateTrackList
	gridAutoRows    layout.GridTrackSizingList
	gridAutoColumns layout.GridTrackSizingList
	gridColumn      int16
	gridRow         int16
	gridColumnSpan  int16
	gridRowSpan     int16
	gridAutoFlow    GridAutoFlow
	justifyItems    Align
	justifySelf     Align
}

// FocusRingMode controls focus ring visibility on an element and its subtree (D4726 #2).
type FocusRingMode uint8

const (
	// FocusRingAuto draws the default keyboard focus ring when the element itself holds focus.
	FocusRingAuto FocusRingMode = iota
	// FocusRingNone disables the system focus ring for the element.
	FocusRingNone
	// FocusRingWithin draws a 2px outer focus ring on this container when a descendant
	// with FocusRingNone holds visible keyboard focus (and this container is the innermost
	// eligible FocusRingWithin ancestor).
	FocusRingWithin
	// FocusRingActiveDescendant draws one inset ring on the active descendant declared
	// by semantics, or on this container when no active descendant is declared. An
	// unresolved, dead, hidden, zero-opacity, empty-bounds, or FocusRingNone target
	// suppresses the ring without fallback. A physically disabled target or a target
	// outside this container's strict same-layer descendants falls back to the container.
	// Scrolling clips a descendant ring without selecting the container ring instead.
	FocusRingActiveDescendant
)

func normalizeFocusRingMode(mode FocusRingMode) FocusRingMode {
	switch mode {
	case FocusRingNone, FocusRingWithin, FocusRingActiveDescendant:
		return mode
	default:
		return FocusRingAuto
	}
}

// paintRareStyle holds sparsely set paint declarations (56 B on 64-bit, within the 64 B span).
type paintRareStyle struct {
	shadow        BoxShadow
	radiiLogical  [4]float32
	elevation     Elevation
	focusRingMode FocusRingMode
}

func (s *resolvedStyle) setBg(c Color) {
	rc, tok := encodeColorSlot(c)
	s.bg = rc
	s.colorTokens = s.colorTokens.with(colorTokenSlotBg, tok)
	s.set[0] = (s.set[0] &^ sDefaultBg) | sBg
}

func (s *resolvedStyle) setDefaultBg(c Color) {
	if s.set[0]&sBg != 0 {
		return
	}
	rc, tok := encodeColorSlot(c)
	s.bg = rc
	s.colorTokens = s.colorTokens.with(colorTokenSlotBg, tok)
	s.set[0] |= sDefaultBg
}

func (s *resolvedStyle) setBorderColor(c Color) {
	rc, tok := encodeColorSlot(c)
	s.borderC = rc
	s.colorTokens = s.colorTokens.with(colorTokenSlotBorder, tok)
	s.set[0] |= sBorderC
}

func (s *resolvedStyle) setTextColor(c Color) {
	rc, tok := encodeColorSlot(c)
	s.textColor = rc
	s.colorTokens = s.colorTokens.with(colorTokenSlotText, tok)
	s.set[0] |= sTextColor
}

func (s *resolvedStyle) resolveBg(th *Theme) ResolvedColor {
	return decodeColorSlot(s.bg, s.colorTokens.get(colorTokenSlotBg), th)
}

func (s *resolvedStyle) resolveBorderColor(th *Theme) ResolvedColor {
	return decodeColorSlot(s.borderC, s.colorTokens.get(colorTokenSlotBorder), th)
}

func (s *resolvedStyle) resolveTextColor(th *Theme) ResolvedColor {
	return decodeColorSlot(s.textColor, s.colorTokens.get(colorTokenSlotText), th)
}

// rawTextColor reconstructs the unmaterialized text Color (preserving semantic
// token IDs and WithAlpha/ScaleAlpha modifiers) before resolveColorTokens runs.
func (s *resolvedStyle) rawTextColor() Color {
	if s == nil {
		return Color{}
	}
	tok := s.colorTokens.get(colorTokenSlotText)
	if tok == colorTokenLiteral {
		return s.textColor.Color()
	}
	switch s.textColor.R {
	case float32(alphaReplace):
		return Color{a: clamp01Finite(s.textColor.A), token: tok, alphaMode: alphaReplace}
	case float32(alphaScale):
		return Color{a: clamp01Finite(s.textColor.A), token: tok, alphaMode: alphaScale}
	default:
		return Color{token: tok}
	}
}

func (s *resolvedStyle) resolveShadow(th *Theme) BoxShadow {
	if s.set[1]&sShadow == 0 {
		return BoxShadow{}
	}
	sh := s.paintRareValues().shadow
	if sh.Color.IsSemantic() {
		sh.Color = sh.Color.Resolve(th).Color()
	}
	return sh
}

// resolveColorTokens materializes all 3 hot color slots and paintRare.shadow.Color
// against th and clears colorTokens to 0.
func (s *resolvedStyle) resolveColorTokens(th *Theme) {
	if s == nil {
		return
	}
	if s.colorTokens != 0 {
		if tok := s.colorTokens.get(colorTokenSlotBg); tok != colorTokenLiteral {
			s.bg = decodeColorSlot(s.bg, tok, th)
		}
		if tok := s.colorTokens.get(colorTokenSlotBorder); tok != colorTokenLiteral {
			s.borderC = decodeColorSlot(s.borderC, tok, th)
		}
		if tok := s.colorTokens.get(colorTokenSlotText); tok != colorTokenLiteral {
			s.textColor = decodeColorSlot(s.textColor, tok, th)
		}
		s.colorTokens = 0
	}
	if s.set[1]&sShadow != 0 {
		p := s.paintRareValues()
		if p.shadow.Color.IsSemantic() {
			p.shadow.Color = p.shadow.Color.Resolve(th).Color()
			s.setPaintRare(p)
		}
	}
}

func (s *resolvedStyle) motionValues() motionStyle {
	if s.motion == (unique.Handle[motionStyle]{}) {
		return motionStyle{}
	}
	return s.motion.Value()
}

func (s *resolvedStyle) setMotion(m motionStyle) {
	if m == (motionStyle{}) {
		s.motion = unique.Handle[motionStyle]{}
		return
	}
	s.motion = unique.Make(m)
}

func (s *resolvedStyle) layoutRareValues() layoutRareStyle {
	if s.layoutRare == (unique.Handle[layoutRareStyle]{}) {
		return layoutRareStyle{}
	}
	return s.layoutRare.Value()
}

func (s *resolvedStyle) setLayoutRare(r layoutRareStyle) {
	if r == (layoutRareStyle{}) {
		s.layoutRare = unique.Handle[layoutRareStyle]{}
		return
	}
	s.layoutRare = unique.Make(r)
}

func (s *resolvedStyle) paintRareValues() paintRareStyle {
	if s.paintRare == (unique.Handle[paintRareStyle]{}) {
		return paintRareStyle{}
	}
	return s.paintRare.Value()
}

func (s *resolvedStyle) setPaintRare(p paintRareStyle) {
	if p == (paintRareStyle{}) {
		s.paintRare = unique.Handle[paintRareStyle]{}
		return
	}
	s.paintRare = unique.Make(p)
}

func (s *resolvedStyle) effects() effectStyle {
	if s.set[0]&effectBits == 0 {
		return effectStyle{}
	}
	return s.motionValues().effect
}

func (s *resolvedStyle) setEffects(e effectStyle) {
	m := s.motionValues()
	m.effect = e
	s.setMotion(m)
}

func (s *resolvedStyle) elevationValue() Elevation {
	if s.set[1]&sElevation == 0 {
		return ElevationNone
	}
	return s.paintRareValues().elevation
}

func (s *resolvedStyle) focusRingMode() FocusRingMode {
	if s == nil || s.set[1]&sFocusRing == 0 {
		return FocusRingAuto
	}
	return normalizeFocusRingMode(s.paintRareValues().focusRingMode)
}

func (s *resolvedStyle) apply(r *resolvedStyle) {
	if r == nil {
		return
	}
	if r.set[1] != 0 {
		s.applySet1(r)
	}
	if r.set[0] != 0 {
		s.applySet0(r)
	}
}

func (s *resolvedStyle) applySet1(r *resolvedStyle) {
	m1 := r.set[1]
	if m1&sBorderSides != 0 {
		applyFourSides(&s.borderW, &r.borderW, m1, sBorderSides, sBorderTop)
	}
	if m1&sRadiusPhys != 0 {
		applyFourSides(&s.radii, &r.radii, m1, sRadiusPhys, sRadiusTopLeft)
	}
	if m1&layoutRareBits != 0 && s.layoutRare != r.layoutRare {
		s.applyLayoutRare(r, m1)
	}
	if m1&paintRareBits != 0 && s.paintRare != r.paintRare {
		s.applyPaintRare(r, m1)
	}
	if m1&textRareBits != 0 {
		s.applyTextRare(r, m1)
	}
	s.set[1] |= m1
}

func applyFourSides(dst, src *[4]float32, mask, allMask, firstBit uint64) {
	if mask&allMask == allMask {
		*dst = *src
		return
	}
	for i := range 4 {
		if mask&(firstBit<<i) != 0 {
			dst[i] = src[i]
		}
	}
}

func (s *resolvedStyle) applyLayoutRare(r *resolvedStyle, m1 uint64) {
	if s.layoutRare == (unique.Handle[layoutRareStyle]{}) {
		s.layoutRare = r.layoutRare
		return
	}
	v, rv := s.layoutRareValues(), r.layoutRareValues()
	if m1&sLogicalEdges != 0 {
		applyLogicalEdges(&v, &rv, m1)
	}
	if m1&sGridBits != 0 {
		applyGridFields(&v, &rv, m1)
	}
	s.setLayoutRare(v)
}

func applyLogicalEdges(v, rv *layoutRareStyle, m1 uint64) {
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

func applyGridFields(v, rv *layoutRareStyle, m1 uint64) {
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

func (s *resolvedStyle) applyPaintRare(r *resolvedStyle, m1 uint64) {
	if s.paintRare == (unique.Handle[paintRareStyle]{}) {
		s.paintRare = r.paintRare
		return
	}
	v, rv := s.paintRareValues(), r.paintRareValues()
	if m1&sShadow != 0 {
		v.shadow = rv.shadow
	}
	if m1&sElevation != 0 {
		v.elevation = rv.elevation
	}
	if m1&sFocusRing != 0 {
		v.focusRingMode = rv.focusRingMode
	}
	if m1&sRadiusLogical != 0 {
		applyFourSides(&v.radiiLogical, &rv.radiiLogical, m1, sRadiusLogical, sRadiusTopStart)
	}
	s.setPaintRare(v)
}

func (s *resolvedStyle) applyTextRare(r *resolvedStyle, m1 uint64) {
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
		if r.textRole != TextRoleInherit {
			s.set[0] &^= sFontSize | sLineHeight | sWeight
			s.fontSize = 0
			s.lineHeight = 0
			s.weight = 0
		}
	}
}

func (s *resolvedStyle) applySet0(r *resolvedStyle) {
	m := r.set[0]
	s.applyLayoutHot(r, m)
	s.applyPaintAndTextHot(r, m)
	if m&motionBits != 0 && s.motion != r.motion {
		s.applyMotion(r, m)
	}
	s.set[0] |= m
	if s.set[0]&sBg != 0 {
		s.set[0] &^= sDefaultBg
	}
}

func (s *resolvedStyle) applyLayoutHot(r *resolvedStyle, m uint64) {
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
	if m&sPadding != 0 {
		applyFourSides(&s.padding, &r.padding, m, sPadding, sPadTop)
	}
	if m&sMargin != 0 {
		applyFourSides(&s.margin, &r.margin, m, sMargin, sMarTop)
	}
	if m&sInset != 0 {
		for i := range 4 {
			if m&(sInsetTop<<i) != 0 {
				s.inset[i] = r.inset[i]
			}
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
	if m&sLayoutDirection != 0 {
		s.layoutDirection = r.layoutDirection
	}
}

func (s *resolvedStyle) applyPaintAndTextHot(r *resolvedStyle, m uint64) {
	if m&sBg != 0 {
		s.bg = r.bg
		s.colorTokens = s.colorTokens.with(colorTokenSlotBg, r.colorTokens.get(colorTokenSlotBg))
	} else if m&sDefaultBg != 0 && s.set[0]&sBg == 0 {
		s.bg = r.bg
		s.colorTokens = s.colorTokens.with(colorTokenSlotBg, r.colorTokens.get(colorTokenSlotBg))
	}
	if m&sBorderC != 0 {
		s.borderC = r.borderC
		s.colorTokens = s.colorTokens.with(colorTokenSlotBorder, r.colorTokens.get(colorTokenSlotBorder))
	}
	if m&sOpacity != 0 {
		s.opacity = r.opacity
	}
	if m&sTextColor != 0 {
		s.textColor = r.textColor
		s.colorTokens = s.colorTokens.with(colorTokenSlotText, r.colorTokens.get(colorTokenSlotText))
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
}

func (s *resolvedStyle) applyMotion(r *resolvedStyle, m uint64) {
	if s.motion == (unique.Handle[motionStyle]{}) {
		s.motion = r.motion
		return
	}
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

// paintCompatible reports whether switching from style a to b can stay on the
// paint-only fast path without relayout or ink-bounds recomputation.
// It ignores colorTokens differences and rejects Elevation changes whose
// resolved default shadow changes (for example crossing the 0.2 luminance threshold).
func paintCompatible(a, b *resolvedStyle, th *Theme) bool {
	if a == nil || b == nil {
		return a == b
	}
	const allowed = sBg | sDefaultBg | sBorderC | sCursor | sTextColor | sUnderline
	ca, cb := *a, *b
	ca.set[0] &^= allowed
	cb.set[0] &^= allowed
	ca.bg, cb.bg = ResolvedColor{}, ResolvedColor{}
	ca.borderC, cb.borderC = ResolvedColor{}, ResolvedColor{}
	ca.textColor, cb.textColor = ResolvedColor{}, ResolvedColor{}
	ca.colorTokens, cb.colorTokens = 0, 0
	ca.cursor, cb.cursor = 0, 0
	ca.underline, cb.underline = UnderlineNone, UnderlineNone
	if ca.paintRare != cb.paintRare && ca.set[1]&sShadow != 0 && cb.set[1]&sShadow != 0 {
		pa, pb := ca.paintRareValues(), cb.paintRareValues()
		if pa.shadow.Color.IsSemantic() || pb.shadow.Color.IsSemantic() {
			pa.shadow.Color = pa.shadow.Color.Resolve(th).Color()
			pb.shadow.Color = pb.shadow.Color.Resolve(th).Color()
			if pa == pb {
				cb.paintRare = ca.paintRare
			}
		}
	}
	if ca != cb {
		return false
	}
	if a.elevationValue() != ElevationNone && a.set[1]&sShadow == 0 {
		if resolveElevation(a, th).shadow != resolveElevation(b, th).shadow {
			return false
		}
	}
	return true
}

type styleDiffLevel uint8

const (
	styleDiffNone styleDiffLevel = iota
	styleDiffPaintOnly
	styleDiffSummary
	styleDiffLayout
)

func (s *resolvedStyle) resolvedEase() Easing {
	if s == nil || s.set[0]&sEase == 0 {
		return EaseOut
	}
	if s.ease == easeCustom {
		return s.motionValues().ease
	}
	if int(s.ease) < len(easingPresets) {
		return easingPresets[s.ease]
	}
	return EaseOut
}

func styleEffectiveOpacity(s *resolvedStyle) float32 {
	if s != nil && s.set[0]&sOpacity != 0 {
		return s.opacity
	}
	return 1
}

func styleEffectiveScaleRotation(s *resolvedStyle) (scale, rot float32) {
	scale = 1
	if s == nil || s.set[0]&(sScaleEffect|sRotationEffect) == 0 {
		return 1, 0
	}
	eff := s.effects()
	if s.set[0]&sScaleEffect != 0 {
		scale = eff.scale
	}
	if s.set[0]&sRotationEffect != 0 {
		rot = eff.rotation
	}
	return scale, rot
}

// classifyStyleDiff performs an allocation-free 4-level diff between a and b:
// none < paint-only < summary (2.5D/shadow/radius/elevation) < layout.
func classifyStyleDiff(a, b *resolvedStyle, th *Theme) styleDiffLevel {
	if a == nil && b == nil {
		return styleDiffNone
	}
	var zero resolvedStyle
	if a == nil {
		a = &zero
	}
	if b == nil {
		b = &zero
	}
	if *a == *b {
		return styleDiffNone
	}
	if (styleEffectiveOpacity(a) <= 0) != (styleEffectiveOpacity(b) <= 0) {
		return styleDiffLayout
	}
	const paintAndTimingBits = sBg | sDefaultBg | sBorderC | sCursor | sTextColor | sUnderline | sOpacity | sTransition | sDelay | sEase | sScrollbarVisibility
	ca, cb := *a, *b
	ca.set[0] &^= paintAndTimingBits
	cb.set[0] &^= paintAndTimingBits
	ca.bg, cb.bg = ResolvedColor{}, ResolvedColor{}
	ca.borderC, cb.borderC = ResolvedColor{}, ResolvedColor{}
	ca.textColor, cb.textColor = ResolvedColor{}, ResolvedColor{}
	ca.colorTokens, cb.colorTokens = 0, 0
	ca.cursor, cb.cursor = 0, 0
	ca.underline, cb.underline = UnderlineNone, UnderlineNone
	ca.opacity, cb.opacity = 0, 0
	ca.transition, cb.transition = 0, 0
	ca.delay, cb.delay = 0, 0
	ca.ease, cb.ease = 0, 0
	ca.scrollbarVisibility, cb.scrollbarVisibility = 0, 0
	if ca.motion != cb.motion && ca.effects() == cb.effects() {
		ma, mb := ca.motionValues(), cb.motionValues()
		ma.ease, mb.ease = Easing{}, Easing{}
		if ma == mb {
			cb.motion = ca.motion
		}
	}
	if ca.paintRare != cb.paintRare && ca.set[1]&sShadow != 0 && cb.set[1]&sShadow != 0 {
		pa, pb := ca.paintRareValues(), cb.paintRareValues()
		if pa.shadow.Color.IsSemantic() || pb.shadow.Color.IsSemantic() {
			pa.shadow.Color = pa.shadow.Color.Resolve(th).Color()
			pb.shadow.Color = pb.shadow.Color.Resolve(th).Color()
			if pa == pb {
				cb.paintRare = ca.paintRare
			}
		}
	}
	if ca == cb {
		if a.elevationValue() != ElevationNone && a.set[1]&sShadow == 0 {
			if resolveElevation(a, th).shadow != resolveElevation(b, th).shadow {
				return styleDiffSummary
			}
		}
		return styleDiffPaintOnly
	}
	ca.set[0] &^= motionBits
	cb.set[0] &^= motionBits
	ca.motion, cb.motion = unique.Handle[motionStyle]{}, unique.Handle[motionStyle]{}
	ca.set[1] &^= paintRareBits | sRadiusPhys
	cb.set[1] &^= paintRareBits | sRadiusPhys
	ca.paintRare, cb.paintRare = unique.Handle[paintRareStyle]{}, unique.Handle[paintRareStyle]{}
	ca.radii, cb.radii = [4]float32{}, [4]float32{}
	if ca == cb {
		return styleDiffSummary
	}
	return styleDiffLayout
}

func sanitizeRadius(r float32) float32 {
	if !(r > 0) {
		return 0
	}
	return r
}

func sanitizeNonNegative(v float32) float32 {
	v = normFiniteZero(v)
	if v < 0 {
		return 0
	}
	return v
}

func finiteOr(v, fallback float32) float32 {
	if !isFinite(v) {
		return fallback
	}
	if v == 0 {
		return 0
	}
	return v
}

func sanitizePercent(p float32) length {
	return percent(normFiniteZero(p))
}

func sanitizeNonNegPercent(p float32) length {
	return percent(sanitizeNonNegative(p))
}
