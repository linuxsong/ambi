package core

import (
	"math"

	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/text"
)

// TextElement describes a text leaf node produced by Text or Rich.
type TextElement struct {
	content    string
	spans      []TextSpan
	style      styleChain
	paint      *PaintBindings
	ref        *Ref
	id         string
	scopeID    string
	key        string
	globalKey  GlobalKey
	hasKey     bool
	private    bool
	selectable bool
}

func (*TextElement) isElement() {}

func (t *TextElement) isNilElem() bool { return t == nil }

// Text constructs a text element displaying content.
func Text(content string) *TextElement {
	return &TextElement{content: content}
}

// Style appends immutable styles left-to-right onto t, skipping zero styles.
func (t *TextElement) Style(styles ...Style) *TextElement {
	if t == nil {
		return nil
	}
	for _, s := range styles {
		t.style.appendStyle(s)
	}
	return t
}

// Paint attaches dynamic paint-only bindings; an empty PaintBindings clears them.
func (t *TextElement) Paint(b PaintBindings) *TextElement {
	if t == nil {
		return nil
	}
	if b.isEmpty() {
		t.paint = nil
		return t
	}
	cp := b
	t.paint = &cp
	return t
}

// Ref binds r to the reconciled NodeID of this text element.
func (t *TextElement) Ref(r *Ref) *TextElement {
	if t == nil {
		return nil
	}
	t.ref = r
	return t
}

// Private marks this text element as privacy-sensitive.
func (t *TextElement) Private() *TextElement {
	if t == nil {
		return nil
	}
	t.private = true
	return t
}

// Selectable enables standalone read-only text selection on this TextElement.
// Inside an enclosing SelectionScope (without SelectionExcluded) it participates
// in the enclosing scope. Nil-receiver safe.
func (t *TextElement) Selectable() *TextElement {
	if t == nil {
		return nil
	}
	t.selectable = true
	return t
}

// ID sets the explicit external node ID of this text element.
func (t *TextElement) ID(id string) *TextElement {
	if t == nil {
		return nil
	}
	t.id = id
	return t
}

// ScopeID establishes a descendant semantic path namespace on this text element.
func (t *TextElement) ScopeID(scope string) *TextElement {
	if t == nil {
		return nil
	}
	t.scopeID = scope
	return t
}

// Key sets the explicit reconciliation key (allowing '/') of this text element.
func (t *TextElement) Key(key string) *TextElement {
	if t == nil {
		return nil
	}
	t.key = key
	t.hasKey = true
	return t
}

// GlobalKey sets the cross-parent migration key of this text element.
func (t *TextElement) GlobalKey(key GlobalKey) *TextElement {
	if t == nil {
		return nil
	}
	t.globalKey = key
	return t
}

var (
	_ Element           = (*TextElement)(nil)
	_ nilCheckable      = (*TextElement)(nil)
	_ layout.SizingLeaf = (*textLeaf)(nil)
)

func normalizeScale(scale float32) float32 {
	if !(scale > 0) || !isFinite(scale) {
		return 1
	}
	return scale
}

func (tc *textCold) buildTextStyle(scale float32, rtl bool) text.Style {
	scale = normalizeScale(scale)
	fontSize := tc.fontSize
	if !(fontSize > 0) || !isFinite(fontSize) {
		fontSize = defaultFontSize
	}
	var fam string
	if tc.family != 0 {
		fam = tc.family.String()
	}
	var lang string
	if tc.lang != 0 {
		lang = tc.lang.String()
	}
	w := text.Weight(tc.weight)
	if w == 0 {
		w = text.WeightRegular
	}
	return text.Style{
		Size:                fontSize * scale,
		Weight:              w,
		Mono:                tc.family == monoGenericID && monoGenericID != 0,
		FallbackRightToLeft: rtl,
		Scale:               scale,
		Lang:                lang,
		Family:              fam,
	}
}

func (tc *textCold) layoutOptions(maxWidthPx float32, wrap, breakWords bool, scale float32) text.LayoutOptions {
	scale = normalizeScale(scale)
	opt := text.LayoutOptions{
		MaxWidth:   maxWidthPx,
		Wrap:       wrap,
		BreakWords: breakWords,
		MaxLines:   tc.maxLines,
		Ellipsis:   tc.truncate || tc.maxLines > 0,
	}
	if tc.lineHeight > 0 && isFinite(tc.lineHeight) {
		opt.LineHeight = tc.fontSize * tc.lineHeight * scale
	}
	return opt
}

