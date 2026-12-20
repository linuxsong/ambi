package ui

import (
	"math"
	"strings"
	"time"

	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

// TextAreaElement is a multi-line, wrapping text input. Create it with
// TextArea().
type TextAreaElement struct {
	base
	value       string
	bind        *fieldBinding
	placeholder string
	rows        int
	maxRows     int
	onSubmit    func(cx *Cx)
	action      ActionCall
	onChange    func(cx *Cx, value string)
	onPaste     func(cx *Cx, formats DataFormat) bool
	readOnly    bool
	acceptsTab  bool
}

func (*TextAreaElement) isElement() {}

// TextArea returns a controlled multi-line input showing value. Text taller
// than the area scrolls vertically. Enter inserts a newline; mod-Enter submits. Like TextField it reports only committed input;
// handle OnChange or pass "" with Bind(*Value[string]).
// Its default minimum width is 60. Set Width to override it or
// MinWidth(0) to let the parent size it below that minimum.
func TextArea(id, value string) *TextAreaElement {
	return &TextAreaElement{base: base{id: id}, value: value, rows: 3}
}

// Bind connects the area to v for two-way reactive updates anchored to this
// field rather than its enclosing View. Pass "" as the initial value when
// using Bind; setting both a non-empty initial value and Bind is a frame error.
func (t *TextAreaElement) Bind(v *Value[string]) *TextAreaElement {
	if v == nil {
		t.bind = nil
		return t
	}
	if t.bind == nil {
		t.bind = &fieldBinding{el: t, bind: v}
	} else {
		t.bind.bind = v
	}
	return t
}

func (t *TextAreaElement) fieldBind() *fieldBinding { return t.bind }
func (t *TextAreaElement) initialText() string      { return t.value }
func (t *TextAreaElement) fieldKindName() string    { return "TextArea" }
func (t *TextAreaElement) lowerResolved(b *builder, _ string, value string, bind *Value[string]) *DivElement {
	return t.lowerWithMetrics(b.th, value, bind, b.controlMetrics(&t.style), b.formReadOnly())
}

// Placeholder sets the hint shown while the value is empty.
func (t *TextAreaElement) Placeholder(s string) *TextAreaElement { t.placeholder = s; return t }

// Rows sets the visible height in lines (default 3); longer text scrolls.
func (t *TextAreaElement) Rows(n int) *TextAreaElement { t.rows = max(1, n); return t }

// MaxRows lets the area grow with its content from Rows up to n lines;
// longer text scrolls inside the area's vertical scroll container.
// Values <= Rows disable auto-growth (fixed at Rows).
func (t *TextAreaElement) MaxRows(n int) *TextAreaElement { t.maxRows = n; return t }

// AcceptsTab configures whether Tab indents and Shift-Tab unindents when
// the area is editable (default false, preserving Tab focus navigation).
// Ctrl-Tab and Ctrl-Shift-Tab move focus out when unhandled by ancestors
// or application key bindings.
func (t *TextAreaElement) AcceptsTab(accept bool) *TextAreaElement {
	t.acceptsTab = accept
	return t
}

// OnSubmit runs fn when the user presses mod-Enter.
func (t *TextAreaElement) OnSubmit(fn func(cx *Cx)) *TextAreaElement { t.onSubmit = fn; return t }

// Action dispatches call when the user presses mod-Enter.
func (t *TextAreaElement) Action(call ActionCall) *TextAreaElement { t.action = call; return t }

// OnChange runs fn after every committed edit.
func (t *TextAreaElement) OnChange(fn func(cx *Cx, value string)) *TextAreaElement {
	t.onChange = fn
	return t
}

// OnPaste runs fn when the user pastes into the area (mod-v, Edit > Paste),
// before the default text paste, with the formats the clipboard holds.
// Returning true means fn handled the paste and no text is inserted; read
// the content with App.ReadClipboard, for example to attach an image.
func (t *TextAreaElement) OnPaste(fn func(cx *Cx, formats DataFormat) bool) *TextAreaElement {
	t.onPaste = fn
	return t
}

// Disabled makes the area unfocusable and turns off user editing and
// scrolling; Cx.ScrollTo still positions it.
func (t *TextAreaElement) Disabled(disabled bool) *TextAreaElement { t.disabled = disabled; return t }

// Label sets the semantic label (defaults to the placeholder).
func (t *TextAreaElement) Label(label string) *TextAreaElement {
	t.label, t.hasLabel = label, true
	return t
}

// Invalid marks the area as having failed validation.
func (t *TextAreaElement) Invalid(invalid bool) *TextAreaElement { t.setInvalid(invalid); return t }

// ReadOnly makes the value unchangeable but keeps the area focusable,
// selectable, copyable and scrollable, as TextFieldElement.ReadOnly; Enter
// inserts nothing.
func (t *TextAreaElement) ReadOnly(readOnly bool) *TextAreaElement { t.readOnly = readOnly; return t }

func (t *TextAreaElement) lowerWith(th *Theme, value string, bind *Value[string]) *DivElement {
	return t.lowerWithMetrics(th, value, bind, effectiveMetrics(th, ControlSizeRegular, 1), false)
}

func (t *TextAreaElement) lowerWithMetrics(th *Theme, value string, bind *Value[string], m controlMetrics, formReadOnly bool) *DivElement {
	d := &DivElement{base: t.base, action: t.action, focusable: true}
	d.role = RoleTextField
	if !d.hasLabel {
		d.label, d.hasLabel = t.placeholder, t.placeholder != ""
	}
	d.tf = &textFieldSpec{value: value, bind: bind, placeholder: t.placeholder, onSubmit: t.onSubmit, onChange: t.onChange,
		onPaste: t.onPaste, multiline: true, acceptsTab: t.acceptsTab, rows: t.rows, maxRows: max(t.rows, t.maxRows), readOnly: t.readOnly || formReadOnly}
	invalid := t.isInvalid()
	def := &Style{}
	def.Padding(m.fieldPadX).Radius(m.radius).Border(1, invalidBorderColor(th, invalid)).Background(th.Surface).TextColor(th.Text).
		applyControlBodyDefaults(m.fontSize).Cursor(CursorText).OverflowHidden().MinWidth(60)
	d.defaults = def
	d.defStates = inputFocusStates(th, invalid, nil, []func(*Style){func(s *Style) { s.Opacity(0.6).Cursor(CursorDefault) }})
	return d
}

// sanitizeText normalizes newlines and removes NULs for multi-line fields.
func sanitizeText(s string) string {
	if !strings.ContainsAny(s, "\x00\r") {
		return s
	}
	return strings.NewReplacer("\x00", "", "\r\n", "\n", "\r", "\n").Replace(s)
}

// sanitizeFor cleans input for the kind of field n is.
func sanitizeFor(n *node, s string) string {
	if n.tf != nil && n.tf.multiline {
		return sanitizeText(s)
	}
	return sanitizeSingleLine(s)
}

// startShift aligns each line of text laid out to width (physical px) to
// its paragraph's start edge: the right one for right-to-left text.
func startShift(width float32) func(*text.Line) float32 {
	return func(l *text.Line) float32 {
		if l.RightToLeft {
			return width - l.Width
		}
		return 0
	}
}

// areaShift aligns the lines of multi-line field n as it paints them.
func (w *windowRuntime) areaShift(n *node) func(*text.Line) float32 {
	return startShift(n.layoutContent(w.scale).Width * w.scale)
}

func blocksTrailingLine(blk *text.Blocks) bool {
	if blk == nil || blk.Text() == "" {
		return false
	}
	p, start, _ := blk.Paragraph(blk.Paragraphs() - 1)
	return len(p.Lines) > 0 && p.Lines[len(p.Lines)-1].End+start < len(blk.Text())
}

// blocksRows returns the line box count of blk, counting the virtual empty line
// after a final hard break. Empty text has one.
func blocksRows(blk *text.Blocks) int {
	rows := blk.LineCount()
	if blocksTrailingLine(blk) {
		rows++
	}
	return rows
}

func blocksContentHeight(blk *text.Blocks) float32 {
	h := blk.Height()
	if blocksTrailingLine(blk) {
		h += blk.LineHeight()
	}
	return h
}

// areaDisplay is the text a multi-line field shows, without its
// placeholder, laid out as it is painted.
type areaDisplay struct {
	blocks   *text.Blocks
	rev      uint64
	value    string // the committed text, with any composition in place of the selection
	styles   []Decoration
	pre      string // the composition
	preStart int
	caret    int // the display caret while composing
}

// areaDisplay lays out the text multi-line field n shows from the inputs
// painting uses: its resolved value, the composition and the decorations.
// Placement and scroll resolution run before the frame synchronizes the
// field's editing state, so this neither creates nor synchronizes it: ed
// is n's state, possibly not synchronized yet, or nil. A composition shows
// only over the text it was started in.
func (b *builder) areaDisplay(n *node, ed *editState) areaDisplay {
	committed := b.w.resolvedFieldText(n)
	d := areaDisplay{value: committed}
	width := n.layoutContent(b.scale).Width
	segs := b.w.editorDecorations(n, committed)
	if ed != nil && !n.tf.readOnly && !n.disabled && (sameStringStorage(ed.text, committed) || ed.text == committed) {
		if pre, pc := b.w.preeditIn(n); pre != "" {
			d.pre = pre
			d.value, d.preStart, d.caret, d.blocks, d.styles, d.rev = b.areaPreeditBlocks(n, ed, committed, segs, pre, pc, width)
			return d
		}
	}
	d.blocks, d.styles, d.rev = b.areaBlocks(n, ed, committed, segs, width)
	return d
}

// areaState returns n's runtime state without creating it or adding a build
// subscription: multi-line field lowering already excludes reuse, and area
// caches live outside view builds.
func (b *builder) areaState(n *node) *elemState {
	if n == nil || n.id == "" {
		return nil
	}
	return b.w.states[n.id]
}

// areaEdit returns the editing state of multi-line field n, or nil, for
// placement and scroll resolution: it neither creates nor synchronizes it.
func (b *builder) areaEdit(n *node) *editState {
	if st := b.areaState(n); st != nil {
		return st.edit
	}
	return nil
}

// areaContentHeight is the scrollable height of multi-line field n in its
// layout units: its text's line boxes and the padding, which scrolls with
// them. The placeholder does not count.
func (b *builder) areaContentHeight(n *node) float32 {
	d := b.areaDisplay(n, b.areaEdit(n))
	return blocksContentHeight(d.blocks)/b.scale + n.style.padding[0] + n.style.padding[2]
}

// areaCaretLine returns the top and height of the line box holding the
// insertion point of multi-line field n, in its layout units from the top
// of its padding box at offset 0. ed is n's editing state, which need not
// be synchronized yet.
func (b *builder) areaCaretLine(n *node, ed *editState) (top, height float32) {
	d := b.areaDisplay(n, ed)
	caret, a := ed.caret, ed.affinity
	if d.pre != "" {
		caret, a = d.caret, text.AffinityBefore
	}
	y, h := d.blocks.CaretLine(caret, a)
	return n.style.padding[0] + y/b.scale, h / b.scale
}

// paintArea paints the lines of a multi-line field that intersect its
// padding box at its scroll offset. Its text is laid out in layout units
// (lc) and drawn k times as large under ContentTransforms.
func (b *builder) paintArea(sc *scene.Scene, n *node, opacity float32) {
	cb, lc, k := n.contentBox(), n.layoutContent(b.scale), n.zoom
	focused := b.w.focus == n.id && n.id != ""
	ed := b.w.fieldEdit(n)
	if !focused {
		ed = nil
	}
	d := b.areaDisplay(n, ed)
	value, pre, color := d.value, d.pre, b.effectiveTextColor(n)
	placeholder := value == ""
	ox, oy := cb.X*b.scale, cb.Y*b.scale-k*n.scroll.Y*b.scale
	width := lc.Width * b.scale
	shift := startShift(width)
	box := n.paddingBox()
	b.clipInsideBorder(sc, n, box)
	defer sc.PopClip()
	clip := b.phys(box)
	if placeholder {
		color = b.th.TextMuted
		p := b.areaPlaceholderLayout(n, lc.Width)
		if ed != nil {
			ed.scrollX = 0
		}
		first, end := 0, len(p.Lines)
		if lh := k * p.LineHeight; lh > 0 {
			first = min(end, max(0, int(math.Floor(float64((clip.Y-oy)/lh)))-1))
			end = min(end, max(first, int(math.Ceil(float64((clip.Y+clip.H-oy)/lh)))+1))
		}
		col := toSceneColor(color, opacity)
		scaledSize := b.scaledFontSize(n.ts)
		for i := first; i < end; i++ {
			l := &p.Lines[i]
			baseline := oy + k*p.Baseline + k*float32(i)*p.LineHeight
			lx := ox + k*shift(l)
			b.addGlyphs(sc, l, lx, baseline, scaledSize, k, col)
		}
		if ed != nil && !n.disabled {
			cx := placeholderStartCaretX(p, shift)
			r := scene.Rect{X: float32(math.Round(float64(ox + k*cx))), Y: oy, W: max(1, k*b.scale), H: k * p.LineHeight}
			if (!ed.hasSelection() || pre != "") && r.Y < clip.Y+clip.H && r.Y+r.H > clip.Y {
				sc.AddQuad(scene.Quad{Bounds: r, Fill: toSceneColor(b.effectiveTextColor(n), opacity)})
			}
			if !b.f.repainted {
				n.caret = b.logical(r)
			}
		}
		return
	}

	blk := d.blocks
	caret, aff := 0, text.AffinityStrong
	if ed != nil {
		caret, aff = ed.caret, ed.affinity
		if pre != "" {
			caret, aff = d.caret, text.AffinityBefore // the caret follows the composition
		}
		ed.keepCaretVisible(blk, caret, aff, width)
		ox -= k * ed.scrollX
	}
	lh := blk.LineHeight()
	var yTop, yBot float32
	if k > 0 {
		yTop = (clip.Y-oy)/k - lh
		yBot = (clip.Y+clip.H-oy)/k + lh
	}
	sk, sl := blk.LineAtY(yTop)
	if ed != nil && ed.hasSelection() && pre == "" {
		a, c := ed.selRange()
		ka, la, _ := blk.LineOf(a, text.AffinityStrong)
		kc, lcLine, _ := blk.LineOf(c, text.AffinityStrong)
		selK, selL := ka, la
		if sk > selK || (sk == selK && sl > selL) {
			selK, selL = sk, sl
		}
		for bl := range blk.LinesFrom(selK, selL) {
			if bl.Paragraph > kc || (bl.Paragraph == kc && bl.Index > lcLine) || bl.Top >= yBot {
				break
			}
			l := bl.Line
			add := func(e text.Extent) {
				if e.Right > e.Left {
					sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: ox + k*(shift(l)+e.Left), Y: oy + k*bl.Top, W: k * (e.Right - e.Left), H: k * lh},
						Fill: toSceneColor(b.th.Selection, opacity)})
				}
			}
			onLastSelLine := bl.Paragraph == kc && bl.Index == lcLine
			for _, e := range l.RangeExtents(max(a-bl.Start, l.Start), min(c-bl.Start, l.End)) {
				if !onLastSelLine {
					// The selection goes on past the line: it fills the line
					// box, without the spaces hanging out of it.
					e.Left, e.Right = max(e.Left, 0), min(e.Right, l.Width)
				}
				add(e)
			}
			if !onLastSelLine {
				// As in NSTextView, it also fills the rest of the line, from
				// the line's end to the edge of the field (D1366).
				if l.RightToLeft {
					add(text.Extent{Left: -shift(l), Right: 0})
				} else {
					add(text.Extent{Left: l.Width, Right: width - shift(l)})
				}
			}
		}
	}
	col := toSceneColor(color, opacity)
	scaledSize := b.scaledFontSize(n.ts)
	for bl := range blk.LinesFrom(sk, sl) {
		if bl.Top >= yBot {
			break
		}
		l := bl.Line
		baseline := oy + k*bl.Baseline
		lx := ox + k*shift(l)
		if d.styles != nil {
			b.addDecoratedGlyphs(sc, l, lx, baseline, scaledSize, k, d.styles, col, opacity)
		} else {
			b.addGlyphs(sc, l, lx, baseline, scaledSize, k, col)
		}
		if pre != "" {
			b.paintPreeditLine(sc, l, d.preStart-bl.Start, d.preStart+len(pre)-bl.Start, lx, baseline, scaledSize, k, col)
		}
	}
	if ed != nil && !n.disabled {
		cx, cy := blk.Caret(caret, aff, shift)
		r := scene.Rect{X: float32(math.Round(float64(ox + k*cx))), Y: oy + k*cy, W: max(1, k*b.scale), H: k * lh}
		// As in paintField: no insertion point with a selection. Nor one
		// scrolled out of the padding box.
		if (!ed.hasSelection() || pre != "") && r.Y < clip.Y+clip.H && r.Y+r.H > clip.Y {
			sc.AddQuad(scene.Quad{Bounds: r, Fill: toSceneColor(b.effectiveTextColor(n), opacity)})
		}
		if !b.f.repainted {
			n.caret = b.logical(r)
		}
	}
}

