package ui

import "math"

const defaultFormLabelWidth float32 = 120

// controlMetrics holds density-derived default dimensions for built-in controls
// under a resolved Theme, ControlSize, and TextScale.
type controlMetrics struct {
	baseHeight       float32
	minHeight        float32
	fontSize         float32
	buttonPadX       float32
	subtlePadX       float32
	fieldPadX        float32
	selectPadX       float32
	gap              float32
	radius           float32
	checkboxSize     float32
	switchWidth      float32
	switchHeight     float32
	checkboxMinH     float32
	menuRowMinH      float32
	calendarCellSize float32
	scale            float32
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
	if !(baseH > 0) || nan(baseH) || math.IsInf(float64(baseH), 0) {
		baseH = 30
	}
	baseFont := resolveThemeFontSize(th)
	baseRadius := th.Radius
	if baseRadius < 0 || nan(baseRadius) || math.IsInf(float64(baseRadius), 0) {
		baseRadius = 0
	}
	scale := float32(1)
	if textScale > 1 && !nan(textScale) && !math.IsInf(float64(textScale), 0) {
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
		m.checkboxMinH = roundControlPx(18 * scale)
		m.menuRowMinH = roundControlPx(24 * scale)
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
		m.checkboxMinH = roundControlPx(24 * scale)
		m.menuRowMinH = roundControlPx(34 * scale)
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
		m.checkboxMinH = roundControlPx(20 * scale)
		m.menuRowMinH = roundControlPx(28 * scale)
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

func (b *builder) withControlSize(sz ControlSize) *buildContext {
	if sz == ControlSizeInherit {
		return b.ctx
	}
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

func (b *builder) withFormContext(layout FormLayout, labelWidth float32, readOnly bool) *buildContext {
	if layout != FormLayoutHorizontal {
		layout = FormLayoutVertical
	}
	storedWidth := float32(0)
	if layout == FormLayoutHorizontal && labelWidth > 0 && !nan(labelWidth) && !math.IsInf(float64(labelWidth), 0) && labelWidth != defaultFormLabelWidth {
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

// pushElementControlSize applies an explicit ControlSize declared on a
// non-Div element before lowering it so derived children and layers inherit it.
func (b *builder) pushElementControlSize(el Element) (*buildContext, bool) {
	if _, isDiv := el.(*DivElement); isDiv {
		return b.ctx, false
	}
	bo, ok := el.(baseOf)
	if !ok || isNilElement(el) {
		return b.ctx, false
	}
	return b.pushStyleControlSize(&bo.baseRef().style)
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
