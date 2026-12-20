package ui

import "math"

const defaultFormLabelWidth float32 = 120

// controlMetrics holds density-derived default dimensions for built-in controls
// under a resolved Theme, ControlSize, and TextScale.
type controlMetrics struct {
	baseHeight        float32
	minHeight         float32
	fontSize          float32
	buttonPadX        float32
	subtlePadX        float32
	fieldPadX         float32
	selectPadX        float32
	gap               float32
	radius            float32
	checkboxSize      float32
	switchWidth       float32
	switchHeight      float32
	sliderKnob        float32
	sliderCross       float32
	checkboxMinH      float32
	menuRowMinH       float32
	completionRowMinH float32
	calendarCellSize  float32
	scale             float32
}

func roundControlPx(v float32) float32 {
	return float32(math.Round(float64(v)))
}

// effectiveMetrics computes the default geometry and typography for a control
// under th, sz, and textScale. Derived heights scale with max(1, textScale) so
// enlarged text is never clipped.
func effectiveMetrics(th *Theme, sz ControlSize, textScale float32) controlMetrics {
	if th == nil {
		th = LightTheme()
	}
	baseH := th.ControlHeight
	if !(baseH > 0) || !finite(baseH) {
		baseH = 30
	}
	baseFont := resolveThemeFontSize(th)
	baseRadius := th.Radius
	if baseRadius < 0 || !finite(baseRadius) {
		baseRadius = 0
	}
	scale := float32(1)
	if textScale > 1 && finite(textScale) {
		scale = textScale
	}
	var m controlMetrics
	m.scale = scale
	switch sz {
	case ControlSizeCompact:
		m.baseHeight = max(baseH-6, 22)
		m.fontSize = max(baseFont-2, 11)
		m.buttonPadX = 8
		m.subtlePadX = 6
		m.fieldPadX = 6
		m.selectPadX = 8
		m.gap = 4
		if baseRadius >= 4 {
			m.radius = max(baseRadius-2, 4)
		} else {
			m.radius = baseRadius
		}
		m.checkboxSize = 14
		m.switchWidth = 28
		m.switchHeight = 16
		m.sliderKnob = 14
		m.sliderCross = 18
		m.checkboxMinH = roundControlPx(18 * scale)
		m.menuRowMinH = roundControlPx(24 * scale)
		m.completionRowMinH = roundControlPx(20 * scale)
		m.calendarCellSize = roundControlPx(max(m.baseHeight, 24) * scale)
	case ControlSizeLarge:
		m.baseHeight = baseH + 8
		m.fontSize = baseFont + 1
		m.buttonPadX = 16
		m.subtlePadX = 10
		m.fieldPadX = 10
		m.selectPadX = 12
		m.gap = 8
		m.radius = baseRadius + 2
		m.checkboxSize = 18
		m.switchWidth = 36
		m.switchHeight = 20
		m.sliderKnob = 18
		m.sliderCross = 24
		m.checkboxMinH = roundControlPx(24 * scale)
		m.menuRowMinH = roundControlPx(34 * scale)
		m.completionRowMinH = roundControlPx(30 * scale)
		m.calendarCellSize = roundControlPx(max(m.baseHeight, 38) * scale)
	default: // ControlSizeInherit, ControlSizeRegular
		m.baseHeight = baseH
		m.fontSize = baseFont
		m.buttonPadX = 12
		m.subtlePadX = 8
		m.fieldPadX = 8
		m.selectPadX = 10
		m.gap = 6
		m.radius = baseRadius
		m.checkboxSize = 16
		m.switchWidth = 32
		m.switchHeight = 18
		m.sliderKnob = 16
		m.sliderCross = 20
		m.checkboxMinH = roundControlPx(20 * scale)
		m.menuRowMinH = roundControlPx(28 * scale)
		m.completionRowMinH = roundControlPx(completionRowH * scale)
		m.calendarCellSize = roundControlPx(max(m.baseHeight, 30) * scale)
	}
	m.minHeight = roundControlPx(m.baseHeight * scale)
	return m
}