// keepCaretVisible scrolls a multi-line field horizontally so the caret at
// byte offset caret with affinity a stays inside the visible content width w
// (physical px). The field's scroll offset handles the vertical axis (ADR-047).
func (e *editState) keepCaretVisible(blk *text.Blocks, caret int, a text.Affinity, w float32) {
	k, li, virtual := blk.LineOf(caret, a)
	shift := startShift(w)
	var cx, lineW float32
	var rtl bool
	if virtual {
		rtl = blk.EmptyRightToLeft()
		cx = shift(&text.Line{RightToLeft: rtl})
	} else {
		p, start, _ := blk.Paragraph(k)
		l := &p.Lines[li]
		rtl, lineW = l.RightToLeft, l.Width
		cx = shift(l) + l.CaretXAffinity(caret-start, a)
		// Trailing spaces hang beyond Line.Width at the paragraph's end edge.
		if rtl {
			lineW = max(lineW, w-cx)
		} else {
			lineW = max(lineW, cx)
		}
	}
	e.scrollX = scrollHorizontalToCaret(e.scrollX, cx, lineW, w, rtl)
}

// areaSelectionDrag is a text selection dragged beyond the top or bottom
// of the captured multi-line field. The frame clock scrolls the field
// toward the pointer, faster the farther it is (ADR-047 §3 item 7), with
// the parameters of drag and drop's edge auto-scroll.
type areaSelectionDrag struct {
	token    gestureToken
	pointer  Point     // the last move, in window coordinates: a leave event may not carry a position
	lastStep time.Time // zero when not auto-scrolling
}

