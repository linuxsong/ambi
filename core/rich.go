package core

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

// SpanRole classifies the inline semantic role of a TextSpan within a Rich paragraph.
// Visual methods (.Bold, .Italic, .Mono) never auto-derive SpanRole.
type SpanRole uint8

const (
	SpanRoleNone SpanRole = iota
	SpanRoleCode
	SpanRoleEmphasis
	SpanRoleStrong
	SpanRoleMark
	SpanRoleInsertion
	SpanRoleDeletion
)

// String returns the canonical lowercase semantic role name, or "" for SpanRoleNone.
func (r SpanRole) String() string {
	switch r {
	case SpanRoleCode:
		return "code"
	case SpanRoleEmphasis:
		return "emphasis"
	case SpanRoleStrong:
		return "strong"
	case SpanRoleMark:
		return "mark"
	case SpanRoleInsertion:
		return "insertion"
	case SpanRoleDeletion:
		return "deletion"
	default:
		return ""
	}
}

// InlineSemanticSpan describes a UTF-8 byte range [Start, End) within the
// owning node's final semantic Label.
type InlineSemanticSpan struct {
	Start int
	End   int
	Role  SpanRole
}

type textSpanFlags uint8

const (
	spanFlagHasColor   textSpanFlags = 1 << 0 // bit 0: explicit TextColor set
	spanFlagItalic     textSpanFlags = 1 << 1 // bit 1: italic
	spanFlagUnderline  textSpanFlags = 1 << 2 // bit 2: explicit Underline(style) set (0 = inherit host tc.underline)
	spanFlagStrike     textSpanFlags = 1 << 3 // bit 3: reserved exclusively for Strikethrough
	spanUnderlineShift               = 4      // bits 4..6: 3-bit UnderlineStyle (0..4 valid: UnderlineNone..UnderlineWavy)
	spanUnderlineMask  textSpanFlags = 0x7 << spanUnderlineShift
)

// TextSpan is a 56-byte immutable-by-convention value (ptrdata == 24 B on 64-bit).
// Unset properties inherit from the owning TextElement.
type TextSpan struct {
	// Pointer prefix (24 B): text.ptr (0..8), text.len (8..16), extra (16..24).
	text  string
	extra *spanExtra

	// Pointer-free scalar tail (32 B):
	color        Color         // 24..44 (20 B)
	size         float32       // 44..48 (logical px; 0 inherits)
	weight       Weight        // 48..50 (uint16; 0 inherits)
	family       familyID      // 50..52 (uint16; 0 inherits)
	lang         langID        // 52..54 (uint16; 0 inherits)
	semanticRole SpanRole      // 54..55 (uint8)
	flags        textSpanFlags // 55..56 (uint8)
}

type spanExtra struct {
	box        *spanBox
	link       *spanLink
	altText    string
	hasAltText bool
}

type spanBox struct {
	bg          Color
	borderColor Color
	borderWidth float32
	radius      float32
	padX        float32
	padY        float32
	hasBg       bool
	hasBorder   bool
}

type spanLink struct {
	onClick    func(*Cx)
	actionCall ActionCall
	href       string
	child      int // 0-based link ordinal within owning Rich (assigned by Rich())
}

type richTextCold struct {
	spans           []TextSpan
	resolved        []resolvedSpanVisual
	accentColor     ResolvedColor
	linkHoverColor  ResolvedColor
	maxBoxPadY      float32
	maxBoxBorderW   float32
	hasVisibleBox   bool
	semLabel        string
	inlineSemantics []InlineSemanticSpan
	hasAltText      bool
	runsScratch     []text.Run
}

type resolvedSpanVisual struct {
	textColor    ResolvedColor
	bgColor      ResolvedColor
	borderColor  ResolvedColor
	underline    UnderlineStyle
	hasTextColor bool
	hasBg        bool
	hasBorder    bool
}

type textLinkCold struct {
	spanIndex int    // index into parent textCold.rich.spans
	linkIndex int    // 0-based link ordinal within parent Rich (drives syntheticSeg "link<N>")
	label     string // projected semantic text of this link span (respecting AlternativeText)
	href      string // optional URL metadata (exported as SemNode.Value)
	hits      []Rect // Phase 3a visual piece rects in logical coords (content space under Scroller)
}

var errHrefOpenUnsupported = fmt.Errorf("core: open URL: %w", ErrUnsupported)

func defaultHrefClick(cx *Cx) {
	if cx == nil {
		return
	}
	if cx.win != nil {
		cx.win.reportWindowError(errHrefOpenUnsupported)
		return
	}
	if cx.app != nil {
		cx.app.recordAppError(errHrefOpenUnsupported)
	}
}

// Span constructs an inline TextSpan with the given display text.
func Span(content string) TextSpan {
	return TextSpan{text: content}
}

// Rich constructs a rich text element from inline spans. Empty-text spans are
// skipped; if no non-empty spans remain, Rich returns an empty TextElement.
func Rich(spans ...TextSpan) *TextElement {
	nonEmpty := 0
	totalBytes := 0
	for i := range spans {
		if spans[i].text != "" {
			nonEmpty++
			totalBytes += len(spans[i].text)
		}
	}
	if nonEmpty == 0 {
		return &TextElement{}
	}
	out := make([]TextSpan, 0, nonEmpty)
	var sb strings.Builder
	sb.Grow(totalBytes)
	linkOrd := 0
	for i := range spans {
		sp := spans[i]
		if sp.text == "" {
			continue
		}
		if sp.isLink() {
			lk := editSpanLink(&sp)
			lk.child = linkOrd
			linkOrd++
		}
		sb.WriteString(sp.text)
		out = append(out, sp)
	}
	return &TextElement{
		content: sb.String(),
		spans:   out,
	}
}

func sanitizeNonNegFinite(v float32) float32 {
	if !isFinite(v) || v <= 0 {
		return 0
	}
	return v
}

func editSpanExtra(s *TextSpan) *spanExtra {
	if s.extra == nil {
		s.extra = &spanExtra{}
		return s.extra
	}
	cp := *s.extra
	s.extra = &cp
	return s.extra
}

func editSpanBox(s *TextSpan) *spanBox {
	ex := editSpanExtra(s)
	if ex.box == nil {
		ex.box = &spanBox{}
		return ex.box
	}
	cp := *ex.box
	ex.box = &cp
	return ex.box
}

func editSpanLink(s *TextSpan) *spanLink {
	ex := editSpanExtra(s)
	if ex.link == nil {
		ex.link = &spanLink{}
		return ex.link
	}
	cp := *ex.link
	ex.link = &cp
	return ex.link
}

func (s TextSpan) box() *spanBox {
	if s.extra == nil {
		return nil
	}
	return s.extra.box
}