func (b *builder) controlMetrics(s *Style) controlMetrics {
	if b == nil {
		return effectiveMetrics(nil, s.controlSizeValue(), 1)
	}
	return effectiveMetrics(b.th, b.resolveControlSize(s), b.controlHeightScale(s))
}

func (b *builder) controlMetricsForNode(n *node) controlMetrics {
	if b == nil {
		return effectiveMetrics(nil, ControlSizeRegular, 1)
	}
	prevFixed := b.fixedTextScale
	if n != nil {
		b.fixedTextScale = n.ts.fixedTextScale
	}
	m := b.controlMetrics(nil)
	b.fixedTextScale = prevFixed
	return m
}

// effectiveControlSize resolves the inherited ControlSize for n by walking its
// logical ancestor chain, mirroring effectiveTheme for late-built popups.
func (f *frame) effectiveControlSize(n *node) ControlSize {
	if f == nil {
		return ControlSizeInherit
	}
	for cur := n; cur != nil; cur = f.parent(cur) {
		if sz := cur.style.controlSizeValue(); sz != ControlSizeInherit {
			return sz
		}
	}
	return ControlSizeInherit
}

func normalizeStoredControlSize(sz ControlSize) ControlSize {
	switch sz {
	case ControlSizeCompact, ControlSizeLarge:
		return sz
	default:
		return ControlSizeInherit
	}
}

func (c *buildContext) controlSizeContext() ControlSize {
	if c == nil || c.controlSize == ControlSizeInherit {
		return ControlSizeRegular
	}
	return c.controlSize
}

func (c *buildContext) formLayoutContext() FormLayout {
	if c == nil {
		return FormLayoutVertical
	}
	return c.formLayout
}

func (c *buildContext) formLabelWidthContext() float32 {
	if c == nil || !(c.formLabelWidth > 0) {
		return defaultFormLabelWidth
	}
	return c.formLabelWidth
}

func (c *buildContext) formReadOnlyContext() bool {
	return c != nil && c.formReadOnly
}

func (b *builder) controlSize() ControlSize {
	if b == nil {
		return ControlSizeRegular
	}
	return b.ctx.controlSizeContext()
}

func (b *builder) resolveControlSize(s *Style) ControlSize {
	if sz := s.controlSizeValue(); sz != ControlSizeInherit {
		return sz
	}
	return b.controlSize()
}

func (b *builder) formLayout() FormLayout {
	if b == nil {
		return FormLayoutVertical
	}
	return b.ctx.formLayoutContext()
}

func (b *builder) formLabelWidth() float32 {
	if b == nil {
		return defaultFormLabelWidth
	}
	return b.ctx.formLabelWidthContext()
}

func (b *builder) formReadOnly() bool {
	if b == nil {
		return false
	}
	return b.ctx.formReadOnlyContext()
}

func (b *builder) buildContextSnap() *buildContextSet {
	if b != nil && b.w != nil && b.w.app != nil {
		return b.w.app.buildContextSnapshot()
	}
	return &defaultBuildContextSet
}

func normalizeBuildContext(next buildContext, sc *buildContextSet) *buildContext {
	if next == (buildContext{}) {
		return nil
	}
	if next == *defaultBuildContextSet.horizontal {
		return defaultBuildContextSet.horizontal
	}
	if next == *defaultBuildContextSet.vertical {
		return defaultBuildContextSet.vertical
	}
	if sc != nil && sc.version != 0 {
		switch next {
		case *sc.root:
			return sc.root
		case *sc.horizontal:
			return sc.horizontal
		case *sc.vertical:
			return sc.vertical
		}
	}
	return new(next)
}

func (b *builder) withStoredControlSize(sz ControlSize) *buildContext {
	stored := normalizeStoredControlSize(sz)
	var cur ControlSize
	if b.ctx != nil {
		cur = b.ctx.controlSize
	}
	if cur == stored {
		return b.ctx
	}
	sc := b.buildContextSnap()
	var next buildContext
	if b.ctx != nil {
		next = *b.ctx
	} else {
		next.stringsVersion = sc.version
	}
	next.controlSize = stored
	return normalizeBuildContext(next, sc)
}