// areaSelectionEdge clamps p, in n's space, into the viewport of multi-line
// field n, onto its first or last visible pixel row, and returns how far p
// was beyond it in logical px (negative above), measured like drag and
// drop's edge.
func (w *windowRuntime) areaSelectionEdge(n *node, p Point) (Point, float32) {
	box := n.paddingBox()
	bottom := box.Y + box.Height
	distance := p.Y - clampf(p.Y, box.Y, bottom)
	if distance != 0 {
		p.Y = clampf(p.Y, box.Y, bottom-min(1/w.scale, box.Height/2))
	}
	return p, distance
}

// trackAreaSelection follows a pointer move to p, in window coordinates,
// that extends the selection of captured field n. It returns where to place
// the caret, in window coordinates, and whether to skip a caret reveal
// (the frame clock scrolls n, or the press belongs to an old document).
func (w *windowRuntime) trackAreaSelection(n *node, p Point) (Point, bool) {
	if !n.multilineField() || w.focus != n.id {
		return p, false
	}
	if w.interact.matchesSelectUnit(n.id) && !w.interact.selectUnit.matches(w.fieldEdit(n)) {
		w.interact.areaDrag = areaSelectionDrag{}
		return p, true
	}
	g := w.presented.window(n)
	edge, distance := w.areaSelectionEdge(n, g.unmap(p))
	if distance == 0 || n.scrollSpanY() <= 0 {
		w.interact.areaDrag = areaSelectionDrag{}
		return p, false
	}
	if w.interact.areaDrag.lastStep.IsZero() {
		w.interact.areaDrag.lastStep = w.frameWallNow()
	}
	w.interact.areaDrag.token = w.interact.activeTokenFor(n.id)
	w.interact.areaDrag.pointer = p
	return g.point(edge), true
}

