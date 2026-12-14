package ui

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

// SpanRole identifies the inline semantic role of a TextSpan.
// It is orthogonal to visual styles (Bold, Italic, Mono) and exposed to
// Agents via agent.Node.InlineSemantics without splitting the semantic tree.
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

func spanRoleString(r SpanRole) string {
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

// TextSpan is a styled piece of rich text. Create it with Span and pass
// spans to Rich. Unset properties inherit from the text element.
type TextSpan struct {
	text         string
	weight       Weight
	family       familyID // 0 inherits
	color        Color
	hasColor     bool
	underline    bool
	strike       bool
	italic       bool
	size         float32 // logical px; 0 inherits
	lang         langID  // 0 inherits
	semanticRole SpanRole
	spanLink
	extra *spanExtra
}

// Link spans are excluded from element memos. Store the action interface
// out of line so the child index does not grow every TextSpan.
type spanLink struct {
	link     func(cx *Cx)
	linkCall *ActionCall
	href     string
	child    int // ordinal in the owning Rich element's link children
}

type spanExtra struct {
	box *spanBox
}

type spanBox struct {
	bg          Color
	hasBg       bool
	borderColor Color
	borderWidth float32
	radius      float32
	padX        float32
	padY        float32
}

func (s *TextSpan) box() *spanBox {
	if s.extra == nil {
		return nil
	}
	return s.extra.box
}

func (s *TextSpan) editBox() *spanBox {
	var ex spanExtra
	if s.extra != nil {
		ex = *s.extra
	}
	var box spanBox
	if ex.box != nil {
		box = *ex.box
	}
	ex.box = &box
	s.extra = &ex
	return &box
}

func (s *TextSpan) padXValue() float32 {
	if b := s.box(); b != nil {
		return b.padX
	}
	return 0
}

func (b *spanBox) visible() bool {
	return b != nil && ((b.hasBg && b.bg.A > 0) || (b.borderWidth > 0 && b.borderColor.A > 0))
}

func (s *TextSpan) hasVisibleBox() bool {
	return s.box().visible()
}

// Span returns a piece of rich text.
func Span(s string) TextSpan { return TextSpan{text: s} }

// Bold sets the bold weight.
func (s TextSpan) Bold() TextSpan { s.weight = Bold; return s }

// FontWeight sets the font weight, like Style.FontWeight.
func (s TextSpan) FontWeight(w Weight) TextSpan { s.weight = w; return s }

// Mono uses the monospace font (code), equivalent to
// FontFamily(FontFamilies(FontMonospace)); the later call wins.
func (s TextSpan) Mono() TextSpan { s.family = monoFamilyID(); return s }

// FontFamily sets the ordered list of font families for this span; the zero
// value inherits from the text element. Mono is equivalent to
// FontFamily(FontFamilies(FontMonospace)); the later call wins.
func (s TextSpan) FontFamily(f FontFamily) TextSpan { s.family = f.id; return s }

// TextColor sets the color.
func (s TextSpan) TextColor(c Color) TextSpan { s.color, s.hasColor = c, true; return s }

// Underline draws a line under the span.
func (s TextSpan) Underline() TextSpan { s.underline = true; return s }

// Strikethrough draws a line through the span.
func (s TextSpan) Strikethrough() TextSpan { s.strike = true; return s }

// Italic uses the italic face of the font (or slants it when the font has
// none).
func (s TextSpan) Italic() TextSpan { s.italic = true; return s }

// FontSize sets the span's font size in logical pixels. A line is as tall
// as its largest span; all spans of a line share its baseline.
func (s TextSpan) FontSize(size float32) TextSpan { s.size = size; return s }

// Lang sets the span's language, like Style.Lang, for a part of a text in
// another language (a Japanese title quoted in Chinese text).
func (s TextSpan) Lang(tag string) TextSpan { s.lang = internLang(tag); return s }

// SemanticRole sets the inline semantic role of this span without adding
// visual styling or splitting child accessibility nodes.
func (s TextSpan) SemanticRole(role SpanRole) TextSpan {
	if role > SpanRoleDeletion {
		role = SpanRoleNone
	}
	s.semanticRole = role
	return s
}

func (s *TextSpan) semanticText() string {
	return s.text
}

// Link makes the span a link: a click, Enter while it has keyboard focus
// (links are in the Tab order), an Agent or accessibility runs fn, and the
// owning view re-renders. Links are drawn in the accent color (unless the
// span sets TextColor) and underlined under the pointer. Each link appears
// in the semantic tree as a child of the text with role "link", the span
// text as label and ID "<text ID>/link<N>" (N counts links from 0), so the
// text needs an ID. Like OnClick, Agents need the mutate capability to
// activate it; use LinkAction for another capability.
func (s TextSpan) Link(fn func(cx *Cx)) TextSpan { s.link = fn; return s }

// LinkAction makes the span a link that dispatches call, like
// ButtonElement.Action (Agents need the action's capability).
func (s TextSpan) LinkAction(call ActionCall) TextSpan {
	s.linkCall = nil
	if call != nil {
		s.linkCall = &call
	}
	return s
}

// Href marks the span as an interactive link with target url and reports url as
// the link's semantic value. Unless Link or LinkAction is also set, activating
// the span calls App.OpenURL(cx.WindowContext(), url, nil).
func (s TextSpan) Href(url string) TextSpan { s.href = url; return s }

// Background sets the fill color of this span's inline decoration box.
func (s TextSpan) Background(c Color) TextSpan {
	bx := s.editBox()
	bx.bg, bx.hasBg = c, true
	return s
}

// Border sets the uniform inside stroke width (logical px) and color of this
// span's inline decoration box. Negative or non-finite widths are treated as 0.
func (s TextSpan) Border(width float32, c Color) TextSpan {
	bx := s.editBox()
	bx.borderWidth = max(finiteOr(width, 0), 0)
	bx.borderColor = c
	return s
}

// Radius sets the corner radius (logical px) of this span's inline decoration
// box; +Inf produces a pill shape. Negative and NaN values are treated as 0.
func (s TextSpan) Radius(r float32) TextSpan {
	s.editBox().radius = sanitizeRadius(r)
	return s
}

// Padding sets horizontal and vertical padding (logical px) for this span's
// inline decoration box.
func (s TextSpan) Padding(v float32) TextSpan {
	v = max(finiteOr(v, 0), 0)
	bx := s.editBox()
	bx.padX, bx.padY = v, v
	return s
}

// PaddingX sets horizontal padding (logical px) on the logical start and end
// outer edges of this span's inline decoration box (slice breaking).
func (s TextSpan) PaddingX(v float32) TextSpan {
	s.editBox().padX = max(finiteOr(v, 0), 0)
	return s
}

// PaddingY sets vertical visual expansion (logical px) above and below line
// height for this span's inline decoration box, without altering line spacing.
func (s TextSpan) PaddingY(v float32) TextSpan {
	s.editBox().padY = max(finiteOr(v, 0), 0)
	return s
}

func (s *TextSpan) isLink() bool { return s.link != nil || s.linkCall != nil || s.href != "" }

// RoleLink is the role of link spans (see TextSpan.Link).
const RoleLink Role = "link"

// The shaper stores both run indices and the base style (len(runs)) in
// uint16. Keep the tail as plain text so it cannot alias an earlier link.
const maxRichRuns = math.MaxUint16

// Rich returns a text element made of styled spans: bold, italic,
// monospace, larger or smaller, colored, underlined, struck-through or
// linked parts wrap together like one text, for formatted messages,
// markdown or syntax highlighting. It is a Text: Truncate, MaxLines,
// Selectable, ID and the style setters apply; its label is the plain text.
// Rich takes a snapshot of spans, so the caller can reuse the slice.
//
//	ui.Rich(ui.Span("Run "), ui.Span("go test").Mono(), ui.Span(" — it ").Bold(), ui.Span("passes").TextColor(th.Accent))
func Rich(spans ...TextSpan) *TextElement {
	var b strings.Builder
	runs, links := 0, 0
	for i := range spans {
		s := &spans[i]
		if s.text == "" {
			continue
		}
		b.WriteString(s.text)
		if runs < maxRichRuns {
			runs++
			if s.isLink() {
				links++
			}
		}
	}
	// Keep the dense path free of extra copies; clone only when the caller
	// slice itself would otherwise be retained.
	if runs != len(spans) || links > 1 {
		dense := make([]TextSpan, 0, runs)
		child := 0
		for _, s := range spans {
			if len(dense) == runs {
				break
			}
			if s.text == "" {
				continue
			}
			if s.isLink() {
				s.child = child
				child++
			}
			dense = append(dense, s)
		}
		spans = dense
	} else {
		spans = slices.Clone(spans)
	}
	return &TextElement{text: b.String(), spans: spans}
}

// richRuns converts spans to text runs for a base style and scale.
func richRuns(spans []TextSpan, ts textStyle, scale float32) []text.Run {
	return richRunsWithScale(spans, ts, scale, 1)
}

func richRunsWithScale(spans []TextSpan, ts textStyle, scale, textScale float32) []text.Run {
	effScale := ts.effectiveScale(textScale)
	runs := make([]text.Run, len(spans))
	end := 0
	for i, s := range spans {
		end += len(s.text)
		w := ts.weight
		if s.weight != 0 {
			w = s.weight
		}
		var family string
		if s.family != 0 {
			family = s.family.String()
		}
		var pad float32
		if padX := s.padXValue(); padX > 0 {
			pad = padX * scale
		}
		runs[i] = text.Run{End: end, Weight: text.Weight(w), Italic: s.italic, Size: s.size * scale * effScale, Lang: s.lang.String(), Family: family, PadStart: pad, PadEnd: pad}
	}
	return runs
}

// buildLinks adds a child node per link span of a rich text node: hit
// region, focus stop and semantic "link" element. Their geometry comes
// from the laid out paragraph (placeLinks).
func (b *builder) buildLinks(n *node, spans []TextSpan) bool {
	k := 0
	for i := range spans {
		s := &spans[i]
		if !s.isLink() {
			continue
		}
		if n.id == "" {
			b.errorf("rich text %q with links needs an ID (use .ID(...))", n.text)
			return false
		}
		click := s.link
		var action ActionCall
		if s.linkCall != nil {
			action = *s.linkCall
		}
		if click == nil && action == nil && s.href != "" {
			href := s.href
			click = func(cx *Cx) {
				cx.App().OpenURL(cx.WindowContext(), href, nil)
			}
		}
		ln := b.newNode(nodeBuild{kind: kindDiv, owner: n.owner, ts: n.ts, checked: -1, disabled: n.disabled, hidden: n.hidden,
			private: n.private, role: RoleLink, label: s.text, hasLabel: true, value: s.href, onClick: click, action: action,
			focusable: true, linkSpan: i}, n)
		if !b.register(ln, n.id, "link"+strconv.Itoa(k)) {
			return false
		}
		if !ln.hidden && action != nil {
			b.mountActionCall(action)
		}
		if !ln.disabled {
			ln.buildFlags |= nodeHoverFullFrame
		}
		k++
		ln.style.Cursor(CursorPointer)
		n.children = append(n.children, ln)
	}
	return true
}

// placeLinks sets the bounds of a rich text node's link children from its
// paragraph: one rectangle per visual piece of the link on each line it is
// on (the line box height); a link across text of the other direction can
// show in several pieces on a line. Bounds is the piece where the link
// starts in reading order, hits all of them.
func (b *builder) placeLinks(n *node, clip Rect, hidden bool) {
	if len(n.children) == 0 {
		return
	}
	cb, k := n.contentBox(), n.zoom
	for _, ln := range n.children {
		if frameMetricsEnabled {
			b.w.metricCount(metricPlaced, 1)
		}
		ln.clip, ln.bounds, ln.hits, ln.zoom, ln.collapsed = clip, Rect{}, nil, k, n.collapsed
	}
	if hidden {
		return
	}
	p := n.para
	if p == nil {
		p = b.paragraph(n)
	}
	// Clusters are paragraph byte offsets. The smallest one identifies
	// the logical start even if bidi reordering split the link.
	var lead []int
	var segBuf [16]text.RunSegment
	segs := segBuf[:0]
	for i := range p.Lines {
		line := &p.Lines[i]
		lx := lineOffset(n, cb.Width*b.scale, k*line.Width, line.RightToLeft)
		segs = p.AppendLineRunSegments(segs[:0], i, true)
		for _, sg := range segs {
			ln := linkFor(n, sg.Run)
			if ln == nil {
				continue
			}
			if lead == nil {
				lead = make([]int, len(n.children))
			}
			r := Rect{
				X:      cb.X + (lx+k*sg.Left)/b.scale,
				Y:      cb.Y + k*line.Top()/b.scale,
				Width:  k * (sg.Right - sg.Left) / b.scale,
				Height: k * line.Height / b.scale,
			}
			ci := n.spans[sg.Run].child
			if len(ln.hits) == 0 || sg.MinCluster < lead[ci] {
				ln.bounds = r
				lead[ci] = sg.MinCluster
			}
			ln.hits = append(ln.hits, r)
		}
	}
	// A fully elided link has no pieces. A link merely outside the
	// scroll viewport still has pieces and can be revealed by Tab.
	for _, ln := range n.children {
		if focusable := len(ln.hits) != 0; ln.focusable != focusable {
			b.detachNodeBuild(ln, ln.nodeBuild) // placement can share the previous frame's build
			ln.focusable = focusable
		}
	}
}

// linkFor returns the link node of span r, or nil.
func linkFor(n *node, r int) *node {
	if r < len(n.spans) && n.spans[r].child < len(n.children) {
		c := n.children[n.spans[r].child]
		if c.role == RoleLink && c.linkSpan == r {
			return c
		}
	}
	return nil
}

// linkHot reports whether a link is under the pointer or has keyboard
// focus (it is underlined then).
func (b *builder) linkHot(ln *node) bool {
	if ln == nil || ln.disabled {
		return false
	}
	// Every paint reads live hover; non-disabled links mark nodeHoverFullFrame.
	if b.w.isHovered(ln.id) {
		return true
	}
	return ln.id == b.w.focus && b.w.focusVisible
}

// linkHoverColor derives the inline link hover/focus foreground from Accent
// instead of sharing solid button AccentHover, keeping >= 4.5:1 text contrast
// on both light and dark backgrounds.
func linkHoverColor(th *Theme) Color {
	if th.Text.A > 0 {
		c := th.Accent.Mix(th.Text, 0.18)
		c.A = th.Accent.A
		return c
	}
	return th.Accent
}

// spanColor returns the color of a glyph of run r.
func (b *builder) spanColor(n *node, r int, opacity float32) scene.Color {
	if r < len(n.spans) && n.spans[r].hasColor {
		return toSceneColor(n.spans[r].color, opacity)
	}
	if r < len(n.spans) && n.spans[r].isLink() && !n.disabled {
		if b.linkHot(linkFor(n, r)) {
			return toSceneColor(linkHoverColor(b.th), opacity)
		}
		return toSceneColor(b.th.Accent, opacity)
	}
	return toSceneColor(b.effectiveTextColor(n), opacity)
}

// addRichGlyphs paints a rich text line: glyphs in their span colors, then
// decorations (k scales the line as in addGlyphs).
func (b *builder) addRichGlyphs(sc *scene.Scene, n *node, line *text.Line, x, baseline, size, k, opacity float32, underline UnderlineStyle) {
	for i := 0; i < len(line.Glyphs); {
		r := line.Glyphs[i].Run
		j := i
		for j < len(line.Glyphs) && line.Glyphs[j].Run == r {
			j++
		}
		part := *line
		part.Glyphs = line.Glyphs[i:j]
		b.addGlyphs(sc, &part, x, baseline, size, k, b.spanColor(n, r, opacity))
		i = j
	}
	if !greeked(sc, k*size) {
		b.paintDecorations(sc, n, line, x, baseline, k, opacity, underline)
	}
}

// paintDecorations draws underlines and strikethroughs of a rich text line
// (physical px; baseline is the line's baseline; k scales the line), sized
// by each run's font size.
func (b *builder) paintDecorations(sc *scene.Scene, n *node, line *text.Line, x, baseline, k, opacity float32, underline UnderlineStyle) {
	for i := 0; i < len(line.Glyphs); {
		r := line.Glyphs[i].Run
		j := i
		for j < len(line.Glyphs) && line.Glyphs[j].Run == r {
			j++
		}
		if r >= len(n.spans) {
			i = j
			continue
		}
		sp := &n.spans[r]
		style := underline
		if sp.underline || sp.isLink() && b.linkHot(linkFor(n, r)) {
			style = UnderlineSolid
		}
		if style != UnderlineNone || sp.strike {
			color := b.spanColor(n, r, opacity)
			glyphs := line.Glyphs[i:j]
			if style != UnderlineNone {
				addTextUnderline(sc, line, glyphs, x, baseline, k, style, color)
			}
			if sp.strike {
				addTextLines(sc, glyphs, x, baseline, k, false, true, color)
			}
		}
		i = j
	}
}

// addTextLines draws an underline and/or a strikethrough across glyphs gs
// in color c, sized by the first glyph's font size (physical px; baseline
// is the line's baseline; k scales the glyphs as in addGlyphs).
func addTextLines(sc *scene.Scene, gs []text.Glyph, x, baseline, k float32, under, strike bool, c scene.Color) {
	if !under && !strike || len(gs) == 0 {
		return
	}
	g0, g1 := gs[0], gs[len(gs)-1]
	x0, x1 := x+k*g0.X, x+k*(g1.X+g1.Advance)
	size := k * g0.Size
	thick := max(1, size/14)
	if under {
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: x0, Y: baseline + size*0.12, W: x1 - x0, H: thick}, Fill: c})
	}
	if strike {
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: x0, Y: baseline - size*0.3, W: x1 - x0, H: thick}, Fill: c})
	}
}