func (b *builder) withControlSize(sz ControlSize) *buildContext {
	if sz == ControlSizeInherit {
		return b.ctx
	}
	return b.withStoredControlSize(sz)
}

func (b *builder) withFormContext(layout FormLayout, labelWidth float32, readOnly bool) *buildContext {
	if layout != FormLayoutHorizontal {
		layout = FormLayoutVertical
	}
	storedWidth := float32(0)
	if layout == FormLayoutHorizontal && labelWidth > 0 && finite(labelWidth) && labelWidth != defaultFormLabelWidth {
		storedWidth = labelWidth
	}
	var curLayout FormLayout
	var curWidth float32
	var curRO bool
	if b.ctx != nil {
		curLayout = b.ctx.formLayout
		curWidth = b.ctx.formLabelWidth
		curRO = b.ctx.formReadOnly
	}
	if curLayout == layout && curWidth == storedWidth && curRO == readOnly {
		return b.ctx
	}
	sc := b.buildContextSnap()
	var next buildContext
	if b.ctx != nil {
		next = *b.ctx
	} else {
		next.stringsVersion = sc.version
	}
	next.formLayout = layout
	next.formLabelWidth = storedWidth
	next.formReadOnly = readOnly
	return normalizeBuildContext(next, sc)
}

// withoutFormContext returns a context that clears enclosing Form layout and
// read-only state while preserving ControlSize, Theme, and Strings version.
func (b *builder) withoutFormContext() *buildContext {
	return b.withFormContext(FormLayoutVertical, 0, false)
}

type elemOuterControlSize struct {
	parent   *node
	outer    ControlSize
	consumed bool
}

// pushElementControlSize applies an explicit ControlSize declared on a
// non-container element before lowering it so derived children and layers
// inherit it, while recording the enclosing density so active state styles
// resetting ControlSize back to ControlSizeInherit restore the ancestor value.
func (b *builder) pushElementControlSize(el Element, parent *node) (*buildContext, bool) {
	switch el.(type) {
	case *DivElement, *FormElement, *GroupBoxElement, *CardElement:
		return b.ctx, false
	}
	bo, ok := el.(baseOf)
	if !ok || isNilElement(el) {
		return b.ctx, false
	}
	prev, pushed := b.pushStyleControlSize(&bo.baseRef().style)
	if !pushed {
		return prev, false
	}
	var outer ControlSize
	if prev != nil {
		outer = prev.controlSize
	}
	s := b.fieldScratch()
	s.outerControlSizes = append(s.outerControlSizes, elemOuterControlSize{parent: parent, outer: outer})
	return prev, true
}

func (b *builder) popElementControlSize(prev *buildContext) {
	b.ctx = prev
	if b.fields != nil && len(b.fields.outerControlSizes) > 0 {
		last := len(b.fields.outerControlSizes) - 1
		b.fields.outerControlSizes[last] = elemOuterControlSize{}
		b.fields.outerControlSizes = b.fields.outerControlSizes[:last]
	}
}

func (b *builder) applyContainerControlSize(parent *node, s *Style) (*buildContext, bool) {
	if b.fields == nil || len(b.fields.outerControlSizes) == 0 {
		return b.pushStyleControlSize(s)
	}
	top := &b.fields.outerControlSizes[len(b.fields.outerControlSizes)-1]
	if top.consumed || top.parent != parent {
		return b.pushStyleControlSize(s)
	}
	top.consumed = true
	if s.controlSizeValue() != ControlSizeInherit {
		return b.pushStyleControlSize(s)
	}
	prev := b.ctx
	b.ctx = b.withStoredControlSize(top.outer)
	return prev, b.ctx != prev
}

func (b *builder) pushStyleControlSize(s *Style) (*buildContext, bool) {
	sz := s.controlSizeValue()
	if sz == ControlSizeInherit {
		return b.ctx, false
	}
	prev := b.ctx
	b.ctx = b.withControlSize(sz)
	return prev, b.ctx != prev
}