// areaSelectionTarget returns the field a dragged selection scrolls, the
// point to extend the selection to, in the field's space, and the velocity
// (layout px per second); nil when nothing scrolls, including at the end of
// the range.
func (w *windowRuntime) areaSelectionTarget() (*node, Point, float32) {
	d := &w.interact.areaDrag
	cid := w.captureID()
	if d.lastStep.IsZero() || cid == "" || cid != w.focus || w.presented == nil ||
		(d.token != 0 && d.token != w.interact.activeTokenFor(cid)) {
		return nil, Point{}, 0
	}
	n := w.presented.byID.get(w.captureID())
	if n == nil || n.isHidden() || n.disabled || !n.multilineField() || w.presented.blocked(n) {
		return nil, Point{}, 0
	}
	if st := w.states[n.id]; st == nil || w.staleUnit(n, st.edit) {
		return nil, Point{}, 0
	}
	edge, distance := w.areaSelectionEdge(n, w.presented.window(n).unmap(d.pointer))
	if distance == 0 || distance < 0 && n.scroll.Y <= n.scrollMin.Y || distance > 0 && n.scroll.Y >= n.scrollMax.Y {
		return nil, Point{}, 0
	}
	return n, edge, autoScrollMax * clampf(distance/autoScrollEdge, -1, 1)
}