func (s TextSpan) boxPadX() float32 {
	if bx := s.box(); bx != nil {
		return bx.padX
	}
	return 0
}

func (s TextSpan) isLink() bool {
	if s.extra == nil || s.extra.link == nil {
		return false
	}
	lk := s.extra.link
	return lk.onClick != nil || !isEmptyActionCall(lk.actionCall) || lk.href != ""
}

func (s TextSpan) hasAltText() bool {
	return s.extra != nil && s.extra.hasAltText
}

func (s TextSpan) altText() string {
	if s.extra == nil {
		return ""
	}
	return s.extra.altText
}

func (s TextSpan) semanticText() string {
	if s.hasAltText() {
		return s.extra.altText
	}
	return s.text
}

func (s TextSpan) linkHref() string {
	if s.extra == nil || s.extra.link == nil {
		return ""
	}
	return s.extra.link.href
}

func (s TextSpan) underlineDecl() (UnderlineStyle, bool) {
	if s.flags&spanFlagUnderline == 0 {
		return UnderlineNone, false
	}
	return UnderlineStyle((s.flags & spanUnderlineMask) >> spanUnderlineShift), true
}

// Bold sets the span font weight to Bold.
func (s TextSpan) Bold() TextSpan {
	s.weight = Bold
	return s
}

// FontWeight sets the span font weight; zero inherits from the owning TextElement.
func (s TextSpan) FontWeight(w Weight) TextSpan {
	s.weight = w
	return s
}

// Italic enables italic styling on the span.
func (s TextSpan) Italic() TextSpan {
	s.flags |= spanFlagItalic
	return s
}

// Mono selects the generic monospace font family for the span.
func (s TextSpan) Mono() TextSpan {
	s.family = monoFamilyID()
	return s
}

// FontFamily sets the span font family; the zero value inherits from the owning TextElement.
func (s TextSpan) FontFamily(f FontFamily) TextSpan {
	s.family = f.id
	return s
}

// FontSize sets the span font size in logical pixels; non-positive or non-finite values inherit.
func (s TextSpan) FontSize(size float32) TextSpan {
	s.size = sanitizeNonNegFinite(size)
	return s
}

// Lang sets the BCP 47 language tag for the span; "" inherits from the owning TextElement.
func (s TextSpan) Lang(tag string) TextSpan {
	s.lang = internLang(tag)
	return s
}

// TextColor sets the span foreground color.
func (s TextSpan) TextColor(c Color) TextSpan {
	s.color = sanitizeColor(c)
	s.flags |= spanFlagHasColor
	return s
}

// Underline explicitly sets the span underline style, overriding the host underline.
func (s TextSpan) Underline(style UnderlineStyle) TextSpan {
	if style > UnderlineWavy {
		style = UnderlineNone
	}
	s.flags = (s.flags &^ spanUnderlineMask) | spanFlagUnderline | (textSpanFlags(style) << spanUnderlineShift)
	return s
}

// Strikethrough enables a strike-through line across the span.
func (s TextSpan) Strikethrough() TextSpan {
	s.flags |= spanFlagStrike
	return s
}

// Background sets the inline decoration box background color.
func (s TextSpan) Background(c Color) TextSpan {
	bx := editSpanBox(&s)
	bx.bg = sanitizeColor(c)
	bx.hasBg = true
	return s
}

// Border sets the inline decoration box border width (logical px) and color.
func (s TextSpan) Border(width float32, c Color) TextSpan {
	bx := editSpanBox(&s)
	w := sanitizeNonNegFinite(width)
	if w <= 0 {
		bx.borderWidth = 0
		bx.borderColor = Color{}
		bx.hasBorder = false
		return s
	}
	bx.borderWidth = w
	bx.borderColor = sanitizeColor(c)
	bx.hasBorder = true
	return s
}

// Radius sets the inline decoration box corner radius in logical pixels.
func (s TextSpan) Radius(r float32) TextSpan {
	bx := editSpanBox(&s)
	bx.radius = sanitizeRadius(r)
	return s
}

// Padding sets both horizontal and vertical inline decoration box padding in logical pixels.
func (s TextSpan) Padding(v float32) TextSpan {
	p := sanitizeNonNegFinite(v)
	bx := editSpanBox(&s)
	bx.padX = p
	bx.padY = p
	return s
}

// PaddingX sets horizontal inline decoration box padding (slice logical start & end) in logical pixels.
func (s TextSpan) PaddingX(v float32) TextSpan {
	bx := editSpanBox(&s)
	bx.padX = sanitizeNonNegFinite(v)
	return s
}

// PaddingY sets vertical inline decoration box padding (visual top & bottom) in logical pixels.
func (s TextSpan) PaddingY(v float32) TextSpan {
	bx := editSpanBox(&s)
	bx.padY = sanitizeNonNegFinite(v)
	return s
}

// SemanticRole assigns an inline semantic role to the span without affecting visuals.
func (s TextSpan) SemanticRole(role SpanRole) TextSpan {
	if role > SpanRoleDeletion {
		role = SpanRoleNone
	}
	s.semanticRole = role
	return s
}

// AlternativeText replaces this span's contribution to semantic labels (including empty string "").
func (s TextSpan) AlternativeText(alt string) TextSpan {
	ex := editSpanExtra(&s)
	ex.altText = alt
	ex.hasAltText = true
	return s
}

// Link marks this span as an interactive inline link invoked via onClick.
func (s TextSpan) Link(onClick func(*Cx)) TextSpan {
	lk := editSpanLink(&s)
	lk.onClick = onClick
	return s
}

// LinkAction marks this span as an interactive inline link dispatching call.
func (s TextSpan) LinkAction(call ActionCall) TextSpan {
	lk := editSpanLink(&s)
	lk.actionCall = call
	return s
}

// Href attaches a URL metadata value to an inline link span.
func (s TextSpan) Href(url string) TextSpan {
	lk := editSpanLink(&s)
	lk.href = url
	return s
}

func hasAnyLink(spans []TextSpan) bool {
	for i := range spans {
		if spans[i].isLink() {
			return true
		}
	}
	return false
}

func spanBoxVisualEqual(a, b *spanBox) bool {
	if a == b {
		return true
	}
	var av, bv spanBox
	if a != nil {
		av = *a
	}
	if b != nil {
		bv = *b
	}
	return av.hasBg == bv.hasBg &&
		av.bg == bv.bg &&
		av.hasBorder == bv.hasBorder &&
		av.borderColor == bv.borderColor &&
		math.Float32bits(av.borderWidth) == math.Float32bits(bv.borderWidth) &&
		math.Float32bits(av.radius) == math.Float32bits(bv.radius) &&
		math.Float32bits(av.padY) == math.Float32bits(bv.padY)
}