func (tc *textCold) metricsChanged(other textCold) bool {
	return tc.content != other.content ||
		tc.fontSize != other.fontSize ||
		tc.lineHeight != other.lineHeight ||
		tc.weight != other.weight ||
		tc.textAlign != other.textAlign ||
		tc.maxLines != other.maxLines ||
		tc.truncate != other.truncate ||
		tc.overflowWrap != other.overflowWrap ||
		tc.lang != other.lang ||
		tc.family != other.family ||
		tc.redacted != other.redacted
}

func (tc *textCold) layoutCached(fonts *text.FontSystem, mode textWidthMode, layoutW, maxWidthPx, scale float32, wrap, breakWords, rtl bool) *text.Paragraph {
	if fonts == nil {
		return nil
	}
	if tc.para != nil &&
		tc.lastWidthMode == mode &&
		tc.layoutW == layoutW &&
		tc.lastScale == scale &&
		tc.lastMaxWidth == maxWidthPx &&
		tc.lastWrap == wrap &&
		tc.lastBreakWords == breakWords &&
		tc.lastRTL == rtl {
		return tc.para
	}
	st := tc.buildTextStyle(scale, rtl)
	opt := tc.layoutOptions(maxWidthPx, wrap, breakWords, scale)
	content := tc.content
	if tc.redacted {
		content = ""
	}
	var para *text.Paragraph
	if tc.rich != nil && len(tc.rich.spans) > 0 && !tc.redacted {
		tc.rich.runsScratch = buildTextRuns(tc.rich.spans, scale, tc.rich.runsScratch[:0])
		para = fonts.LayoutRuns(content, tc.rich.runsScratch, st, opt)
	} else {
		para = fonts.Layout(content, st, opt)
	}
	tc.para = para
	tc.lastWidthMode = mode
	tc.layoutW = layoutW
	tc.lastScale = scale
	tc.lastMaxWidth = maxWidthPx
	tc.lastWrap = wrap
	tc.lastBreakWords = breakWords
	tc.lastRTL = rtl
	return para
}

func (p *framePipeline) layoutTextForWidth(n *RenderNode, contentW, scale float32) {
	if n == nil || n.cold == nil || n.cold.text == nil || p.fonts == nil {
		return
	}
	tc := n.cold.text
	scale = normalizeScale(scale)
	rtl := n.effectiveLayoutDir() == LayoutDirectionRightToLeft
	normW := max(contentW, 0)
	wrap := !tc.truncate
	breakWords := tc.overflowWrap == OverflowWrapAnywhere || tc.overflowWrap == OverflowWrapBreakWord
	// internal/text treats MaxWidth <= 0 as unbounded; clamp non-positive widths to 1 px.
	// Definite widths keep OverflowWrapBreakWord enabled (only MinContent disables it).
	maxWidthPx := normW * scale
	if normW <= 0 {
		maxWidthPx = 1
	}
	tc.layoutCached(p.fonts, textWidthDefinite, normW, maxWidthPx, scale, wrap, breakWords, rtl)
}

type textLeaf struct {
	pipeline *framePipeline
	nodeID   NodeID
}

func (l *textLeaf) Sizing() layout.LeafSizing {
	return layout.LeafSizingHeightForWidth
}