// scrollAreaSelection advances a dragged selection's auto-scroll by the
// frame clock and extends the selection to the text scrolled in.
func (w *windowRuntime) scrollAreaSelection() {
	n, edge, velocity := w.areaSelectionTarget()
	if n == nil {
		return
	}
	// Reading a live binding can change the document between frames.
	ed := w.fieldEdit(n)
	if ed == nil || w.staleUnit(n, ed) {
		w.interact.areaDrag = areaSelectionDrag{}
		return
	}
	now := w.frameWallNow()
	dt := clampf(float32(now.Sub(w.interact.areaDrag.lastStep).Seconds()), 0, 0.05)
	w.interact.areaDrag.lastStep = now
	if dt == 0 {
		return
	}
	st := w.state(n.id)
	w.interruptScroll(n, st)
	st.setScrollY(clampf(st.scroll.Y+velocity*dt, n.scrollMin.Y, n.scrollMax.Y))
	w.moveAreaPointer(n, ed, edge, true, st.scroll.Y)
	if w.interact.matchesSelectUnit(n.id) {
		ed.extendUnit(w.interact.selectUnit, ed.caret)
	}
	w.markDirty()
}

// areaKey handles keys that differ for multi-line fields; it reports
// whether the key was consumed.
func (w *windowRuntime) areaKey(n *node, ed *editState, e KeyEvent) bool {
	shift := e.Mods&ModShift != 0
	plain := e.Mods&^ModShift == 0
	page := e.Key == KeyPageUp || e.Key == KeyPageDown
	switch {
	case n.tf.acceptsTab && e.Key == KeyTab && plain:
		if shift {
			if unindentSelection(ed) {
				w.fieldChanged(n, ed)
			}
			return true
		}
		indentSelection(ed)
		w.fieldChanged(n, ed)
		return true
	case e.Key == "enter" && e.Mods == modKey():
		w.submitField(n)
	case e.Key == "enter" && e.Mods == 0:
		ed.record(editTyping)
		ed.insert("\n")
		w.fieldChanged(n, ed)
	case macTextKeys && e.Mods == 0 && (page || e.Key == KeyHome || e.Key == KeyEnd):
		// macOS: PageUp/PageDown and Home/End scroll the text without
		// moving the caret (scrollPageUp:, scrollToBeginningOfDocument:).
		base, keyboard := w.keyboardScrollTarget(n)
		target := base
		switch e.Key {
		case KeyPageUp:
			target.Y -= w.scrollPage(n)
		case KeyPageDown:
			target.Y += w.scrollPage(n)
		case KeyHome:
			target.Y = n.scrollMin.Y
		case KeyEnd:
			target.Y = n.scrollMax.Y
		}
		if !keyboard {
			w.interruptScroll(n, w.state(n.id))
		}
		if target = n.clampScroll(target); target != base {
			w.keyboardScroll(n, target)
		}
	case (e.Key == "up" || e.Key == "down") && plain,
		page && (plain || macTextKeys && e.Mods&^ModShift == ModAlt):
		// PageUp/PageDown (Option- on macOS) move the caret by about a
		// page of lines and scroll by a page with it.
		dir := 1
		if e.Key == KeyUp || e.Key == KeyPageUp {
			dir = -1
		}
		w.verticalMove(n, ed, dir, shift, page)
	case e.Key == "home" && plain && !macTextKeys:
		s, _ := w.editBlocks(n, ed).LineBounds(ed.caret, ed.affinity)
		ed.move(s, shift)
		w.requestAreaCaret(n, ed, 0)
		w.markDirty()
	case e.Key == "end" && plain && !macTextKeys:
		_, end := w.editBlocks(n, ed).LineBounds(ed.caret, ed.affinity)
		ed.moveEnd(end, shift)
		w.requestAreaCaret(n, ed, 0)
		w.markDirty()
	case (e.Key == "left" || e.Key == "right") && e.Mods&^ModShift == ModCmd:
		// macOS: Command-arrows move to the line's end on that side of the
		// screen, Command-Up/Down to the text's ends (editKey).
		s, end := w.editBlocks(n, ed).LineBounds(ed.caret, ed.affinity)
		if e.Key == "right" != w.caretRightToLeft(n, ed) {
			ed.moveEnd(end, shift)
		} else {
			ed.move(s, shift)
		}
		w.requestAreaCaret(n, ed, 0)
		w.markDirty()
	case (e.Key == "backspace" || e.Key == "delete") && e.Mods == ModCmd:
		s, end := w.editBlocks(n, ed).LineBounds(ed.caret, ed.affinity)
		target := s
		if e.Key == "delete" {
			target = end
		}
		if ed.hasSelection() || target != ed.caret {
			ed.record(editDeleting)
			if !ed.hasSelection() {
				ed.move(target, true)
			}
			ed.insert("")
			w.fieldChanged(n, ed)
		}
	default:
		return false
	}
	return true
}