func diffRichSpans(oldSpans, nextSpans []TextSpan) (metricsDirty, visualDirty, boxExtentDirty, semDirty, linksDirty bool) {
	if len(oldSpans) != len(nextSpans) {
		return true, true, true, true, hasAnyLink(oldSpans) || hasAnyLink(nextSpans)
	}
	for i := range nextSpans {
		a, b := oldSpans[i], nextSpans[i]
		if a.text != b.text ||
			a.weight != b.weight ||
			a.family != b.family ||
			a.lang != b.lang ||
			math.Float32bits(a.size) != math.Float32bits(b.size) ||
			(a.flags&spanFlagItalic) != (b.flags&spanFlagItalic) ||
			math.Float32bits(a.boxPadX()) != math.Float32bits(b.boxPadX()) {
			metricsDirty = true
		}
		if (a.flags&^spanFlagItalic) != (b.flags&^spanFlagItalic) || a.color != b.color {
			visualDirty = true
		}
		if !spanBoxVisualEqual(a.box(), b.box()) {
			visualDirty = true
			boxExtentDirty = true
		}
		if a.text != b.text ||
			a.semanticRole != b.semanticRole ||
			a.hasAltText() != b.hasAltText() ||
			a.altText() != b.altText() ||
			a.linkHref() != b.linkHref() {
			semDirty = true
		}
		if a.isLink() != b.isLink() {
			linksDirty = true
		}
	}
	return metricsDirty, visualDirty, boxExtentDirty, semDirty, linksDirty
}

func projectRichSemanticOutput(content string, spans []TextSpan) (semLabel string, inline []InlineSemanticSpan, hasAlt bool) {
	for i := range spans {
		if spans[i].hasAltText() {
			hasAlt = true
			break
		}
	}
	if !hasAlt {
		semLabel = content
	} else {
		total := 0
		for i := range spans {
			total += len(spans[i].semanticText())
		}
		var sb strings.Builder
		sb.Grow(total)
		for i := range spans {
			sb.WriteString(spans[i].semanticText())
		}
		semLabel = sb.String()
	}

	off := 0
	for i := range spans {
		seg := spans[i].semanticText()
		if len(seg) == 0 {
			continue
		}
		if !utf8.ValidString(seg) {
			break
		}
		start, end := off, off+len(seg)
		off = end
		if spans[i].semanticRole != SpanRoleNone {
			inline = append(inline, InlineSemanticSpan{
				Start: start,
				End:   end,
				Role:  spans[i].semanticRole,
			})
		}
	}
	return semLabel, inline, hasAlt
}

func buildTextRuns(spans []TextSpan, scale, textScale float32, dst []text.Run) []text.Run {
	scale = normalizeScale(scale)
	textScale = normalizeScale(textScale)
	off := 0
	for i := range spans {
		sp := spans[i]
		off += len(sp.text)
		var sizePx float32
		if sp.size > 0 {
			sizePx = sp.size * textScale * scale
		}
		var lang string
		if sp.lang != 0 {
			lang = sp.lang.String()
		}
		var fam string
		if sp.family != 0 {
			fam = sp.family.String()
		}
		var padPx float32
		if bx := sp.box(); bx != nil && bx.padX > 0 {
			padPx = bx.padX * scale
		}
		dst = append(dst, text.Run{
			End:      off,
			Weight:   text.Weight(sp.weight),
			Mono:     sp.family == monoGenericID && monoGenericID != 0,
			Italic:   sp.flags&spanFlagItalic != 0,
			Size:     sizePx,
			Lang:     lang,
			Family:   fam,
			PadStart: padPx,
			PadEnd:   padPx,
		})
	}
	return dst
}

func resolveLinkHoverColor(th *Theme) ResolvedColor {
	accent := th.Accent.Resolve(th)
	textCol := th.Text.Resolve(th)
	if textCol.A > 0 {
		return accent.Mix(textCol, 0.18).WithAlpha(accent.A)
	}
	return accent
}

func resolveSingleSpanVisual(sp TextSpan, hostUnderline UnderlineStyle, th *Theme) (rv resolvedSpanVisual, visibleBox bool, padY, borderW float32) {
	if sp.flags&spanFlagHasColor != 0 {
		rv.hasTextColor = true
		rv.textColor = sp.color.Resolve(th)
	}
	if u, set := sp.underlineDecl(); set {
		rv.underline = u
	} else {
		rv.underline = hostUnderline
	}
	bx := sp.box()
	if bx == nil {
		return rv, false, 0, 0
	}
	if bx.hasBg {
		if bg := bx.bg.Resolve(th); bg.A > 0 {
			rv.bgColor = bg
			rv.hasBg = true
		}
	}
	if bx.hasBorder && bx.borderWidth > 0 {
		if bc := bx.borderColor.Resolve(th); bc.A > 0 {
			rv.borderColor = bc
			rv.hasBorder = true
		}
	}
	if !rv.hasBg && !rv.hasBorder {
		return rv, false, 0, 0
	}
	if rv.hasBorder {
		borderW = bx.borderWidth
	}
	return rv, true, bx.padY, borderW
}

func syncRichVisualsFromStyle(tc *textCold, th *Theme) (paintDirty, summaryDirty bool) {
	rc := tc.rich
	if rc == nil {
		return false, false
	}
	n := len(rc.spans)
	prevLen := len(rc.resolved)
	if prevLen != n {
		paintDirty = true
		summaryDirty = true
	}
	if cap(rc.resolved) < n {
		rc.resolved = make([]resolvedSpanVisual, n)
	} else {
		rc.resolved = rc.resolved[:n]
	}

	var hasVisibleBox bool
	var maxPadY, maxBorderW float32
	for i := range rc.spans {
		next, visBox, padY, borderW := resolveSingleSpanVisual(rc.spans[i], tc.underline, th)
		if visBox {
			hasVisibleBox = true
			maxPadY = max(maxPadY, padY)
			maxBorderW = max(maxBorderW, borderW)
		}
		if i < prevLen {
			prev := rc.resolved[i]
			if prev != next {
				paintDirty = true
				if (prev.underline == UnderlineWavy) != (next.underline == UnderlineWavy) {
					summaryDirty = true
				}
			}
		}
		rc.resolved[i] = next
	}

	nextAccent := th.Accent.Resolve(th)
	nextHover := resolveLinkHoverColor(th)
	if rc.accentColor != nextAccent || rc.linkHoverColor != nextHover {
		rc.accentColor = nextAccent
		rc.linkHoverColor = nextHover
		paintDirty = true
	}
	if rc.hasVisibleBox != hasVisibleBox ||
		math.Float32bits(rc.maxBoxPadY) != math.Float32bits(maxPadY) ||
		math.Float32bits(rc.maxBoxBorderW) != math.Float32bits(maxBorderW) {
		rc.hasVisibleBox = hasVisibleBox
		rc.maxBoxPadY = maxPadY
		rc.maxBoxBorderW = maxBorderW
		summaryDirty = true
	}
	return paintDirty, summaryDirty
}