func (l *textLeaf) Measure(known layout.Size[float32], available layout.Size[layout.AvailableSpace]) layout.Size[float32] {
	if l == nil || l.pipeline == nil || l.pipeline.tree == nil || l.pipeline.fonts == nil {
		return layout.Size[float32]{}
	}
	n := l.pipeline.tree.arena.resolve(l.nodeID)
	if n == nil || n.cold == nil || n.cold.text == nil {
		return layout.Size[float32]{}
	}
	app := l.pipeline.tree.app
	trackPhase := l.pipeline.shouldTrackPhase()
	var prevPhase framePhase
	if trackPhase {
		prevPhase = app.phase
		app.phase = phaseMeasure
	}
	defer func() {
		r := recover()
		if trackPhase {
			app.phase = prevPhase
			app.exitDeferralScope(r == nil)
		}
		if r != nil {
			if isUncatchablePanic(r) {
				panic(r)
			}
			panic(phaseErrorPanic{nodeID: l.nodeID, err: recoveredToError(r)})
		}
	}()
	if hook := l.pipeline.tree.leafMeasureHook; hook != nil {
		if sz, handled := hook(l.nodeID, known, available); handled {
			return sz
		}
	}
	tc := n.cold.text
	if tc.redacted {
		return layout.Size[float32]{}
	}
	scale := normalizeScale(l.pipeline.layoutScale)
	rtl := n.effectiveLayoutDir() == LayoutDirectionRightToLeft
	mode, layoutW, maxWidthPx, wrap, breakWords := resolveTextWidthConstraint(known.Width, available.Width, scale, tc)
	if tc.truncate {
		wrap = false
	}
	para := tc.layoutCached(l.pipeline.fonts, mode, layoutW, maxWidthPx, scale, wrap, breakWords, rtl)
	if para == nil {
		return layout.Size[float32]{}
	}
	w := float32(math.Ceil(float64(para.Width / scale)))
	h := float32(math.Ceil(float64(para.Height / scale)))
	if tc.content == "" {
		w = 0
		if h == 0 {
			if tc.lineHeight > 0 && isFinite(tc.lineHeight) {
				h = float32(math.Ceil(float64(tc.fontSize * tc.lineHeight)))
			} else {
				m := l.pipeline.fonts.Metrics(tc.buildTextStyle(scale, rtl))
				h = float32(math.Ceil(float64(m.LineHeight / scale)))
			}
		}
	}
	return layout.Size[float32]{Width: w, Height: h}
}

func (l *textLeaf) Baselines(content layout.Size[float32]) layout.LeafBaselines {
	if l == nil || l.pipeline == nil || l.pipeline.tree == nil {
		return layout.LeafBaselines{}
	}
	n := l.pipeline.tree.arena.resolve(l.nodeID)
	if n == nil || n.cold == nil || n.cold.text == nil {
		return layout.LeafBaselines{}
	}
	app := l.pipeline.tree.app
	trackPhase := l.pipeline.shouldTrackPhase()
	var prevPhase framePhase
	if trackPhase {
		prevPhase = app.phase
		app.phase = phaseMeasure
	}
	defer func() {
		r := recover()
		if trackPhase {
			app.phase = prevPhase
			app.exitDeferralScope(r == nil)
		}
		if r != nil {
			if isUncatchablePanic(r) {
				panic(r)
			}
			panic(phaseErrorPanic{nodeID: l.nodeID, err: recoveredToError(r)})
		}
	}()
	if n.cold.text.redacted {
		return layout.LeafBaselines{}
	}
	scale := normalizeScale(l.pipeline.layoutScale)
	l.pipeline.layoutTextForWidth(n, content.Width, scale)
	if n.cold.text.para == nil {
		return layout.LeafBaselines{}
	}
	b := n.cold.text.para.Baseline / scale
	if b > content.Height && content.Height > 0 {
		b = content.Height
	}
	return layout.LeafBaselines{First: b, Last: b, HasFirst: true, HasLast: true}
}

func resolveTextWidthConstraint(knownW float32, availW layout.AvailableSpace, scale float32, tc *textCold) (mode textWidthMode, layoutW, maxWidthPx float32, wrap, breakWords bool) {
	breakWords = tc.overflowWrap == OverflowWrapAnywhere || tc.overflowWrap == OverflowWrapBreakWord
	if !math.IsNaN(float64(knownW)) {
		normW := max(knownW, 0)
		maxW := normW * scale
		if normW <= 0 {
			maxW = 1
		}
		return textWidthDefinite, normW, maxW, true, breakWords
	}
	switch availW.Kind {
	case layout.AvailableDefinite:
		normW := max(availW.Value, 0)
		maxW := normW * scale
		if normW <= 0 {
			maxW = 1
		}
		return textWidthDefinite, normW, maxW, true, breakWords
	case layout.AvailableMinContent:
		return textWidthMinContent, 0, 1, true, tc.overflowWrap == OverflowWrapAnywhere
	case layout.AvailableMaxContent:
		return textWidthMaxContent, 0, 0, false, breakWords
	default:
		return textWidthMaxContent, 0, 0, false, breakWords
	}
}