// SelectedText returns the original text selected in the read-only
// selectable text with full ID id. It returns "" for an empty selection,
// a selection elsewhere, or an absent, hidden, or non-selectable element.
// Selectable text retains its selection after losing focus.
func (cx *Cx) SelectedText(id string) string {
	w := cx.w
	if id == "" || w.selectionOwner != id || w.presented == nil {
		return ""
	}
	n := w.presented.byID.get(id)
	if n == nil || n.isHidden() || !n.selectable {
		return ""
	}
	if sel := w.retainedTextSelection(n); sel != nil {
		return sel.selected()
	}
	return ""
}

// textSelection returns the selection state of selectable static text,
// reset when the text changes.
func (w *windowRuntime) textSelection(n *node) *editState {
	st := w.state(n.id)
	if st.edit == nil || st.edit.text != n.text {
		st.edit = &editState{
			text:         n.text,
			lastProp:     n.text,
			epoch:        w.nextEditEpoch(),
			textRevision: 1,
		}
		if w.interact.selectUnit.id == n.id {
			w.interact.selectUnit = selectUnit{}
		}
	}
	return st.edit
}

// retainedTextSelection reads without creating or changing editing state.
func (w *windowRuntime) retainedTextSelection(n *node) *editState {
	if st := w.states[n.id]; st != nil && st.edit != nil && st.edit.text == n.text {
		return st.edit
	}
	return nil
}