func (t *treeStore) reconcilePlainTextCold(st *phase1State, node *RenderNode, c *nodeCold, content string) {
	detachedLinks := false
	if len(node.children) > 0 {
		for _, old := range node.children {
			st.queueSubtreeDetach(old)
		}
		clear(node.children)
		node.children = nil
		t.ids.dirty = true
		detachedLinks = true
	}
	if c.text == nil {
		c.text = &textCold{content: content}
		t.markDirty(node, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		return
	}
	if c.text.rich != nil || detachedLinks {
		c.text.content = content
		c.text.rich = nil
		c.text.para = nil
		if t.layout != nil && node.layoutID != invalidLayoutID {
			t.layout.MarkDirty(node.layoutID)
		}
		t.markDirty(node, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		return
	}
	if c.text.content != content {
		c.text.content = content
		c.text.para = nil
		if t.layout != nil && node.layoutID != invalidLayoutID {
			t.layout.MarkDirty(node.layoutID)
		}
		t.markDirty(node, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	}
}

func (t *treeStore) reconcileRichTextCold(st *phase1State, node *RenderNode, c *nodeCold, content string, spans []TextSpan) {
	if c.text == nil {
		c.text = &textCold{content: content}
	}
	createdRich := c.text.rich == nil
	if createdRich {
		c.text.rich = &richTextCold{}
	}
	oldSpans := c.text.rich.spans
	c.text.content = content
	c.text.rich.spans = spans

	var metricsDirty, visualDirty, boxExtentDirty, semDirty, linksDirty bool
	if createdRich {
		metricsDirty = true
		visualDirty = true
		boxExtentDirty = true
		semDirty = true
		linksDirty = hasAnyLink(spans)
	} else {
		metricsDirty, visualDirty, boxExtentDirty, semDirty, linksDirty = diffRichSpans(oldSpans, spans)
	}

	var dirty dirtyFlags
	if createdRich || metricsDirty {
		c.text.para = nil
		if t.layout != nil && node.layoutID != invalidLayoutID {
			t.layout.MarkDirty(node.layoutID)
		}
		dirty |= dirtyStyle | dirtyLayout | dirtyPaint | dirtySemantics | dirtySummary
	}
	if linksDirty {
		dirty |= dirtyStyle | dirtyLayout | dirtyPaint | dirtySemantics | dirtySummary
	}
	if visualDirty {
		dirty |= dirtyStyle | dirtyPaint
		if boxExtentDirty {
			dirty |= dirtySummary
		}
	}
	if createdRich || metricsDirty || semDirty {
		semLabel, inline, hasAlt := projectRichSemanticOutput(content, spans)
		c.text.rich.semLabel = semLabel
		c.text.rich.inlineSemantics = inline
		c.text.rich.hasAltText = hasAlt
		dirty |= dirtySemantics
	}
	if dirty != 0 {
		t.markDirty(node, dirty)
	}
	if hasAnyLink(spans) || len(node.children) > 0 {
		t.reconcileTextLinks(st, node, spans)
	}
}

func linkSpanIndex(n *RenderNode) int {
	if n == nil || n.cold == nil || n.cold.textLink == nil {
		return -1
	}
	return n.cold.textLink.spanIndex
}

func (t *treeStore) applyDerivedLinkCommon(
	st *phase1State,
	ln *RenderNode,
	parent *RenderNode,
	linkIndex int,
	spanIndex int,
	sp TextSpan,
	created bool,
) {
	st.claimNode(ln)
	ln.parentPtr = parent

	c := ln.ensureCold()
	c.slotIndex = int32(linkIndex)
	c.hasSlotIndex = true
	if c.explicitID != "" || len(c.scopeIDs) > 0 {
		c.explicitID = ""
		c.scopeIDs = nil
		t.ids.dirty = true
	}

	tl := c.textLink
	if tl == nil {
		tl = &textLinkCold{}
		c.textLink = tl
	}
	nextLabel := sp.semanticText()
	nextHref := sp.linkHref()
	if created || tl.linkIndex != linkIndex {
		t.ids.dirty = true
	}
	if created || tl.label != nextLabel || tl.href != nextHref {
		t.markDirty(ln, dirtySemantics)
	}
	tl.spanIndex = spanIndex
	tl.linkIndex = linkIndex
	tl.label = nextLabel
	tl.href = nextHref

	var elemInteract divInteract
	if sp.extra != nil && sp.extra.link != nil {
		lk := sp.extra.link
		elemInteract.onClick = lk.onClick
		elemInteract.actionCall = lk.actionCall
		if elemInteract.onClick == nil && isEmptyActionCall(elemInteract.actionCall) && lk.href != "" {
			elemInteract.onClick = defaultHrefClick
		}
	}
	actionsChanged, semChanged := syncNodeInteract(t, c, &elemInteract, nil, nil, nil, nil, nil)
	if actionsChanged {
		t.actionsDirty = true
	}
	if semChanged {
		t.markDirty(ln, dirtySemantics)
	}
	if created {
		ln.addInhDirtyMask(inhAll)
		t.markDirty(ln, dirtyStyle|dirtyPaint|dirtySemantics|dirtySummary)
	}
}

func (t *treeStore) reconcileTextLinks(st *phase1State, parent *RenderNode, spans []TextSpan) {
	oldChildren := parent.children
	var nextBuf [16]*RenderNode
	nextChildren := nextBuf[:0]

	oi := 0
	linkOrd := 0
	topoChanged := false
	for si := range spans {
		sp := spans[si]
		if !sp.isLink() {
			continue
		}
		for oi < len(oldChildren) && linkSpanIndex(oldChildren[oi]) < si {
			st.queueSubtreeDetach(oldChildren[oi])
			topoChanged = true
			oi++
		}
		var ln *RenderNode
		created := false
		if oi < len(oldChildren) && linkSpanIndex(oldChildren[oi]) == si {
			ln = oldChildren[oi]
			oi++
		} else {
			ln = st.allocNode(kindTextLink)
			created = true
			topoChanged = true
		}
		t.applyDerivedLinkCommon(st, ln, parent, linkOrd, si, sp, created)
		nextChildren = append(nextChildren, ln)
		linkOrd++
	}
	for ; oi < len(oldChildren); oi++ {
		st.queueSubtreeDetach(oldChildren[oi])
		topoChanged = true
	}
	if len(nextChildren) == 0 {
		if len(oldChildren) > 0 {
			clear(oldChildren)
			parent.children = nil
			t.ids.dirty = true
		}
		return
	}
	if topoChanged {
		clear(oldChildren)
		parent.children = slices.Clone(nextChildren)
		t.ids.dirty = true
	}
}

func textContentBox(n *RenderNode) (contentX, contentY, availW float32) {
	rs, _ := n.effectiveResolvedStyle()
	dir := n.effectiveLayoutDir()
	pad := resolvedPadding(rs, dir)
	border := resolvedBorderWidths(rs, dir)
	contentX = n.bounds.X + pad[3] + border[3]
	contentY = n.bounds.Y + pad[0] + border[0]
	availW = max(n.bounds.Width-pad[3]-pad[1]-border[3]-border[1], 0)
	return contentX, contentY, availW
}

func richLineMetrics(tc *textCold, line *text.Line, contentX, contentY, availW, invScale float32) (originX, lineTop, lineH, baseY float32) {
	lineW := line.Width * invScale
	originX = contentX + alignedLineOffsetX(availW, lineW, tc.textAlign, line.RightToLeft)
	lineTop = contentY + line.Top()*invScale
	lineH = line.Height * invScale
	baseY = contentY + line.Baseline*invScale
	return originX, lineTop, lineH, baseY
}

func (p *framePipeline) clearTextLinkVisibility(ln *RenderNode) {
	if ln == nil || ln.flags&flagDead != 0 {
		return
	}
	changed := false
	if ln.cold != nil && ln.cold.textLink != nil && len(ln.cold.textLink.hits) > 0 {
		ln.cold.textLink.hits = ln.cold.textLink.hits[:0]
		changed = true
	}
	if ln.bounds != (Rect{}) {
		ln.bounds = Rect{}
		changed = true
	}
	if ln.flags&flagFocusable != 0 {
		ln.flags &^= flagFocusable
		changed = true
	}
	p.syncNodeCollapsed(ln, true)
	if changed {
		dirty := dirtySummary | dirtySemantics
		if ln.flags&flagHasFocus != 0 {
			dirty |= dirtyPaint
			markTextLinkVisualDirty(p.tree, ln, true)
		}
		p.tree.markDirty(ln, dirty)
	}
}

type linkPlaceState struct {
	firstRect   Rect
	minCluster  int
	count       int
	hasFirst    bool
	hitsChanged bool
}

func canPlaceRichTextLinks(n *RenderNode, tc *textCold, ancestorCollapsed bool) bool {
	return n.layoutID != invalidLayoutID &&
		!n.bounds.Empty() &&
		tc != nil &&
		tc.rich != nil &&
		!ancestorCollapsed &&
		n.flags&flagHidden == 0 &&
		!tc.redacted &&
		tc.para != nil
}

func recordLinkSegmentHit(tl *textLinkCold, st *linkPlaceState, r Rect, minCluster int) {
	if st.count < len(tl.hits) {
		if tl.hits[st.count] != r {
			tl.hits[st.count] = r
			st.hitsChanged = true
		}
	} else {
		tl.hits = append(tl.hits, r)
		st.hitsChanged = true
	}
	st.count++
	if !st.hasFirst || minCluster < st.minCluster {
		st.hasFirst = true
		st.minCluster = minCluster
		st.firstRect = r
	}
}

func liveChildTextLink(n *RenderNode) *textLinkCold {
	if n == nil || n.flags&flagDead != 0 || n.cold == nil {
		return nil
	}
	return n.cold.textLink
}

func (p *framePipeline) placeTextLinks(n *RenderNode, scale float32, ancestorCollapsed bool) {
	if n == nil || len(n.children) == 0 {
		return
	}
	var tc *textCold
	if n.cold != nil {
		tc = n.cold.text
	}
	if !canPlaceRichTextLinks(n, tc, ancestorCollapsed) {
		for _, ln := range n.children {
			p.clearTextLinkVisibility(ln)
		}
		return
	}

	invScale := 1 / normalizeScale(scale)
	contentX, contentY, availW := textContentBox(n)
	spans := tc.rich.spans

	var stateBuf [16]linkPlaceState
	var states []linkPlaceState
	if len(n.children) <= len(stateBuf) {
		states = stateBuf[:len(n.children)]
	} else {
		states = make([]linkPlaceState, len(n.children))
	}

	var segBuf [16]text.RunSegment
	segs := segBuf[:0]
	for li := range tc.para.Lines {
		line := &tc.para.Lines[li]
		originX, lineTop, lineH, _ := richLineMetrics(tc, line, contentX, contentY, availW, invScale)
		segs = tc.para.AppendLineRunSegments(segs[:0], li, true)
		for _, sg := range segs {
			if sg.Run < 0 || sg.Run >= len(spans) {
				continue
			}
			ln := linkNodeForSpan(n, spans[sg.Run])
			tl := liveChildTextLink(ln)
			if tl == nil {
				continue
			}
			r := Rect{
				X:      originX + sg.Left*invScale,
				Y:      lineTop,
				Width:  (sg.Right - sg.Left) * invScale,
				Height: lineH,
			}
			if r.Empty() {
				continue
			}
			recordLinkSegmentHit(tl, &states[spans[sg.Run].extra.link.child], r, sg.MinCluster)
		}
	}

	for ord, ln := range n.children {
		tl := liveChildTextLink(ln)
		if tl == nil {
			continue
		}
		st := &states[ord]
		if st.count != len(tl.hits) {
			tl.hits = tl.hits[:st.count]
			st.hitsChanged = true
		}
		if st.count == 0 {
			p.clearTextLinkVisibility(ln)
			continue
		}
		p.syncNodeCollapsed(ln, false)
		prevFocusable := ln.flags&flagFocusable != 0
		updateFlag(&ln.flags, flagFocusable, true)
		prevBounds := ln.bounds
		ln.bounds = st.firstRect
		if st.hitsChanged || ln.bounds != prevBounds || !prevFocusable {
			dirty := dirtySummary | dirtySemantics
			if ln.flags&flagHasFocus != 0 {
				dirty |= dirtyPaint
				markTextLinkVisualDirty(p.tree, ln, true)
			}
			p.tree.markDirty(ln, dirty)
		}
	}
}

func richTextSelfInkBounds(n *RenderNode, tc *textCold, baseInk Rect) Rect {
	if tc == nil || tc.rich == nil || tc.redacted || tc.para == nil {
		return baseInk
	}
	invScale := 1 / normalizeScale(tc.lastScale)
	contentX, contentY, availW := textContentBox(n)
	fontSize := effectiveNodeFontSize(tc.fontSize, tc.lastEnv)
	underlineBottomOffset := max(1.5, fontSize*0.12) + max(1, fontSize/14)
	boxExpand := float32(0)
	if tc.rich.hasVisibleBox {
		boxExpand = tc.rich.maxBoxPadY + tc.rich.maxBoxBorderW + 1
	}
	wavyOffsets, hasWavy := richWavyUnderlineOffsets(tc)
	ink := baseInk
	for li := range tc.para.Lines {
		line := &tc.para.Lines[li]
		originX, lineTop, lineH, baseY := richLineMetrics(tc, line, contentX, contentY, availW, invScale)
		x0 := originX + min(0, line.InkLeft)*invScale
		x1 := originX + max(line.Width, line.InkRight)*invScale
		y0 := min(lineTop, baseY-line.Ascent*invScale)
		y1 := max(lineTop+lineH, baseY+line.Descent*invScale, baseY+underlineBottomOffset)
		if boxExpand > 0 {
			x0 -= boxExpand
			x1 += boxExpand
			y0 = min(y0, lineTop-boxExpand)
			y1 = max(y1, lineTop+lineH+boxExpand)
		}
		if x1 > x0 && y1 > y0 {
			ink = ink.Union(Rect{X: x0, Y: y0, Width: x1 - x0, Height: y1 - y0})
		}
		if hasWavy {
			ink = ink.Union(wavyUnderlineLineInk(line, originX, baseY, invScale, wavyOffsets))
		}
	}
	return ink
}

func textLinkSummaryBounds(t *treeStore, focusID NodeID, focusVisible bool, n *RenderNode, nodeTheme *Theme) (ink, hit Rect) {
	if n.cold == nil || n.cold.textLink == nil {
		return Rect{}, Rect{}
	}
	showFocus := focusRingVisibleFor(t, focusID, focusVisible, n, nodeTheme)
	for _, r := range n.cold.textLink.hits {
		hit = hit.Union(r)
		if showFocus {
			ink = ink.Union(expandRect(r, focusRingWidth))
		}
	}
	return ink, hit
}

func pointInRects(rects []Rect, pt Point) bool {
	for _, r := range rects {
		if r.Contains(pt) {
			return true
		}
	}
	return false
}

func markTextLinkVisualDirty(t *treeStore, n *RenderNode, includeSummary bool) {
	if t == nil || n == nil || n.kind != kindTextLink || n.flags&flagDead != 0 {
		return
	}
	flags := dirtyPaint
	if includeSummary {
		flags |= dirtySummary
	}
	if par := n.parentPtr; par != nil && par.flags&flagDead == 0 {
		t.markDirty(par, flags)
	}
}

func isLinkSemanticNode(n *RenderNode) bool {
	return n != nil && (n.kind == kindTextLink || exportSemanticRole(n) == RoleLink)
}

func isPrivateRichText(n *RenderNode) bool {
	return n.kind == kindText &&
		n.flags&flagPrivate != 0 &&
		n.flags&flagRedacted == 0 &&
		n.cold != nil &&
		n.cold.text != nil &&
		n.cold.text.rich != nil
}

func linkNodeForSpan(n *RenderNode, sp TextSpan) *RenderNode {
	if !sp.isLink() {
		return nil
	}
	ord := sp.extra.link.child
	if ord < 0 || ord >= len(n.children) {
		return nil
	}
	return n.children[ord]
}

func (p *framePipeline) paintTextLinkFocusRings(sc *scene.Scene, n *RenderNode, nodeTheme *Theme, tx *presentRestartState) {
	if !focusRingVisibleFor(p.tree, p.focusNodeID(), p.committedRingVisible(tx), n, nodeTheme) || n.cold == nil || n.cold.textLink == nil {
		return
	}
	focusCol := toSceneColor(nodeTheme.Focus.Resolve(nodeTheme))
	for _, r := range n.cold.textLink.hits {
		sc.AddQuad(scene.Quad{
			Bounds:      toSceneRect(expandRect(r, focusRingWidth)),
			BorderColor: focusCol,
			BorderWidth: focusRingWidth,
		})
	}
}

func (p *framePipeline) emitPrivateRichRedactForNode(sc *scene.Scene, n *RenderNode, nodeTheme *Theme, richPaintExtent Rect, tx *presentRestartState) {
	redactLogical := n.bounds.Union(richPaintExtent)
	focusVis := p.committedRingVisible(tx)
	focusID := p.focusNodeID()
	for _, ch := range n.children {
		if ch == nil || ch.kind != kindTextLink || ch.flags&(flagDead|flagHidden) != 0 {
			continue
		}
		if !focusRingVisibleFor(p.tree, focusID, focusVis, ch, nodeTheme) || ch.cold == nil || ch.cold.textLink == nil {
			continue
		}
		for _, r := range ch.cold.textLink.hits {
			redactLogical = redactLogical.Union(expandRect(r, focusRingWidth))
		}
	}
	emitPrivateRichRedact(sc, redactLogical)
}

func emitPrivateRichRedact(sc *scene.Scene, redactLogical Rect) {
	clipped := redactLogical.Intersect(fromSceneRect(sc.CurrentClip()))
	if clipped.Empty() {
		return
	}
	sc.AddPrivateMask(toSceneRect(clipped))
}

func (p *framePipeline) paintRichTextNode(
	sc *scene.Scene,
	n *RenderNode,
	tc *textCold,
	scale float32,
	contentX, contentY, availW float32,
) Rect {
	return p.paintRichTextNodeWithSelection(sc, n, tc, nil, scale, contentX, contentY, availW, nil)
}

func (p *framePipeline) paintRichTextNodeWithSelection(
	sc *scene.Scene,
	n *RenderNode,
	tc *textCold,
	nodeTheme *Theme,
	scale float32,
	contentX, contentY, availW float32,
	tx *presentRestartState,
) Rect {
	invScale := 1 / scale
	visClip := fromSceneRect(sc.CurrentClip())
	if visClip.Empty() {
		return Rect{}
	}
	// Pass 1: paint inline decoration boxes across all lines before any glyphs.
	extent := paintRichBoxes(sc, tc, contentX, contentY, availW, invScale, visClip)

	// Paint read-only text selection highlight between Pass 1 and Pass 2
	// without merging into extent so private mask geometry has zero side channel.
	paintReadOnlyTextSelectionHighlight(sc, n, scale, nodeTheme, tx)

	// Pass 2: paint glyphs (with per-size greeking) and decorations line by line.
	focusVis := p.committedRingVisible(tx)
	xfScale := sc.Transform().Scale
	var privateFonts *text.FontSystem
	if sc.PrivateDepth() > 0 {
		privateFonts = p.fonts
	}
	wavyOffsets, hasWavy := richWavyUnderlineOffsets(tc)
	for li := range tc.para.Lines {
		line := &tc.para.Lines[li]
		lineExt := p.paintRichLine(sc, n, tc, line, contentX, contentY, availW, scale, invScale, xfScale, visClip, focusVis, privateFonts, wavyOffsets, hasWavy)
		extent = extent.Union(lineExt)
	}
	return extent
}

func paintRichBoxes(
	sc *scene.Scene,
	tc *textCold,
	contentX, contentY, availW, invScale float32,
	visClip Rect,
) Rect {
	rc := tc.rich
	if !rc.hasVisibleBox {
		return Rect{}
	}
	spans := rc.spans
	resolved := rc.resolved
	padMargin := rc.maxBoxPadY + rc.maxBoxBorderW
	var segBuf [16]text.RunSegment
	segs := segBuf[:0]
	var extent Rect
	for li := range tc.para.Lines {
		line := &tc.para.Lines[li]
		originX, lineTop, lineH, _ := richLineMetrics(tc, line, contentX, contentY, availW, invScale)
		if lineTop+lineH+padMargin < visClip.Y || lineTop-padMargin > visClip.Y+visClip.Height {
			continue
		}
		segs = tc.para.AppendRunSegments(segs[:0], li)
		for _, sg := range segs {
			extent = extent.Union(paintRichBoxSegment(sc, sg, spans, resolved, originX, lineTop, lineH, invScale))
		}
	}
	return extent
}

func paintRichBoxSegment(
	sc *scene.Scene,
	sg text.RunSegment,
	spans []TextSpan,
	resolved []resolvedSpanVisual,
	originX, lineTop, lineH, invScale float32,
) Rect {
	if sg.Run < 0 || sg.Run >= len(spans) || sg.Run >= len(resolved) {
		return Rect{}
	}
	rv := resolved[sg.Run]
	if !rv.hasBg && !rv.hasBorder {
		return Rect{}
	}
	bx := spans[sg.Run].box()
	boxRect := Rect{
		X:      originX + sg.Left*invScale,
		Y:      lineTop - bx.padY,
		Width:  (sg.Right - sg.Left) * invScale,
		Height: lineH + 2*bx.padY,
	}
	if boxRect.Empty() {
		return Rect{}
	}
	r := bx.radius
	radii := [4]float32{r, r, r, r}
	if sg.OpenLeft {
		radii[0] = 0
		radii[3] = 0
	}
	if sg.OpenRight {
		radii[1] = 0
		radii[2] = 0
	}
	q := scene.Quad{
		Bounds: toSceneRect(boxRect),
		Radii:  radii,
	}
	if rv.hasBg {
		q.Fill = toSceneColor(rv.bgColor)
	}
	if !rv.hasBorder {
		sc.AddQuad(q)
		return boxRect
	}
	bw := bx.borderWidth
	q.BorderColor = toSceneColor(rv.borderColor)
	if sg.OpenLeft || sg.OpenRight {
		widths := [4]float32{bw, bw, bw, bw}
		if sg.OpenLeft {
			widths[3] = 0
		}
		if sg.OpenRight {
			widths[1] = 0
		}
		sc.AddBorderQuad(q, widths)
	} else {
		q.BorderWidth = bw
		sc.AddQuad(q)
	}
	return expandRect(boxRect, bw)
}

func glyphLogicalSize(glyphSizePx, invScale, fallback float32) float32 {
	sz := glyphSizePx * invScale
	if sz > 0 && isFinite(sz) {
		return sz
	}
	if fallback > 0 && isFinite(fallback) {
		return fallback
	}
	return defaultFontSize
}

func resolveRichRunPaintStyle(n *RenderNode, tc *textCold, run int, focusVis bool) (col scene.Color, ul UnderlineStyle, strike bool) {
	rc := tc.rich
	if run < 0 || run >= len(rc.spans) || run >= len(rc.resolved) {
		return toSceneColor(tc.color), tc.underline, false
	}
	sp := rc.spans[run]
	rv := rc.resolved[run]
	linkNode := linkNodeForSpan(n, sp)
	linkDisabled := linkNode != nil && linkNode.flags&flagDisabled != 0
	linkHot := linkNode != nil && !linkDisabled &&
		(linkNode.flags&(flagHasHover|flagHasActive) != 0 || (linkNode.flags&flagHasFocus != 0 && focusVis))

	var resolvedCol ResolvedColor
	switch {
	case linkDisabled:
		resolvedCol = tc.color
	case rv.hasTextColor:
		resolvedCol = rv.textColor
	case linkHot:
		resolvedCol = rc.linkHoverColor
	case linkNode != nil:
		resolvedCol = rc.accentColor
	default:
		resolvedCol = tc.color
	}
	if linkHot {
		ul = UnderlineSolid
	} else {
		ul = rv.underline
	}
	return toSceneColor(resolvedCol), ul, sp.flags&spanFlagStrike != 0
}

func glyphSliceSpanX(slice []text.Glyph, originX, invScale float32) (minX, maxX float32) {
	g0 := slice[0]
	x0 := originX + g0.X*invScale
	x1 := x0 + g0.Advance*invScale
	minX, maxX = min(x0, x1), max(x0, x1)
	for _, g := range slice[1:] {
		gx0 := originX + g.X*invScale
		gx1 := gx0 + g.Advance*invScale
		minX = min(minX, min(gx0, gx1))
		maxX = max(maxX, max(gx0, gx1))
	}
	return minX, maxX
}

func paintRichGreekSlice(sc *scene.Scene, slice []text.Glyph, originX, baseY, invScale, logicalSize float32, col scene.Color) Rect {
	minX, maxX := glyphSliceSpanX(slice, originX, invScale)
	if maxX <= minX {
		return Rect{}
	}
	barCol := col
	barCol.A *= 0.5
	bar := Rect{
		X:      minX,
		Y:      baseY - 0.5*logicalSize,
		Width:  maxX - minX,
		Height: 0.4 * logicalSize,
	}
	sc.AddQuad(scene.Quad{Bounds: toSceneRect(bar), Fill: barCol})
	return bar
}

func stripEllipsisGlyphs(slice []text.Glyph, lineEnd int) []text.Glyph {
	for len(slice) > 0 && slice[0].Cluster >= lineEnd {
		slice = slice[1:]
	}
	for len(slice) > 0 && slice[len(slice)-1].Cluster >= lineEnd {
		slice = slice[:len(slice)-1]
	}
	return slice
}

func (p *framePipeline) paintRichGlyphSlice(
	sc *scene.Scene,
	line *text.Line,
	slice []text.Glyph,
	originX, lineTop, lineH, baseY, scale, invScale, hostFontSize float32,
	visClip Rect,
	col scene.Color,
	ul UnderlineStyle,
	strike bool,
	privateFonts *text.FontSystem,
) Rect {
	logicalSize := glyphLogicalSize(slice[0].Size, invScale, hostFontSize)
	clipMargin := max(logicalSize, (line.Ascent+line.Descent)*invScale)
	clipL := visClip.X - clipMargin
	clipR := visClip.X + visClip.Width + clipMargin

	buf := sc.GlyphBufferN(len(slice))
	for _, g := range slice {
		gx := originX + g.X*invScale
		gxEnd := gx + g.Advance*invScale
		if max(gx, gxEnd) < clipL || min(gx, gxEnd) > clipR {
			continue
		}
		buf = append(buf, scene.Glyph{
			Key: scene.GlyphKey{
				Face:  g.Face,
				Glyph: g.ID,
				Size:  g.Size * invScale,
			},
			X:     gx,
			Y:     baseY + g.Y*invScale,
			Color: col,
		})
	}
	if len(buf) > 0 {
		sc.AddGlyphs(buf)
	}

	sliceMinX, sliceMaxX := glyphSliceSpanX(slice, originX, invScale)
	inkX0 := min(originX+line.InkLeft*invScale, sliceMinX)
	inkX1 := max(originX+line.InkRight*invScale, sliceMaxX)
	inkY0 := min(lineTop, baseY-line.Ascent*invScale)
	inkY1 := max(lineTop+lineH, baseY+line.Descent*invScale)
	extent := Rect{X: inkX0, Y: inkY0, Width: max(inkX1-inkX0, 0), Height: max(inkY1-inkY0, 0)}
	if privateFonts != nil {
		extent, _ = unionGlyphInkBounds(privateFonts, slice, originX, baseY, invScale, extent)
	}

	if ul == UnderlineNone && !strike {
		return extent
	}
	dec := stripEllipsisGlyphs(slice, line.End)
	if len(dec) == 0 {
		return extent
	}
	decMinX, decMaxX := glyphSliceSpanX(dec, originX, invScale)
	if decMaxX <= decMinX {
		return extent
	}
	decSize := glyphLogicalSize(dec[0].Size, invScale, hostFontSize)
	if ul == UnderlineWavy {
		ulRect := p.paintWavyUnderline(sc, originX+line.GlyphLeft*invScale, decMinX, decMaxX, baseY, decSize, 1, scale, col)
		extent = extent.Union(ulRect)
	} else if ul != UnderlineNone {
		ulRect := paintTextUnderlineClipped(sc, originX, line.GlyphLeft*invScale, decMinX, decMaxX, baseY, decSize, ul, col, visClip)
		extent = extent.Union(ulRect)
	}
	if strike {
		visStart := max(decMinX, visClip.X)
		visEnd := min(decMaxX, visClip.X+visClip.Width)
		if visEnd > visStart {
			thickness := max(1, decSize/14)
			sr := Rect{X: visStart, Y: baseY - 0.3*decSize, Width: visEnd - visStart, Height: thickness}
			sc.AddQuad(scene.Quad{Bounds: toSceneRect(sr), Fill: col})
			extent = extent.Union(sr)
		}
	}
	return extent
}

func paintTextUnderlineClipped(
	sc *scene.Scene,
	originX, glyphLeftLogical, minX, maxX, baseY, logicalSize float32,
	style UnderlineStyle,
	col scene.Color,
	visClip Rect,
) Rect {
	thickness := max(1, logicalSize/14)
	y := baseY + max(1.5, logicalSize*0.12)
	visStart := max(minX, visClip.X)
	visEnd := min(maxX, visClip.X+visClip.Width)
	if visEnd <= visStart {
		return Rect{}
	}
	if style == UnderlineSolid {
		r := Rect{X: visStart, Y: y, Width: visEnd - visStart, Height: thickness}
		sc.AddQuad(scene.Quad{Bounds: toSceneRect(r), Fill: col})
		return r
	}
	var dash, step float32
	switch style {
	case UnderlineDotted:
		dash, step = thickness, thickness*2.5
	case UnderlineDashed:
		dash, step = thickness*4, thickness*6
	default:
		return Rect{}
	}
	phaseOrigin := originX + glyphLeftLogical
	kStart := int64(math.Floor(float64(visStart-phaseOrigin) / float64(step)))
	kEnd := int64(math.Ceil(float64(visEnd-phaseOrigin) / float64(step)))
	for k := kStart; k <= kEnd; k++ {
		segL := float32(float64(phaseOrigin) + float64(k)*float64(step))
		cl := max(segL, visStart)
		cr := min(segL+dash, visEnd)
		if cr > cl {
			sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: cl, Y: y, W: cr - cl, H: thickness}, Fill: col})
		}
	}
	return Rect{X: visStart, Y: y, Width: visEnd - visStart, Height: thickness}
}