func coverSceneRect(u *scene.Rect, has *bool, r scene.Rect) {
	if r.Empty() {
		return
	}
	if !*has {
		*u, *has = r, true
		return
	}
	x0 := min(u.X, r.X)
	y0 := min(u.Y, r.Y)
	x1 := max(u.X+u.W, r.X+r.W)
	y1 := max(u.Y+u.H, r.Y+r.H)
	*u = scene.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

// paintRichBoxes draws all inline decoration box backgrounds and borders
// across every line of p before selections, glyphs, and underlines are painted.
// A private isolation layer is opened lazily on the first non-empty,
// clip-intersecting box quad.
func (b *builder) paintRichBoxes(sc *scene.Scene, n *node, p *text.Paragraph, cb Rect, ox, oy, k, opacity float32) (union scene.Rect, hasUnion, didLayer bool) {
	if len(p.Lines) == 0 {
		return scene.Rect{}, false, false
	}
	visClip := sc.CurrentClip()
	if visClip.Empty() {
		return scene.Rect{}, false, false
	}
	var maxPadY float32
	hasBoxes := false
	for i := range n.spans {
		if bx := n.spans[i].box(); bx.visible() {
			hasBoxes = true
			maxPadY = max(maxPadY, bx.padY)
		}
	}
	if !hasBoxes {
		return scene.Rect{}, false, false
	}
	ks := k * b.scale
	maxPadYPhys := maxPadY * ks
	var segBuf [16]text.RunSegment
	segs := segBuf[:0]
	for li := range p.Lines {
		line := &p.Lines[li]
		lineTop := oy + k*line.Top()
		lineBot := lineTop + k*line.Height
		if lineBot+maxPadYPhys < visClip.Y || lineTop-maxPadYPhys > visClip.Y+visClip.H {
			continue
		}
		lx := ox + lineOffset(n, cb.Width*b.scale, k*line.Width, line.RightToLeft)
		segs = p.AppendRunSegments(segs[:0], li)
		for _, sg := range segs {
			if sg.Run >= len(n.spans) {
				continue
			}
			bx := n.spans[sg.Run].box()
			if !bx.visible() {
				continue
			}
			padYPhys := bx.padY * ks
			rect := scene.Rect{
				X: lx + k*sg.Left,
				Y: lineTop - padYPhys,
				W: k * (sg.Right - sg.Left),
				H: k*line.Height + 2*padYPhys,
			}
			if rect.Empty() || rect.Intersect(visClip).Empty() {
				continue
			}
			if !hasUnion && b.redacting {
				sc.PushLayer(scene.Layer{Opacity: 1, Scale: 1})
				didLayer = true
			}
			coverSceneRect(&union, &hasUnion, rect)
			var fill Color
			if bx.hasBg && bx.bg.A > 0 {
				fill = bx.bg
			}
			hasBorder := bx.borderWidth > 0 && bx.borderColor.A > 0
			radii := scaleStyleRadii([4]float32{bx.radius, bx.radius, bx.radius, bx.radius}, ks)
			if sg.OpenLeft {
				radii[0], radii[3] = 0, 0
			}
			if sg.OpenRight {
				radii[1], radii[2] = 0, 0
			}
			if hasBorder && (sg.OpenLeft || sg.OpenRight) {
				bw := bx.borderWidth * ks
				widths := [4]float32{bw, bw, bw, bw}
				if sg.OpenLeft {
					widths[3] = 0
				}
				if sg.OpenRight {
					widths[1] = 0
				}
				sc.AddBorderQuad(scene.Quad{
					Bounds:      rect,
					Fill:        toSceneColor(fill, opacity),
					BorderColor: toSceneColor(bx.borderColor, opacity),
					Radii:       radii,
				}, widths)
				continue
			}
			var bw float32
			var bc scene.Color
			if hasBorder {
				bw = bx.borderWidth * ks
				bc = toSceneColor(bx.borderColor, opacity)
			}
			sc.AddQuad(scene.Quad{
				Bounds:      rect,
				Fill:        toSceneColor(fill, opacity),
				BorderColor: bc,
				BorderWidth: bw,
				Radii:       radii,
			})
		}
	}
	return union, hasUnion, didLayer
}