// setSelectionOwner gives a new text sole ownership of the window selection.
func (w *windowRuntime) setSelectionOwner(id string) {
	if w.selectionOwner == id {
		return
	}
	if st := w.states[w.selectionOwner]; st != nil && st.edit != nil {
		st.edit.move(st.edit.caret, false)
	}
	w.selectionOwner = id
	w.markDirty()
}

func paragraphIndexAt(p *text.Paragraph, s string, x, y float32, shift func(*text.Line) float32) (int, text.Affinity) {
	if len(p.Lines) == 0 || p.LineHeight <= 0 {
		return len(s), text.AffinityStrong
	}
	li := p.LineAt(y)
	if li < 0 {
		return 0, text.AffinityStrong
	}
	if li >= len(p.Lines) {
		return len(s), text.AffinityStrong
	}
	l := &p.Lines[li]
	var off float32
	if shift != nil {
		off = shift(l)
	}
	i, a := l.IndexAtX(x - off)
	if end := l.End; end > l.Start && end <= len(s) && s[end-1] == '\n' && i >= end {
		i, a = end-1, text.AffinityStrong
	}
	return i, a
}

// textPointer moves the selection caret of selectable text to p.
func (w *windowRuntime) textPointer(n *node, p Point, extend bool) {
	if n.para == nil {
		return
	}
	sel := w.textSelection(n)
	p = w.presented.window(n).unmap(p)
	cb, k := n.contentBox(), n.zoom
	y := (p.Y - cb.Y) * w.scale / k
	x := (p.X - cb.X) * w.scale / k
	width := cb.Width * w.scale / k
	i, _ := paragraphIndexAt(n.para, n.text, x, y, func(l *text.Line) float32 {
		return lineOffset(n, width, l.Width, l.RightToLeft)
	})
	if extend && w.interact.matchesSelectUnit(n.id) {
		sel.extendUnit(w.interact.selectUnit, i)
	} else {
		sel.move(i, extend)
	}
	w.markDirty()
}
