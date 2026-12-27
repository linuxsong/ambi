package core

import (
	"math"
	"strings"
	"unicode/utf8"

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
	spanUnderlineShift               = 4      // bits 4..6: 3-bit UnderlineStyle (0..7, reserves UnderlineWavy=4)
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
	if style > UnderlineDashed {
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

func buildTextRuns(spans []TextSpan, scale float32, dst []text.Run) []text.Run {
	scale = normalizeScale(scale)
	off := 0
	for i := range spans {
		sp := spans[i]
		off += len(sp.text)
		var sizePx float32
		if sp.size > 0 {
			sizePx = sp.size * scale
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
		if i < prevLen && rc.resolved[i] != next {
			paintDirty = true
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
	if c.text == nil {
		c.text = &textCold{content: content}
		t.markDirty(node, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		return
	}
	if c.text.rich != nil {
		c.text.content = content
		c.text.rich = nil
		if len(node.children) > 0 {
			for _, old := range node.children {
				st.queueSubtreeDetach(old)
			}
			node.children = nil
			t.ids.dirty = true
		}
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

func (t *treeStore) reconcileRichTextCold(node *RenderNode, c *nodeCold, content string, spans []TextSpan) {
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
}