func sameRichGlyphGroup(g text.Glyph, run0 int, sz0 float32, greek0 bool, invScale, hostFontSize, xfScale float32) bool {
	if g.Run != run0 {
		return false
	}
	sz := glyphLogicalSize(g.Size, invScale, hostFontSize)
	greek := sz*xfScale < 2
	return greek == greek0 && (!greek0 || sz == sz0)
}

func (p *framePipeline) paintRichLine(
	sc *scene.Scene,
	n *RenderNode,
	tc *textCold,
	line *text.Line,
	contentX, contentY, availW, scale, invScale, xfScale float32,
	visClip Rect,
	focusVis bool,
	privateFonts *text.FontSystem,
	wavyOffsets wavyUnderlineInkOffsets,
	hasWavy bool,
) Rect {
	if len(line.Glyphs) == 0 {
		return Rect{}
	}
	originX, lineTop, lineH, baseY := richLineMetrics(tc, line, contentX, contentY, availW, invScale)
	effFontSize := effectiveNodeFontSize(tc.fontSize, tc.lastEnv)
	margin := 2 * max(effFontSize, (line.Ascent+line.Descent)*invScale)
	upper := lineTop - margin
	lower := lineTop + lineH + margin
	if hasWavy {
		upper = min(upper, baseY+wavyOffsets.top)
		lower = max(lower, baseY+wavyOffsets.bottom)
	}
	if lower < visClip.Y || upper > visClip.Y+visClip.Height {
		return Rect{}
	}

	var extent Rect
	glyphs := line.Glyphs
	for i := 0; i < len(glyphs); {
		g0 := glyphs[i]
		sz0 := glyphLogicalSize(g0.Size, invScale, effFontSize)
		greek0 := sz0*xfScale < 2
		run0 := g0.Run
		j := i + 1
		for j < len(glyphs) && sameRichGlyphGroup(glyphs[j], run0, sz0, greek0, invScale, effFontSize, xfScale) {
			j++
		}
		slice := glyphs[i:j]
		i = j

		col, ul, strike := resolveRichRunPaintStyle(n, tc, run0, focusVis)
		if col.A <= 0 {
			continue
		}
		if greek0 {
			extent = extent.Union(paintRichGreekSlice(sc, slice, originX, baseY, invScale, sz0, col))
		} else {
			extent = extent.Union(p.paintRichGlyphSlice(sc, line, slice, originX, lineTop, lineH, baseY, scale, invScale, effFontSize, visClip, col, ul, strike, privateFonts))
		}
	}
	return extent
}
