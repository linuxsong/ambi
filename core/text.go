package core

import (
	"math"

	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/text"
)

// TextElement describes a leaf text node rendered via internal/text.
type TextElement struct {
	content   string
	style     styleChain
	paint     *PaintBindings
	ref       *Ref
	id        string
	scopeID   string
	key       string
	globalKey GlobalKey
	private   bool
}

func (*TextElement) isElement() {}

func (t *TextElement) isNilElem() bool { return t == nil }

// Text constructs a static text leaf element displaying content.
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

// Paint attaches dynamic paint-only bindings lazily; an empty PaintBindings clears them.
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

// Ref binds r to the reconciled NodeID of this text node.
func (t *TextElement) Ref(r *Ref) *TextElement {
	if t == nil {
		return nil
	}
	t.ref = r
	return t
}

// Private marks this text node as privacy-sensitive.
func (t *TextElement) Private() *TextElement {
	if t == nil {
		return nil
	}
	t.private = true
	return t
}

// ID sets the explicit external node ID of this text node.
func (t *TextElement) ID(id string) *TextElement {
	if t == nil {
		return nil
	}
	t.id = id
	return t
}

// Key sets the explicit reconciliation key (allowing '/') of this text node.
func (t *TextElement) Key(key string) *TextElement {
	if t == nil {
		return nil
	}
	t.key = key
	return t
}

// GlobalKey sets the cross-parent migration key of this text node.
func (t *TextElement) GlobalKey(key GlobalKey) *TextElement {
	if t == nil {
		return nil
	}
	t.globalKey = key
	return t
}

// ScopeID establishes a descendant semantic path namespace on this text node.
func (t *TextElement) ScopeID(scope string) *TextElement {
	if t == nil {
		return nil
	}
	t.scopeID = scope
	return t
}

type textCold struct {
	content        string
	redacted       bool
	fontSize       float32
	lineHeight     float32
	weight         Weight
	color          ResolvedColor
	underline      UnderlineStyle
	textAlign      Align
	maxLines       int
	truncate       bool
	overflowWrap   OverflowWrap
	lang           langID
	family         familyID
	para           *text.Paragraph
	leaf           *textLeaf
	lastScale      float32
	lastMaxWidth   float32
	lastWrap       bool
	lastBreakWords bool
}

func (tc *textCold) buildTextStyle(scale float32, rtl bool) text.Style {
	if !(scale > 0) || !isFinite(scale) {
		scale = 1
	}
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

func (tc *textCold) layoutOptions(maxWidthPx float32, wrap bool, scale float32) text.LayoutOptions {
	if !(scale > 0) || !isFinite(scale) {
		scale = 1
	}
	opt := text.LayoutOptions{
		MaxWidth: maxWidthPx,
		Wrap:     wrap,
		MaxLines: tc.maxLines,
		Ellipsis: tc.truncate || tc.maxLines > 0,
	}
	if tc.overflowWrap == OverflowWrapAnywhere || tc.overflowWrap == OverflowWrapBreakWord {
		opt.BreakWords = true
	}
	if tc.lineHeight > 0 && isFinite(tc.lineHeight) {
		opt.LineHeight = tc.fontSize * tc.lineHeight * scale
	}
	return opt
}

func (tc *textCold) metricsChanged(other textCold) bool {
	return tc.content != other.content ||
		tc.redacted != other.redacted ||
		tc.fontSize != other.fontSize ||
		tc.lineHeight != other.lineHeight ||
		tc.weight != other.weight ||
		tc.textAlign != other.textAlign ||
		tc.maxLines != other.maxLines ||
		tc.truncate != other.truncate ||
		tc.overflowWrap != other.overflowWrap ||
		tc.lang != other.lang ||
		tc.family != other.family
}

type textLeaf struct {
	tree   *treeStore
	nodeID NodeID
}

func (l *textLeaf) Sizing() layout.LeafSizing {
	return layout.LeafSizingHeightForWidth
}

func (l *textLeaf) Measure(known layout.Size[float32], available layout.Size[layout.AvailableSpace]) layout.Size[float32] {
	if l == nil || l.tree == nil {
		return layout.Size[float32]{}
	}
	n := l.tree.resolve(l.nodeID)
	if n == nil || n.cold == nil || n.cold.text == nil || l.tree.fonts == nil {
		return layout.Size[float32]{}
	}
	tc := n.cold.text
	scale := l.tree.scale
	if !(scale > 0) || !isFinite(scale) {
		scale = 1
	}
	display := tc.content
	if tc.redacted {
		display = ""
	}
	st := tc.buildTextStyle(scale, n.effectiveLayoutDir() == LayoutDirectionRightToLeft)
	maxWidthPx, wrap, breakWords := resolveTextWidthConstraint(known.Width, available.Width, scale, tc)
	if tc.truncate {
		wrap = false
	}
	opt := tc.layoutOptions(maxWidthPx, wrap, scale)
	opt.BreakWords = breakWords
	para := l.tree.fonts.Layout(display, st, opt)
	tc.para = para
	tc.lastScale = scale
	tc.lastMaxWidth = maxWidthPx
	tc.lastWrap = wrap
	tc.lastBreakWords = breakWords
	w := float32(math.Ceil(float64(para.Width / scale)))
	h := float32(math.Ceil(float64(para.Height / scale)))
	if display == "" {
		w = 0
		if h == 0 {
			m := l.tree.fonts.Metrics(st)
			if tc.lineHeight > 0 && isFinite(tc.lineHeight) {
				h = float32(math.Ceil(float64(tc.fontSize * tc.lineHeight)))
			} else {
				h = float32(math.Ceil(float64(m.LineHeight / scale)))
			}
		}
	}
	return layout.Size[float32]{Width: w, Height: h}
}

func (l *textLeaf) Baselines(content layout.Size[float32]) layout.LeafBaselines {
	if l == nil || l.tree == nil {
		return layout.LeafBaselines{}
	}
	n := l.tree.resolve(l.nodeID)
	if n == nil || n.cold == nil || n.cold.text == nil || n.cold.text.para == nil {
		return layout.LeafBaselines{}
	}
	scale := l.tree.scale
	if !(scale > 0) || !isFinite(scale) {
		scale = 1
	}
	b := n.cold.text.para.Baseline / scale
	if b > content.Height && content.Height > 0 {
		b = content.Height
	}
	return layout.LeafBaselines{First: b, Last: b, HasFirst: true, HasLast: true}
}

func resolveTextWidthConstraint(knownW float32, availW layout.AvailableSpace, scale float32, tc *textCold) (maxWidthPx float32, wrap, breakWords bool) {
	breakWords = tc.overflowWrap == OverflowWrapAnywhere || tc.overflowWrap == OverflowWrapBreakWord
	if !math.IsNaN(float64(knownW)) {
		if knownW <= 0 {
			return 1, true, tc.overflowWrap == OverflowWrapAnywhere
		}
		return knownW * scale, true, breakWords
	}
	switch availW.Kind {
	case layout.AvailableDefinite:
		if availW.Value <= 0 {
			return 1, true, tc.overflowWrap == OverflowWrapAnywhere
		}
		return availW.Value * scale, true, breakWords
	case layout.AvailableMinContent:
		return 1, true, tc.overflowWrap == OverflowWrapAnywhere
	case layout.AvailableMaxContent:
		return 0, false, breakWords
	default:
		return 0, false, breakWords
	}
}

var (
	_ Element           = (*TextElement)(nil)
	_ nilCheckable      = (*TextElement)(nil)
	_ layout.SizingLeaf = (*textLeaf)(nil)
)
